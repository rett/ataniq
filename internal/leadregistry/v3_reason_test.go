package leadregistry

import (
	"bytes"
	"errors"
	"testing"
)

func init() {
	// A desk start whose recheck (b) fails after the home bound it is written
	// as its launch-begin and an abandoned outcome with the recheck's reason
	// (N4 2.6). Each reason is written and replays; with any other outcome it
	// is refused, writing nothing, and a crafted line with it is damage.
	v3("DeskRecheckReasons", func(t *testing.T) {
		reasons := []OutcomeReason{OutcomeReasonDeskLocked, OutcomeReasonWindowClosed, OutcomeReasonLaunchChanged}
		wantWords := map[OutcomeReason]string{
			OutcomeReasonDeskLocked:    "desk-locked",
			OutcomeReasonWindowClosed:  "window-closed",
			OutcomeReasonLaunchChanged: "launch-changed",
		}
		g := newV3Rig(t)
		a := lead(t, "alpha")
		g.define(a)
		for _, reason := range reasons {
			if string(reason) != wantWords[reason] {
				t.Fatalf("the reason %q is not the word the desk writes, %q", reason, wantWords[reason])
			}
			in := g.launch(a)
			// Any other outcome with the reason is refused and writes nothing.
			rev, _ := g.r.Revision()
			before, mode := fileState(t, g.dir)
			for _, o := range []Outcome{OutcomeLaunched, OutcomeAdopted, OutcomeFailed, OutcomeExpiredUnsent} {
				if _, err := g.r.RecordOutcomeWith(a, in.ID, in.Epoch, o, UnitEvidence{}, OutcomeOptions{Reason: reason}); !errors.Is(err, ErrInvalid) {
					t.Fatalf("%s with %s: %v, want ErrInvalid", reason, o, err)
				}
			}
			if got, _ := g.r.Revision(); got != rev {
				t.Fatalf("%s: a refused outcome moved the revision", reason)
			}
			wantUntouched(t, g.dir, before, mode)

			e := g.outcome(a, in, OutcomeAbandoned, reason)
			if e.Intent.Outcome != OutcomeAbandoned || e.Intent.OutcomeReason != reason {
				t.Fatalf("%s: intent %+v", reason, e.Intent)
			}
			want := snapshot(t, g.r)
			g.reopen()
			got := snapshot(t, g.r)
			if !sameEntries(got, want) || got[0].Intent.Outcome != OutcomeAbandoned || got[0].Intent.OutcomeReason != reason {
				t.Fatalf("%s: replay gives %+v", reason, got[0].Intent)
			}
		}

		// A line of another outcome with one of these reasons, chained
		// correctly, is damage on replay.
		in := g.launch(a)
		lines := journalLines(g.journal())
		for _, reason := range reasons {
			for _, o := range []Outcome{OutcomeLaunched, OutcomeFailed, OutcomeExpiredUnsent} {
				body := &outcomePayload{IntentID: in.ID, Epoch: in.Epoch, Outcome: o, Reason: reason}
				line := craftIn(t, true, lines, len(lines), uint64(len(lines)), kindLaunchOutcome, a, body)
				wantCorrupt(t, g.tryOpen(append(bytes.Join(lines, nil), line...)), len(lines)+1, string(reason)+" with "+string(o))
			}
			// The same line with the outcome abandoned replays.
			body := &outcomePayload{IntentID: in.ID, Epoch: in.Epoch, Outcome: OutcomeAbandoned, Reason: reason}
			line := craftIn(t, true, lines, len(lines), uint64(len(lines)), kindLaunchOutcome, a, body)
			if err := g.tryOpen(append(bytes.Join(lines, nil), line...)); err != nil {
				t.Fatalf("%s with abandoned, crafted: %v", reason, err)
			}
		}

		// They are notes of the managed registry: a scratch one refuses them.
		v2dir, self := instanceRegistry(t)
		v2 := openReg(t, v2dir)
		if err := v2.SetProjectAssignment("sample", self, ProjectVersion{}, true); err != nil {
			t.Fatal(err)
		}
		role := lead(t, "sample")
		okf(t)(v2.Define(role, ManagerAtaniq, goodProfile()))
		v2in, err := v2.BeginLaunch(role)
		if err != nil {
			t.Fatal(err)
		}
		for _, reason := range reasons {
			if _, err := v2.RecordOutcomeWith(role, v2in.ID, v2in.Epoch, OutcomeAbandoned, UnitEvidence{}, OutcomeOptions{Reason: reason}); !errors.Is(err, ErrCrossMode) {
				t.Fatalf("%s in version 2: %v", reason, err)
			}
		}
	})
}
