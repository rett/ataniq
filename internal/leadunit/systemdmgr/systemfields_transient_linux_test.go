package systemdmgr

import (
	"context"
	"testing"
)

// TestSystemFieldsTransient holds that an inspection at system scope reports
// whether the loaded unit is transient, from the Transient property that the
// State's own parse has already validated.
func TestSystemFieldsTransient(t *testing.T) {
	ctx := context.Background()
	r := newSysRig(t)

	// A loaded transient unit.
	r.set(sysProps(holderUnit))
	st, f, err := r.m.InspectSystem(ctx, holderUnit)
	if err != nil || !st.Loaded {
		t.Fatalf("transient: %+v %v", st, err)
	}
	if !f.Transient {
		t.Errorf("Transient=yes: Transient = false, want true")
	}

	// A loaded unit that a unit file made.
	r.set(with(sysProps(holderUnit), "Transient", "no"))
	st, f, err = r.m.InspectSystem(ctx, holderUnit)
	if err != nil || !st.Loaded {
		t.Fatalf("not transient: %+v %v", st, err)
	}
	if f.Transient {
		t.Errorf("Transient=no: Transient = true, want false")
	}

	// A unit that is not loaded is never reported transient, whatever the
	// manager says about the property.
	for _, v := range []string{"no", "yes"} {
		r.set(with(sysNotFound(holderUnit), "Transient", v))
		st, f, err = r.m.InspectSystem(ctx, holderUnit)
		if err != nil || st.Loaded {
			t.Fatalf("not loaded, Transient=%s: %+v %v", v, st, err)
		}
		if f.Transient {
			t.Errorf("not loaded, Transient=%s: Transient = true, want false", v)
		}
	}

	// Any other value of the property is refused before the fields are read.
	r.set(with(sysProps(holderUnit), "Transient", "maybe"))
	if _, f, err = r.m.InspectSystem(ctx, holderUnit); err == nil || f.Transient {
		t.Errorf("Transient=maybe: err = %v, Transient = %v", err, f.Transient)
	}
}
