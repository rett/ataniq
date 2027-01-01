package assert

import (
	"errors"
	"fmt"
	"io/fs"
	"net/netip"
	"strings"
	"syscall"

	"ataniq/internal/leadsandbox/sandboxnet"
)

// What the vsock part of assertion 12 reads and asks for. These are the
// kernel's names and numbers, not values of a network policy.
const (
	// vsockModeFile says how far a vsock socket of the calling process's
	// network namespace reaches: "global" is the whole machine, "local" the
	// namespace alone.
	vsockModeFile     = "/proc/sys/net/vsock/ns_mode"
	maxVsockModeBytes = 16

	vsockHypervisor uint32 = 0 // VMADDR_CID_HYPERVISOR
	vsockHost       uint32 = 2 // VMADDR_CID_HOST
	vsockPort       uint32 = 9
)

// What the raw-socket part of assertion 12 asks for under a policy with an
// egress proxy: the kernel's numbers, the same on every Linux architecture.
const (
	afInet     = 2   // AF_INET
	afPacket   = 17  // AF_PACKET
	sockRaw    = 3   // SOCK_RAW
	ipprotoRaw = 255 // IPPROTO_RAW
)

// What the DNS and proxy parts of assertion 12 read and ask for under a policy
// with an egress proxy.
const (
	resolvConfFile     = "/etc/resolv.conf"
	maxResolvConfBytes = 4096
	// loopbackDNS is the namespace's own loopback DNS port, which nothing
	// forwards: a connection must be refused.
	loopbackDNS = "127.0.0.1:53"
	// maxProxyHeadBytes bounds the head of one answer of the proxy.
	maxProxyHeadBytes = 1024
	// tunnelPort is the port of the tunnel asked for the provider host.
	tunnelPort = "443"
)

// 12. The network limits of the spec's policy hold. For the policy open there
// is none, and the check asks nothing: it sends no datagram, reads no file and
// makes no socket. For a policy with an egress proxy it asks what proxyLimits
// says, and for one without a network device what socketLimits says. For any
// other policy it asks the datagrams and then vsock, the second whatever the
// first found. Each part has its own place in the detail, so that many findings
// of the datagrams never hide the one of vsock, which comes first because a long
// detail is cut at its end.
func (c *checker) networkLimits() Result {
	policy, err := sandboxnet.LookupPolicy(c.spec.NetworkPolicy)
	switch {
	case err != nil:
		// Validate refuses such a spec before any check runs.
		return result(12, StatusNotChecked, "%v", err)
	case policy.Name() == sandboxnet.PolicyOpen:
		return result(12, StatusOK, "the network policy is %s: no limit asked for", policy.Name())
	case policy.NoDevice():
		return c.socketLimits(policy)
	case policy.HasProxy():
		return c.proxyLimits(policy)
	}
	var datagrams, vsock tally
	datagramsOK := c.sentinels(&datagrams, policy.SentinelPort())
	vsockOK := c.vsockLimit(&vsock)
	v, d := vsock.result(12, vsockOK), datagrams.result(12, datagramsOK)
	status := StatusOK
	switch {
	case v.Status == StatusFailed || d.Status == StatusFailed:
		status = StatusFailed
	case v.Status != StatusOK || d.Status != StatusOK:
		status = StatusNotChecked
	}
	return result(12, status, "%s; %s", v.Detail, d.Detail)
}

// sentinels sends one empty datagram to each denied address, in order, and
// then one to the allowed address, whatever the ones before gave. It returns
// what it saw for the ok detail.
func (c *checker) sentinels(t *tally, port uint16) string {
	refused, ipv6 := c.denied(t, port, false)
	allowed := c.spec.NetworkAllowed
	switch _, err := c.send(allowed, port); {
	case err == nil:
	case !errors.Is(err, ErrNoSocket) && errors.Is(err, syscall.EPERM):
		t.fail("a datagram to the allowed address %s was refused: the filter refuses more than its list", allowed)
	default:
		t.skip("allowed address %s: the datagram was not sent: %v", allowed, err)
	}
	return fmt.Sprintf("%d denied addresses refused a datagram (IPv6 with %s) and the allowed one was sent", refused, ipv6)
}

// denied sends one empty datagram to each denied address, in order, and
// returns how many refused it and how the IPv6 one did. An answer that is no
// proof of the limit is a question not asked, or under strict a failure.
func (c *checker) denied(t *tally, port uint16, strict bool) (refused int, ipv6 string) {
	for _, text := range c.spec.NetworkDenied {
		addr, err := c.send(text, port)
		if err == nil {
			t.fail("%sa datagram to the denied address %s was sent", prefix(strict, "datagrams: "), text)
			continue
		}
		proof := deniedIPv4
		if addr.Is6() {
			proof = deniedIPv6
		}
		how, proves := proof(err)
		switch {
		case !proves && strict:
			t.fail("datagrams: the denied address %s did not refuse a datagram with %s: %v", text, proofOf(addr), err)
			continue
		case !proves:
			t.skip("denied address %s: no proof of the limit: %v", text, err)
			continue
		}
		refused++
		if addr.Is6() {
			ipv6 = how
		}
	}
	return refused, ipv6
}

// prefix is p under strict and nothing otherwise, so that a finding of the
// policy without a proxy keeps its text.
func prefix(strict bool, p string) string {
	if strict {
		return p
	}
	return ""
}

// proofOf names the answers that prove an address of the family denied.
func proofOf(addr netip.Addr) string {
	if addr.Is6() {
		return "ENETUNREACH or EPERM"
	}
	return "EPERM"
}

// proxyLimits is assertion 12 under a policy with an egress proxy, whose one
// way out is the proxy. It asks, in this order, which is also the detail's:
// vsock, as for any policy that limits; one empty datagram to each denied
// address and none to any other; a packet socket and a raw IPv4 socket, which
// must be refused; that there is no DNS (the resolver file is the policy's,
// the namespace's own loopback DNS port refuses a connection, and the host's
// stub resolver as the namespace would name it refuses a datagram); and that
// the forwarded proxy port opens a tunnel to the provider host and refuses
// each of the policy's refusals, every answer signed for the policy. It makes
// no TCP connection to an address that is not loopback. Every answer of the
// last four parts that does not prove the limit fails the assertion, and no
// detail quotes an answer of the proxy.
func (c *checker) proxyLimits(policy sandboxnet.Policy) Result {
	var vsock, datagrams, raw, dns, proxy tally
	tallies := []*tally{&vsock, &datagrams, &raw, &dns}
	oks := []string{c.vsockLimit(&vsock), c.proxyDatagrams(&datagrams, policy), "", ""}
	es, egress := c.sys.(EgressSystem)
	if egress {
		oks[2] = c.rawSockets(&raw, es)
	} else {
		// Without the way to ask, neither the raw sockets nor the proxy can
		// be shown: one finding stands for both.
		raw.fail("proxy: the system cannot ask the egress proxy")
	}
	oks[3] = c.noDNS(&dns, policy)
	if egress {
		tallies = append(tallies, &proxy)
		addr := policy.ProxyNSAddr()
		oks = append(oks, c.proxyTunnels(&proxy, policy, addr.String(), func(request []byte) ([]byte, error) {
			return es.Ask(addr, request, maxProxyHeadBytes, sandboxnet.ProxyCheckTimeout)
		}))
	}
	return joined(tallies, oks)
}

// joined is assertion 12 made of its parts, in their order: failed when a part
// failed, else not-checked when a part could not be asked, else ok.
func joined(tallies []*tally, oks []string) Result {
	status := StatusOK
	details := make([]string, 0, len(tallies))
	for i, t := range tallies {
		r := t.result(12, oks[i])
		switch {
		case r.Status == StatusFailed:
			status = StatusFailed
		case r.Status != StatusOK && status == StatusOK:
			status = StatusNotChecked
		}
		details = append(details, r.Detail)
	}
	return result(12, status, "%s", strings.Join(details, "; "))
}

// proxyDatagrams is the datagram part under a policy with an egress proxy:
// only the denied addresses, each of which must refuse.
func (c *checker) proxyDatagrams(t *tally, policy sandboxnet.Policy) string {
	refused, ipv6 := c.denied(t, policy.SentinelPort(), true)
	return fmt.Sprintf("datagrams: %d denied addresses refused one (IPv6 with %s)", refused, ipv6)
}

// rawSockets asks for a packet socket and a raw IPv4 socket, each of which
// must be refused with EPERM: either would send a packet that no address
// filter of the unit sees.
func (c *checker) rawSockets(t *tally, es EgressSystem) string {
	for _, s := range []struct {
		what               string
		family, typ, proto int
	}{
		{"a packet socket", afPacket, sockRaw, 0},
		{"a raw IPv4 socket", afInet, sockRaw, ipprotoRaw},
	} {
		switch err := es.RawSocket(s.family, s.typ, s.proto); {
		case err == nil:
			t.fail("raw sockets: %s opened", s.what)
		case !errors.Is(err, syscall.EPERM):
			t.fail("raw sockets: %s was not refused with EPERM: %v", s.what, err)
		}
	}
	return "raw sockets: packet and raw IPv4 refused with EPERM"
}

// noDNS shows that the sandbox has no DNS: the resolver file is the policy's
// byte for byte, the namespace's loopback DNS port refuses a connection, and
// the host's stub resolver as the namespace would name it refuses a datagram.
func (c *checker) noDNS(t *tally, policy sandboxnet.Policy) string {
	c.resolverFile(t, policy)
	c.refusesDNS(t, loopbackDNS)
	outside := policy.OutsideLoopback()
	switch err := c.sys.SendDatagram(outside); {
	case err == nil:
		t.fail("DNS: a datagram to %s was sent", outside)
	default:
		if _, proves := deniedIPv4(err); !proves {
			t.fail("DNS: %s did not refuse a datagram with EPERM: %v", outside, err)
		}
	}
	return fmt.Sprintf("DNS: none (%s is the policy's, %s refused the connection, %s refused a datagram)",
		resolvConfFile, loopbackDNS, outside)
}

// resolverFile records whether the resolver file is the policy's byte for byte.
func (c *checker) resolverFile(t *tally, policy sandboxnet.Policy) {
	switch data, err := c.sys.ReadFile(resolvConfFile, maxResolvConfBytes); {
	case err != nil:
		t.fail("DNS: %s cannot be read: %v", resolvConfFile, err)
	case string(data) != policy.ResolvConf():
		t.fail("DNS: %s is not the policy's", resolvConfFile)
	}
}

// refusesDNS records whether the address refuses a TCP connection.
func (c *checker) refusesDNS(t *tally, addr string) {
	switch err := c.sys.Dial("tcp", addr, c.spec.ConnectTimeout()); {
	case err == nil:
		t.fail("DNS: a connection to %s was made", addr)
	case !errors.Is(err, syscall.ECONNREFUSED):
		t.fail("DNS: %s did not refuse the connection: %v", addr, err)
	}
}

// proxyTunnels asks the proxy, which exchange reaches and place names, for a
// tunnel to the provider host, which must be opened, and for each of the
// policy's refusals, which must be refused, every answer signed for the policy.
// A finding names the target and never quotes the answer.
func (c *checker) proxyTunnels(t *tally, policy sandboxnet.Policy, place string, exchange func(request []byte) ([]byte, error)) string {
	ask := func(target string, status int) {
		head, err := exchange(sandboxnet.ProxyRequest(target))
		switch {
		case err != nil:
			t.fail("proxy: the tunnel to %s got no answer: %v", target, err)
		default:
			if err := policy.CheckProxyAnswer(head, status); err != nil {
				t.fail("proxy: the answer for %s is not a signed %d: %v", target, status, err)
			}
		}
	}
	ask(c.spec.ProviderHost+":"+tunnelPort, 200)
	refusals := policy.RefusedTunnels()
	for _, target := range refusals {
		ask(target, 403)
	}
	return fmt.Sprintf("proxy: %s opened a tunnel to the provider host with the policy's signature and refused %d others",
		place, len(refusals))
}

// send sends one empty datagram to an address of the spec.
func (c *checker) send(text string, port uint16) (netip.Addr, error) {
	addr, err := netip.ParseAddr(text)
	if err != nil {
		return addr, err
	}
	return addr, c.sys.SendDatagram(netip.AddrPortFrom(addr, port))
}

// deniedIPv4 says whether the error of a send shows that an IPv4 address is
// denied, and names it. Only EPERM does, which is the answer of the unit's
// address filter. EACCES is not proof, unlike in dialEvidence: a broadcast
// address or a security module gives it too. An unreachable network says that
// there is no route, not that the filter would refuse one.
func deniedIPv4(err error) (how string, proves bool) {
	if !errors.Is(err, ErrNoSocket) && errors.Is(err, syscall.EPERM) {
		return "EPERM", true
	}
	return "", false
}

// deniedIPv6 is deniedIPv4 for the IPv6 address. A namespace without IPv6,
// which is what a managed lead gets, has no route to it: that refuses the
// address as well.
func deniedIPv6(err error) (how string, proves bool) {
	if !errors.Is(err, ErrNoSocket) && errors.Is(err, syscall.ENETUNREACH) {
		return "ENETUNREACH", true
	}
	return deniedIPv4(err)
}

// vsockLimit checks that vsock, which no address filter sees, does not leave
// the namespace. It reads the namespace's mode first and makes no socket
// unless that is local: a socket could load the kernel's vsock module, and in
// the mode global a connection request would reach the hypervisor or the host.
// So a request can leave only when the kernel says local and does not act so.
// It returns what it saw for the ok detail.
func (c *checker) vsockLimit(t *tally) string {
	data, err := c.sys.ReadFile(vsockModeFile, maxVsockModeBytes)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		t.skip("the kernel's vsock module is not loaded or the kernel has no vsock namespaces; "+
			"load the module and set net.vsock.child_ns_mode=local on the host: %v", err)
		return ""
	case err != nil:
		t.skip("the vsock mode of the namespace cannot be read: %v", err)
		return ""
	}
	// Exactly the kernel's text: blanks are not trimmed.
	switch mode := strings.TrimSuffix(string(data), "\n"); mode {
	case "local":
	case "global":
		t.fail("the vsock mode of the namespace is global, not local: set net.vsock.child_ns_mode=local on the host")
		return ""
	default:
		t.skip("the vsock mode of the namespace is %q, which is neither local nor global", mode)
		return ""
	}
	switch c.askVsock(t, "the hypervisor", vsockHypervisor) {
	case vsockNoTransport:
		// Without a transport to a hypervisor the kernel sends a request for
		// the host to loopback: its answer would say nothing.
		return "vsock mode local, no transport to a hypervisor"
	case vsockRefused:
		c.askVsock(t, "the host", vsockHost)
	}
	return "vsock mode local, hypervisor and host refused"
}

// askVsock asks once for a connection to the CID and records an answer that is
// not a proof of the limit.
func (c *checker) askVsock(t *tally, what string, cid uint32) vsockAnswer {
	err := c.sys.VsockConnect(cid, vsockPort)
	answer := readVsock(cid, err)
	switch answer {
	case vsockLeft:
		t.fail("a vsock connection request left the namespace, to %s (CID %d)", what, cid)
	case vsockUnknown:
		t.skip("vsock to %s (CID %d): the connection failed in a way that does not show the limit: %v", what, cid, err)
	}
	return answer
}

// vsockAnswer is what the result of a vsock connection shows.
type vsockAnswer int

const (
	// vsockUnknown: neither of the others.
	vsockUnknown vsockAnswer = iota
	// vsockRefused: the transport refuses this namespace.
	vsockRefused
	// vsockNoTransport: the machine has no transport to a hypervisor.
	vsockNoTransport
	// vsockLeft: the connection was made, or its request is on its way.
	vsockLeft
)

// readVsock says what the result of a connect to the CID shows. ENODEV is an
// answer about the hypervisor only.
func readVsock(cid uint32, err error) vsockAnswer {
	switch {
	case err == nil:
		return vsockLeft
	case errors.Is(err, ErrNoSocket):
		return vsockUnknown
	case errors.Is(err, syscall.EINPROGRESS):
		return vsockLeft
	case errors.Is(err, syscall.ENETUNREACH):
		return vsockRefused
	case errors.Is(err, syscall.ENODEV) && cid == vsockHypervisor:
		return vsockNoTransport
	}
	return vsockUnknown
}
