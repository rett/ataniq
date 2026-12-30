package transport

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"slices"
	"sync"
	"testing"
	"time"

	"ataniq/internal/renderbroker/rbstate"
)

// tcpCounter is a plain TCP listener on loopback that counts the
// connections it accepts and closes each one.
type tcpCounter struct {
	ln       net.Listener
	mu       sync.Mutex
	accepted int
	got      chan struct{}
}

func newTCPCounter(t *testing.T) *tcpCounter {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	c := &tcpCounter{ln: ln, got: make(chan struct{}, 16)}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			c.mu.Lock()
			c.accepted++
			c.mu.Unlock()
			conn.Close()
			select {
			case c.got <- struct{}{}:
			default:
			}
		}
	}()
	return c
}

func (c *tcpCounter) port() uint16 { return uint16(c.ln.Addr().(*net.TCPAddr).Port) }

func (c *tcpCounter) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.accepted
}

// pinHooks are test hooks on the fake resolved and the counter's port: every
// address is global and the host has no address of its own, unless the
// test changes them.
func pinHooks(f *fakeResolved, c *tcpCounter) hooks {
	return hooks{
		resolverSocket: f.path,
		global:         func(netip.Addr) bool { return true },
		ownAddrs:       func() ([]netip.Addr, error) { return nil, nil },
		port:           c.port(),
	}
}

func newTestPinned(t *testing.T, hosts []string, h hooks) *PinnedDialer {
	t.Helper()
	d, err := newPinnedDialer(hosts, h)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// TestPinnedDialerNeedsNoCredentials: the dialer is made from host names
// alone, with the real hooks; nothing asks for a credential.
func TestPinnedDialerNeedsNoCredentials(t *testing.T) {
	d, err := NewPinnedDialer([]string{apiHost, dlHost})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(d.Hosts(), []string{apiHost, dlHost}) {
		t.Errorf("hosts %v", d.Hosts())
	}
	if d.h.port != 443 || d.h.resolverSocket != ResolvedSocket || d.h.global == nil || d.h.ownAddrs == nil {
		t.Errorf("not the real hooks: port %d, resolver %q", d.h.port, d.h.resolverSocket)
	}
}

// TestPinnedDialerRefusesEmptyAndBadNames: an empty list and every name that
// is not an exact host name are refused, whichever constructor is used.
func TestPinnedDialerRefusesEmptyAndBadNames(t *testing.T) {
	f := newFakeResolved(t)
	h := pinHooks(f, newTCPCounter(t))
	for name, hosts := range map[string][]string{
		"no list":        nil,
		"empty list":     {},
		"empty name":     {""},
		"IPv4 literal":   {"192.0.2.1"},
		"IPv6 literal":   {"2001:db8::1"},
		"upper case":     {"API.example.com"},
		"trailing dot":   {"api.example.com."},
		"with a port":    {"api.example.com:443"},
		"one bad of two": {apiHost, "Bad.example.com"},
	} {
		if d, err := NewPinnedDialer(hosts); err == nil || d != nil {
			t.Errorf("%s: NewPinnedDialer answered %v, %v", name, d, err)
		}
		if d, err := newPinnedDialer(hosts, h); err == nil || d != nil {
			t.Errorf("%s: newPinnedDialer answered %v, %v", name, d, err)
		}
	}
	if len(f.asked()) != 0 {
		t.Errorf("resolver asked %v", f.asked())
	}
}

// TestPinnedDialerRefusesUnlisted: an address whose host is not byte-equal
// to a listed name, or whose port is not 443, is refused as not pinned
// before any resolve; the resolver is never asked.
func TestPinnedDialerRefusesUnlisted(t *testing.T) {
	f := newFakeResolved(t)
	for _, name := range []string{apiHost, notPinned, "API.example.com", "api.example.com."} {
		f.set(name, addresses("127.0.0.1"))
	}
	c := newTCPCounter(t)
	d := newTestPinned(t, []string{apiHost}, pinHooks(f, c))
	for _, address := range []string{
		notPinned + ":443",     // unlisted host
		"127.0.0.1:443",        // IPv4 literal
		"[::1]:443",            // IPv6 literal
		"API.example.com:443",  // upper case
		"api.example.com.:443", // trailing dot
		apiHost + ":80",        // port 80
		apiHost + ":8443",      // port 8443
		apiHost,                // no port
		":443",                 // no host
	} {
		conn, err := d.DialContext(t.Context(), "tcp", address)
		if conn != nil {
			conn.Close()
		}
		if !errors.Is(err, ErrHostNotPinned) || !errors.Is(err, rbstate.ErrNotSent) {
			t.Errorf("%s: got %v", address, err)
		}
	}
	if got := f.asked(); len(got) != 0 {
		t.Errorf("resolver asked %v", got)
	}
	if n := c.count(); n != 0 {
		t.Errorf("connections %d", n)
	}
}

// TestPinnedDialerRefusesWholeName: one refused address among several, in
// any position, refuses the whole name before any socket is made.
func TestPinnedDialerRefusesWholeName(t *testing.T) {
	f := newFakeResolved(t)
	c := newTCPCounter(t)
	h := pinHooks(f, c)
	private := netip.MustParsePrefix("10.0.0.0/8")
	h.global = func(a netip.Addr) bool { return !private.Contains(a) }
	h.ownAddrs = func() ([]netip.Addr, error) { return []netip.Addr{netip.MustParseAddr("127.0.0.2")}, nil }
	d := newTestPinned(t, []string{apiHost}, h)
	for _, tc := range []struct {
		reply string
		want  error
	}{
		{addresses("127.0.0.1", "10.1.2.3"), ErrAddressRefused},
		{addresses("10.1.2.3", "127.0.0.1"), ErrAddressRefused},
		{addresses("127.0.0.1", "::1", "10.9.9.9"), ErrAddressRefused},
		{addresses("127.0.0.1", "127.0.0.2"), ErrOwnAddress},
		{addresses("::ffff:127.0.0.2", "127.0.0.1"), ErrOwnAddress},
	} {
		f.set(apiHost, tc.reply)
		conn, err := d.DialContext(t.Context(), "tcp", apiHost+":443")
		if conn != nil {
			conn.Close()
		}
		if !errors.Is(err, tc.want) || !errors.Is(err, rbstate.ErrTransportRefused) {
			t.Errorf("%s: got %v, want %v", tc.reply, err, tc.want)
		}
	}
	if n := c.count(); n != 0 {
		t.Errorf("connections %d", n)
	}
}

// TestPinnedDialerControlRechecks: the dialer's Control refuses a
// non-global address, an own address and a network other than TCP, and the
// dial goes through it: an address that passes the check before the dial and
// fails it at the socket is refused, and no connection is made.
func TestPinnedDialerControlRechecks(t *testing.T) {
	f := newFakeResolved(t)
	f.set(apiHost, addresses("127.0.0.1"))
	c := newTCPCounter(t)
	h := pinHooks(f, c)
	h.global = globalUnicast
	h.ownAddrs = func() ([]netip.Addr, error) { return []netip.Addr{netip.MustParseAddr("93.184.216.34")}, nil }
	d := newTestPinned(t, []string{apiHost}, h)
	for _, tc := range []struct {
		network, address string
		want             error
	}{
		{"tcp4", "10.0.0.1:443", ErrAddressRefused},
		{"tcp4", "127.0.0.1:443", ErrAddressRefused},
		{"tcp6", "[fe80::1%eth0]:443", ErrAddressRefused},
		{"tcp4", "93.184.216.34:443", ErrOwnAddress},
		{"udp4", "1.1.1.1:443", ErrAddressRefused},
		{"udp", "1.1.1.1:443", ErrAddressRefused},
		{"tcp4", "not-an-address:443", ErrAddressRefused},
	} {
		if err := d.h.control(tc.network, tc.address, nil); !errors.Is(err, tc.want) {
			t.Errorf("%s %s: got %v, want %v", tc.network, tc.address, err, tc.want)
		}
	}
	if err := d.h.control("tcp4", "1.1.1.1:443", nil); err != nil {
		t.Errorf("a public address was refused: %v", err)
	}

	// The check before the dial passes the loopback address once; the
	// socket's Control sees it again and refuses it.
	var mu sync.Mutex
	calls := 0
	d.h.global = func(netip.Addr) bool {
		mu.Lock()
		defer mu.Unlock()
		calls++
		return calls == 1
	}
	d.h.ownAddrs = func() ([]netip.Addr, error) { return nil, nil }
	conn, err := d.DialContext(t.Context(), "tcp", apiHost+":443")
	if conn != nil {
		conn.Close()
	}
	mu.Lock()
	checks := calls
	mu.Unlock()
	if !errors.Is(err, ErrAddressRefused) || checks != 2 {
		t.Errorf("Control at the dial: %v after %d checks", err, checks)
	}
	if n := c.count(); n != 0 {
		t.Errorf("connections %d", n)
	}
}

// TestPinnedDialerDialsListedHost: a listed host resolved through the fake
// resolved connects to the resolved address on the hooks' port.
func TestPinnedDialerDialsListedHost(t *testing.T) {
	f := newFakeResolved(t)
	f.set(apiHost, addresses("127.0.0.1"))
	c := newTCPCounter(t)
	d := newTestPinned(t, []string{dlHost, apiHost}, pinHooks(f, c))
	conn, err := d.DialContext(t.Context(), "tcp", apiHost+":443")
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if got, want := conn.RemoteAddr().String(), c.ln.Addr().String(); got != want {
		t.Errorf("connected to %s, want %s", got, want)
	}
	select {
	case <-c.got:
	case <-time.After(5 * time.Second):
		t.Fatal("the listener saw no connection")
	}
	if got := f.asked(); !slices.Equal(got, []string{apiHost}) {
		t.Errorf("resolver asked %v", got)
	}
}

// TestPinnedDialerHostsIsACopy: neither the caller's list nor the answer of
// Hosts reaches the dialer's own list.
func TestPinnedDialerHostsIsACopy(t *testing.T) {
	in := []string{apiHost, dlHost}
	d, err := NewPinnedDialer(in)
	if err != nil {
		t.Fatal(err)
	}
	in[0] = notPinned
	out := d.Hosts()
	if !slices.Equal(out, []string{apiHost, dlHost}) {
		t.Fatalf("hosts after the caller's edit %v", out)
	}
	out[1] = notPinned
	if !slices.Equal(d.Hosts(), []string{apiHost, dlHost}) {
		t.Errorf("hosts after an edit of the answer %v", d.Hosts())
	}
	if d.listed(notPinned) || !d.listed(apiHost) || !d.listed(dlHost) {
		t.Error("the edits reached the pinned list")
	}
}

// TestPinnedDialerHonoursContext: the caller's context bounds the dial; a
// context that ends while the resolver is silent ends the dial with a
// resolver error, by a deadline and by a cancel.
func TestPinnedDialerHonoursContext(t *testing.T) {
	f := newFakeResolved(t)
	f.mu.Lock()
	f.silent = true
	f.mu.Unlock()
	c := newTCPCounter(t)
	d := newTestPinned(t, []string{apiHost}, pinHooks(f, c))

	for _, tc := range []struct {
		name string
		ctx  func() (context.Context, context.CancelFunc)
	}{
		{"deadline", func() (context.Context, context.CancelFunc) {
			return context.WithTimeout(context.Background(), 100*time.Millisecond)
		}},
		{"cancel", func() (context.Context, context.CancelFunc) {
			ctx, cancel := context.WithCancel(context.Background())
			time.AfterFunc(100*time.Millisecond, cancel)
			return ctx, cancel
		}},
	} {
		ctx, stop := tc.ctx()
		asked := len(f.asked())
		start := time.Now()
		conn, err := d.DialContext(ctx, "tcp", apiHost+":443")
		took := time.Since(start)
		stop()
		if conn != nil {
			conn.Close()
		}
		if !errors.Is(err, ErrResolver) || !errors.Is(err, rbstate.ErrNotSent) {
			t.Errorf("%s: got %v", tc.name, err)
		}
		if len(f.asked()) != asked+1 {
			t.Errorf("%s: the resolver was not waiting", tc.name)
		}
		if took > 5*time.Second {
			t.Errorf("%s: the dial took %v", tc.name, took)
		}
	}
	if n := c.count(); n != 0 {
		t.Errorf("connections %d", n)
	}
}

// TestTransportAndPinnedDialerAgree: on the same hooks and the same host
// list, the Transport's dial and the PinnedDialer answer alike, for every
// sentinel the core and the callers test.
func TestTransportAndPinnedDialerAgree(t *testing.T) {
	f := newFakeResolved(t)
	c := newTCPCounter(t)
	h := pinHooks(f, c)
	private := netip.MustParsePrefix("10.0.0.0/8")
	h.global = func(a netip.Addr) bool { return !private.Contains(a) }
	h.ownAddrs = func() ([]netip.Addr, error) { return []netip.Addr{netip.MustParseAddr("127.0.0.2")}, nil }
	hosts := []string{apiHost, dlHost}
	tr, err := newTransport(Options{Allow: hosts, Hosts: hosts, Credentials: keys{"bfl": key}}, h)
	if err != nil {
		t.Fatal(err)
	}
	d := newTestPinned(t, hosts, h)
	sentinels := []error{ErrHostNotPinned, ErrResolver, ErrAddressRefused, ErrOwnAddress,
		rbstate.ErrNotSent, rbstate.ErrTransportRefused}
	for _, tc := range []struct {
		name, address, reply string // an empty reply: the name is not known
		want                 error  // nil: connected
	}{
		{"listed, loopback", apiHost + ":443", addresses("127.0.0.1"), nil},
		{"second listed host", dlHost + ":443", addresses("127.0.0.1"), nil},
		{"unlisted", notPinned + ":443", addresses("127.0.0.1"), ErrHostNotPinned},
		{"IP literal", "127.0.0.1:443", "", ErrHostNotPinned},
		{"upper case", "API.example.com:443", addresses("127.0.0.1"), ErrHostNotPinned},
		{"port 80", apiHost + ":80", addresses("127.0.0.1"), ErrHostNotPinned},
		{"no port", apiHost, addresses("127.0.0.1"), ErrHostNotPinned},
		{"unknown name", apiHost + ":443", "", ErrResolver},
		{"error reply", apiHost + ":443", `{"error":"io.systemd.Resolve.NoNameServers","parameters":{}}`, ErrResolver},
		{"malformed reply", apiHost + ":443", `not json`, ErrResolver},
		{"no address", apiHost + ":443", `{"parameters":{"addresses":[]}}`, ErrResolver},
		{"non-global", apiHost + ":443", addresses("10.1.2.3"), ErrAddressRefused},
		{"non-global among good", apiHost + ":443", addresses("127.0.0.1", "10.1.2.3"), ErrAddressRefused},
		{"own address", apiHost + ":443", addresses("127.0.0.2"), ErrOwnAddress},
		{"own address among good", apiHost + ":443", addresses("127.0.0.1", "::ffff:127.0.0.2"), ErrOwnAddress},
	} {
		host, _, _ := net.SplitHostPort(tc.address)
		if host == "" {
			host = tc.address
		}
		f.mu.Lock()
		delete(f.answers, host)
		f.mu.Unlock()
		if tc.reply != "" {
			f.set(host, tc.reply)
		}
		var errs [2]error
		for i, dial := range []func(context.Context, string, string) (net.Conn, error){tr.dial, d.DialContext} {
			conn, err := dial(t.Context(), "tcp", tc.address)
			if conn != nil {
				conn.Close()
			}
			errs[i] = err
		}
		if tc.want == nil {
			if errs[0] != nil || errs[1] != nil {
				t.Errorf("%s: transport %v, pinned %v", tc.name, errs[0], errs[1])
			}
			continue
		}
		if !errors.Is(errs[0], tc.want) || !errors.Is(errs[1], tc.want) {
			t.Errorf("%s: transport %v, pinned %v, want %v", tc.name, errs[0], errs[1], tc.want)
		}
		for _, s := range sentinels {
			if errors.Is(errs[0], s) != errors.Is(errs[1], s) {
				t.Errorf("%s: transport %v and pinned %v differ on %v", tc.name, errs[0], errs[1], s)
			}
		}
	}
}
