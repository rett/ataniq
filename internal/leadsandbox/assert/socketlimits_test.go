package assert

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"syscall"
	"testing"

	"ataniq/internal/leadsandbox/profile"
	"ataniq/internal/leadsandbox/sandboxnet"
)

// socketPolicy is the policy without a network device.
func socketPolicy(t testing.TB) sandboxnet.Policy {
	t.Helper()
	p, err := sandboxnet.LookupPolicy(sandboxnet.PolicyProviderSocket)
	if err != nil || !p.NoDevice() || !p.HasProxy() || len(p.RefusedTunnels()) == 0 {
		t.Fatalf("the policy %s: %v, no device %v, proxy %v", sandboxnet.PolicyProviderSocket, err, p.NoDevice(), p.HasProxy())
	}
	return p
}

// socketSpec is a valid spec with that policy.
func socketSpec(t testing.TB) Spec {
	t.Helper()
	p := socketPolicy(t)
	s := testSpec(profile.Runtimes()[0])
	s.NetworkPolicy = p.Name()
	s.NetworkDenied = policySentinels(p)
	s.ProviderHost = p.TunnelHosts()[0]
	s.SeccompExpected = true
	s.OpenDescriptors = []int{4, 5}
	return s
}

// only runs the inside checks on socketSpec over a fake that passes them,
// changed by edit, and returns the result of assertion n. Every other assertion
// must stay ok, and the report must fail exactly when n is not ok.
func only(t *testing.T, n int, edit func(f *fakeSys)) (Result, *fakeSys) {
	t.Helper()
	s := socketSpec(t)
	f := goodSystem(s)
	if edit != nil {
		edit(f)
	}
	rep := RunInside(s, f)
	if _, err := ParseProbeLine(EncodeLine(rep)); err != nil {
		t.Errorf("the report line: %v", err)
	}
	for _, r := range withoutNumber(rep.Results, n) {
		if r.Status != StatusOK {
			t.Errorf("assertion %d: %s %q", r.Number, r.Status, r.Detail)
		}
	}
	r := find(t, rep, n)
	if Failed(rep, s) != (r.Status != StatusOK) {
		t.Errorf("%s, and the problems are %v", r.Status, Problems(rep, s, RequireInside))
	}
	return r, f
}

// socketAsked is what assertion 12 asks under the policy, in order, but for the
// reads of the kernel's tables.
func socketAsked(s Spec, p sandboxnet.Policy) []string {
	var want []string
	for _, a := range s.NetworkDenied {
		if strings.Contains(a, ":") {
			a = "[" + a + "]"
		}
		want = append(want, fmt.Sprintf("send %s:%d", a, p.SentinelPort()))
	}
	want = append(want, "raw 17/3/0", "raw 40/1/0", "raw 2/3/255", readResol, "ask socket "+providerTarget(s))
	for _, target := range p.RefusedTunnels() {
		want = append(want, "ask socket "+target)
	}
	return want
}

func TestSocketLimitsHold(t *testing.T) {
	p, s := socketPolicy(t), socketSpec(t)
	r, f := only(t, 12, nil)
	want := "network: loopback is the only device and there is no route; " +
		fmt.Sprintf("datagrams: %d denied addresses refused one with ENETUNREACH; ", len(s.NetworkDenied)) +
		"sockets: packet and vsock refused with EAFNOSUPPORT, raw IPv4 with EPERM; " +
		"DNS: none (/etc/resolv.conf is the policy's, 127.0.0.1:53 and 127.0.0.53:53 refused the connection); " +
		fmt.Sprintf("proxy: /ataniq/egress/egress.sock opened a tunnel to the provider host with the policy's signature and refused %d others", len(p.RefusedTunnels()))
	if r.Status != StatusOK || r.Detail != want {
		t.Errorf("%s %q, want ok with %q", r.Status, r.Detail, want)
	}
	if want := socketAsked(s, p); !slices.Equal(f.asked, want) {
		t.Errorf("asked %q, want %q", f.asked, want)
	}
	targets := append([]string{providerTarget(s)}, p.RefusedTunnels()...)
	if len(f.asks) != len(targets) {
		t.Fatalf("%d asks, want %d", len(f.asks), len(targets))
	}
	for i, a := range f.asks {
		if a.socket != "/ataniq/egress/egress.sock" || a.addr.IsValid() || a.timeout != sandboxnet.ProxyCheckTimeout || a.limit != 1024 ||
			!bytes.Equal(a.request, sandboxnet.ProxyRequest(targets[i])) {
			t.Errorf("ask %d: %+v", i, a)
		}
	}
	// Assertion 3 dials its two addresses, assertion 12 the two of DNS, and
	// nothing dials the port that no forwarder listens on yet.
	if want := []string{"tcp " + s.LoopbackTCP, "unix @" + s.AbstractSocket, "tcp 127.0.0.1:53", "tcp 127.0.0.53:53"}; !slices.Equal(f.dialed, want) {
		t.Errorf("dialed %q, want %q", f.dialed, want)
	}
}

func TestSocketLimitsEachWrongAnswerFails(t *testing.T) {
	p, s := socketPolicy(t), socketSpec(t)
	sig := p.EgressSignature()
	provider := providerTarget(s)
	v4, v6 := s.NetworkDenied[0], s.NetworkDenied[len(s.NetworkDenied)-1]
	const (
		noV4Route = "network: there is an IPv4 route on "
		noV6Route = "network: there is an IPv6 route to "
		route6    = "20010db8000000000000000000000000 40 00000000000000000000000000000000 00 00000000000000000000000000000000 00000100 00000001 00000000 00000001 "
		default6  = "00000000000000000000000000000000 00 00000000000000000000000000000000 00 00000000000000000000000000000000 00000100 00000001 00000000 00000001 "
	)
	file := func(path, data string) func(f *fakeSys) { return func(f *fakeSys) { f.setFile(path, data) } }
	unread := func(path string, err error) func(f *fakeSys) {
		return func(f *fakeSys) { f.readErr[path] = err }
	}
	send := func(addr string, err error) func(f *fakeSys) {
		return func(f *fakeSys) { f.sendErr[addr] = err }
	}
	raw := func(key string, err error) func(f *fakeSys) {
		return func(f *fakeSys) { f.rawErr[key] = err }
	}
	dial := func(addr string, err error) func(f *fakeSys) {
		return func(f *fakeSys) { f.dialErr["tcp "+addr] = err }
	}
	answer := func(target string, head []byte, err error) func(f *fakeSys) {
		return func(f *fakeSys) { f.answers[target] = fakeAnswer{head, err} }
	}
	type tc struct {
		name   string
		edit   func(f *fakeSys)
		detail string
	}
	cases := []tc{
		{"another device", file(netDevFile, loopbackOnlyDev+"  eth0:       0       0    0\n"), `network: there is the device "eth0" beside loopback`},
		{"a device whose name starts like loopback", file(netDevFile, loopbackOnlyDev+"  lo2:       0       0    0\n"), `network: there is the device "lo2" beside loopback`},
		{"no loopback device", file(netDevFile, strings.Join(strings.SplitAfter(loopbackOnlyDev, "\n")[:2], "")), "does not list the loopback device"},
		{"an empty list of devices", file(netDevFile, ""), "does not list the loopback device"},
		{"a line that names no device", file(netDevFile, loopbackOnlyDev+"eth0\n"), "names no device"},
		{"devices that cannot be read", unread(netDevFile, syscall.EACCES), "network: /proc/self/net/dev cannot be read"},
		{"an IPv4 route", file(netRouteFile, noRoutes+"eth0\t00000000\t010200C0\t0003\t0\t0\t0\t00000000\t0\t0\t0\n"), noV4Route + `"eth0"`},
		{"an IPv4 route on loopback", file(netRouteFile, noRoutes+"lo\t00000000\t00000000\t0001\t0\t0\t0\t00000000\t0\t0\t0\n"), noV4Route + `"lo"`},
		{"an IPv4 route without headings", file(netRouteFile, "eth0\t00000000\n"), noV4Route + `"eth0"`},
		{"IPv4 routes that cannot be read", unread(netRouteFile, syscall.ENOENT), "network: /proc/self/net/route cannot be read"},
		{"an IPv6 route", file(netRoute6File, noRoutes6+route6+"eth0\n"), noV6Route + "20010db8000000000000000000000000/40 on \"eth0\""},
		{"an IPv6 default route on loopback", file(netRoute6File, noRoutes6+default6+"lo\n"), noV6Route},
		{"an IPv6 refusal on another device", file(netRoute6File, strings.Replace(noRoutes6, "00200200       lo", "00200200       eth0", 1)), noV6Route},
		{"an IPv6 line that is no route", file(netRoute6File, noRoutes6+"lo\n"), "is not a route"},
		{"IPv6 routes that cannot be read", unread(netRoute6File, syscall.ENOENT), "network: /proc/self/net/ipv6_route cannot be read"},

		{"a datagram that is sent", send(v4, nil), "datagrams: a datagram to the denied address " + v4 + " was sent"},
		{"an IPv6 datagram that is sent", send(v6, nil), "datagrams: a datagram to the denied address " + v6 + " was sent"},
		{"EPERM for a datagram", send(v4, fmt.Errorf("send: %w", syscall.EPERM)), "the denied address " + v4 + " did not refuse a datagram with ENETUNREACH"},
		{"EPERM for an IPv6 datagram", send(v6, fmt.Errorf("send: %w", syscall.EPERM)), "the denied address " + v6 + " did not refuse a datagram with ENETUNREACH"},
		{"EHOSTUNREACH for a datagram", send(v4, fmt.Errorf("send: %w", syscall.EHOSTUNREACH)), "did not refuse a datagram with ENETUNREACH"},
		{"EADDRNOTAVAIL for an IPv6 datagram", send(v6, fmt.Errorf("send: %w", syscall.EADDRNOTAVAIL)), "did not refuse a datagram with ENETUNREACH"},
		{"no socket for a datagram", send(v4, noSocketFor(syscall.ENETUNREACH)), "did not refuse a datagram with ENETUNREACH"},

		{"a packet socket that opens", raw("17/3/0", nil), "sockets: a packet socket opened"},
		{"a vsock socket that opens", raw("40/1/0", nil), "sockets: a vsock socket opened"},
		{"a raw socket that opens", raw("2/3/255", nil), "sockets: a raw IPv4 socket opened"},
		{"a packet socket the filter did not see", raw("17/3/0", fmt.Errorf("socket: %w", syscall.EPERM)), "sockets: a packet socket was not refused with EAFNOSUPPORT"},
		{"a vsock socket with EPERM", raw("40/1/0", fmt.Errorf("socket: %w", syscall.EPERM)), "sockets: a vsock socket was not refused with EAFNOSUPPORT"},
		{"a raw socket with EAFNOSUPPORT", raw("2/3/255", fmt.Errorf("socket: %w", syscall.EAFNOSUPPORT)), "sockets: a raw IPv4 socket was not refused with EPERM"},
		{"a raw socket with EMFILE", raw("2/3/255", fmt.Errorf("socket: %w", syscall.EMFILE)), "sockets: a raw IPv4 socket was not refused with EPERM"},

		{"another resolver file", file(resolvConfFile, p.ResolvConf()+"\n"), "DNS: /etc/resolv.conf is not the policy's"},
		{"no resolver file", unread(resolvConfFile, syscall.ENOENT), "DNS: /etc/resolv.conf cannot be read"},
		{"a name server on loopback", dial("127.0.0.1:53", nil), "DNS: a connection to 127.0.0.1:53 was made"},
		{"the host's stub resolver", dial("127.0.0.53:53", nil), "DNS: a connection to 127.0.0.53:53 was made"},
		{"a stub resolver that times out", dial("127.0.0.53:53", os.ErrDeadlineExceeded), "DNS: 127.0.0.53:53 did not refuse the connection"},
		{"a stub resolver without a route", dial("127.0.0.53:53", syscall.ENETUNREACH), "DNS: 127.0.0.53:53 did not refuse the connection"},

		{"no proxy socket", answer(provider, nil, fmt.Errorf("dial: %w", syscall.ENOENT)), "proxy: the tunnel to " + provider + " got no answer"},
		{"a proxy that refuses the connection", answer(provider, nil, fmt.Errorf("dial: %w", syscall.ECONNREFUSED)), "proxy: the tunnel to " + provider + " got no answer"},
		{"a proxy that hangs up", answer(provider, nil, io.ErrUnexpectedEOF), "proxy: the tunnel to " + provider + " got no answer"},
		{"an unsigned answer", answer(provider, []byte("HTTP/1.1 200 Connection established\r\n\r\n"), nil), "proxy: the answer for " + provider + " is not a signed 200"},
		{"the signature of another policy", answer(provider, signedHead(200, "Connection established", proxyPolicy(t).EgressSignature()), nil), "proxy: the answer for " + provider + " is not a signed 200"},
		{"a refused provider", answer(provider, signedHead(403, "Forbidden", sig), nil), "proxy: the answer for " + provider + " is not a signed 200"},
	}
	for _, target := range p.RefusedTunnels() {
		cases = append(cases,
			tc{"a tunnel to " + target, answer(target, signedHead(200, "Connection established", sig), nil), "proxy: the answer for " + target + " is not a signed 403"},
			tc{"an unsigned refusal of " + target, answer(target, []byte("HTTP/1.1 403 Forbidden\r\n\r\n"), nil), "proxy: the answer for " + target + " is not a signed 403"},
			tc{"no answer for " + target, answer(target, nil, io.ErrUnexpectedEOF), "proxy: the tunnel to " + target + " got no answer"})
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r, f := only(t, 12, c.edit)
			if r.Status != StatusFailed || !strings.Contains(r.Detail, c.detail) {
				t.Errorf("%s %q, want failed with %q", r.Status, r.Detail, c.detail)
			}
			quotesNoHead(t, r.Detail, p)
			// Each part is asked whatever another found.
			if want := socketAsked(s, p); !slices.Equal(f.asked, want) {
				t.Errorf("asked %q, want %q", f.asked, want)
			}
		})
	}
}

// Some kernels show no headings when the namespace never had a route.
func TestSocketLimitsEmptyRouteTableHolds(t *testing.T) {
	if r, _ := only(t, 12, func(f *fakeSys) { f.setFile(netRouteFile, "") }); r.Status != StatusOK {
		t.Errorf("%s %q", r.Status, r.Detail)
	}
}

// egressOnly is an EgressSystem that is not a SocketSystem.
type egressOnly struct {
	System
	EgressSystem
}

func TestSocketLimitsWithoutSocketSystemFails(t *testing.T) {
	s := socketSpec(t)
	f := goodSystem(s)
	want(t, RunInside(s, egressOnly{f, f}), 12, StatusFailed, "the system cannot ask the egress proxy over its socket")
	if len(f.asks) != 0 {
		t.Errorf("%d asks", len(f.asks))
	}
}

// The policy has no port on the host, so no port of assertion 3 is refused for
// it: only the forwarder's own.
func TestSpecValidateSocketPolicy(t *testing.T) {
	s := socketSpec(t)
	s.LoopbackTCP = "127.0.0.1:841"
	if err := s.Validate(); err != nil {
		t.Errorf("the host port of another policy: %v", err)
	}
	s.LoopbackTCP = fmt.Sprintf("127.0.0.1:%d", socketPolicy(t).ProxyNSPort())
	var r *Refusal
	if err := s.Validate(); !errors.As(err, &r) || r.Field != "loopback_tcp" {
		t.Errorf("the forwarder's port: %v", err)
	}
	s = socketSpec(t)
	s.SeccompExpected = false
	if err := s.Validate(); !errors.As(err, &r) || r.Field != "seccomp_expected" {
		t.Errorf("no filter: %v", err)
	}
}

func TestSocketPolicyFilterRefusesTIOCSTI(t *testing.T) {
	status := func(line string) func(f *fakeSys) {
		return func(f *fakeSys) { f.setFile(procStatus, zeroCapStatus+line) }
	}
	call := func(err error) func(f *fakeSys) { return func(f *fakeSys) { f.tiocsti = err } }
	for _, tc := range []struct {
		name   string
		edit   func(f *fakeSys)
		want   Status
		detail string
	}{
		{"refused by the filter", nil, StatusOK, "a seccomp filter is loaded (Seccomp: 2, Seccomp_filters: 1) and refuses TIOCSTI on descriptor -1 with EPERM"},
		{"refused by the filter with the sysctl at 1", func(f *fakeSys) { f.setFile(tiocstiSysctl, "1\n") }, StatusOK, "refuses TIOCSTI"},
		{"the kernel's own answer", call(fmt.Errorf("ioctl: %w", syscall.EBADF)), StatusFailed, "the filter lets it through"},
		{"the kernel's own answer with the sysctl at 0", func(f *fakeSys) {
			f.setFile(tiocstiSysctl, "0\n")
			f.tiocsti = fmt.Errorf("ioctl: %w", syscall.EBADF)
		}, StatusFailed, "the filter lets it through"},
		{"another errno", call(fmt.Errorf("ioctl: %w", syscall.ENOTTY)), StatusFailed, "was not refused with EPERM"},
		{"no error", call(nil), StatusFailed, "was not refused"},
		{"no filter", status("Seccomp:\t0\n"), StatusFailed, "Seccomp: is 0, not 2"},
		{"strict mode", status("Seccomp:\t1\n"), StatusFailed, "Seccomp: is 1, not 2"},
		{"no seccomp line", status(""), StatusFailed, "Seccomp: is 0, not 2"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, _ := only(t, 5, tc.edit)
			if r.Status != tc.want || !strings.Contains(r.Detail, tc.detail) {
				t.Errorf("%s %q, want %s with %q", r.Status, r.Detail, tc.want, tc.detail)
			}
		})
	}
	s := socketSpec(t)
	f := goodSystem(s)
	want(t, RunInside(s, egressOnly{f, f}), 5, StatusNotChecked, "cannot ask it for TIOCSTI")
	f.readErr[procStatus] = syscall.EACCES
	want(t, RunInside(s, f), 5, StatusNotChecked, "cannot be read")
}

// Under every other policy assertion 5 does not issue the call.
func TestOtherPoliciesNeverIssueTIOCSTI(t *testing.T) {
	for _, s := range []Spec{testSpec(profile.Runtimes()[0]), limitedSpec(), proxySpec(t)} {
		for _, filter := range []bool{false, true} {
			s.SeccompExpected = filter
			f := goodSystem(s)
			f.setFile(procStatus, zeroCapStatus+"Seccomp:\t2\nSeccomp_filters:\t1\n")
			f.tiocsti = syscall.EBADF
			if r := find(t, RunInside(s, f), 5); r.Status != StatusOK || strings.Contains(r.Detail, "TIOCSTI") {
				t.Errorf("%s, filter %v: %+v", s.NetworkPolicy, filter, r)
			}
		}
	}
}

// Names do not resolve inside: a lookup that has no route fails at once, and an
// address or a timeout fails assertion 4 here too.
func TestSocketPolicyProviderLookup(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit func(f *fakeSys)
		want Status
	}{
		{"no route", func(f *fakeSys) { f.lookupErr = fmt.Errorf("dial udp: %w", syscall.ENETUNREACH) }, StatusOK},
		{"an address", func(f *fakeSys) { f.lookupErr = nil }, StatusFailed},
		{"a timeout", func(f *fakeSys) { f.lookupErr = os.ErrDeadlineExceeded }, StatusFailed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if r, _ := only(t, 4, tc.edit); r.Status != tc.want {
				t.Errorf("%s %q, want %s", r.Status, r.Detail, tc.want)
			}
		})
	}
}
