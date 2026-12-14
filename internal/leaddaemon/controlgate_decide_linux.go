package leaddaemon

import (
	"bytes"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strconv"

	"ataniq/internal/approval/controlcard"
	"ataniq/internal/approval/credkind"
	"ataniq/internal/approval/ownerwire"
	"ataniq/internal/approval/record"
	"ataniq/internal/approval/seatauth"
	"ataniq/internal/approval/seatkeys"
	"ataniq/internal/deskcontrol"
)

// This file is the decision of a control card (N4, section 2.5): the control
// challenge, drawn into the seat's authentication's store, and the decide,
// which verifies the owner's passkey assertion over it in the steps and with
// the burn rule of the owner channel's seat decision (ownerchannel
// SeatChallenge and SeatDecide), and then commits it into the desk's control
// state, rechecked there (deskcontrol's Decide, UnlockAt) or, for a start, at
// the window's epoch and targets and then by the start's own decider. A
// decision whose commit the desk voids has no effect, and the card is void.

// errOtherCredential is the cause of an assertion made by another credential
// than the challenge's.
var errOtherCredential = errors.New("the assertion is by another credential than the challenge's")

// cgDecisionValid reports whether s is approve or deny.
func cgDecisionValid(s string) bool {
	return s == record.DecisionApprove || s == record.DecisionDeny
}

// A start whose complete skills list cannot be displayed can only be denied.
func cgTruncatedApproval(card controlcard.Card, decision string) bool {
	return decision == record.DecisionApprove && card.Start != nil && card.Start.Skills != nil && card.Start.Skills.More > 0
}

var errSkillsTruncated = cgRefusal(record.CodeDecisionInvalid, "skills-truncated")

// challenge is the verb challenge: for a card that waits, at its digest, a
// decision of approve or deny, and a usable credential of the seat, it draws
// the control challenge ([controlcard.Card.Challenge]) of the gate's
// instance, the decision and a fresh nonce, and keeps it for one use by the
// seat's gate session, 5 minutes. It checks, in this order: the card waits
// (approval-void) and has not run out (approval-expired), the digest is the
// card's (binding-mismatch), the decision is approve or deny
// (decision-invalid), the credential is on the list (key-unknown), not revoked
// (key-revoked) and of a kind the verifier knows (kind-refused). Approving
// a key change also requires a signer off probation (key-probation).
func (s *ControlCards) challenge(src ownerwire.Source, g ownerwire.Gate, p ownerwire.SeatControlParams) (ownerwire.SeatControlChallenge, error) {
	s.mu.Lock()
	evs := s.sweepLocked()
	h, ok := s.cards[p.Card]
	var card controlcard.Card
	var digest, state string
	if ok {
		card, digest, state = h.card, h.digest, h.state
	}
	s.mu.Unlock()
	s.emit(evs)
	switch {
	case !ok || src.Principal != h.seatPrincipal || (state != cgPending && state != cgExpired):
		return ownerwire.SeatControlChallenge{}, cgRefusal(record.CodeApprovalVoid, "no control card of this id waits")
	case state == cgExpired:
		return ownerwire.SeatControlChallenge{}, cgRefusal(record.CodeApprovalExpired, "the control card ran out")
	case p.CardSHA256 != digest:
		return ownerwire.SeatControlChallenge{}, cgRefusal(record.CodeBindingMismatch, "the digest is not the card's")
	case !cgDecisionValid(p.Decision):
		return ownerwire.SeatControlChallenge{}, cgRefusal(record.CodeDecisionInvalid, "the decision is neither approve nor deny")
	case cgTruncatedApproval(card, p.Decision):
		return ownerwire.SeatControlChallenge{}, errSkillsTruncated
	}
	k, err := s.cfg.Auth.SeatKey(src.Principal, p.Credential)
	if err != nil {
		return ownerwire.SeatControlChallenge{}, err
	}
	// Every kind the verifier knows: on a managed host a credential is
	// paired only by root's ceremony.
	if !s.cfg.Auth.KindAccepted(k.Kind, "") {
		return ownerwire.SeatControlChallenge{}, seatauth.ErrKindRefused
	}
	if p.Decision == record.DecisionApprove && (card.Kind == controlcard.KindKeyAdd || card.Kind == controlcard.KindKeyRemove) {
		_, first, err := s.seatKeys(src.Principal)
		if err != nil {
			return ownerwire.SeatControlChallenge{}, err
		}
		if cgProbationary(k, first, s.cfg.Now()) {
			return ownerwire.SeatControlChallenge{}, seatauth.ErrKeyProbation
		}
	}
	store := s.cfg.Auth.Store()
	nonce, err := store.DrawNonce(ownerwire.NonceBytes)
	if err != nil {
		return ownerwire.SeatControlChallenge{}, err
	}
	ch, err := card.Challenge(g.Instance, p.Decision, nonce)
	if err != nil {
		return ownerwire.SeatControlChallenge{}, cgRefusal(record.CodeDecisionInvalid, "the challenge cannot be drawn for this card")
	}
	now := s.cfg.Now()
	e := &seatauth.Entry{Kind: seatauth.KindDecision, Session: src.Session, Principal: src.Principal, Nonce: nonce, Challenge: ch,
		Ends: now.Add(seatauth.ChallengeLife), EndsWall: now.Add(seatauth.ChallengeLife), Credential: k.ID, Subject: card.ID}
	if err := store.Add(e, now); err != nil {
		return ownerwire.SeatControlChallenge{}, err
	}
	return ownerwire.SeatControlChallenge{ChallengeID: e.ID, Challenge: bytes.Clone(ch), Nonce: bytes.Clone(nonce),
		ExpiresAt: record.FormatTime(e.EndsWall)}, nil
}

// decide is the verb decide. It checks, in this order, as the owner
// channel's seat decision does:
//
//  1. the envelope: the challenge id's grammar and the assertion's lengths
//     (bad-params, nothing burnt);
//  2. the challenge of this id, of the decision kind and of the seat's gate
//     session, is taken out of the store in one step and burnt whatever comes
//     next: none, an expired one, or one of another principal is
//     challenge-stale;
//  3. the card's id, its digest and the decision are of their form
//     (bad-params);
//  4. the assertion names the challenge's credential, byte for byte
//     (assertion-invalid), which is on the list (key-unknown), not revoked
//     (key-revoked) and of a kind the verifier knows (kind-refused);
//  5. the control challenge recomputed from the card, the digest and the
//     decision as sent, the gate's instance and the challenge's nonce is the
//     challenge's, in constant time (challenge-stale): nothing of the frame
//     can change between challenge and decide;
//  6. the assertion verifies against the stored credential, the challenge and
//     the gate's origin and relying party id, user verification required
//     (assertion-invalid). Its counter is raised.
//
// Then the commit: the card is claimed, waiting, unrun and at that digest
// (approval-void, approval-expired), the key is checked once more (a revoke
// that landed first wins: key-revoked, voiding a key-add), and the
// decision goes to the desk outside the service's mutex. A deny needs the same
// assertion as an approve.
func (s *ControlCards) decide(src ownerwire.Source, g ownerwire.Gate, p ownerwire.SeatControlParams) (ownerwire.SeatControlDecided, error) {
	a := p.Assertion
	// 1.
	if !record.IsLowerHex(p.ChallengeID, ownerwire.ChallengeIDLength) || !seatauth.AssertionShaped(a) {
		return ownerwire.SeatControlDecided{}, seatauth.ErrSeatParams
	}
	// 2.
	store := s.cfg.Auth.Store()
	e, err := store.Take(p.ChallengeID, seatauth.KindDecision, src.Session, s.cfg.Now())
	if err != nil {
		return ownerwire.SeatControlDecided{}, err
	}
	if e.Principal != src.Principal {
		return ownerwire.SeatControlDecided{}, seatauth.ErrChallengeStale
	}
	// 3.
	if !ownerwire.ValidControlCardID(p.Card) || !record.IsLowerHex(p.CardSHA256, 64) || !cgDecisionValid(p.Decision) {
		return ownerwire.SeatControlDecided{}, seatauth.ErrSeatParams
	}
	// 4.
	if seatkeys.KeyDisplayID(a.CredentialID) != e.Credential {
		return ownerwire.SeatControlDecided{}, fmt.Errorf("%w: %w", seatauth.ErrAssertionInvalid, errOtherCredential)
	}
	k, err := s.cfg.Auth.SeatKey(src.Principal, e.Credential)
	if err != nil {
		return ownerwire.SeatControlDecided{}, err
	}
	if !bytes.Equal(k.CredentialID, a.CredentialID) {
		return ownerwire.SeatControlDecided{}, fmt.Errorf("%w: %w", seatauth.ErrAssertionInvalid, errOtherCredential)
	}
	if !s.cfg.Auth.KindAccepted(k.Kind, "") {
		return ownerwire.SeatControlDecided{}, seatauth.ErrKindRefused
	}
	// 5.
	s.mu.Lock()
	h := s.cards[p.Card]
	s.mu.Unlock()
	if h == nil || h.digest != p.CardSHA256 || e.Subject != p.Card {
		return ownerwire.SeatControlDecided{}, seatauth.ErrChallengeStale
	}
	ch, err := h.card.Challenge(g.Instance, p.Decision, e.Nonce)
	if err != nil || subtle.ConstantTimeCompare(ch, e.Challenge) != 1 {
		return ownerwire.SeatControlDecided{}, seatauth.ErrChallengeStale
	}
	// 6. The zero policy: every kind the verifier knows.
	res, err := credkind.Policy{}.Verify(seatauth.CredentialOf(k), seatauth.InputOf(a), credkind.Expect{Challenge: e.Challenge, Origin: g.Origin, RPID: g.RPID})
	switch {
	case errors.Is(err, credkind.ErrNotAccepted), errors.Is(err, credkind.ErrKind):
		return ownerwire.SeatControlDecided{}, seatauth.ErrKindRefused
	case err != nil:
		return ownerwire.SeatControlDecided{}, fmt.Errorf("%w: %w", seatauth.ErrAssertionInvalid, err)
	}
	s.cfg.Auth.Verified(k, res, src.Session)
	return s.commit(src, p, deskcontrol.DecisionEvidence{DecisionDigest: hex.EncodeToString(e.Challenge), AssertionDigest: a.Digest(), SeatKeyID: e.Credential})
}

// commit claims the card, rechecks the key, and hands the decision to the
// desk, or to the start's decider, without the service's mutex.
func (s *ControlCards) commit(src ownerwire.Source, p ownerwire.SeatControlParams, evidence deskcontrol.DecisionEvidence) (ownerwire.SeatControlDecided, error) {
	s.authority.Lock()
	defer s.authority.Unlock()
	credential := evidence.SeatKeyID
	approve := p.Decision == record.DecisionApprove
	s.mu.Lock()
	evs := s.sweepLocked()
	h, ok := s.cards[p.Card]
	var refusal error
	switch {
	case !ok || src.Principal != h.seatPrincipal || (h.state != cgPending && h.state != cgExpired):
		refusal = cgRefusal(record.CodeApprovalVoid, "the control card does not wait for a decision")
	case h.state == cgExpired:
		refusal = cgRefusal(record.CodeApprovalExpired, "the control card ran out")
	case h.digest != p.CardSHA256:
		refusal = cgRefusal(record.CodeApprovalVoid, "the control card is not the one decided")
	case cgTruncatedApproval(h.card, p.Decision):
		refusal = errSkillsTruncated
	default:
		h.state = cgDeciding
	}
	s.mu.Unlock()
	s.emit(evs)
	if refusal != nil {
		return ownerwire.SeatControlDecided{}, refusal
	}
	// A revoke that landed before the commit wins. A held addition
	// must be paired afresh. Other cards can await another signer.
	if _, err := s.cfg.Auth.SeatKey(src.Principal, credential); err != nil {
		s.mu.Lock()
		var ended []CardEvent
		switch {
		case h.card.Kind == controlcard.KindKeyAdd:
			ended = append(ended, s.endLocked(h, cgVoid, credential))
		case h.request != "" && s.tombs[h.request]:
			ended = append(ended, s.endLocked(h, cgWithdrawn, ""))
		default:
			h.state = cgPending
		}
		s.mu.Unlock()
		s.emit(ended)
		return ownerwire.SeatControlDecided{}, err
	}
	line, err := s.apply(h, approve, evidence)
	state := cgDenied
	if approve {
		state = cgApproved
	}
	if errors.Is(err, seatkeys.ErrUncertain) {
		state = "uncertain"
	} else if err != nil {
		state = cgVoid
	}
	s.mu.Lock()
	ev := s.endLocked(h, state, credential)
	s.mu.Unlock()
	s.emit([]CardEvent{ev})
	s.logf("control cards: the %s card %s is %s", h.card.Kind, h.card.ID, state)
	switch {
	case errors.Is(err, seatkeys.ErrUncertain):
		return ownerwire.SeatControlDecided{}, err
	case errors.Is(err, seatkeys.ErrProbation):
		return ownerwire.SeatControlDecided{}, seatauth.ErrKeyProbation
	case errors.Is(err, seatkeys.ErrClockBack):
		return ownerwire.SeatControlDecided{}, seatauth.ErrClockBack
	case err != nil:
		return ownerwire.SeatControlDecided{}, cgRefusal(record.CodeApprovalVoid, "the desk voided the decision")
	}
	return ownerwire.SeatControlDecided{State: state, Line: line}, nil
}

// apply returns the line for the owner. An uncertain key write must be
// reconciled before reporting a definitive outcome.
func (s *ControlCards) apply(h *heldCard, approve bool, evidence deskcontrol.DecisionEvidence) (string, error) {
	switch h.card.Kind {
	case controlcard.KindWindow, controlcard.KindRenew:
		out, err := s.cfg.Desk.DecideVerified(h.request, approve, evidence)
		if err != nil {
			return "", err
		}
		what := "window"
		if h.card.Kind == controlcard.KindRenew {
			what = "renewal"
		}
		if !approve {
			return "the " + what + " was denied", nil
		}
		n := 0
		if out.Window != nil {
			n = len(out.Window.Targets)
		}
		verb := "window opened"
		if h.card.Kind == controlcard.KindRenew {
			verb = "window renewed"
		}
		return verb + " for " + cgLeads(n), nil
	case controlcard.KindKeyAdd:
		return s.applyKeyAdd(h, approve, evidence)
	case controlcard.KindKeyRemove:
		if !approve {
			return "the passkey stays paired", nil
		}
		// Serialize removal with publication of cards that need a live key.
		s.mu.Lock()
		err := s.cfg.Keys.RemoveOwnerKey(h.seatPrincipal, evidence.SeatKeyID, h.card.RemoveKeyID, h.card.SeatKeys, s.cfg.Now())
		s.mu.Unlock()
		if err != nil {
			return "", err
		}
		if h.card.SeatKeys == 1 {
			return "the last owner passkey was removed; owner recovery is required", nil
		}
		return "the owner passkey was removed", nil
	case controlcard.KindUnlock:
		if !approve {
			return "the unlock was denied; the desk stays locked", nil
		}
		// The lock the card was raised for, checked and lifted in one step
		// of the desk: an unlock and a new lock since make it void.
		if err := s.cfg.Desk.UnlockAt(h.principal, h.lock); err != nil {
			return "", err
		}
		return "the desk is unlocked and its brake is back on", nil
	case controlcard.KindStart:
		// The card rests on the window it was raised under: a window that
		// closed or was renewed since, heard by the service or not, makes
		// the decision void, and the decider is not called. So does a drop
		// of one of the window's targets, which keeps the epoch: the
		// service withdraws the card for a drop it hears while the card
		// waits, not for one that lands while it is being decided. This
		// check narrows the window to the call of the decider; it does not
		// close it, so the decider rechecks it under the desk's mutex
		// ([deskcontrol.Desk.RecheckStart], [StartDecider]).
		w := s.cfg.Desk.State(h.principal).Window
		if w == nil || w.Epoch != h.epoch {
			return "", deskcontrol.ErrNoWindow
		}
		if len(h.targets) == 0 || !slices.Equal(cgTargetsOf(w), h.targets) {
			return "", deskcontrol.ErrTargetNotHeld
		}
		decidedAt := s.cfg.Now()
		d, err := h.card.SeatStartDecision(decidedAt)
		if err != nil {
			return "", err
		}
		// The decider gets the digest the seat signed, or nothing.
		if d.CardSHA256 != h.digest {
			return "", ErrCardInvalid
		}
		if err := h.decider(approve, d, decidedAt); err != nil {
			return "", err
		}
		if approve {
			return "the start was approved", nil
		}
		return "the start was denied", nil
	}
	return "", deskcontrol.ErrBadRequest
}

// cgTargetsOf is the targets of w, in its order, without their launches: a
// start under the window rebinds its target's launch and keeps the target.
func cgTargetsOf(w *deskcontrol.Window) []deskcontrol.Target {
	if w == nil {
		return nil
	}
	ts := make([]deskcontrol.Target, 0, len(w.Targets))
	for _, r := range w.Targets {
		ts = append(ts, r.Target)
	}
	return ts
}

// cgLeads is a count of leads in words.
func cgLeads(n int) string {
	if n == 1 {
		return "1 lead"
	}
	return strconv.Itoa(n) + " leads"
}
