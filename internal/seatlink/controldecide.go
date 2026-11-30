package seatlink

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"time"

	"ataniq/internal/approval/ownerwire"
	"ataniq/internal/approval/record"
	"ataniq/internal/seatapp"
	"ataniq/internal/seatgate"
)

// The desk's control cards, decided (N4, section 2.5).
//
// A control card is decided with the same three calls as any card, named by
// its "cc-" id: [Daemon.Offer] says Approve is offered only for a card the
// page showed whole (seatapp.AllWhole) and Deny always; [Daemon.DecideChallenge]
// sends verb "challenge" and recomputes the challenge from the gate's pin, the
// card's digest, the decision and the daemon's nonce with
// [controlcard.Card.Challenge] (ownerwire.ControlChallenge), the function the
// daemon calls too, so a challenge that differs is
// [seatapp.ErrChallengeDiffers] and the phone is asked nothing; and
// [Daemon.Decide] sends verb "decide". A decision's room at the gate is the
// decisions' (kindDecide), kept for the challenge as for any card. The codes
// are the decisions' as for any card:
//
//	challenge-stale                             seatapp.ErrChallengeStale
//	binding-mismatch                            seatapp.ErrCardChanged
//	approval-expired                            seatapp.ErrCardExpired
//	approval-void, decision-invalid             seatapp.ErrCannotDecide
//	assertion-invalid                           seatapp.ErrAssertionRefused
//
// and after a decision was sent, only a refusal says for certain that nothing
// was decided.

// The verbs of seat.control that decide.
const (
	ctlVerbChallenge = "challenge"
	ctlVerbDecide    = "decide"
)

// The params and the results of the two verbs.
type (
	ctlChallenge struct {
		Verb       string `json:"verb"`
		Card       string `json:"card"`
		CardSHA256 string `json:"card_sha256"`
		Decision   string `json:"decision"`
		Credential string `json:"credential"`
	}
	ctlDecide struct {
		Verb        string              `json:"verb"`
		ChallengeID string              `json:"challenge_id"`
		Card        string              `json:"card"`
		CardSHA256  string              `json:"card_sha256"`
		Decision    string              `json:"decision"`
		Assertion   ownerwire.Assertion `json:"assertion"`
	}
	ctlChallengeResult struct {
		ChallengeID string `json:"challenge_id"`
		Challenge   []byte `json:"challenge"`
		Nonce       []byte `json:"nonce"`
		ExpiresAt   string `json:"expires_at"`
	}
	ctlDecideResult struct {
		State string `json:"state"`
		Line  string `json:"line"`
	}
)

// The host's lines for a control card on a link that cannot decide, or one
// the phone did not show whole.
const (
	reasonControlNotOffered = "the desk does not take decisions on control cards from the phone now"
	reasonControlCut        = "a part of the card is too long to show whole on the phone; read it at the desk"
	reasonControlEnded      = "the card's time ran out"
)

// offerControl is [Daemon.Offer] for a control card: Approve for a card the
// page showed whole and that has not ended, Deny always, and neither for a
// card the link did not show at the binding asked or a link that cannot
// decide. It asks the gate nothing.
func (d *Daemon) offerControl(id, binding string, r seatapp.Reading, now time.Time) seatapp.Offer {
	if d.pin == "" || !d.offers(CapControl) {
		return seatapp.Offer{ApproveWhy: reasonControlNotOffered, DenyWhy: reasonControlNotOffered}
	}
	s, ok := d.shownControl(id)
	if !ok || s.digest != binding || binding == "" {
		return seatapp.Offer{ApproveWhy: reasonNotShown, DenyWhy: reasonNotShown}
	}
	if !now.Before(s.expires) {
		return seatapp.Offer{ApproveWhy: reasonControlEnded, DenyWhy: reasonControlEnded}
	}
	out := seatapp.Offer{Approve: true, Deny: true}
	if r.Whole != seatapp.AllWhole {
		out.Approve, out.ApproveWhy = false, reasonControlCut
	}
	return out
}

// decisionOf is the word of the wire for approve or deny.
func decisionOf(approve bool) string {
	if approve {
		return record.DecisionApprove
	}
	return record.DecisionDeny
}

// controlChallenge is [Daemon.DecideChallenge] for a control card: the
// decision is frozen from the card the link showed at the binding the page
// showed (never from anything a browser sent), the daemon is asked for its
// challenge (seat.control, verb challenge), and the challenge is recomputed
// from the gate's pin, the card's digest, the decision and the daemon's
// nonce before it is handed on. A control card has no sign-offs and no
// reason: a request that carries either is not sent.
func (d *Daemon) controlChallenge(ctx context.Context, r seatapp.DecideChallengeRequest) (seatapp.DecideChallenge, error) {
	if err := d.controlReady(ctx); err != nil {
		return seatapp.DecideChallenge{}, err
	}
	if d.pin == "" {
		return seatapp.DecideChallenge{}, errNoPin
	}
	s, ok := d.shownControl(r.ID)
	if !ok || r.BindingSHA256 == "" || s.digest != r.BindingSHA256 {
		return seatapp.DecideChallenge{}, seatapp.ErrCardChanged
	}
	if !record.IsLowerHex(r.Credential, ownerwire.KeyIDLength) {
		return seatapp.DecideChallenge{}, errCredential
	}
	if len(r.SignedOff) != 0 || r.Reason != "" {
		return seatapp.DecideChallenge{}, errFrame
	}
	if !r.Now.Before(s.expires) {
		return seatapp.DecideChallenge{}, &seatapp.NotAllowedError{Reason: reasonControlEnded}
	}
	if r.Approve && r.Reading.Whole != seatapp.AllWhole {
		return seatapp.DecideChallenge{}, &seatapp.NotAllowedError{Reason: reasonControlCut}
	}
	decision := decisionOf(r.Approve)
	// The room of the decision is kept with the challenge's, for this
	// challenge alone, as for any card.
	token, ok := d.budget.reserve(kindDecide)
	if !ok {
		return seatapp.DecideChallenge{}, seatapp.ErrBusy
	}
	b, err := json.Marshal(ctlChallenge{Verb: ctlVerbChallenge, Card: r.ID, CardSHA256: s.digest, Decision: decision, Credential: r.Credential})
	if err != nil {
		d.budget.release(token)
		return seatapp.DecideChallenge{}, errFrame
	}
	var raw json.RawMessage
	if err := d.c.Call(ctx, OpControl, json.RawMessage(b), &raw); err != nil {
		d.budget.release(token)
		return seatapp.DecideChallenge{}, mapCall(ctx, OpControl, err, refusalCodes)
	}
	var res ctlChallengeResult
	if seatgate.DecodeStrict(raw, &res) != nil {
		d.budget.release(token)
		return seatapp.DecideChallenge{}, errDecisionAnswer
	}
	expires, err := record.ParseTime(res.ExpiresAt)
	if err != nil || !record.IsLowerHex(res.ChallengeID, ownerwire.ChallengeIDLength) {
		d.budget.release(token)
		return seatapp.DecideChallenge{}, errDecisionAnswer
	}
	want, err := s.card.Challenge(d.pin, decision, res.Nonce)
	if err != nil || subtle.ConstantTimeCompare(want, res.Challenge) != 1 {
		d.budget.release(token)
		return seatapp.DecideChallenge{}, seatapp.ErrChallengeDiffers
	}
	d.budget.bind(token, res.ChallengeID, expires)
	return seatapp.DecideChallenge{ID: res.ChallengeID, Challenge: want, Expires: expires,
		Frame: seatapp.DecisionFrame{ID: r.ID, BindingSHA256: s.digest, Approve: r.Approve}}, nil
}

// controlDecide is [Daemon.Decide] for a control card: the frame the app kept
// and the phone's assertion go to the gate (seat.control, verb decide), once.
// What is certain and what is not is as for any card: a refusal says nothing
// was decided, and a lost answer leaves the outcome unknown.
func (d *Daemon) controlDecide(ctx context.Context, r seatapp.DecideRequest) (seatapp.DecideResult, error) {
	sent := false
	defer func() {
		if !sent {
			d.budget.drop(kindDecide, r.ChallengeID)
		}
	}()
	if err := d.controlReady(ctx); err != nil {
		return seatapp.DecideResult{}, err
	}
	f := r.Frame
	if !ownerwire.ValidControlCardID(f.ID) || !record.IsLowerHex(f.BindingSHA256, 64) || len(f.SignedOff) != 0 || f.Reason != "" {
		return seatapp.DecideResult{}, errFrame
	}
	b, err := json.Marshal(ctlDecide{Verb: ctlVerbDecide, ChallengeID: r.ChallengeID, Card: f.ID, CardSHA256: f.BindingSHA256,
		Decision: decisionOf(f.Approve), Assertion: ownerwire.Assertion{CredentialID: r.CredentialID, AuthenticatorData: r.AuthenticatorData,
			ClientDataJSON: r.ClientDataJSON, Signature: r.Signature}})
	if err != nil {
		return seatapp.DecideResult{}, errFrame
	}
	if !d.budget.answer(kindDecide, r.ChallengeID) {
		return seatapp.DecideResult{}, seatapp.ErrBusy
	}
	sent = true
	// The state is not what the link kept once a decision may have been taken.
	defer d.forgetControlState()
	var raw json.RawMessage
	if err := d.c.Call(ctx, OpControl, json.RawMessage(b), &raw); err != nil {
		return seatapp.DecideResult{}, mapDecideVia(OpControl, err)
	}
	var res ctlDecideResult
	if seatgate.DecodeStrict(raw, &res) != nil || !validCtlWord(res.State, maxCtlStateLen, 0) || len(res.Line) > maxCtlLine {
		return seatapp.DecideResult{}, seatapp.ErrOutcomeUnknown
	}
	return seatapp.DecideResult{State: res.State, Line: res.Line}, nil
}
