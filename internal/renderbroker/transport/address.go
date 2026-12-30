package transport

import (
	"fmt"
	"net"
	"net/netip"
	"slices"
	"syscall"
)

// The dial-time destination check: the process opens no local IP address.
// A destination must be global unicast, outside every special-purpose range
// (IANA's IPv4 and IPv6 special-purpose address registries), and no address
// of this host's own interfaces, read at each dial.

// nonGlobal are the special-purpose ranges a provider address is never in.
// An IPv4-mapped IPv6 address is checked as its IPv4 address. Every other
// IPv6 form that carries an IPv4 address (IPv4-compatible, SIIT
// IPv4-translated, NAT64, 6to4, Teredo) is refused whatever it carries: no
// provider is reached through one, and a private address may hide inside.
var nonGlobal = func() []netip.Prefix {
	var out []netip.Prefix
	for _, s := range []string{
		// IPv4.
		"0.0.0.0/8",       // this network
		"10.0.0.0/8",      // private
		"100.64.0.0/10",   // shared address space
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
		// IPv6.
		"::/128",          // unspecified
		"::1/128",         // loopback
		"::/96",           // IPv4-compatible, deprecated
		"::ffff:0:0/96",   // IPv4-mapped, never reached after Unmap
		"::ffff:0:0:0/96", // SIIT IPv4-translated
		"64:ff9b::/96",    // IPv4/IPv6 translation
		"64:ff9b:1::/48",  // local-use IPv4/IPv6 translation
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

// globalUnicast tells whether a is a global unicast address outside every
// special-purpose range.
func globalUnicast(a netip.Addr) bool {
	a = a.Unmap()
	if !a.IsValid() || a.Zone() != "" || !a.IsGlobalUnicast() || a.IsPrivate() {
		return false
	}
	for _, p := range nonGlobal {
		if p.Contains(a) {
			return false
		}
	}
	return true
}

// AddressFamilies are the socket address families the transport opens, in
// the words of a systemd unit's RestrictAddressFamilies=: AF_UNIX for the
// resolver's Varlink socket (resolve.go), AF_INET and AF_INET6 for the
// provider connections (dial), and AF_NETLINK for the host's own addresses
// (interfaceAddrs reads them through a netlink route socket at each dial).
// The render broker's unit allows exactly these; without AF_NETLINK the
// own-address read fails and destination refuses every address.
const AddressFamilies = "AF_UNIX AF_INET AF_INET6 AF_NETLINK"

// interfaceAddrs answers the addresses of this host's own interfaces. It
// opens an AF_NETLINK socket (AddressFamilies).
func interfaceAddrs() ([]netip.Addr, error) {
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return nil, err
	}
	out := make([]netip.Addr, 0, len(addrs))
	for _, a := range addrs {
		var ip net.IP
		switch v := a.(type) {
		case *net.IPNet:
			ip = v.IP
		case *net.IPAddr:
			ip = v.IP
		default:
			continue
		}
		if addr, ok := netip.AddrFromSlice(ip); ok {
			out = append(out, addr.Unmap())
		}
	}
	return out, nil
}

// destination refuses an address that is not global unicast, and an address
// of this host's own interfaces; it fails closed when the interfaces cannot
// be read. It reads t.h at the moment of the call.
func (t *Transport) destination(a netip.Addr) error { return t.h.destination(a) }

// control is the dialer's Control: the check made on the very address the
// socket is about to connect to. It reads t.h at the moment of the call.
func (t *Transport) control(network, address string, raw syscall.RawConn) error {
	return t.h.control(network, address, raw)
}

// destination is the check of one destination address on the hooks'
// predicates: the one implementation behind the Transport and the
// PinnedDialer.
func (h *hooks) destination(a netip.Addr) error {
	a = a.Unmap()
	if !h.global(a) {
		return fmt.Errorf("%w: %s is not global unicast", ErrAddressRefused, a)
	}
	own, err := h.ownAddrs()
	if err != nil {
		return fmt.Errorf("%w: the host's own addresses cannot be read: %v", ErrOwnAddress, err)
	}
	if slices.Contains(own, a.WithZone("")) {
		return fmt.Errorf("%w: %s", ErrOwnAddress, a)
	}
	return nil
}

// control is a dialer's Control on the hooks: tcp4 and tcp6 only, and the
// destination check on the very address the socket is about to connect to.
func (h *hooks) control(network, address string, _ syscall.RawConn) error {
	switch network {
	case "tcp4", "tcp6":
	default:
		return fmt.Errorf("%w: network %s", ErrAddressRefused, network)
	}
	ap, err := netip.ParseAddrPort(address)
	if err != nil {
		return fmt.Errorf("%w: %s: %v", ErrAddressRefused, address, err)
	}
	return h.destination(ap.Addr())
}
