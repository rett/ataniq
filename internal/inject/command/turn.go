package command

import (
	"errors"
	"fmt"
)

// TurnEvent is a turn observation of a lead: a turn started, or ended (a
// completed and a failed turn both end).
type TurnEvent uint8

// The turn events ObserveTurn takes.
const (
	TurnStarted TurnEvent = iota + 1
	TurnEnded
)

// maxTurnLog is how many ended turns a target's tracker keeps with their
// attribution.
const maxTurnLog = 64

// turnBy is who a turn is attributed to: a desk send of a principal under a
// window epoch, or, when desk is false, nobody known (foreign).
type turnBy struct {
	desk  bool
	p     DeskPrincipal
	epoch uint64
}

type endedTurn struct {
	n  uint64
	by turnBy
}

// pendingInput is the last input written to a lead that no turn start has
// taken yet: the Enter of a command or another input.
type pendingInput struct {
	by     turnBy
	launch string
}

// turns is the turn sequence of one target at one launch, in memory only. An
// empty launch means no event came yet.
type turns struct {
	launch     string
	completed  uint64
	inProgress bool
	current    turnBy
	log        []endedTurn // the newest ended turns, numbered without a gap
	pending    *pendingInput
}

func (t *turns) end(by turnBy) {
	t.completed++
	t.inProgress = false
	t.log = append(t.log, endedTurn{n: t.completed, by: by})
	if len(t.log) > maxTurnLog {
		t.log = append([]endedTurn(nil), t.log[len(t.log)-maxTurnLog:]...)
	}
}

// ended returns the ended turn numbered n, when the log still holds it.
func (t *turns) ended(n uint64) (endedTurn, bool) {
	if len(t.log) == 0 || n < t.log[0].n || n > t.completed {
		return endedTurn{}, false
	}
	return t.log[n-t.log[0].n], true
}

func (m *Machine) turnsOf(key string) *turns {
	t := m.turnSeq[key]
	if t == nil {
		t = &turns{}
		m.turnSeq[key] = t
	}
	return t
}

// ObserveTurn takes a turn observation of the lead of to at launch, as the
// daemon reads it from the hook port's observations. An event for another
// launch than the target's tracker replaces the tracker with a new one,
// counting from 0. A start while a turn is in progress first ends that turn (a
// missed end); an end with no turn in progress counts a foreign turn (a missed
// start). A start takes the pending attribution when it is a desk send's Enter
// at this launch, and is foreign otherwise. A bad target, launch or event is an
// error and changes nothing.
func (m *Machine) ObserveTurn(to Target, launch string, ev TurnEvent) error {
	switch {
	case m.parts == nil:
		return ErrNoDesk
	case !to.Valid():
		return fmt.Errorf("command: turn of a bad target %q", clipForError(to.String()))
	case !journalSafe(launch, maxDeskField):
		return fmt.Errorf("command: turn at a bad launch %q", clipForError(launch))
	case ev != TurnStarted && ev != TurnEnded:
		return errors.New("command: unknown turn event")
	}
	t := m.turnsOf(to.String())
	if t.launch != launch {
		*t = turns{launch: launch, pending: t.pending}
	}
	switch ev {
	case TurnStarted:
		if t.inProgress {
			t.end(t.current)
		}
		by := turnBy{}
		if p := t.pending; p != nil && p.by.desk && p.launch == launch {
			by = p.by
		}
		t.pending = nil
		t.current, t.inProgress = by, true
	case TurnEnded:
		if t.inProgress {
			t.end(t.current)
		} else {
			t.pending = nil
			t.end(turnBy{})
		}
	}
	return nil
}

// NoteOtherInput tells the machine that the daemon wrote to the lead of to an
// input that is not a dispatch of this machine (an interrupt): the next turn
// start is foreign.
func (m *Machine) NoteOtherInput(to Target) {
	if m.parts == nil {
		return
	}
	m.turnsOf(to.String()).pending = &pendingInput{}
}

// noteEnter sets the pending attribution of c's target at the Enter of c: the
// desk send's principal, epoch and launch, or foreign for any other command.
func (m *Machine) noteEnter(c *command) {
	if m.parts == nil {
		return
	}
	p := &pendingInput{}
	if c.desk != nil {
		p.by = turnBy{desk: true, p: c.desk.b.Principal, epoch: c.desk.b.Epoch}
		p.launch = c.desk.b.Launch
	}
	m.turnsOf(c.target.String()).pending = p
}

// Turn returns the turn state of the lead of to at launch, which the
// composition records as the expected turn at control admission. It is false,
// with the zero Turn, when the target's tracker is for another launch or there
// is none.
func (m *Machine) Turn(to Target, launch string) (Turn, bool) {
	t := m.turnSeq[to.String()]
	if t == nil || t.launch == "" || t.launch != launch {
		return Turn{}, false
	}
	return Turn{Completed: t.completed, InProgress: t.inProgress}, true
}

// turnHolds is the turn rule for the desk send c (N4 3.3, F2.4 and F2.5): no
// foreign turn completed since its admission, apart from the one in progress
// at admission. It is true when the tracker of its target is at its launch (or
// absent, read as zero), the count did not go down, and every turn ended since
// the expected one is the excused turn or a turn of a desk send of the same
// principal under the same epoch. A turn the log no longer holds counts
// against it.
func (m *Machine) turnHolds(c *command) bool {
	b := c.desk.b
	exp := b.ExpectedTurn
	cur := &turns{}
	if t := m.turnSeq[c.target.String()]; t != nil && t.launch != "" {
		if t.launch != b.Launch {
			return false
		}
		cur = t
	}
	if cur.completed < exp.Completed {
		return false
	}
	for n := exp.Completed + 1; n <= cur.completed; n++ {
		e, ok := cur.ended(n)
		if !ok {
			return false
		}
		if n == exp.Completed+1 && exp.InProgress {
			continue
		}
		if !e.by.desk || e.by.p != b.Principal || e.by.epoch != b.Epoch {
			return false
		}
	}
	return true
}
