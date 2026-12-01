package leadlifecycle

import (
	"context"
	"strings"
	"testing"

	"ataniq/internal/leadregistry"
)

func TestManagedStart(t *testing.T) {
	ctx := context.Background()

	t.Run("NoHomeRefused", func(t *testing.T) {
		d := newDRig(t)
		role := dRole(t, "alpha", "")
		d.define(role)
		rev := d.revision()
		_, err := d.ctl.StartBound(ctx, BoundStart{Role: role, RequestID: strings.Repeat("ab", 16)})
		isErr(t, err, ErrManagedNotBuilt)
		if d.revision() != rev || d.fl.count() != 0 || d.pre.calls != 0 {
			t.Fatal("a refused start read or wrote")
		}
	})

	t.Run("ScratchRefusesHome", func(t *testing.T) {
		r := newRig(t)
		_, err := New(Options{Registry: r.reg, Manager: r.fake, Preflight: &fakePreflight{}, Holder: &fakeHolder{}, Home: &fakeHome{}})
		isErr(t, err, ErrCrossMode)
		isErr(t, err, leadregistry.ErrCrossMode)
		role := r.define("alpha")
		rev := r.revision()
		_, err = r.ctl.StartBound(ctx, BoundStart{Role: role, RequestID: strings.Repeat("ab", 16)})
		isErr(t, err, ErrCrossMode)
		if r.revision() != rev || len(r.fake.Calls()) != 0 {
			t.Fatal("a refused start read or wrote")
		}
	})
}
