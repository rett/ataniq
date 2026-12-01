package command

import (
	"testing"
	"time"
)

// launchA is the launch of lead a in the bindings of these tests.
var launchA = bind(deskP, 1, leadA, "x").Launch

func (r *deskRig) observe(t *testing.T, evs ...TurnEvent) {
	t.Helper()
	for _, ev := range evs {
		if err := r.m.ObserveTurn(leadA, launchA, ev); err != nil {
			t.Fatal(err)
		}
	}
}

func (r *deskRig) wantTurn(t *testing.T, want Turn) {
	t.Helper()
	if got, ok := r.m.Turn(leadA, launchA); !ok || got != want {
		t.Fatalf("Turn = %+v %v, want %+v", got, ok, want)
	}
}

// holds is the turn rule's verdict for the desk send id.
func (r *deskRig) holds(id string) bool { return r.m.turnHolds(r.m.cmds[id]) }

func init() {
	n4("MissedTurnEventsFailClosed", func(t *testing.T) {
		// An end with no start counts a foreign turn.
		r := newDesk(t)
		r.send(t, "d1", deskP, 1, leadA, Turn{}, at(0))
		r.observe(t, TurnEnded)
		r.wantTurn(t, Turn{Completed: 1})
		if r.holds("d1") {
			t.Fatal("a turn with a missed start did not count as foreign")
		}
		// A start during a turn ends the earlier one, which counts.
		r = newDesk(t)
		r.observe(t, TurnStarted)
		r.send(t, "d1", deskP, 1, leadA, Turn{InProgress: true}, at(0))
		r.observe(t, TurnStarted)
		r.wantTurn(t, Turn{Completed: 1, InProgress: true})
		if !r.holds("d1") {
			t.Fatal("the turn in progress at admission is not excused")
		}
		r.observe(t, TurnEnded)
		if r.holds("d1") {
			t.Fatal("the turn after a missed end is not foreign")
		}
		// A turn the log no longer holds counts against the send, and the
		// gate then holds it.
		same := &command{target: leadA, desk: &deskInfo{b: bind(deskP, 1, leadA, "d0")}}
		for _, n := range []int{maxTurnLog - 1, maxTurnLog} {
			r = newDesk(t)
			r.gate.answer = likeDeskControl
			r.observe(t, TurnStarted)
			r.send(t, "d1", deskP, 1, leadA, Turn{InProgress: true}, at(1))
			r.observe(t, TurnEnded)
			for i := 0; i < n; i++ {
				r.m.noteEnter(same)
				r.observe(t, TurnStarted, TurnEnded)
			}
			if got, want := r.holds("d1"), n < maxTurnLog; got != want {
				t.Fatalf("after %d desk turns the rule says %v", n, got)
			}
		}
		r.wantHeadHeld(t, leadA, "d1", ReasonTurnMoved, at(2))
		// Another launch starts a new count; a bad launch changes nothing.
		if err := r.m.ObserveTurn(leadA, "launch-a-2", TurnStarted); err != nil {
			t.Fatal(err)
		}
		if got, ok := r.m.Turn(leadA, "launch-a-2"); !ok || got != (Turn{InProgress: true}) {
			t.Fatalf("Turn at the new launch = %+v %v", got, ok)
		}
		if _, ok := r.m.Turn(leadA, launchA); ok || r.holds("d1") {
			t.Fatal("the old launch still counts")
		}
		if err := r.m.ObserveTurn(leadA, "a b", TurnEnded); err == nil {
			t.Fatal("a bad launch was taken")
		}
		if got, _ := r.m.Turn(leadA, "launch-a-2"); got != (Turn{InProgress: true}) {
			t.Fatalf("a bad launch changed the turn: %+v", got)
		}
	})

	n4("OtherInputMakesNextTurnForeign", func(t *testing.T) {
		for _, other := range []bool{false, true} {
			r := newDesk(t)
			r.send(t, "d1", deskP, 1, leadA, Turn{}, at(0))
			r.send(t, "d2", deskP, 1, leadA, Turn{}, at(1))
			submitted(t, r.m, leadA, at(2))
			if other {
				r.m.NoteOtherInput(leadA)
			}
			r.observe(t, TurnStarted, TurnEnded)
			if got := r.holds("d2"); got == other {
				t.Fatalf("other input %v: the rule says %v", other, got)
			}
		}
		// A supervisor command's Enter makes the next turn foreign too.
		r := newDesk(t)
		r.send(t, "d1", deskP, 1, leadA, Turn{}, at(0))
		mustSubmit(t, r.m, "m1", Supervisor(), leadA, at(time.Second))
		submitted(t, r.m, leadA, at(2*time.Second))
		if err := r.m.ConfirmDelivery("d1", "file:1", at(3*time.Second)); err != nil {
			t.Fatal(err)
		}
		submitted(t, r.m, leadA, at(4*time.Second))
		r.send(t, "d2", deskP, 1, leadA, Turn{}, at(5*time.Second))
		r.observe(t, TurnStarted, TurnEnded)
		if r.holds("d2") {
			t.Fatal("the turn of a supervisor command is not foreign")
		}
	})
}
