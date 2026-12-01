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
}
