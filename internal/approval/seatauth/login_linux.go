package seatauth

import (
	"bytes"
	"context"
	"fmt"

	"ataniq/internal/approval/credkind"
	"ataniq/internal/approval/ownerwire"
	"ataniq/internal/approval/record"
	"ataniq/internal/approval/seatkeys"
)

// SeatLoginChallenge draws a login challenge for the seat's gate session
// (seat.login-challenge): 32 random bytes of nonce and the challenge
// ownerwire.LoginChallenge of the gate's instance and the nonce, kept 5
// minutes for one use by that session, and the raw ids of the credentials
// that may log in: on the list, not revoked, of a kind the verifier knows,
// newest first, at most [ownerwire.MaxLoginAllow]. It is never refused for
// room: the oldest login challenge is dropped when [MaxLoginChallenges]
// remain. The source must be a seat ([ErrNotSeat]); a list of keys that cannot
// be used is [ErrKeysUnavailable].
func (a *Auth) SeatLoginChallenge(_ context.Context, src ownerwire.Source, g ownerwire.Gate) (ownerwire.SeatLoginChallengeResult, error) {
	if err := SeatOnly(src); err != nil {
		return ownerwire.SeatLoginChallengeResult{}, err
	}
	if err := CheckGate(g); err != nil {
		return ownerwire.SeatLoginChallengeResult{}, err
	}
	_, keys, err := a.usableKeys()
	if err != nil {
		return ownerwire.SeatLoginChallengeResult{}, err
	}
	allow := [][]byte{}
	for i := len(keys) - 1; i >= 0 && len(allow) < ownerwire.MaxLoginAllow; i-- {
		if k := keys[i]; !k.Revoked && k.Class == seatkeys.ClassOwner && keyOf(k, src.Principal) && a.KindAccepted(k.Kind, "") {
			allow = append(allow, bytes.Clone(k.CredentialID))
		}
	}
	nonce, err := a.store.DrawNonce(ownerwire.NonceBytes)
	if err != nil {
		return ownerwire.SeatLoginChallengeResult{}, err
	}
	ch, err := ownerwire.LoginChallenge(g.Instance, nonce)
	if err != nil {
		return ownerwire.SeatLoginChallengeResult{}, err
	}
	raw, wall := a.cfg.Now()
	e := &Entry{Kind: KindLogin, Session: src.Session, Principal: src.Principal, Nonce: nonce, Challenge: ch,
		Ends: raw.Add(ChallengeLife), EndsWall: wall.Add(ChallengeLife)}
	if err := a.store.Add(e, raw); err != nil {
		return ownerwire.SeatLoginChallengeResult{}, err
	}
	return ownerwire.SeatLoginChallengeResult{
		ChallengeID: e.ID, Challenge: bytes.Clone(ch), Nonce: bytes.Clone(nonce),
		ExpiresAt: record.FormatTime(e.EndsWall), Allow: allow,
	}, nil
}

// SeatLogin takes an assertion over a login challenge (seat.login) and
// answers the credential that made it. It decides nothing, and keeps no
// session. In order: the source is a seat ([ErrNotSeat]), the gate's values
// and the params' envelope of their form ([ErrGate], [ErrSeatParams], nothing
// burnt); the entry of this id, of the login kind and of the source's session
// is taken and burnt ([ErrChallengeStale] for none, an expired one or one of
// another principal); the credential is found by the assertion's credential
// id, byte for byte, on the list ([ErrKeyUnknown], [ErrKeyRevoked]), of a kind
// the verifier knows ([ErrKindRefused]: a login belongs to no project, so no
// project's policy is asked); and the assertion verifies against it with the
// entry's challenge and the gate's origin and relying party id
// ([ErrAssertionInvalid]). The verified counter is kept ([Auth.Verified]).
func (a *Auth) SeatLogin(_ context.Context, src ownerwire.Source, g ownerwire.Gate, p ownerwire.SeatLoginParams) (ownerwire.SeatLoginResult, error) {
	if err := SeatOnly(src); err != nil {
		return ownerwire.SeatLoginResult{}, err
	}
	if err := CheckGate(g); err != nil {
		return ownerwire.SeatLoginResult{}, err
	}
	if !record.IsLowerHex(p.ChallengeID, ownerwire.ChallengeIDLength) || !AssertionShaped(p.Assertion) {
		return ownerwire.SeatLoginResult{}, ErrSeatParams
	}
	raw, _ := a.cfg.Now()
	e, err := a.store.Take(p.ChallengeID, KindLogin, src.Session, raw)
	if err != nil {
		return ownerwire.SeatLoginResult{}, err
	}
	if e.Principal != src.Principal {
		return ownerwire.SeatLoginResult{}, ErrChallengeStale
	}
	k, err := a.SeatKey(src.Principal, seatkeys.KeyDisplayID(p.Assertion.CredentialID))
	if err != nil {
		return ownerwire.SeatLoginResult{}, err
	}
	if !bytes.Equal(k.CredentialID, p.Assertion.CredentialID) {
		return ownerwire.SeatLoginResult{}, ErrKeyUnknown
	}
	if !a.KindAccepted(k.Kind, "") {
		return ownerwire.SeatLoginResult{}, ErrKindRefused
	}
	res, err := credkind.Verify(CredentialOf(k), InputOf(p.Assertion), credkind.Expect{Challenge: e.Challenge, Origin: g.Origin, RPID: g.RPID})
	if err != nil {
		return ownerwire.SeatLoginResult{}, fmt.Errorf("%w: %w", ErrAssertionInvalid, err)
	}
	a.Verified(k, res, src.Session)
	return ownerwire.SeatLoginResult{Credential: k.ID, CredentialID: bytes.Clone(k.CredentialID), Kind: k.Kind}, nil
}
