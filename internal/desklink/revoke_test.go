package desklink

import (
	"context"
	"errors"
	"io"
	"net"
	"testing"
	"time"

	"ataniq/internal/seatgate"
)

// revokeLink is one served connection of a device: the client end, the result
// of ServeConn and a channel the handler closes as it returns.
type revokeLink struct {
	conn     net.Conn
	done     <-chan error
	returned chan struct{}
}

// openEcho serves id with a handler that echoes until its context ends.
func openEcho(t *testing.T, r *Registry, server, id seatgate.Identity) revokeLink {
	t.Helper()
	ready, returned := make(chan bool, 1), make(chan struct{})
	raw, done := serve(t, r, server, HandlerFunc(func(ctx context.Context, _ Peer, c net.Conn) error {
		defer close(returned)
		ready <- true
		_, err := io.Copy(c, c)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return err
	}))
	c := connect(t, raw, id, server)
	receive(t, ready)
	return revokeLink{c, done, returned}
}

func isClosed(ch <-chan struct{}) bool {
	select {
	case <-ch:
		return true
	default:
		return false
	}
}

// revokeDeviceCases are the TestCF01 cases of a per-device revoke.
var revokeDeviceCases = []struct {
	name string
	run  func(*testing.T)
}{
	{"OtherDeviceSurvives", func(t *testing.T) {
		var r Registry
		server, a, b := identity(t), identity(t), identity(t)
		p := Principal{ID: "one", Role: "viewer"}
		enroll(t, &r, a, p)
		enroll(t, &r, b, p)
		aLinks := []revokeLink{openEcho(t, &r, server, a), openEcho(t, &r, server, a)}
		bLink := openEcho(t, &r, server, b)
		removed, err := r.RevokeDevice(t.Context(), a.Fingerprint())
		if !removed || err != nil {
			t.Fatalf("RevokeDevice = %v, %v", removed, err)
		}
		for _, l := range aLinks {
			if !isClosed(l.returned) {
				t.Fatal("RevokeDevice returned before a handler of the device had")
			}
			if err := receive(t, l.done); !errors.Is(err, context.Canceled) {
				t.Fatalf("handler ended with %v", err)
			}
			if _, err := l.conn.Read(make([]byte, 1)); !errors.Is(err, io.EOF) {
				t.Fatalf("revoked connection read: %v", err)
			}
		}
		if isClosed(bLink.returned) {
			t.Fatal("the other device's handler ended")
		}
		if _, err := bLink.conn.Write([]byte("b")); err != nil {
			t.Fatal(err)
		}
		buf := make([]byte, 1)
		if _, err := io.ReadFull(bLink.conn, buf); err != nil || buf[0] != 'b' {
			t.Fatalf("the other device lost its link: %q, %v", buf, err)
		}
		snap := r.snapshot()
		if snap[b.Fingerprint()] == nil || snap[a.Fingerprint()] != nil || len(snap) != 1 {
			t.Fatalf("enrollments after the revoke: %d, want the other device only", len(snap))
		}
		if removed, err := r.RevokeDevice(t.Context(), a.Fingerprint()); removed || err != nil {
			t.Fatalf("second RevokeDevice = %v, %v", removed, err)
		}
		// The revoked key cannot connect again.
		raw, done := serve(t, &r, server, HandlerFunc(func(context.Context, Peer, net.Conn) error { return nil }))
		if c, err := Connect(t.Context(), raw, a, server.Fingerprint(), testHomeID); err == nil {
			c.Read(make([]byte, 1)) // take the server's TLS alert
		}
		if err := receive(t, done); err == nil {
			t.Fatal("a revoked device reconnected")
		}
	}},
	{"SendInFlight", func(t *testing.T) {
		var r Registry
		server, a := identity(t), identity(t)
		enroll(t, &r, a, Principal{ID: "one", Role: "viewer"})
		writing, returned := make(chan bool, 1), make(chan struct{})
		var writeErr error
		raw, done := serve(t, &r, server, HandlerFunc(func(_ context.Context, _ Peer, c net.Conn) error {
			defer close(returned)
			writing <- true
			// The client never reads, so this write is caught in flight.
			_, writeErr = c.Write(make([]byte, 1<<20))
			return writeErr
		}))
		c := connect(t, raw, a, server)
		receive(t, writing)
		removed, err := r.RevokeDevice(t.Context(), a.Fingerprint())
		if !removed || err != nil {
			t.Fatalf("RevokeDevice = %v, %v", removed, err)
		}
		if !isClosed(returned) {
			t.Fatal("RevokeDevice returned while the handler was still in its write")
		}
		if writeErr == nil {
			t.Fatal("the write in flight did not fail")
		}
		if err := receive(t, done); err == nil {
			t.Fatal("ServeConn returned no error for a revoked write")
		}
		c.Close()
	}},
}

func TestRevokeDevice(t *testing.T) {
	t.Run("UnknownPin", func(t *testing.T) {
		var r Registry
		server, a, stranger := identity(t), identity(t), identity(t)
		enroll(t, &r, a, Principal{ID: "one", Role: "viewer"})
		link := openEcho(t, &r, server, a)
		removed, err := r.RevokeDevice(t.Context(), stranger.Fingerprint())
		if removed || err != nil {
			t.Fatalf("RevokeDevice of an unknown pin = %v, %v", removed, err)
		}
		if snap := r.snapshot(); len(snap) != 1 || snap[a.Fingerprint()] == nil || len(snap[a.Fingerprint()].live) != 1 {
			t.Fatal("an unknown pin changed the registry")
		}
		if isClosed(link.returned) {
			t.Fatal("an unknown pin ended a link")
		}
		var empty Registry
		if removed, err := empty.RevokeDevice(t.Context(), a.Fingerprint()); removed || err != nil {
			t.Fatalf("RevokeDevice on an empty registry = %v, %v", removed, err)
		}
		r.Revoke("one")
		receive(t, link.done)
	})

	t.Run("InvalidFingerprint", func(t *testing.T) {
		var r Registry
		server, a := identity(t), identity(t)
		enroll(t, &r, a, Principal{ID: "one", Role: "viewer"})
		link := openEcho(t, &r, server, a)
		for _, fp := range []string{"", "bad-pin", a.Fingerprint()[1:], a.Fingerprint() + "0"} {
			if removed, err := r.RevokeDevice(t.Context(), fp); removed || err == nil {
				t.Fatalf("RevokeDevice(%q) = %v, %v", fp, removed, err)
			}
		}
		if snap := r.snapshot(); len(snap) != 1 || len(snap[a.Fingerprint()].live) != 1 || isClosed(link.returned) {
			t.Fatal("an invalid fingerprint changed the registry")
		}
		r.Revoke("one")
		receive(t, link.done)
	})

	t.Run("StuckHandlerTimesOut", func(t *testing.T) {
		var r Registry
		server, a := identity(t), identity(t)
		enroll(t, &r, a, Principal{ID: "one", Role: "viewer"})
		ready, hold := make(chan bool, 1), make(chan struct{})
		raw, done := serve(t, &r, server, HandlerFunc(func(context.Context, Peer, net.Conn) error {
			ready <- true
			<-hold // ignores its context and its closed transport
			return nil
		}))
		connect(t, raw, a, server)
		receive(t, ready)
		ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
		defer cancel()
		removed, err := r.RevokeDevice(ctx, a.Fingerprint())
		if !removed || !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("RevokeDevice = %v, %v", removed, err)
		}
		if len(r.snapshot()) != 0 {
			t.Fatal("the pin of a stuck device is still enrolled")
		}
		select {
		case <-done:
			t.Fatal("ServeConn returned while its handler was held")
		default:
		}
		// A retry while the handler is still held waits for it again: the
		// pin is gone, but the device is not stopped.
		retry, cancelRetry := context.WithTimeout(t.Context(), 20*time.Millisecond)
		defer cancelRetry()
		if _, err := r.RevokeDevice(retry, a.Fingerprint()); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("revocation retry finished while the handler was held: %v", err)
		}
		close(hold)
		receive(t, done)
		// With the handler gone, a second wait is not needed and the pin is gone.
		if removed, err := r.RevokeDevice(t.Context(), a.Fingerprint()); removed || err != nil {
			t.Fatalf("second RevokeDevice = %v, %v", removed, err)
		}
		if n := r.stoppingNow(); n != 0 {
			t.Fatalf("%d stopping sessions kept after their handlers returned", n)
		}
	})

	t.Run("AfterRevokeWaitsForHandler", func(t *testing.T) {
		var r Registry
		server, a := identity(t), identity(t)
		enroll(t, &r, a, Principal{ID: "one", Role: "viewer"})
		ready, hold := make(chan bool, 1), make(chan struct{})
		raw, done := serve(t, &r, server, HandlerFunc(func(context.Context, Peer, net.Conn) error {
			ready <- true
			<-hold
			return nil
		}))
		connect(t, raw, a, server)
		receive(t, ready)
		// Revoke removes the pin without waiting; a later RevokeDevice of the
		// device does not report it stopped while its handler still runs.
		if !r.Revoke("one") {
			t.Fatal("Revoke removed nothing")
		}
		ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
		defer cancel()
		if removed, err := r.RevokeDevice(ctx, a.Fingerprint()); removed || !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("RevokeDevice after Revoke = %v, %v", removed, err)
		}
		close(hold)
		receive(t, done)
		if removed, err := r.RevokeDevice(t.Context(), a.Fingerprint()); removed || err != nil {
			t.Fatalf("RevokeDevice after the handler returned = %v, %v", removed, err)
		}
		if n := r.stoppingNow(); n != 0 {
			t.Fatalf("%d stopping sessions kept after their handlers returned", n)
		}
	})
}

// stoppingNow counts the sessions of removed pins still waited for.
func (r *Registry) stoppingNow() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := 0
	for _, set := range r.stopping {
		n += len(set)
	}
	return n
}
