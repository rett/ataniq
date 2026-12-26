package sandboxnet

import (
	"errors"
	"net/netip"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func mustPolicy(t *testing.T, name PolicyName) Policy {
	t.Helper()
	p, err := LookupPolicy(name)
	if err != nil {
		t.Fatalf("%q: %v", name, err)
	}
	return p
}

func texts[T interface{ String() string }](list []T) string {
	var out []string
	for _, v := range list {
		out = append(out, v.String())
	}
	return strings.Join(out, " ")
}

// The values of drop-local/1, written out once beside policy.go. The unit
// proof passed with exactly these: a changed value is another policy.
func TestDropLocalValues(t *testing.T) {
	p := mustPolicy(t, "drop-local/1")
	for _, v := range []struct{ name, got, want string }{
		{"name", string(p.Name()), "drop-local/1"},
		{"pasta arguments", strings.Join(p.PastaArgs(), " "), "-f -q --config-net -t none -u none -T none -U none --no-map-gw -4 --dns-forward 192.0.2.53 --dns-host 127.0.0.53 --"},
		{"resolv.conf", p.ResolvConf(), "nameserver 192.0.2.53\n"},
		{"IPv4 deny list", texts(p.DenyIPv4()), "0.0.0.0/8 10.0.0.0/8 100.64.0.0/10 168.63.129.16/32 169.254.0.0/16 172.16.0.0/12 192.0.0.0/24 192.168.0.0/16 198.18.0.0/15 224.0.0.0/4 240.0.0.0/4"},
		{"IPv6 deny list", texts(p.DenyIPv6()), "::/0"},
		{"allow list", texts(p.Allow()), "::1/128"},
		{"denied sentinels", texts(p.DeniedSentinels()), "10.0.0.9 100.64.0.9 169.254.0.9 172.16.0.9 192.0.0.19 192.168.0.9 198.18.0.9 168.63.129.16"},
		{"IPv6 sentinel", p.DeniedIPv6Sentinel().String(), "2001:db8::9"},
		{"allowed sentinel", p.AllowedSentinel().String(), "192.0.2.1"},
		{"card text", p.CardText(), "IPv4 internet open; private, metadata and host addresses denied; checked at start"},
		{"card egress revision", p.CardEgressRevision(), "2"},
	} {
		if v.got != v.want {
			t.Errorf("%s:\ngot  %q\nwant %q", v.name, v.got, v.want)
		}
	}
	if p.SentinelPort() != 9 {
		t.Errorf("sentinel port = %d, want 9", p.SentinelPort())
	}
	// Each word is one argument: no two are joined in one string.
	if n, want := len(p.PastaArgs()), len(PastaArgs())+5; n != want {
		t.Errorf("%d pasta arguments, want %d", n, want)
	}
}

func TestOpenIsTodaysNetwork(t *testing.T) {
	p := mustPolicy(t, "open")
	if p.Name() != PolicyOpen || !reflect.DeepEqual(p.PastaArgs(), PastaArgs()) {
		t.Errorf("open is %q with %q", p.Name(), p.PastaArgs())
	}
	if len(p.DenyIPv4())+len(p.DenyIPv6())+len(p.Allow())+len(p.DeniedSentinels()) != 0 {
		t.Error("open has a list")
	}
	if p.DeniedIPv6Sentinel().IsValid() || p.AllowedSentinel().IsValid() || p.SentinelPort() != 0 {
		t.Error("open has a sentinel")
	}
	if p.ResolvConf() != "" || p.CardText() != "" || p.CardEgressRevision() != "" {
		t.Error("open has a fixed resolv.conf or a card text")
	}
}

func TestLookupPolicyIsClosed(t *testing.T) {
	for _, name := range []PolicyName{"", "OPEN", "Open", "open ", "open/1", "drop-local", "DROP-LOCAL/1", "drop-local/2", "drop-local/1 ",
		"provider-only", "provider-only/3", "PROVIDER-ONLY/2", "provider-only/1 ", "provider-only/2 "} {
		p, err := LookupPolicy(name)
		if !errors.Is(err, ErrUnknownPolicy) {
			t.Errorf("%q: error %v", name, err)
		}
		if p.Name() != "" || p.PastaArgs() != nil {
			t.Errorf("%q: an unknown name gives a policy", name)
		}
	}
	for i, name := range knownPolicies {
		if p := mustPolicy(t, name); p.Name() != name || p.PastaArgs() == nil {
			t.Errorf("%q looks up as %q", name, p.Name())
		}
		if slices.Contains(knownPolicies[:i], name) {
			t.Errorf("%q is known twice", name)
		}
		if !strings.Contains(ErrUnknownPolicy.Error(), string(name)) {
			t.Errorf("the error of an unknown name does not name %q", name)
		}
	}
}

func TestDropLocalListsAreConsistent(t *testing.T) {
	p := mustPolicy(t, PolicyDropLocal)
	for name, list := range map[string][]netip.Prefix{"IPv4 deny": p.DenyIPv4(), "IPv6 deny": p.DenyIPv6(), "allow": p.Allow()} {
		for i, a := range list {
			if a != a.Masked() {
				t.Errorf("%s: %s is not masked", name, a)
			}
			if (name == "IPv4 deny") != a.Addr().Is4() {
				t.Errorf("%s: %s is of the other family", name, a)
			}
			if i > 0 && !list[i-1].Addr().Less(a.Addr()) {
				t.Errorf("%s: %s is not sorted", name, a)
			}
			for _, b := range list[i+1:] {
				if a.Overlaps(b) {
					t.Errorf("%s: %s overlaps %s", name, a, b)
				}
			}
		}
	}
	holding := func(a netip.Addr) (in []netip.Prefix) {
		for _, d := range slices.Concat(p.DenyIPv4(), p.DenyIPv6()) {
			if d.Contains(a) {
				in = append(in, d)
			}
		}
		return in
	}
	used := map[netip.Prefix]netip.Addr{}
	for _, s := range p.DeniedSentinels() {
		in := holding(s)
		if !s.Is4() || len(in) != 1 {
			t.Errorf("the denied sentinel %s lies in %v, want exactly one prefix", s, in)
			continue
		}
		if other, ok := used[in[0]]; ok {
			t.Errorf("the sentinels %s and %s lie in the same prefix %s", other, s, in[0])
		}
		used[in[0]] = s
	}
	if len(holding(p.DeniedIPv6Sentinel())) != 1 {
		t.Error("the IPv6 sentinel is not denied")
	}
	for _, a := range []netip.Addr{p.AllowedSentinel(), netip.MustParseAddr(ForwardedNameserver), netip.MustParseAddr("127.0.0.1"), netip.MustParseAddr(StubNameserver)} {
		if in := holding(a); len(in) != 0 {
			t.Errorf("%s is denied by %v", a, in)
		}
	}
	if !slices.ContainsFunc(p.Allow(), func(a netip.Prefix) bool { return a.Contains(netip.IPv6Loopback()) }) {
		t.Error("::1 is not allowed")
	}
}

func TestDropLocalCardText(t *testing.T) {
	text := mustPolicy(t, PolicyDropLocal).CardText()
	if len(text) < 1 || len(text) > 96 {
		t.Errorf("the card text has %d bytes, want 1 to 96", len(text))
	}
	for i := 0; i < len(text); i++ {
		if text[i] < 0x20 || text[i] > 0x7e {
			t.Errorf("byte %d of the card text is not printable ASCII", i)
		}
	}
}

func TestPolicyAccessorsReturnCopies(t *testing.T) {
	p := mustPolicy(t, PolicyDropLocal)
	p.PastaArgs()[0] = "changed"
	p.DenyIPv4()[0], p.DenyIPv6()[0], p.Allow()[0] = netip.Prefix{}, netip.Prefix{}, netip.Prefix{}
	p.DeniedSentinels()[0] = netip.Addr{}
	for name, q := range map[string]Policy{"the same value": p, "another lookup": mustPolicy(t, PolicyDropLocal)} {
		if q.PastaArgs()[0] == "changed" || !q.DenyIPv4()[0].IsValid() || !q.DenyIPv6()[0].IsValid() ||
			!q.Allow()[0].IsValid() || !q.DeniedSentinels()[0].IsValid() {
			t.Errorf("%s sees a caller's change", name)
		}
	}
}
