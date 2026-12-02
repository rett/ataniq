package leadregistry

import (
	"bytes"
	"errors"
	"testing"

	"ataniq/internal/leadrole"
)

// boundScenario writes, in this order: alpha's first launch (closed abandoned
// never-sent), beta's first launch (closed failed), alpha's second launch
// (pending). It returns the three bindings in journal order.
func boundScenario(g *v3Rig) [][]byte {
	g.t.Helper()
	a, b := lead(g.t, "alpha"), lead(g.t, "beta")
	g.define(a)
	g.define(b)
	var lines [][]byte
	launch := func(role leadrole.Role) Intent {
		line := g.next(role)
		in, err := g.r.BeginLaunchBound(role, line)
		if err != nil {
			g.t.Fatalf("BeginLaunchBound(%s): %v", role, err)
		}
		lines = append(lines, line)
		return in
	}
	in := launch(a)
	g.outcome(a, in, OutcomeAbandoned, OutcomeReasonNeverSent)
	in = launch(b)
	g.outcome(b, in, OutcomeFailed, "")
	launch(a)
	return lines
}

// wantBound fails the test unless the registry lists the lines with these
// outcomes and reasons, in order.
func wantBound(t *testing.T, r *Registry, lines [][]byte, outcomes []Outcome, reasons []OutcomeReason) []BoundLaunch {
	t.Helper()
	got, err := r.BoundLaunches()
	if err != nil {
		t.Fatalf("BoundLaunches: %v", err)
	}
	if len(got) != len(lines) {
		t.Fatalf("%d launches listed, want %d", len(got), len(lines))
	}
	for i, l := range got {
		if !bytes.Equal(l.Line, lines[i]) || l.Line[len(l.Line)-1] != '\n' {
			t.Fatalf("launch %d: not the binding the registry was given", i)
		}
		if l.Outcome != outcomes[i] || l.Reason != reasons[i] {
			t.Fatalf("launch %d: outcome %q reason %q, want %q %q", i, l.Outcome, l.Reason, outcomes[i], reasons[i])
		}
	}
	return got
}

func TestRegistryV3BoundLaunches(t *testing.T) {
	t.Run("EveryLaunchBeginInOrder", func(t *testing.T) {
		g := newV3Rig(t)
		if got, err := g.r.BoundLaunches(); err != nil || len(got) != 0 {
			t.Fatalf("an empty registry lists %d launches: %v", len(got), err)
		}
		lines := boundScenario(g)
		got := wantBound(t, g.r, lines, []Outcome{OutcomeAbandoned, OutcomeFailed, ""},
			[]OutcomeReason{OutcomeReasonNeverSent, "", ""})
		roles := []string{"alpha/lead", "beta/lead", "alpha/lead"}
		for i, l := range got {
			if l.Role.String() != roles[i] {
				t.Fatalf("launch %d: role %s, want %s", i, l.Role, roles[i])
			}
		}
	})

	t.Run("OutcomeAndReasonOfEach", func(t *testing.T) {
		g := newV3Rig(t)
		lines := boundScenario(g)
		a := lead(t, "alpha")
		e, err := g.r.Get(a)
		if err != nil {
			t.Fatal(err)
		}
		// The pending launch gets its outcome: only its entry moves.
		g.outcome(a, *e.Intent, OutcomeAbandoned, OutcomeReasonWindowClosed)
		wantBound(t, g.r, lines, []Outcome{OutcomeAbandoned, OutcomeFailed, OutcomeAbandoned},
			[]OutcomeReason{OutcomeReasonNeverSent, "", OutcomeReasonWindowClosed})
		// A refused outcome changes nothing listed.
		if _, err := g.r.RecordOutcomeWith(a, e.Intent.ID, e.Intent.Epoch, OutcomeLaunched, UnitEvidence{}, OutcomeOptions{}); err == nil {
			t.Fatal("a second outcome was taken")
		}
		wantBound(t, g.r, lines, []Outcome{OutcomeAbandoned, OutcomeFailed, OutcomeAbandoned},
			[]OutcomeReason{OutcomeReasonNeverSent, "", OutcomeReasonWindowClosed})
	})

	t.Run("SameAfterReopen", func(t *testing.T) {
		g := newV3Rig(t)
		lines := boundScenario(g)
		before, err := g.r.BoundLaunches()
		if err != nil {
			t.Fatal(err)
		}
		g.reopen()
		after := wantBound(t, g.r, lines, []Outcome{OutcomeAbandoned, OutcomeFailed, ""},
			[]OutcomeReason{OutcomeReasonNeverSent, "", ""})
		for i := range before {
			if before[i].Role != after[i].Role || !bytes.Equal(before[i].Line, after[i].Line) ||
				before[i].Outcome != after[i].Outcome || before[i].Reason != after[i].Reason {
				t.Fatalf("launch %d differs after a reopen", i)
			}
		}
	})

	t.Run("ScratchRegistryRefused", func(t *testing.T) {
		dir, _ := instanceRegistry(t)
		r, err := Open(dir, Options{})
		if err != nil {
			t.Fatal(err)
		}
		defer r.Close()
		if got, err := r.BoundLaunches(); !errors.Is(err, ErrCrossMode) || got != nil {
			t.Fatalf("a scratch registry: %d launches, %v", len(got), err)
		}
		g := newV3Rig(t)
		g.r.Close()
		if _, err := g.r.BoundLaunches(); !errors.Is(err, ErrClosed) {
			t.Fatalf("a closed registry: %v", err)
		}
	})

	t.Run("CopiesNotShared", func(t *testing.T) {
		g := newV3Rig(t)
		lines := boundScenario(g)
		got, err := g.r.BoundLaunches()
		if err != nil {
			t.Fatal(err)
		}
		for i := range got {
			got[i].Line[0] ^= 0xff
			got[i].Outcome = OutcomeLaunched
		}
		wantBound(t, g.r, lines, []Outcome{OutcomeAbandoned, OutcomeFailed, ""},
			[]OutcomeReason{OutcomeReasonNeverSent, "", ""})
	})
}
