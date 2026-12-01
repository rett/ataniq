package command

import (
	"sync"
	"testing"
	"time"
)

// likeDeskControl answers as deskcontrol does when the window, the launch, the
// session and the view are good: turn-moved when the turn rule fails.
func likeDeskControl(in GateInput) GateVerdict {
	if !in.TurnHolds {
		return GateVerdict{Hold: ReasonTurnMoved}
	}
	return GateVerdict{Pass: true}
}

// wantHeadHeld requires BeginDispatch to hold the desk send id at the head
// for reason.
func (r *deskRig) wantHeadHeld(t *testing.T, to Target, id string, reason Reason, now time.Time) {
	t.Helper()
	_, err := r.m.BeginDispatch(to, now)
	if ref := wantRefusal(t, err, ReasonHeadHeld); ref.CommandID != id {
		t.Fatalf("head-held names %q, want %q", ref.CommandID, id)
	}
	wantHeldSend(t, r.m, id, reason)
}

// deliver runs the fence and the evidence of the dispatching command id.
func (r *deskRig) deliver(t *testing.T, id string, now time.Time) {
	t.Helper()
	mustFence(t, r.m, id, WrittenPasteAndEnter, OutcomeSubmitted, now)
	if err := r.m.ConfirmDelivery(id, "file:"+id, now); err != nil {
		t.Fatal(err)
	}
}

func init() {
	n4("HeldPerCommandOthersFlow", func(t *testing.T) {
		r := newDesk(t)
		r.send(t, "d1", deskP, 1, leadA, Turn{}, at(0))
		mustSubmit(t, r.m, "s1", Supervisor(), leadA, at(1))
		r.send(t, "e1", otherP, 1, leadA, Turn{}, at(2))
		r.gate.answer = func(in GateInput) GateVerdict {
			if in.Principal == deskP {
				return GateVerdict{Hold: ReasonSessionChanged}
			}
			return GateVerdict{Pass: true}
		}
		r.wantHeadHeld(t, leadA, "d1", ReasonSessionChanged, at(3))
		if d := mustBegin(t, r.m, leadA, at(4)); d.ID != "s1" {
			t.Fatalf("dispatched %s", d.ID)
		}
		tv := r.m.View().Targets[0]
		if tv.Held || tv.Frozen || len(tv.HeldSends) != 1 || tv.HeldSends[0].ID != "d1" {
			t.Fatalf("lead a: %+v", tv)
		}
		wantState(t, r.m, "e1", StateQueued)
		if len(r.gate.inputs) != 1 {
			t.Fatalf("the gate was asked %d times", len(r.gate.inputs))
		}
		r.deliver(t, "s1", at(5))
		if d := mustBegin(t, r.m, leadA, at(6)); d.ID != "e1" {
			t.Fatalf("dispatched %s", d.ID)
		}
	})

	n4("TwoQueuedSendsBothGo", func(t *testing.T) {
		r := newDesk(t)
		r.gate.answer = likeDeskControl
		r.observe(t, TurnStarted)
		busy, _ := r.m.Turn(leadA, launchA)
		r.send(t, "d1", deskP, 1, leadA, busy, at(0))
		r.send(t, "d2", deskP, 1, leadA, busy, at(1))
		r.observe(t, TurnEnded)
		mustBegin(t, r.m, leadA, at(2))
		mustFence(t, r.m, "d1", WrittenPasteAndEnter, OutcomeSubmitted, at(3))
		r.observe(t, TurnStarted, TurnEnded)
		if err := r.m.ConfirmDelivery("d1", "file:1", at(4)); err != nil {
			t.Fatal(err)
		}
		if d := mustBegin(t, r.m, leadA, at(5)); d.ID != "d2" {
			t.Fatalf("dispatched %s", d.ID)
		}
		if len(r.gate.inputs) != 2 || !r.gate.inputs[0].TurnHolds || !r.gate.inputs[1].TurnHolds {
			t.Fatalf("gate inputs %+v", r.gate.inputs)
		}
	})

	n4("ForeignTurnHolds", func(t *testing.T) {
		r := newDesk(t)
		r.gate.answer = likeDeskControl
		r.observe(t, TurnStarted)
		mustSubmit(t, r.m, "s1", Supervisor(), leadA, at(0))
		r.send(t, "d1", deskP, 1, leadA, Turn{InProgress: true}, at(1))
		r.observe(t, TurnEnded)
		mustBegin(t, r.m, leadA, at(2))
		mustFence(t, r.m, "s1", WrittenPasteAndEnter, OutcomeSubmitted, at(3))
		r.observe(t, TurnStarted, TurnEnded)
		if err := r.m.ConfirmDelivery("s1", "file:1", at(4)); err != nil {
			t.Fatal(err)
		}
		r.wantHeadHeld(t, leadA, "d1", ReasonTurnMoved, at(5))
		if in := r.gate.inputs; len(in) != 1 || in[0].TurnHolds {
			t.Fatalf("gate inputs %+v", in)
		}
	})

	n4("IdleAtAdmissionNoSlack", func(t *testing.T) {
		r := newDesk(t)
		r.gate.answer = likeDeskControl
		r.send(t, "d1", deskP, 1, leadA, Turn{}, at(0))
		r.observe(t, TurnStarted, TurnEnded)
		r.wantHeadHeld(t, leadA, "d1", ReasonTurnMoved, at(1))
	})

	n4("SessionChangedHolds", func(t *testing.T) {
		r := newDesk(t)
		r.send(t, "d1", deskP, 1, leadA, Turn{}, at(0))
		r.gate.verdict = GateVerdict{Hold: ReasonSessionChanged}
		r.wantHeadHeld(t, leadA, "d1", ReasonSessionChanged, at(1))
		if hs := heldSends(r.m.View())["lead:a"]; len(hs) != 1 || hs[0].Reason != ReasonSessionChanged {
			t.Fatalf("held list %+v", hs)
		}
		// Releasable under the same epoch, bound to the new session.
		b := bind(deskP, 1, leadA, "d1r")
		b.BoundSession = "8:key-2"
		r.mustRelease(t, "d1", "d1r", b, at(2))
		r.gate.verdict = GateVerdict{Pass: true}
		if d := mustBegin(t, r.m, leadA, at(3)); d.ID != "d1r" || r.gate.inputs[1].BoundSession != "8:key-2" {
			t.Fatalf("dispatched %s with %+v", d.ID, r.gate.inputs)
		}
	})

	n4("WitnessStaleHolds", func(t *testing.T) {
		r := newDesk(t)
		r.send(t, "d1", deskP, 1, leadA, Turn{}, at(0))
		r.gate.verdict = GateVerdict{Hold: ReasonWitnessStale}
		r.wantHeadHeld(t, leadA, "d1", ReasonWitnessStale, at(1))
		r.gate.verdict = GateVerdict{Pass: true}
		for i := 2; i < 6; i++ {
			if _, err := r.m.Tick(at(time.Duration(i) * time.Hour)); err != nil {
				t.Fatal(err)
			}
			_, err := r.m.BeginDispatch(leadA, at(time.Duration(i)*time.Hour))
			wantRefusal(t, err, ReasonQueueEmpty)
		}
		wantHeldSend(t, r.m, "d1", ReasonWitnessStale)
		if len(r.gate.inputs) != 1 {
			t.Fatalf("the gate was asked %d times", len(r.gate.inputs))
		}
	})

	n4("GateVerdictValidated", func(t *testing.T) {
		r := newDesk(t)
		r.send(t, "d1", deskP, 1, leadA, Turn{}, at(0))
		for _, v := range []GateVerdict{{Pass: true, Hold: ReasonTurnMoved}, {Hold: "nope"}, {}, {Hold: ReasonHeldExpired}} {
			r.gate.verdict = v
			before, n := snap(r.m), len(r.j.recs)
			_, err := r.m.BeginDispatch(leadA, at(1))
			wantRefusal(t, err, ReasonBadVerdict)
			sameSnap(t, "a bad verdict", before, snap(r.m))
			if len(r.j.recs) != n {
				t.Fatalf("verdict %+v was journaled", v)
			}
		}
		wantState(t, r.m, "d1", StateQueued)
		r.gate.verdict = GateVerdict{Pass: true}
		mustBegin(t, r.m, leadA, at(2))
	})

	n4("QueueHoldStillStopsDeskSends", func(t *testing.T) {
		r := newDesk(t)
		mustSubmit(t, r.m, "m1", Supervisor(), leadA, at(0))
		mustBegin(t, r.m, leadA, at(1))
		mustFence(t, r.m, "m1", WrittenPaste, OutcomeNotSubmitted, at(2))
		if _, err := r.m.Resolve(Resolution{ID: "m1", Decision: DecisionDrop, Operator: "alice"}, at(3)); err != nil {
			t.Fatal(err)
		}
		r.send(t, "d1", deskP, 1, leadA, Turn{}, at(4))
		if err := r.m.ConfirmDelivery("m1", "file:late", at(5)); err != nil {
			t.Fatal(err)
		}
		_, err := r.m.BeginDispatch(leadA, at(6))
		wantRefusal(t, err, ReasonQueueHeld)
		if len(r.gate.inputs) != 0 {
			t.Fatal("the gate was asked for a held queue")
		}
		wantState(t, r.m, "d1", StateQueued)
	})

	n4("CloseRacesDispatch", func(t *testing.T) {
		// (a) The gate passes, then the close comes: the send finishes.
		r := newDesk(t)
		r.send(t, "d1", deskP, 1, leadA, Turn{}, at(0))
		mustBegin(t, r.m, leadA, at(1))
		r.holdAll(t, deskP, 1, "", ReasonWindowClosed, at(2))
		r.deliver(t, "d1", at(3))
		wantState(t, r.m, "d1", StateDelivered)
		// (b) The close comes first: the send is held, the gate never asked.
		r = newDesk(t)
		r.send(t, "d1", deskP, 1, leadA, Turn{}, at(0))
		r.holdAll(t, deskP, 1, "", ReasonWindowClosed, at(1), "d1")
		_, err := r.m.BeginDispatch(leadA, at(2))
		wantRefusal(t, err, ReasonQueueEmpty)
		if len(r.gate.inputs) != 0 {
			t.Fatal("the gate was asked for a held send")
		}
		// (c) The close runs while the gate is inside the control mutex.
		for i := 0; i < 20; i++ {
			var machine, control sync.Mutex
			r := newDesk(t)
			r.send(t, "d1", deskP, 1, leadA, Turn{}, at(0))
			closed := false
			inside := make(chan struct{})
			var once sync.Once
			r.gate.mu = &control
			r.gate.answer = func(GateInput) GateVerdict {
				once.Do(func() { close(inside) })
				if closed {
					return GateVerdict{Hold: ReasonWindowClosed}
				}
				return GateVerdict{Pass: true}
			}
			done := make(chan error, 1)
			go func() {
				<-inside
				control.Lock()
				closed = true
				control.Unlock()
				machine.Lock()
				defer machine.Unlock()
				_, err := r.m.HoldSends(deskP, 1, "", ReasonWindowClosed, at(2))
				done <- err
			}()
			machine.Lock()
			_, berr := r.m.BeginDispatch(leadA, at(1))
			machine.Unlock()
			select {
			case err := <-done:
				if err != nil {
					t.Fatal(err)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("the close and the dispatch deadlocked")
			}
			machine.Lock()
			c, _ := r.m.Command("d1")
			machine.Unlock()
			switch {
			case berr == nil && c.State == StateDispatching:
			case berr != nil && c.State == StateHeld && c.Reason == ReasonWindowClosed:
			default:
				t.Fatalf("outcome %v, d1 %s %s", berr, c.State, c.Reason)
			}
		}
	})
}
