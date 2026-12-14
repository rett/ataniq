package leaddaemon

import (
	"errors"
	"time"

	"ataniq/internal/approval/ownerwire"
	"ataniq/internal/approval/record"
	"ataniq/internal/approval/seatauth"
	"ataniq/internal/approval/seatkeys"
)

// Root's side of both pairing ceremonies runs on the admin socket (N4 4.2,
// Q1 (a), residual 8). Only the first credential goes straight onto the list
// at confirmation. Once enrolled, root must explicitly start an add. After
// comparing the words, root's confirmation hands the credential to a key-add
// card for the presenting principal. An existing owner key must approve it.

// pair runs the pairing operations; decode reads the request's params.
func (s *Admin) pair(op AdminOp, decode func(any) error) (any, error) {
	// Serialize starts and confirms with card commits. The daemon's pmu
	// spans the card check and the pairing call, including seat.pair on
	// the other side. Auth takes its private lock inside each call.
	s.cfg.authority.Lock()
	defer s.cfg.authority.Unlock()
	s.cfg.pmu.Lock()
	defer s.cfg.pmu.Unlock()
	switch op {
	case AdminPairCode:
		var p AdminPairCodeParams
		if err := decode(&p); err != nil {
			return nil, err
		}
		code, ends, err := s.startPairing(p)
		if err != nil {
			return nil, s.pairRefusal(op, err)
		}
		s.logf("admin: a pairing code was made")
		return AdminPairCodeResult{Code: code, ExpiresAt: record.FormatTime(ends)}, nil
	case AdminPairStatus:
		var p AdminEmpty
		if err := decode(&p); err != nil {
			return nil, err
		}
		st := s.cfg.Pairing.PairStatus()
		// Auth remembers a handoff even if the reservation or write
		// failed. Report a card only while one actually waits or decides.
		if st.Phase == AdminPhaseCard && s.cfg.keyAdds.checkKeyAdd(AdminPairCodeParams{}) == nil {
			st = AdminPairState{Phase: AdminPhaseNone}
		}
		return st, nil
	case AdminPairConfirm:
		var p AdminPendingParams
		if err := decode(&p); err != nil {
			return nil, err
		}
		if s.hold != nil {
			if err := s.cfg.keyAdds.checkKeyAdd(AdminPairCodeParams{}); err != nil {
				return nil, s.pairRefusal(op, err)
			}
			key, err := s.hold(p.PendingID)
			if err != nil {
				if errors.Is(err, seatauth.ErrNoPairing) && s.cfg.Pairing.PairStatus().Phase == ownerwire.PairExpired {
					err = seatauth.ErrPairingExpired
				}
				return nil, s.pairRefusal(op, err)
			}
			ref, err := s.cfg.keyAdds.raiseKeyAdd(key)
			if err != nil {
				return nil, s.pairRefusal(op, err)
			}
			return AdminPaired{ID: seatkeys.KeyDisplayID(key.CredentialID), Words: key.Words, Kind: key.Kind,
				Card: ref.ID, Code: ref.Code}, nil
		}
		// The store checks bootstrap and commits the key in one locked step.
		k, err := s.cfg.Pairing.PairConfirm(p.PendingID)
		if err != nil {
			return nil, s.pairRefusal(op, err)
		}
		s.logf("admin: paired the credential %s", k.ID)
		return AdminPaired{ID: k.ID, Words: k.Words, Kind: k.Kind}, nil
	case AdminPairReject:
		var p AdminPendingParams
		if err := decode(&p); err != nil {
			return nil, err
		}
		if err := s.cfg.Pairing.PairReject(p.PendingID); err != nil {
			return nil, s.pairRefusal(op, err)
		}
		s.logf("admin: rejected the pending credential")
		return AdminEmpty{}, nil
	}
	return nil, refuse(AdminUnknownOp)
}

// Change the confirmation path only after a successful start. In particular,
// a refused attempt to replace a code must leave the old pairing intact.
func (s *Admin) startPairing(p AdminPairCodeParams) (code string, ends time.Time, err error) {
	check := func() error { return s.cfg.keyAdds.checkKeyAdd(p) }
	if !p.Add {
		if err := check(); err != nil {
			return "", time.Time{}, err
		}
		code, ends, err = s.cfg.Pairing.PairStart(p.Replace)
		if err == nil {
			s.hold = nil
		}
		return code, ends, err
	}
	if err := s.cfg.keyAdds.addBlocked(); err != nil {
		return "", time.Time{}, err
	}
	auth, ok := s.cfg.Pairing.(*seatauth.Auth)
	if !ok {
		return "", time.Time{}, errors.New("admin: pairing does not support adds")
	}
	if p.Replace {
		// This check also withdraws a pending card. Run it only after
		// the new code is ready, before the seat can present it.
		code, ends, err = seatauth.ReplaceAdd(auth, check)
	} else if err = check(); err == nil {
		code, ends, err = seatauth.PairStart(auth, false, true)
	}
	if err == nil {
		s.hold = auth.PairHold
	}
	return code, ends, err
}

// pairRefusal is the word of an error of the seat's authentication: the
// errors whose gate codes name a fact of the pairing or of the list map to
// the admin words; any other is failed.
func (s *Admin) pairRefusal(op AdminOp, err error) error {
	if op == AdminPairConfirm && errors.Is(err, seatauth.ErrOwnerRecovery) {
		s.logf("admin: pair confirm: %s", SafeText(err.Error()))
		return &adminRefused{word: AdminOwnerRecovery, credentialUncertain: errors.Is(err, seatkeys.ErrFirstCredentialUncertain)}
	}
	for _, m := range []struct {
		err  error
		word string
	}{
		{seatauth.ErrPairingOpen, AdminPairingOpen},
		{seatauth.ErrNoPairing, AdminNoPairing},
		{seatauth.ErrPairingChanged, AdminPairingChanged},
		{seatauth.ErrPairingExpired, AdminPairingExpired},
		{seatauth.ErrOwnerRecovery, AdminOwnerRecovery},
		{seatauth.ErrCredentialInvalid, AdminCredentialInvalid},
		{seatauth.ErrEnrolled, AdminSeatConfirmNeeded},
		{seatauth.ErrNotEnrolled, AdminNotEnrolled},
		{seatauth.ErrKeysUnavailable, AdminKeysUnavailable},
		{seatauth.ErrKeysFull, AdminKeysFull},
	} {
		if errors.Is(err, m.err) {
			return refuse(m.word)
		}
	}
	return err
}

// FirstCredentialRecovery is the fixed guidance for the admin and owner replies.
const FirstCredentialRecovery = seatauth.FirstCredentialRecovery

// PairOwnerRecovery is the ordinary guidance for an owner recovery at confirm.
const PairOwnerRecovery = ownerwire.OwnerRecovery
