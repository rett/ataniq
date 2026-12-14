package leaddaemon

import (
	"strings"
	"time"

	"ataniq/internal/approval/controlcard"
	"ataniq/internal/approval/record"
	"ataniq/internal/approval/seatauth"
	"ataniq/internal/approval/seatkeys"
	"ataniq/internal/controljournal"
)

// checkKeyAdd runs with authority and pmu held. Only an explicit replacement
// can withdraw a pending add. Never replace a card claimed for a decision.
func (s *ControlCards) checkKeyAdd(replace bool) error {
	s.mu.Lock()
	evs := s.sweepLocked()
	var pending *heldCard
	for _, h := range s.cards {
		if h.card.Kind != controlcard.KindKeyAdd || !h.occupiesSlot() {
			continue
		}
		if !replace || h.state != cgPending || pending != nil {
			s.mu.Unlock()
			s.emit(evs)
			return seatauth.ErrPairingOpen
		}
		pending = h
	}
	if pending != nil {
		evs = append(evs, s.endLocked(pending, cgWithdrawn, ""))
	}
	s.mu.Unlock()
	var err error
	if pending != nil {
		err = s.cfg.Journal(controljournal.Record{Kind: controljournal.KindKeyAdd, CardID: pending.card.ID, Reason: cgWithdrawn})
	}
	s.emit(evs)
	return err
}

// raiseKeyAdd runs under the same authority and pairing locks as PairHold.
// The held credential stays in memory. Only its fingerprints and claims
// belong on the card, and only the identifiers and digests in the journal.
func (s *ControlCards) raiseKeyAdd(key seatkeys.NewKey) (CardRef, error) {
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
