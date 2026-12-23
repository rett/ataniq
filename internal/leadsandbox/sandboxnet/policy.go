package sandboxnet

import (
	"errors"
	"net/netip"
	"slices"
)

// PolicyName names a network policy of the lead sandbox. The set is closed:
// [LookupPolicy] knows the names below and no other.
type PolicyName string

const (
	// PolicyOpen is the policy of scratch, canary and qualification starts:
	// the arguments of [PastaArgs], a resolv.conf derived from the host's, and
	// no narrowing of outbound traffic.
	PolicyOpen PolicyName = "open"
	// PolicyDropLocal is the policy of managed starts: IPv4 only, DNS through
	// one forwarded address, and lists of the private, metadata and other
	// special-use addresses that the workload unit has to deny. A changed
	// value is another policy with another name.
	PolicyDropLocal PolicyName = "drop-local/1"
)

// ErrUnknownPolicy is the error of [LookupPolicy] for a name outside the set.
var ErrUnknownPolicy = errors.New("sandboxnet: the network policy is not one of open and drop-local/1")

// ForwardedNameserver is the one nameserver inside a sandbox of
// [PolicyDropLocal]. It is a documentation address, so it stands for no real
// host: pasta answers it by asking the host's own stub resolver.
const ForwardedNameserver = "192.0.2.53"

// Policy is one network policy as data. It enforces nothing: the launch plan
// and the start use the pasta arguments and the resolver line, while the
// address lists are for the filter of the workload unit and the sentinels for
// a check from inside. The fields are not exported and every accessor returns
// a fresh copy, so no caller can change a policy. The zero Policy has no name
// and no pasta arguments.
type Policy struct {
	name            PolicyName
	pastaArgs       []string
	resolvConf      string
	denyIPv4        []netip.Prefix
	denyIPv6        []netip.Prefix
	allow           []netip.Prefix
	deniedSentinels []netip.Addr
	ipv6Sentinel    netip.Addr
	allowedSentinel netip.Addr
	sentinelPort    uint16
	cardText        string
	cardRevision    string
}

// LookupPolicy returns the policy of a name, or [ErrUnknownPolicy]. The empty
// name is unknown here; only profile.Inputs gives it a meaning.
func LookupPolicy(name PolicyName) (Policy, error) {
	switch name {
	case PolicyOpen:
		return Policy{name: PolicyOpen, pastaArgs: PastaArgs()}, nil
	case PolicyDropLocal:
		return dropLocal(), nil
	}
	return Policy{}, ErrUnknownPolicy
}

func dropLocal() Policy {
	// The words of open without the final "--", then the ones of this policy.
	args := PastaArgs()
	args = append(args[:len(args)-1],
		// -4: no IPv6 in the namespace.
		"-4",
		// --dns-forward and --dns-host: a DNS query to the first address goes
		// to the second, the host's stub resolver. This is the one way from
		// the sandbox to a service on the host's loopback.
		"--dns-forward", ForwardedNameserver, "--dns-host", StubNameserver,
		"--")
	return Policy{
		name:       PolicyDropLocal,
		pastaArgs:  args,
		resolvConf: "nameserver " + ForwardedNameserver + "\n",
		// Loopback (127.0.0.0/8) is not denied: pasta, in the same unit,
		// reaches the host's stub resolver there.
		denyIPv4: prefixes("0.0.0.0/8", "10.0.0.0/8", "100.64.0.0/10", "168.63.129.16/32", "169.254.0.0/16",
			"172.16.0.0/12", "192.0.0.0/24", "192.168.0.0/16", "198.18.0.0/15", "224.0.0.0/4", "240.0.0.0/4"),
		denyIPv6: prefixes("::/0"),
		allow:    prefixes("::1/128"),
		// Each in its own denied prefix. 192.0.0.19 and not .9, which is an
		// anycast address.
		deniedSentinels: addresses("10.0.0.9", "100.64.0.9", "169.254.0.9", "172.16.0.9",
			"192.0.0.19", "192.168.0.9", "198.18.0.9", "168.63.129.16"),
		ipv6Sentinel:    netip.MustParseAddr("2001:db8::9"),
		allowedSentinel: netip.MustParseAddr("192.0.2.1"),
		sentinelPort:    9,
		cardText:        "IPv4 internet open; private, metadata and host addresses denied; checked at start",
		cardRevision:    "2",
	}
}

func prefixes(list ...string) []netip.Prefix {
	out := make([]netip.Prefix, len(list))
	for i, s := range list {
		out[i] = netip.MustParsePrefix(s)
	}
	return out
}

func addresses(list ...string) []netip.Addr {
	out := make([]netip.Addr, len(list))
	for i, s := range list {
		out[i] = netip.MustParseAddr(s)
	}
	return out
}

// Name is the policy's name.
func (p Policy) Name() PolicyName { return p.name }

// PastaArgs are the arguments that follow the pasta executable, ending in
// "--". For [PolicyOpen] they are those of the function [PastaArgs].
func (p Policy) PastaArgs() []string { return slices.Clone(p.pastaArgs) }

// ResolvConf is the fixed content of the sandbox's resolv.conf. Empty means
// that the policy has none and the start derives it from the host's
// ([Derive]).
func (p Policy) ResolvConf() string { return p.resolvConf }

// DenyIPv4 are the IPv4 prefixes the workload unit has to deny, sorted.
func (p Policy) DenyIPv4() []netip.Prefix { return slices.Clone(p.denyIPv4) }

// DenyIPv6 are the IPv6 prefixes the workload unit has to deny, sorted.
func (p Policy) DenyIPv6() []netip.Prefix { return slices.Clone(p.denyIPv6) }

// Allow are the prefixes that stay allowed although a denied one holds them.
func (p Policy) Allow() []netip.Prefix { return slices.Clone(p.allow) }

// DeniedSentinels are IPv4 addresses, each in its own denied prefix, that a
// check from inside expects to be refused.
func (p Policy) DeniedSentinels() []netip.Addr { return slices.Clone(p.deniedSentinels) }

// DeniedIPv6Sentinel is the IPv6 address such a check expects to be refused,
// or the zero Addr.
func (p Policy) DeniedIPv6Sentinel() netip.Addr { return p.ipv6Sentinel }

// AllowedSentinel is the address a datagram can be sent to, or the zero Addr.
// It is a documentation address, so nothing answers.
func (p Policy) AllowedSentinel() netip.Addr { return p.allowedSentinel }

// SentinelPort is the UDP port of every sentinel, or 0.
func (p Policy) SentinelPort() uint16 { return p.sentinelPort }

// CardText is what the start card says of the sandbox's egress, or "" for a
// policy that no card names.
func (p Policy) CardText() string { return p.cardText }

// CardEgressRevision is the egress revision of the card, a decimal number as
// the card writes it, or "" for a policy that no card names.
func (p Policy) CardEgressRevision() string { return p.cardRevision }
