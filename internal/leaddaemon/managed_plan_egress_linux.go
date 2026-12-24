package leaddaemon

import (
	"errors"
	"net"
	"time"

	"golang.org/x/sys/unix"

	"ataniq/internal/leadsandbox/sandboxnet"
)

// The egress step of a start request (planRequestEgress) and its real check
// of the host's egress proxy. Only the request runs it, as its last check
// before the card is raised. The file path and the address come only from the
// network policy and the kernel interface, never from the inputs file.

// The ports of the egress step. Only tests replace them.
var (
	// planEgressNetwork is the network policy of managed starts.
	planEgressNetwork = func() (planNetwork, error) {
		n, err := sandboxnet.LookupPolicy(sandboxnet.ManagedPolicy)
		if err != nil {
			return nil, err
		}
		return n, nil
	}
	// planEgressCheck asks the policy's proxy; an error refuses the start.
	planEgressCheck = checkEgressProxy
	// planEgressTimeout is one deadline for the dial and the read together,
	// so that one check takes at most this long in all.
	planEgressTimeout = 2 * time.Second
	// planReadPortFloor reads the host's unprivileged port floor.
	planReadPortFloor = readPortFloor
)

// portFloorFile is the kernel's unprivileged port floor: a kernel interface,
// not a path of the layout.
const portFloorFile = "/proc/sys/net/ipv4/ip_unprivileged_port_start"

// egressRefusal is an error of the egress check that carries the log code
// of its refusal.
type egressRefusal string

func (r egressRefusal) Error() string {
	return "leaddaemon: the egress check refuses the start: " + string(r)
}

// egressRefusalCode is the code an error of the egress check carries, or
// egress-unanswered for an error that carries none.
func egressRefusalCode(err error) string {
	var r egressRefusal
	if errors.As(err, &r) && r != "" {
		return string(r)
	}
	return planEgressUnanswered
}

// checkEgressProxy is the real check of the egress proxy of n, in this
// order: the host's unprivileged port floor is above the proxy's host port
// (read before any dial); then, under one deadline of planEgressTimeout taken
// before the dial, a TCP dial of the proxy's host address, the request for a
// tunnel to the policy's refusal probe at port 443, and the head of the
// answer, which has to be a 403 signed for the policy, the rule the probe
// inside the sandbox uses too. A floor that cannot be read or is too low is
// egress-port-floor; every other failure is egress-unanswered.
func checkEgressProxy(n planNetwork) error {
	floor, err := planReadPortFloor()
	if err != nil || sandboxnet.CheckPortFloor(floor, n.ProxyHostPort()) != nil {
		return egressRefusal(planEgressPortFloor)
	}
	deadline := time.Now().Add(planEgressTimeout)
	addr := n.ProxyHostAddr()
	if !addr.IsValid() {
		return egressRefusal(planEgressUnanswered)
	}
	d := net.Dialer{Deadline: deadline}
	conn, err := d.Dial("tcp", addr.String())
	if err != nil {
		return egressRefusal(planEgressUnanswered)
	}
	defer conn.Close()
	if conn.SetDeadline(deadline) != nil {
		return egressRefusal(planEgressUnanswered)
	}
	if _, err := conn.Write(sandboxnet.ProxyRequest(n.RefusalProbe() + ":443")); err != nil {
		return egressRefusal(planEgressUnanswered)
	}
	head, err := sandboxnet.ReadProxyHead(conn, 1024)
	if err != nil || sandboxnet.CheckSignedAnswer(head, 403, n.EgressSignature()) != nil {
		return egressRefusal(planEgressUnanswered)
	}
	return nil
}

// readPortFloor reads the kernel's unprivileged port floor, at most 16
// bytes, through no link anywhere on its path.
func readPortFloor() ([]byte, error) {
	fd, err := unix.Openat2(unix.AT_FDCWD, portFloorFile, &unix.OpenHow{
		Flags:   unix.O_RDONLY | unix.O_NOFOLLOW | unix.O_CLOEXEC,
		Resolve: unix.RESOLVE_NO_SYMLINKS,
	})
	if err != nil {
		return nil, errors.New("leaddaemon: the unprivileged port floor cannot be opened")
	}
	defer unix.Close(fd)
	buf := make([]byte, 16)
	n := 0
	for n < len(buf) {
		m, err := unix.Read(fd, buf[n:])
		if err == unix.EINTR {
			continue
		}
		if err != nil {
			return nil, errors.New("leaddaemon: the unprivileged port floor cannot be read")
		}
		if m == 0 {
			break
		}
		n += m
	}
	return buf[:n], nil
}
