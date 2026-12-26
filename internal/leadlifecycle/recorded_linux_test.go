package leadlifecycle

import (
	"context"
	"errors"
	"testing"

	"ataniq/internal/assignment"
	"ataniq/internal/leadregistry"
	"ataniq/internal/leadunit"
	"ataniq/internal/unitid"
)

// bothRun is a rig whose lead has both units loaded and observed.
func bothRun(t *testing.T) (*dRig, *dLaunch) {
	t.Helper()
	d := newDRig(t)
	role := dRole(t, "alpha", "")
	d.define(role)
	l := d.bind(role)
	d.run(l, sendOK)
	d.observe(l, unitid.Holder)
	d.request(l, unitid.Workload)
	d.send(l, unitid.Workload, sendOK)
	d.observe(l, unitid.Workload)
	return d, l
}

func TestRecordedUnits(t *testing.T) {
	// ask calls RecordedUnits and checks that it looked and did nothing else.
	ask := func(t *testing.T, d *dRig, l *dLaunch) error {
		t.Helper()
		rev, calls := d.revision(), d.fl.count()
		err := d.ctl.RecordedUnits(context.Background(), l.role, l.id)
		if d.revision() != rev {
			t.Fatal("the registry was written")
		}
		seen := map[string]int{}
		for _, c := range d.fl.calls[calls:] {
			switch c.op {
			case "launch":
			case "inspect":
				seen[c.name]++
			default:
				t.Fatalf("the launcher got a %s call", c.op)
			}
		}
		for name, n := range seen {
			if n != 1 {
				t.Fatalf("%s was inspected %d times", name, n)
			}
		}
		return err
	}
	// differs checks an answered "no".
	differs := func(t *testing.T, err error) {
		t.Helper()
		if !errors.Is(err, ErrUnitDiffers) || errors.Is(err, leadunit.ErrUnavailable) {
			t.Fatalf("got %v, want ErrUnitDiffers", err)
		}
	}
	both := []unitid.Purpose{unitid.Holder, unitid.Workload}

	t.Run("LoadedAndEqual", func(t *testing.T) {
		d, l := bothRun(t)
		noErr(t, ask(t, d, l))
		for _, p := range both {
			if n := len(d.fl.callsNaming(l.name(p))); n == 0 {
				t.Fatalf("the %s was not looked at", p)
			}
		}
		// The daemon that comes back asks from the stored entries.
		d.restart()
		noErr(t, ask(t, d, l))
	})

	for _, p := range both {
		// change makes the manager show the unit changed.
		change := func(d *dRig, l *dLaunch, edit func(*leadunit.State)) {
			d.fl.scramble = func(st leadunit.State) leadunit.State {
				if st.Unit == l.name(p) {
					edit(&st)
				}
				return st
			}
		}
		edits := []struct {
			name string
			edit func(*leadunit.State)
		}{
			{"OtherInvocation", func(st *leadunit.State) { st.InvocationID = "another" }},
			{"OtherControlGroup", func(st *leadunit.State) { st.ControlGroup += "/other" }},
			{"NoControlGroup", func(st *leadunit.State) { st.ControlGroup = "" }},
			{"OtherControlGroupIdentity", func(st *leadunit.State) { st.ControlGroupID = "another" }},
			{"NoControlGroupIdentity", func(st *leadunit.State) { st.ControlGroupID = "" }},
			{"AnotherName", func(st *leadunit.State) { st.Names = append(st.Names, "alias.service") }},
		}
		for _, e := range edits {
			t.Run(e.name+"/"+string(p), func(t *testing.T) {
				d, l := bothRun(t)
				change(d, l, e.edit)
				differs(t, ask(t, d, l))
			})
		}
		t.Run("Gone/"+string(p), func(t *testing.T) {
			d, l := bothRun(t)
			d.fake.Crash(l.name(p))
			differs(t, ask(t, d, l))
		})
		t.Run("Refused/"+string(p), func(t *testing.T) {
			d, l := bothRun(t)
			d.fl.refuseUnbound("inspect", l.name(p))
			differs(t, ask(t, d, l))
		})
	}

	t.Run("NotObserved", func(t *testing.T) {
		d := newDRig(t)
		role := dRole(t, "alpha", "")
		d.define(role)
		l, _ := d.started(role)
		differs(t, ask(t, d, l))
	})

	t.Run("AnotherLaunch", func(t *testing.T) {
		d, l := bothRun(t)
		calls := d.fl.count()
		err := d.ctl.RecordedUnits(context.Background(), l.role, assignment.LaunchID{Epoch: l.id.Epoch + 1, Intent: l.id.Intent})
		differs(t, err)
		if d.fl.count() != calls {
			t.Fatal("the launcher was asked for a launch the registry does not hold")
		}
	})

	t.Run("LauncherAway", func(t *testing.T) {
		d, l := bothRun(t)
		d.fl.setUnavailable("inspect", -1)
		err := ask(t, d, l)
		if !errors.Is(err, leadunit.ErrUnavailable) || errors.Is(err, ErrUnitDiffers) {
			t.Fatalf("got %v, want ErrUnavailable and no answer about the units", err)
		}
		// Nothing is kept of the failure: the next question is a new one.
		d.fl.setUnavailable("inspect", 0)
		noErr(t, ask(t, d, l))
	})

	t.Run("ScratchRegistryRefused", func(t *testing.T) {
		r := newRig(t)
		isErr(t, r.ctl.RecordedUnits(context.Background(), dRole(t, "alpha", ""), assignment.LaunchID{Epoch: 1, Intent: "x"}), ErrCrossMode)
	})
}

func TestWithRole(t *testing.T) {
	d, l := bothRun(t)
	held, free := make(chan struct{}), make(chan struct{})
	first := make(chan error, 1)
	go func() {
		first <- d.ctl.WithRole(context.Background(), l.role, func() error { close(held); <-free; return leadregistry.ErrClosed })
	}()
	<-held
	ctx, cancel := context.WithCancel(context.Background())
	second := make(chan error, 1)
	go func() {
		second <- d.ctl.WithRole(ctx, l.role, func() error { t.Error("ran while the role's lock was held"); return nil })
	}()
	noErr(t, d.ctl.WithRole(context.Background(), dRole(t, "beta", ""), func() error { return nil }))
	cancel()
	isErr(t, <-second, context.Canceled)
	close(free)
	isErr(t, <-first, leadregistry.ErrClosed)
	noErr(t, d.ctl.WithRole(context.Background(), l.role, func() error { return nil }))
}
