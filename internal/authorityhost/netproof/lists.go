//go:build linux

package netproof

import (
	"net/netip"
	"slices"
	"strconv"
	"strings"
)

// Lists are the address lists a unit must have: the prefixes its filter denies
// and the ones it allows although a denied prefix holds them.
type Lists struct {
	Deny  []netip.Prefix
	Allow []netip.Prefix
}

// Proof is what a passed [ProveLists] says of the unit: the invocation and the
// control group that were read, and how many programs the kernel named in each
// direction.
type Proof struct {
	InvocationID string
	ControlGroup string
	Ingress      int
	Egress       int
}

// ProveLists runs the proof for the unit with the two lists: each list of the
// unit must be the wanted one as a whole set, in any order. It makes the same
// reads and the same other checks as [Prove]. A wanted list that is empty,
// repeats a prefix or holds one that is not masked is refused before anything
// is read. On any failure it returns an error that wraps ErrRefused, and no
// Proof.
func ProveLists(src Source, unitID string, want Lists) (Proof, error) {
	if !unitName.MatchString(unitID) {
		return Proof{}, refuse("the unit name %s is not a plain service name", field(unitID))
	}
	deny, err := wantedSet("deny", want.Deny)
	if err != nil {
		return Proof{}, err
	}
	allow, err := wantedSet("allow", want.Allow)
	if err != nil {
		return Proof{}, err
	}
	u, got, err := prove(src, unitID, func(show map[string]string) error {
		if err := sameSet("IPAddressDeny", show["IPAddressDeny"], true, deny); err != nil {
			return err
		}
		return sameSet("IPAddressAllow", show["IPAddressAllow"], false, allow)
	})
	if err != nil {
		return Proof{}, err
	}
	return Proof{InvocationID: u.invocation, ControlGroup: u.cgroup, Ingress: len(got.Ingress.Programs), Egress: len(got.Egress.Programs)}, nil
}

// wantedSet returns a wanted list as a set, or refuses it.
func wantedSet(name string, list []netip.Prefix) (map[netip.Prefix]bool, error) {
	if len(list) == 0 {
		return nil, refuse("the wanted %s list is empty", name)
	}
	set := make(map[netip.Prefix]bool, len(list))
	for _, p := range list {
		if !p.IsValid() || p != p.Masked() || p.Addr().Is4In6() {
			return nil, refuse("the wanted %s list holds %s, which is not one masked IPv4 or IPv6 prefix", name, field(p.String()))
		}
		if set[p] {
			return nil, refuse("the wanted %s list repeats %s", name, field(p.String()))
		}
		set[p] = true
	}
	return set, nil
}

// sameSet refuses the shown value of the property key unless it is the wanted
// set. The refusal starts with the counts, so that a bound on its length never
// hides that something was missing or that something was added.
func sameSet(key, value string, any bool, want map[netip.Prefix]bool) error {
	shown, ok := prefixSet(value, any)
	if !ok {
		return refuse("%s is %s, not a list of prefixes", key, field(value))
	}
	missing, added := without(want, shown), without(shown, want)
	if len(missing) == 0 && len(added) == 0 {
		return nil
	}
	return refuse("%s: %d missing, %d unexpected%s%s", key, len(missing), len(added), firstOf("missing", missing), firstOf("unexpected", added))
}

// without returns the prefixes of a that b does not hold, sorted.
func without(a, b map[netip.Prefix]bool) []netip.Prefix {
	var out []netip.Prefix
	for p := range a {
		if !b[p] {
			out = append(out, p)
		}
	}
	slices.SortFunc(out, netip.Prefix.Compare)
	return out
}

// maxNamed is how many prefixes of each kind a refusal names.
const maxNamed = 3

// firstOf names the first maxNamed prefixes of a list, and how many more there
// are; it is empty for an empty list.
func firstOf(what string, list []netip.Prefix) string {
	if len(list) == 0 {
		return ""
	}
	names := make([]string, 0, maxNamed)
	for _, p := range list[:min(len(list), maxNamed)] {
		names = append(names, field(p.String()))
	}
	s := "; " + what + " " + strings.Join(names, " ")
	if more := len(list) - maxNamed; more > 0 {
		s += " and " + strconv.Itoa(more) + " more"
	}
	return s
}
