package homeclient

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"ataniq/internal/homegate"
	"ataniq/internal/homegate/frame"
	"ataniq/internal/testsocket"
	"golang.org/x/sys/unix"
)

// Fill the send queue without allowing any part of the bind frame onto it.
func fullBindSocket(t *testing.T) (client, peer *testsocket.Conn, filled int) {
	t.Helper()
	client, peer, err := testsocket.Pair()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { client.Close(); peer.Close() })
	raw, err := client.SyscallConn()
	if err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 4096)
	err = raw.Control(func(fd uintptr) {
		for {
			n, err := unix.SendmsgN(int(fd), buf, nil, nil, unix.MSG_DONTWAIT)
			if err == unix.EAGAIN {
				break
			}
			if err != nil {
				t.Fatal(err)
			}
			filled += n
		}
	})
	if err != nil || filled == 0 {
		t.Fatalf("fill socket: %d bytes, %v", filled, err)
	}
	return client, peer, filled
}

// Signal when a full queue makes the writer wait for the peer.
type waitingBindConn struct {
	*testsocket.Conn
	waiting chan struct{}
}

func (c waitingBindConn) Write(b []byte) (int, error) {
	close(c.waiting)
	return c.Conn.Write(b)
}

func (c waitingBindConn) SyscallConn() (syscall.RawConn, error) {
	raw, err := c.Conn.SyscallConn()
	return waitingBindRaw{raw, c.waiting}, err
}

type waitingBindRaw struct {
	syscall.RawConn
	waiting chan struct{}
}

func (r waitingBindRaw) Write(attempt func(uintptr) bool) error {
	return r.RawConn.Write(func(fd uintptr) bool {
		done := attempt(fd)
		if !done && r.waiting != nil {
			close(r.waiting)
			r.waiting = nil
		}
		return done
	})
}

func TestBindWallStepDuringWriteWait(t *testing.T) {
	t.Run("unsent", func(t *testing.T) { bindWallStep(t, false) })
	t.Run("partial", func(t *testing.T) { bindWallStep(t, true) })
}

func bindWallStep(t *testing.T, partial bool) {
	client, peer, filled := fullBindSocket(t)
	frame := []byte("bind")
	if partial {
		if _, err := io.CopyN(io.Discard, peer, int64(filled)); err != nil {
			t.Fatal(err)
		}
		frame = make([]byte, 4*filled)
	}
	start := time.Now()
	wall := start.Round(0).Add(time.Hour)
	var stepped atomic.Bool
	waiting := make(chan struct{})
	now := func() time.Time {
		if stepped.Load() {
			return wall
		}
		return start
	}
	w := &bindWrite{bindDeadline: bindDeadline{wall.Add(time.Hour), wall, wall.Add(time.Hour), now}}
	c := bindTransport{Conn: waitingBindConn{client, waiting}, limit: w}
	done := make(chan error, 1)
	go func() {
		<-waiting
		stepped.Store(true)
		_, err := peer.Read(make([]byte, 4*filled))
		done <- err
	}()
	if err := c.SetWriteDeadline(start.Add(3 * time.Second)); err != nil {
		t.Fatal(err)
	}
	n, err := c.Write(frame)
	if (n > 0) != partial || n >= len(frame) || w.wrote != partial || !errors.Is(err, ErrBindDeadline) {
		t.Fatalf("after wall step: sent %d bytes, wrote %t, error %v", n, w.wrote, err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

// deadlineRecorder remembers every write deadline set on the socket.
type deadlineRecorder struct {
	*testsocket.Conn
	mu  sync.Mutex
	set []time.Time
}

func (c *deadlineRecorder) SetWriteDeadline(d time.Time) error {
	c.mu.Lock()
	c.set = append(c.set, d)
	c.mu.Unlock()
	return c.Conn.SetWriteDeadline(d)
}

func (c *deadlineRecorder) last() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.set) == 0 {
		return time.Time{}
	}
	return c.set[len(c.set)-1]
}

func TestBindWriteDeadline(t *testing.T) {
	socket, _, _ := fullBindSocket(t)
	client := &deadlineRecorder{Conn: socket}
	// The command clock starts at its first sample, inside Write, so a
	// scheduling pause before the call cannot use up the grant: the grant is
	// 25 ms after that sample. The socket's window opens at the sample before
	// it and so can only be shorter.
	t0 := time.Now().Round(0)
	var mu sync.Mutex
	var first, beforePause time.Time
	now := func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		real := time.Now()
		if first.IsZero() {
			// Write samples the socket clock just before this one. A pause
			// between the two shortens the socket's window below the grant
			// and must not fail the test: the socket may then time out
			// before the command clock has run out.
			beforePause = real
			time.Sleep(30 * time.Millisecond)
			real = time.Now()
			first = real
		}
		return t0.Add(real.Sub(first))
	}
	grant := t0.Add(25 * time.Millisecond)
	later := t0.Add(time.Hour)
	w := &bindWrite{bindDeadline: bindDeadline{later, grant, later, now}}
	c := bindTransport{Conn: client, limit: w}
	gate := time.Now().Add(3 * time.Second)
	if err := c.SetWriteDeadline(gate); err != nil {
		t.Fatal(err)
	}
	n, err := c.Write([]byte("frame"))
	// Either the socket's deadline or the command's check ended the write,
	// with no byte sent. Which of the two clocks ran out first depends on
	// scheduling; the separate expired-grant test covers expiredUnsent.
	if n != 0 || w.wrote || (!errors.Is(err, os.ErrDeadlineExceeded) && !errors.Is(err, ErrBindDeadline)) {
		t.Fatalf("blocked write returned %d, %v, wrote %t", n, err, w.wrote)
	}
	// The socket's deadline is the grant's, not the gate's: a late return
	// would otherwise pass for the grant being honoured. Write samples the
	// socket clock before the command clock's first sample, so the deadline
	// is at most 25 ms after the instant just before the injected pause, not
	// after the sample taken once the pause had ended.
	mu.Lock()
	sampled := beforePause
	mu.Unlock()
	if d := client.last(); d.IsZero() || d.After(sampled.Add(25*time.Millisecond)) || !d.Before(gate) {
		t.Fatalf("deadline installed on the socket %v, last sample before the pause %v, gate %v", d, sampled, gate)
	}
}

// A grant that has already run out refuses the frame before any byte is
// sent and before a shorter deadline is installed on the socket.
func TestBindWriteAfterGrantExpired(t *testing.T) {
	socket, _, _ := fullBindSocket(t)
	client := &deadlineRecorder{Conn: socket}
	t0 := time.Now().Round(0)
	over := t0.Add(-time.Second)
	w := &bindWrite{bindDeadline: bindDeadline{t0.Add(time.Hour), over, t0.Add(time.Hour), func() time.Time { return t0 }}}
	c := bindTransport{Conn: client, limit: w}
	gate := time.Now().Add(3 * time.Second)
	if err := c.SetWriteDeadline(gate); err != nil {
		t.Fatal(err)
	}
	n, err := c.Write([]byte("frame"))
	if !errors.Is(err, ErrBindDeadline) || n != 0 || w.wrote || !w.expiredUnsent() {
		t.Fatalf("expired grant: wrote %d bytes, %v, wrote %t", n, err, w.wrote)
	}
	if d := client.last(); !d.Equal(gate) {
		t.Fatalf("a refused write installed deadline %v, want the gate's %v only", d, gate)
	}
}

// A partial frame has possibly reached the home: through Bind the failure is
// an unreachable home reconciled by looking up the request ID, never the
// certain "expired before it was sent" that frees the command.
type partialServer struct {
	net.Conn
	armed *atomic.Bool
	gate  chan struct{}
	after atomic.Int64
	// got is closed once the home read bytes of this socket after the bind
	// was armed.
	got     chan struct{}
	gotOnce sync.Once
}

// Read holds back the home's reading once the bind is armed, so the client's
// send queue fills while its frame is only partly written.
func (c *partialServer) Read(b []byte) (int, error) {
	n, err := c.Conn.Read(b)
	if c.armed.Load() {
		c.after.Add(int64(n))
		if n > 0 {
			c.gotOnce.Do(func() { close(c.got) })
		}
		<-c.gate
	}
	return n, err
}

type partialClient struct {
	net.Conn
	armed   *atomic.Bool
	blocked func()
}

func (c *partialClient) SyscallConn() (syscall.RawConn, error) {
	raw, err := c.Conn.(syscall.Conn).SyscallConn()
	return partialRaw{raw, c.armed, c.blocked}, err
}

type partialRaw struct {
	syscall.RawConn
	armed   *atomic.Bool
	blocked func()
}

func (r partialRaw) Write(attempt func(uintptr) bool) error {
	return r.RawConn.Write(func(fd uintptr) bool {
		done := attempt(fd)
		if !done && r.armed.Load() {
			r.blocked()
		}
		return done
	})
}

func TestBindPartialWriteIsUncertain(t *testing.T) {
	var armed, stepped atomic.Bool
	gate := make(chan struct{})
	release := sync.OnceFunc(func() {
		stepped.Store(true) // the command's deadline passes while the frame waits
		close(gate)
	})
	var servers []*partialServer
	var mu sync.Mutex
	_, home, client := readyRigWith(t, func(r *rig) {
		hr := r.home
		r.dialFn = func(context.Context) (net.Conn, error) {
			cs, ss, err := testsocket.Pair()
			if err != nil {
				return nil, err
			}
			// The smallest send queue, so a frame of a few KB cannot be
			// queued whole while the home does not read.
			raw, err := cs.SyscallConn()
			if err != nil {
				return nil, err
			}
			var sockErr error
			if err := raw.Control(func(fd uintptr) {
				sockErr = unix.SetsockoptInt(int(fd), unix.SOL_SOCKET, unix.SO_SNDBUF, 1)
			}); err != nil || sockErr != nil {
				return nil, errors.Join(err, sockErr)
			}
			ps := &partialServer{Conn: ss, armed: &armed, gate: gate, got: make(chan struct{})}
			mu.Lock()
			servers = append(servers, ps)
			mu.Unlock()
			sc := &countConn{Conn: ps}
			hr.mu.Lock()
			hr.conns = append(hr.conns, sc)
			hr.mu.Unlock()
			go hr.srv.ServeConn(hr.ctx, sc)
			return &partialClient{Conn: cs, armed: &armed, blocked: release}, nil
		}
	})
	deadline := time.Now().Add(time.Hour)
	ctx := WithBindDeadline(t.Context(), deadline, func() time.Time {
		if stepped.Load() {
			return deadline
		}
		return deadline.Add(-time.Hour)
	})
	req := bindReq("alpha", "partial-write")
	// A card id long enough that the frame cannot fit the queue.
	dec := tDecision
	dec.CardID = strings.Repeat("c", 16<<10)
	req.Decision, _ = json.Marshal(dec)
	lookups := home.lookups(req.RequestID)
	// The bind goes out on the socket that is open now. The lookup that
	// reconciles it opens another, whose handshake and request are not bind
	// bytes.
	mu.Lock()
	if len(servers) == 0 {
		mu.Unlock()
		t.Fatal("the client holds no connection before the bind")
	}
	bindPeer := servers[len(servers)-1]
	mu.Unlock()
	armed.Store(true)
	_, err := client.Bind(ctx, req)
	select {
	case <-bindPeer.got:
	case <-time.After(10 * time.Second):
	}
	prefix := bindPeer.after.Load()
	switch {
	case !errors.Is(err, ErrUnreachable) || errors.Is(err, ErrBindDeadline):
		t.Fatalf("a partly written bind returned %v, want %v and not %v", err, ErrUnreachable, ErrBindDeadline)
	case home.sends(req.RequestID) != 0:
		t.Fatalf("the home received %d complete binds", home.sends(req.RequestID))
	case home.lookups(req.RequestID) <= lookups:
		t.Fatal("the home was not asked for the request ID after a partial write")
	case prefix == 0:
		t.Fatal("no part of the frame reached the home on the bind's own socket: the write was not partial")
	}
}

func TestBindDeadlineReconciliation(t *testing.T) {
	for _, stored := range []bool{true, false} {
		name := "absent"
		if stored {
			name = "stored"
		}
		t.Run(name, func(t *testing.T) {
			_, h, c := readyRigWith(t, func(r *rig) { r.cfg.Gate.RequestDeadline = 250 * time.Millisecond })
			deadline := time.Now().Add(time.Hour)
			var expired atomic.Bool
			loseReply := func(ctx context.Context, _ int) error {
				expired.Store(true)
				<-ctx.Done()
				return ctx.Err()
			}
			if stored {
				h.hook = func(ctx context.Context, n int, _ []byte) error { return loseReply(ctx, n) }
			} else {
				h.before = loseReply
			}
			ctx := WithBindDeadlines(t.Context(), func() time.Time {
				if expired.Load() {
					return deadline
				}
				return deadline.Add(-time.Hour)
			}, deadline.Add(time.Hour), deadline.Add(time.Hour), deadline)
			req := bindReq("alpha", "deadline")
			lookups := h.count("lookup")
			v, err := c.Bind(ctx, req)
			if n := h.sends(req.RequestID); n != 1 || h.count("lookup") <= lookups {
				t.Fatalf("home received %d binds and %d lookups", n, h.count("lookup")-lookups)
			}
			if !stored {
				if !errors.Is(err, ErrUnreachable) {
					t.Fatalf("unconfirmed bind: %v", err)
				}
				return
			}
			_, line, ok := h.log.Lookup(req.RequestID)
			if err != nil || !ok || !bytes.Equal(v.Line, line) {
				t.Fatalf("did not recover the stored binding: %v", err)
			}
		})
	}
}

type deadlineHookConn struct {
	net.Conn
	onDeadline func()
}

func (c deadlineHookConn) SyscallConn() (syscall.RawConn, error) {
	return c.Conn.(syscall.Conn).SyscallConn()
}

func (c deadlineHookConn) SetWriteDeadline(d time.Time) error {
	c.onDeadline()
	return c.Conn.SetWriteDeadline(d)
}

func TestBindInstallsWriteLimit(t *testing.T) {
	var armed, expired atomic.Bool
	_, home, client := readyRigWith(t, func(r *rig) {
		r.cfg.Dial = func(ctx context.Context) (net.Conn, error) {
			conn, err := r.dial(ctx)
			if err != nil {
				return nil, err
			}
			return &deadlineHookConn{conn, func() {
				if armed.Load() {
					expired.Store(true)
				}
			}}, nil
		}
	})
	deadline := time.Now().Add(time.Hour)
	ctx := WithBindDeadline(t.Context(), deadline, func() time.Time {
		if expired.Load() {
			return deadline
		}
		return deadline.Add(-time.Hour)
	})
	// The gate sets its socket deadline after the pre-send registry and
	// clock checks, just before writing the frame.
	armed.Store(true)
	req := bindReq("alpha", "wire-limit")
	_, err := client.Bind(ctx, req)
	if !errors.Is(err, ErrBindDeadline) || home.sends(req.RequestID) != 0 {
		t.Fatalf("Bind returned %v, home received %d frames", err, home.sends(req.RequestID))
	}
}

type failBindWriteConn struct {
	net.Conn
	fail *atomic.Bool
}

func (c *failBindWriteConn) SyscallConn() (syscall.RawConn, error) {
	if c.fail.Load() {
		return nil, errors.New("fixture failed before write")
	}
	return c.Conn.(syscall.Conn).SyscallConn()
}

func TestUnsentBindExpiresDuringFinalHandshake(t *testing.T) {
	var armed, expired atomic.Bool
	_, h, c := readyRigWith(t, func(r *rig) {
		r.cfg.RetryWaits = []time.Duration{0}
		r.cfg.Dial = func(ctx context.Context) (net.Conn, error) {
			if !armed.Load() {
				conn, err := r.dial(ctx)
				if err != nil {
					return nil, err
				}
				return &failBindWriteConn{conn, &armed}, nil
			}
			client, peer := net.Pipe()
			go func() {
				defer peer.Close()
				if _, err := frame.ReadConn(peer, frame.MaxFrame, time.Second, time.Second); err == nil {
					expired.Store(true)
					// A complete frame of the wrong kind fails the handshake.
					_ = frame.Write(peer, homegate.KindReady, []byte("{}"), frame.MaxFrame)
				}
			}()
			return client, nil
		}
	})
	armed.Store(true)
	deadline := time.Now().Add(time.Hour)
	ctx := WithBindDeadline(t.Context(), deadline, func() time.Time {
		if expired.Load() {
			return deadline
		}
		return deadline.Add(-time.Hour)
	})
	req := bindReq("alpha", "final-handshake")
	_, err := c.Bind(ctx, req)
	if !errors.Is(err, ErrBindDeadline) || !expired.Load() || h.sends(req.RequestID) != 0 {
		t.Fatalf("unsent bind returned %v, handshake expired %t, frames %d", err, expired.Load(), h.sends(req.RequestID))
	}
	if err := c.StartAllowed(req.Key); !errors.Is(err, ErrUnreachable) {
		t.Fatalf("failed connection still eligible: %v", err)
	}
}
