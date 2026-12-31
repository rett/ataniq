package sandboxnet

import (
	"errors"
	"reflect"
	"strings"
	"testing"
)

// The values of provider-socket/1, written out once beside policy.go.
func TestProviderSocketValues(t *testing.T) {
	p := mustPolicy(t, "provider-socket/1")
	q := mustPolicy(t, PolicyProviderOnly)
	for _, v := range []struct{ name, got, want string }{
		{"name", string(p.Name()), "provider-socket/1"},
		{"tunnel hosts", strings.Join(p.TunnelHosts(), " "), strings.Join(q.TunnelHosts(), " ")},
		{"resolv.conf", p.ResolvConf(), "nameserver 192.0.2.53\noptions timeout:1 attempts:1\n"},
		{"socket folder", p.ProxySocketDir(), "/ataniq/egress"},
		{"socket name", p.ProxySocketName(), "egress.sock"},
		{"proxy namespace address", p.ProxyNSAddr().String(), "127.0.0.1:21443"},
		{"proxy URL", p.ProxyURL(), "http://127.0.0.1:21443"},
		{"no proxy", p.NoProxy(), "127.0.0.1,localhost,::1"},
		{"card egress revision", p.CardEgressRevision(), "5"},
		{"signature", p.EgressSignature(), "provider-socket/1 tunnels=" + p.TunnelDigest()},
		{"IPv4 deny list", texts(p.DenyIPv4()), texts(q.DenyIPv4())},
		{"IPv6 deny list", texts(p.DenyIPv6()), texts(q.DenyIPv6())},
		{"allow list", texts(p.Allow()), texts(q.Allow())},
		{"denied sentinels", texts(p.DeniedSentinels()), texts(q.DeniedSentinels())},
		{"refused tunnels", strings.Join(p.RefusedTunnels(), " "), strings.Join(q.RefusedTunnels(), " ")},
	} {
		if v.got != v.want {
			t.Errorf("%s:\ngot  %q\nwant %q", v.name, v.got, v.want)
		}
	}
	if !p.NoDevice() || !p.HasProxy() || !p.Ready() || !p.Provable() {
		t.Errorf("no device %v, proxy %v, ready %v, provable %v", p.NoDevice(), p.HasProxy(), p.Ready(), p.Provable())
	}
}

func TestProviderSocketHasNoPastaAndNoHostPort(t *testing.T) {
	p := mustPolicy(t, PolicyProviderSocket)
	if words := p.PastaArgs(); words == nil || len(words) != 0 {
		t.Errorf("pasta words %#v, want an empty list", words)
	}
	if p.ProxyHostPort() != 0 || p.ProxyHostAddr().IsValid() {
		t.Errorf("host port %d, host address %s, want none", p.ProxyHostPort(), p.ProxyHostAddr())
	}
	if err := CheckPortFloor([]byte("1024\n"), p.ProxyHostPort()); !errors.Is(err, errNoHostPort) {
		t.Errorf("the port floor is judged for a policy without a host port: %v", err)
	}
	// An unreadable value says so for any port.
	if err := CheckPortFloor(nil, 0); !errors.Is(err, errPortFloorUnread) {
		t.Errorf("an empty value with no port: %v", err)
	}
}

// The signature of a list of two hosts under .test, so that a change of the
// digest's form fails here and not only with the real list.
func TestProviderSocketSignature(t *testing.T) {
	p, err := providerSocketWith(testHosts)
	if err != nil {
		t.Fatal(err)
	}
	const digest = "ce54e0979701e12a"
	for _, v := range []struct{ name, got, want string }{
		{"tunnel digest", p.TunnelDigest(), digest},
		{"signature", p.EgressSignature(), "provider-socket/1 tunnels=" + digest},
		{"card text", p.CardText(), "HTTPS only to 2 provider hosts (list " + digest[:8] + ") by proxy; no network device; checked at start"},
	} {
		if v.got != v.want {
			t.Errorf("%s:\ngot  %q\nwant %q", v.name, v.got, v.want)
		}
	}
	head := []byte("HTTP/1.1 200 OK\r\nAtaniq-Egress: " + p.EgressSignature() + "\r\n\r\n")
	if err := p.CheckProxyAnswer(head, 200); err != nil {
		t.Errorf("its own answer: %v", err)
	}
	if err := testPolicy(t, testHosts...).CheckProxyAnswer(head, 200); !errors.Is(err, errOtherSignature) {
		t.Errorf("provider-only takes the answer: %v", err)
	}
	if want := mustPolicy(t, PolicyProviderSocket); !reflect.DeepEqual(want.PastaArgs(), p.PastaArgs()) || want.ProxySocketDir() != p.ProxySocketDir() {
		t.Error("the looked-up policy is not the same construction")
	}
	if _, err := providerSocketWith(nil); err == nil || !strings.Contains(err.Error(), "provider-socket/1") {
		t.Errorf("an empty list: %v", err)
	}
	if _, err := providerSocketWith([]string{"192.0.2.1"}); err == nil {
		t.Error("an address is taken as a host")
	}
}

// The goldens of the older policies are older than these accessors, so their
// values are held here.
func TestOtherPoliciesHaveADeviceAndNoSocket(t *testing.T) {
	for _, name := range knownPolicies {
		if name == PolicyProviderSocket {
			continue
		}
		p := mustPolicy(t, name)
		if p.NoDevice() || p.ProxySocketDir() != "" || p.ProxySocketName() != "" {
			t.Errorf("%s: no device %v, socket %q %q", name, p.NoDevice(), p.ProxySocketDir(), p.ProxySocketName())
		}
		if len(p.PastaArgs()) == 0 {
			t.Errorf("%s has no pasta words", name)
		}
	}
	if (Policy{}).NoDevice() {
		t.Error("the zero Policy says it has no device")
	}
}

func TestProviderSocketNamesAreExact(t *testing.T) {
	for _, name := range []PolicyName{"provider-socket", "provider-socket/", "provider-socket/0", "provider-socket/2",
		"PROVIDER-SOCKET/1", "provider-socket/1 ", " provider-socket/1", "provider_socket/1"} {
		if p, err := LookupPolicy(name); !errors.Is(err, ErrUnknownPolicy) || p.Name() != "" || p.PastaArgs() != nil || p.NoDevice() {
			t.Errorf("%q: policy %q, error %v", name, p.Name(), err)
		}
	}
}
