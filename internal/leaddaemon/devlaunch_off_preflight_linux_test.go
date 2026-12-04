//go:build linux && !ataniq_devlaunch

package leaddaemon

import (
	"context"
	"errors"
	"maps"
	"slices"
	"testing"

	"ataniq/internal/activation"
	"ataniq/internal/homegate"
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

	t.Run("ComposedRootGrantStopsBeforeBind", func(t *testing.T) {
		r := newMRRig(t)
		role := r.define("alpha")
		x := newMRRun(t, r)
		withDrive(x, func() ([]byte, error) { return []byte("2"), nil })
		rechecks := 0
		x.cfg.DeskRecheck = func(context.Context, StartGrant) error { rechecks++; return nil }
		x.home.rows = []homegate.SnapshotRow{mrRow(t, r, "alpha")}
		w := &mrWitness{}
		w.sess.SessionKeyID, w.sess.Fence = x.home.session()
		x.cfg.Home.Witness = w
		m := x.start()
		x.firstSleep()
		if m.drive.life != driveLifecycle(m.ctl) {
			t.Fatal("drive lost the composed controller")
		}
		kinds, names := x.broker.counts()
		g := r.rootGrant("alpha")
		res := m.drive.Drive(context.Background(), g, m.starter.startRechecks(g))
		wantResult(t, res, resultNotDone, codeDriveLaunchRefused)
		if rechecks != 0 || x.home.binds.Load() != 0 {
			t.Fatalf("rechecks %d, home binds %d", rechecks, x.home.binds.Load())
		}
		if now, asked := x.broker.counts(); !maps.Equal(now, kinds) || !slices.Equal(asked, names) {
			t.Fatalf("launcher calls changed from %v %v to %v %v", kinds, names, now, asked)
		}
		if e, err := m.reg.Get(role); err != nil || e.Intent != nil {
			t.Fatalf("intent = %+v, error %v", e.Intent, err)
		}
	})
}
