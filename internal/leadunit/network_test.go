package leadunit

import (
	"context"
	"fmt"
	"net/netip"
	"reflect"
	"strings"
	"testing"

	"ataniq/internal/unitid"
)

func prefixList(list ...string) []netip.Prefix {
	out := make([]netip.Prefix, len(list))
	for i, s := range list {
		out[i] = netip.MustParsePrefix(s)
	}
	return out
}

// bNetwork is a network limit of the right form, for the workloads of the
// tests.
func bNetwork() *Network {
	return &Network{Deny: prefixList("192.0.2.0/24", "::/0"), Allow: prefixList("::1/128")}
}

// manyPrefixes returns n single addresses, at most 256, of the /24 that starts
// at base.
func manyPrefixes(base string, n int) []netip.Prefix {
	a := netip.MustParseAddr(base).As4()
	out := make([]netip.Prefix, n)
	for i := range out {
		out[i] = netip.PrefixFrom(netip.AddrFrom4([4]byte{a[0], a[1], a[2], byte(i)}), 32)
	}
	return out
}

func TestNetworkValidate(t *testing.T) {
	good := map[string]Network{
		"the fixture":              *bNetwork(),
		"allow inside deny":        {Deny: prefixList("::/0", "0.0.0.0/0"), Allow: prefixList("::1/128", "127.0.0.0/8")},
		"allow outside deny":       {Deny: prefixList("192.0.2.0/24"), Allow: prefixList("198.51.100.4/32")},
		"neighbours":               {Deny: prefixList("192.0.2.0/25", "192.0.2.128/25"), Allow: prefixList("::1/128")},
		"IPv4 any beside IPv6":     {Deny: prefixList("0.0.0.0/0", "::/1"), Allow: prefixList("::1/128")},
		"the most entries":         {Deny: manyPrefixes("198.51.100.0", 128), Allow: manyPrefixes("203.0.113.0", 128)},
		"one address of each kind": {Deny: prefixList("192.0.2.4/32"), Allow: prefixList("2001:db8::4/128")},
	}
	for what, n := range good {
		s := bSpec(t, bLead(), unitid.Workload)
		s.Network = &n
		if err := s.Validate(); err != nil {
			t.Errorf("%s: %v", what, err)
		}
	}

	bad := map[string][]netip.Prefix{
		"nil":                  nil,
		"empty":                {},
		"too many":             manyPrefixes("198.51.100.0", 129),
		"invalid":              {netip.Prefix{}},
		"no prefix length":     {netip.PrefixFrom(netip.MustParseAddr("192.0.2.1"), -1)},
		"unmasked IPv4":        prefixList("192.0.2.1/24"),
		"unmasked IPv6":        prefixList("2001:db8::1/64"),
		"IPv4 in IPv6":         {netip.PrefixFrom(netip.MustParseAddr("::ffff:192.0.2.0"), 120)},
		"equal":                prefixList("192.0.2.0/24", "::/0", "192.0.2.0/24"),
		"inside an earlier":    prefixList("192.0.2.0/24", "192.0.2.4/32"),
		"inside a later":       prefixList("192.0.2.4/32", "192.0.2.0/24"),
		"inside IPv6":          prefixList("::/0", "2001:db8::/32"),
		"bad entry at the end": append(prefixList("::/0"), netip.Prefix{}),
	}
	for what, list := range bad {
		for name, n := range map[string]Network{
			"deny":  {Deny: list, Allow: bNetwork().Allow},
			"allow": {Deny: bNetwork().Deny, Allow: list},
		} {
			s := bSpec(t, bLead(), unitid.Workload)
			s.Network = &n
			bWantInvalid(t, name+" "+what, s)
			if err := n.Validate(); err == nil || !strings.Contains(err.Error(), name) {
				t.Errorf("%s %s: %v does not name the list", name, what, err)
			}
		}
	}
}

// The manager lets a packet pass on any allow entry first, so a deny entry that
// an allow entry equals or holds denies nothing and is refused.
func TestNetworkDenyWithoutEffect(t *testing.T) {
	for what, n := range map[string]Network{
		"equal IPv4":             {Deny: prefixList("192.0.2.0/24"), Allow: prefixList("192.0.2.0/24")},
		"equal IPv6":             {Deny: prefixList("::/0"), Allow: prefixList("::/0")},
		"inside an allow entry":  {Deny: prefixList("192.0.2.4/32"), Allow: prefixList("192.0.2.0/24")},
		"inside IPv6":            {Deny: prefixList("2001:db8::/32"), Allow: prefixList("::/0")},
		"at the end of the list": {Deny: prefixList("::/0", "198.51.100.0/24", "192.0.2.128/25"), Allow: prefixList("::1/128", "192.0.2.0/24")},
	} {
		s := bSpec(t, bLead(), unitid.Workload)
		s.Network = &n
		bWantInvalid(t, what, s)
		if err := n.Validate(); err == nil || !strings.Contains(err.Error(), "has no effect") {
			t.Errorf("%s: %v", what, err)
		}
	}
}

// A bound workload must have a network limit, and nothing else may have one.
func TestNetworkOnlyOnAWorkload(t *testing.T) {
	for _, tuple := range []unitid.Tuple{bLead(), bCoord()} {
		w := bSpec(t, tuple, unitid.Workload)
		if err := w.Validate(); err != nil {
			t.Errorf("workload of %s: %v", tuple.Role, err)
		}
		w.Network = nil
		bWantInvalid(t, "workload of "+tuple.Role+" without a network limit", w)
		w.Network = &Network{}
		bWantInvalid(t, "workload of "+tuple.Role+" with an empty network limit", w)
		h := bSpec(t, tuple, unitid.Holder)
		if err := h.Validate(); err != nil {
			t.Errorf("holder of %s: %v", tuple.Role, err)
		}
		h.Network = bNetwork()
		bWantInvalid(t, "holder of "+tuple.Role+" with a network limit", h)
	}
	u := validSpec()
	u.Network = bNetwork()
	bWantInvalid(t, "an unbound spec with a network limit", u)
	u.Network = &Network{}
	bWantInvalid(t, "an unbound spec with an empty network limit", u)
}

func TestNetworkProperties(t *testing.T) {
	n := Network{Deny: prefixList("192.0.2.0/24", "::/0", "10.0.0.0/8"), Allow: prefixList("::1/128")}
	want := []Property{
		{Name: "IPAddressDeny", Value: "192.0.2.0/24 ::/0 10.0.0.0/8"},
		{Name: "IPAddressAllow", Value: "::1/128"},
	}
	if got := NetworkProperties(n); !reflect.DeepEqual(got, want) {
		t.Fatalf("NetworkProperties = %v, want %v", got, want)
	}
	// The managed properties stay without them.
	for _, p := range ManagedProperties(bSpec(t, bLead(), unitid.Workload)) {
		if strings.HasPrefix(p.Name, "IPAddress") {
			t.Errorf("ManagedProperties lists %s", p.Name)
		}
	}
}

// The network limit is no part of a unit's identity: MatchBound gives the same
// answer for the same State with none, with one and with another one, whether
// it accepts the State or not. So a stop never depends on the limit.
func TestNetworkNotIdentity(t *testing.T) {
	w := bSpec(t, bLead(), unitid.Workload)
	none, other, broken := w, w, w
	none.Network = nil
	other.Network = &Network{Deny: prefixList("198.51.100.0/24"), Allow: prefixList("203.0.113.0/24")}
	broken.Network = &Network{}
	states := map[string]func(*State){
		"the unit":       func(*State) {},
		"another slice":  func(st *State) { st.Slice = "other.slice" },
		"another user":   func(st *State) { st.User = "other" },
		"not loaded":     func(st *State) { *st = State{Unit: st.Unit} },
		"another parent": func(st *State) { st.Parent = "other.service" },
	}
	for what, change := range states {
		st := bState(w)
		change(&st)
		want := MatchBound(w, st, nil)
		if (want == nil) != (what == "the unit") {
			t.Fatalf("%s: %v", what, want)
		}
		for which, s := range map[string]Spec{"none": none, "another": other, "a broken one": broken} {
			if got := MatchBound(s, st, nil); fmt.Sprint(got) != fmt.Sprint(want) {
				t.Errorf("%s, with %s: %v, want %v", what, which, got, want)
			}
		}
	}
}

// The fake keeps its own copy of the lists.
func TestNetworkFakeKeepsACopy(t *testing.T) {
	f := NewFake(NewFakeClock(epoch0))
	h, w := bSpec(t, bLead(), unitid.Holder), bSpec(t, bLead(), unitid.Workload)
	bStart(t, f, h)
	bReady(t, f, w)
	if _, err := f.Start(context.Background(), w); err != nil {
		t.Fatal(err)
	}
	w.Network.Deny[0], w.Network.Allow[0] = netip.MustParsePrefix("10.0.0.0/8"), netip.MustParsePrefix("10.0.0.0/8")
	specs := f.StartedSpecs()
	if len(specs) != 2 || specs[0].Network != nil || !reflect.DeepEqual(specs[1].Network, bNetwork()) {
		t.Fatalf("started specs' limits: %+v %+v", specs[0].Network, specs[1].Network)
	}
	if c := validSpec().clone(); c.Network != nil {
		t.Errorf("clone of a spec without a limit has %+v", c.Network)
	}
}
