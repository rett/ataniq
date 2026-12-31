package assert

import (
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"testing"

	"ataniq/internal/leadsandbox/profile"
	"ataniq/internal/leadsandbox/sandboxnet"
)

// The tests of a policy with an egress proxy take every host, port, address
// and signature from the policy's accessors: none is written out here, so
// that the tests hold whatever the policy's list and ports are, and whether
// or not the policy is ready.

// proxyPolicy is the policy with an egress proxy.
func proxyPolicy(t testing.TB) sandboxnet.Policy {
	t.Helper()
	p, err := sandboxnet.LookupPolicy(sandboxnet.PolicyProviderOnly)
	if err != nil || !p.HasProxy() || len(p.TunnelHosts()) == 0 || len(p.RefusedTunnels()) == 0 {
		t.Fatalf("the policy %s: %v, proxy %v", sandboxnet.PolicyProviderOnly, err, p.HasProxy())
	}
	return p
}

// policySentinels are the denied addresses of a policy as a spec writes
// them, from its accessors: the IPv4 ones in order, then the IPv6 one.
func policySentinels(p sandboxnet.Policy) []string {
	var out []string
	for _, a := range p.DeniedSentinels() {
		out = append(out, a.String())
	}
	return append(out, p.DeniedIPv6Sentinel().String())
}

// notProxyPort is a loopback address of assertion 3 whose port is neither of
// the proxy's.
func notProxyPort(p sandboxnet.Policy, addr string, port uint16) string {
	for port == p.ProxyNSPort() || port == p.ProxyHostPort() {
		port++
	}
	return netip.AddrPortFrom(netip.MustParseAddr(addr), port).String()
}

// proxySpec is limitedSpec with the policy with an egress proxy: its denied
// addresses, no allowed one, its first tunnel host as the provider host, and
// a loopback port that is not the proxy's.
func proxySpec(t testing.TB) Spec {
	t.Helper()
	p := proxyPolicy(t)
	s := limitedSpec()
	s.NetworkPolicy = p.Name()
	s.NetworkDenied = policySentinels(p)
	s.NetworkAllowed = ""
	s.ProviderHost = p.TunnelHosts()[0]
	s.LoopbackTCP = notProxyPort(p, "127.0.0.1", 40123)
	return s
}

func TestSpecValidateProxyPolicy(t *testing.T) {
	p := proxyPolicy(t)
	s := proxySpec(t)
	if err := s.Validate(); err != nil {
		t.Fatalf("a valid spec with the first tunnel host: %v", err)
	}
	if s.ProviderHost != p.TunnelHosts()[0] {
		t.Fatalf("the provider host is not the first tunnel host")
	}
	for _, host := range p.TunnelHosts() {
		s := proxySpec(t)
		s.ProviderHost = host
		if err := s.Validate(); err != nil {
			t.Errorf("the tunnel host %d: %v", slices.Index(p.TunnelHosts(), host), err)
		}
	}
	s.LoopbackTCP2 = notProxyPort(p, "::1", 40124)
	if err := s.Validate(); err != nil {
		t.Errorf("a second loopback port that is not the proxy's: %v", err)
	}
	data, err := EncodeSpec(s)
	if err != nil {
		t.Fatal(err)
	}
	if back, err := DecodeSpecBytes(data); err != nil || !slices.Equal(back.NetworkDenied, s.NetworkDenied) || back.NetworkAllowed != "" {
		t.Errorf("the spec changed in a round trip: %+v, %v", back, err)
	}

	ns, host := strconv.Itoa(int(p.ProxyNSPort())), strconv.Itoa(int(p.ProxyHostPort()))
	for _, tc := range []struct {
		name   string
		mutate func(s *Spec)
		field  string
	}{
		{"an allowed address", func(s *Spec) { s.NetworkAllowed = "198.51.100.77" }, "network_allowed"},
		{"an allowed address that is denied", func(s *Spec) { s.NetworkAllowed = s.NetworkDenied[0] }, "network_allowed"},
		{"a provider host under .test that is not listed", func(s *Spec) { s.ProviderHost = "unlisted-provider.test" }, "provider_host"},
		{"the provider host with one more label", func(s *Spec) { s.ProviderHost = "x." + s.ProviderHost }, "provider_host"},
		{"the loopback port is the namespace port", func(s *Spec) { s.LoopbackTCP = "127.0.0.1:" + ns }, "loopback_tcp"},
		{"the loopback port is the host port", func(s *Spec) { s.LoopbackTCP = "127.0.0.1:" + host }, "loopback_tcp"},
		{"the second loopback port is the namespace port", func(s *Spec) { s.LoopbackTCP2 = "[::1]:" + ns }, "loopback_tcp_2"},
		{"the second loopback port is the host port", func(s *Spec) { s.LoopbackTCP2 = "127.0.0.2:" + host }, "loopback_tcp_2"},
		{"no denied IPv6", func(s *Spec) { s.NetworkDenied = s.NetworkDenied[:len(s.NetworkDenied)-1] }, "network_denied"},
		{"no denied IPv4", func(s *Spec) { s.NetworkDenied = s.NetworkDenied[len(s.NetworkDenied)-1:] }, "network_denied"},
		{"two denied IPv6", func(s *Spec) { s.NetworkDenied = append(s.NetworkDenied, "2001:db8::a") }, "network_denied"},
		{"a denied loopback", func(s *Spec) { s.NetworkDenied[0] = "127.0.0.9" }, "network_denied[0]"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := proxySpec(t)
			tc.mutate(&s)
			err := s.Validate()
			if err == nil {
				t.Fatal("accepted")
			}
			if r := refusalOf(t, err); r.Field != tc.field || r.Reason == "" {
				t.Errorf("refused %s (%s), want %s", r.Field, r.Reason, tc.field)
			}
		})
	}
}

// The unknown-policy refusal names every policy.
func TestSpecValidateUnknownPolicyNamesEveryPolicy(t *testing.T) {
	s := limitedSpec()
	s.NetworkPolicy = "drop-local/2"
	r := refusalOf(t, s.Validate())
	for _, name := range []sandboxnet.PolicyName{sandboxnet.PolicyOpen, sandboxnet.PolicyDropLocal, sandboxnet.PolicyProviderOnly1, sandboxnet.PolicyProviderOnly, sandboxnet.PolicyProviderSocket} {
		if r.Field != "network_policy" || !strings.Contains(r.Reason, strconv.Quote(string(name))) {
			t.Errorf("the refusal %s %q does not name %s", r.Field, r.Reason, name)
		}
	}
}

func TestNewSpecProxyPolicyHasNoAllowed(t *testing.T) {
	p := proxyPolicy(t)
	denied, allowed := NetworkSentinels(p)
	if allowed != "" || !slices.Equal(denied, policySentinels(p)) {
		t.Errorf("NetworkSentinels: denied %q, allowed %q; want the policy's denied addresses and no allowed one", denied, allowed)
	}

	in := profileInputs(profile.Runtimes()[0])
	in.Network = p.Name()
	s, err := NewSpec(in, insideEnv(t, in), HostFacts{
		HolderPaths: []string{"/run/example/holder.sock"}, LoopbackTCP: notProxyPort(p, "127.0.0.1", 40123),
		AbstractSocket: "example-canary-1", ProviderHost: p.TunnelHosts()[0], ManagedMarker: "m",
	})
	if err != nil {
		t.Fatal(err)
	}
	if s.NetworkPolicy != p.Name() || s.NetworkAllowed != "" || !slices.Equal(s.NetworkDenied, policySentinels(p)) {
		t.Errorf("policy %q, denied %q, allowed %q", s.NetworkPolicy, s.NetworkDenied, s.NetworkAllowed)
	}
}
