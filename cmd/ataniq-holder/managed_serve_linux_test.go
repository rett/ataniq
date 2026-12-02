//go:build linux

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"sync"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"ataniq/internal/activation"
	"ataniq/internal/leadholder/eventlog"
	"ataniq/internal/leadholder/hookport"
	"ataniq/internal/leadholder/serve"
	"ataniq/internal/leadholder/wire"
	"ataniq/internal/leadsandbox/startwire"
)

// fakeServer stands in for serve.New's server, whose enrolled folder must be
// root's: its SetStart applies the wire's start rule, and it serves nothing.
type fakeServer struct {
	note    func(string)
	mu      sync.Mutex
	phase   wire.StartPhase
	phases  []wire.StartPhase
	serving chan struct{}
	stop    chan struct{}
	once    sync.Once
}

func (s *fakeServer) Serve() error {
	if s.note != nil {
		s.note("serve")
	}
	close(s.serving)
	<-s.stop
	return nil
}

func (s *fakeServer) Close() error { s.once.Do(func() { close(s.stop) }); return nil }

func (s *fakeServer) SetStart(st wire.StartStatus) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if st.Validate() != nil || !wire.StartStepAllowed(s.phase, st.Phase) {
		return errors.New("the test server refuses the step")
	}
	s.phase, s.phases = st.Phase, append(s.phases, st.Phase)
	return nil
}

// fakePeers is the kernel's evidence of a start.sock peer: the workload's
// uid and cgroup, or another uid while deny is set.
type fakePeers struct {
	uid    uint32
	cgroup string
	mu     sync.Mutex
	deny   bool
}

func (p *fakePeers) Credentials(net.Conn) (*unix.Ucred, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	uid := p.uid
	if p.deny {
		uid++
	}
	return &unix.Ucred{Pid: 4242, Uid: uid}, nil
}
func (p *fakePeers) PIDFD(net.Conn) (int, error)        { return 77, nil }
func (p *fakePeers) FDInfo(int) ([]byte, error)         { return []byte("Pid:\t4242\n"), nil }
func (p *fakePeers) Stat(int) ([]byte, error)           { return []byte("4242 (agent) S 1"), nil }
func (p *fakePeers) Status(int) ([]byte, error)         { return []byte("Threads:\t1\n"), nil }
func (p *fakePeers) Threads(int) ([]string, error)      { return []string{"4242"}, nil }
func (p *fakePeers) Cgroup(int, string) ([]byte, error) { return []byte("0::" + p.cgroup + "\n"), nil }
func (p *fakePeers) Alive(int) (bool, error)            { return true, nil }
func (p *fakePeers) CloseFD(int) error                  { return nil }

func (p *fakePeers) setDeny(on bool) { p.mu.Lock(); p.deny = on; p.mu.Unlock() }

// linkRig is a start link over a listener in a hook folder of the test's
// own, named through /proc/self/fd so that its length never matters.
type linkRig struct {
	t     *testing.T
	link  *startLink
	dirfd int
	sock  string
	peers *fakePeers
}

func newLinkRig(t *testing.T) *linkRig {
	t.Helper()
	fd, err := unix.Open(t.TempDir(), unix.O_PATH|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { unix.Close(fd) })
	r := &linkRig{t: t, dirfd: fd, sock: fmt.Sprintf("/proc/self/fd/%d/%s", fd, hookport.StartSocket)}
	unit := "/test.slice/" + stemPrefix + testHex32 + "-workload.service"
	r.peers = &fakePeers{uid: testWorkloadUID, cgroup: unit}
	r.link = newStartLink(fd, hookport.Managed{UID: testWorkloadUID, GID: testWorkloadGID, Unit: unit}, r.peers, activation.Verified{})
	r.link.attach(r.listen(), r.identity())
	t.Cleanup(func() { r.link.Close() })
	return r
}

// listen binds start.sock, a listener that unlinks nothing when it closes,
// as the hook port's.
func (r *linkRig) listen() net.Listener {
	r.t.Helper()
	ln, err := net.Listen("unix", r.sock)
	if err != nil {
		r.t.Fatal(err)
	}
	ln.(*net.UnixListener).SetUnlinkOnClose(false)
	return ln
}

func (r *linkRig) identity() startwire.FileID {
	r.t.Helper()
	var st unix.Stat_t
	if err := unix.Fstatat(r.dirfd, hookport.StartSocket, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		r.t.Fatal(err)
	}
	return startwire.FileID{Dev: uint64(st.Dev), Ino: st.Ino}
}

func (r *linkRig) dial() net.Conn {
	r.t.Helper()
	c, err := net.Dial("unix", r.sock)
	if err != nil {
		r.t.Fatal(err)
	}
	r.t.Cleanup(func() { c.Close() })
	return c
}

func (r *linkRig) isOpen() bool {
	select {
	case <-r.link.opened:
		return true
	default:
		return false
	}
}

// TestManagedStartLink holds the link's rules, called directly: nothing
// before the open, the open rule, the admission before any byte, and the
// unlink by identity.
func TestManagedStartLink(t *testing.T) {
	t.Run("NothingBeforeTheOpen", func(t *testing.T) {
		r := newLinkRig(t)
		c := r.dial()
		c.SetReadDeadline(time.Now().Add(20 * time.Second)) // a bound for a failure, never the proof
		if b, err := io.ReadAll(c); err != nil || len(b) != 0 {
			t.Errorf("a dial before the open read %d bytes, %v", len(b), err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if _, err := r.link.Accept(ctx); !errors.Is(err, context.Canceled) {
			t.Errorf("Accept before the open: %v", err)
		}
	})
	t.Run("TheOpenRule", func(t *testing.T) {
		for _, c := range []struct {
			name      string
			set, open bool
		}{{"no rule", false, false}, {"a rule that says no", true, false}, {"a rule that says yes", true, true}} {
			setProofOpens(t, c.set, c.open)
			r := newLinkRig(t)
			r.link.proven(serve.ProvenProof)
			if r.isOpen() != c.open {
				t.Errorf("%s: the proof opened the link: %v", c.name, r.isOpen())
			}
			r.link.proven(serve.ProvenAgreement)
			r.link.proven(serve.ProvenAgreement)
			if !r.isOpen() {
				t.Errorf("%s: the agreement did not open the link", c.name)
			}
		}
	})
	t.Run("AdmittedBeforeAnyByte", func(t *testing.T) {
		r := newLinkRig(t)
		r.link.proven(serve.ProvenAgreement)
		d := r.dial()
		c, err := r.link.Accept(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if _, err := c.Write([]byte{1}); err == nil {
			t.Error("a byte was written before Admit")
		}
		if _, err := c.Read(make([]byte, 1)); err == nil {
			t.Error("a byte was read before Admit")
		}
		if err := c.Admit(); err != nil {
			t.Fatalf("the workload peer is refused: %v", err)
		}
		if _, err := c.Write([]byte{1}); err != nil {
			t.Fatal(err)
		}
		b := make([]byte, 1)
		if _, err := io.ReadFull(d, b); err != nil || b[0] != 1 {
			t.Errorf("the dial read %v, %v", b, err)
		}
		r.peers.setDeny(true)
		r.dial()
		if c, err := r.link.Accept(context.Background()); err != nil || c.Admit() == nil {
			t.Errorf("another peer was admitted (%v)", err)
		}
	})
	t.Run("CloseUnlinksItsOwnSocket", func(t *testing.T) {
		r := newLinkRig(t)
		if err := r.link.Close(); err != nil {
			t.Fatal(err)
		}
		if gone, err := r.link.Gone(); !gone || err != nil {
			t.Errorf("after Close: gone %v, %v", gone, err)
		}
		if err := r.link.Close(); err != nil {
			t.Errorf("a second Close: %v", err)
		}
		if _, err := r.link.Accept(context.Background()); err == nil {
			t.Error("Accept after Close gave a connection")
		}
		if c, err := net.Dial("unix", r.sock); err == nil {
			c.Close()
			t.Error("a dial after Close connected")
		}
	})
	t.Run("CloseLeavesAReplacedEntry", func(t *testing.T) {
		r := newLinkRig(t)
		if err := unix.Unlinkat(r.dirfd, hookport.StartSocket, 0); err != nil {
			t.Fatal(err)
		}
		other := r.listen()
		defer other.Close()
		r.link.Close()
		if gone, err := r.link.Gone(); gone || err != nil {
			t.Errorf("after Close of a replaced entry: gone %v, %v", gone, err)
		}
	})
}

// TestManagedStartStatus holds the status's rules, called directly: one
// event per phase the server took, and the two latches of what was served.
func TestManagedStartStatus(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	log, err := eventlog.Open(dir, eventlog.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer log.Close()
	srv := &fakeServer{phase: wire.StartWaiting}
	s := newManagedStatus(log, "demo/lead", "1")
	s.srv = srv
	if err := s.Set(wire.StartStatus{Phase: wire.StartPreparing}); err != nil {
		t.Fatal(err)
	}
	if s.Set(wire.StartStatus{Phase: wire.StartWaiting}) == nil {
		t.Error("a step back was taken")
	}
	evs, err := eventlog.Read(dir)
	if err != nil || len(evs) != 1 || evs[0].State != "start-preparing" || evs[0].Role != "demo/lead" || evs[0].Epoch != "1" {
		t.Errorf("the event log holds %+v, %v", evs, err)
	}
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	s.served(wire.StartReported)
	if err := s.JudgedServed(cancelled); !errors.Is(err, context.Canceled) {
		t.Errorf("JudgedServed after reported: %v", err)
	}
	s.served(wire.StartJudged)
	s.served(wire.StartJudged)
	if err := s.JudgedServed(cancelled); err != nil {
		t.Errorf("JudgedServed after judged: %v", err)
	}
	s.served(wire.StartRefused)
	s.served(wire.StartRefused)
	select {
	case <-s.refused:
	default:
		t.Error("the refused phase served is not latched")
	}
	h := &givenCanaryHost{}
	if _, err := h.NewCanary(); err != nil {
		t.Errorf("the first canary: %v", err)
	}
	if _, err := h.NewCanary(); err == nil {
		t.Error("a second canary was given")
	}
}

// setProofOpens sets proofOpensStart for the test: nil, or a rule that says
// open.
func setProofOpens(t *testing.T, set, open bool) {
	old := proofOpensStart
	proofOpensStart = nil
	if set {
		proofOpensStart = func(activation.Verified) bool { return open }
	}
	t.Cleanup(func() { proofOpensStart = old })
}
