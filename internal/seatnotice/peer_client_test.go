//go:build linux

package seatnotice

import (
	"context"
	"errors"
	"io"
	"net"
	"strconv"
	"strings"
	"testing"
	"time"
)

// peerClient makes a client of the server at path that wants serverUID.
func peerClient(t *testing.T, path string, serverUID uint32) *Client {
	t.Helper()
	c, err := NewPeerClient(path, serverUID)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// everyCall makes each of the six calls and returns the error of each, by
// name.
func everyCall(c *Client) map[string]error {
	ctx := context.Background()
	out := map[string]error{}
	_, out["Info"] = c.Info(ctx)
	out["Notify"] = c.Notify(ctx, 1)
	_, out["NotifySent"] = c.NotifySent(ctx, 1)
	out["Subscribe"] = c.Subscribe(ctx, sub("a"))
	out["Unsubscribe"] = c.Unsubscribe(ctx, EndpointSHA256(sub("a").Endpoint))
	_, out["WitnessNotice"] = c.WitnessNotice(ctx, WitnessKinds()[0])
	return out
}

func TestPeerClient(t *testing.T) {
	ctx := context.Background()

	t.Run("SameUserAnswered", func(t *testing.T) {
		h := &FakeHandler{}
		if err := h.Subscribe(ctx, sub("a")); err != nil {
			t.Fatal(err)
		}
		// The seat's id is the test's own, so info and notify are served.
		seat := startServer(t, ServeConfig{AllowedUID: uid(), ServeWitness: true, WitnessUID: uid() + 1}, h)
		c := peerClient(t, seat.path, uid())
		if info, err := c.Info(ctx); err != nil || info.Subscriptions != 1 {
			t.Errorf("info: %+v, %v", info, err)
		}
		if err := c.Notify(ctx, 2); err != nil {
			t.Errorf("notify: %v", err)
		}
		if got := h.Notified(); len(got) != 1 || got[0] != 2 {
			t.Errorf("the handler was told %v", got)
		}
		// The witness's id is the test's own, so a witness notice is served.
		h2 := &FakeHandler{}
		if err := h2.Subscribe(ctx, sub("a")); err != nil {
			t.Fatal(err)
		}
		wit := startServer(t, ServeConfig{AllowedUID: uid() + 1, ServeWitness: true, WitnessUID: uid()}, h2)
		wc := peerClient(t, wit.path, uid())
		kind := WitnessKinds()[0]
		if sent, err := wc.WitnessNotice(ctx, kind); err != nil || sent != 1 {
			t.Errorf("witness notice: sent %d, %v", sent, err)
		}
		if got := h2.Witnessed(); len(got) != 1 || got[0] != kind {
			t.Errorf("the handler was told %v", got)
		}
	})

	t.Run("OtherUserWritesNothing", func(t *testing.T) {
		// A hand listener that reads to the end and counts the bytes.
		path := sockPath(t)
		ln, err := net.Listen("unix", path)
		if err != nil {
			t.Fatalf("no Unix sockets: %v", err)
		}
		defer ln.Close()
		got := make(chan int, 1)
		go func() {
			c, err := ln.Accept()
			if err != nil {
				got <- -1
				return
			}
			defer c.Close()
			c.SetReadDeadline(time.Now().Add(5 * time.Second))
			b, _ := io.ReadAll(c)
			got <- len(b)
		}()
		_, err = peerClient(t, path, uid()+1).WitnessNotice(ctx, WitnessKinds()[0])
		if !errors.Is(err, ErrServerPeer) {
			t.Fatalf("a socket of another user: %v", err)
		}
		if n := <-got; n != 0 {
			t.Errorf("the client wrote %d bytes to a socket of another user", n)
		}
		// The same against the real server: its handler saw nothing.
		h := &FakeHandler{}
		s := startServer(t, ServeConfig{AllowedUID: uid() + 1, ServeWitness: true, WitnessUID: uid()}, h)
		if _, err := peerClient(t, s.path, uid()+1).WitnessNotice(ctx, WitnessKinds()[0]); !errors.Is(err, ErrServerPeer) {
			t.Errorf("a server of another user: %v", err)
		}
		untouched(t, "a server of another user", h)
	})

	t.Run("EveryCallChecked", func(t *testing.T) {
		h := &FakeHandler{}
		s := startServer(t, ServeConfig{AllowedUID: uid(), ServeWitness: true, WitnessUID: uid() + 1}, h)
		calls := everyCall(peerClient(t, s.path, uid()+1))
		if len(calls) != 6 {
			t.Fatalf("%d calls were made, want 6", len(calls))
		}
		for name, err := range calls {
			if !errors.Is(err, ErrServerPeer) {
				t.Errorf("%s: %v", name, err)
			}
		}
		untouched(t, "a server of another user", h)
		// The same calls of a client that wants the right user reach it.
		if err := peerClient(t, s.path, uid()).Notify(ctx, 1); err != nil {
			t.Errorf("the right user: %v", err)
		}
	})

	t.Run("UnreadablePeerRefused", func(t *testing.T) {
		h := &FakeHandler{}
		s := startServer(t, ServeConfig{AllowedUID: uid(), ServeWitness: true, WitnessUID: uid() + 1}, h)
		c := peerClient(t, s.path, uid())
		c.peerUID = func(net.Conn) (uint32, error) { return 0, errors.New("no") }
		for name, err := range everyCall(c) {
			if !errors.Is(err, ErrServerPeer) {
				t.Errorf("%s: %v", name, err)
			}
		}
		untouched(t, "an unreadable server", h)
	})

	t.Run("PlainClientUnchanged", func(t *testing.T) {
		h := &FakeHandler{}
		s := startServer(t, ServeConfig{AllowedUID: uid()}, h)
		c := s.client(t)
		// Even a seam that reports another id is not looked at: the check
		// belongs to NewPeerClient only.
		c.peerUID = func(net.Conn) (uint32, error) { return uid() + 1, nil }
		if err := c.Notify(ctx, 3); err != nil {
			t.Fatalf("a plain client was refused: %v", err)
		}
		if got := h.Notified(); len(got) != 1 || got[0] != 3 {
			t.Errorf("the handler was told %v", got)
		}
	})

	t.Run("RefusalNamesNothing", func(t *testing.T) {
		const want = "seatnotice: the socket is served by a user other than the notifier's"
		if ErrServerPeer.Error() != want {
			t.Errorf("the error says %q", ErrServerPeer.Error())
		}
		h := &FakeHandler{}
		s := startServer(t, ServeConfig{AllowedUID: uid()}, h)
		_, err := peerClient(t, s.path, uid()+1).Info(ctx)
		if err == nil || err.Error() != want {
			t.Fatalf("the refusal says %v", err)
		}
		for _, bad := range []string{s.path, strconv.Itoa(int(uid())), strconv.Itoa(int(uid()) + 1)} {
			if strings.Contains(err.Error(), bad) {
				t.Errorf("the refusal names %q", bad)
			}
		}
	})

	t.Run("NeedsAnAbsolutePath", func(t *testing.T) {
		for _, p := range []string{"", "n.sock", "./n.sock", "../x"} {
			if c, err := NewPeerClient(p, uid()); err == nil || c != nil {
				t.Errorf("%q was accepted", p)
			}
		}
	})
}
