package systemdmgr

import (
	"testing"

	"ataniq/internal/leadunit"
)

// TestWithSystemFields holds that withSystemFields, the one copy of the system
// fields into a State (the launcher keeps none of its own), copies every field
// of the answer, leaves the rest of the State as it was, and shares no slice
// with the answer.
func TestWithSystemFields(t *testing.T) {
	st := leadunit.State{Unit: holderUnit, Loaded: true, Active: leadunit.ActiveActive, InvocationID: inv1,
		ControlGroup: sysCg, ControlGroupID: "1:2:0", MainPID: 7, BootID: "boot", Parent: "ataniq-p.service"}
	f := SystemFields{Names: []string{holderUnit}, Transient: true, FragmentPath: leadunit.TransientFragmentPath(holderUnit),
		SourcePath: "/etc/x", DropInPaths: []string{dropIn}, Slice: sysSlice, User: sysUser}
	got := withSystemFields(st, f)

	want := st
	want.Names = []string{holderUnit}
	want.Transient = true
	want.FragmentPath = f.FragmentPath
	want.SourcePath = "/etc/x"
	want.DropInPaths = []string{dropIn}
	want.Slice = sysSlice
	want.User = sysUser
	mustEqual(t, got, want)

	f.Names[0], f.DropInPaths[0] = "changed", "changed"
	if got.Names[0] != holderUnit || got.DropInPaths[0] != dropIn {
		t.Errorf("the State shares a slice of the answer: %+v", got)
	}
}
