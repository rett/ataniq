package systemdmgr

import (
	"context"
	"errors"
	"net/netip"
	"slices"
	"strings"
	"testing"

	"ataniq/internal/leadunit"
)

// The words of the two lists, written out. The first value is the sample of
// the unit proof's self-test (net_bus_words in
// qualification/devlaunch/unitproof.sh).
func TestNetworkProperty(t *testing.T) {
	zeros := func(n int) string { return strings.Repeat("0 ", n) }
	for value, want := range map[string]string{
		"192.0.2.0/24 ::/0 ::1/128": "3 2 4 192 0 2 0 24 10 16 " + zeros(16) + "0 10 16 " + zeros(15) + "1 128",
		"10.0.0.0/8":                "1 2 4 10 0 0 0 8",
		"168.63.129.16/32":          "1 2 4 168 63 129 16 32",
		"0.0.0.0/0":                 "1 2 4 0 0 0 0 0",
		"2001:db8::ff/128":          "1 10 16 32 1 13 184 " + zeros(11) + "255 128",
	} {
		for _, name := range []string{"IPAddressDeny", "IPAddressAllow"} {
			got, err := networkProperty(leadunit.Property{Name: name, Value: value})
			if err != nil {
				t.Fatalf("%s=%s: %v", name, value, err)
			}
			mustEqual(t, got, append([]string{name, "a(iayu)"}, strings.Fields(want)...))
		}
	}
	for _, v := range []string{
		"", " ", "any", "localhost", "10.0.0.0", "10.0.0.0/", "10.0.0.0/33", "::/129", "10.0.0.1/8", "2001:db8::1/64",
		"010.0.0.0/8", "10.0.0.0/08", "0:0::/0", "::ffff:10.0.0.0/104", "fe80::%eth0/64", "10.0.0.0/8 ", " 10.0.0.0/8",
		"10.0.0.0/8  ::/0", "10.0.0.0/8,::/0", "10.0.0.0/8 10.0.0.0/8", "::/0 10.0.0.0/8 ::/0", "10.0.0.0/8\n::/0", "10.0.0.0/8 x",
	} {
		if parts, err := networkProperty(leadunit.Property{Name: "IPAddressDeny", Value: v}); err == nil {
			t.Errorf("%q renders as %q", v, parts)
		}
	}
	for _, name := range []string{"", "IPAccounting", "ipaddressdeny", "IPAddressDenyEx", "User", "RestrictNetworkInterfaces"} {
		if parts, err := networkProperty(leadunit.Property{Name: name, Value: "10.0.0.0/8"}); err == nil {
			t.Errorf("%q renders as %q", name, parts)
		}
	}
	// No other table takes the two names.
	for _, p := range leadunit.NetworkProperties(*fixNetwork()) {
		for what, f := range map[string]func(leadunit.Property) ([]string, error){
			"fixed": fixedProperty, "bound": boundProperty, "limit": limitProperty, "managed": managedProperty,
		} {
			if parts, err := f(p); err == nil {
				t.Errorf("the %s table renders %s as %q", what, p.Name, parts)
			}
		}
	}
}

// Only the workloads' calls carry the two lists, and no call sets accounting,
// which the proof of the filter after the start refuses.
func TestStartArgvNetworkOnlyOnWorkloads(t *testing.T) {
	f := newBoundFix(t)
	for _, c := range f.cases(t) {
		argv, err := startArgv(SystemScope(), c.spec, DefaultTimeout)
		if err != nil {
			t.Fatal(err)
		}
		want := 0
		if strings.Contains(c.name, "workload") {
			want = 1
		}
		for _, name := range []string{"IPAddressDeny", "IPAddressAllow"} {
			if n := countRuns(argv, []string{name, "a(iayu)"}); n != want {
				t.Errorf("%s: %d times %s", c.name, n, name)
			}
		}
		if slices.Contains(argv, "IPAccounting") {
			t.Errorf("%s: the call names IPAccounting", c.name)
		}
	}
	argv, err := startArgv(Scope{}, validSpec(), DefaultTimeout)
	if err != nil {
		t.Fatal(err)
	}
	if slices.Contains(argv, "IPAddressDeny") || slices.Contains(argv, "IPAddressAllow") {
		t.Errorf("a user-scope call has a network limit: %q", argv)
	}
}

// A network limit that is not of the right form makes no tool call, and one on
// another unit than a workload neither.
func TestStartRefusesABadNetwork(t *testing.T) {
	f := newBoundFix(t)
	with := func(s leadunit.Spec, n *leadunit.Network) leadunit.Spec {
		s.Network = n
		return s
	}
	good := fixNetwork()
	unmasked := []netip.Prefix{netip.MustParsePrefix("10.0.0.1/8")}
	repeated := []netip.Prefix{good.Deny[0], good.Deny[0]}
	for what, spec := range map[string]leadunit.Spec{
		"no network limit":   with(f.leadWorkload, nil),
		"both lists empty":   with(f.leadWorkload, &leadunit.Network{}),
		"empty deny list":    with(f.leadWorkload, &leadunit.Network{Allow: good.Allow}),
		"empty allow list":   with(f.leadWorkload, &leadunit.Network{Deny: good.Deny}),
		"unmasked entry":     with(f.leadWorkload, &leadunit.Network{Deny: unmasked, Allow: good.Allow}),
		"repeated entry":     with(f.coordWorkload, &leadunit.Network{Deny: repeated, Allow: good.Allow}),
		"lead holder":        with(f.leadHolder, good),
		"coordinator holder": with(f.coordHolder, good),
	} {
		refusedWithoutACall(t, what, spec)
	}
	// Past Validate, the rendering itself refuses the lists.
	for what, n := range map[string]*leadunit.Network{
		"empty": {}, "unmasked": {Deny: unmasked, Allow: good.Allow}, "repeated": {Deny: repeated, Allow: good.Allow},
	} {
		if argv, err := startArgv(SystemScope(), with(f.leadWorkload, n), DefaultTimeout); err == nil {
			t.Errorf("%s: renders %q", what, argv)
		}
	}
	for what, spec := range map[string]leadunit.Spec{
		"a lead's workload without one":        with(f.leadWorkload, nil),
		"a coordinator's workload without one": with(f.coordWorkload, nil),
		"a holder with one":                    with(f.leadHolder, good),
	} {
		if argv, err := startArgv(SystemScope(), spec, DefaultTimeout); !errors.Is(err, leadunit.ErrInvalidSpec) || argv != nil {
			t.Errorf("%s: startArgv %q %v", what, argv, err)
		}
	}
	r := newRig(t)
	if _, err := r.m.Start(context.Background(), with(validSpec(), good)); !errors.Is(err, leadunit.ErrInvalidSpec) {
		t.Errorf("a user unit with a network limit: %v", err)
	}
	if c := r.run.recorded(); len(c) != 0 {
		t.Errorf("tool calls %q", c)
	}
}
