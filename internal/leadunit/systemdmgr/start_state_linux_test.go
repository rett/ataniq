package systemdmgr

import (
	"context"
	"errors"
	"testing"

	"ataniq/internal/leadunit"
)

// boundAnswer is what the system manager answers, after an accepted job, for
// the unit of a bound spec: a running transient unit with the spec's name,
// slice, user and parent, and systemd's own fragment file.
func boundAnswer(spec leadunit.Spec) map[string]string {
	return with(sysProps(spec.Unit),
		"Names", spec.Unit, "Slice", spec.Slice, "User", spec.User, "BindsTo", spec.Parent,
		"FragmentPath", leadunit.TransientFragmentPath(spec.Unit))
}

// TestSystemStartStateIsWhole is the production call path of a start at
// system scope: StartTransientUnit through busctl, then the one inspection
// through systemctl, both answered by the fake runner. The State that Start
// returns carries the system fields that inspection read, so that
// leadunit.MatchBound accepts the unit of a bound spec as it is, and refuses
// one whose answer differs from the spec. A State with empty Names (what Start
// returned before) is refused by MatchBound as unread.
func TestSystemStartStateIsWhole(t *testing.T) {
	ctx := context.Background()
	f := newBoundFix(t)
	for _, spec := range []leadunit.Spec{f.leadHolder, f.leadWorkload, f.coordHolder, f.coordWorkload} {
		r := newSysRig(t)
		r.show[spec.Unit] = sysShow(boundAnswer(spec))
		st, err := r.m.Start(ctx, spec)
		if err != nil {
			t.Fatalf("%s: %v", spec.Unit, err)
		}
		if len(r.run.fileCalls()) != 1 || len(r.run.recorded()) != 2 {
			t.Fatalf("%s: not the start and one inspection: %q", spec.Unit, r.run.recorded())
		}
		mustEqual(t, st.Names, []string{spec.Unit})
		if !st.Transient || st.Slice != spec.Slice || st.User != spec.User || st.Parent != spec.Parent ||
			st.FragmentPath != leadunit.TransientFragmentPath(spec.Unit) || st.SourcePath != "" || len(st.DropInPaths) != 0 {
			t.Fatalf("%s: %+v", spec.Unit, st)
		}
		if err := leadunit.MatchBound(spec, st, nil); err != nil {
			t.Fatalf("%s: the started unit does not match its spec: %v", spec.Unit, err)
		}
		// The inspection after the start and a later one agree.
		again, err := r.m.Inspect(ctx, spec.Unit)
		if err != nil {
			t.Fatal(err)
		}
		mustEqual(t, again, st)
	}

	// The fields are the manager's answer, not the spec's: an answer that
	// differs in one of them gives a State that MatchBound refuses.
	spec := f.coordHolder
	for what, over := range map[string][]string{
		"slice":    {"Slice", "other.slice"},
		"user":     {"User", "root"},
		"parent":   {"BindsTo", f.coordWorkload.Parent},
		"source":   {"SourcePath", "/etc/x"},
		"drop-in":  {"DropInPaths", dropIn},
		"fragment": {"FragmentPath", "/etc/systemd/system/x.service"},
	} {
		r := newSysRig(t)
		r.show[spec.Unit] = sysShow(with(boundAnswer(spec), over...))
		st, err := r.m.Start(ctx, spec)
		if err != nil {
			t.Fatalf("%s: %v", what, err)
		}
		if err := leadunit.MatchBound(spec, st, nil); !errors.Is(err, leadunit.ErrUnbound) {
			t.Errorf("%s: MatchBound %v", what, err)
		}
	}
}
