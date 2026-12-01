package leadlifecycle

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"ataniq/internal/leadregistry"
)

// An older-epoch unit of ours is signalled by Stop only when its epoch and
// intent are a launch the registry recorded and left pending or abandoned
// (N2 5.5). These are the scratch stop's paired cases; the positive case with
// no reopen is TestStopEndsAStaleUnitOfAnOlderEpoch.
func TestStopScratch(t *testing.T) {
	t.Run("UnrecordedOlderIntentZeroSignals", func(t *testing.T) {
		for _, reopen := range []bool{false, true} {
			name := "before a reopen"
			if reopen {
				name = "after a reopen"
			}
			t.Run(name, func(t *testing.T) {
				r := newRig(t)
				role := secondEpoch(r)
				e := r.mustStart(role)
				if e.Epoch != 2 {
					t.Fatalf("epoch %d", e.Epoch)
				}
				r.fake.Crash(unitOf(role))
				// A unit of ours of epoch 1 whose intent the registry never
				// recorded: a description any process of the user can make.
				noErr(t, r.fake.AddForeign(unitOf(role), "ataniq lead epoch=1 intent=never-recorded"))
				if reopen {
					r.restart()
				}
				signals := len(r.signalCalls())
				got, err := r.stop(role)
				isErr(t, err, ErrForeignUnit)
				isErr(t, err, ErrUnitLoaded)
				if got.Shown.State != leadregistry.StateUnknown || got.Shown.Reason.Code != "stale-unit" {
					t.Fatalf("entry %+v", got)
				}
				r.signalsSince(signals)
				r.auditClean()
			})
		}
	})
	t.Run("RecordedIntentSurvivesReopen", func(t *testing.T) {
		r := newRig(t)
		role := r.define("alpha")
		unit := unitOf(role)
		// Epoch 1: the start request is held on its way, the reply is lost,
		// and the window passes with nothing loaded.
		r.fake.LateNextStart(unit)
		_, err := r.start(role)
		isErr(t, err, ErrLaunchUncertain)
		first := r.get(role).Intent.ID
		r.advance(pastTheWindow)
		rep := r.reconcile()
		if rr, _ := rep.Find(role); rr.Action != ActionStopped {
			t.Fatalf("report %+v", rr)
		}
		// Epoch 2 runs and its holder dies.
		r.mustStart(role)
		r.fake.Crash(unit)
		rep = r.reconcile()
		if rr, _ := rep.Find(role); rr.Action != ActionEnded {
			t.Fatalf("report %+v", rr)
		}
		st, err := r.fake.LandLateStart(unit)
		noErr(t, err)
		if st.Epoch != 1 || st.Intent != first {
			t.Fatalf("landed %+v", st)
		}
		// The daemon dies and comes back: the recorded intent is still known.
		r.restart()
		e, err := r.stop(role)
		noErr(t, err)
		if e.Shown.State != leadregistry.StateStopped || e.Epoch != 2 {
			t.Fatalf("entry %+v", e)
		}
		if r.fake.Loaded(unit) || len(r.fake.Processes(unit)) != 0 {
			t.Fatal("the stale unit is still there")
		}
		got := signalsOf(r.signalCalls())
		if len(got) == 0 || got[0] != syscall.SIGTERM {
			t.Fatalf("signals %v", got)
		}
		for _, c := range r.signalCalls() {
			if c.Invocation != st.InvocationID {
				t.Fatalf("signal to invocation %s, want the stale unit's %s", c.Invocation, st.InvocationID)
			}
		}
		r.auditClean()
	})
	t.Run("V2NeverUsesDispatchIndex", func(t *testing.T) {
		r := newRig(t)
		// A scratch registry takes no launcher: the dispatch index and the
		// launcher are the managed registry's.
		_, err := New(Options{Registry: r.reg, Manager: r.aud, Launcher: LauncherFuncs{}, Preflight: r.pre, Holder: r.holder})
		isErr(t, err, ErrCrossMode)
		role := r.define("alpha")
		unit := unitOf(role)
		r.fake.LateNextStart(unit)
		_, err = r.start(role)
		isErr(t, err, ErrLaunchUncertain)
		r.advance(pastTheWindow)
		rep := r.reconcile()
		if rr, _ := rep.Find(role); rr.Action != ActionStopped {
			t.Fatalf("report %+v", rr)
		}
		r.mustStart(role)
		r.fake.Crash(unit)
		rep = r.reconcile()
		if rr, _ := rep.Find(role); rr.Action != ActionEnded {
			t.Fatalf("report %+v", rr)
		}
		_, err = r.fake.LandLateStart(unit)
		noErr(t, err)
		// The controller has no launcher and the stop needs none.
		if r.ctl.launch != nil || r.ctl.managed {
			t.Fatal("a scratch controller holds a launcher")
		}
		e, err := r.stop(role)
		noErr(t, err)
		if e.Shown.State != leadregistry.StateStopped {
			t.Fatalf("entry %+v", e)
		}
		if _, err := r.reg.Dispatches(role); !errors.Is(err, leadregistry.ErrCrossMode) {
			t.Fatalf("the dispatch index of a version 2 registry: %v, want ErrCrossMode", err)
		}
		journal, err := os.ReadFile(filepath.Join(r.dir, leadregistry.FileName))
		noErr(t, err)
		if bytes.Contains(journal, []byte(`"dispatch"`)) {
			t.Fatal("the version 2 journal holds a dispatch record")
		}
	})
}
