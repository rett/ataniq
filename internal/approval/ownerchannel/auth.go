package ownerchannel

import (
	"fmt"

	"ataniq/internal/approval/seatauth"
)

// This file is the service's adapter to the seat's authentication, which is
// package seatauth's: the login, the store of challenges, the check of an
// assertion against a stored key, the sign counter and the pairing. That
// package has errors of its own, with the words the seat gate answers, and
// imports nothing of this one. The service's errors keep their identity, text
// and word (gate.go and its tests hold them), so every error the leaf returns
// goes through [mapAuth] before a caller of the service sees it.

// authPairs pairs each error of package seatauth with the error of this
// package it stands for. The leaf's text begins "seatauth:" and the service's
// "ownerchannel:", and the two have the same word.
var authPairs = []struct{ leaf, svc error }{
	{seatauth.ErrOwnerRecovery, ErrOwnerRecovery},
	{seatauth.ErrEnrolled, ErrEnrolled},
	{seatauth.ErrNotEnrolled, ErrNotEnrolled},
	{seatauth.ErrKeysUnavailable, ErrKeysUnavailable},
	{seatauth.ErrKeysFull, ErrKeysFull},
	{seatauth.ErrKeyUnknown, ErrKeyUnknown},
	{seatauth.ErrPairingOpen, ErrPairingOpen},
	{seatauth.ErrNoPairing, ErrNoPairing},
	{seatauth.ErrPairingExpired, ErrPairingExpired},
	{seatauth.ErrPairingChanged, ErrPairingChanged},
	{seatauth.ErrPairRefused, ErrPairRefused},
	{seatauth.ErrCredentialInvalid, ErrCredentialInvalid},
	{seatauth.ErrSeatParams, ErrSeatParams},
	{seatauth.ErrChallengeStale, ErrChallengeStale},
	{seatauth.ErrChallengesFull, ErrChallengesFull},
	{seatauth.ErrAssertionInvalid, ErrAssertionInvalid},
	{seatauth.ErrKeyRevoked, ErrKeyRevoked},
	{seatauth.ErrKeyProbation, ErrKeyProbation},
	{seatauth.ErrClockBack, ErrClockBack},
	{seatauth.ErrKindRefused, ErrKindRefused},
	{seatauth.ErrNotSeat, ErrNotSeat},
	{seatauth.ErrPrincipal, ErrPrincipal},
	{seatauth.ErrGate, errGate},
}

// mapAuth turns an error of package seatauth into what the service answers:
//
//   - a sentinel of the leaf becomes the sentinel of this package of the same
//     name, itself, so that == holds;
//   - an error that wraps one, as the leaf makes them (the sentinel, a colon
//     and a cause), becomes the service's sentinel wrapping the same cause, so
//     that errors.Is finds both and the text begins with the sentinel's;
//   - any other error, a [*record.Error] among them, passes unchanged.
func mapAuth(err error) error {
	if err == nil {
		return nil
	}
	for _, p := range authPairs {
		if err == p.leaf {
			return p.svc
		}
	}
	if u, ok := err.(interface{ Unwrap() []error }); ok {
		if parts := u.Unwrap(); len(parts) == 2 {
			for _, p := range authPairs {
				if parts[0] == p.leaf {
					return fmt.Errorf("%w: %w", p.svc, parts[1])
				}
			}
		}
	}
	return err
}
