package leaddaemon

import (
	"errors"

	"ataniq/internal/approval/record"
	"ataniq/internal/approval/seatauth"
)

// This file is root's side of the pairing of the first seat credential (N4
// 4.2, Q1 (a), residual 8): the code, the status, the confirm and the reject,
// on the admin socket. Root alone pairs only the first credential that can log
// in. Once the list holds one, a later credential needs an existing seat
// credential's confirmation, which no card offers yet: root's pair.code and
// pair.confirm refuse it with seat-confirm-needed. The credential is written
// through the key store of the seat's authentication.

// unverifiedKind is the kind of a credential that can never log in.
const unverifiedKind = "unverified"

// seatCredentialListed reports whether the list holds a credential that can
// log in: one that is not revoked and whose kind is not unverified.
func (s *Admin) seatCredentialListed() (bool, error) {
	keys, err := s.cfg.Keys.Keys()
	if err != nil {
		return false, refuse(AdminKeysUnavailable)
	}
	for _, k := range keys {
		if !k.Revoked && k.Kind != unverifiedKind {
			return true, nil
		}
	}
	return false, nil
}

// pair runs the pairing operations; decode reads the request's params.
func (s *Admin) pair(op AdminOp, decode func(any) error) (any, error) {
	switch op {
	case AdminPairCode:
		var p AdminPairCodeParams
		if err := decode(&p); err != nil {
			return nil, err
		}
		if listed, err := s.seatCredentialListed(); err != nil {
			return nil, err
		} else if listed {
			return nil, refuse(AdminSeatConfirmNeeded)
		}
		code, ends, err := s.cfg.Pairing.PairStart(p.Replace)
		if err != nil {
			return nil, pairRefusal(err)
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
		// A credential may have been added since the code was made: the rule
		// is checked again, and the pending credential stays pending.
		if listed, err := s.seatCredentialListed(); err != nil {
			return nil, err
		} else if listed {
			return nil, refuse(AdminSeatConfirmNeeded)
		}
		k, err := s.cfg.Pairing.PairConfirm(p.PendingID)
		if err != nil {
			return nil, pairRefusal(err)
		}
		s.logf("admin: paired the credential %s", k.ID)
		return AdminPaired{ID: k.ID, Words: k.Words, Kind: k.Kind}, nil
	case AdminPairReject:
		var p AdminPendingParams
		if err := decode(&p); err != nil {
			return nil, err
		}
		if err := s.cfg.Pairing.PairReject(p.PendingID); err != nil {
			return nil, pairRefusal(err)
		}
		s.logf("admin: rejected the pending credential")
		return AdminEmpty{}, nil
	}
	return nil, refuse(AdminUnknownOp)
}

// pairRefusal is the word of an error of the seat's authentication: the
// errors whose gate codes name a fact of the pairing or of the list map to
// the admin words; any other is failed.
func pairRefusal(err error) error {
	for _, m := range []struct {
		err  error
		word string
	}{
		{seatauth.ErrPairingOpen, AdminPairingOpen},
		{seatauth.ErrNoPairing, AdminNoPairing},
		{seatauth.ErrPairingChanged, AdminPairingChanged},
		{seatauth.ErrPairingExpired, AdminPairingExpired},
		{seatauth.ErrKeysUnavailable, AdminKeysUnavailable},
		{seatauth.ErrKeysFull, AdminKeysFull},
	} {
		if errors.Is(err, m.err) {
			return refuse(m.word)
		}
	}
	return err
}
