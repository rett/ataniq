package agentegress

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"slices"
	"strings"
	"syscall"
	"time"
)

// ErrNotPublic refuses an address that is not public, is the host's own or is
// in one of the host's own networks.
var ErrNotPublic = errors.New("agentegress: the address is not a public one")

// nonPublic are the special-purpose ranges of IANA's registries. It holds the
// same ranges as the render broker's transport, whose list is not exported
// and whose package brings the broker's records with it; a test keeps the two
// equal. Of the IPv6 forms that carry an IPv4 address only the IPv4-mapped
// one is judged by the address inside; the others are refused.
var nonPublic = func() []netip.Prefix {
	var out []netip.Prefix
	for _, s := range []string{
		"0.0.0.0/8",       // this network
		"10.0.0.0/8",      // private
		"100.64.0.0/10",   // carrier NAT
		"127.0.0.0/8",     // loopback
		"169.254.0.0/16",  // link-local
		"172.16.0.0/12",   // private
		"192.0.0.0/24",    // IETF protocol assignments
		"192.0.2.0/24",    // documentation
		"192.88.99.0/24",  // 6to4 relay anycast
		"192.168.0.0/16",  // private
		"198.18.0.0/15",   // benchmarking
		"198.51.100.0/24", // documentation
		"203.0.113.0/24",  // documentation
		"224.0.0.0/4",     // multicast
		"240.0.0.0/4",     // reserved, and the limited broadcast
		"::/128",          // unspecified
		"::1/128",         // loopback
		"::/96",           // IPv4-compatible
		"::ffff:0:0/96",   // IPv4-mapped, never reached after Unmap
		"::ffff:0:0:0/96", // IPv4-translated
		"64:ff9b::/96",    // NAT64
		"64:ff9b:1::/48",  // local-use NAT64
		"100::/64",        // discard-only
		"2001::/23",       // IETF protocol assignments, Teredo included
		"2001:db8::/32",   // documentation
		"2002::/16",       // 6to4
		"3fff::/20",       // documentation
		"5f00::/16",       // segment routing
		"fc00::/7",        // unique local
		"fe80::/10",       // link-local
		"fec0::/10",       // site-local
		"ff00::/8",        // multicast
	} {
		out = append(out, netip.MustParsePrefix(s))
	}
	return out
}()

// azureHost is where Azure serves its platform to a virtual machine. It lies in
// a public range, so no registry of special ranges has it.
var azureHost = netip.MustParseAddr("168.63.129.16")

// public tells whether a is a global unicast address outside every
// special-purpose range and no cloud's metadata address.
func public(a netip.Addr) bool {
	a = a.Unmap()
	if !a.IsGlobalUnicast() || a.Zone() != "" || a == azureHost {
		return false
	}
	return !slices.ContainsFunc(nonPublic, func(p netip.Prefix) bool { return p.Contains(a) })
}

// Dialer connects to a host name through the host's ordinary resolver, and
// only when every address of the name is public and none is the host's own or
// in one of its networks.
// It keeps no list of names: that is the proxy's part.
type Dialer struct {
	// Tests replace these.
	lookup  func(ctx context.Context, name string) ([]netip.Addr, error)
	own     func() ([]netip.Prefix, error)
	connect func(ctx context.Context, network, address string) (net.Conn, error)
}

// NewDialer makes a Dialer. It makes no network call.
func NewDialer() *Dialer {
	d := &Dialer{own: ownAddresses}
	d.lookup = func(ctx context.Context, name string) ([]netip.Addr, error) {
		return net.DefaultResolver.LookupNetIP(ctx, "ip", name)
	}
	d.connect = (&net.Dialer{Control: d.control}).DialContext
	return d
}

// minAttempt is the least time one address gets before the next is tried.
const minAttempt = 2 * time.Second

// DialContext connects to address, a host name and port, on network tcp. It
// resolves the name once, refuses the whole name when one of its addresses is
// refused, and connects to the addresses it checked, one after the other.
func (d *Dialer) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	if network != "tcp" {
		return nil, fmt.Errorf("agentegress: the network %q is not tcp", network)
	}
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, fmt.Errorf("agentegress: %w", err)
	}
	if host == "" {
		return nil, errors.New("agentegress: no host name")
	}
	// The last dot keeps the resolver from trying the host's search domains.
	addrs, err := d.lookup(ctx, strings.TrimSuffix(host, ".")+".")
	if err != nil {
		return nil, fmt.Errorf("agentegress: resolving %s: %w", host, err)
	}
	if len(addrs) == 0 {
		return nil, fmt.Errorf("agentegress: %s has no address", host)
	}
	for _, a := range addrs {
		if err := d.check(a); err != nil {
			return nil, err
		}
	}
	var failed error
	for i, a := range addrs {
		c, err := d.attempt(ctx, len(addrs)-i, net.JoinHostPort(a.Unmap().String(), port))
		if err == nil {
			return c, nil
		}
		failed = errors.Join(failed, err)
		if ctx.Err() != nil {
			break
		}
	}
	return nil, failed
}

// attempt connects to one address within its share of the time left, so that
// a silent address does not use up the time of the left-1 after it.
func (d *Dialer) attempt(ctx context.Context, left int, address string) (net.Conn, error) {
	if end, ok := ctx.Deadline(); ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, max(time.Until(end)/time.Duration(left), minAttempt))
		defer cancel()
	}
	return d.connect(ctx, "tcp", address)
}

// homeBits is the length of the IPv6 network that counts as the host's own
// around a public address of it. A home gets up to a /48 and may use several
// /64 in it, and a DHCPv6 address often has the mask /128, so the mask alone
// does not show the neighbours.
const homeBits = 48

// ownNetwork is the network that is refused for p, an address of the host with
// its mask. A mask of zero bits counts as the address alone, since it would
// refuse everything.
func ownNetwork(p netip.Prefix) netip.Prefix {
	a, bits := p.Addr(), p.Bits()
	if bits == 0 {
		bits = a.BitLen()
	}
	if a.Is6() && public(a) {
		bits = min(bits, homeBits)
	}
	return netip.PrefixFrom(a, bits)
}

// check refuses an address that is not public, one of the host's own
// interfaces and one in their networks, and every address when those cannot
// be read.
func (d *Dialer) check(a netip.Addr) error {
	if !public(a) {
		return fmt.Errorf("%w: %s", ErrNotPublic, a)
	}
	own, err := d.own()
	if err != nil {
		return fmt.Errorf("%w: the host's own addresses cannot be read: %v", ErrNotPublic, err)
	}
	ip := a.Unmap()
	if slices.ContainsFunc(own, func(p netip.Prefix) bool { return p.Addr() == ip }) {
		return fmt.Errorf("%w: %s is the host's own", ErrNotPublic, a)
	}
	if slices.ContainsFunc(own, func(p netip.Prefix) bool { return ownNetwork(p).Contains(ip) }) {
		return fmt.Errorf("%w: %s is in the host's own network", ErrNotPublic, a)
	}
	return nil
}

// control repeats the check on the very address the socket is about to
// connect to.
func (d *Dialer) control(network, address string, _ syscall.RawConn) error {
	if network != "tcp4" && network != "tcp6" {
		return fmt.Errorf("%w: the network is %s", ErrNotPublic, network)
	}
	ap, err := netip.ParseAddrPort(address)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrNotPublic, err)
	}
	return d.check(ap.Addr())
}

// ownAddresses are the addresses of the host's interfaces with their masks.
func ownAddresses() ([]netip.Prefix, error) {
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return nil, err
	}
	return prefixes(addrs)
}

// prefixes fails on an address or mask that it cannot read, since leaving it
// out would open that network.
func prefixes(addrs []net.Addr) ([]netip.Prefix, error) {
	var out []netip.Prefix
	for _, a := range addrs {
		n, ok := a.(*net.IPNet)
		if !ok {
			return nil, fmt.Errorf("%v is not an address with a mask", a)
		}
		ip, _ := netip.AddrFromSlice(n.IP)
		ip = ip.Unmap()
		ones, bits := n.Mask.Size()
		if bits == 0 || bits != ip.BitLen() {
			return nil, fmt.Errorf("the address %v has the mask %v", n.IP, n.Mask)
		}
		out = append(out, netip.PrefixFrom(ip, ones))
	}
	return out, nil
}
