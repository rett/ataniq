package command

import (
	"fmt"
	"sort"
	"time"
)

// The evidence of an operator's drop of a held desk send.
const droppedHeldEvidence = "dropped while held"

// hold journals that the accepted or queued desk send c is held for reason.
func (m *Machine) hold(c *command, reason Reason, detail string, now time.Time) error {
	r := base(c, now)
	r.From, r.To, r.Reason, r.Detail = c.state, StateHeld, reason, detail
	return m.commit(r)
}

// HoldSends holds the desk sends of p queued under the window epoch, as
// deskcontrol's Sends.Hold asks after its window ended or dropped a target:
// every accepted or queued desk send of p admitted under epoch, for target
// (the binding's target v2) or for every target when target is empty, oldest
// first, one record each. It returns the ids it held. A dispatching send is
// not touched: it finishes under its control admission. A send already held
// keeps its first reason. A reason that is not one of the nine is an error
// and holds nothing; a journal error stops the call, which returns what it
// held so far. The composition calls it under the machine's lock and never
// from inside the dispatch gate.
func (m *Machine) HoldSends(p DeskPrincipal, epoch uint64, target string, reason Reason, now time.Time) ([]string, error) {
	if m.parts == nil {
		return nil, ErrNoDesk
	}
	if !holdReasons[reason] {
		return nil, fmt.Errorf("command: %q is not a reason to hold a desk send", safeField(string(reason), 40))
	}
	var due []*command
	for _, q := range m.queues {
		for _, c := range q {
			if c.desk != nil && (c.state == StateAccepted || c.state == StateQueued) &&
				c.desk.b.Principal == p && c.desk.b.Epoch == epoch && (target == "" || c.desk.b.Target == target) {
				due = append(due, c)
			}
		}
	}
	sort.Slice(due, func(i, j int) bool { return due[i].order < due[j].order })
	var held []string
	for _, c := range due {
		if err := m.hold(c, reason, "held by its control window", now); err != nil {
			return held, err
		}
		held = append(held, c.id)
	}
	return held, nil
}

// heldOf returns the held desk send id of principal p, or the refusal: no
// such command, not held, or another principal's.
func (m *Machine) heldOf(id string, p DeskPrincipal) (*command, *Refusal) {
	c := m.cmds[id]
	switch {
	case c == nil:
		return nil, refusal(ReasonNoCommand, id, "no command %q", safeField(id, 70))
	case c.state != StateHeld:
		return nil, refusal(ReasonWrongState, c.id, "command %q is %s, not held", c.id, c.state)
	case c.desk.b.Principal != p:
		return nil, refusal(ReasonNotYours, c.id, "held send %q is another principal's", c.id)
	}
	return c, nil
}

// DropHeld is held.drop: the held desk send id of principal p becomes resolved
// (operator-drop, on the owner's decision) and its text is removed. It refuses,
// journaling nothing, when there is no such command, it is not held
// (ReasonWrongState), it is another principal's (ReasonNotYours) or the
// operator is bad.
func (m *Machine) DropHeld(id string, p DeskPrincipal, operator string, now time.Time) error {
	if m.parts == nil {
		return ErrNoDesk
	}
	c, ref := m.heldOf(id, p)
	switch {
	case ref != nil:
		return ref
	case !validOperator(operator):
		return refusal(ReasonBadOperator, c.id, "a drop names its operator, printable and at most %d bytes", maxOperatorBytes)
	}
	r := base(c, now)
	r.From, r.To, r.Reason = StateHeld, StateResolved, ReasonOperatorDrop
	r.Operator, r.EvidenceKind, r.Evidence = operator, EvidenceOwnerDecision, droppedHeldEvidence
	return m.commit(r)
}

// expired refuses a held send that was held HeldTTL or more before now, which
// a Tick has not yet resolved as held-expired (ReasonWrongState, the same
// words for show and release). It reads no text and writes nothing. DropHeld
// does not use it: a drop of an expired send only resolves it sooner than the
// Tick would, and delivers nothing.
func (m *Machine) expired(c *command, now time.Time) *Refusal {
	end := c.desk.heldAt.Add(m.limits.HeldTTL)
	if now.Before(end) {
		return nil
	}
	return refusal(ReasonWrongState, c.id, "held send %q expired at %s; the next Tick resolves it as held-expired", c.id, end.UTC().Format(time.RFC3339))
}

// HeldText is held.show: the text of the held desk send id of principal p,
// read from the store and checked against its record, so the owner can decide
// on it. It refuses as DropHeld does; a send held HeldTTL or more before now,
// which a Tick has not yet resolved as held-expired, is refused as
// ReleaseHeld refuses it (ReasonWrongState), before any text is read; and with
// ReasonTextLost when the text is missing or does not match. It writes nothing,
// and leaves an expired send's text for the Tick to remove.
func (m *Machine) HeldText(id string, p DeskPrincipal, now time.Time) (string, error) {
	if m.parts == nil {
		return "", ErrNoDesk
	}
	c, ref := m.heldOf(id, p)
	if ref == nil {
		ref = m.expired(c, now)
	}
	if ref != nil {
		return "", ref
	}
	text, lost, err := m.sideText(c)
	switch {
	case err != nil:
		return "", err
	case lost != "":
		return "", refusal(ReasonTextLost, c.id, "held send %q: %s", c.id, lost)
	}
	return text, nil
}

// expireHeld resolves as held-expired every held desk send held HeldTTL or
// more before now, in target order and then in the order they were held.
func (m *Machine) expireHeld(now time.Time, step func(Record) error) error {
	for _, key := range m.targetKeys() {
		for _, c := range append([]*command(nil), m.held[key]...) {
			if now.Sub(c.desk.heldAt) < m.limits.HeldTTL {
				continue
			}
			r := base(c, now)
			r.From, r.To, r.Reason = StateHeld, StateResolved, ReasonHeldExpired
			r.Detail = "held since " + c.desk.heldAt.UTC().Format(time.RFC3339) + " (" + string(c.reason) + ")"
			if err := step(r); err != nil {
				return err
			}
		}
	}
	return nil
}

// HeldSendView is a held desk send as held.list shows it: its binding, why and
// since when it is held, when it expires, and the digest and size of its text,
// never the text.
type HeldSendView struct {
	ID        string
	Principal DeskPrincipal
	Epoch     uint64
	Target    string
	Launch    string
	Reason    Reason
	HeldSince time.Time
	ExpiresAt time.Time
	Digest    string
	Size      int
}

func (m *Machine) heldView(c *command) HeldSendView {
	b := c.desk.b
	return HeldSendView{
		ID: c.id, Principal: b.Principal, Epoch: b.Epoch, Target: b.Target, Launch: b.Launch,
		Reason: c.reason, HeldSince: c.desk.heldAt, ExpiresAt: c.desk.heldAt.Add(m.limits.HeldTTL),
		Digest: c.desk.digest, Size: c.desk.size,
	}
}
