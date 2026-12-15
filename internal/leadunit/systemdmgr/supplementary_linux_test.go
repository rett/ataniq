package systemdmgr

import (
	"context"
	"errors"
	"slices"
	"testing"

	"ataniq/internal/leadunit"
)

// fixGateGID is a gid the render gate group could have.
const fixGateGID = "991"

// The workload's call with the render gate group is the golden call with one
// more property, SupplementaryGroups as a list of one decimal id, right after
// the go-file condition; without a group no call names the property.
func TestStartArgvSupplementaryGroups(t *testing.T) {
	f := newBoundFix(t)
	for _, s := range []leadunit.Spec{f.leadHolder, f.leadWorkload, f.coordHolder, f.coordWorkload} {
		argv, err := startArgv(SystemScope(), s, DefaultTimeout)
		if err != nil {
			t.Fatal(err)
		}
		if slices.Contains(argv, "SupplementaryGroups") {
			t.Errorf("%s: a call without a group names SupplementaryGroups: %q", s.Unit, argv)
		}
	}

	want := f.wantLeadWorkloadArgv(t)
	at := slices.Index(want, "StandardInputFileDescriptor")
	if at < 0 || want[12] != "22" {
		t.Fatalf("the golden changed: %q", want)
	}
	want[12] = "23"
	want = slices.Insert(want, at, "SupplementaryGroups", "as", "1", fixGateGID)

	w := f.leadWorkload
	w.SupplementaryGroups = []uint32{991}
	got, err := startArgv(SystemScope(), w, DefaultTimeout)
	if err != nil {
		t.Fatal(err)
	}
	mustEqual(t, got, want)

	// Start sends exactly that call, then one inspection.
	r := newSysRig(t)
	r.show[w.Unit] = sysShow(sysProps(w.Unit))
	if _, err := r.m.Start(context.Background(), w); err != nil {
		t.Fatal(err)
	}
	calls := r.run.recorded()
	if len(calls) != 2 {
		t.Fatalf("%q", calls)
	}
	mustEqual(t, calls[0], want)

	// A second group, a holder's group and an id outside the rule are
	// refused before any call.
	for name, spec := range map[string]leadunit.Spec{
		"two groups":   withGroups(f.leadWorkload, 991, 992),
		"holder group": withGroups(f.leadHolder, 991),
		"root's group": withGroups(f.leadWorkload, 0),
		"overflow":     withGroups(f.leadWorkload, 65534),
		"dynamic":      withGroups(f.leadWorkload, 61184),
	} {
		r := newSysRig(t)
		if _, err := r.m.Start(context.Background(), spec); !errors.Is(err, leadunit.ErrInvalidSpec) {
			t.Errorf("%s: Start = %v", name, err)
		}
		r.noCalls()
	}
}

// The rendering refuses any SupplementaryGroups value but one canonical id
// leadunit.ValidGroupID accepts, without relying on Validate.
func TestManagedPropertySupplementaryGroups(t *testing.T) {
	got, err := managedProperty(leadunit.Property{Name: "SupplementaryGroups", Value: fixGateGID})
	if err != nil {
		t.Fatal(err)
	}
	mustEqual(t, got, []string{"SupplementaryGroups", "as", "1", fixGateGID})
	for _, v := range []string{"", "991 992", "991,992", " 991", "991 ", "0991", "+991", "-1", "0", "65534", "65535", "61184", "65519",
		"2147483648", "4294967296", "x", "ataniq-render-gate"} {
		if parts, err := managedProperty(leadunit.Property{Name: "SupplementaryGroups", Value: v}); err == nil {
			t.Errorf("%q renders as %q", v, parts)
		}
	}
	// Two groups past Validate do not reach a call either.
	f := newBoundFix(t)
	if argv, err := startArgv(SystemScope(), withGroups(f.leadWorkload, 991, 992), DefaultTimeout); err == nil {
		t.Errorf("two groups render: %q", argv)
	}
}

func withGroups(s leadunit.Spec, gids ...uint32) leadunit.Spec {
	s.SupplementaryGroups = gids
	return s
}

// A scratch lead's unit, an unbound spec at the user scope, never carries a
// group: its call names none, and a spec with one is refused before any call.
func TestUserScopeNoSupplementaryGroups(t *testing.T) {
	argv, err := startArgv(Scope{}, validSpec(), DefaultTimeout)
	if err != nil {
		t.Fatal(err)
	}
	if slices.Contains(argv, "SupplementaryGroups") {
		t.Fatalf("a user-scope call names SupplementaryGroups: %q", argv)
	}
	s := withGroups(validSpec(), 991)
	r := newRig(t)
	if _, err := r.m.Start(context.Background(), s); !errors.Is(err, leadunit.ErrInvalidSpec) {
		t.Fatalf("Start = %v", err)
	}
	if c := r.run.recorded(); len(c) != 0 {
		t.Fatalf("%d tool calls: %q", len(c), c)
	}
}
