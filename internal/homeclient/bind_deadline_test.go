package homeclient

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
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

func TestBindWriteDeadline(t *testing.T) {
	client, _, _ := fullBindSocket(t)
	grant := time.Now().Add(25 * time.Millisecond)
	later := time.Now().Add(time.Minute)
	w := &bindWrite{bindDeadline: bindDeadline{later, grant.Round(0), later, time.Now}}
	c := bindTransport{Conn: client, limit: w}
	gate := time.Now().Add(3 * time.Second)
	if err := c.SetWriteDeadline(gate); err != nil {
		t.Fatal(err)
	}
	n, err := c.Write([]byte("frame"))
	if err == nil || n != 0 || !w.expiredUnsent() {
		t.Fatalf("blocked write returned %d, %v, wrote %t", n, err, w.wrote)
	}
	if !time.Now().Before(gate) {
		t.Fatal("blocked write waited for the gate timeout")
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
