package leadregistry

import (
	"errors"
	"testing"

	"ataniq/internal/assignment"
	"ataniq/internal/leadrole"
)

// launchAs defines the role when it is not yet, begins a launch and records
// the outcome (none for a pending launch), and returns the launch.
func launchAs(t *testing.T, r *Registry, role leadrole.Role, outcome Outcome) assignment.LaunchID {
	t.Helper()
	if _, err := r.Get(role); errors.Is(err, ErrNoRole) {
		if _, err := r.Define(role, ManagerAtaniq, goodProfile()); err != nil {
			t.Fatal(err)
		}
	}
	in, err := r.BeginLaunch(role)
	if err != nil {
		t.Fatalf("BeginLaunch %s: %v", role, err)
	}
	if outcome != OutcomePending {
		if _, err := r.RecordOutcome(role, in.ID, in.Epoch, outcome, UnitEvidence{}); err != nil {
			t.Fatalf("RecordOutcome %s: %v", outcome, err)
		}
		// The role is stopped again, so that the next launch is admitted.
		if _, err := r.SetState(role, stopProof(in.Epoch)); err != nil {
			t.Fatalf("SetState: %v", err)
		}
	}
	return assignment.LaunchID{Epoch: in.Epoch, Intent: in.ID}
}

func wantLate(t *testing.T, r *Registry, role leadrole.Role, want ...assignment.LaunchID) {
	t.Helper()
	got, err := r.LateStarts(role)
	if err != nil {
		t.Fatalf("LateStarts %s: %v", role, err)
	}
	if len(got) != len(want) {
		t.Fatalf("LateStarts %s = %v, want %v", role, got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("LateStarts %s = %v, want %v", role, got, want)
		}
	}
}

func TestScratchLateStarts(t *testing.T) {
	t.Run("PendingAndAbandonedKept", func(t *testing.T) {
		r := openReg(t, regDir(t))
		role := lead(t, "alpha")
		a := launchAs(t, r, role, OutcomeAbandoned)
		wantLate(t, r, role, a)
		// A stopped role may be launched again; the second launch is pending.
		b := launchAs(t, r, role, OutcomePending)
		wantLate(t, r, role, a, b)
		if _, err := r.LateStarts(lead(t, "nowhere")); !errors.Is(err, ErrNoRole) {
			t.Fatalf("an undefined role: %v, want ErrNoRole", err)
		}
	})
	t.Run("LaunchedAndFailedNotKept", func(t *testing.T) {
		r := openReg(t, regDir(t))
		role := lead(t, "alpha")
		launchAs(t, r, role, OutcomeLaunched)
		wantLate(t, r, role)
		launchAs(t, r, role, OutcomeFailed)
		wantLate(t, r, role)
		launchAs(t, r, role, OutcomeAdopted)
		wantLate(t, r, role)
		c := launchAs(t, r, role, OutcomeAbandoned)
		wantLate(t, r, role, c)
		// A launch that is pending is taken out when it ends launched.
		d := launchAs(t, r, role, OutcomePending)
		wantLate(t, r, role, c, d)
		if _, err := r.RecordOutcome(role, d.Intent, d.Epoch, OutcomeLaunched, UnitEvidence{}); err != nil {
			t.Fatal(err)
		}
		wantLate(t, r, role, c)
	})
	t.Run("SurvivesReopen", func(t *testing.T) {
		dir := regDir(t)
		r, err := Open(dir, testOpts(1))
		if err != nil {
			t.Fatal(err)
		}
		role := lead(t, "alpha")
		a := launchAs(t, r, role, OutcomeAbandoned)
		launchAs(t, r, role, OutcomeLaunched)
		b := launchAs(t, r, role, OutcomePending)
		wantLate(t, r, role, a, b)
		if err := r.Close(); err != nil {
			t.Fatal(err)
		}
		r2 := openReg(t, dir)
		wantLate(t, r2, role, a, b)
	})
	t.Run("CoordinatorPerRole", func(t *testing.T) {
		r := openReg(t, regDir(t))
		ld := lead(t, "alpha")
		co := coord(t, "alpha", "feat")
		liveLead(t, r, ld)
		a := launchAs(t, r, co, OutcomeAbandoned)
		wantLate(t, r, co, a)
		wantLate(t, r, ld)
		if _, err := r.SetState(ld, StateChange{Epoch: 1, State: StateStopping, Evidence: EvidenceObservation, Reason: Reason{Code: "test"}}); err != nil {
			t.Fatal(err)
		}
		if _, err := r.SetState(ld, stopProof(1)); err != nil {
			t.Fatal(err)
		}
		l := launchAs(t, r, ld, OutcomeAbandoned)
		wantLate(t, r, ld, l)
		wantLate(t, r, co, a)
	})
	t.Run("ManagedRefused", func(t *testing.T) {
		g := newV3Rig(t)
		role := lead(t, "alpha")
		before := g.journal()
		rev, err := g.r.Revision()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := g.r.LateStarts(role); !errors.Is(err, ErrCrossMode) {
			t.Fatalf("LateStarts of a managed registry: %v, want ErrCrossMode", err)
		}
		after, err := g.r.Revision()
		if err != nil || after != rev || string(g.journal()) != string(before) {
			t.Fatalf("the managed journal changed: revision %d to %d (%v)", rev, after, err)
		}
	})
}
