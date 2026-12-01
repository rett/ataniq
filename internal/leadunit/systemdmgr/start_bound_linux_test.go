package systemdmgr

import (
	"context"
	"errors"
	"testing"

	"ataniq/internal/leadunit"
)

// A bound spec is started at the system scope only, and a spec that is not
// bound at the user scope only. Each refusal wraps ErrScope and
// leadunit.ErrInvalidSpec, so a caller reads it as "nothing started", and no
// tool is run for it. startArgv refuses by itself, not only through Start.
func testBoundSpecScopeChecked(t *testing.T) {
	ctx := context.Background()
	f := newBoundFix(t)
	bound := []leadunit.Spec{f.leadHolder, f.leadWorkload, f.coordHolder, f.coordWorkload}
	// Specs that are not bound: a scratch lead's, and two with an m2 name.
	unbound := []leadunit.Spec{validSpec(), sysSpec(holderUnit, ""), sysSpec(workloadUnit, holderUnit)}
	refused := func(what string, err error) {
		t.Helper()
		if !errors.Is(err, ErrScope) || !errors.Is(err, leadunit.ErrInvalidSpec) {
			t.Errorf("%s: %v", what, err)
		}
	}

	for _, s := range bound {
		argv, err := startArgv(Scope{}, s, DefaultTimeout)
		refused("startArgv "+s.Unit, err)
		if argv != nil {
			t.Errorf("an argv for a bound spec at user scope: %q", argv)
		}
	}
	for _, s := range unbound {
		argv, err := startArgv(SystemScope(), s, DefaultTimeout)
		refused("startArgv "+s.Unit, err)
		if argv != nil {
			t.Errorf("an argv for an unbound spec at system scope: %q", argv)
		}
	}

	user := newRig(t)
	for _, s := range bound {
		st, err := user.m.Start(ctx, s)
		refused("user Start "+s.Unit, err)
		if st.Unit != "" {
			t.Errorf("a state: %+v", st)
		}
	}
	if n := len(user.run.recorded()); n != 0 {
		t.Fatalf("%d tool calls at user scope: %q", n, user.run.recorded())
	}

	sys := newSysRig(t)
	// (Start of a legacy name at system scope is refused by the name rule
	// first, see TestSystemScope/LegacyNameRefused.)
	for _, s := range unbound[1:] {
		st, err := sys.m.Start(ctx, s)
		refused("system Start "+s.Unit, err)
		if st.Unit != "" {
			t.Errorf("a state: %+v", st)
		}
	}
	sys.noCalls()

	// The scopes' own kinds of spec still start.
	if _, err := user.m.Start(ctx, validSpec()); err != nil {
		t.Fatalf("user: %v", err)
	}
	sys.show[f.leadHolder.Unit] = sysShow(sysProps(f.leadHolder.Unit))
	if _, err := sys.m.Start(ctx, f.leadHolder); err != nil {
		t.Fatalf("system: %v", err)
	}
}
