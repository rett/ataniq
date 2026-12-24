//go:build linux

package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"golang.org/x/sys/unix"

	"ataniq/internal/activation"
	"ataniq/internal/assignment/launchrec"
	"ataniq/internal/hostlayout"
	"ataniq/internal/launchhandoff"
	"ataniq/internal/leadholder/buildid"
	"ataniq/internal/leadholder/eventlog"
	"ataniq/internal/leadholder/hookport"
	"ataniq/internal/leadholder/sandboxstart"
	"ataniq/internal/leadholder/serve"
	"ataniq/internal/leadholder/session"
	"ataniq/internal/leadholder/wire"
	"ataniq/internal/leadsandbox/assert"
	"ataniq/internal/leadsandbox/startwire"
	"ataniq/internal/managedprovision"
)

// fakeReleaser is the value a test's release seam gives. It releases nothing.
type fakeReleaser struct{}

func (*fakeReleaser) Release(context.Context, sandboxstart.ReleaseRequest) error {
	return errors.New("the test releases nothing")
}

// fakeServer stands in for serve.New's server, whose enrolled folder must be
// root's: its SetStart applies the wire's start rule, and it serves nothing.
// Its Serve returns when it is closed and, when the rig set session, also
// when the session is done, as serve.Server's does; returned is closed then.
type fakeServer struct {
	note     func(string)
	mu       sync.Mutex
	phase    wire.StartPhase
	phases   []wire.StartPhase
	session  <-chan struct{}
	serving  chan struct{}
	returned chan struct{}
	stop     chan struct{}
	once     sync.Once
}

func (s *fakeServer) Serve() error {
	if s.note != nil {
		s.note("serve")
	}
	defer close(s.returned)
	close(s.serving)
	s.mu.Lock()
	done := s.session // nil, which never fires, unless the rig set it
	s.mu.Unlock()
	select {
	case <-s.stop:
	case <-done:
	}
	return nil
}

func (s *fakeServer) Close() error { s.once.Do(func() { close(s.stop) }); return nil }

// Record attaches no recorder: the test's service records nothing, as the real
// one answers once it is closing.
func (s *fakeServer) Record(net.Conn) error { return serve.ErrRecordClosed }

// startPhase and startPhases read the phase and the phases taken under the
// server's lock.
func (s *fakeServer) startPhase() wire.StartPhase { s.mu.Lock(); defer s.mu.Unlock(); return s.phase }

func (s *fakeServer) startPhases() []wire.StartPhase {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.phases)
}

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

func sampleIntent() sandboxstart.LaunchIntent {
	return sandboxstart.LaunchIntent{Want: wire.LaunchRequirements{SpecDigest: sha256Hex([]byte("sample"))}}
}

func sampleBinding(t *testing.T) wire.LaunchBinding {
	return launchBinding(launchrec.Verified{Record: firstLeadRecord(t)})
}

func TestLaunchLink(t *testing.T) {
	b, intent := sampleBinding(t), sampleIntent()
	link := newStartLink(-1, hookport.Managed{}, nil, activation.Verified{}, b, intent)
	defer link.Close()
	link.proofOpens = func(activation.Verified) bool { return true }
	link.proven(serve.ProvenProof)
	link.proven(serve.ProvenAgreement)
	stale := b
	stale.Epoch++
	link.launch.Agreed(stale, intent.Want, "sample")
	link.launch.Agreed(b, intent.Want, "substitution")
	select {
	case <-link.opened:
		t.Fatal("opened without matching launch evidence")
	default:
	}
	link.launch.Agreed(b, intent.Want, "sample")
	select {
	case <-link.opened:
	default:
		t.Fatal("missing agreement")
	}
	first := link.launch.Evidence()
	link.launch.Agreed(stale, intent.Want, "sample")
	link.proven(serve.ProvenProof)
	if first == (sandboxstart.LaunchEvidence{}) || first != link.launch.Evidence() {
		t.Fatal("lost or replaced the first agreement")
	}
}

// oneDial models the starter's sole connection without a host socket.
type oneDial struct {
	net.Listener
	conn net.Conn
}

func (l *oneDial) Accept() (net.Conn, error) {
	if l.conn == nil {
		return nil, net.ErrClosed
	}
	c := l.conn
	l.conn = nil
	return c, nil
}

func TestLaunchLinkAdmission(t *testing.T) {
	for _, mode := range []string{"early", "published", "failed then retried", "shutdown", "timeout"} {
		t.Run(mode, func(t *testing.T) {
			b, intent := sampleBinding(t), sampleIntent()
			synctest.Test(t, func(t *testing.T) {
				link := newStartLink(-1, hookport.Managed{}, nil, activation.Verified{}, b, intent)
				defer link.Close()
				now := time.Now()
				var finish func()
				if mode != "early" {
					finish = link.launch.BeginACK(now.Add(time.Second))
				}
				starter, holder := net.Pipe()
				defer starter.Close()
				go link.acceptLoop(&oneDial{conn: holder})
				synctest.Wait()
				if mode != "early" {
					// No bytes and no handoff until the validated ACK resolves.
					if err := starter.SetReadDeadline(now.Add(time.Second)); err != nil {
						t.Fatalf("lost dial during publication: %v", err)
					}
					select {
					case <-link.incoming:
						t.Fatal("handed off before publication")
					default:
					}
				}
				switch mode {
				case "published":
					link.launch.Agreed(b, intent.Want, "sample")
					finish()
					ctx, cancel := context.WithTimeout(context.Background(), time.Second)
					defer cancel()
					c, err := link.Accept(ctx)
					if err != nil || c.(*linkConn).Conn != holder {
						t.Fatalf("lost the only dial: %v", err)
					}
					c.Close()
				case "failed then retried":
					finish()
					retry := link.launch.BeginACK(now.Add(time.Second))
					link.launch.Agreed(b, intent.Want, "sample")
					retry()
				case "shutdown":
					link.Close()
					defer finish()
				case "timeout":
					time.Sleep(time.Second)
					defer finish()
				}
				synctest.Wait()
				if mode != "timeout" && !time.Now().Equal(now) {
					t.Fatal("waited for the deadline")
				}
				if err := starter.SetReadDeadline(time.Now()); !errors.Is(err, io.ErrClosedPipe) {
					t.Fatalf("dial still held: %v", err)
				}
			})
		})
	}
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
	r.link = newStartLink(fd, hookport.Managed{UID: testWorkloadUID, GID: testWorkloadGID, Unit: unit}, r.peers, activation.Verified{}, sampleBinding(t), sampleIntent())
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

func TestStrictAdmittedUnixGate(t *testing.T) {
	r := newLinkRig(t)
	r.link.launch.Agreed(sampleBinding(t), sampleIntent().Want, "sample")
	for _, deny := range []bool{true, false} {
		r.peers.setDeny(deny)
		d := r.dial()
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		c, err := r.link.Accept(ctx)
		cancel()
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		gate := c.(syscall.Conn)
		if raw, err := gate.SyscallConn(); raw != nil || err != errNotAdmitted {
			t.Fatal("socket exposed before admission", err)
		}
		if (c.Admit() != nil) != deny {
			t.Fatal("unexpected admission decision")
		}
		raw, err := gate.SyscallConn()
		if deny {
			if raw != nil || err != errNotAdmitted {
				t.Fatal("refused socket exposed", err)
			}
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		var writeErr error
		if err := raw.Control(func(fd uintptr) {
			_, writeErr = unix.Write(int(fd), []byte{42})
		}); err != nil || writeErr != nil {
			t.Fatal("cannot use admitted gate", err, writeErr)
		}
		d.SetReadDeadline(time.Now().Add(5 * time.Second))
		var b [1]byte
		if _, err := io.ReadFull(d, b[:]); err != nil || b[0] != 42 {
			t.Fatal("wrong gate", err)
		}
	}
}

func TestStrictAdmittedNonUnix(t *testing.T) {
	// Even a connection advertising syscall.Conn must be a UnixConn.
	type rawGate interface{ syscall.Conn }
	type other struct {
		net.Conn
		rawGate
	}
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	c := &linkConn{Conn: other{a, nil}}
	c.admitted.Store(true)
	if raw, err := c.SyscallConn(); raw != nil || err == nil {
		t.Fatal("non-Unix connection exposed")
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
			if c.open {
				// Only a link without a spec expectation may use the waiver.
				proof := newStartLink(-1, hookport.Managed{}, nil, activation.Verified{}, sampleBinding(t), sandboxstart.LaunchIntent{})
				proof.proven(serve.ProvenProof)
				select {
				case <-proof.opened:
				default:
					t.Error("the waived proof did not open the link")
				}
			}
			r.link.proven(serve.ProvenProof)
			r.link.proven(serve.ProvenAgreement)
			if r.isOpen() {
				t.Errorf("%s: a notification without spec bytes opened the link", c.name)
			}
			r.link.launch.Agreed(sampleBinding(t), sampleIntent().Want, "sample")
			r.link.launch.Agreed(sampleBinding(t), sampleIntent().Want, "sample")
			if !r.isOpen() {
				t.Errorf("%s: the agreement did not open the link", c.name)
			}
		}
	})
	t.Run("AdmittedBeforeAnyByte", func(t *testing.T) {
		r := newLinkRig(t)
		r.link.launch.Agreed(sampleBinding(t), sampleIntent().Want, "sample")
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

// canaryHost is the holder's real host with a canary that the test only
// records.
type canaryHost struct {
	sandboxstart.HolderHost
	r *srig
}

func (h canaryHost) NewCanary() (*assert.Canary, error) { h.r.note("canary"); return nil, nil }

type listenCall struct {
	folder, name string
	m            hookport.Managed
}

// srig runs the holder past the release seam: it plays the launcher's end of
// the carrier, owns the terminal's pair, sends the stop signals, and stands
// in for the service, start.sock's parent rule, the peers, the filter and
// RunHolder, recording what each was given and in which order.
type srig struct {
	*mfix
	carrier       *carrierRig
	master, slave *os.File
	sigc          chan os.Signal
	peers         *fakePeers
	srv           *fakeServer
	hookFD        int
	exit          chan int
	secret        [32]byte
	started       chan net.Conn
	// set before begin
	release     sandboxstart.Releaser
	refusedWait time.Duration
	start       func(r *srig, ctx context.Context, cfg sandboxstart.HolderConfig) (sandboxstart.HolderStarted, error)
	waitEnd     func(*sandboxstart.StarterConn) (startwire.End, error)
	// serveEndsWithSession makes the fake server's Serve also return when
	// the session is done, as the real one does.
	serveEndsWithSession bool
	// listened, when set, wraps the listener the listen seam binds.
	listened func(net.Listener) net.Listener
	// recorded
	mu       sync.Mutex
	order    []string
	scfg     *session.Config
	vcfg     serve.Config
	vsecret  []byte
	listens  []listenCall
	hcfg     *sandboxstart.HolderConfig
	releases []releaseContext
}

func newSRig(t *testing.T, f *mfix) *srig {
	t.Helper()
	r := &srig{mfix: f, carrier: newCarrierRig(t), sigc: make(chan os.Signal, 4), exit: make(chan int, 1),
		secret: testSecret, started: make(chan net.Conn, 1), release: &fakeReleaser{}, refusedWait: time.Millisecond}
	r.waitEnd = func(s *sandboxstart.StarterConn) (startwire.End, error) {
		_, err := io.ReadAll(s)
		return startwire.End{}, err
	}
	r.srv = &fakeServer{note: r.note, phase: wire.StartWaiting, serving: make(chan struct{}), returned: make(chan struct{}), stop: make(chan struct{})}
	r.master, r.slave = openPTY(t)
	wl, err := f.base.WorkloadName()
	if err != nil {
		t.Fatal(err)
	}
	r.peers = &fakePeers{uid: testWorkloadUID, cgroup: path.Join(path.Dir(f.ownCgroup()), wl)}
	if r.hookFD, err = unix.Open(f.hookDir, unix.O_PATH|unix.O_DIRECTORY|unix.O_CLOEXEC, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { unix.Close(r.hookFD) })
	old := managedRelease
	managedRelease = func(rc releaseContext) sandboxstart.Releaser {
		r.note("release")
		r.mu.Lock()
		r.releases = append(r.releases, rc)
		r.mu.Unlock()
		return r.release
	}
	t.Cleanup(func() { managedRelease = old })
	f.tweak = func(d *deps) {
		d.signals = func() (<-chan os.Signal, func()) { r.note("signals"); return r.sigc, func() {} }
		d.build = func() (buildid.Identity, error) { return buildid.Identity{Module: "ataniq", Version: "(devel)"}, nil }
		d.tweakSession = func(c *session.Config) {
			cp := *c
			r.mu.Lock()
			r.scfg = &cp
			r.mu.Unlock()
			c.StreamWait = 50 * time.Millisecond // the holder closes a terminal the test keeps open
		}
		m := &d.managed
		if proofOpensStart == nil || !proofOpensStart(*f.act.Verified) {
			m.intent = sampleIntent()
		}
		m.carrier, m.handoffWait, m.peers, m.refusedWait, m.waitEnd = r.carrier.carrier, 10*time.Second, r.peers, r.refusedWait, r.waitEnd
		m.host = func(rule managedprovision.Rule) sandboxstart.HolderHost {
			return canaryHost{HolderHost: sandboxstart.NewHolderHost(rule), r: r}
		}
		m.listen = func(folder, name string, mg hookport.Managed) (net.Listener, error) {
			r.note("listen")
			r.mu.Lock()
			r.listens = append(r.listens, listenCall{folder, name, mg})
			r.mu.Unlock()
			ln, err := net.Listen("unix", r.sockPath())
			if err == nil {
				ln.(*net.UnixListener).SetUnlinkOnClose(false) // as the hook port's file listener
				if r.listened != nil {
					ln = r.listened(ln)
				}
			}
			return ln, err
		}
		m.filter = func() error { r.note("filter"); return nil }
		m.newServer = func(c serve.Config) (managedServer, error) {
			r.note("newServer")
			r.mu.Lock()
			r.vcfg, r.vsecret = c, bytes.Clone(c.LaunchAuth.Secret)
			r.mu.Unlock()
			if r.serveEndsWithSession {
				r.srv.mu.Lock()
				r.srv.session = c.Session.Done()
				r.srv.mu.Unlock()
			}
			return r.srv, nil
		}
		m.runHolder = func(ctx context.Context, cfg sandboxstart.HolderConfig) (sandboxstart.HolderStarted, error) {
			r.note("RunHolder")
			r.mu.Lock()
			r.hcfg = &cfg
			r.mu.Unlock()
			if r.start == nil {
				return refuseStart(cfg, wire.StartGateSilent)
			}
			return r.start(r, ctx, cfg)
		}
	}
	return r
}

// refuseStart is a fake RunHolder's refusal: the phase refused, the link
// closed, and the merged refusal type.
func refuseStart(cfg sandboxstart.HolderConfig, reason wire.StartReason) (sandboxstart.HolderStarted, error) {
	cfg.Status.Set(wire.StartStatus{Phase: wire.StartRefused, Reason: reason})
	cfg.Link.Close()
	return sandboxstart.HolderStarted{}, &sandboxstart.ManagedError{Reason: reason, Step: "test", Err: errors.New("refused by the test")}
}

func (r *srig) note(s string) { r.mu.Lock(); r.order = append(r.order, s); r.mu.Unlock() }

func (r *srig) calls() []string { r.mu.Lock(); defer r.mu.Unlock(); return slices.Clone(r.order) }

func (r *srig) called(s string) int {
	n := 0
	for _, c := range r.calls() {
		if c == s {
			n++
		}
	}
	return n
}

func (r *srig) config() serve.Config { r.mu.Lock(); defer r.mu.Unlock(); return r.vcfg }

// The other recorded fields, each read under the rig's lock as a copy: of the
// bytes, of the listen calls, of the seam calls' slice (which the recorder only
// appends to, so the elements it holds never change), and of the pointers the
// recorders set once.
func (r *srig) givenSecret() []byte { r.mu.Lock(); defer r.mu.Unlock(); return bytes.Clone(r.vsecret) }

func (r *srig) binds() []listenCall { r.mu.Lock(); defer r.mu.Unlock(); return slices.Clone(r.listens) }

func (r *srig) seamCalls() []releaseContext { r.mu.Lock(); defer r.mu.Unlock(); return r.releases }

func (r *srig) ranWith() *sandboxstart.HolderConfig { r.mu.Lock(); defer r.mu.Unlock(); return r.hcfg }

func (r *srig) sessionConfig() *session.Config { r.mu.Lock(); defer r.mu.Unlock(); return r.scfg }

// sockPath names start.sock through the test's descriptor of the hook folder,
// so that the path's length never matters.
func (r *srig) sockPath() string {
	return fmt.Sprintf("/proc/self/fd/%d/%s", r.hookFD, hookport.StartSocket)
}

// begin runs the holder in a goroutine; ended takes its exit status.
func (r *srig) begin() { go func() { r.exit <- r.run(r.lineArgs()...) }() }

func (r *srig) ended() int {
	r.t.Helper()
	select {
	case c := <-r.exit:
		return c
	case <-time.After(20 * time.Second):
		r.t.Fatal("the holder did not end")
	}
	return -1
}

// running says the holder has not returned yet.
func (r *srig) running() bool {
	select {
	case c := <-r.exit:
		r.exit <- c
		return false
	default:
		return true
	}
}

// stillServing requires that the holder still watches its signals: a SIGHUP,
// which changes nothing, is taken on the rig's unbuffered channel, and the
// holder has not returned.
func (r *srig) stillServing() {
	r.t.Helper()
	select {
	case r.sigc <- syscall.SIGHUP:
	case c := <-r.exit:
		r.t.Fatalf("the holder ended with %d: %q", c, r.stderr())
	}
	if !r.running() {
		r.t.Fatal("the holder ended")
	}
}

// handoff plays the launcher: the ready, then the secret and the master.
func (r *srig) handoff() {
	r.t.Helper()
	r.carrier.awaitReady()
	if err := launchhandoff.SendHandoff(r.carrier.launcher, &r.secret, r.master); err != nil {
		r.t.Fatal(err)
	}
}

// serving runs the holder through the handoff to its service.
func (r *srig) serving() {
	r.t.Helper()
	r.begin()
	r.handoff()
	select {
	case <-r.srv.serving:
	case c := <-r.exit:
		r.t.Fatalf("the holder ended with %d before it served: %q", c, r.stderr())
	case <-time.After(20 * time.Second):
		r.t.Fatal("the holder does not serve")
	}
}

// open is the daemon proven by kind.
func (r *srig) open(kind serve.ProvenKind) {
	c := r.config()
	if kind == serve.ProvenAgreement {
		finish := c.LaunchPending(time.Now().Add(serve.DefaultHandshakeTimeout))
		c.LaunchAgreed(c.LaunchAuth.Binding, c.Launch, "sample")
		finish()
	}
	c.DaemonProven(kind)
}

func (r *srig) dial() net.Conn {
	r.t.Helper()
	c, err := net.Dial("unix", r.sockPath())
	if err != nil {
		r.t.Fatal(err)
	}
	r.t.Cleanup(func() { c.Close() })
	return c
}

// signal sends s to the holder, unless it has ended.
func (r *srig) signal(s os.Signal) {
	select {
	case r.sigc <- s:
	case c := <-r.exit:
		r.exit <- c
	}
}

// closedWithNoByte dials start.sock and requires end of file and no byte.
func (r *srig) closedWithNoByte() {
	r.t.Helper()
	c := r.dial()
	c.SetReadDeadline(time.Now().Add(20 * time.Second)) // a bound for a failure, never the proof
	b, err := io.ReadAll(c)
	if err != nil || len(b) != 0 {
		r.t.Errorf("a dial read %d bytes, %v; want end of file and none", len(b), err)
	}
}

// endedWith requires the holder's end: the exit code and, unless line is "",
// one refusal line of the code line that says substr; with line "" no output.
func (r *srig) endedWith(code int, line, substr string) {
	r.t.Helper()
	if got := r.ended(); got != code {
		r.t.Errorf("exit %d, want %d; stderr %q", got, code, r.stderr())
	}
	out := r.stderr()
	if line == "" && out != "" || line != "" && (!strings.HasPrefix(out, "ataniq-holder: refused: "+line+": ") || strings.Count(out, "\n") != 1 || !strings.Contains(out, substr)) {
		r.t.Errorf("stderr %q, want one line of %q that says %q", out, line, substr)
	}
}

// stopped stops a holder that has not started and requires its end.
func (r *srig) stopped() {
	r.t.Helper()
	r.signal(syscall.SIGTERM)
	r.endedWith(exitRefuse, codeStartRefused, "stopped")
}

// hookEntries lists the hook folder.
func (r *srig) hookEntries() []string {
	r.t.Helper()
	ents, err := os.ReadDir(r.hookDir)
	if err != nil {
		r.t.Fatal(err)
	}
	var out []string
	for _, e := range ents {
		out = append(out, e.Name())
	}
	return out
}

// events reads the event log of the launch.
func (r *srig) events() []eventlog.Event {
	r.t.Helper()
	evs, err := eventlog.Read(r.stateDir)
	if err != nil {
		r.t.Fatal(err)
	}
	return evs
}

// managedServeCases are TestManagedHolder's cases past the release seam,
// with the release seam of the test: each sets managedRelease and puts it back.
func managedServeCases(t *testing.T) {
	// The seam is empty for every case of the fixture (newMHostIn empties both
	// seams): the run ends at it, before the carrier or a socket is touched;
	// and a nil value it gives is no value.
	t.Run("EmptySeamIsNotReady", func(t *testing.T) {
		f := newMFix(t)
		if f.underTag(f.lineArgs()...) {
			return
		}
		rig := newCarrierRig(t)
		f.tweak = func(d *deps) { d.managed.carrier = rig.carrier }
		f.refusedWith(codeNotReady, f.lineArgs()...)
		if rig.taken != 0 {
			t.Error("the carrier was taken")
		}
		if f.stderr() != f.notReady() {
			t.Errorf("stderr %q, want %q", f.stderr(), f.notReady())
		}
		rig.noReady()
		var nilPtr *fakeReleaser
		for name, rel := range map[string]sandboxstart.Releaser{"a nil interface": nil, "a nil pointer": nilPtr} {
			t.Run(name, func(t *testing.T) {
				r := newSRig(t, newMFix(t))
				r.release = rel
				r.begin()
				r.handoff()
				r.endedWith(exitRefuse, codeNotReady, managedNotReadyText)
				if r.stderr() != r.notReady() {
					t.Errorf("stderr %q, want %q", r.stderr(), r.notReady())
				}
				for _, s := range []string{"listen", "newServer", "filter", "canary"} {
					if r.called(s) != 0 {
						t.Errorf("%s was called", s)
					}
				}
				if len(r.hookEntries()) != 0 {
					t.Errorf("the hook folder holds %v", r.hookEntries())
				}
			})
		}
	})

	t.Run("HandoffRefusals", func(t *testing.T) {
		for _, c := range handoffFaults() {
			t.Run(c.name, func(t *testing.T) {
				f := newMFix(t)
				if f.underTag(f.lineArgs()...) {
					return
				}
				r := newSRig(t, f)
				fds := c.descriptors(t)
				if c.closeFirst {
					r.carrier.launcher.Close()
				}
				before := openFDs(t)
				r.begin()
				if !c.closeFirst {
					r.carrier.awaitReady()
					if c.closeAfter {
						r.carrier.launcher.Close()
						before--
					} else {
						r.carrier.sendRaw(c.data, fds...)
					}
				}
				r.endedWith(exitRefuse, codeLaunchHandoff, "")
				if strings.Contains(r.stderr(), string(r.secret[:8])) || strings.Contains(r.stderr(), hex.EncodeToString(r.secret[:4])) {
					t.Errorf("the refusal holds the secret: %q", r.stderr())
				}
				if ents, _ := os.ReadDir(r.stateDir); len(ents) != 0 || len(r.hookEntries()) != 0 {
					t.Errorf("state/ holds %v and the hook folder %v", ents, r.hookEntries())
				}
				// The rig's copy of the holder's end went with the seam.
				if after := openFDs(t); after != before-1 {
					t.Errorf("descriptors: %d before, %d after, want %d", before, after, before-1)
				}
			})
		}
	})

	t.Run("NotDumpableBeforeReady", func(t *testing.T) {
		f := newMFix(t)
		if f.underTag(f.lineArgs()...) {
			return
		}
		r := newSRig(t, f)
		r.begin()
		r.carrier.awaitReady()
		if len(f.dumpable) != 1 || f.dumpable[0] {
			t.Errorf("when the ready came the dumpable calls were %v, want one with false", f.dumpable)
		}
		r.carrier.launcher.Close()
		r.endedWith(exitRefuse, codeLaunchHandoff, "")
	})

	t.Run("PtraceScopeBelowTwoSendsNoReady", func(t *testing.T) {
		for _, scope := range []string{"0", "1", "1\n", "2x", "22", "", "missing", "2\n", "3"} {
			t.Run(fmt.Sprintf("%q", scope), func(t *testing.T) {
				f := newMFix(t)
				if f.underTag(f.lineArgs()...) {
					return
				}
				r := newSRig(t, f)
				if scope == "missing" {
					os.Remove(f.scope)
				} else {
					f.writeFile(f.scope, []byte(scope), 0o644)
				}
				r.begin()
				if scope == "2\n" || scope == "3" {
					r.carrier.awaitReady()
					r.carrier.launcher.Close()
					r.endedWith(exitRefuse, codeLaunchHandoff, "no well-formed handoff")
					return
				}
				r.endedWith(exitRefuse, codeLaunchHandoff, "ptrace floor")
				r.carrier.noReady()
			})
		}
	})

	t.Run("NoHandoffInTimeRefused", func(t *testing.T) {
		f := newMFix(t)
		if f.underTag(f.lineArgs()...) {
			return
		}
		r := newSRig(t, f)
		tw := f.tweak
		f.tweak = func(d *deps) { tw(d); d.managed.handoffWait = 20 * time.Millisecond }
		r.begin()
		r.carrier.awaitReady()
		// The test waits on run's return, not on a clock.
		r.endedWith(exitRefuse, codeLaunchHandoff, "no well-formed handoff")
	})

	t.Run("StateSaysManagedAndTheLaunch", func(t *testing.T) {
		f := newMFix(t)
		if f.underTag(f.lineArgs()...) {
			return
		}
		r := newSRig(t, f)
		r.serving()
		r.open(serve.ProvenAgreement)
		r.endedWith(exitRefuse, codeStartRefused, "gate-silent")
		b, err := os.ReadFile(filepath.Join(f.stateDir, StateFileName))
		if err != nil {
			t.Fatal(err)
		}
		var st map[string]any
		if err := json.Unmarshal(b, &st); err != nil {
			t.Fatal(err)
		}
		launch, _ := st["launch"].(map[string]any)
		in := inputsRuntime(t, f.inputs)
		if st["managed"] != true || st["scratch"] != false || launch["intent"] != f.base.LaunchIntent ||
			launch["role_epoch"] != float64(f.base.RoleEpoch) || st["runtime"] != in[0] || st["runtime_version"] != in[1] ||
			st["role"] != f.base.Role || st["agent"] != "" {
			t.Errorf("holder.json is %s", b)
		}
		for _, k := range []string{"canary", "waiver", "profile_version", "sandbox_started", "start_notes"} {
			if _, ok := st[k]; ok {
				t.Errorf("holder.json has %s", k)
			}
		}
		found := false
		for _, e := range r.events() {
			found = found || e.Event == eventlog.EventStart && e.Role == f.base.Role && e.Epoch == fmt.Sprint(f.base.RoleEpoch)
		}
		if !found {
			t.Error("the event log has no start event of the record's role and epoch")
		}
	})

	t.Run("NoSecretInStateOrEvents", func(t *testing.T) {
		marker := [32]byte(bytes.Repeat([]byte{0xa5}, 32))
		for _, how := range []string{"stopped", "refused", "released"} {
			t.Run(how, func(t *testing.T) {
				f := newMFix(t)
				if f.underTag(f.lineArgs()...) {
					return
				}
				r := newSRig(t, f)
				r.secret = marker
				if how == "released" {
					r.start, r.serveEndsWithSession = releaseStart, true
				}
				r.serving()
				if how == "stopped" {
					r.signal(syscall.SIGTERM)
				} else {
					r.open(serve.ProvenAgreement)
				}
				if how == "released" {
					starterOf(t, r)
					r.slave.Close()
				}
				r.ended()
				forms := []string{string(marker[:]), hex.EncodeToString(marker[:]), strings.ToUpper(hex.EncodeToString(marker[:])),
					base64.StdEncoding.EncodeToString(marker[:]), base64.URLEncoding.EncodeToString(marker[:])}
				texts := []string{r.stderr()}
				for _, p := range allPaths(t, f.root) {
					if fi, err := os.Lstat(p); err == nil && fi.Mode().IsRegular() {
						b, _ := os.ReadFile(p)
						texts = append(texts, string(b))
					}
				}
				for _, e := range r.events() {
					b, _ := json.Marshal(e)
					texts = append(texts, string(b))
				}
				for _, s := range texts {
					for _, form := range forms {
						if strings.Contains(s, form) {
							t.Errorf("the secret is in %.80q", s)
						}
					}
				}
				if !bytes.Equal(r.givenSecret(), marker[:]) {
					t.Error("the service was not given the handed secret")
				}
			})
		}
	})

	// The slice the service was given is the holder's own array: the clone at
	// New is the handed secret, and from New's return on (at listen and
	// inside RunHolder, both before the holder's drop) the array is zero.
	t.Run("SecretClearedBeforeTheStart", func(t *testing.T) {
		f := newMFix(t)
		if f.underTag(f.lineArgs()...) {
			return
		}
		r := newSRig(t, f)
		marker := [32]byte(bytes.Repeat([]byte{0xa5}, 32))
		r.secret = marker
		var atListen, atRun []byte
		tw := f.tweak
		f.tweak = func(d *deps) {
			tw(d)
			listen := d.managed.listen
			d.managed.listen = func(folder, name string, m hookport.Managed) (net.Listener, error) {
				atListen = bytes.Clone(r.config().LaunchAuth.Secret)
				return listen(folder, name, m)
			}
		}
		r.start = func(r *srig, ctx context.Context, cfg sandboxstart.HolderConfig) (sandboxstart.HolderStarted, error) {
			atRun = bytes.Clone(r.config().LaunchAuth.Secret)
			return refuseStart(cfg, wire.StartGateSilent)
		}
		r.serving()
		r.open(serve.ProvenAgreement)
		r.endedWith(exitRefuse, codeStartRefused, "gate-silent")
		if !bytes.Equal(r.givenSecret(), marker[:]) {
			t.Error("the service was not given the handed secret")
		}
		zero := make([]byte, 32)
		if !bytes.Equal(atListen, zero) {
			t.Errorf("at listen the holder's secret array is %x", atListen)
		}
		if !bytes.Equal(atRun, zero) {
			t.Errorf("inside RunHolder the holder's secret array is %x", atRun)
		}
		if n := r.called("RunHolder"); n != 1 {
			t.Errorf("RunHolder was called %d times", n)
		}
	})

	// A planted entry of state/ after the ready is refused before anything is
	// written there and before anything is made.
	t.Run("StateRecheckedBeforeTheEventLog", func(t *testing.T) {
		for _, c := range []struct{ how, name, data string }{
			{"a file", "planted", "test bytes\n"},
			{"an event log", eventlog.FileName, "{\"test\":1}\n"},
			{"a role lock", managedRoleLock, ""},
			{"a symbolic link", "planted", ""},
		} {
			t.Run(c.how, func(t *testing.T) {
				f := newMFix(t)
				if f.underTag(f.lineArgs()...) {
					return
				}
				r := newSRig(t, f)
				p := filepath.Join(f.stateDir, c.name)
				r.begin()
				r.carrier.awaitReady()
				var err error
				if c.how == "a symbolic link" {
					err = os.Symlink("test-target", p)
				} else {
					err = os.WriteFile(p, []byte(c.data), 0o600)
				}
				if err != nil {
					t.Fatal(err)
				}
				if err := launchhandoff.SendHandoff(r.carrier.launcher, &r.secret, r.master); err != nil {
					t.Fatal(err)
				}
				r.endedWith(exitRefuse, codeStateFolder, "the state folder: is not empty")
				if c.how == "a symbolic link" {
					if got, err := os.Readlink(p); err != nil || got != "test-target" {
						t.Errorf("the planted link reads %q, %v", got, err)
					}
				} else if fi, err := os.Lstat(p); err != nil || !fi.Mode().IsRegular() {
					t.Errorf("the planted file is %v, %v", fi, err)
				} else if b, _ := os.ReadFile(p); string(b) != c.data {
					t.Errorf("the planted file holds %q", b)
				}
				if ents, err := os.ReadDir(f.stateDir); err != nil || len(ents) != 1 || ents[0].Name() != c.name {
					t.Errorf("state/ holds %v, %v", ents, err)
				}
				for _, s := range []string{"release", "newServer", "listen", "filter", "RunHolder"} {
					if r.called(s) != 0 {
						t.Errorf("%s was called", s)
					}
				}
				if e := r.hookEntries(); len(e) != 0 {
					t.Errorf("the hook folder holds %v", e)
				}
			})
		}
	})

	// A start.sock that fails the check after binding is removed when it is a
	// socket, and any other entry is left.
	t.Run("StartSockCheckFailureLeavesNoSocket", func(t *testing.T) {
		for _, how := range []string{"stat fails", "not a socket"} {
			t.Run(how, func(t *testing.T) {
				f := newMFix(t)
				if f.underTag(f.lineArgs()...) {
					return
				}
				r := newSRig(t, f)
				p := filepath.Join(f.hookDir, hookport.StartSocket)
				tw := f.tweak
				f.tweak = func(d *deps) {
					tw(d)
					if how == "stat fails" {
						d.managed.gateStat = func(int, string, *unix.Stat_t) error { return errors.New("the test's stat fails") }
						return
					}
					listen := d.managed.listen
					d.managed.listen = func(folder, name string, m hookport.Managed) (net.Listener, error) {
						ln, err := listen(folder, name, m)
						if err == nil {
							if err := os.Remove(p); err != nil {
								t.Error(err)
							}
							if err := os.WriteFile(p, []byte("test"), 0o600); err != nil {
								t.Error(err)
							}
						}
						return ln, err
					}
				}
				r.begin()
				r.handoff()
				r.endedWith(exitRefuse, codeManagedSetup, "start.sock is not the socket the holder bound; nothing was started")
				if how == "stat fails" {
					if e := r.hookEntries(); len(e) != 0 {
						t.Errorf("the hook folder holds %v", e)
					}
				} else if fi, err := os.Lstat(p); err != nil || !fi.Mode().IsRegular() || len(r.hookEntries()) != 1 {
					t.Errorf("start.sock is %v, %v; the hook folder holds %v", fi, err, r.hookEntries())
				} else if b, _ := os.ReadFile(p); string(b) != "test" {
					t.Errorf("start.sock holds %q", b)
				}
				for _, s := range []string{"canary", "filter", "serve", "RunHolder"} {
					if r.called(s) != 0 {
						t.Errorf("%s was called", s)
					}
				}
			})
		}
	})

	t.Run("StartSockOnlyAfterAgreement", func(t *testing.T) {
		f := newMFix(t)
		if f.underTag(f.lineArgs()...) {
			return
		}
		r := newSRig(t, f)
		got := make(chan byte, 1)
		r.start = func(r *srig, ctx context.Context, cfg sandboxstart.HolderConfig) (sandboxstart.HolderStarted, error) {
			got <- 0
			c, err := cfg.Link.Accept(ctx)
			if err == nil && c.Admit() == nil {
				c.Write([]byte{7})
				c.Close()
			}
			return refuseStart(cfg, wire.StartGateSilent)
		}
		r.serving()
		r.closedWithNoByte()
		r.open(serve.ProvenProof)
		r.closedWithNoByte()
		if r.called("RunHolder") != 0 {
			t.Fatal("RunHolder was called before the agreement")
		}
		r.open(serve.ProvenAgreement)
		<-got
		if b, err := io.ReadAll(r.dial()); err != nil || !bytes.Equal(b, []byte{7}) {
			t.Errorf("the dial after the agreement read %v, %v; want the start's byte", b, err)
		}
		r.endedWith(exitRefuse, codeStartRefused, "gate-silent")
		if r.called("RunHolder") != 1 {
			t.Errorf("RunHolder was called %d times", r.called("RunHolder"))
		}
	})

	t.Run("ProofAloneOpensNothing", func(t *testing.T) {
		for _, name := range []string{"nil", "false"} {
			t.Run(name, func(t *testing.T) {
				f := newMFix(t)
				if f.underTag(f.lineArgs()...) {
					return
				}
				setProofOpens(t, name == "false", false)
				r := newSRig(t, f)
				r.serving()
				r.open(serve.ProvenProof)
				r.closedWithNoByte()
				r.signal(syscall.SIGTERM)
				r.endedWith(exitRefuse, codeStartRefused, "stopped")
				if p := r.srv.startPhase(); r.called("RunHolder") != 0 || p != wire.StartWaiting {
					t.Errorf("RunHolder called %d times, phase %s", r.called("RunHolder"), p)
				}
			})
		}
		t.Run("true", func(t *testing.T) {
			f := newMFix(t)
			if f.underTag(f.lineArgs()...) {
				return
			}
			setProofOpens(t, true, true)
			r := newSRig(t, f)
			r.serving()
			r.open(serve.ProvenProof)
			r.endedWith(exitRefuse, codeStartRefused, "gate-silent")
			if r.called("RunHolder") != 1 {
				t.Errorf("RunHolder was called %d times", r.called("RunHolder"))
			}
		})
	})

	t.Run("TwoConnectionsInOrderAndNoThird", func(t *testing.T) {
		f := newMFix(t)
		if f.underTag(f.lineArgs()...) {
			return
		}
		r := newSRig(t, f)
		step, closed := make(chan struct{}), make(chan struct{})
		r.start = func(r *srig, ctx context.Context, cfg sandboxstart.HolderConfig) (sandboxstart.HolderStarted, error) {
			for i := byte(1); i <= 2; i++ {
				step <- struct{}{}
				c, err := cfg.Link.Accept(ctx)
				if err != nil || c.Admit() != nil {
					t.Errorf("connection %d: %v", i, err)
					return refuseStart(cfg, wire.StartStarterRefused)
				}
				c.Write([]byte{i})
				defer c.Close()
			}
			r.peers.setDeny(true)
			step <- struct{}{}
			if c, err := cfg.Link.Accept(ctx); err != nil {
				t.Errorf("the third connection: %v", err)
			} else {
				if c.Admit() == nil {
					t.Error("a peer the reader refuses was admitted")
				}
				if _, err := c.Write([]byte{9}); err == nil {
					t.Error("a byte was written to a connection that was not admitted")
				}
				c.Close()
			}
			cfg.Link.Close()
			if _, err := cfg.Link.Accept(ctx); err == nil {
				t.Error("Accept after Close gave a connection")
			}
			close(closed)
			return refuseStart(cfg, wire.StartGateSilent)
		}
		r.serving()
		r.open(serve.ProvenAgreement)
		var conns []net.Conn
		for range 3 {
			<-step
			conns = append(conns, r.dial())
		}
		for i, c := range conns[:2] {
			b := make([]byte, 1)
			if _, err := io.ReadFull(c, b); err != nil || b[0] != byte(i+1) {
				t.Errorf("dial %d read %v, %v", i+1, b, err)
			}
		}
		<-closed
		if c, err := net.Dial("unix", r.sockPath()); err == nil {
			c.Close()
			t.Error("a third dial after Close connected")
		}
		r.endedWith(exitRefuse, codeStartRefused, "gate-silent")
	})

	t.Run("StartSockUnlinkedAfterTheGate", func(t *testing.T) {
		for _, replaced := range []bool{false, true} {
			t.Run(fmt.Sprintf("replaced %v", replaced), func(t *testing.T) {
				f := newMFix(t)
				if f.underTag(f.lineArgs()...) {
					return
				}
				r := newSRig(t, f)
				r.start = func(r *srig, ctx context.Context, cfg sandboxstart.HolderConfig) (sandboxstart.HolderStarted, error) {
					if replaced {
						os.Remove(filepath.Join(f.hookDir, hookport.StartSocket))
						ln, err := net.Listen("unix", r.sockPath())
						if err != nil {
							t.Error(err)
							return refuseStart(cfg, wire.StartGateSilent)
						}
						ln.(*net.UnixListener).SetUnlinkOnClose(false)
						defer ln.Close()
					}
					if err := cfg.Link.Close(); err != nil {
						t.Errorf("Close: %v", err)
					}
					gone, err := cfg.Link.Gone()
					if err != nil || gone == replaced || (len(r.hookEntries()) == 1) != replaced {
						t.Errorf("after Close: gone %v, %v, entries %v", gone, err, r.hookEntries())
					}
					if err := cfg.Link.Close(); err != nil {
						t.Errorf("a second Close: %v", err)
					}
					return refuseStart(cfg, wire.StartGateSilent)
				}
				r.serving()
				r.open(serve.ProvenAgreement)
				r.endedWith(exitRefuse, codeStartRefused, "gate-silent")
			})
		}
	})

	t.Run("BindsNoHookSocket", func(t *testing.T) {
		f := newMFix(t)
		if f.underTag(f.lineArgs()...) {
			return
		}
		r := newSRig(t, f)
		r.serving()
		if e := r.hookEntries(); len(e) != 1 || e[0] != hookport.StartSocket {
			t.Errorf("while serving the hook folder holds %v", e)
		}
		r.stopped()
		listens := r.binds()
		if len(listens) != 1 || listens[0].folder != f.hookDir || listens[0].name != hookport.StartSocket {
			t.Fatalf("listen calls %+v", listens)
		}
		m := listens[0].m
		if m.Validate() != nil || m.UID != testWorkloadUID || m.GID != testWorkloadGID || m.Unit != r.peers.cgroup {
			t.Errorf("listen was given %+v", m)
		}
	})

	t.Run("ControlNeedsLaunchAuth", func(t *testing.T) {
		f := newMFix(t)
		if f.underTag(f.lineArgs()...) {
			return
		}
		r := newSRig(t, f)
		r.serving()
		c, secret := r.config(), r.givenSecret()
		want := wire.LaunchBinding{
			Role: f.base.Role, Home: f.base.Key.Home, BindingID: f.base.Holder.BindingID,
			Holder: wire.LaunchHolder{Authority: f.base.Holder.Authority, Store: f.base.Holder.Store, Incarnation: f.base.Holder.Incarnation},
			Epoch:  f.base.RoleEpoch, Intent: f.base.LaunchIntent,
		}
		if c.Enrolled == nil || c.Enrolled.LaunchDir != f.dir || c.Dir != "" || c.DaemonLock != "" || c.LaunchAuth == nil ||
			c.LaunchAuth.Binding != want || want.Validate() != nil || !bytes.Equal(secret, r.secret[:]) ||
			c.DaemonProven == nil || c.StatusServed == nil || c.Lead != f.base.Role || c.Epoch != f.base.RoleEpoch {
			t.Errorf("the service's config is %+v", c)
		}
		// The real service: with the handed secret it gets past the
		// authentication's checks to the enrolled folder (root's, which the
		// test's is not); without LaunchAuth it refuses before anything.
		auth := serve.LaunchAuth{Binding: c.LaunchAuth.Binding, Secret: secret}
		c.LaunchAuth = &auth
		if _, err := serve.New(c); err == nil || strings.Contains(err.Error(), "LaunchAuth") {
			t.Errorf("serve.New refused the launch's authentication: %v", err)
		}
		c.LaunchAuth, c.DaemonProven, c.StatusServed = nil, nil, nil
		if _, err := serve.New(c); err == nil || !strings.Contains(err.Error(), "Config.Enrolled requires Config.LaunchAuth") {
			t.Errorf("serve.New without LaunchAuth: %v", err)
		}
		if _, err := os.Lstat(filepath.Join(f.dir, "ctl")); err == nil {
			t.Error("serve.New made ctl/")
		}
		r.stopped()
	})

	t.Run("StartPhaseInStatus", func(t *testing.T) {
		f := newMFix(t)
		if f.underTag(f.lineArgs()...) {
			return
		}
		r := newSRig(t, f)
		phases := []wire.StartPhase{wire.StartPreparing, wire.StartLaunched, wire.StartReported, wire.StartJudged}
		r.start = func(r *srig, ctx context.Context, cfg sandboxstart.HolderConfig) (sandboxstart.HolderStarted, error) {
			for _, p := range phases {
				if err := cfg.Status.Set(wire.StartStatus{Phase: p}); err != nil {
					t.Errorf("Set %s: %v", p, err)
				}
			}
			n := len(r.events())
			if cfg.Status.Set(wire.StartStatus{Phase: wire.StartPreparing}) == nil || len(r.events()) != n {
				t.Error("a step back was taken or logged")
			}
			served := r.config().StatusServed
			cancelled, cancel := context.WithCancel(ctx)
			cancel()
			served(wire.StartReported)
			if err := cfg.Status.JudgedServed(cancelled); !errors.Is(err, context.Canceled) {
				t.Errorf("JudgedServed after reported: %v", err)
			}
			waiting := make(chan error, 1)
			go func() { waiting <- cfg.Status.JudgedServed(ctx) }()
			served(wire.StartJudged)
			if err := <-waiting; err != nil {
				t.Errorf("JudgedServed served after the call: %v", err)
			}
			if err := cfg.Status.JudgedServed(cancelled); err != nil {
				t.Errorf("JudgedServed served before the call: %v", err)
			}
			return refuseStart(cfg, wire.StartDaemonSilent)
		}
		r.serving()
		r.open(serve.ProvenAgreement)
		r.endedWith(exitRefuse, codeStartRefused, "daemon-silent")
		if want := append(slices.Clone(phases), wire.StartRefused); !slices.Equal(r.srv.startPhases(), want) {
			t.Errorf("the server saw %v, want %v", r.srv.startPhases(), want)
		}
		var states []string
		for _, e := range r.events() {
			if strings.HasPrefix(e.State, "start-") {
				states = append(states, e.State)
			}
		}
		if want := []string{"start-preparing", "start-launched", "start-reported", "start-judged", "start-refused"}; !slices.Equal(states, want) {
			t.Errorf("the event log holds %v, want %v", states, want)
		}
	})

	t.Run("StartsNoProcess", func(t *testing.T) {
		f := newMFix(t)
		if f.underTag(f.lineArgs()...) {
			return
		}
		r := newSRig(t, f)
		r.serving()
		if s := r.sessionConfig(); s == nil || s.AdoptedMaster == nil || len(s.Argv) != 0 || len(s.Env) != 0 || s.Dir != "" ||
			s.Cols != managedCols || s.Rows != managedRows || s.Role != f.base.Role {
			t.Errorf("the session's config is %+v", s)
		}
		if pid := r.config().Session.Pid(); pid != 0 {
			t.Errorf("the session's pid is %d", pid)
		}
		r.stopped()
		files, _ := filepath.Glob("managed_*.go")
		for _, name := range files {
			if strings.HasSuffix(name, "_test.go") {
				continue
			}
			b, err := os.ReadFile(name)
			if err != nil {
				t.Fatal(err)
			}
			for _, w := range []string{`"os/exec"`, "StartProcess", "ForkExec", "syscall.Exec", "unix.Exec"} {
				if bytes.Contains(b, []byte(w)) {
					t.Errorf("%s holds %s", name, w)
				}
			}
		}
	})

	t.Run("FilterAfterTheLastSocket", func(t *testing.T) {
		f := newMFix(t)
		if f.underTag(f.lineArgs()...) {
			return
		}
		r := newSRig(t, f)
		r.serving()
		r.stopped()
		want := []string{"signals", "release", "newServer", "listen", "canary", "filter", "serve"}
		if got := r.calls(); !slices.Equal(got, want) {
			t.Errorf("the seams were called in the order %v, want %v", got, want)
		}
	})

	t.Run("RefusedStartIsServedThenEnds", func(t *testing.T) {
		for _, how := range []string{"served", "timed out", "stopped", "service ended", "terminal ended"} {
			t.Run(how, func(t *testing.T) {
				f := newMFix(t)
				if f.underTag(f.lineArgs()...) {
					return
				}
				r := newSRig(t, f)
				returned := make(chan struct{})
				r.start = func(r *srig, ctx context.Context, cfg sandboxstart.HolderConfig) (sandboxstart.HolderStarted, error) {
					defer close(returned)
					return refuseStart(cfg, wire.StartGateSilent)
				}
				if how != "timed out" {
					r.refusedWait = time.Hour
				}
				r.sigc = make(chan os.Signal) // a send returns only once the holder took it
				r.serving()
				r.open(serve.ProvenAgreement)
				<-returned
				switch how {
				case "served":
					r.stillServing()
					r.config().StatusServed(wire.StartRefused)
				case "stopped":
					r.signal(syscall.SIGTERM)
				case "service ended":
					r.stillServing()
					r.srv.Close()
				case "terminal ended":
					r.stillServing()
					r.slave.Close()
				}
				r.endedWith(exitRefuse, codeStartRefused, "gate-silent")
			})
		}
	})

	t.Run("ReleasedServesUntilTheTerminalEnds", func(t *testing.T) {
		f := newMFix(t)
		if f.underTag(f.lineArgs()...) {
			return
		}
		r := newSRig(t, f)
		r.start, r.serveEndsWithSession = releaseStart, true
		ended := make(chan struct{})
		r.waitEnd = func(s *sandboxstart.StarterConn) (startwire.End, error) {
			defer close(ended)
			_, err := io.ReadAll(s)
			return startwire.End{Code: "test"}, err
		}
		r.sigc = make(chan os.Signal) // a send returns only once the holder took it
		r.serving()
		r.open(serve.ProvenAgreement)
		starter := starterOf(t, r)
		r.stillServing()
		if _, err := starter.Write([]byte{1}); err != nil {
			t.Fatalf("the starter's connection is closed while the terminal lives: %v", err)
		}
		r.slave.Close()
		r.endedWith(exitOK, "", "")
		<-ended
		if _, err := starter.Write([]byte{1}); err == nil {
			t.Error("the starter's connection is still open")
		}
	})

	// The real service ends when the session does, so a terminal that ended
	// before the holder waits after the release has also ended the service:
	// both ends are there at once, and the terminal's wins (exit 0), never
	// serve-ended. The fake RunHolder returns the release only once the
	// session is done and the fake Serve has returned.
	t.Run("ReleasedTerminalEndIsNotServeEnded", func(t *testing.T) {
		f := newMFix(t)
		if f.underTag(f.lineArgs()...) {
			return
		}
		r := newSRig(t, f)
		r.serveEndsWithSession = true
		r.start = func(r *srig, ctx context.Context, cfg sandboxstart.HolderConfig) (sandboxstart.HolderStarted, error) {
			r.slave.Close()
			<-r.config().Session.Done()
			<-r.srv.returned
			return releaseStart(r, ctx, cfg)
		}
		r.serving()
		r.open(serve.ProvenAgreement)
		r.endedWith(exitOK, "", "")
	})

	// The same tie before the start: the terminal ends after the session
	// started and before the open select (here in the filter, the last step
	// before the service serves), so the service, which ends with the
	// session, and the session may both be done there. The end is the
	// terminal's. The openWait seam waits for the service's end, so both are
	// ready at the select every run.
	t.Run("OpenTerminalEndIsNotServiceEnded", func(t *testing.T) {
		// select picks at random among ready cases: 20 tries make a miss about 2^-20.
		for try := 0; try < 20; try++ {
			t.Run(fmt.Sprint(try), func(t *testing.T) {
				f := newMFix(t)
				if f.underTag(f.lineArgs()...) {
					return
				}
				r := newSRig(t, f)
				r.serveEndsWithSession = true
				tw := f.tweak
				f.tweak = func(d *deps) {
					tw(d)
					d.managed.filter = func() error {
						r.note("filter")
						r.slave.Close()
						<-r.config().Session.Done()
						return nil
					}
					// Both channels are ready at the open select, every run.
					d.managed.openWait = func(ended <-chan struct{}) { <-ended }
				}
				r.begin()
				r.handoff()
				r.endedWith(exitRefuse, codeStartRefused, "the terminal ended before the start")
				if r.called("RunHolder") != 0 {
					t.Errorf("RunHolder was called %d times", r.called("RunHolder"))
				}
			})
		}
	})

	// A released start whose service ends by itself is a refusal, never 0,
	// and the holder still closes the starter's connection and the session.
	t.Run("ReleasedServiceEndIsRefused", func(t *testing.T) {
		f := newMFix(t)
		if f.underTag(f.lineArgs()...) {
			return
		}
		r := newSRig(t, f)
		r.start, r.serveEndsWithSession = releaseStart, true
		r.sigc = make(chan os.Signal) // a send returns only once the holder took it
		r.serving()
		r.open(serve.ProvenAgreement)
		starter := starterOf(t, r)
		r.stillServing()
		r.srv.Close()
		r.endedWith(exitRefuse, codeServeEnded, "the attach and control service ended by itself after the release")
		if _, err := starter.Write([]byte{1}); err == nil {
			t.Error("the starter's connection is still open")
		}
		select {
		case <-r.config().Session.Done():
		default:
			t.Error("the session is not done")
		}
	})

	// After a release the holder closes the service, then the starter's
	// connection, then the link, then the session: the connection's Close and
	// the link's listener's Close each record, at their first call, what was
	// closed then. The fake RunHolder leaves the link open (the real one
	// closes it before the release), so that the holder's own close is seen.
	t.Run("ReleasedClosesInOrder", func(t *testing.T) {
		f := newMFix(t)
		if f.underTag(f.lineArgs()...) {
			return
		}
		r := newSRig(t, f)
		r.serveEndsWithSession = true
		var seen []string
		mark := func(what string) {
			s, d := isClosed(r.srv.stop), isClosed(r.config().Session.Done())
			r.mu.Lock()
			defer r.mu.Unlock()
			for _, w := range seen {
				if strings.HasPrefix(w, what+":") {
					return
				}
			}
			seen = append(seen, fmt.Sprintf("%s: service closed %v, session done %v", what, s, d))
		}
		r.listened = func(ln net.Listener) net.Listener { return markListener{ln, func() { mark("link") }} }
		r.start = func(r *srig, ctx context.Context, cfg sandboxstart.HolderConfig) (sandboxstart.HolderStarted, error) {
			cfg.Link = keepLink{cfg.Link}
			hs, err := releaseStart(r, ctx, cfg)
			if hs.Starter != nil {
				hs.Starter.LinkConn = orderConn{pipeConn: hs.Starter.LinkConn.(pipeConn), closed: func() { mark("starter") }}
			}
			return hs, err
		}
		r.sigc = make(chan os.Signal) // a send returns only once the holder took it
		r.serving()
		r.open(serve.ProvenAgreement)
		starterOf(t, r)
		r.stillServing()
		r.signal(syscall.SIGTERM)
		r.endedWith(exitOK, "", "")
		r.mu.Lock()
		got := slices.Clone(seen)
		r.mu.Unlock()
		want := []string{"starter: service closed true, session done false", "link: service closed true, session done false"}
		if !slices.Equal(got, want) {
			t.Errorf("the closes were %q, want %q", got, want)
		}
		if !isClosed(r.config().Session.Done()) {
			t.Error("the session is not done after the end")
		}
	})

	t.Run("ReleaseSeamGetsTheLaunch", func(t *testing.T) {
		f := newMFix(t)
		if f.underTag(f.lineArgs()...) {
			return
		}
		r := newSRig(t, f)
		stateBefore := false
		old := managedRelease
		managedRelease = func(rc releaseContext) sandboxstart.Releaser {
			_, err := os.Stat(filepath.Join(f.stateDir, StateFileName))
			stateBefore = err == nil
			return old(rc)
		}
		r.start = func(r *srig, ctx context.Context, cfg sandboxstart.HolderConfig) (sandboxstart.HolderStarted, error) {
			rc := r.seamCalls()[0]
			cancelled, cancel := context.WithCancel(ctx)
			cancel()
			if rc.JudgedServed(cancelled) == nil {
				t.Error("JudgedServed returned before the phase judged was served")
			}
			r.config().StatusServed(wire.StartJudged)
			if err := rc.JudgedServed(ctx); err != nil {
				t.Errorf("JudgedServed after judged was served: %v", err)
			}
			return refuseStart(cfg, wire.StartGateSilent)
		}
		r.serving()
		r.open(serve.ProvenAgreement)
		r.endedWith(exitRefuse, codeStartRefused, "gate-silent")
		releases := r.seamCalls()
		if len(releases) != 1 || !stateBefore {
			t.Fatalf("the seam was called %d times, after the state file: %v", len(releases), stateBefore)
		}
		rc, h := releases[0], r.ranWith()
		if rc.Record.Role != f.base.Role || rc.Record.HolderUnit != f.base.Unit.Name || rc.Activation.Digest != f.digest ||
			rc.HostRoot != f.root || rc.Log == nil || rc.Load == nil {
			t.Errorf("the seam was given %+v", rc)
		}
		raw, err := os.ReadFile(f.inputs)
		if err != nil {
			t.Fatal(err)
		}
		if h.Release != r.release || !bytes.Equal(h.InputsRaw, raw) || h.Workspace != testWorkspace || h.LaunchFolder != f.dir ||
			h.Binding != launchBinding(rc.Record) || h.InputsSHA256 != managedprovision.Digest(raw) ||
			h.Intent != sampleIntent() || h.Evidence == (sandboxstart.LaunchEvidence{}) ||
			h.HookFolder != f.hookDir || h.Unit.OwnCgroup != f.ownCgroup() ||
			h.Unit.HolderUnit != f.base.Unit.Name || h.Records != nil || h.After != nil || h.Tuple != f.base.Tuple() {
			t.Errorf("RunHolder was given %+v", h)
		}
		// The render gate folder is the layout's render socket folder, the
		// one folder an inputs file may name as sources.render_gate_dir.
		if want := hostlayout.Current().RenderSocketDir; want == "" || h.RenderGateDir != want {
			t.Errorf("RunHolder was given the render gate folder %q, want %q", h.RenderGateDir, want)
		}
		// The recordings folder is the layout's below the root, the path the
		// launcher names on the starter's command line (--recordings), so the
		// holder paths of the two halves agree.
		if want := hostJoin(f.root, hostlayout.Current().RecordingsDir); hostlayout.Current().RecordingsDir == "" || h.RecordingsDir != want {
			t.Errorf("RunHolder was given the recordings folder %q, want %q", h.RecordingsDir, want)
		}
	})

	t.Run("RecordingsFolder", func(t *testing.T) { testRecordingsFolder(t) })
}

// testRecordingsFolder is the holder's check of the layout's recordings
// folder before RunHolder: a folder that is a symbolic link or lies below one,
// existing or missing, and one that cannot be checked, are refused with the
// reason not-qualified and the check's own fault text, RunHolder never runs
// and start.sock is gone; a plain folder, and a missing one below plain
// folders, go on to RunHolder with the path as written.
func testRecordingsFolder(t *testing.T) {
	// rig is a serve rig on a test root without a link on its way, so that
	// only the case's own link is one.
	rig := func(t *testing.T) (*srig, string, bool) {
		t.Helper()
		base, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		f := newMFixIn(t, newMHostIn(t, filepath.Join(base, "host")))
		if f.underTag(f.lineArgs()...) {
			return nil, "", true
		}
		dir := hostJoin(f.root, hostlayout.Current().RecordingsDir)
		if dir == f.root {
			t.Fatal("the layout has no recordings folder")
		}
		return newSRig(t, f), dir, false
	}
	// mkdirAll makes dir and its missing parents, mode 0755.
	mkdirAll := func(t *testing.T, dir string) {
		t.Helper()
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	refused := func(t *testing.T, r *srig) {
		t.Helper()
		r.serving()
		r.open(serve.ProvenAgreement)
		r.endedWith(exitRefuse, codeStartRefused, string(wire.StartNotQualified)+": "+recordingsFolderText)
		if want := "ataniq-holder: refused: " + codeStartRefused + ": " + string(wire.StartNotQualified) + ": " + recordingsFolderText + "\n"; !strings.HasPrefix(r.stderr(), want) {
			t.Errorf("stderr %q, want the line %q first", r.stderr(), want)
		}
		if n := r.called("RunHolder"); n != 0 {
			t.Errorf("RunHolder ran %d times", n)
		}
		if got := r.srv.startPhases(); len(got) == 0 || got[len(got)-1] != wire.StartRefused {
			t.Errorf("the phases %v, want refused last", got)
		}
		reason := ""
		for _, e := range r.events() {
			if e.State == "start-"+string(wire.StartRefused) {
				reason = e.Reason
			}
		}
		if reason != string(wire.StartNotQualified) {
			t.Errorf("the refused phase was logged with the reason %q, want %q", reason, wire.StartNotQualified)
		}
		if slices.Contains(r.hookEntries(), hookport.StartSocket) {
			t.Error("start.sock is still in the hook folder")
		}
	}
	wentOn := func(t *testing.T, r *srig, dir string) {
		t.Helper()
		r.serving()
		r.open(serve.ProvenAgreement)
		r.endedWith(exitRefuse, codeStartRefused, "gate-silent")
		h := r.ranWith()
		if h == nil {
			t.Fatal("RunHolder did not run")
		}
		if h.RecordingsDir != dir {
			t.Errorf("RunHolder was given the recordings folder %q, want %q", h.RecordingsDir, dir)
		}
	}

	t.Run("ALinkRefused", func(t *testing.T) {
		r, dir, skip := rig(t)
		if skip {
			return
		}
		target := filepath.Join(r.root, "elsewhere", "recordings")
		mkdirAll(t, target)
		mkdirAll(t, filepath.Dir(dir))
		if err := os.Symlink(target, dir); err != nil {
			t.Fatal(err)
		}
		refused(t, r)
	})
	t.Run("ADanglingLinkRefused", func(t *testing.T) {
		r, dir, skip := rig(t)
		if skip {
			return
		}
		mkdirAll(t, filepath.Dir(dir))
		if err := os.Symlink(filepath.Join(r.root, "nowhere"), dir); err != nil {
			t.Fatal(err)
		}
		refused(t, r)
	})
	t.Run("AFolderBelowALinkedParentRefused", func(t *testing.T) {
		r, dir, skip := rig(t)
		if skip {
			return
		}
		// The parent is a link to a real folder that holds the recordings
		// folder: the folder exists, and its real path is another one.
		parent := filepath.Dir(dir)
		realDir := filepath.Join(r.root, "elsewhere", "lib")
		mkdirAll(t, filepath.Join(realDir, filepath.Base(dir)))
		mkdirAll(t, filepath.Dir(parent))
		if err := os.Symlink(realDir, parent); err != nil {
			t.Fatal(err)
		}
		refused(t, r)
	})
	t.Run("APlainFolderGoesOn", func(t *testing.T) {
		r, dir, skip := rig(t)
		if skip {
			return
		}
		mkdirAll(t, dir)
		wentOn(t, r, dir)
	})
	t.Run("AMissingFolderGoesOn", func(t *testing.T) {
		r, dir, skip := rig(t)
		if skip {
			return
		}
		if _, err := os.Lstat(dir); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("the folder is there before the case: %v", err)
		}
		wentOn(t, r, dir)
		if _, err := os.Lstat(dir); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("the holder left something at the folder's path: %v", err)
		}
	})
	t.Run("AMissingFolderBelowPlainFoldersGoesOn", func(t *testing.T) {
		r, dir, skip := rig(t)
		if skip {
			return
		}
		// The parent exists as a plain folder; only the folder is missing.
		mkdirAll(t, filepath.Dir(dir))
		wentOn(t, r, dir)
		if _, err := os.Lstat(dir); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("the holder left something at the folder's path: %v", err)
		}
	})
	t.Run("AMissingFolderBelowALinkedParentRefused", func(t *testing.T) {
		r, dir, skip := rig(t)
		if skip {
			return
		}
		// A lead definition could bind the link's target, in which the folder
		// would appear once root makes it.
		realDir := filepath.Join(r.root, "elsewhere", "lib")
		mkdirAll(t, realDir)
		mkdirAll(t, filepath.Dir(filepath.Dir(dir)))
		if err := os.Symlink(realDir, filepath.Dir(dir)); err != nil {
			t.Fatal(err)
		}
		refused(t, r)
	})
	t.Run("AMissingFolderBelowALinkFurtherUpRefused", func(t *testing.T) {
		r, dir, skip := rig(t)
		if skip {
			return
		}
		// The parent is missing too; the grandparent is the link.
		grand := filepath.Dir(filepath.Dir(dir))
		realDir := filepath.Join(r.root, "elsewhere", "var")
		mkdirAll(t, realDir)
		mkdirAll(t, filepath.Dir(grand))
		if err := os.Symlink(realDir, grand); err != nil {
			t.Fatal(err)
		}
		refused(t, r)
	})
	t.Run("AMissingFolderBelowADanglingLinkRefused", func(t *testing.T) {
		r, dir, skip := rig(t)
		if skip {
			return
		}
		mkdirAll(t, filepath.Dir(filepath.Dir(dir)))
		if err := os.Symlink(filepath.Join(r.root, "nowhere"), filepath.Dir(dir)); err != nil {
			t.Fatal(err)
		}
		refused(t, r)
	})
	t.Run("AParentThatIsAFileRefused", func(t *testing.T) {
		r, dir, skip := rig(t)
		if skip {
			return
		}
		// The look-up fails with ENOTDIR, which is not the folder's absence:
		// the folder cannot be checked.
		mkdirAll(t, filepath.Dir(filepath.Dir(dir)))
		if err := os.WriteFile(filepath.Dir(dir), []byte("not a folder\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		var st unix.Stat_t
		if err := unix.Lstat(dir, &st); !errors.Is(err, unix.ENOTDIR) {
			t.Fatalf("the look-up gives %v, want ENOTDIR: the case proves nothing", err)
		}
		refused(t, r)
	})
}

// releaseStart is a fake RunHolder that releases: every phase to released,
// and a starter's connection that the test holds the other end of.
func releaseStart(r *srig, _ context.Context, cfg sandboxstart.HolderConfig) (sandboxstart.HolderStarted, error) {
	for _, p := range []wire.StartPhase{wire.StartPreparing, wire.StartLaunched, wire.StartReported, wire.StartJudged, wire.StartReleased} {
		cfg.Status.Set(wire.StartStatus{Phase: p})
	}
	cfg.Link.Close()
	holder, test := net.Pipe()
	r.started <- test
	return sandboxstart.HolderStarted{Starter: &sandboxstart.StarterConn{LinkConn: pipeConn{holder}}}, nil
}

// pipeConn is a starter's connection over a pipe.
type pipeConn struct{ net.Conn }

func (pipeConn) Admit() error      { return nil }
func (pipeConn) CloseWrite() error { return nil }

// orderConn is a starter's connection whose Close first calls closed.
type orderConn struct {
	pipeConn
	closed func()
}

func (c orderConn) Close() error { c.closed(); return c.pipeConn.Close() }

// markListener is a listener whose Close first calls closed.
type markListener struct {
	net.Listener
	closed func()
}

func (l markListener) Close() error { l.closed(); return l.Listener.Close() }

// keepLink is a fake RunHolder's view of the link whose Close does nothing,
// so that the link stays open for the holder to close.
type keepLink struct{ sandboxstart.StartLink }

func (keepLink) Close() error { return nil }

// isClosed says c is closed, without waiting.
func isClosed[T any](c <-chan T) bool {
	select {
	case <-c:
		return true
	default:
		return false
	}
}

// inputsRuntime is the runtime and its version that root's inputs file at p
// names.
func inputsRuntime(t *testing.T, p string) [2]string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	m, err := managedprovision.Decode(b)
	if err != nil {
		t.Fatal(err)
	}
	var in struct {
		Runtime        string `json:"runtime"`
		RuntimeVersion string `json:"runtime_version"`
	}
	if err := json.Unmarshal(m.Inputs, &in); err != nil || in.Runtime == "" {
		t.Fatalf("the inputs name no runtime: %v", err)
	}
	return [2]string{in.Runtime, in.RuntimeVersion}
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
