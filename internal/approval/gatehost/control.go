package gatehost

import (
	"context"
	"encoding/json"
	"errors"

	"ataniq/internal/approval/ownerwire"
	"ataniq/internal/approval/record"
)

// This file is the route of seat.control, the desk's control cards on the
// managed control gate (N4, sections 2.3 to 2.5). Only a handler made with
// [NewControl] and given a control port ([WithControlCards]) serves it: the
// route reads the params with the wire's strict decoder, hands them to the
// port with the seat's source and the gate's values, and encodes the port's
// answer with the wire's encoder of the verb. It holds the control port and
// nothing else of the handler's.

// CapControl is the desk's control cards, seat.control. Only a handler made
// with [NewControl] and given a port with [WithControlCards] serves it.
const CapControl = "control"

// ControlPort is what the handler needs of the daemon for seat.control: one
// call that takes the params as the wire's decoder read them, with the seat's
// source and the gate's own values, and answers the result of the params'
// verb (exactly that member of [ownerwire.SeatControlResult] set). The
// daemon's control-card service is the real one; a test gives a fake.
//
// A refusal is an error the handler tells the seat as a word: a refusal of
// the record package ([record.Error]) of a code the gate passes on
// (approval-void, approval-expired, binding-mismatch, decision-invalid and the
// rest); an error that carries one of the service's words, found by its
// method
//
//	GateCode() string
//
// through [errors.As] (challenge-stale, challenges-full, assertion-invalid,
// key-unknown, key-revoked, kind-refused, keys-unavailable, bad-params and the
// rest of [serviceWords]); or one that carries one of the words of
// seat.control alone ([ownerwire.CodeWindowChanged],
// [ownerwire.CodeNotLocked], [ownerwire.CodeUnknownDesk], [ownerwire.CodeRemovalTargetUnavailable]). Any other word or
// error is answered failed and logged, as are a cancelled call (unavailable)
// and an expired one (deadline-exceeded).
type ControlPort interface {
	SeatControl(ctx context.Context, src ownerwire.Source, g ownerwire.Gate, p ownerwire.SeatControlParams) (ownerwire.SeatControlResult, error)
}

// ControlOption changes what a handler made with [NewControl] serves. It is a
// type of its own, so that no option of [New] or [NewDeciding] is one, and
// the control cards are never served by those handlers.
type ControlOption func(*Handler)

// WithControlCards gives a control handler the daemon's control-card port,
// so that it serves seat.control and lists [CapControl], last. A nil port
// serves nothing.
func WithControlCards(p ControlPort) ControlOption {
	return func(h *Handler) {
		if p != nil {
			h.cards = p
			h.caps[CapControl] = true
		}
	}
}

// ControlCardOperations returns the operations a handler made with
// [NewControl] and [WithControlCards] serves, in a new slice: those of
// [ControlOperations], and seat.control.
func ControlCardOperations() []string {
	return append(ControlOperations(), ownerwire.OpSeatControl)
}

// ControlCardCaps returns the capability list of a handler made with
// [NewControl] and [WithControlCards], in a new slice: pairing, login and
// control.
func ControlCardCaps() []string { return append(ControlCaps(), CapControl) }

// controlOpCaps maps the one operation of the control cards to its
// capability. It is apart from opCaps, which lists the operations of the
// handlers of the owner channel, the Qargi gate's.
var controlOpCaps = map[string]string{
	ownerwire.OpSeatControl: CapControl,
}

// serveControl runs one seat.control call: the wire's strict decoder holds the
// verb and exactly the members the verb takes, each within its grammar (a
// decide's envelope only), so nothing else reaches the port. The answer must
// be of the verb asked; any other is a failure of the port's.
func (h *Handler) serveControl(ctx context.Context, src ownerwire.Source, params json.RawMessage) outcome {
	p, ok := decodeParams(params, ownerwire.DecodeSeatControlParams)
	if !ok {
		return outcome{code: CodeBadParams, control: true}
	}
	r, err := h.cards.SeatControl(ctx, src, h.gate, p)
	if err == nil && r.Verb != p.Verb {
		return outcome{code: CodeFailed, cause: errControlVerb, control: true, verb: p.Verb}
	}
	o := controlAnswer(r, err)
	o.control, o.verb = true, p.Verb
	o.issued = o.code == "" && p.Verb == ownerwire.ControlVerbChallenge
	return o
}

// errControlVerb is the cause logged for an answer of the port that is not of
// the verb asked.
var errControlVerb = errors.New("the control port answered another verb than the one asked")

// controlAnswer turns the port's answer into the handler's outcome: a refusal
// of the record package as [answer] does; an error that carries one of the
// words of seat.control as that word; anything else as [answer] does.
func controlAnswer(r ownerwire.SeatControlResult, err error) outcome {
	if err != nil {
		var re *record.Error
		var g interface{ GateCode() string }
		if !errors.As(err, &re) && errors.As(err, &g) && controlWords[g.GateCode()] {
			return outcome{code: g.GateCode()}
		}
	}
	return answer(r, err, ownerwire.EncodeSeatControlResult)
}

// controlCounted reports whether a refusal of a seat.control call of the verb
// counts against the refusal bound. As for seat.challenge and seat.decide,
// what a seat in good order meets does not count: challenge-stale,
// challenges-full, key-revoked, kind-refused, approval-void (a card that was
// withdrawn, decided or forgotten by a restart, which the seat cannot know),
// approval-expired, window-changed (a window that closed while the page was
// open) and not-locked. bad-params counts for every verb; key-unknown,
// assertion-invalid, binding-mismatch and decision-invalid count for a
// challenge and a decide; unknown-desk for an act. A read counts bad-params
// alone. The daemon's own state (failed, unavailable and the rest) never
// counts.
func controlCounted(verb, code string) bool {
	if code == CodeBadParams {
		return true
	}
	switch verb {
	case ownerwire.ControlVerbChallenge, ownerwire.ControlVerbDecide:
		switch code {
		case CodeKeyUnknown, ownerwire.CodeAssertionInvalid, string(record.CodeBindingMismatch), string(record.CodeDecisionInvalid):
			return true
		}
	case ownerwire.ControlVerbAct:
		return code == ownerwire.CodeUnknownDesk
	}
	return false
}
