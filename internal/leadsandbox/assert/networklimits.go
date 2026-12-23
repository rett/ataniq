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

// 12. The network limits of the spec's policy hold. For the policy open there
// is none, and the check asks nothing: it sends no datagram, reads no file and
// makes no socket. For any other policy it asks the datagrams and then vsock,
// the second whatever the first found. Each part has its own place in the
// detail, so that many findings of the datagrams never hide the one of vsock,
// which comes first because a long detail is cut at its end.
func (c *checker) networkLimits() Result {
	policy, err := sandboxnet.LookupPolicy(c.spec.NetworkPolicy)
	switch {
	case err != nil:
		// Validate refuses such a spec before any check runs.
		return result(12, StatusNotChecked, "%v", err)
	case policy.Name() == sandboxnet.PolicyOpen:
		return result(12, StatusOK, "the network policy is %s: no limit asked for", policy.Name())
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
	refused, ipv6 := 0, ""
	for _, text := range c.spec.NetworkDenied {
		addr, err := c.send(text, port)
		if err == nil {
			t.fail("a datagram to the denied address %s was sent", text)
			continue
		}
		proof := deniedIPv4
		if addr.Is6() {
			proof = deniedIPv6
		}
		how, proves := proof(err)
		if !proves {
			t.skip("denied address %s: no proof of the limit: %v", text, err)
			continue
		}
		refused++
		if addr.Is6() {
			ipv6 = how
		}
	}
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
