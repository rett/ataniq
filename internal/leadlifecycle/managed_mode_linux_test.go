package leadlifecycle

import (
	"context"
	"testing"

	"ataniq/internal/leadregistry"
	"ataniq/internal/leadunit"
)

// The registry's header version picks the mode of a controller, and nothing
// mixes the two: a managed one is built on a launcher and no manager, a
// scratch one on a manager and no launcher.
func TestManagedMode(t *testing.T) {
	t.Run("NewRefusesCrossMode", func(t *testing.T) {
		d := newDRig(t)
		r := newRig(t)
		fake := leadunit.NewFake(leadunit.NewFakeClock(t0))
		base := func(reg *leadregistry.Registry) Options {
			return Options{Registry: reg, Preflight: &fakePreflight{}, Holder: &fakeHolder{}}
		}
		cases := []struct {
			name string
			opts Options
		}{
			{"a managed registry without a launcher", base(d.reg)},
			{"a managed registry with a manager", func() Options { o := base(d.reg); o.Launcher, o.Manager = d.fl, fake; return o }()},
			{"a managed registry with a manager and no launcher", func() Options { o := base(d.reg); o.Manager = fake; return o }()},
			{"a scratch registry with a launcher", func() Options { o := base(r.reg); o.Manager, o.Launcher = fake, d.fl; return o }()},
			{"a scratch registry with a launcher and no manager", func() Options { o := base(r.reg); o.Launcher = d.fl; return o }()},
		}
		for _, c := range cases {
			t.Run(c.name, func(t *testing.T) {
				ctl, err := New(c.opts)
				if err == nil || ctl != nil {
					t.Fatalf("New built a controller: %v", err)
				}
				isErr(t, err, ErrCrossMode)
				isErr(t, err, leadregistry.ErrCrossMode)
			})
		}
		// The two modes that are meant build.
		o := base(r.reg)
		o.Manager = fake
		if _, err := New(o); err != nil {
			t.Fatalf("a scratch registry with a manager and no launcher: %v", err)
		}
		o = base(d.reg)
		o.Launcher = d.fl
		if _, err := New(o); err != nil {
			t.Fatalf("a managed registry with a launcher and no manager: %v", err)
		}
		// A scratch registry still needs its manager.
		if _, err := New(base(r.reg)); err == nil {
			t.Fatal("a scratch registry with no manager built a controller")
		}
	})
	t.Run("OtherOpsRefused", func(t *testing.T) {
		d := newDRig(t)
		lead := dRole(t, "alpha", "")
		coord := dRole(t, "alpha", "feat")
		d.define(lead)
		d.define(coord)
		d.bind(lead)
		rev, calls := d.revision(), d.fl.count()
		ctx := context.Background()
		ops := map[string]func() error{
			"Start":        func() error { _, err := d.ctl.Start(ctx, lead); return err },
			"StartAt":      func() error { _, err := d.ctl.StartAt(ctx, lead, leadregistry.ProjectVersion{}); return err },
			"SettleLaunch": func() error { _, err := d.ctl.SettleLaunch(ctx, lead); return err },
			"MarkStalled":  func() error { _, err := d.ctl.MarkStalled(ctx, coord, "stuck"); return err },
			"ClearStalled": func() error { _, err := d.ctl.ClearStalled(ctx, coord); return err },
		}
		for name, op := range ops {
			t.Run(name, func(t *testing.T) {
				isErr(t, op(), ErrManagedNotBuilt)
			})
		}
		if got := d.revision(); got != rev {
			t.Fatalf("the registry changed: revision %d, was %d", got, rev)
		}
		if got := d.fl.count(); got != calls {
			t.Fatalf("the launcher was called %d times, was %d", got, calls)
		}
		if n := len(d.fake.Calls()); n != 0 {
			t.Fatalf("the manager was called %d times", n)
		}
		if d.pre.calls != 0 || d.hold.calls != 0 {
			t.Fatalf("the preflight (%d) or the holder command (%d) was asked", d.pre.calls, d.hold.calls)
		}
	})
}
