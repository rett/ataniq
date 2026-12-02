package systemdmgr

import (
	"context"
	"errors"
	"testing"

	"ataniq/internal/leadunit"
)

// TestSystemScopeBindsToNotOneServiceRefused: at system scope a loaded unit
// whose BindsTo is not empty and not exactly one service unit name gives no
// State. Read as an empty Parent, a lead's holder (which must be bound to
// nothing) with such a list would pass leadunit.MatchBound. Inspect,
// InspectSystem and the inspection of Start refuse it alike; Start reports a
// lost reply, since the job was accepted. No BindsTo and exactly one service
// unit still inspect, and the user scope keeps reading such a list as no
// parent (TestInspectReadsTheParentFromBindsTo).
func TestSystemScopeBindsToNotOneServiceRefused(t *testing.T) {
	ctx := context.Background()
	f := newBoundFix(t)
	lead := f.leadHolder
	for name, v := range map[string]string{
		"two services":  f.leadHolder.Unit + " " + f.coordHolder.Unit,
		"not a service": "dev-sda.device",
		"a socket":      "ataniq.socket",
		"a dash first":  "-x.service",
		"padded":        " " + f.coordHolder.Unit,
		"trailing":      f.coordHolder.Unit + " ",
	} {
		r := newSysRig(t)
		r.show[lead.Unit] = sysShow(with(boundAnswer(lead), "BindsTo", v))
		if st, err := r.m.Inspect(ctx, lead.Unit); err == nil || st.Unit != "" {
			t.Errorf("%s: Inspect %+v %v", name, st, err)
		}
		if st, fl, err := r.m.InspectSystem(ctx, lead.Unit); err == nil || st.Unit != "" || len(fl.Names) != 0 {
			t.Errorf("%s: InspectSystem %+v %v", name, st, err)
		}
		st, err := r.m.Start(ctx, lead)
		if !errors.Is(err, leadunit.ErrReplyLost) || st.Unit != "" {
			t.Errorf("%s: Start %+v %v", name, st, err)
		}
	}

	// Bound to nothing, and bound to exactly one service unit, still inspect.
	for _, spec := range []leadunit.Spec{f.leadHolder, f.coordHolder} {
		r := newSysRig(t)
		r.show[spec.Unit] = sysShow(boundAnswer(spec))
		st, err := r.m.Inspect(ctx, spec.Unit)
		if err != nil || st.Parent != spec.Parent {
			t.Fatalf("%s: %+v %v", spec.Unit, st, err)
		}
	}
}
