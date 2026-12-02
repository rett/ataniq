package seatnotice

import (
	"context"
	"errors"
	"io"
	"net"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

// Witness makes the slow handler of TestNotifyHasItsOwnDeadline answer the
// witness operation as slowly as notify.
func (h *slowHandler) Witness(ctx context.Context, kind string) (int, error) {
	if err := h.wait(ctx); err != nil {
		return 0, err
	}
	return h.FakeHandler.Witness(ctx, kind)
}

// ask sends one raw request frame and returns every byte the server wrote
// before it closed.
func ask(t *testing.T, path string, req []byte) []byte {
	t.Helper()
	conn, err := net.Dial("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.Write(req)
	conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	b, err := io.ReadAll(conn)
	// A peer closed unread resets the connection: its request was not read.
	if err != nil && !errors.Is(err, syscall.ECONNRESET) {
		t.Fatalf("the server did not close: %v", err)
	}
	return b
}

// seatOps are a valid request of each of the seat's four operations.
func seatOps() map[string][]byte {
	return map[string][]byte{
		OpInfo:        frame(`{"op":"info"}`),
		OpNotify:      frame(`{"op":"notify","n":2}`),
		OpSubscribe:   frame(`{"op":"subscribe","sub":` + subJSON(sub("a")) + `}`),
		OpUnsubscribe: frame(`{"op":"unsubscribe","endpoint_sha256":"` + EndpointSHA256(sub("a").Endpoint) + `"}`),
	}
}

// untouched fails when the handler saw any call.
func untouched(t *testing.T, what string, h *FakeHandler) {
	t.Helper()
	if len(h.Witnessed()) != 0 || len(h.Notified()) != 0 || len(h.Subscriptions()) != 0 || h.Infos() != 0 {
		t.Errorf("%s: the handler was called: witness %v, notify %v, subscriptions %d, info %d",
			what, h.Witnessed(), h.Notified(), len(h.Subscriptions()), h.Infos())
	}
}

// countingListener counts the connections Serve accepted.
type countingListener struct {
	net.Listener
	n atomic.Int32
}

func (l *countingListener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err == nil {
		l.n.Add(1)
	}
	return c, err
}

func TestWitnessOp(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("peer credentials are Linux only")
	}
	ctx := context.Background()

	t.Run("RoundTrip", func(t *testing.T) {
		h := &FakeHandler{}
		for _, n := range []string{"a", "b"} {
			if err := h.Subscribe(ctx, sub(n)); err != nil {
				t.Fatal(err)
			}
		}
		s := startServer(t, ServeConfig{AllowedUID: uid() + 1, ServeWitness: true, WitnessUID: uid()}, h)
		c := s.client(t)
		for _, k := range WitnessKinds() {
			sent, err := c.WitnessNotice(ctx, k)
			if err != nil || sent != 2 {
				t.Errorf("%s: sent %d, %v", k, sent, err)
			}
		}
		if got := strings.Join(h.Witnessed(), ","); got != strings.Join(WitnessKinds(), ",") {
			t.Errorf("the handler was told %s", got)
		}
		// The raw frame of each kind is exactly the op and the kind.
		var mu sync.Mutex
		var seen []string
		path := rawServer(t, func(c net.Conn) {
			b, err := readFrame(c)
			if err != nil {
				return
			}
			mu.Lock()
			seen = append(seen, string(b))
			mu.Unlock()
			writeFrame(c, []byte(`{"ok":true,"sent":1}`))
		})
		rc, _ := NewClient(path)
		for _, k := range WitnessKinds() {
			if sent, err := rc.WitnessNotice(ctx, k); err != nil || sent != 1 {
				t.Errorf("raw %s: sent %d, %v", k, sent, err)
			}
		}
		mu.Lock()
		defer mu.Unlock()
		if len(seen) != len(WitnessKinds()) {
			t.Fatalf("frames %q", seen)
		}
		for i, k := range WitnessKinds() {
			if want := `{"op":"witness","kind":"` + k + `"}`; seen[i] != want {
				t.Errorf("frame %q, want %q", seen[i], want)
			}
		}
		// The kinds are a fresh copy, in their fixed order.
		ks := WitnessKinds()
		ks[0] = "x"
		if WitnessKinds()[0] != WitnessTest {
			t.Error("WitnessKinds shares its slice")
		}
		if strings.Join(WitnessKinds(), ",") != "test,reclaim,reclaim-resumed,claim-after-yield,hold" {
			t.Errorf("kinds %v", WitnessKinds())
		}
		// The client refuses to send a kind that is not one.
		if _, err := rc.WitnessNotice(ctx, "Reclaim"); !errors.Is(err, ErrProtocol) {
			t.Errorf("an unknown kind: %v", err)
		}
	})

	t.Run("StrictKind", func(t *testing.T) {
		bad := []string{
			`{"op":"witness","kind":"unknown"}`,
			`{"op":"witness","kind":"RECLAIM"}`,
			`{"op":"witness","kind":"Test"}`,
			`{"op":"witness","kind":""}`,
			`{"op":"witness","kind":null}`,
			`{"op":"witness","kind":1}`,
			`{"op":"witness","kind":["test"]}`,
			`{"op":"witness"}`,
			`{"op":"witness","kind":"test","x":1}`,
			`{"op":"witness","kind":"test","n":1}`,
			`{"op":"witness","kind":"test","kind":"test"}`,
			`{"op":"witness","Kind":"test"}`,
			`{"op":"Witness","kind":"test"}`,
		}
		for _, p := range bad {
			if _, err := decodeRequest([]byte(p)); !errors.Is(err, ErrProtocol) {
				t.Errorf("%s: decoded (%v)", p, err)
			}
		}
		h := &FakeHandler{}
		s := startServer(t, ServeConfig{AllowedUID: uid() + 1, ServeWitness: true, WitnessUID: uid()}, h)
		for _, p := range bad {
			if b := ask(t, s.path, frame(p)); len(b) != 0 {
				t.Errorf("%s: answered %q", p, b)
			}
		}
		untouched(t, "malformed kinds", h)
	})

	t.Run("SeatCannotSendWitness", func(t *testing.T) {
		h := &FakeHandler{}
		cfg := ServeConfig{AllowedUID: 4242, ServeWitness: true, WitnessUID: 4343,
			peerUID: func(net.Conn) (uint32, error) { return 4242, nil }}
		s := startServer(t, cfg, h)
		for _, k := range WitnessKinds() {
			if b := ask(t, s.path, frame(`{"op":"witness","kind":"`+k+`"}`)); len(b) != 0 {
				t.Errorf("%s from the seat's peer: answered %q", k, b)
			}
		}
		untouched(t, "the seat's witness requests", h)
		// The seat's own operations are still served to it.
		if _, err := s.client(t).Info(ctx); err != nil {
			t.Errorf("the seat's info: %v", err)
		}
	})

	t.Run("WitnessCannotSendSeatOps", func(t *testing.T) {
		h := &FakeHandler{}
		cfg := ServeConfig{AllowedUID: 4242, ServeWitness: true, WitnessUID: 4343,
			peerUID: func(net.Conn) (uint32, error) { return 4343, nil }}
		s := startServer(t, cfg, h)
		for op, req := range seatOps() {
			if b := ask(t, s.path, req); len(b) != 0 {
				t.Errorf("%s from the witness's peer: answered %q", op, b)
			}
		}
		untouched(t, "the witness's seat requests", h)
		// The witness operation is still served to it.
		if _, err := s.client(t).WitnessNotice(ctx, WitnessTest); err != nil {
			t.Errorf("the witness's notice: %v", err)
		}
	})

	t.Run("OtherPeerClosed", func(t *testing.T) {
		h := &FakeHandler{}
		cfg := ServeConfig{AllowedUID: 4242, ServeWitness: true, WitnessUID: 4343,
			peerUID: func(net.Conn) (uint32, error) { return 4444, nil }}
		s := startServer(t, cfg, h)
		reqs := seatOps()
		reqs[OpWitness] = frame(`{"op":"witness","kind":"test"}`)
		for op, req := range reqs {
			if b := ask(t, s.path, req); len(b) != 0 {
				t.Errorf("%s from a third id: answered %q", op, b)
			}
		}
		untouched(t, "a third id", h)
	})

	t.Run("SameUIDRefused", func(t *testing.T) {
		ln, err := net.Listen("unix", sockPath(t))
		if err != nil {
			t.Fatalf("no Unix sockets: %v", err)
		}
		defer ln.Close()
		cl := &countingListener{Listener: ln}
		done := make(chan error, 1)
		go func() {
			done <- Serve(ctx, cl, &FakeHandler{}, ServeConfig{AllowedUID: uid(), ServeWitness: true, WitnessUID: uid()})
		}()
		select {
		case err := <-done:
			if err == nil {
				t.Error("Serve with the same id for both peers returned nil")
			}
		case <-time.After(5 * time.Second):
			t.Fatal("Serve with the same id for both peers is serving")
		}
		if n := cl.n.Load(); n != 0 {
			t.Errorf("Serve accepted %d connections", n)
		}
	})

	t.Run("NotifyDeadline", func(t *testing.T) {
		h := &slowHandler{}
		h.set(600 * time.Millisecond)
		// startServer takes a *FakeHandler; the slow one is served by hand.
		path := sockPath(t)
		ln, err := net.Listen("unix", path)
		if err != nil {
			t.Fatalf("no Unix sockets: %v", err)
		}
		sctx, cancel := context.WithCancel(ctx)
		done := make(chan error, 1)
		go func() {
			done <- Serve(sctx, ln, h, ServeConfig{AllowedUID: uid() + 1, ServeWitness: true, WitnessUID: uid(),
				Deadline: 200 * time.Millisecond, NotifyDeadline: 2 * time.Second})
		}()
		t.Cleanup(func() { cancel(); <-done })
		c, _ := NewClient(path)
		c.Deadline, c.NotifyDeadline = 200*time.Millisecond, 2*time.Second
		if _, err := c.WitnessNotice(ctx, WitnessReclaim); err != nil {
			t.Errorf("a witness notice that took 600ms, with 2s for it: %v", err)
		}
		if got := h.FakeHandler.Witnessed(); len(got) != 1 || got[0] != WitnessReclaim {
			t.Errorf("the handler was told %v", got)
		}
		// The client's side: the witness operation is bounded by
		// NotifyDeadline, not Deadline.
		h.set(5 * time.Second)
		c.NotifyDeadline = 300 * time.Millisecond
		start := time.Now()
		if _, err := c.WitnessNotice(ctx, WitnessHold); err == nil || time.Since(start) > 2*time.Second {
			t.Errorf("a witness notice held %v: %v", time.Since(start), err)
		}
	})

	t.Run("WithoutWitnessUnchanged", func(t *testing.T) {
		h := &FakeHandler{}
		s := startServer(t, ServeConfig{AllowedUID: uid()}, h)
		if b := ask(t, s.path, frame(`{"op":"witness","kind":"test"}`)); len(b) != 0 {
			t.Errorf("a witness request from the seat's id: answered %q", b)
		}
		h2 := &FakeHandler{}
		other := startServer(t, ServeConfig{AllowedUID: 4242, peerUID: func(net.Conn) (uint32, error) { return 4343, nil }}, h2)
		if b := ask(t, other.path, frame(`{"op":"witness","kind":"test"}`)); len(b) != 0 {
			t.Errorf("a witness request from another id: answered %q", b)
		}
		if len(h.Witnessed()) != 0 || len(h2.Witnessed()) != 0 {
			t.Error("a witness request reached a handler without ServeWitness")
		}
		untouched(t, "another id", h2)
		c := s.client(t)
		if _, err := c.Info(ctx); err != nil {
			t.Errorf("info: %v", err)
		}
		if err := c.Subscribe(ctx, sub("a")); err != nil {
			t.Errorf("subscribe: %v", err)
		}
		if sent, err := c.NotifySent(ctx, 3); err != nil || sent != 1 {
			t.Errorf("notify: %d, %v", sent, err)
		}
		if err := c.Unsubscribe(ctx, EndpointSHA256(sub("a").Endpoint)); err != nil {
			t.Errorf("unsubscribe: %v", err)
		}
	})
}
