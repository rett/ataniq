package launcher

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"slices"

	"ataniq/internal/launcher/brokerwire"
	"ataniq/internal/leadsandbox/sandboxnet"
	"ataniq/internal/leadunit"
)

// The network limit of a workload (see "The network limit" in the package
// documentation): the lists its unit is started with.

// networkPolicy is the network policy of every workload the launcher starts.
// Nothing in a request, a file or the configuration names another one.
const networkPolicy = sandboxnet.PolicyDropLocal

// maxHostAddrs is the most addresses of the host a workload's deny list gets
// after the policy's own prefixes.
const maxHostAddrs = 64

// hostLoopback is never denied: the lead's own test servers listen there, and
// pasta reaches the host's stub resolver there. The policy does not deny it.
var hostLoopback = netip.MustParsePrefix("127.0.0.0/8")

// ReadHostAddrs reads the addresses of the host's interfaces. It is the
// production [Config.HostAddrs].
func ReadHostAddrs() ([]netip.Addr, error) {
	list, err := net.InterfaceAddrs()
	if err != nil {
		return nil, fmt.Errorf("launcher: the host's addresses: %w", err)
	}
	return interfaceAddrs(list)
}

// interfaceAddrs is the addresses of a list of interface addresses; one entry
// it cannot read is an error, never left out.
func interfaceAddrs(list []net.Addr) ([]netip.Addr, error) {
	out := make([]netip.Addr, 0, len(list))
	for _, a := range list {
		n, ok := a.(*net.IPNet)
		if !ok || n == nil {
			return nil, errors.New("launcher: an interface address is not an address with a mask")
		}
		ip, ok := netip.AddrFromSlice(n.IP)
		if !ok {
			return nil, errors.New("launcher: an interface address does not parse")
		}
		out = append(out, ip)
	}
	return out, nil
}

// workloadNetwork is the network limit of a workload that starts on a host with
// these addresses, and how many of them it adds: the policy's deny lists as they
// are, then each IPv4 address of the host as one /32, sorted and without
// repeats, and the policy's allow list. An address of the loopback network and
// one the policy denies already are not added. An IPv6 address is not either:
// the policy denies all of IPv6. An error says which rule failed.
//
// The addresses are those of the moment. One the host gets after the start is
// not denied to a workload that already runs.
func workloadNetwork(host []netip.Addr) (*leadunit.Network, int, error) {
	policy, err := sandboxnet.LookupPolicy(networkPolicy)
	if err != nil {
		return nil, 0, errors.New("the network policy is not known")
	}
	if len(host) == 0 {
		return nil, 0, errors.New("the host names no address")
	}
	deny := append(policy.DenyIPv4(), policy.DenyIPv6()...)
	var own []netip.Prefix
	for _, a := range host {
		if !a.IsValid() {
			return nil, 0, errors.New("an address of the host does not parse")
		}
		a = a.Unmap()
		if !a.Is4() || hostLoopback.Contains(a) || slices.ContainsFunc(deny, func(p netip.Prefix) bool { return p.Contains(a) }) {
			continue
		}
		own = append(own, netip.PrefixFrom(a, a.BitLen()))
	}
	slices.SortFunc(own, netip.Prefix.Compare)
	own = slices.Compact(own)
	if len(own) > maxHostAddrs {
		return nil, 0, fmt.Errorf("the host has more than %d addresses to deny", maxHostAddrs)
	}
	return &leadunit.Network{Deny: append(deny, own...), Allow: policy.Allow()}, len(own), nil
}

// hostNetwork reads the host's addresses, once, and returns the network limit
// of the workload about to start, with the number of addresses added. Any
// failure is unavailable: nothing was sent, and the same launch can start its
// workload once the addresses can be read.
func (rc *reqCtx) hostNetwork() (*leadunit.Network, int, *Refusal) {
	unread := refuse(brokerwire.CodeUnavailable, "the host's addresses cannot be read")
	if rc.cfg.HostAddrs == nil {
		return nil, 0, unread
	}
	host, err := rc.cfg.HostAddrs()
	if err != nil {
		return nil, 0, unread
	}
	n, added, err := workloadNetwork(host)
	if err != nil {
		return nil, 0, refuse(brokerwire.CodeUnavailable, "%s", err)
	}
	return n, added, nil
}
