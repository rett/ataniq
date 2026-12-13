package seatlink

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"ataniq/internal/approval/card"
	"ataniq/internal/approval/ownerwire"
	"ataniq/internal/approval/record"
	"ataniq/internal/seatapp"
	"ataniq/internal/seatgate"
)

// The decision operations of the gate and their capability, as the contract
// (docs/design/seat-gate.md, "The challenge" and "Decide") names them. The
// names are package ownerwire's; the capability is the gate's word for them.
const (
	// CapDecide is the capability of the two decision operations.
	CapDecide = "decide"
	// OpDecideChallenge asks the daemon for a decision's challenge:
	// ownerwire.OpSeatChallenge.
	OpDecideChallenge = ownerwire.OpSeatChallenge
	// OpDecide hands the daemon a decision and the assertion over its
	// challenge: ownerwire.OpSeatDecide.
	OpDecide = ownerwire.OpSeatDecide
)

// The codes of the gate a decision tells apart that are not words of
// package ownerwire or of package seatgate.
const (
	codeBindingMismatch  = "binding-mismatch"
	codeApprovalExpired  = "approval-expired"
	codeApprovalConsumed = "approval-consumed"
	codePreviousEpoch    = "previous-epoch"
	codeDecisionInvalid  = "decision-invalid"
	codeUnavailable      = "unavailable"
	codeDoorUnavailable  = "door-unavailable"
	codeJournalReopened  = "journal-reopened"
	// codeRecordTooLarge is the daemon's refusal of a decision whose record
	// would be over the record's cap: on seat.challenge, before any
	// challenge is drawn, and on seat.decide, before anything is journaled.
	// Either way nothing was decided.
	codeRecordTooLarge = string(record.CodeRecordTooLarge)
)

// refusalCodes are the codes of the gate that refuse a decision for certain,
// on seat.challenge and seat.decide alike, with the app's error for each.
// After any of them nothing was decided.
var refusalCodes = map[string]error{
	ownerwire.CodeOwnerRecovery:    seatapp.ErrCannotDecide,
	ownerwire.CodeChallengeStale:   seatapp.ErrChallengeStale,
	codeBindingMismatch:            seatapp.ErrCardChanged,
	codeReviewChanged:              seatapp.ErrCardChanged,
	codeApprovalExpired:            seatapp.ErrCardExpired,
	codeApprovalConsumed:           seatapp.ErrCannotDecide,
	codeApprovalVoid:               seatapp.ErrCannotDecide,
	codePreviousEpoch:              seatapp.ErrCannotDecide,
	codeDecisionInvalid:            seatapp.ErrCannotDecide,
	codeRecordTooLarge:             seatapp.ErrTooLarge,
	ownerwire.CodeAssertionInvalid: seatapp.ErrAssertionRefused,
	ownerwire.CodeKeyRevoked:       seatapp.ErrKeyRevoked,
	ownerwire.CodeKeyProbation:     seatapp.ErrKeyProbation,
	ownerwire.CodeClockBack:        seatapp.ErrClockBack,
	codeKeyUnknown:                 seatapp.ErrKeyRevoked,
	ownerwire.CodeKindRefused:      seatapp.ErrKindRefused,
	ownerwire.CodeChallengesFull:   seatapp.ErrBusy,
	seatgate.CodeRateLimited:       seatapp.ErrBusy,
	seatgate.CodeBusy:              seatapp.ErrBusy,
	codeTooManyRefusals:            seatapp.ErrBusy,
	codeUnknownOp:                  seatapp.ErrNotOffered,
}

// unknownCodes are the codes of the gate that, as an answer to seat.decide,
// leave the outcome unknown: the decision may be journaled and on its way to
// the door, or not (docs/design/seat-gate.md, "The phone's side").
var unknownCodes = map[string]bool{
	codeUnavailable:       true,
	seatgate.CodeDeadline: true,
	codeDoorUnavailable:   true,
	codeJournalReopened:   true,
	seatgate.CodeFailed:   true,
}

// The errors of the decision calls the app does not tell apart. None holds
// anything of the request or of the answer.
var (
	// errDecisionAnswer is the error of an answer to seat.challenge that is
	// not of its form.
	errDecisionAnswer = errors.New("seatlink: the gate's answer to the decision's challenge is not of its form")
	// errSignOff is the error of a sign-off index that names no flagged path
	// of the card, or names one twice, or of a deny with sign-offs. Nothing
	// is sent.
	errSignOff = errors.New("seatlink: the sign-offs do not name the card's flagged paths")
	// errFrame is the error of a decision the wire's encoder refuses.
	// Nothing is sent.
	errFrame = errors.New("seatlink: the decision is not of the wire's form")
	// errCredential is the error of a session's credential that is not a
	// display id. Nothing is sent.
	errCredential = errors.New("seatlink: the credential is not a display id")
)

// shownCards remembers the card the link last built for each id: the card a
// Card page showed. A decision is built from it, never from what a browser
// sent. A pending record does not change, so neither does its binding; only
// what came after it does, and the daemon judges that again.
type shownCards struct {
	mu sync.Mutex
	m  map[string]card.Card
}

func (s *shownCards) get(id string) (card.Card, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, ok := s.m[id]
	return c, ok
}

func (s *shownCards) put(id string, c card.Card) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.m == nil || len(s.m) >= maxReviews {
		s.m = map[string]card.Card{}
	}
	s.m[id] = c
}

// readingOf is the card model's reading of a card as one session read it on
// the phone. The Card page holds the card on one page, so it counts the
// rows, the four lists, the refs and the "differs from" block as read to
// their end when the page showed each of them whole (seatapp.Whole), and
// not when a path or a ref of it was too long to be shown whole; a cut path
// list counts only by the pages of the whole list the session read, for the
// card's own review: a page counts with the review it was read for, so a
// page of another review counts for nothing.
func readingOf(c card.Card, r seatapp.Reading) card.Reading {
	rd := card.Reading{Opened: r.Opened, Paths: r.Whole.Rows, Refs: r.Whole.Refs, Differs: r.Whole.Differs}
	for k := range rd.Lists {
		rd.Lists[k] = r.Whole.Lists
	}
	if c.Diff != nil {
		for _, n := range r.PagesRead {
			rd.ReadPage(card.Page{Kind: card.PagePaths, N: n, Pages: r.Pages, ReviewDigest: r.Review})
		}
	}
	return rd
}

// reasonNotShown is the host's line for a card the link did not show at the
// binding asked.
const reasonNotShown = "the card changed; look at it again"

// reasonNotOffered is the host's line for a card on a link that cannot
// decide: a gate whose hello did not list "decide", or a link without the
// gate's pin.
const reasonNotOffered = "the desk does not take decisions from the phone now"

// The host's lines for a card the phone did not show whole: a name, a line
// of the plan or of the note, a path or a ref longer than the page shows.
// Approve is not offered for it on the phone, and is not sent; the owner
// reads it, and approves, at the desk.
const (
	reasonCutNames   = "a name of the card (its project, target or feature) is too long to show whole on the phone; approve at the desk"
	reasonCutPlan    = "a line of the plan is too long to show whole on the phone; approve at the desk"
	reasonCutNote    = "a line of the lead's note is too long to show whole on the phone; approve at the desk"
	reasonCutRefs    = "a ref is too long to show whole on the phone; approve at the desk"
	reasonCutRows    = "a changed path is too long to show whole on the phone; approve at the desk"
	reasonCutLists   = "a path in a list is too long to show whole on the phone; approve at the desk"
	reasonCutFlagged = "a flagged path is too long to show whole on the phone; approve at the desk"
	reasonCutDiffers = "a path or a ref of how the card differs is too long to show whole on the phone; approve at the desk"
)

// cutWhy says which part of c, in the order the Card page shows them, the
// page did not show whole, or "" when it showed every part c has whole. A
// flagged path cut is never signed off by its index: two such paths may
// read the same on the page.
func cutWhy(c card.Card, w seatapp.Whole) string {
	switch {
	case !w.Names:
		return reasonCutNames
	case len(c.Plan.Lines) != 0 && !w.Plan:
		return reasonCutPlan
	case len(c.Refs) != 0 && !w.Refs:
		return reasonCutRefs
	case c.Diff != nil && !c.Diff.Truncated && !w.Rows:
		return reasonCutRows
	case c.Diff != nil && !w.Lists:
		return reasonCutLists
	case len(c.Flagged) != 0 && !w.Flagged:
		return reasonCutFlagged
	case len(c.Note.Lines()) != 0 && !w.Note:
		return reasonCutNote
	case c.Differs != nil && !w.Differs:
		return reasonCutDiffers
	}
	return ""
}

// Offer says what the Card page may offer for a card the link showed at the
// binding given, as a session read it: an approve when the page showed every
// part of the card whole and the card model's MayApprove allows it with
// every flagged path signed off (the sign-offs are the owner's to tick on
// the page; a card that opened under 400 ms ago is offered, since the tap
// comes later and is judged then), and a deny when its Deny allows one with
// no reason. A link that cannot decide (no gate pin, or a gate that does
// not list "decide") offers neither, so the page holds no form and no
// passkey is asked for. It asks the gate nothing.
func (d *Daemon) Offer(id, binding string, r seatapp.Reading, now time.Time) seatapp.Offer {
	if ownerwire.ValidControlCardID(id) {
		return d.offerControl(id, binding, r, now)
	}
	if d.pin == "" || !d.offers(CapDecide) {
		return seatapp.Offer{ApproveWhy: reasonNotOffered, DenyWhy: reasonNotOffered}
	}
	c, ok := d.shown.get(id)
	if !ok || c.BindingSHA256 != binding || binding == "" {
		return seatapp.Offer{ApproveWhy: reasonNotShown, DenyWhy: reasonNotShown}
	}
	var out seatapp.Offer
	out.Approve, out.ApproveWhy = mayOffer(c, r, now)
	// A part the page cut is the line given when nothing else is in the
	// way: the owner learns why the phone cannot approve this card.
	if why := cutWhy(c, r.Whole); why != "" {
		whole := r
		whole.Whole = seatapp.AllWhole
		if ok, _ := mayOffer(c, whole, now); ok {
			out.Approve, out.ApproveWhy = false, why
		}
	}
	_, out.Deny, out.DenyWhy = c.Deny("", now)
	return out
}

// mayOffer is MayApprove of the session's reading with every flagged path
// signed off; a card that opened under 400 ms ago is offered.
func mayOffer(c card.Card, r seatapp.Reading, now time.Time) (bool, string) {
	rd := readingOf(c, r)
	for _, f := range c.Flagged {
		rd.SignedOff = append(rd.SignedOff, f.SignOff())
	}
	ok, why := c.MayApprove(rd, now)
	if !ok && why == card.ReasonJustOpened {
		return true, ""
	}
	return ok, why
}

// decidable checks what both decision calls need before anything is sent: a
// context that has not ended, a gate pin, a connected gate that lists
// "decide".
func (d *Daemon) decidable(ctx context.Context) error {
	if ctx.Err() != nil {
		return seatapp.ErrDaemonUnavailable
	}
	if d.pin == "" {
		return errNoPin
	}
	if _, ok := d.c.Connected(); !ok {
		return seatapp.ErrDaemonUnavailable
	}
	if !d.offers(CapDecide) {
		return seatapp.ErrNotOffered
	}
	return nil
}

// frameOf is the decision the card model gives for the request, from the
// card the link showed: approve through Card.Approve (MayApprove, with the
// session's reading and the sign-offs named), deny through Card.Deny.
func frameOf(c card.Card, r seatapp.DecideChallengeRequest) (ownerwire.DecisionFrame, error) {
	rd := readingOf(c, r.Reading)
	if !r.Approve {
		if len(r.SignedOff) != 0 {
			return ownerwire.DecisionFrame{}, errSignOff
		}
		dec, ok, why := c.Deny(r.Reason, r.Now)
		if !ok {
			return ownerwire.DecisionFrame{}, &seatapp.NotAllowedError{Reason: why}
		}
		return ownerwire.DecisionFrame{ID: dec.ID, BindingSHA256: dec.BindingSHA256, Decision: record.DecisionDeny,
			SignedOff: []record.SignOff{}, Reason: dec.Reason}, nil
	}
	if r.Reason != "" {
		return ownerwire.DecisionFrame{}, errFrame
	}
	if why := cutWhy(c, r.Reading.Whole); why != "" {
		return ownerwire.DecisionFrame{}, &seatapp.NotAllowedError{Reason: why}
	}
	seen := make(map[int]bool, len(r.SignedOff))
	for _, i := range r.SignedOff {
		if i < 0 || i >= len(c.Flagged) || seen[i] {
			return ownerwire.DecisionFrame{}, errSignOff
		}
		seen[i] = true
		rd.SignedOff = append(rd.SignedOff, c.Flagged[i].SignOff())
	}
	dec, ok, why := c.Approve(rd, r.Now)
	if !ok {
		return ownerwire.DecisionFrame{}, &seatapp.NotAllowedError{Reason: why}
	}
	signed := append([]record.SignOff{}, dec.SignedOff...)
	return ownerwire.DecisionFrame{ID: dec.ID, BindingSHA256: dec.BindingSHA256, Decision: record.DecisionApprove, SignedOff: signed}, nil
}

// onWire returns params as the gate reads them, after the decoder given
// (the daemon's own, of ownerwire) took exactly those bytes. The transport
// sends a json.RawMessage byte for byte (seatgate.Client.Call), so these are
// the bytes on the wire, and the gate's cap is checked on them here. Params
// over the cap are [seatapp.ErrTooLarge], and nothing is sent.
func onWire(params []byte, decode func([]byte) error) (json.RawMessage, error) {
	if err := decode(params); err != nil {
		return nil, paramsError(err)
	}
	return params, nil
}

// paramsError is the error of params the wire's encoder or decoder refused:
// [seatapp.ErrTooLarge] for params over their cap, which the phone says it
// cannot send, and errFrame for any other refusal.
func paramsError(err error) error {
	if code, ok := record.CodeOf(err); ok && code == record.CodeRecordTooLarge {
		return seatapp.ErrTooLarge
	}
	return errFrame
}

// frameView is the frame as the app keeps it.
func frameView(f ownerwire.DecisionFrame) seatapp.DecisionFrame {
	out := seatapp.DecisionFrame{ID: f.ID, BindingSHA256: f.BindingSHA256, Approve: f.Decision == record.DecisionApprove, Reason: f.Reason}
	for _, s := range f.SignedOff {
		out.SignedOff = append(out.SignedOff, seatapp.SignOff{Kind: s.Kind, Path: string(s.Path)})
	}
	return out
}

// wireFrame is the frame the app kept, in the wire's words.
func wireFrame(f seatapp.DecisionFrame) ownerwire.DecisionFrame {
	out := ownerwire.DecisionFrame{ID: f.ID, BindingSHA256: f.BindingSHA256, Decision: record.DecisionDeny, Reason: f.Reason, SignedOff: []record.SignOff{}}
	if f.Approve {
		out.Decision = record.DecisionApprove
	}
	for _, s := range f.SignedOff {
		out.SignedOff = append(out.SignedOff, record.SignOff{Kind: s.Kind, Path: record.Text(s.Path)})
	}
	return out
}

// DecideChallenge freezes the decision the owner tapped, from the card the
// link showed at the binding the Card page showed, and asks the daemon for
// its challenge (seat.challenge). Before it returns the challenge it
// recomputes it from the gate's pin, the frozen frame and the daemon's
// nonce, with the one function the daemon calls too
// (ownerwire.DecisionChallenge), and compares the two in constant time: a
// challenge that differs is [seatapp.ErrChallengeDiffers], and the phone is
// asked nothing. A card the link did not show at that binding is
// [seatapp.ErrCardChanged]; a decision the card model does not allow (an
// approve with a flagged path not signed off, a card past its expiry) is a
// [*seatapp.NotAllowedError]; params over the gate's cap are
// [seatapp.ErrTooLarge]. None is sent.
func (d *Daemon) DecideChallenge(ctx context.Context, r seatapp.DecideChallengeRequest) (seatapp.DecideChallenge, error) {
	if ownerwire.ValidControlCardID(r.ID) {
		return d.controlChallenge(ctx, r)
	}
	if err := d.decidable(ctx); err != nil {
		return seatapp.DecideChallenge{}, err
	}
	c, ok := d.shown.get(r.ID)
	if !ok || r.BindingSHA256 == "" || c.BindingSHA256 != r.BindingSHA256 {
		return seatapp.DecideChallenge{}, seatapp.ErrCardChanged
	}
	if !record.IsLowerHex(r.Credential, ownerwire.KeyIDLength) {
		return seatapp.DecideChallenge{}, errCredential
	}
	frame, err := frameOf(c, r)
	if err != nil {
		return seatapp.DecideChallenge{}, err
	}
	params, err := ownerwire.EncodeSeatChallengeParams(ownerwire.SeatChallengeParams{Frame: frame, Credential: r.Credential})
	if err != nil {
		return seatapp.DecideChallenge{}, paramsError(err)
	}
	wire, err := onWire(params, func(b []byte) error { _, err := ownerwire.DecodeSeatChallengeParams(b); return err })
	if err != nil {
		return seatapp.DecideChallenge{}, err
	}
	// The room of the decision is kept with the challenge's, for this
	// challenge alone: a challenge is asked only when its seat.decide will
	// have room too.
	token, ok := d.budget.reserve(kindDecide)
	if !ok {
		return seatapp.DecideChallenge{}, seatapp.ErrBusy
	}
	ch, err := d.challenge(ctx, frame, wire)
	if err != nil {
		d.budget.release(token)
		return seatapp.DecideChallenge{}, err
	}
	d.budget.bind(token, ch.ID, ch.Expires)
	return ch, nil
}

// DropChallenge lets the room kept for the decision of a challenge go: the
// app dropped the challenge, and its decision will never be sent
// (seatapp.ChallengeDropper).
func (d *Daemon) DropChallenge(id string) {
	d.budget.drop(kindDecide, id)
}

// challenge sends seat.challenge with the params on the wire and checks the
// answer: its form, and that its challenge is the one the gate's pin, the
// frame and the daemon's nonce give.
func (d *Daemon) challenge(ctx context.Context, frame ownerwire.DecisionFrame, wire json.RawMessage) (seatapp.DecideChallenge, error) {
	var raw json.RawMessage
	if err := d.c.Call(ctx, OpDecideChallenge, wire, &raw); err != nil {
		return seatapp.DecideChallenge{}, mapCall(ctx, OpDecideChallenge, err, refusalCodes)
	}
	var probe ownerwire.SeatChallengeResult
	if seatgate.DecodeStrict(raw, &probe) != nil {
		return seatapp.DecideChallenge{}, errDecisionAnswer
	}
	res, err := ownerwire.DecodeSeatChallengeResult(raw)
	if err != nil {
		return seatapp.DecideChallenge{}, errDecisionAnswer
	}
	expires, err := record.ParseTime(res.ExpiresAt)
	if err != nil {
		return seatapp.DecideChallenge{}, errDecisionAnswer
	}
	want, err := ownerwire.DecisionChallenge(d.pin, frame, res.Nonce)
	if err != nil || subtle.ConstantTimeCompare(want, res.Challenge) != 1 {
		return seatapp.DecideChallenge{}, seatapp.ErrChallengeDiffers
	}
	return seatapp.DecideChallenge{ID: res.ChallengeID, Challenge: want, Expires: expires, Frame: frameView(frame)}, nil
}

// Decide hands the daemon the frame the app kept for a challenge and the
// phone's assertion over it (seat.decide), and returns the daemon's outcome.
// Before anything is sent, a gate that is not connected is
// [seatapp.ErrDaemonUnavailable], params over the gate's cap are
// [seatapp.ErrTooLarge], and a decision whose challenge's room is no
// longer kept (its life ended), with no room left, is [seatapp.ErrBusy];
// a decision of a challenge the link drew, in its life, always has its
// room; a decision refused before it is sent lets that room go. Once it is
// sent, only a refusal says for
// certain that nothing was decided: a refusal code maps as for the
// challenge; the codes unavailable, deadline-exceeded, door-unavailable,
// journal-reopened and failed, a lost link, the seat's own deadline, and an
// answer not of its form are [seatapp.ErrOutcomeUnknown]; any other code is
// a [*RefusedError], whose outcome the app treats as unknown too. Nothing is
// retried.
func (d *Daemon) Decide(ctx context.Context, r seatapp.DecideRequest) (seatapp.DecideResult, error) {
	// A decision that returns before its answer is counted is never sent,
	// so the room kept for it goes with it (the app has burnt the challenge).
	if ownerwire.ValidControlCardID(r.Frame.ID) {
		return d.controlDecide(ctx, r)
	}
	sent := false
	defer func() {
		if !sent {
			d.budget.drop(kindDecide, r.ChallengeID)
		}
	}()
	if err := d.decidable(ctx); err != nil {
		return seatapp.DecideResult{}, err
	}
	params, err := ownerwire.EncodeSeatDecideParams(ownerwire.SeatDecideParams{
		ChallengeID: r.ChallengeID,
		Frame:       wireFrame(r.Frame),
		Assertion: ownerwire.Assertion{
			CredentialID: r.CredentialID, AuthenticatorData: r.AuthenticatorData,
			ClientDataJSON: r.ClientDataJSON, Signature: r.Signature,
		},
	})
	if ownerwire.CheckDecisionFrame(wireFrame(r.Frame)) != nil {
		return seatapp.DecideResult{}, errFrame
	}
	if err != nil {
		return seatapp.DecideResult{}, paramsError(err)
	}
	wire, err := onWire(params, func(b []byte) error { _, err := ownerwire.DecodeSeatDecideParams(b); return err })
	if err != nil {
		return seatapp.DecideResult{}, err
	}
	// A decision is counted in the room its challenge kept, and is never
	// refused for room: the phone has answered. One whose challenge's room
	// is no longer kept (its life ended) is sent only with room.
	if !d.budget.answer(kindDecide, r.ChallengeID) {
		return seatapp.DecideResult{}, seatapp.ErrBusy
	}
	sent = true
	var raw json.RawMessage
	if err := d.c.Call(ctx, OpDecide, wire, &raw); err != nil {
		return seatapp.DecideResult{}, mapDecide(err)
	}
	var probe ownerwire.DecideResult
	if seatgate.DecodeStrict(raw, &probe) != nil {
		return seatapp.DecideResult{}, seatapp.ErrOutcomeUnknown
	}
	res, err := ownerwire.DecodeDecideResult(raw)
	if err != nil {
		return seatapp.DecideResult{}, seatapp.ErrOutcomeUnknown
	}
	return seatapp.DecideResult{State: string(res.State), Line: res.Line, Held: res.Held}, nil
}

// mapDecide maps the error of a seat.decide that was sent: a refusal to its
// error, a code that leaves the outcome unknown, a lost link and an ended
// context to [seatapp.ErrOutcomeUnknown], and any other code to a
// [*RefusedError].
func mapDecide(err error) error { return mapDecideVia(OpDecide, err) }

// mapDecideVia is mapDecide for the operation op, which names it in a
// [*RefusedError].
func mapDecideVia(op string, err error) error {
	var re *seatgate.RemoteError
	if errors.As(err, &re) {
		if mapped, ok := refusalCodes[re.Code]; ok {
			return mapped
		}
		if unknownCodes[re.Code] || !seatgate.ValidCode(re.Code) {
			return seatapp.ErrOutcomeUnknown
		}
		return &RefusedError{Op: op, Code: re.Code}
	}
	return seatapp.ErrOutcomeUnknown
}
