package anchorlink

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"os"
	"sync/atomic"
	"testing"
	"testing/cryptotest"
	"time"

	cp "ataniq/internal/checkpoint"
	"ataniq/internal/checkpoint/anchor"
	"ataniq/internal/checkpoint/link"
	"ataniq/internal/renderbroker/ipc"
	"ataniq/internal/renderbroker/rbjson"
	"ataniq/internal/renderbroker/rbsig"
	"ataniq/internal/seatgate"
)

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

type testKey struct{ priv ed25519.PrivateKey }

func key(label string) testKey {
	seed := sha256.Sum256([]byte("anchor relay test " + label))
	return testKey{ed25519.NewKeyFromSeed(seed[:])}
}
func (k testKey) Public() ed25519.PublicKey                   { return k.priv.Public().(ed25519.PublicKey) }
func (k testKey) Sign(body []byte) (rbsig.EdSignature, error) { return rbsig.SignEd25519(k.priv, body) }
func (k testKey) KeyID() string                               { id, _ := rbsig.KeyID(k.Public()); return id }

func identity(t *testing.T, name string) seatgate.Identity {
	t.Helper()
	c, k, err := seatgate.GenerateIdentity(rand.Reader, time.Unix(100, 0), name)
	must(t, err)
	id, err := seatgate.ParseIdentity(c, k)
	must(t, err)
	return id
}

func listen(t *testing.T, name string) net.Listener {
	t.Helper()
	l, err := net.Listen("unix", name)
	must(t, err)
	t.Cleanup(func() { l.Close() })
	return l
}

func fixture(t *testing.T) (*Client, *anchor.Store, []byte) {
	t.Helper()
	authority, broker := key("authority"), key("broker")
	s, err := anchor.NewMemory(anchor.Config{Epoch: 3, Authority: authority.priv})
	must(t, err)
	must(t, s.Enroll(broker.Public()))
	c, err := NewClient("broker.sock", authority.Public(), 3, broker, 2*time.Second)
	must(t, err)
	rec, err := anchor.SignRecord(broker, anchor.Record{Epoch: 3, Generation: 1, Mark: anchor.Mark{Seq: 1, Head: rbjson.ByteDigest([]byte("tip"))}, Time: "2026-01-01T00:00:00Z"})
	must(t, err)
	return c, s, rec
}

// Lose the first answer after the store commits, retaining the receipt that
// would have gone over that poll connection.
type loseReply struct {
	*anchor.Store
	first chan []byte
	drop  atomic.Bool
}

func (s *loseReply) Advance(record []byte) ([]byte, error) {
	answer, err := s.Store.Advance(record)
	if err == nil && s.drop.CompareAndSwap(true, false) {
		s.first <- answer
		return nil, io.ErrClosedPipe
	}
	return answer, err
}

func startRelay(t *testing.T, r *Relay, polls, local net.Listener) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- r.Serve(ctx, polls, local) }()
	t.Cleanup(func() { cancel(); must(t, <-done) })
}

// pipePolls carries real TLS over in-memory streams. Closing it wakes Accept.
type pipePolls struct {
	ctx    context.Context
	cancel context.CancelFunc
	conns  chan net.Conn
}

func (p *pipePolls) Addr() net.Addr { return &net.UnixAddr{Name: "poll", Net: "pipe"} }
func (p *pipePolls) Close() error   { p.cancel(); return nil }
func (p *pipePolls) Accept() (net.Conn, error) {
	select {
	case c := <-p.conns:
		return c, nil
	case <-p.ctx.Done():
		return nil, net.ErrClosed
	}
}
func (p *pipePolls) dial(ctx context.Context, _, _ string) (net.Conn, error) {
	a, b := net.Pipe()
	select {
	case p.conns <- b:
		return a, nil
	case <-ctx.Done():
	case <-p.ctx.Done():
	}
	a.Close()
	b.Close()
	return nil, net.ErrClosed
}

func TestAnchorPollAndLostReply(t *testing.T) {
	for _, network := range []string{"pipe", "unix"} {
		t.Run(network, func(t *testing.T) { testPollAndLostReply(t, network) })
	}
}

func testPollAndLostReply(t *testing.T, network string) {
	cryptotest.SetGlobalRandom(t, 31)
	t.Chdir(t.TempDir())
	client, store, record := fixture(t)
	peer, witness := identity(t, "peer"), identity(t, "witness")
	r, err := NewRelay(peer, witness.Fingerprint(), uint32(os.Geteuid()))
	must(t, err)
	r.wait = time.Second
	remote := link.Remote{Network: network, Address: "poll.sock", ServerPin: peer.Fingerprint()}

	if network == "pipe" {
		ctx, cancel := context.WithCancel(t.Context())
		p := &pipePolls{ctx, cancel, make(chan net.Conn)}
		remote.DialContext = p.dial
		done := make(chan error, 1)
		go func() { done <- link.ServeAnchorPeer(p, peer, witness.Fingerprint(), r.next) }()
		t.Cleanup(func() {
			p.Close()
			if err := <-done; !errors.Is(err, net.ErrClosed) {
				t.Error(err)
			}
		})
		client.dial = func(_, _ string, _ time.Duration) (net.Conn, error) {
			a, b := net.Pipe()
			go func() { defer b.Close(); r.handle(ctx, b) }()
			return a, nil
		}
	} else {
		startRelay(t, r, listen(t, "poll.sock"), listen(t, client.socket))
	}
	s, err := link.NewServer(witness, client.authority, remote, cp.Slot{Witness: "witness", Authority: "authority", Store: "store"})
	must(t, err)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	fault := &loseReply{Store: store, first: make(chan []byte, 1)}
	fault.drop.Store(true)
	go func() { done <- s.PollAnchor(ctx, remote, 25*time.Millisecond, 3, fault) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Error(err)
		}
	})
	if answer, err := client.Advance(record); !errors.Is(err, os.ErrDeadlineExceeded) || answer != nil {
		t.Fatalf("lost answer: %x %v", answer, err)
	}
	var original []byte
	select {
	case original = <-fault.first:
	default:
		t.Fatal("advance failed to reach the witness")
	}
	answer, err := client.Advance(record)
	must(t, err)
	if !bytes.Equal(original, answer) {
		t.Fatal("retry did not recover the original signed receipt")
	}
	got, err := client.Read(anchor.Challenge{1})
	must(t, err)
	expected, err := anchor.VerifyRecord(client.broker, record)
	must(t, err)
	if got == nil || got.Mark != expected.Mark {
		t.Fatal("expected the held record")
	}
}

func TestClientVerifiesRelayEvidence(t *testing.T) {
	client, store, record := fixture(t)
	good, err := store.Advance(record)
	must(t, err)
	other := bytes.Clone(record)
	other[bytes.Index(other, []byte("2026"))+3] = '7'
	changedRequest, err := store.Advance(other)
	must(t, err)
	changedAnswer := bytes.Clone(good)
	changedAnswer[bytes.Index(changedAnswer, []byte("receipt"))] = 'x'
	read, err := store.Read(key("broker").KeyID(), anchor.Challenge{1})
	must(t, err)
	for _, tc := range []struct {
		name   string
		answer []byte
		read   bool
	}{
		{"changed request", changedRequest, false}, {"changed answer", changedAnswer, false}, {"replayed read", read, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			done := make(chan error, 1)
			client.dial = func(_, _ string, _ time.Duration) (net.Conn, error) {
				local, remote := net.Pipe()
				go func() {
					defer remote.Close()
					_, err := link.ReadAnchorRequest(remote)
					if err == nil {
						err = ipc.WriteFrame(remote, tc.answer, cp.MaxFrame)
					}
					done <- err
				}()
				return local, nil
			}
			if tc.read {
				r, err := client.Read(anchor.Challenge{2})
				if r != nil || !errors.Is(err, anchor.ErrMalformed) {
					t.Errorf("replayed read: %v %v", r, err)
				}
			} else {
				r, err := client.Advance(record)
				if r != nil || !errors.Is(err, anchor.ErrMalformed) {
					t.Errorf("altered exchange: %x %v", r, err)
				}
			}
			must(t, <-done)
		})
	}
}

func TestRelayAdmissionAndBounds(t *testing.T) {
	cryptotest.SetGlobalRandom(t, 35)
	t.Chdir(t.TempDir())
	peer, witness := identity(t, "relay"), identity(t, "witness")
	for _, tc := range []struct {
		name   string
		uid    uint32
		length uint32
		fill   int
	}{
		{"different uid", uint32(os.Geteuid()) + 1, 2, 0},
		{"oversize", uint32(os.Geteuid()), cp.MaxFrame + 1, 0},
		{"full queue", uint32(os.Geteuid()), 2, maxPending},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, err := NewRelay(peer, witness.Fingerprint(), tc.uid)
			must(t, err)
			startRelay(t, r, listen(t, "poll.sock"), listen(t, "local.sock"))
			dial := func() net.Conn {
				c, err := net.Dial("unix", "local.sock")
				must(t, err)
				t.Cleanup(func() { c.Close() })
				must(t, c.SetDeadline(time.Now().Add(time.Second)))
				return c
			}
			q := link.NewAnchorAdvance([]byte("request"))
			for range tc.fill {
				must(t, q.Write(dial()))
			}
			c := dial()
			if tc.name == "oversize" {
				_, err = c.Write(binary.BigEndian.AppendUint32(nil, tc.length))
				must(t, err)
			} else {
				_ = q.Write(c)
			}
			var b [1]byte
			n, err := c.Read(b[:])
			if n != 0 || err == nil || os.IsTimeout(err) {
				t.Fatalf("expected immediate close: %d %v", n, err)
			}
			if tc.fill == 0 {
				if _, deliver := r.next(); deliver != nil {
					t.Fatal("refused request was queued")
				}
			}
		})
	}
}

func TestClientDeadline(t *testing.T) {
	client, _, record := fixture(t)
	local, remote := net.Pipe()
	defer remote.Close()
	client.dial = func(_, _ string, _ time.Duration) (net.Conn, error) { return local, nil }
	go link.ReadAnchorRequest(remote)
	client.timeout = 50 * time.Millisecond
	answer, err := client.Advance(record)
	if !errors.Is(err, os.ErrDeadlineExceeded) || answer != nil {
		t.Fatalf("silent relay: %x %v", answer, err)
	}
}
