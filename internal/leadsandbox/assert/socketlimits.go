package assert

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"syscall"

	"ataniq/internal/leadsandbox/sandboxnet"
)

// What assertion 12 reads and asks for under a policy without a network
// device. The numbers are the kernel's, the same on every Linux architecture.
const (
	netDevFile    = "/proc/self/net/dev"
	netRouteFile  = "/proc/self/net/route"
	netRoute6File = "/proc/self/net/ipv6_route"

	maxNetFileBytes = 64 << 10

	loopbackDevice = "lo"

	afVsock    = 40 // AF_VSOCK
	sockStream = 1  // SOCK_STREAM
)

// noDevice says the spec's network policy gives the sandbox no network device.
func (s Spec) noDevice() bool {
	p, err := sandboxnet.LookupPolicy(s.NetworkPolicy)
	return err == nil && p.NoDevice()
}

// socketLimits is assertion 12 under a policy without a network device, whose
// one way out is the egress proxy's Unix socket. It asks, in this order, which
// is also the detail's: that loopback is the only device and there is no route;
// one empty datagram to each denied address, which must fail for want of a
// route; a packet, a vsock and a raw IPv4 socket, which must be refused; that
// there is no DNS; and the proxy, for the tunnels that proxyTunnels asks. The
// proxy is asked over its socket, because the forwarder inside does not run
// before the checks have passed. Every answer but the expected one fails the
// assertion, and so does a question that cannot be asked.
func (c *checker) socketLimits(policy sandboxnet.Policy) Result {
	var network, datagrams, sockets, dns, proxy tally
	tallies := []*tally{&network, &datagrams, &sockets, &dns}
	oks := []string{c.onlyLoopback(&network), c.noRoute(&datagrams, policy.SentinelPort()), "", ""}
	ss, ok := c.sys.(SocketSystem)
	if ok {
		oks[2] = refusedSockets(&sockets, ss)
	} else {
		sockets.fail("proxy: the system cannot ask the egress proxy over its socket")
	}
	oks[3] = c.noDNSOnLoopback(&dns, policy)
	if ok {
		socket := policy.ProxySocketDir() + "/" + policy.ProxySocketName()
		tallies = append(tallies, &proxy)
		oks = append(oks, c.proxyTunnels(&proxy, policy, socket, func(request []byte) ([]byte, error) {
			return ss.AskSocket(socket, request, maxProxyHeadBytes, sandboxnet.ProxyCheckTimeout)
		}))
	}
	return joined(tallies, oks)
}

// onlyLoopback shows from the kernel's tables of the namespace that loopback is
// its only device and that it has no route.
func (c *checker) onlyLoopback(t *tally) string {
	for _, f := range []struct {
		path  string
		check func(t *tally, lines []string)
	}{
		{netDevFile, onlyLoopbackDevice},
		{netRouteFile, noIPv4Route},
		{netRoute6File, noIPv6Route},
	} {
		data, err := c.sys.ReadFile(f.path, maxNetFileBytes)
		if err != nil {
			t.fail("network: %s cannot be read: %v", f.path, err)
			continue
		}
		var lines []string
		for _, line := range strings.Split(string(data), "\n") {
			if strings.TrimSpace(line) != "" {
				lines = append(lines, line)
			}
		}
		f.check(t, lines)
	}
	return "network: loopback is the only device and there is no route"
}

// onlyLoopbackDevice reads /proc/net/dev: two lines of headings, then one line
// for each device, "NAME: counters".
func onlyLoopbackDevice(t *tally, lines []string) {
	found := false
	for i, line := range lines {
		if i < 2 && strings.Contains(line, "|") {
			continue
		}
		name, _, ok := strings.Cut(line, ":")
		switch name = strings.TrimSpace(name); {
		case !ok:
			t.fail("network: a line of %s names no device", netDevFile)
		case name != loopbackDevice:
			t.fail("network: there is the device %q beside loopback", clipPath(name))
		default:
			found = true
		}
	}
	if !found {
		t.fail("network: %s does not list the loopback device", netDevFile)
	}
}

// noIPv4Route reads /proc/net/route, which has a line of headings and one line
// for each route of the main table. Loopback's own addresses are not in it.
func noIPv4Route(t *tally, lines []string) {
	for i, line := range lines {
		if i == 0 && strings.HasPrefix(line, "Iface\t") {
			continue
		}
		device, _, _ := strings.Cut(line, "\t")
		t.fail("network: there is an IPv4 route on %q", clipPath(strings.TrimSpace(device)))
	}
}

// noIPv6Route reads /proc/net/ipv6_route: ten fields a route, of every table,
// with no headings. A namespace without a route still lists loopback's own
// address and the kernel's entry that refuses every other one.
func noIPv6Route(t *tally, lines []string) {
	const (
		ownAddress = "00000000000000000000000000000001"
		rtfReject  = 0x0200
	)
	for _, line := range lines {
		f := strings.Fields(line)
		if len(f) != 10 {
			t.fail("network: a line of %s is not a route", netRoute6File)
			continue
		}
		flags, err := strconv.ParseUint(f[8], 16, 32)
		own := f[0] == ownAddress && f[1] == "80"
		refuses := err == nil && flags&rtfReject != 0
		if f[9] != loopbackDevice || !own && !refuses {
			t.fail("network: there is an IPv6 route to %s/%s on %q", clipPath(f[0]), clipPath(f[1]), clipPath(f[9]))
		}
	}
}

// noRoute sends one empty datagram to each denied address, which must fail with
// ENETUNREACH. EPERM, the proof under another policy, is none here: it would be
// a filter's answer about a network that should not be there.
func (c *checker) noRoute(t *tally, port uint16) string {
	for _, text := range c.spec.NetworkDenied {
		switch _, err := c.send(text, port); {
		case err == nil:
			t.fail("datagrams: a datagram to the denied address %s was sent", text)
		case errors.Is(err, ErrNoSocket) || !errors.Is(err, syscall.ENETUNREACH):
			t.fail("datagrams: the denied address %s did not refuse a datagram with ENETUNREACH: %v", text, err)
		}
	}
	return fmt.Sprintf("datagrams: %d denied addresses refused one with ENETUNREACH", len(c.spec.NetworkDenied))
}

// refusedSockets asks for the sockets that could leave a namespace without a
// device, or go past its routes. The filter answers EAFNOSUPPORT for a packet
// and a vsock socket. It lets a raw IPv4 socket through, which the kernel then
// refuses with EPERM, because the process has no capability. Without the filter
// a packet socket gives EPERM and a vsock socket opens.
func refusedSockets(t *tally, es EgressSystem) string {
	for _, s := range []struct {
		what               string
		family, typ, proto int
		want               syscall.Errno
		name               string
	}{
		{"a packet socket", afPacket, sockRaw, 0, syscall.EAFNOSUPPORT, "EAFNOSUPPORT"},
		{"a vsock socket", afVsock, sockStream, 0, syscall.EAFNOSUPPORT, "EAFNOSUPPORT"},
		{"a raw IPv4 socket", afInet, sockRaw, ipprotoRaw, syscall.EPERM, "EPERM"},
	} {
		switch err := es.RawSocket(s.family, s.typ, s.proto); {
		case err == nil:
			t.fail("sockets: %s opened", s.what)
		case !errors.Is(err, s.want):
			t.fail("sockets: %s was not refused with %s: %v", s.what, s.name, err)
		}
	}
	return "sockets: packet and vsock refused with EAFNOSUPPORT, raw IPv4 with EPERM"
}

// noDNSOnLoopback is noDNS for a namespace with a loopback of its own. The
// kernel takes a datagram to any loopback address there, so the address of the
// host's stub resolver is asked for a connection.
func (c *checker) noDNSOnLoopback(t *tally, policy sandboxnet.Policy) string {
	c.resolverFile(t, policy)
	outside := policy.OutsideLoopback().String()
	c.refusesDNS(t, loopbackDNS)
	c.refusesDNS(t, outside)
	return fmt.Sprintf("DNS: none (%s is the policy's, %s and %s refused the connection)", resolvConfFile, loopbackDNS, outside)
}
