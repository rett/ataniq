package leaddaemon

import (
	"errors"
	"slices"
	"strings"
	"time"

	"ataniq/internal/approval/controlcard"
	"ataniq/internal/approval/record"
	"ataniq/internal/approval/seatauth"
	"ataniq/internal/approval/seatkeys"
	"ataniq/internal/controljournal"
	"ataniq/internal/deskcontrol"
)

// sweepKeyAdds runs before the gate or admin service can accept a request.
// A crash and an uncertain append both leave approved open. Recovery can
// put a different key with the same display ID on the list.
// Never replay the approval or infer absence from an unusable list.
func (s *ControlCards) sweepKeyAdds(open []controljournal.OpenKeyAdd) error {
	if len(open) == 0 {
		return nil
	}
	keys, readErr := s.cfg.Keys.EnrollmentKeys()
	var blocked error
	for _, card := range open {
		end := cgWithdrawn
		if card.Reason == cgApproved {
			if readErr != nil {
				s.logf("control cards: key-add %s remains approved: %s", card.CardID, SafeText(readErr.Error()))
				blocked = seatauth.ErrOwnerRecovery
				continue
			}
			end = cgVoid
			if slices.ContainsFunc(keys, func(k seatkeys.StoredKey) bool {
				return k.ID == card.NewKeyID && record.Digest(k.CredentialID) == card.CredentialSHA256 &&
					record.Digest(k.PublicKey) == card.KeySHA256
			}) {
				end = "applied"
			}
		}
		if err := s.cfg.Journal(controljournal.Record{Kind: controljournal.KindKeyAdd, CardID: card.CardID, Reason: end}); err != nil {
			s.logf("control cards: cannot journal key-add %s for %s: %s", end, card.CardID, SafeText(err.Error()))
			return errors.Join(blocked, err)
		}
		if end == cgWithdrawn {
			continue
		}
		// As for live decisions, seat notices carry a kind and no text.
		s.QueueNotice(Notice{Kind: "key-add-" + end, Principal: s.cfg.Desks[0].Principal, At: s.cfg.Now()})
		if end == cgVoid {
			s.logf("seat: A credential add was approved and not completed. Pair it again.")
		} else {
			s.logf("seat: The approved credential add was completed for %s.", card.NewKeyID)
		}
	}
	return blocked
}

func (s *ControlCards) addBlocked() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.keyAddSweepErr
}

// A failed end leaves the journal in need of reconciliation. Expiry can
// run on a seat read without authority, so publish the failure under mu.
func (s *ControlCards) journalKeyAddDecision(r controljournal.Record) error {
	err := s.cfg.Journal(r)
	if err != nil && r.Reason != cgApproved {
		s.mu.Lock()
		s.keyAddSweepErr = err
		s.mu.Unlock()
	}
	return err
}

// checkKeyAdd runs with authority and pmu held. Only an explicit replacement
// can withdraw a pending add. Never replace a card claimed for a decision.
func (s *ControlCards) checkKeyAdd(p AdminPairCodeParams) error {
	// EnrollmentKeys refuses an all-revoked list. Use history only to
	// decide whether to withdraw. PairStart still checks enrollment.
	recovering := false
	if p.Replace && !p.Add {
		keys, err := s.cfg.Keys.Keys()
		recovering = err == nil && !slices.ContainsFunc(keys, func(k seatkeys.StoredKey) bool {
			return !k.Revoked && k.Class == seatkeys.ClassOwner && s.cfg.Auth.KindAccepted(k.Kind, "")
		})
	}
	s.mu.Lock()
	if s.expiringAdd {
		s.mu.Unlock()
		return seatauth.ErrPairingOpen
	}
	evs := s.sweepLocked()
	var pending *heldCard
	for _, h := range s.cards {
		if h.card.Kind != controlcard.KindKeyAdd || !h.occupiesSlot() {
			continue
		}
		if !p.Replace || h.state != cgPending || pending != nil {
			s.mu.Unlock()
			s.emit(evs)
			return seatauth.ErrPairingOpen
		}
		pending = h
	}
	if pending != nil {
		if !p.Add && !recovering {
			s.mu.Unlock()
			s.emit(evs)
			return seatauth.ErrEnrolled
		}
		evs = append(evs, s.endLocked(pending, cgWithdrawn, ""))
	}
	s.mu.Unlock()
	var err error
	if pending != nil {
		err = s.journalKeyAddDecision(controljournal.Record{Kind: controljournal.KindKeyAdd, CardID: pending.card.ID, Reason: cgWithdrawn})
	}
	s.emit(evs)
	if p.Add {
		// This check may itself have expired a card.
		return s.addBlocked()
	}
	return err
}

// applyKeyAdd holds authority throughout. The journal must have synced
// the approval before the key list can change. Only a definite refusal
// may close an approval as void.
func (s *ControlCards) applyKeyAdd(h *heldCard, approve bool, evidence deskcontrol.DecisionEvidence) (string, error) {
	add, held := h.card.AddKey, h.addKey
	if add == nil || held == nil || add.Principal != h.seatPrincipal || held.Principal != add.Principal {
		return "", ErrCardInvalid
	}
	reason := cgDenied
	if approve {
		reason = cgApproved
	}
	if err := s.journalKeyAddDecision(controljournal.Record{Kind: controljournal.KindKeyAdd, CardID: h.card.ID,
		Reason: reason, SeatKeyID: evidence.SeatKeyID, DecisionDigest: evidence.DecisionDigest,
		AssertionDigest: evidence.AssertionDigest}); err != nil {
		s.logf("control cards: cannot journal key-add %s for %s: %s", reason, h.card.ID, SafeText(err.Error()))
		return "", err
	}
	if !approve {
		// Denied is already final in the control journal. The separate
		// rejection log holds only the fingerprint, never the key.
		if err := s.cfg.Keys.RecordPairRejection(seatkeys.RejectedPairing{ID: add.ID, Words: held.Words, At: s.cfg.Now()}); err != nil {
			s.logf("control cards: cannot record pairing rejection for %s: %s", h.card.ID, SafeText(err.Error()))
		}
		return "the passkey addition was denied", nil
	}
	h.addApproved = true
	digests := seatkeys.CardDigests{CredentialSHA256: add.CredentialSHA256, KeySHA256: add.KeySHA256}
	floor := s.cfg.NewestAt()
	if err := s.cfg.Keys.AddOwnerKey(add.Principal, evidence.SeatKeyID, *held, digests, h.card.SeatKeys, s.cfg.Now(), floor); err != nil {
		return "", err
	}
	if err := s.journalKeyAddDecision(controljournal.Record{Kind: controljournal.KindKeyAdd, CardID: h.card.ID, Reason: "applied"}); err != nil {
		// The key is live. Leave approved open for reconciliation.
		s.logf("control cards: key added but cannot journal applied for %s: %s", h.card.ID, SafeText(err.Error()))
		return "", errors.Join(seatkeys.ErrUncertain, err)
	}
	return "paired " + add.ID + " (" + held.Kind + ") " + held.Words, nil
}

// keyAddEnded runs once per end, even without a logging sink. Replacement
// writes withdrawn itself so a failed write can refuse the new code.
// An uncertain write has no closing record.
func (s *ControlCards) keyAddEnded(e CardEvent) {
	if e.Kind == CardExpired || e.Kind == CardVoid {
		reason := string(e.Kind)
		// A void decision before durable approval only withdraws the
		// raised card. The journal reserves void for an approved add.
		if e.Kind == CardVoid && !e.addApproved {
			reason = cgWithdrawn
		}
		err := s.journalKeyAddDecision(controljournal.Record{Kind: controljournal.KindKeyAdd, CardID: e.Card, Reason: reason})
		if err != nil {
			s.logf("control cards: cannot journal key-add %s for %s: %s", reason, e.Card, SafeText(err.Error()))
		}
	}
	s.cfg.Auth.PairCardEnded()
	if e.Kind == CardExpired {
		s.mu.Lock()
		s.expiringAdd = false
		s.mu.Unlock()
	}
	// Like other gate-wide notices, use the managed desk. The seat's
	// decision line carries the fingerprint. Queued notices carry no text.
	s.QueueNotice(Notice{Kind: "key-add-" + string(e.Kind), Principal: s.cfg.Desks[0].Principal, At: e.At})
}

// raiseKeyAdd runs under the same authority and pairing locks as PairHold.
// The held credential stays in memory. Only its fingerprints and claims
// belong on the card, and only the identifiers and digests in the journal.
func (s *ControlCards) raiseKeyAdd(key seatkeys.NewKey) (ref CardRef, err error) {
	defer func() {
		if err != nil {
			s.cfg.Auth.PairCardEnded()
		}
	}()
	keys, _, err := s.seatKeys(key.Principal)
	if err != nil {
		return CardRef{}, err
	}
	if len(keys) == 0 {
		return CardRef{}, seatauth.ErrOwnerRecovery
	}
	id, err := s.cardID()
	if err != nil {
		return CardRef{}, err
	}
	code, err := s.coder.Next()
	if err != nil {
		return CardRef{}, err
	}
	now := s.cfg.Now()
	h := &heldCard{seatPrincipal: key.Principal, addKey: &key, asked: now, expires: now.Add(5 * time.Minute)}
	add := &controlcard.AddKey{
		Principal: key.Principal, ID: seatkeys.KeyDisplayID(key.CredentialID),
		CredentialSHA256: record.Digest(key.CredentialID), KeySHA256: record.Digest(key.PublicKey),
		Words: strings.Split(key.Words, " "), Kind: key.Kind, AAGUID: seatauth.FormatAAGUID(key.AAGUID),
		BackupEligible: key.BackupEligible, BackupState: key.BackupState, Expires: record.FormatTime(h.expires),
	}
	card := controlcard.Card{Schema: controlcard.Schema, Kind: controlcard.KindKeyAdd, ID: id, Code: code,
		Home:      controlcard.Home{Name: s.cfg.HomeName, Gate: s.cfg.Gate.Instance},
		Requested: record.FormatTime(now), SeatKeys: len(keys), AddKey: add}
	if err := encodeHeldCard(h, card); err != nil {
		return CardRef{}, err
	}

	// Reserve before the journal can create its rollback marker. The slot
	// counts against capacity but cannot be shown, swept or decided.
	h.state = cgReserved
	s.mu.Lock()
	evs := s.sweepLocked()
	err = s.insertLocked(h)
	s.mu.Unlock()
	s.emit(evs)
	if err != nil {
		return CardRef{}, err
	}

	// Journal.Event ensures and syncs the marker before appending raised.
	err = s.cfg.Journal(controljournal.Record{Kind: controljournal.KindKeyAdd, Reason: string(CardRaised),
		CardID: id, CardDigest: h.digest, Principal: add.Principal, NewKeyID: add.ID,
		CredentialSHA256: add.CredentialSHA256, KeySHA256: add.KeySHA256})
	s.mu.Lock()
	if err != nil {
		delete(s.cards, id)
		s.mu.Unlock()
		return CardRef{}, err
	}
	h.state = cgPending
	s.mu.Unlock()
	s.emit([]CardEvent{s.event(h, CardRaised, "")})
	owner := key.Principal
	if owner == "" {
		owner = "this gate's owner"
	}
	s.logf("control cards: raised a %s card %s for %s", card.Kind, id, owner)
	return CardRef{ID: id, Code: code, ExpiresAt: h.expires}, nil
}
