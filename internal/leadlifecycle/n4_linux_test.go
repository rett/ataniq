package leadlifecycle

import (
	"context"
	"errors"
	"testing"

	"ataniq/internal/leadregistry"
	"ataniq/internal/unitid"
)

// The N4 cases of the bound start and the stop by launch ID (J5,
// lifecycle-bound-start).
func TestN4(t *testing.T) {
	// A recheck after the bind that fails still writes the record's
	// launch-begin, then closes it abandoned with the recheck's reason, and
	// nothing reaches the launcher (J-M7).
	t.Run("RecheckFailsAbandons", func(t *testing.T) {
		for _, c := range []struct {
			name string
			err  error
			want leadregistry.OutcomeReason
		}{
			{"desk-locked", RecheckFailure{Reason: leadregistry.OutcomeReasonDeskLocked}, leadregistry.OutcomeReasonDeskLocked},
			{"window-closed", RecheckFailure{Reason: leadregistry.OutcomeReasonWindowClosed}, leadregistry.OutcomeReasonWindowClosed},
			{"launch-changed", &RecheckFailure{Reason: leadregistry.OutcomeReasonLaunchChanged}, leadregistry.OutcomeReasonLaunchChanged},
			{"another reason", RecheckFailure{Reason: leadregistry.OutcomeReasonNeverSent}, ""},
			{"a plain error", errors.New("the card changed"), ""},
		} {
			t.Run(c.name, func(t *testing.T) {
				m := newMRig(t)
				role := dRole(t, "alpha", "")
				m.define(role)
				req := m.req(role)
				req.AfterBind = func(context.Context) error { return c.err }
				e, err := m.start(req)
				isErr(t, err, ErrRecheck)
				isErr(t, err, ErrStartFailed)
				isErr(t, err, c.err)
				l := m.launchOf(m.home.last())
				if n := len(m.journalLines(`"kind":"launch-begin"`, l.id.Intent)); n != 1 {
					t.Fatalf("%d launch-begin lines of the launch, want 1", n)
				}
				m.wantUnsent(e, l, leadregistry.OutcomeAbandoned, c.want)
				m.wantStage(l, unitid.Workload, leadregistry.StageBound)
				m.wantNoLauncher(0)
				if m.home.counts()[1] != 0 || m.src.count() != 0 {
					t.Fatal("a start whose recheck failed was checked or admitted")
				}
			})
		}
	})

	// A stop by the full launch ID needs no snapshot: the home and the live
	// source fail the test if they are asked anything (N1 2.4, J-M4).
	t.Run("StopByLaunchIDNoSnapshot", func(t *testing.T) {
		m := newMRig(t)
		role := dRole(t, "alpha", "")
		m.define(role)
		l, _ := m.mustLaunch(role)
		m.home.mu.Lock()
		m.home.forbid = true
		m.home.mu.Unlock()
		m.src.mu.Lock()
		m.src.forbid = true
		m.src.mu.Unlock()
		e, err := m.stopLaunch(role, l.id)
		noErr(t, err)
		m.wantStage(l, unitid.Holder, leadregistry.StageGone)
		wantStopped(t, e, l.name(unitid.Holder))
	})

	// Neither Stop nor StopLaunch reads the live source or enters the
	// admission boundary (J-M4).
	t.Run("StopNeverAdmits", func(t *testing.T) {
		m := newMRig(t)
		role := dRole(t, "alpha", "")
		m.define(role)
		cb := &countingBoundary{inner: m.ctl.boundary}
		m.ctl.boundary = cb
		m.mustLaunch(role)
		if cb.count() != 1 || m.src.count() != 1 {
			t.Fatalf("the start entered the boundary %d times and read the source %d times, want once each", cb.count(), m.src.count())
		}
		if _, err := m.stop(role); err != nil {
			t.Fatal(err)
		}
		l, _ := m.mustLaunch(role)
		entries, reads := cb.count(), m.src.count()
		e, err := m.stopLaunch(role, l.id)
		noErr(t, err)
		wantStopped(t, e)
		if cb.count() != entries || m.src.count() != reads || entries != 2 || reads != 2 {
			t.Fatalf("the stops entered the boundary %d times and read the source %d times; the two starts made %d and %d",
				cb.count()-2, m.src.count()-2, entries, reads)
		}
	})
}
