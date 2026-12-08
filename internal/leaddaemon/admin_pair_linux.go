package leaddaemon

import (
	"errors"

	"ataniq/internal/approval/ownerwire"
	"ataniq/internal/approval/record"
	"ataniq/internal/approval/seatauth"
	"ataniq/internal/approval/seatkeys"
)

// This file is root's side of the pairing of the first seat credential (N4
// 4.2, Q1 (a), residual 8): the code, the status, the confirm and the reject,
// on the admin socket. Root alone pairs only the first credential that can log
// in. Once the list holds one, a later credential needs an existing seat
// credential's confirmation, which no card offers yet: root's pair.code and
// pair.confirm refuse it with seat-confirm-needed. The credential is written
// through the key store of the seat's authentication.

// pair runs the pairing operations; decode reads the request's params.
func (s *Admin) pair(op AdminOp, decode func(any) error) (any, error) {
	switch op {
	case AdminPairCode:
		var p AdminPairCodeParams
		if err := decode(&p); err != nil {
			return nil, err
		}
		code, ends, err := s.cfg.Pairing.PairStart(p.Replace)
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
		return s.cfg.Pairing.PairStatus(), nil
	case AdminPairConfirm:
		var p AdminPendingParams
		if err := decode(&p); err != nil {
			return nil, err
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
