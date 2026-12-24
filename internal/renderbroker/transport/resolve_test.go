package transport

import (
	"bufio"
	"context"
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// TestResolveWire: one ResolveHostname call, NUL-terminated JSON, and the
// addresses of the reply in order.
func TestResolveWire(t *testing.T) {
	f := newFakeResolved(t)
	f.set(apiHost, addresses("93.184.216.34", "2a00:1450:4001::1"))
	got, err := resolve(t.Context(), f.path, apiHost)
	if err != nil {
		t.Fatal(err)
	}
	want := []netip.Addr{netip.MustParseAddr("93.184.216.34"), netip.MustParseAddr("2a00:1450:4001::1")}
	if !slices.Equal(got, want) {
		t.Errorf("addresses %v", got)
	}
	f.mu.Lock()
	raw := slices.Clone(f.raw)
	f.mu.Unlock()
	if !slices.Equal(raw, []string{`{"method":"io.systemd.Resolve.ResolveHostname","parameters":{"name":"api.example.com"}}`}) {
		t.Errorf("sent %q", raw)
	}
}

// TestResolverMissingFailsClosed: without resolved's socket nothing is
// resolved by any other means and nothing is dialled.
func TestResolverMissingFailsClosed(t *testing.T) {
	p := newProvider(t, ok)
	dir := t.TempDir()
	r := newRig(t, p, func(_ *Options, h *hooks) { h.resolverSocket = filepath.Join(dir, "absent.sock") })
	if _, err := r.t.Send(submitTo("https://" + apiHost + "/v1/flux")); !errors.Is(err, ErrResolver) {
		t.Fatalf("missing socket: %v", err)
	}
	notSocket := filepath.Join(dir, "plain")
	if err := os.WriteFile(notSocket, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	r.t.h.resolverSocket = notSocket
	if _, err := r.t.Send(submitTo("https://" + apiHost + "/v1/flux")); !errors.Is(err, ErrResolver) {
		t.Fatalf("not a socket: %v", err)
	}
	if n := p.connections(); n != 0 {
		t.Errorf("connections %d", n)
	}
}

// TestResolverFailingFailsClosed: an error reply, an empty or malformed
// reply, and a resolver that never answers all fail closed.
func TestResolverFailingFailsClosed(t *testing.T) {
	p := newProvider(t, ok)
	r := newRig(t, p, nil)
	for name, reply := range map[string]string{
		"error reply":       `{"error":"io.systemd.Resolve.NoNameServers","parameters":{}}`,
		"no addresses":      `{"parameters":{"addresses":[],"name":"x","flags":0}}`,
		"no parameters":     `{}`,
		"not JSON":          `not json`,
		"two objects":       `{"parameters":{}} {"parameters":{}}`,
		"family and length": `{"parameters":{"addresses":[{"ifindex":2,"family":2,"address":[0,0,0,0,0,0,0,0,0,0,0,0,0,0,0,1]}]}}`,
		"unknown family":    `{"parameters":{"addresses":[{"ifindex":2,"family":1,"address":[127,0,0,1]}]}}`,
		"byte out of range": `{"parameters":{"addresses":[{"ifindex":2,"family":2,"address":[127,0,0,256]}]}}`,
		"base64 address":    `{"parameters":{"addresses":[{"ifindex":2,"family":2,"address":"fwAAAQ=="}]}}`,
	} {
		r.resolved.set(apiHost, reply)
		if _, err := r.t.Send(submitTo("https://" + apiHost + "/v1/flux")); !errors.Is(err, ErrResolver) {
			t.Errorf("%s: got %v", name, err)
		}
	}
	r.resolved.mu.Lock()
	r.resolved.silent = true
	r.resolved.mu.Unlock()
	s := submitTo("https://" + apiHost + "/v1/flux")
	// A second: the resolver must be asked before the deadline, and a busy host
	// can hold the client up for longer than a few hundred milliseconds.
	s.Deadline = time.Now().Add(time.Second)
	start := time.Now()
	// The client answers the spent deadline itself, whichever error the
	// resolver call ended with.
	asked := len(r.resolved.asked())
	if _, err := r.t.Send(s); err == nil {
		t.Error("silent resolver: an answer")
	}
	// The resolver records a question on its own goroutine, which may lag a
	// moment behind the client's return.
	for end := time.Now().Add(5 * time.Second); len(r.resolved.asked()) < asked+1 && time.Now().Before(end); {
		time.Sleep(5 * time.Millisecond)
	}
	if len(r.resolved.asked()) != asked+1 {
		t.Error("silent resolver: not asked")
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Errorf("silent resolver held the request %v", d)
	}
	if n := p.connections(); n != 0 {
		t.Errorf("connections %d", n)
	}
}

// TestResolveCancelled: a cancelled context ends a call that has no
// deadline.
func TestResolveCancelled(t *testing.T) {
	f := newFakeResolved(t)
	f.mu.Lock()
	f.silent = true
	f.mu.Unlock()
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(50 * time.Millisecond)
		cancel()
	}()
	if _, err := resolve(ctx, f.path, apiHost); !errors.Is(err, ErrResolver) {
		t.Fatalf("got %v", err)
	}
}

// TestReadMessage: a long reply is read whole up to the bound, a longer one
// and an unterminated one are refused.
func TestReadMessage(t *testing.T) {
	long := strings.Repeat("a", 10_000)
	got, err := readMessage(bufio.NewReaderSize(strings.NewReader(long+"\x00rest"), 16))
	if err != nil || string(got) != long {
		t.Fatalf("long message: %d bytes, %v", len(got), err)
	}
	if _, err := readMessage(bufio.NewReader(strings.NewReader(strings.Repeat("a", maxReply+1) + "\x00"))); err == nil {
		t.Error("an over-long reply was read")
	}
	if _, err := readMessage(bufio.NewReader(strings.NewReader("{}"))); err == nil {
		t.Error("an unterminated reply was read")
	}
}
