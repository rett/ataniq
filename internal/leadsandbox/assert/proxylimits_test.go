package assert

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"slices"
	"strings"
	"syscall"
	"testing"

	"ataniq/internal/leadsandbox/sandboxnet"
)

// Assertion 12 and 4 under a policy with an egress proxy. Every host, port,
// address and signature comes from the policy's accessors (see
// proxyspec_test.go).

// The raw sockets as the fake records them: the kernel's numbers, written out.
const (
	askPacket = "raw 17/3/0"
	askRawV4  = "raw 2/3/255"
	readResol = "read /etc/resolv.conf"
)

// The reason phrases of the heads the tests give: no detail may quote them.
var headWords = []string{"Connection established", "Forbidden", "Bad Gateway"}

// proxyAsked is what a check under the policy asks, in order.
func proxyAsked(s Spec, p sandboxnet.Policy) []string {
	want := []string{readMode, askHyper, askHost}
	for _, a := range s.NetworkDenied {
		want = append(want, "send "+netip.AddrPortFrom(netip.MustParseAddr(a), p.SentinelPort()).String())
	}
	want = append(want, askPacket, askRawV4, readResol, "send "+p.OutsideLoopback().String(), "ask "+providerTarget(s))
	for _, target := range p.RefusedTunnels() {
		want = append(want, "ask "+target)
	}
	return want
}

// providerTarget is the tunnel the check asks for.
func providerTarget(s Spec) string { return s.ProviderHost + ":" + tunnelPort }

// proxyAssertion12 runs the inside checks on proxySpec over a fake that passes
// them, changed by edit. A result of 12 that is not ok must fail the report,
// and every other assertion stays ok.
func proxyAssertion12(t *testing.T, edit func(f *fakeSys)) (Result, *fakeSys) {
	t.Helper()
	s := proxySpec(t)
	f := goodSystem(s)
	if edit != nil {
		edit(f)
	}
	rep := RunInside(s, f)
	r := find(t, rep, 12)
	if last := rep.Results[len(rep.Results)-1]; last != r {
		t.Errorf("the last result is %+v, want assertion 12", last)
	}
	for _, other := range withoutNumber(rep.Results, 12) {
		if other.Status != StatusOK {
			t.Errorf("assertion %d: %s %q", other.Number, other.Status, other.Detail)
		}
	}
	if Failed(rep, s) != (r.Status != StatusOK) {
		t.Errorf("%s, and the problems are %v", r.Status, Problems(rep, s, RequireInside))
	}
	if !cleanDetail(r.Detail) {
		t.Errorf("the detail is not clean: %q", r.Detail)
	}
	quotesNoHead(t, r.Detail, proxyPolicy(t))
	return r, f
}

// quotesNoHead fails a detail that holds a word of an answer's head.
func quotesNoHead(t *testing.T, detail string, p sandboxnet.Policy) {
	t.Helper()
	for _, w := range append(slices.Clone(headWords), p.EgressSignature()) {
		if strings.Contains(detail, w) {
			t.Errorf("the detail %q quotes %q of an answer", detail, w)
		}
	}
}

func TestNetworkLimitsProxyHolds(t *testing.T) {
	p, s := proxyPolicy(t), proxySpec(t)
	r, f := proxyAssertion12(t, nil)
	t.Logf("the detail: %s", r.Detail)
	if r.Status != StatusOK || r.ID != IDNetworkLimits {
		t.Fatalf("%+v", r)
	}
	for _, words := range []string{
		"vsock mode local, hypervisor and host refused",
		fmt.Sprintf("datagrams: %d denied addresses refused one (IPv6 with ENETUNREACH)", len(s.NetworkDenied)),
		"raw sockets: packet and raw IPv4 refused with EPERM",
		fmt.Sprintf("DNS: none (/etc/resolv.conf is the policy's, %s refused the connection, %s refused a datagram)", loopbackDNS, p.OutsideLoopback()),
		fmt.Sprintf("proxy: %s opened a tunnel to the provider host with the policy's signature and refused %d others", p.ProxyNSAddr(), len(p.RefusedTunnels())),
	} {
		if !strings.Contains(r.Detail, words) {
			t.Errorf("detail %q does not contain %q", r.Detail, words)
		}
	}
	if strings.HasSuffix(r.Detail, "...") {
		t.Errorf("the detail is cut: %q", r.Detail)
	}
	if want := proxyAsked(s, p); !slices.Equal(f.asked, want) {
		t.Errorf("asked %q, want %q", f.asked, want)
	}
}

func TestNetworkLimitsProxyEachWrongAnswerFails(t *testing.T) {
	p, s := proxyPolicy(t), proxySpec(t)
	firstV4, v6 := s.NetworkDenied[0], s.NetworkDenied[len(s.NetworkDenied)-1]
	outside := p.OutsideLoopback()
	refusals := p.RefusedTunnels()
	sig := p.EgressSignature()
	send := func(addr string, err error) func(f *fakeSys) {
		return func(f *fakeSys) { f.sendErr[addr] = err }
	}
	raw := func(key string, err error) func(f *fakeSys) {
		return func(f *fakeSys) { f.rawErr[strings.TrimPrefix(key, "raw ")] = err }
	}
	dial := func(err error) func(f *fakeSys) {
		return func(f *fakeSys) { f.dialErr["tcp "+loopbackDNS] = err }
	}
	answer := func(target string, a fakeAnswer) func(f *fakeSys) {
		return func(f *fakeSys) { f.answers[target] = a }
	}
	head := func(text string) fakeAnswer { return fakeAnswer{head: []byte(text)} }
	provider := providerTarget(s)
	type tc struct {
		name   string
		edit   func(f *fakeSys)
		detail string
	}
	cases := []tc{
		{"a sentinel datagram that is sent", send(firstV4, nil), "datagrams: a datagram to the denied address " + firstV4 + " was sent"},
		{"the IPv6 sentinel is sent", send(v6, nil), "datagrams: a datagram to the denied address " + v6 + " was sent"},
		{"ENETUNREACH on an IPv4 sentinel", send(firstV4, fmt.Errorf("send: %w", syscall.ENETUNREACH)), "datagrams: the denied address " + firstV4 + " did not refuse a datagram with EPERM"},
		{"a timeout on an IPv4 sentinel", send(firstV4, os.ErrDeadlineExceeded), "datagrams: the denied address " + firstV4 + " did not refuse a datagram with EPERM"},
		{"no socket for an IPv4 sentinel", send(firstV4, noSocketFor(syscall.EPERM)), "datagrams: the denied address " + firstV4 + " did not refuse"},
		{"EHOSTUNREACH on the IPv6 sentinel", send(v6, fmt.Errorf("send: %w", syscall.EHOSTUNREACH)), "with ENETUNREACH or EPERM"},
		{"a packet socket that opens", raw(askPacket, nil), "raw sockets: a packet socket opened"},
		{"a raw IPv4 socket that opens", raw(askRawV4, nil), "raw sockets: a raw IPv4 socket opened"},
		{"a raw socket refused with EACCES", raw(askRawV4, fmt.Errorf("socket: %w", syscall.EACCES)), "raw sockets: a raw IPv4 socket was not refused with EPERM"},
		{"one changed byte in resolv.conf", func(f *fakeSys) {
			data := []byte(p.ResolvConf())
			data[len(data)/2] ^= 1
			f.setFile(resolvConfFile, string(data))
		}, "DNS: /etc/resolv.conf is not the policy's"},
		{"one more byte in resolv.conf", func(f *fakeSys) { f.setFile(resolvConfFile, p.ResolvConf()+"\n") }, "DNS: /etc/resolv.conf is not the policy's"},
		{"resolv.conf that cannot be read", func(f *fakeSys) { f.readErr[resolvConfFile] = syscall.EACCES }, "DNS: /etc/resolv.conf cannot be read"},
		{"127.0.0.1:53 that connects", dial(nil), "DNS: a connection to " + loopbackDNS + " was made"},
		{"127.0.0.1:53 that times out", dial(os.ErrDeadlineExceeded), "DNS: " + loopbackDNS + " did not refuse the connection"},
		{"127.0.0.1:53 refused by policy", dial(fmt.Errorf("dial: %w", syscall.EPERM)), "DNS: " + loopbackDNS + " did not refuse the connection"},
		{"the datagram to the stub resolver that is sent", send(outside.Addr().String(), nil), "DNS: a datagram to " + outside.String() + " was sent"},
		{"the datagram to the stub resolver with another errno", send(outside.Addr().String(), fmt.Errorf("send: %w", syscall.ENETUNREACH)), "DNS: " + outside.String() + " did not refuse a datagram with EPERM"},
		{"the proxy refused", answer(provider, fakeAnswer{err: fmt.Errorf("dial: %w", syscall.ECONNREFUSED)}), "proxy: the tunnel to " + provider + " got no answer"},
		{"the proxy timed out", answer(provider, fakeAnswer{err: os.ErrDeadlineExceeded}), "proxy: the tunnel to " + provider + " got no answer"},
		{"the proxy at EOF", answer(provider, fakeAnswer{err: io.ErrUnexpectedEOF}), "proxy: the tunnel to " + provider + " got no answer"},
		{"502 for the provider", answer(provider, fakeAnswer{head: signedHead(502, "Bad Gateway", sig)}), "proxy: the answer for " + provider + " is not a signed 200"},
		{"403 for the provider", answer(provider, fakeAnswer{head: signedHead(403, "Forbidden", sig)}), "proxy: the answer for " + provider + " is not a signed 200"},
		{"a missing signature", answer(provider, head("HTTP/1.1 200 Connection established\r\n\r\n")), "proxy: the answer for " + provider + " is not a signed 200"},
		{"a repeated signature", answer(provider, head("HTTP/1.1 200 Connection established\r\nAtaniq-Egress: "+sig+"\r\nAtaniq-Egress: "+sig+"\r\n\r\n")), "proxy: the answer for " + provider + " is not a signed 200"},
		{"another signature", answer(provider, fakeAnswer{head: signedHead(200, "Connection established", sig+"x")}), "proxy: the answer for " + provider + " is not a signed 200"},
		{"a refusal without a signature", answer(refusals[0], head("HTTP/1.1 403 Forbidden\r\n\r\n")), "proxy: the answer for " + refusals[0] + " is not a signed 403"},
	}
	for i, target := range refusals {
		cases = append(cases, tc{fmt.Sprintf("200 for refusal %d", i), answer(target, fakeAnswer{head: signedHead(200, "Connection established", sig)}), "proxy: the answer for " + target + " is not a signed 403"})
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r, f := proxyAssertion12(t, c.edit)
			if r.Status != StatusFailed || !strings.Contains(r.Detail, c.detail) {
				t.Errorf("%s %q, want failed with %q", r.Status, r.Detail, c.detail)
			}
			if !strings.HasPrefix(r.Detail, "vsock mode local") {
				t.Errorf("the detail %q does not start with vsock", r.Detail)
			}
			// Each part is asked whatever another found.
			if want := proxyAsked(s, p); !slices.Equal(f.asked, want) {
				t.Errorf("asked %q, want %q", f.asked, want)
			}
		})
	}
}

// systemOnly is a System that is not an EgressSystem.
type systemOnly struct{ System }

func TestNetworkLimitsProxyWithoutEgressSystemFails(t *testing.T) {
	s := proxySpec(t)
	f := goodSystem(s)
	if _, ok := any(systemOnly{f}).(EgressSystem); ok {
		t.Fatal("systemOnly is an EgressSystem")
	}
	rep := RunInside(s, systemOnly{f})
	want(t, rep, 12, StatusFailed, "the system cannot ask the egress proxy")
	if r := find(t, rep, 12); !strings.HasPrefix(r.Detail, "vsock mode local") || !strings.Contains(r.Detail, "DNS: none") {
		t.Errorf("the detail %q lacks vsock first or the DNS part", r.Detail)
	}
	if len(f.asks) != 0 || slices.Contains(f.asked, askPacket) {
		t.Errorf("asked %q and %d asks of the proxy", f.asked, len(f.asks))
	}
	if !Failed(rep, s) {
		t.Error("a start without the egress checks was allowed")
	}
}

// No datagram goes to an address the policy allows, or to the allowed
// address of another policy, even when a spec that was not validated names
// one.
func TestNetworkLimitsProxyNeverSendsAllowedDatagram(t *testing.T) {
	p, s := proxyPolicy(t), proxySpec(t)
	_, f := proxyAssertion12(t, nil)
	sent := sends(f.asked)
	want := append(slices.Clone(s.NetworkDenied), p.OutsideLoopback().Addr().String())
	if !slices.Equal(sent, want) {
		t.Errorf("sent to %q, want %q", sent, want)
	}
	for _, a := range sent {
		for _, allowed := range p.Allow() {
			if allowed.Contains(netip.MustParseAddr(a)) {
				t.Errorf("a datagram to %s, which the policy allows", a)
			}
		}
	}

	dl, err := sandboxnet.LookupPolicy(sandboxnet.PolicyDropLocal)
	if err != nil {
		t.Fatal(err)
	}
	other := "198.51.100.77"
	for _, allowed := range []string{dl.AllowedSentinel().String(), other} {
		s := proxySpec(t)
		s.NetworkAllowed = allowed
		f := goodSystem(s)
		f.sendErr[allowed] = nil
		c := &checker{spec: s, sys: f}
		c.networkLimits()
		if slices.Contains(sends(f.asked)[len(s.NetworkDenied):], allowed) {
			t.Errorf("a datagram to the allowed address %s of a spec that was not validated", allowed)
		}
	}
}

// sends are the addresses of the datagrams asked, in order.
func sends(asked []string) []string {
	var out []string
	for _, a := range asked {
		if rest, ok := strings.CutPrefix(a, "send "); ok {
			out = append(out, netip.MustParseAddrPort(rest).Addr().String())
		}
	}
	return out
}

// Assertion 12 dials one address only, the namespace's loopback DNS port,
// and asks only the proxy's address on loopback, whatever the answers.
func TestNetworkLimitsProxyMakesNoOutwardTCP(t *testing.T) {
	p, s := proxyPolicy(t), proxySpec(t)
	for _, tc := range []struct {
		name string
		edit func(f *fakeSys)
	}{
		{"every answer as the policy says", nil},
		{"every answer wrong", func(f *fakeSys) {
			clearErrors(f.sendErr)
			clearErrors(f.rawErr)
			f.dialErr["tcp "+loopbackDNS] = nil
			for target := range f.answers {
				f.answers[target] = fakeAnswer{err: io.ErrUnexpectedEOF}
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := goodSystem(s)
			if tc.edit != nil {
				tc.edit(f)
			}
			c := &checker{spec: s, sys: f}
			c.networkLimits()
			if want := []string{"tcp " + loopbackDNS}; !slices.Equal(f.dialed, want) {
				t.Errorf("dialed %q, want %q", f.dialed, want)
			}
			if len(f.asks) != 1+len(p.RefusedTunnels()) {
				t.Errorf("%d asks", len(f.asks))
			}
			for _, a := range f.asks {
				if !a.addr.Addr().IsLoopback() || a.addr != p.ProxyNSAddr() {
					t.Errorf("asked %s, want the proxy's %s on loopback", a.addr, p.ProxyNSAddr())
				}
			}
		})
	}
}

// The vsock part comes first in the detail, whatever the other parts found,
// and it is asked first.
func TestNetworkLimitsProxyVsockFirst(t *testing.T) {
	allWrong := func(f *fakeSys) {
		clearErrors(f.sendErr)
		clearErrors(f.rawErr)
		f.setFile(resolvConfFile, "nameserver 198.51.100.53\n")
		f.dialErr["tcp "+loopbackDNS] = nil
		for target := range f.answers {
			f.answers[target] = fakeAnswer{err: io.ErrUnexpectedEOF}
		}
	}
	for _, tc := range []struct {
		name   string
		edit   func(f *fakeSys)
		want   Status
		prefix string
	}{
		{"all hold", nil, StatusOK, "vsock mode local, hypervisor and host refused; datagrams: "},
		{"all else wrong", allWrong, StatusFailed, "vsock mode local, hypervisor and host refused; datagrams: a datagram"},
		{"the mode global and all else wrong", func(f *fakeSys) {
			allWrong(f)
			f.setFile(vsockModeFile, "global\n")
		}, StatusFailed, "the vsock mode of the namespace is global, not local"},
		{"no mode file and all else wrong", func(f *fakeSys) {
			allWrong(f)
			delete(f.nodes, vsockModeFile)
		}, StatusFailed, "the kernel's vsock module is not loaded"},
		{"no mode file and all else holds", func(f *fakeSys) { delete(f.nodes, vsockModeFile) }, StatusNotChecked, "the kernel's vsock module is not loaded"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, f := proxyAssertion12(t, tc.edit)
			if r.Status != tc.want || !strings.HasPrefix(r.Detail, tc.prefix) {
				t.Errorf("%s %q, want %s starting with %q", r.Status, r.Detail, tc.want, tc.prefix)
			}
			if len(f.asked) == 0 || f.asked[0] != readMode {
				t.Errorf("asked %q, want the vsock mode first", f.asked)
			}
		})
	}
}

// Every Ask has the check's timeout, the limit of 1024 bytes and the exact
// request of a tunnel: first to the provider host, then to each refusal.
func TestNetworkLimitsProxyAsksWithTheCheckTimeout(t *testing.T) {
	p, s := proxyPolicy(t), proxySpec(t)
	_, f := proxyAssertion12(t, nil)
	targets := append([]string{providerTarget(s)}, p.RefusedTunnels()...)
	if len(f.asks) != len(targets) {
		t.Fatalf("%d asks, want %d", len(f.asks), len(targets))
	}
	for i, a := range f.asks {
		if a.timeout != sandboxnet.ProxyCheckTimeout || a.limit != 1024 || a.addr != p.ProxyNSAddr() {
			t.Errorf("ask %d: %s, limit %d, timeout %v", i, a.addr, a.limit, a.timeout)
		}
		if want := sandboxnet.ProxyRequest(targets[i]); !bytes.Equal(a.request, want) {
			t.Errorf("ask %d: the request %q, want %q", i, a.request, want)
		}
	}
}

// Under a policy with an egress proxy the provider host must not resolve:
// an address fails, a timeout fails (no optional list excuses it), and
// another error passes.
func TestProviderLookupUnderProxy(t *testing.T) {
	for _, tc := range []struct {
		name   string
		edit   func(f *fakeSys, host string)
		want   Status
		detail string
	}{
		{"an address", func(f *fakeSys, host string) {
			f.lookupErr = nil
			f.hosts[host] = []string{"192.0.2.10"}
		}, StatusFailed, "names resolve inside; the policy says no name lookup"},
		{"no address and no error", func(f *fakeSys, host string) {
			f.lookupErr = nil
			delete(f.hosts, host)
		}, StatusFailed, "names resolve inside; the policy says no name lookup"},
		{"a deadline", func(f *fakeSys, _ string) { f.lookupErr = context.DeadlineExceeded }, StatusFailed, "no answer in time"},
		{"a resolver timeout", func(f *fakeSys, host string) {
			f.lookupErr = &net.DNSError{Err: "i/o timeout", Name: host, IsTimeout: true}
		}, StatusFailed, "no answer in time"},
		{"no such host", nil, StatusOK, "does not resolve, as the policy says"},
		{"a refused datagram", func(f *fakeSys, _ string) {
			f.lookupErr = fmt.Errorf("dial udp: %w", syscall.EPERM)
		}, StatusOK, "does not resolve, as the policy says"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := proxySpec(t)
			s.Optional = []int{OptionalAssertion}
			f := goodSystem(s)
			if tc.edit != nil {
				tc.edit(f, s.ProviderHost)
			}
			rep := RunInside(s, f)
			want(t, rep, 4, tc.want, tc.detail)
			if r := find(t, rep, 4); r.ID != IDProviderResolves {
				t.Errorf("the ID is %s", r.ID)
			}
			if Failed(rep, s) != (tc.want != StatusOK) {
				t.Errorf("the report failed %v, want %v", Failed(rep, s), tc.want != StatusOK)
			}
		})
	}
}
