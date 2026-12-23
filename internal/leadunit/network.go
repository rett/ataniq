package leadunit

import (
	"fmt"
	"net/netip"
	"strings"
)

// MaxNetworkEntries is the most prefixes one list of a [Network] may hold.
const MaxNetworkEntries = 128

// Network is the network limit of a bound workload unit: the address prefixes
// its control group may not exchange packets with, and the ones it may
// although a denied prefix holds them. The manager sets the two lists as
// IPAddressDeny and IPAddressAllow in the call that creates the unit. An
// address in neither list is allowed.
//
// This package knows the form of the lists and not the policy behind them:
// which prefixes a workload is denied is for the caller to say.
type Network struct {
	// Deny is the denied prefixes, 1 to [MaxNetworkEntries].
	Deny []netip.Prefix
	// Allow is the allowed prefixes, 1 to [MaxNetworkEntries]. systemd lets a
	// packet pass on any match here before it looks at Deny, whatever the
	// lengths of the prefixes. So an entry inside an entry of Deny is right, and
	// an entry that holds an entry of Deny would cancel it.
	Allow []netip.Prefix
}

// Validate returns an error wrapping [ErrInvalidSpec] unless each list has 1 to
// [MaxNetworkEntries] entries, every entry is a valid, masked prefix without a
// zone that is not an IPv4-in-IPv6 address, and no entry equals or overlaps
// another one of its list. The manager may merge entries that overlap, and the
// check of a started unit compares whole sets. No entry of Deny may equal an
// entry of Allow or lie inside one: it would deny nothing.
func (n Network) Validate() error {
	if err := validPrefixes("deny", n.Deny); err != nil {
		return err
	}
	if err := validPrefixes("allow", n.Allow); err != nil {
		return err
	}
	for i, d := range n.Deny {
		for _, a := range n.Allow {
			if a.Bits() <= d.Bits() && a.Contains(d.Addr()) {
				return fmt.Errorf("%w: network deny[%d] %s has no effect: the allow entry %s holds it", ErrInvalidSpec, i, d, a)
			}
		}
	}
	return nil
}

func validPrefixes(name string, list []netip.Prefix) error {
	if len(list) == 0 || len(list) > MaxNetworkEntries {
		return fmt.Errorf("%w: the network %s list has %d entries, not 1 to %d", ErrInvalidSpec, name, len(list), MaxNetworkEntries)
	}
	for i, p := range list {
		if !p.IsValid() || p != p.Masked() || p.Addr().Zone() != "" || p.Addr().Is4In6() {
			return fmt.Errorf("%w: network %s[%d] %s is not one masked IPv4 or IPv6 prefix", ErrInvalidSpec, name, i, p)
		}
		for _, q := range list[:i] {
			if p.Overlaps(q) {
				return fmt.Errorf("%w: network %s[%d] %s overlaps %s", ErrInvalidSpec, name, i, p, q)
			}
		}
	}
	return nil
}

// NetworkProperties returns the properties that carry the network limit, in
// the order they are set: IPAddressDeny, then IPAddressAllow, each with its
// prefixes in the given order, separated by single blanks. A bound workload
// gets these in addition to [ManagedProperties], which does not list them. The
// caller owns the returned slice. NetworkProperties does not validate n:
// [Spec.Validate] does.
func NetworkProperties(n Network) []Property {
	return []Property{
		{Name: "IPAddressDeny", Value: joinPrefixes(n.Deny)},
		{Name: "IPAddressAllow", Value: joinPrefixes(n.Allow)},
	}
}

func joinPrefixes(list []netip.Prefix) string {
	s := make([]string, len(list))
	for i, p := range list {
		s[i] = p.String()
	}
	return strings.Join(s, " ")
}
