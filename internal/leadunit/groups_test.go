package leadunit

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"ataniq/internal/unitid"
)

// bGateGID is a gid the render gate group could have.
const bGateGID uint32 = 991

func TestValidGroupID(t *testing.T) {
	for _, gid := range []uint32{1, 991, 1000, 61183, 65520, 2147483647} {
		if !ValidGroupID(gid) {
			t.Errorf("%d is refused", gid)
		}
	}
	for _, gid := range []uint32{0, 61184, 65000, 65519, 65534, 65535, 2147483648, 4294967295} {
		if ValidGroupID(gid) {
			t.Errorf("%d is accepted", gid)
		}
	}
}

// A bound workload may carry exactly one supplementary group; a holder, an
// unbound spec, a second group and an id outside the rule never.
func TestSupplementaryGroupsValidate(t *testing.T) {
	w := bSpec(t, bLead(), unitid.Workload)
	w.SupplementaryGroups = []uint32{bGateGID}
	if err := w.Validate(); err != nil {
		t.Fatalf("a workload with one group: %v", err)
	}
	cw := bSpec(t, bCoord(), unitid.Workload)
	cw.SupplementaryGroups = []uint32{bGateGID}
	if err := cw.Validate(); err != nil {
		t.Fatalf("a coordinator's workload with one group: %v", err)
	}
	empty := bSpec(t, bLead(), unitid.Workload)
	empty.SupplementaryGroups = []uint32{}
	if err := empty.Validate(); err != nil {
		t.Fatalf("an empty list is no group: %v", err)
	}

	for _, gids := range [][]uint32{{bGateGID, bGateGID}, {bGateGID, 992}, {992, bGateGID}, {0}, {65534}, {65535}, {61184}, {65519}, {2147483648}} {
		s := bSpec(t, bLead(), unitid.Workload)
		s.SupplementaryGroups = gids
		bWantInvalid(t, fmt.Sprint("workload groups ", gids), s)
	}
	for _, tuple := range []unitid.Tuple{bLead(), bCoord()} {
		h := bSpec(t, tuple, unitid.Holder)
		h.SupplementaryGroups = []uint32{bGateGID}
		bWantInvalid(t, "holder of "+tuple.Role+" with a group", h)
	}
	u := validSpec()
	u.SupplementaryGroups = []uint32{bGateGID}
	bWantInvalid(t, "an unbound spec with a group", u)
}

// ManagedProperties lists SupplementaryGroups after the four managed
// properties, only for a spec that has a group.
func TestManagedPropertiesSupplementaryGroups(t *testing.T) {
	w := bSpec(t, bLead(), unitid.Workload)
	names := func(ps []Property) string {
		var n []string
		for _, p := range ps {
			n = append(n, p.Name)
		}
		return strings.Join(n, ",")
	}
	if got := names(ManagedProperties(w)); got != "User,Group,Slice,ConditionPathExists" {
		t.Fatalf("without a group: %s", got)
	}
	w.SupplementaryGroups = []uint32{bGateGID}
	got := ManagedProperties(w)
	if names(got) != "User,Group,Slice,ConditionPathExists,SupplementaryGroups" || got[4].Value != "991" {
		t.Fatalf("with a group: %+v", got)
	}
	// A second group renders as two ids, which no manager renders (and
	// Validate refuses it before).
	w.SupplementaryGroups = []uint32{bGateGID, 992}
	if got := ManagedProperties(w); got[4].Value != "991 992" {
		t.Fatalf("two groups: %+v", got)
	}
	if got := ManagedProperties(validSpec()); got != nil {
		t.Fatalf("an unbound spec: %+v", got)
	}
}

// The group is no part of a unit's identity: MatchBound accepts the same
// inspection with and without it, so a stop rebuilds the spec without
// reading root's inputs again. The fake keeps a copy of it.
func TestSupplementaryGroupsNotIdentity(t *testing.T) {
	w := bSpec(t, bLead(), unitid.Workload)
	st := bState(w)
	g := w
	g.SupplementaryGroups = []uint32{bGateGID}
	for what, s := range map[string]Spec{"without": w, "with": g} {
		if err := MatchBound(s, st, nil); err != nil {
			t.Errorf("%s a group: %v", what, err)
		}
	}

	f := NewFake(NewFakeClock(epoch0))
	h := bSpec(t, bLead(), unitid.Holder)
	bStart(t, f, h)
	bReady(t, f, g)
	if _, err := f.Start(context.Background(), g); err != nil {
		t.Fatal(err)
	}
	g.SupplementaryGroups[0] = 1 // the caller's slice, changed after the start
	specs := f.StartedSpecs()
	if len(specs) != 2 || !reflect.DeepEqual(specs[1].SupplementaryGroups, []uint32{bGateGID}) || specs[0].SupplementaryGroups != nil {
		t.Fatalf("started specs' groups: %v %v", specs[0].SupplementaryGroups, specs[1].SupplementaryGroups)
	}
}
