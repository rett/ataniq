package agentegress

import (
	"context"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

func addrs(list ...string) []netip.Addr {
	var out []netip.Addr
	for _, s := range list {
		out = append(out, netip.MustParseAddr(s))
	}
	return out
}

// nets are addresses of the host with their masks.
func nets(list ...string) []netip.Prefix {
	var out []netip.Prefix
	for _, s := range list {
		out = append(out, netip.MustParsePrefix(s))
	}
	return out
}

// fakeDialer resolves names from the map alone, by their absolute form, and
// connects through connect. The host has no address of its own in it.
func fakeDialer(names map[string][]netip.Addr, connect func(ctx context.Context, network, address string) (net.Conn, error)) *Dialer {
	return &Dialer{
		lookup: func(_ context.Context, name string) ([]netip.Addr, error) {
			if a, ok := names[name]; ok {
				return a, nil
			}
			return nil, &net.DNSError{Err: "no such host", Name: name, IsNotFound: true}
		},
		own:     func() ([]netip.Prefix, error) { return nil, nil },
		connect: connect,
	}
}

func TestPublic(t *testing.T) {
	for _, s := range []string{
		"0.0.0.0", "0.1.2.3", "10.0.0.1", "100.64.0.1", "127.0.0.1", "127.9.9.9", "169.254.169.254",
		"172.16.0.1", "172.31.255.254", "192.0.0.8", "192.0.2.1", "192.88.99.1", "192.168.1.1", "198.18.0.1",
		"198.51.100.7", "203.0.113.9", "224.0.0.1", "239.255.255.250", "240.0.0.1", "255.255.255.255",
		"::", "::1", "100::1", "2001::1", "2001:db8::1", "3fff::1", "5f00::1", "fc00::1", "fd12:3456::1",
		"fe80::1", "fe80::1%eth0", "2606:4700:4700::1111%eth0", "fec0::1", "ff02::1",
		"::ffff:127.0.0.1", "::ffff:10.0.0.1", "::ffff:169.254.169.254", "::10.0.0.1", "::1.1.1.1",
		"::ffff:0:10.0.0.1", "64:ff9b::10.0.0.1", "64:ff9b::1.1.1.1", "64:ff9b:1::10.0.0.1", "2002:a00:1::1",
	} {
		if public(netip.MustParseAddr(s)) {
			t.Errorf("%s passed", s)
		}
	}
	for _, s := range []string{"1.1.1.1", "93.184.216.34", "100.128.0.1", "172.32.0.1", "2606:4700:4700::1111", "::ffff:1.1.1.1"} {
		if !public(netip.MustParseAddr(s)) {
			t.Errorf("%s refused", s)
		}
	}
	if public(netip.Addr{}) {
		t.Error("the zero address passed")
	}
}

// TestRangesEqualTransport reads the render broker's list from its source,
// since the package does not export it.
func TestRangesEqualTransport(t *testing.T) {
	f, err := parser.ParseFile(token.NewFileSet(), "../renderbroker/transport/address.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	var theirs []string
	ast.Inspect(f, func(n ast.Node) bool {
		v, ok := n.(*ast.ValueSpec)
		if !ok || v.Names[0].Name != "nonGlobal" {
			return true
		}
		ast.Inspect(v, func(n ast.Node) bool {
			if l, ok := n.(*ast.BasicLit); ok && l.Kind == token.STRING {
				s, err := strconv.Unquote(l.Value)
				if err != nil {
					t.Fatal(err)
				}
				theirs = append(theirs, netip.MustParsePrefix(s).String())
			}
			return true
		})
		return false
	})
	var ours []string
	for _, p := range nonPublic {
		ours = append(ours, p.String())
	}
	slices.Sort(ours)
	slices.Sort(theirs)
	if len(theirs) == 0 || !slices.Equal(ours, theirs) {
		t.Errorf("the ranges differ:\nhere      %q\ntransport %q", ours, theirs)
	}
}

func TestDialRefusesBeforeConnecting(t *testing.T) {
	names := map[string][]netip.Addr{
		"private.example.test.":  addrs("10.1.2.3"),
		"loopback.example.test.": addrs("127.0.0.1"),
		"metadata.example.test.": addrs("::ffff:169.254.169.254"),
		"mixed.example.test.":    addrs("1.1.1.1", "192.168.0.1"),
		"own.example.test.":      addrs("::ffff:93.184.216.34"),
		"empty.example.test.":    nil,
	}
	calls := 0
	d := fakeDialer(names, func(context.Context, string, string) (net.Conn, error) {
		calls++
		return nil, errors.New("connected")
	})
	d.own = func() ([]netip.Prefix, error) { return nets("93.184.216.34/32"), nil }
	for _, name := range []string{"private", "loopback", "metadata", "mixed", "own"} {
		if _, err := d.DialContext(t.Context(), "tcp", name+".example.test:443"); !errors.Is(err, ErrNotPublic) {
			t.Errorf("%s: %v", name, err)
		}
	}
	for _, address := range []string{"empty.example.test:443", "unknown.example.test:443", ":443", "no-port"} {
		if _, err := d.DialContext(t.Context(), "tcp", address); err == nil {
			t.Errorf("%s: no error", address)
		}
	}
	names["public.example.test."] = addrs("1.1.1.1")
	if _, err := d.DialContext(t.Context(), "udp", "public.example.test:443"); err == nil {
		t.Error("udp: no error")
	}
	d.own = func() ([]netip.Prefix, error) { return nil, errors.New("no interfaces in this test") }
	if _, err := d.DialContext(t.Context(), "tcp", "public.example.test:443"); !errors.Is(err, ErrNotPublic) {
		t.Errorf("unreadable interfaces: %v", err)
	}
	if calls != 0 {
		t.Errorf("connected %d times", calls)
	}
}

// TestDialRefusesEveryKind: a hostile name can have any address. One refused
// address refuses the name, in every form, alone and beside a public one, and
// the check at the socket refuses it again.
func TestDialRefusesEveryKind(t *testing.T) {
	// ownV6 is outside the /48 of the public address in the answers below.
	const ownV4, ownV6 = "93.184.216.34", "2620:fe::fe"
	for kind, list := range map[string][]string{
		"private":        {"10.0.0.1", "172.16.0.1", "172.31.255.255", "192.168.0.1", "fc00::1", "fd00::1"},
		"link-local":     {"169.254.1.1", "fe80::1", "fe80::1%eth0", "febf::1"},
		"loopback":       {"127.0.0.1", "127.0.1.1", "127.0.0.53", "127.255.255.255", "::1"},
		"this host":      {"0.0.0.0", "0.0.0.1", "::"},
		"carrier NAT":    {"100.64.0.1", "100.127.255.255"},
		"metadata":       {"169.254.169.254", "169.254.170.2", "100.100.100.200", "192.0.0.192", "168.63.129.16", "fd00:ec2::254", "fd20:ce::254"},
		"multicast":      {"224.0.0.251", "239.255.255.250", "ff02::1", "ff02::fb", "ff0e::1"},
		"broadcast":      {"255.255.255.255"},
		"documentation":  {"192.0.2.1", "198.51.100.1", "203.0.113.1", "2001:db8::1", "3fff::1"},
		"the host's own": {ownV4, ownV6},
		"mapped": {"::ffff:127.0.0.1", "::ffff:10.0.0.1", "::ffff:169.254.169.254", "::ffff:0.0.0.0",
			"::ffff:100.64.0.1", "::ffff:224.0.0.1", "::ffff:192.0.2.1", "::ffff:168.63.129.16", "::ffff:" + ownV4},
		// Refused whatever they carry, so also with a public address inside.
		"NAT64":           {"64:ff9b::127.0.0.1", "64:ff9b::10.0.0.1", "64:ff9b::169.254.169.254", "64:ff9b::" + ownV4, "64:ff9b::1.1.1.1", "64:ff9b:1::10.0.0.1"},
		"6to4":            {"2002:7f00:1::1", "2002:a00:1::1", "2002:a9fe:a9fe::1", "2002:101:101::1"},
		"Teredo":          {"2001:0:4136:e378:8000:63bf:80ff:fffe", "2001::1"},
		"IPv4-compatible": {"::127.0.0.1", "::10.0.0.1", "::1.1.1.1"},
		"IPv4-translated": {"::ffff:0:127.0.0.1", "::ffff:0:1.1.1.1"},
	} {
		for _, bad := range list {
			for form, answer := range map[string][]netip.Addr{
				"alone":        addrs(bad),
				"last":         addrs("1.1.1.1", "2606:4700:4700::1111", bad),
				"first":        addrs(bad, "1.1.1.1"),
				"in the midst": addrs("1.1.1.1", bad, "8.8.8.8"),
			} {
				d := fakeDialer(map[string][]netip.Addr{"hostile.example.com.": answer}, func(_ context.Context, _, address string) (net.Conn, error) {
					t.Errorf("%s: %s, %s: connected to %s", kind, bad, form, address)
					return nil, errors.New("connected")
				})
				d.own = func() ([]netip.Prefix, error) { return nets(ownV4+"/32", ownV6+"/128"), nil }
				if _, err := d.DialContext(t.Context(), "tcp", "hostile.example.com:443"); !errors.Is(err, ErrNotPublic) {
					t.Errorf("%s: %s, %s: %v", kind, bad, form, err)
				}
				if err := d.control("tcp6", net.JoinHostPort(bad, "443"), nil); !errors.Is(err, ErrNotPublic) {
					t.Errorf("%s: %s at the socket: %v", kind, bad, err)
				}
			}
		}
	}
}

// TestDialAgainstRebinding: a name whose next answer is another one gets a
// connection to the address that was checked, or none.
func TestDialAgainstRebinding(t *testing.T) {
	here, there := net.Pipe()
	defer here.Close()
	defer there.Close()
	lookups := 0
	var tried []string
	d := fakeDialer(nil, nil)
	d.lookup = func(context.Context, string) ([]netip.Addr, error) {
		lookups++
		if lookups == 1 {
			return addrs("1.1.1.1"), nil
		}
		return addrs("127.0.0.1"), nil
	}
	d.connect = func(_ context.Context, _, address string) (net.Conn, error) {
		tried = append(tried, address)
		if err := d.control("tcp4", address, nil); err != nil {
			return nil, err
		}
		return here, nil
	}
	if _, err := d.DialContext(t.Context(), "tcp", "hostile.example.com:443"); err != nil {
		t.Fatal(err)
	}
	if lookups != 1 || !slices.Equal(tried, []string{"1.1.1.1:443"}) {
		t.Fatalf("%d lookups, tried %q", lookups, tried)
	}
	if _, err := d.DialContext(t.Context(), "tcp", "hostile.example.com:443"); !errors.Is(err, ErrNotPublic) {
		t.Errorf("the second answer: %v", err)
	}
	if lookups != 2 || len(tried) != 1 {
		t.Errorf("%d lookups, tried %q", lookups, tried)
	}

	// The host gets the address between the check and the connect.
	lookups = 0
	reads := 0
	d.own = func() ([]netip.Prefix, error) {
		reads++
		if reads == 1 {
			return nil, nil
		}
		return nets("1.1.1.1/32"), nil
	}
	if _, err := d.DialContext(t.Context(), "tcp", "hostile.example.com:443"); !errors.Is(err, ErrNotPublic) {
		t.Errorf("an address that became the host's own: %v", err)
	}
}

// TestDialRefusesOwnNetworks: a name that resolves to a neighbour of the host
// is refused before the connect and at the socket, an address just outside
// passes both.
func TestDialRefusesOwnNetworks(t *testing.T) {
	const host, network = "is the host's own", "is in the host's own network"
	for _, c := range []struct {
		name, own, answer string
		refused           string // the end of the refusal, empty when it passes
	}{
		{"the address itself", "2a02:8000:1:2::10/64", "2a02:8000:1:2::10", host},
		{"same /64", "2a02:8000:1:2::10/64", "2a02:8000:1:2::99", network},
		{"another /64 of the /48", "2a02:8000:1:2::10/64", "2a02:8000:1:ff00::1", network},
		{"last of the /48", "2a02:8000:1:2::10/64", "2a02:8000:1:ffff:ffff:ffff:ffff:ffff", network},
		{"after the /48", "2a02:8000:1:2::10/64", "2a02:8000:2::", ""},
		{"before the /48", "2a02:8000:1:2::10/64", "2a02:8000:0:ffff:ffff:ffff:ffff:ffff", ""},
		{"mask /128", "2a02:8000:1:2::10/128", "2a02:8000:1:3::1", network},
		{"outside mask /128", "2a02:8000:1:2::10/128", "2a02:8000:2::1", ""},
		{"IPv6 mask /32", "2a02:8000:1:2::10/32", "2a02:8000:ffff::1", network},
		{"outside IPv6 mask /32", "2a02:8000:1:2::10/32", "2a02:8001::1", ""},
		{"IPv6 mask /0", "2a02:8000:1:2::10/0", "2a02:8000:1:3::1", network},
		{"outside IPv6 mask /0", "2a02:8000:1:2::10/0", "2a02:8000:2::1", ""},
		{"first of the /29", "93.184.216.34/29", "93.184.216.32", network},
		{"last of the /29", "93.184.216.34/29", "93.184.216.39", network},
		{"after the /29", "93.184.216.34/29", "93.184.216.40", ""},
		{"before the /29", "93.184.216.34/29", "93.184.216.31", ""},
		{"IPv4 mask /32", "93.184.216.34/32", "93.184.216.35", ""},
		{"IPv4 mask /0", "93.184.216.34/0", "93.184.216.35", ""},
		{"the address with mask /0", "93.184.216.34/0", "93.184.216.34", host},
		{"mapped neighbour", "93.184.216.34/29", "::ffff:93.184.216.35", network},
		{"mapped outside", "93.184.216.34/29", "::ffff:93.184.216.40", ""},
		{"special address with mask /0", "fd00:1:2:3::1/0", "2a02:8000:1::1", ""},
	} {
		for form, answer := range map[string][]netip.Addr{
			"alone":                addrs(c.answer),
			"among public answers": addrs("1.1.1.1", c.answer, "2606:4700:4700::1111"),
		} {
			connected := false
			d := fakeDialer(map[string][]netip.Addr{"hostile.example.com.": answer}, func(context.Context, string, string) (net.Conn, error) {
				connected = true
				return nil, errors.New("connected")
			})
			d.own = func() ([]netip.Prefix, error) { return nets("127.0.0.1/8", c.own, "fe80::1/64"), nil }
			_, dialErr := d.DialContext(t.Context(), "tcp", "hostile.example.com:443")
			if connected != (c.refused == "") {
				t.Errorf("%s, %s: connected %v: %v", c.name, form, connected, dialErr)
			}
			socketErr := d.control("tcp6", net.JoinHostPort(c.answer, "443"), nil)
			if c.refused == "" {
				if socketErr != nil {
					t.Errorf("%s at the socket: %v", c.name, socketErr)
				}
				continue
			}
			for _, err := range []error{dialErr, socketErr} {
				if !errors.Is(err, ErrNotPublic) || !strings.HasSuffix(err.Error(), c.refused) {
					t.Errorf("%s, %s: %v", c.name, form, err)
				}
			}
		}
	}
}

// TestDialRefusesNewNetwork: the host joins the network of the address between
// the check and the connect.
func TestDialRefusesNewNetwork(t *testing.T) {
	d := fakeDialer(map[string][]netip.Addr{"hostile.example.com.": addrs("2a02:8000:1:3::1")}, nil)
	tried := 0
	d.connect = func(_ context.Context, _, address string) (net.Conn, error) {
		tried++
		return nil, d.control("tcp6", address, nil)
	}
	d.own = func() ([]netip.Prefix, error) {
		if tried == 0 {
			return nil, nil
		}
		return nets("2a02:8000:1:2::10/64"), nil
	}
	if _, err := d.DialContext(t.Context(), "tcp", "hostile.example.com:443"); !errors.Is(err, ErrNotPublic) || tried != 1 {
		t.Errorf("tried %d: %v", tried, err)
	}
}

// TestDialConnectsToCheckedAddresses: the dialer connects to the addresses of
// its one lookup, never to the name, and goes on after a failure.
func TestDialConnectsToCheckedAddresses(t *testing.T) {
	here, there := net.Pipe()
	defer there.Close()
	var tried []string
	d := fakeDialer(map[string][]netip.Addr{"api.example.test.": addrs("2606:4700:4700::1111", "::ffff:1.1.1.1", "8.8.8.8")},
		func(ctx context.Context, network, address string) (net.Conn, error) {
			tried = append(tried, network+" "+address)
			if len(tried) == 1 {
				if end, ok := ctx.Deadline(); !ok || time.Until(end) > 11*time.Second {
					t.Errorf("the first of three addresses may use the time of all")
				}
				return nil, errors.New("unreachable in this test")
			}
			return here, nil
		})
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	c, err := d.DialContext(ctx, "tcp", "api.example.test:443")
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if want := []string{"tcp [2606:4700:4700::1111]:443", "tcp 1.1.1.1:443"}; !slices.Equal(tried, want) {
		t.Errorf("tried %q, want %q", tried, want)
	}
}

// TestSocketCheck: the real connect refuses a loopback listener by itself,
// without the check before it.
func TestSocketCheck(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	d := NewDialer()
	if c, err := d.connect(t.Context(), "tcp", l.Addr().String()); !errors.Is(err, ErrNotPublic) {
		if err == nil {
			c.Close()
		}
		t.Errorf("connect: %v", err)
	}
	if err := d.control("tcp4", "1.1.1.1:443", nil); err != nil {
		t.Errorf("a public address: %v", err)
	}
	if err := d.control("udp4", "1.1.1.1:443", nil); !errors.Is(err, ErrNotPublic) {
		t.Errorf("udp: %v", err)
	}
}

func TestOwnAddresses(t *testing.T) {
	own, err := ownAddresses()
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range own {
		if a.Addr().Is4In6() {
			t.Errorf("%s is not in the form that check compares", a)
		}
	}
}

func TestPrefixes(t *testing.T) {
	v4 := net.IPv4(93, 184, 216, 34) // 16 bytes, as net.InterfaceAddrs gives it
	got, err := prefixes([]net.Addr{
		&net.IPNet{IP: v4, Mask: net.CIDRMask(29, 32)},
		&net.IPNet{IP: v4, Mask: net.CIDRMask(0, 32)},
		&net.IPNet{IP: net.ParseIP("2a02:8000:1:2::10"), Mask: net.CIDRMask(128, 128)},
	})
	if want := nets("93.184.216.34/29", "93.184.216.34/0", "2a02:8000:1:2::10/128"); err != nil || !slices.Equal(got, want) {
		t.Errorf("%v, %v, want %v", got, err, want)
	}
	for name, a := range map[string]net.Addr{
		"no mask":       &net.IPNet{IP: v4},
		"mask of holes": &net.IPNet{IP: v4, Mask: net.IPv4Mask(255, 0, 255, 0)},
		"IPv6 mask":     &net.IPNet{IP: v4, Mask: net.CIDRMask(120, 128)},
		"no address":    &net.IPNet{Mask: net.CIDRMask(8, 32)},
		"another kind":  &net.IPAddr{IP: v4},
	} {
		if got, err := prefixes([]net.Addr{a}); err == nil {
			t.Errorf("%s: %v", name, got)
		}
	}
}
