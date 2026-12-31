package sandboxnet

import (
	"fmt"
	"maps"
	"net/netip"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

// testHosts is a list under .test. Every test here takes the hosts of the
// real list from the policy's accessors, or uses names like these.
var testHosts = []string{"api.one.test", "login.one.test"}

func testPolicy(t *testing.T, hosts ...string) Policy {
	t.Helper()
	p, err := providerOnlyWith(providerOnly2, hosts, EgressHostPort, EgressNSPort)
	if err != nil {
		t.Fatalf("%q: %v", hosts, err)
	}
	return p
}

// The values of provider-only/2, written out once beside policy.go. A
// changed value is another policy. The values that depend on the list are
// spelled for testHosts; the looked-up policy is that same construction over
// providerHosts.
func TestProviderOnlyValues(t *testing.T) {
	p := mustPolicy(t, "provider-only/2")
	for _, v := range []struct{ name, got, want string }{
		{"name", string(p.Name()), "provider-only/2"},
		{"pasta arguments", strings.Join(p.PastaArgs(), " "), "-f -q --config-net -t none -u none -T 21443:127.0.0.1/841 -U none --no-map-gw -4 --"},
		{"resolv.conf", p.ResolvConf(), "nameserver 192.0.2.53\noptions timeout:1 attempts:1\n"},
		{"IPv4 deny list", texts(p.DenyIPv4()), "0.0.0.0/0"},
		{"IPv6 deny list", texts(p.DenyIPv6()), "::/0"},
		{"allow list", texts(p.Allow()), "127.0.0.1/32 ::1/128"},
		{"denied sentinels", texts(p.DeniedSentinels()), "10.0.0.9 100.64.0.9 169.254.0.9 172.16.0.9 192.0.0.19 192.168.0.9 198.18.0.9 168.63.129.16 192.0.2.1 198.51.100.9 203.0.113.9 192.0.2.53"},
		{"IPv6 sentinel", p.DeniedIPv6Sentinel().String(), "2001:db8::9"},
		{"card egress revision", p.CardEgressRevision(), "4"},
		{"refusal probe", p.RefusalProbe(), "egress-refusal-check.invalid"},
		{"outside loopback", p.OutsideLoopback().String(), "127.0.0.53:53"},
		{"proxy host address", p.ProxyHostAddr().String(), "127.0.0.1:841"},
		{"proxy namespace address", p.ProxyNSAddr().String(), "127.0.0.1:21443"},
		{"proxy URL", p.ProxyURL(), "http://127.0.0.1:21443"},
		{"no proxy", p.NoProxy(), "127.0.0.1,localhost,::1"},
	} {
		if v.got != v.want {
			t.Errorf("%s:\ngot  %q\nwant %q", v.name, v.got, v.want)
		}
	}
	if p.AllowedSentinel().IsValid() {
		t.Errorf("allowed sentinel %s, want none", p.AllowedSentinel())
	}
	if p.SentinelPort() != 9 || p.ProxyHostPort() != 841 || p.ProxyNSPort() != 21443 || !p.HasProxy() {
		t.Errorf("ports: sentinel %d host %d namespace %d, proxy %v", p.SentinelPort(), p.ProxyHostPort(), p.ProxyNSPort(), p.HasProxy())
	}
	// Each word is one argument: no two are joined in one string.
	if n, want := len(p.PastaArgs()), len(PastaArgs())+1; n != want {
		t.Errorf("%d pasta arguments, want %d", n, want)
	}
	// The looked-up policy is the construction over the real list.
	if want := testPolicy(t, providerHosts...); !reflect.DeepEqual(p, want) {
		t.Errorf("the looked-up policy is not providerOnlyWith(providerOnly2, providerHosts, EgressHostPort, EgressNSPort)")
	}

	q := testPolicy(t, testHosts...)
	for _, v := range []struct{ name, got, want string }{
		{"tunnel hosts", strings.Join(q.TunnelHosts(), " "), "api.one.test login.one.test"},
		{"refused tunnels", strings.Join(q.RefusedTunnels(), " "), "192.0.2.1:443 egress-refusal-check.invalid:443 api.one.test:80"},
		{"tunnel digest", q.TunnelDigest(), "ab6ada3e73ed5f37"},
		{"signature", q.EgressSignature(), "provider-only/2 tunnels=ab6ada3e73ed5f37"},
		{"card text", q.CardText(), "HTTPS only to 2 provider hosts (list ab6ada3e) via host proxy; no DNS; checked at start"},
	} {
		if v.got != v.want {
			t.Errorf("%s:\ngot  %q\nwant %q", v.name, v.got, v.want)
		}
	}
	// Only the list differs between the two.
	r := q
	r.tunnelHosts, r.cardText = p.tunnelHosts, p.cardText
	if !reflect.DeepEqual(r, p) {
		t.Error("a list under .test changes more than the list and the card text")
	}
}

func TestProviderOnlyListsAreConsistent(t *testing.T) {
	p := mustPolicy(t, PolicyProviderOnly)
	denied := func(a netip.Addr) bool {
		return slices.ContainsFunc(slices.Concat(p.DenyIPv4(), p.DenyIPv6()), func(d netip.Prefix) bool { return d.Contains(a) })
	}
	allowed := func(a netip.Addr) bool {
		return slices.ContainsFunc(p.Allow(), func(d netip.Prefix) bool { return d.Contains(a) })
	}
	for _, s := range append(p.DeniedSentinels(), p.DeniedIPv6Sentinel()) {
		if !s.IsValid() || !denied(s) || allowed(s) {
			t.Errorf("the sentinel %s is not denied, or it is allowed", s)
		}
	}
	for _, a := range []netip.Addr{netip.MustParseAddr("127.0.0.1"), netip.IPv6Loopback(), p.ProxyNSAddr().Addr()} {
		if !allowed(a) {
			t.Errorf("%s is not allowed", a)
		}
	}
	for _, a := range []netip.Addr{netip.MustParseAddr("127.0.0.53"), p.OutsideLoopback().Addr(), netip.MustParseAddr("192.0.2.53")} {
		if allowed(a) {
			t.Errorf("%s is allowed", a)
		}
	}
	if !strings.Contains(p.ResolvConf(), "nameserver 192.0.2.53\n") || !slices.Contains(p.DeniedSentinels(), netip.MustParseAddr("192.0.2.53")) {
		t.Error("the resolver line's address is not a denied sentinel")
	}
	for name, a := range map[string]netip.AddrPort{"host": p.ProxyHostAddr(), "namespace": p.ProxyNSAddr()} {
		if !a.Addr().IsLoopback() || !a.Addr().Is4() {
			t.Errorf("the proxy's %s address %s is not IPv4 loopback", name, a)
		}
	}
	hosts := p.TunnelHosts()
	if slices.Contains(hosts, p.RefusalProbe()) {
		t.Error("the refusal probe is a tunnel host")
	}
	refused := p.RefusedTunnels()
	if len(refused) != 3 {
		t.Fatalf("%d refused tunnels, want 3", len(refused))
	}
	for i, r := range refused {
		host, port, ok := strings.Cut(r, ":")
		if !ok || host == "" || port == "" {
			t.Errorf("refused tunnel %d is not host:port", i)
			continue
		}
		if listed := slices.Contains(hosts, host); listed != (i == 2) {
			t.Errorf("the host of refused tunnel %d is listed: %v", i, listed)
		}
		if (port == tunnelPort) != (i < 2) {
			t.Errorf("refused tunnel %d has port %s", i, port)
		}
	}
	if _, err := netip.ParseAddr(strings.TrimSuffix(refused[0], ":443")); err != nil {
		t.Error("the first refused tunnel is not an address")
	}
	if refused[1] != p.RefusalProbe()+":443" {
		t.Error("the second refused tunnel is not the refusal probe")
	}
}

func TestProviderOnlyPastaWords(t *testing.T) {
	p := mustPolicy(t, PolicyProviderOnly)
	words := p.PastaArgs()
	if words[len(words)-1] != "--" || slices.Index(words, "--") != len(words)-1 {
		t.Errorf("the words do not end in their one --: %q", words)
	}
	after := func(w string) []string {
		var out []string
		for i, v := range words {
			if v == w && i+1 < len(words) {
				out = append(out, words[i+1])
			}
		}
		return out
	}
	want := fmt.Sprintf("%d:127.0.0.1/%d", p.ProxyNSPort(), p.ProxyHostPort())
	if got := after("-T"); !slices.Equal(got, []string{want}) {
		t.Errorf("-T values %q, want exactly %q", got, want)
	}
	for _, w := range []string{"-t", "-u", "-U"} {
		if got := after(w); !slices.Equal(got, []string{"none"}) {
			t.Errorf("%s values %q, want exactly none", w, got)
		}
	}
	if !slices.Contains(words, "-4") {
		t.Error("no -4")
	}
	for _, w := range words {
		for _, banned := range []string{"--dns-forward", "--dns-host", "-D", "-c", "--conf-path", "--map-host-loopback", "--map-guest-addr", "--tcp-ns", "--tcp-ports"} {
			if w == banned || strings.HasPrefix(w, banned+"=") {
				t.Errorf("the words hold %s", w)
			}
		}
	}
}

// The two provider-only policies differ in the name, the -T word, the card
// revision and the signature line, which begins with the name, and in no other
// value of any accessor.
func TestProviderOnlyFormsDifferInFourValues(t *testing.T) {
	first, second := mustPolicy(t, PolicyProviderOnly1), mustPolicy(t, PolicyProviderOnly)
	old, err := frozenKeys(mustRender(t, PolicyProviderOnly1))
	if err != nil {
		t.Fatal(err)
	}
	now, err := frozenKeys(mustRender(t, PolicyProviderOnly))
	if err != nil {
		t.Fatal(err)
	}
	var differ []string
	for _, k := range slices.Sorted(maps.Keys(now)) {
		if old[k] != now[k] {
			differ = append(differ, k)
		}
	}
	if want := []string{"CardEgressRevision", "EgressSignature", "Name", "PastaArgs"}; len(old) != len(now) || !slices.Equal(differ, want) {
		t.Errorf("the accessors that differ are %q, want %q", differ, want)
	}
	if a, b := first.CardEgressRevision(), second.CardEgressRevision(); a != "3" || b != "4" {
		t.Errorf("card revisions %q and %q, want 3 and 4", a, b)
	}
	_, a, _ := strings.Cut(first.EgressSignature(), " ")
	if _, b, _ := strings.Cut(second.EgressSignature(), " "); a != b || a == "" {
		t.Errorf("after the name the signatures are %q and %q", a, b)
	}
	// Of pasta's words only the one after -T differs.
	was, is := first.PastaArgs(), second.PastaArgs()
	i := slices.Index(was, "-T") + 1
	if len(was) != len(is) || i < 1 || was[i] != "127.0.0.1/21443:127.0.0.1/841" || is[i] != "21443:127.0.0.1/841" {
		t.Fatalf("pasta's words are %q and %q", was, is)
	}
	was[i] = is[i]
	if !slices.Equal(was, is) {
		t.Errorf("more than the -T word differs: %q and %q", was, is)
	}
}

// For -T pasta takes no listening address before the first port: it ends at
// once with "Listening address not allowed for -T". An address after the
// colon, the target's, is allowed. So the word of every policy that a new
// start can use is none, or has no "/" before its first ":". provider-only/1
// is the one exception: it has the refused form, its values are frozen, and no
// new start may use it.
func TestTheForwardWordNamesNoListeningAddress(t *testing.T) {
	for _, name := range knownPolicies {
		words := mustPolicy(t, name).PastaArgs()
		// provider-socket/1 runs no pasta, so it may have no word at all.
		if name == PolicyProviderSocket {
			if len(words) != 0 {
				t.Errorf("%s: pasta words %q, want none", name, words)
			}
			continue
		}
		i := slices.Index(words, "-T") + 1
		if i < 1 || i >= len(words) || slices.Contains(words[i:], "-T") {
			t.Errorf("%s: not exactly one -T with a word: %q", name, words)
			continue
		}
		listen, _, _ := strings.Cut(words[i], ":")
		refused := words[i] != "none" && strings.Contains(listen, "/")
		if refused != (name == PolicyProviderOnly1) {
			t.Errorf("%s: the -T word %q has a listening address: %v", name, words[i], refused)
		}
	}
	if ManagedPolicy == PolicyProviderOnly1 {
		t.Errorf("managed starts use %s, whose -T word pasta refuses", ManagedPolicy)
	}
}

func TestProviderOnlyCardText(t *testing.T) {
	var many []string
	for i := range 40 {
		many = append(many, fmt.Sprintf("h%02d.many.test", i))
	}
	for name, p := range map[string]Policy{
		"one":           testPolicy(t, "api.one.test"),
		"many":          testPolicy(t, many...),
		"the looked-up": mustPolicy(t, PolicyProviderOnly),
	} {
		text := p.CardText()
		if err := checkCardText(text); err != nil {
			t.Errorf("%s: %v", name, err)
		}
		want := fmt.Sprintf("HTTPS only to %d provider hosts (list %s) via host proxy; no DNS; checked at start",
			len(p.TunnelHosts()), p.TunnelDigest()[:8])
		if text != want {
			t.Errorf("%s: card text\ngot  %q\nwant %q", name, text, want)
		}
		for _, h := range p.TunnelHosts() {
			if strings.Contains(text, h) {
				t.Errorf("%s: the card text names a host", name)
			}
		}
		if strings.Contains(text, ".test") || strings.Contains(text, ".invalid") {
			t.Errorf("%s: the card text holds a name", name)
		}
	}
	for _, s := range []string{"", strings.Repeat("x", 97), "tab\there", "line\n", "caf\u00e9", "del\x7f"} {
		if checkCardText(s) == nil {
			t.Errorf("the card text %q is accepted", s)
		}
	}
	for _, s := range []string{"x", strings.Repeat("~", 96), " "} {
		if err := checkCardText(s); err != nil {
			t.Errorf("the card text %q: %v", s, err)
		}
	}
}

func TestProviderOnlyTunnelDigest(t *testing.T) {
	base := testPolicy(t, testHosts...)
	// sha256("port=841\ntunnel=api.one.test:443\ntunnel=login.one.test:443\n")
	if got := base.TunnelDigest(); got != "ab6ada3e73ed5f37" {
		t.Fatalf("digest %q", got)
	}
	other := func(hosts []string, hostPort, nsPort uint16) string {
		p, err := providerOnlyWith(providerOnly2, hosts, hostPort, nsPort)
		if err != nil {
			t.Fatal(err)
		}
		return p.TunnelDigest()
	}
	for name, d := range map[string]string{
		"another host":      other([]string{"api.one.test", "login.two.test"}, EgressHostPort, EgressNSPort),
		"another order":     other([]string{"login.one.test", "api.one.test"}, EgressHostPort, EgressNSPort),
		"one host less":     other([]string{"api.one.test"}, EgressHostPort, EgressNSPort),
		"another host port": other(testHosts, EgressHostPort+1, EgressNSPort),
	} {
		if d == base.TunnelDigest() || len(d) != 16 {
			t.Errorf("%s: digest %q", name, d)
		}
	}
	// The namespace port is not part of what the proxy serves.
	if d := other(testHosts, EgressHostPort, EgressNSPort+1); d != base.TunnelDigest() {
		t.Errorf("the namespace port changes the digest: %q", d)
	}
	if d := base.TunnelDigest(); strings.Trim(d, "0123456789abcdef") != "" {
		t.Errorf("digest %q is not lower-case hex", d)
	}
}

// The looked-up policy is ready: its list holds no placeholder, a host under
// .invalid. A list with one, or a proxy without a list, is not ready.
func TestProviderOnlyIsReady(t *testing.T) {
	p := mustPolicy(t, PolicyProviderOnly)
	if !p.Ready() || !p.Provable() {
		t.Errorf("the looked-up policy: ready %v, provable %v", p.Ready(), p.Provable())
	}
	for _, h := range p.TunnelHosts() {
		if strings.HasSuffix(h, ".invalid") {
			t.Errorf("%q is a placeholder", h)
		}
	}
	if q := testPolicy(t, testHosts...); !q.Ready() || !q.Provable() {
		t.Errorf("under .test: ready %v, provable %v", q.Ready(), q.Provable())
	}
	if q := testPolicy(t, "api.one.test", "placeholder.invalid"); q.Ready() || q.Provable() {
		t.Error("one placeholder among real names is ready")
	}
	// A policy with a proxy and no list, which the constructor never makes.
	q := testPolicy(t, testHosts...)
	q.tunnelHosts = nil
	if q.Ready() || q.Provable() || q.RefusedTunnels() != nil {
		t.Error("a proxy with no list is ready")
	}
}

func TestProviderOnlyWithRefuses(t *testing.T) {
	long := strings.Repeat("a", 64) + ".one.test"
	tooLong := strings.Repeat(strings.Repeat("a", 60)+".", 5) + "test"
	for _, hosts := range [][]string{
		nil, {},
		{"API.one.test"}, {"api.One.test"}, {"api.one.TEST"},
		{"api.one.test."},
		{"192.0.2.1"}, {"::1"}, {"[2001:db8::1]"}, {"2001:db8::1"},
		{"api.one.test", "login.one.test", "api.one.test"},
		{""}, {"localhost"}, {"a..one.test"}, {".one.test"}, {"-a.one.test"}, {"a-.one.test"}, {"a_b.one.test"},
		{"a b.one.test"}, {"api.one.test:443"}, {"caf\u00e9.one.test"}, {"a.one.123"}, {"1.2.3"}, {long}, {tooLong},
	} {
		if _, err := providerOnlyWith(providerOnly2, hosts, EgressHostPort, EgressNSPort); err == nil {
			t.Errorf("%q is accepted", hosts)
		}
	}
	for _, ports := range [][2]uint16{{0, EgressNSPort}, {1024, EgressNSPort}, {65535, EgressNSPort},
		{EgressHostPort, 0}, {EgressHostPort, 1023}, {EgressHostPort, 32768}, {EgressHostPort, 65535}} {
		if _, err := providerOnlyWith(providerOnly2, testHosts, ports[0], ports[1]); err == nil {
			t.Errorf("ports %d and %d are accepted", ports[0], ports[1])
		}
	}
	// The edges of the ranges, and names that are valid.
	for _, ports := range [][2]uint16{{1, 1024}, {1023, 32767}} {
		if _, err := providerOnlyWith(providerOnly2, testHosts, ports[0], ports[1]); err != nil {
			t.Errorf("ports %d and %d: %v", ports[0], ports[1], err)
		}
	}
	for _, h := range []string{"a.b", "x-1.one.test", "1a.one.test", strings.Repeat("a", 63) + ".one.test", "api.one.xn--p1ai"} {
		if _, err := providerOnlyWith(providerOnly2, []string{h}, EgressHostPort, EgressNSPort); err != nil {
			t.Errorf("%q: %v", h, err)
		}
	}
	// The caller's list is copied.
	hosts := slices.Clone(testHosts)
	p := testPolicy(t, hosts...)
	hosts[0] = "changed.test"
	if p.TunnelHosts()[0] != testHosts[0] {
		t.Error("the policy sees a change of the caller's list")
	}
}

func TestProviderOnlyPorts(t *testing.T) {
	if EgressHostPort < 1 || EgressHostPort > 1023 {
		t.Errorf("EgressHostPort %d is not in 1-1023", EgressHostPort)
	}
	if EgressNSPort < 1024 || EgressNSPort > 32767 {
		t.Errorf("EgressNSPort %d is not in 1024-32767", EgressNSPort)
	}
	if EgressHostPort == EgressNSPort {
		t.Error("the two ports are equal")
	}
	p := mustPolicy(t, PolicyProviderOnly)
	if p.ProxyHostPort() != EgressHostPort || p.ProxyNSPort() != EgressNSPort {
		t.Errorf("the policy has ports %d and %d", p.ProxyHostPort(), p.ProxyNSPort())
	}
}

func TestProxyTimeoutsOrdered(t *testing.T) {
	if ProxyCheckTimeout < ProxyDialTimeout+3*time.Second {
		t.Errorf("ProxyCheckTimeout %v is less than 3s above ProxyDialTimeout %v", ProxyCheckTimeout, ProxyDialTimeout)
	}
	if 4*ProxyCheckTimeout >= 60*time.Second {
		t.Errorf("four proxy checks of %v do not fit in the probe's 60s", ProxyCheckTimeout)
	}
	if ProxyDialTimeout <= 0 {
		t.Error("ProxyDialTimeout is not positive")
	}
}

func TestOldPoliciesHaveNoProxy(t *testing.T) {
	for name, provable := range map[PolicyName]bool{PolicyOpen: false, PolicyDropLocal: true} {
		p := mustPolicy(t, name)
		if p.HasProxy() || !p.Ready() || p.Provable() != provable {
			t.Errorf("%s: proxy %v, ready %v, provable %v", name, p.HasProxy(), p.Ready(), p.Provable())
		}
		if p.RefusedTunnels() != nil || p.TunnelHosts() != nil || p.TunnelDigest() != "" || p.EgressSignature() != "" {
			t.Errorf("%s has a tunnel, a digest or a signature", name)
		}
		if p.ProxyHostPort() != 0 || p.ProxyNSPort() != 0 || p.ProxyHostAddr().IsValid() || p.ProxyNSAddr().IsValid() ||
			p.ProxyURL() != "" || p.NoProxy() != "" || p.RefusalProbe() != "" || p.OutsideLoopback().IsValid() {
			t.Errorf("%s has a proxy value", name)
		}
	}
	var zero Policy
	if zero.HasProxy() || !zero.Ready() || zero.Provable() {
		t.Error("the zero Policy has a proxy or is provable")
	}
}

func TestProviderOnlyAccessorsReturnCopies(t *testing.T) {
	p := mustPolicy(t, PolicyProviderOnly)
	p.PastaArgs()[0] = "changed"
	p.DenyIPv4()[0], p.DenyIPv6()[0], p.Allow()[0] = netip.Prefix{}, netip.Prefix{}, netip.Prefix{}
	p.DeniedSentinels()[0] = netip.Addr{}
	p.TunnelHosts()[0] = "changed"
	p.RefusedTunnels()[2] = "changed"
	for name, q := range map[string]Policy{"the same value": p, "another lookup": mustPolicy(t, PolicyProviderOnly)} {
		if q.PastaArgs()[0] == "changed" || !q.DenyIPv4()[0].IsValid() || !q.DenyIPv6()[0].IsValid() ||
			!q.Allow()[0].IsValid() || !q.DeniedSentinels()[0].IsValid() || q.TunnelHosts()[0] == "changed" ||
			q.RefusedTunnels()[2] == "changed" {
			t.Errorf("%s sees a caller's change", name)
		}
	}
}

// ManagedPolicy names a policy that a managed start can show. It turns red
// if it is pointed at a policy that is not ready.
func TestManagedPolicyIsProvable(t *testing.T) {
	p, err := LookupPolicy(ManagedPolicy)
	if err != nil {
		t.Fatal(err)
	}
	if !p.Ready() || !p.Provable() {
		t.Errorf("ManagedPolicy %s: ready %v, provable %v", ManagedPolicy, p.Ready(), p.Provable())
	}
}
