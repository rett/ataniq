package homeclient

import (
	"bytes"
	"context"
	"errors"
	"net"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"ataniq/internal/homegate"
	"ataniq/internal/homegate/frame"
)

func TestBindWriteDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		// The peer withholds its read so the socket deadline, not just the
		// clock check before Write, must stop the frame.
		client, peer := net.Pipe()
		defer client.Close()
		defer peer.Close()
		grant := time.Now().Add(25 * time.Millisecond)
		later := time.Now().Add(time.Minute)
		w := &bindWrite{bindDeadline: bindDeadline{later, grant.Round(0), later, time.Now}}
		c := bindTransport{Conn: client, limit: w}
		if err := c.SetWriteDeadline(time.Now().Add(3 * time.Second)); err != nil {
			t.Fatal(err)
		}
		n, err := c.Write([]byte("frame"))
		if err == nil || n != 0 || !w.expiredUnsent() || time.Now().Before(grant) {
			t.Fatalf("blocked write returned %d, %v, wrote %t", n, err, w.wrote)
		}
		if !time.Now().Equal(grant) {
			t.Fatal("blocked write waited for the gate timeout")
		}
	})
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

func (c *failBindWriteConn) Write(p []byte) (int, error) {
	if c.fail.Load() {
		return 0, errors.New("fixture failed before write")
	}
	return c.Conn.Write(p)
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
