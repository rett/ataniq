//go:build linux && !ataniq_devlaunch

package leaddaemon

import (
	"context"
	"errors"
	"testing"

	"ataniq/internal/activation"
)

func TestDevLifecyclePreflightOff(t *testing.T) {
	t.Run("RefusesEveryBoundStart", func(t *testing.T) {
		r := newMRRig(t)
		role := r.define("alpha")
		e, err := r.reg.Get(role)
		if err != nil {
			t.Fatal(err)
		}
		reads := 0
		d := &managedDrive{readActivation: func() activation.State { reads++; return activation.State{} }}
		m := &managedDaemon{}
		for _, drive := range []*managedDrive{nil, d} {
			p := m.lifecyclePreflight(drive)
			if _, ok := p.(refusePreflight); !ok {
				t.Fatalf("preflight is %T", p)
			}
			if err := p.Check(context.Background(), role, e); !errors.Is(err, ErrNotAvailable) {
				t.Fatalf("preflight answered %v", err)
			}
		}
		if reads != 0 {
			t.Fatalf("waiver read %d times", reads)
		}
	})
}
