package transport

import (
	"errors"
	"net"
	"net/netip"
	"testing"
)

// TestGlobalUnicast: private, loopback, link-local and every other
// special-purpose range is refused; public addresses pass.
func TestGlobalUnicast(t *testing.T) {
	for _, s := range []string{
		"10.0.0.1", "172.16.0.1", "172.31.255.254", "192.168.1.1", // private
		"127.0.0.1", "127.1.2.3", "::1", // loopback
		"169.254.1.1", "fe80::1", "fe80::1%eth0", // link-local
		"fc00::1", "fd12:3456::1", "fec0::1", // unique and site local
		"0.0.0.0", "0.1.2.3", "::", // unspecified, this network
		"100.64.0.1", "192.0.0.8", "192.0.2.1", "198.18.0.1", "198.51.100.7", "203.0.113.9", "192.88.99.1",
		"224.0.0.1", "239.255.255.250", "240.0.0.1", "255.255.255.255", "ff02::1",
		"::ffff:127.0.0.1", "::ffff:10.0.0.1", "::ffff:169.254.169.254", // IPv4-mapped
		"64:ff9b::a00:1", "64:ff9b:1::1", "100::1", "2001::1", "2001:db8::1", "2002:a00:1::1", "3fff::1", "5f00::1",
	} {
		if globalUnicast(netip.MustParseAddr(s)) {
			t.Errorf("%s passed", s)
		}
	}
	for _, s := range []string{"1.1.1.1", "8.8.8.8", "93.184.216.34", "2606:4700:4700::1111", "2a00:1450:4001::1",
		"::ffff:1.1.1.1"} {
		if !globalUnicast(netip.MustParseAddr(s)) {
			t.Errorf("%s refused", s)
		}
	}
	if globalUnicast(netip.Addr{}) {
		t.Error("the zero address passed")
	}
}

// TestControlRefuses: the dialer's Control refuses a destination that is
// not global unicast and an address of this host, on the address it is
// given; it is called directly here, so no socket is made.
func TestControlRefuses(t *testing.T) {
	tr := &Transport{h: hooks{global: globalUnicast, ownAddrs: func() ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("93.184.216.34"), netip.MustParseAddr("2a00:1450:4001::1")}, nil
	}}}
	for _, c := range []struct {
		network, address string
		want             error
	}{
		{"tcp4", "10.0.0.1:443", ErrAddressRefused},
		{"tcp4", "192.168.0.10:443", ErrAddressRefused},
		{"tcp4", "127.0.0.1:443", ErrAddressRefused},
		{"tcp6", "[::1]:443", ErrAddressRefused},
		{"tcp4", "169.254.169.254:443", ErrAddressRefused},
		{"tcp6", "[fe80::1%eth0]:443", ErrAddressRefused},
		{"tcp6", "[fd00::1]:443", ErrAddressRefused},
		{"tcp6", "[::ffff:127.0.0.1]:443", ErrAddressRefused},
		{"tcp4", "93.184.216.34:443", ErrOwnAddress},
		{"tcp6", "[2a00:1450:4001::1]:443", ErrOwnAddress},
		{"tcp6", "[::ffff:93.184.216.34]:443", ErrOwnAddress},
		{"udp4", "1.1.1.1:443", ErrAddressRefused},
		{"tcp4", "not-an-address:443", ErrAddressRefused},
	} {
		if err := tr.control(c.network, c.address, nil); !errors.Is(err, c.want) {
			t.Errorf("%s %s: got %v, want %v", c.network, c.address, err, c.want)
		}
	}
	if err := tr.control("tcp4", "1.1.1.1:443", nil); err != nil {
		t.Errorf("a public address was refused: %v", err)
	}
	tr.h.ownAddrs = func() ([]netip.Addr, error) { return nil, errors.New("netlink unavailable") }
	if err := tr.control("tcp4", "1.1.1.1:443", nil); !errors.Is(err, ErrOwnAddress) {
		t.Errorf("unreadable interfaces: %v", err)
	}
}

// TestLoopbackRefusedAtDial: with the real predicate, a name resolved to the
// loopback provider is refused and no connection reaches it; the dialer's
// Control alone refuses it too.
func TestLoopbackRefusedAtDial(t *testing.T) {
	p := newProvider(t, ok)
	r := newRig(t, p, func(_ *Options, h *hooks) { h.global = globalUnicast })
	if _, err := r.t.Send(submitTo("https://" + apiHost + "/v1/flux")); !errors.Is(err, ErrAddressRefused) {
		t.Fatalf("got %v", err)
	}
	d := net.Dialer{Control: r.t.control}
	if c, err := d.Dial("tcp", p.srv.Listener.Addr().String()); !errors.Is(err, ErrAddressRefused) {
		if c != nil {
			c.Close()
		}
		t.Fatalf("Control on a loopback socket: %v", err)
	}
	if n := p.connections(); n != 0 {
		t.Errorf("connections %d", n)
	}
}

// TestPrivateAndLinkLocalRefusedBeforeDial: a name resolved to a private or
// link-local address is refused before any socket is made, and so is a name
// with one refused address among good ones.
func TestPrivateAndLinkLocalRefusedBeforeDial(t *testing.T) {
	p := newProvider(t, ok)
	r := newRig(t, p, func(_ *Options, h *hooks) { h.global = globalUnicast })
	for _, reply := range []string{addresses("10.1.2.3"), addresses("192.168.4.5"), addresses("169.254.169.254"),
		addresses("fe80::1"), addresses("fd00::5"), addresses("1.1.1.1", "10.1.2.3")} {
		r.resolved.set(apiHost, reply)
		if c, err := r.t.dial(t.Context(), "tcp", apiHost+":443"); !errors.Is(err, ErrAddressRefused) {
			if c != nil {
				c.Close()
			}
			t.Errorf("%s: got %v", reply, err)
		}
	}
	if n := p.connections(); n != 0 {
		t.Errorf("connections %d", n)
	}
}

// TestOwnInterfaceRefused: an address of this host's own interfaces is
// refused even where the destination predicate passes it, in either
// spelling; unreadable interfaces fail closed.
func TestOwnInterfaceRefused(t *testing.T) {
	p := newProvider(t, ok)
	own := func() ([]netip.Addr, error) { return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil }
	r := newRig(t, p, func(_ *Options, h *hooks) { h.ownAddrs = own })
	if _, err := r.t.Send(submitTo("https://" + apiHost + "/v1/flux")); !errors.Is(err, ErrOwnAddress) {
		t.Fatalf("own address: %v", err)
	}
	r.resolved.set(apiHost, addresses("::ffff:127.0.0.1"))
	if _, err := r.t.Send(submitTo("https://" + apiHost + "/v1/flux")); !errors.Is(err, ErrOwnAddress) {
		t.Fatalf("own address, IPv4-mapped: %v", err)
	}
	r.t.h.ownAddrs = func() ([]netip.Addr, error) { return nil, errors.New("netlink unavailable") }
	if _, err := r.t.Send(submitTo("https://" + apiHost + "/v1/flux")); !errors.Is(err, ErrOwnAddress) {
		t.Fatalf("unreadable interfaces: %v", err)
	}
	if n := p.connections(); n != 0 {
		t.Errorf("connections %d", n)
	}
}

// TestInterfaceAddrs reads this host's addresses in the unmapped form the
// check compares.
func TestInterfaceAddrs(t *testing.T) {
	addrs, err := interfaceAddrs()
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range addrs {
		if a.Is4In6() || a.Zone() != "" {
			t.Errorf("%s is not in the compared form", a)
		}
	}
}
