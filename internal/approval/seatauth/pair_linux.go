package seatauth

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"ataniq/internal/approval/credkind"
	"ataniq/internal/approval/ownerwire"
	"ataniq/internal/approval/record"
	"ataniq/internal/approval/seatkeys"
	"ataniq/internal/approval/seatpair"
)

// pairing is the state of the one pairing an [Auth] holds, in memory. A
// restart abandons it: the new Auth has none.
type pairing struct {
	p *seatpair.Pairing
	// at is the time handed to the pairing's clock by the call that is
	// running, so that the code's time and the time shown are one. It is the
	// clock's own reading, monotonic part included (see [Config].Now): the
	// pairing's deadlines are measured by it. What is shown and journaled is
	// the wall reading of the same call.
	at time.Time
	// live is whether a pairing was started and not ended by a confirm, a
	// reject or a replacement; with the phase none it reads as expired.
	live bool
	// add binds the code to an add. card records a successful handoff
	// until the card ends, without retaining the credential.
	add, card bool
	// ends is when the code ends while the pairing waits, and when the
	// pending credential ends while one is pending; it is kept after.
	ends time.Time
	// id is the display id of the pending credential.
	id string
	// claim is the pending credential as package credkind registered it from
	// the registration the seat relayed: its kind and what its authenticator
	// claimed. It is nil for a credential presented without one, and whenever
	// id is "".
	claim *credkind.Credential
	// principal is the principal of the seat that presented the pending
	// credential, "" for the scratch owner channel's. The confirm is what binds
	// the credential to it: it is the attended step, and the desk shows the
	// credential's words, never a principal a seat named in what it sent.
	principal string
}

// drop forgets the pairing mode and the pending credential's details.
func (p *pairing) drop() { p.add, p.id, p.claim, p.principal = false, "", nil, "" }

// PairStart keeps the first-pairing port for callers that cannot request adds.
func (a *Auth) PairStart(replace bool) (string, time.Time, error) {
	return PairStart(a, replace, false)
}

// PairStart starts the pairing of a phone: it makes the one-time code, which
// is in the answer and nowhere else (not in a notice, an error or any other
// answer), and which lives ten minutes ([seatpair.CodeLifetime]), for one use
// and five wrong tries. ends is when the code ends, as wall time. While a
// pairing is open the start is refused with [ErrPairingOpen], unless replace is
// set, which ends that pairing and its code. The list of keys, which a pairing
// is of no use without, must be usable. The caller has checked who may start it.
// An add requires prior enrollment and can only be confirmed by [Auth.PairHold].
func PairStart(a *Auth, replace, add bool) (code string, ends time.Time, err error) {
	a.pmu.Lock()
	defer a.pmu.Unlock()
	return a.startPairing(a.pr, replace, add)
}

// ReplaceAdd prepares a replacement without publishing its code. The caller
// serializes pairing operations and card decisions throughout, including
// while withdraw journals the old card outside the private pairing lock.
func ReplaceAdd(a *Auth, withdraw func() error) (string, time.Time, error) {
	next := newPairing(a.cfg)
	a.pmu.Lock()
	code, ends, err := a.startPairing(next, true, true)
	a.pmu.Unlock()
	if err != nil {
		return "", time.Time{}, err
	}
	if err := withdraw(); err != nil {
		return "", time.Time{}, err
	}
	a.pmu.Lock()
	a.pr = next
	a.pmu.Unlock()
	return code, ends, nil
}

func (a *Auth) startPairing(pr *pairing, replace, add bool) (code string, ends time.Time, err error) {
	mono, now := a.cfg.Now()
	_, keysForStart, err := a.usableKeys()
	if err != nil {
		return "", time.Time{}, err
	}
	if add && len(keysForStart) == 0 {
		return "", time.Time{}, ErrNotEnrolled
	}
	if !add && len(keysForStart) != 0 {
		return "", time.Time{}, ErrEnrolled
	}
	pr.at = mono
	code, err = pr.p.Start(replace)
	switch {
	case errors.Is(err, seatpair.ErrPairingOpen):
		return "", time.Time{}, ErrPairingOpen
	case err != nil:
		return "", time.Time{}, fmt.Errorf("seatauth: the pairing could not start: %w", err)
	}
	pr.drop()
	pr.live, pr.add, pr.card = true, add, false
	pr.ends = now.Add(seatpair.CodeLifetime)
	return code, pr.ends, nil
}

// PairCard marks the handoff of a confirmed credential to a key-add card.
const PairCard = "card"

// PairCardEnded clears a handoff after the card ends or its raise fails.
// The gate serializes this with the next pairing.
func (a *Auth) PairCardEnded() {
	a.pmu.Lock()
	defer a.pmu.Unlock()
	a.pr.card = false
}

// PairStatus says where the pairing stands: none; waiting for the phone; a
// credential pending, with the eight words of its fingerprint and its pending
// id, which a confirm or a reject must give back, and, when the seat relayed
// its registration, what its authenticator claimed (the kind, the AAGUID and
// the backup flags), for the desk to show as claims; [PairCard] while a
// held card is outstanding; or expired if the pairing ran out or the code was burnt.
// It never holds the code.
func (a *Auth) PairStatus() ownerwire.PairStatus {
	a.pmu.Lock()
	defer a.pmu.Unlock()
	if a.pr.card {
		return ownerwire.PairStatus{Phase: PairCard}
	}
	mono, _ := a.cfg.Now()
	switch a.pr.p.Phase(mono) {
	case seatpair.PhaseOpen:
		return ownerwire.PairStatus{Phase: ownerwire.PairWaiting, ExpiresAt: record.FormatTime(a.pr.ends)}
	case seatpair.PhasePending:
		fp, ok := a.pr.p.Pending(mono)
		id, _ := a.pr.p.PendingID(mono)
		if ok && id != "" {
			st := ownerwire.PairStatus{Phase: ownerwire.PairPending, Words: append([]string(nil), fp[:]...), PendingID: id, ExpiresAt: record.FormatTime(a.pr.ends)}
			if c := a.pr.claim; c != nil {
				st.Kind, st.AAGUID = c.Kind, FormatAAGUID(c.AAGUID)
				st.BackupEligible, st.BackupState = c.BackupEligible, c.BackupState && c.BackupEligible
			}
			return st
		}
	}
	if a.pr.live {
		return ownerwire.PairStatus{Phase: ownerwire.PairExpired, ExpiresAt: record.FormatTime(a.pr.ends)}
	}
	return ownerwire.PairStatus{Phase: ownerwire.PairNone}
}

// PairPresent is the seat app's call (seat.pair): the pairing code and the
// credential the phone made. A right code with a good credential makes the
// credential pending for ten minutes, and the answer is its fingerprint, eight
// words. It makes no credential. [Auth.PairConfirm] enrolls the first and
// [Auth.PairHold] hands an additional one to the caller for a card.
//
// When the params carry the registration's authenticator data and relying
// party id, the credential is registered from them with credkind.Register
// before the code is looked at: the authenticator data must be of a
// registration for that relying party with user presence and user
// verification, and name the same credential id and key as the params, or the
// call is [ErrCredentialInvalid] and the code is left unused. The relying
// party id is the seat's word: a seat gate that has a seat origin refuses,
// credential-invalid and before this call, a registration for any other
// relying party than its own (package gatehost). What it gives, the kind its
// AAGUID claims, the AAGUID, the backup flags and the sign counter, is kept
// with the pending credential, shown by [Auth.PairStatus] and stored by
// [Auth.PairConfirm]. They are claims: the seat relays them and nothing about
// the authenticator is attested. Without the authenticator data the credential
// is of the kind "unverified", which can never log in or decide. A refusal of
// the code or of the pairing's state is [ErrPairRefused] and never says which,
// a credential that is not an ES256 key or has an id of another length is
// [ErrCredentialInvalid] and leaves the code unused, and the fifth wrong code
// burns it (the operator is told once, by Notice). A credential that is on the
// list of keys already, revoked or not, is [ErrCredentialInvalid] as well, but
// only after the code was right, and it ends the pairing (the code is spent).
//
// The source must be a seat ([ErrNotSeat]) with a session of its form and a
// principal of its form ([ErrPrincipal]); a session or params that are not of
// their form are refused as a [*record.Error] with the code record_invalid.
func (a *Auth) PairPresent(_ context.Context, src ownerwire.Source, p ownerwire.SeatPairParams) (ownerwire.SeatPairResult, error) {
	if src.Surface != ownerwire.SurfaceSeat {
		return ownerwire.SeatPairResult{}, ErrNotSeat
	}
	if !ValidSession(src.Session) {
		return ownerwire.SeatPairResult{}, &record.Error{Code: record.CodeRecordInvalid, Detail: "the session is not well formed"}
	}
	if err := checkPrincipal(src.Principal); err != nil {
		return ownerwire.SeatPairResult{}, err
	}
	if _, err := ownerwire.EncodeSeatPairParams(p); err != nil {
		return ownerwire.SeatPairResult{}, &record.Error{Code: record.CodeRecordInvalid, Detail: "the parameters are not valid for this operation"}
	}
	a.pmu.Lock()
	defer a.pmu.Unlock()
	mono, now := a.cfg.Now()
	// A list that cannot take the credential refuses before the code is spent
	// on it.
	_, listed, err := a.usableKeys()
	if err != nil {
		return ownerwire.SeatPairResult{}, err
	}
	// A registration that does not hold refuses before the code is spent on it,
	// as a key that is not one does.
	var claim *credkind.Credential
	if p.AuthenticatorData != nil {
		c, err := credkind.Register(credkind.RegistrationInput{
			RPID: p.RPID, CredentialID: p.CredentialID, SPKI: p.PublicKey, AuthenticatorData: p.AuthenticatorData,
		})
		if err != nil {
			return ownerwire.SeatPairResult{}, ErrCredentialInvalid
		}
		claim = &c
	}
	fp, err := a.pr.p.Present(p.Code, p.CredentialID, p.PublicKey, mono)
	switch {
	case err == nil:
	case errors.Is(err, seatpair.ErrCredentialID), errors.Is(err, seatpair.ErrKeyFormat),
		errors.Is(err, seatpair.ErrKeyAlgorithm), errors.Is(err, seatpair.ErrKeyPoint):
		return ownerwire.SeatPairResult{}, ErrCredentialInvalid
	case errors.Is(err, seatpair.ErrWrongCode), errors.Is(err, seatpair.ErrUsed), errors.Is(err, seatpair.ErrBurnt),
		errors.Is(err, seatpair.ErrExpired), errors.Is(err, seatpair.ErrNoPairing), errors.Is(err, seatpair.ErrPending):
		if errors.Is(err, seatpair.ErrWrongCode) && a.pr.live && a.pr.p.Phase(mono) == seatpair.PhaseNone {
			// The try was the one that burnt the code. The pairing reads as
			// expired from this moment, and the operator is told, once: nothing
			// of the code or of the try is in the line.
			a.pr.ends = now
			a.notice("a pairing code was burnt by wrong tries; start the pairing again")
		}
		return ownerwire.SeatPairResult{}, ErrPairRefused
	default:
		return ownerwire.SeatPairResult{}, fmt.Errorf("seatauth: the pairing could not take the credential: %w", err)
	}
	id := seatkeys.KeyDisplayID(p.CredentialID)
	// A credential that is on the list already, revoked or not, could only fail
	// at the confirm, after the pairing was spent and with the wrong advice. It
	// is refused here, after the code was checked (so a wrong code still counted
	// its try), and the pairing is ended: the code is used.
	for _, k := range listed {
		if k.ID == id {
			if pid, ok := a.pr.p.PendingID(mono); ok {
				_ = a.pr.p.Reject(pid)
			}
			a.pr.live = false
			a.pr.drop()
			return ownerwire.SeatPairResult{}, ErrCredentialInvalid
		}
	}
	a.pr.id, a.pr.claim, a.pr.principal = id, claim, src.Principal
	a.pr.ends = now.Add(seatpair.PendingLifetime)
	return ownerwire.SeatPairResult{Words: append([]string(nil), fp[:]...)}, nil
}

// FirstCredentialRecovery is the guidance after an uncertain first credential
// append. A restart reopens the list and reconciles a lagging head.
const FirstCredentialRecovery = ownerwire.FirstCredentialRecovery

// PairConfirm puts the pending credential on the list of keys and answers its
// row: the credential the seat relayed the registration of is stored with the
// kind credkind.Register gave it, the AAGUID, the backup flags and its sign
// counter as the baseline of the highest counter seen. An incomplete registration
// cannot claim first enrollment. pendingID is the pending id [Auth.PairStatus]
// showed with the words, which is checked, under the pairing's lock and in
// constant time, against the credential pending now: one that is not it is
// [ErrPairingChanged] and nothing changes. It is [ErrNoPairing] when none waits
// and [ErrPairingExpired] when its ten minutes are over. A list that cannot be
// used, or that is full, is found before the pairing is touched, so the
// credential stays pending; a list that fails while the credential is put on it
// ends the pairing, and the operator is told: through NoticeAbout, with the
// principal the credential was presented for, or, when the caller set none,
// through Notice, without the principal. The caller has checked who may
// confirm.
func (a *Auth) PairConfirm(pendingID string) (seatkeys.StoredKey, error) {
	a.pmu.Lock()
	defer a.pmu.Unlock()
	mono, _ := a.cfg.Now()
	ks, keys, err := a.usableKeys()
	if err != nil {
		return seatkeys.StoredKey{}, err
	}
	if len(keys) != 0 || a.pr.add {
		return seatkeys.StoredKey{}, ErrEnrolled
	}
	key, err := a.confirmLocked(mono, pendingID)
	if err != nil {
		return seatkeys.StoredKey{}, err
	}
	stored, err := ks.AddFirstKey(key)
	if err != nil {
		err = KeysErr(err)
		principal := key.Principal
		switch {
		case errors.Is(err, seatkeys.ErrFirstCredentialUncertain):
			a.noticeAbout(principal, FirstCredentialRecovery)
		case errors.Is(err, ErrOwnerRecovery):
			a.noticeAbout(principal, "pairing confirmation failed and the gate needs owner recovery")
		case errors.Is(err, seatkeys.ErrUncertain):
			a.noticeAbout(principal, "the enrollment write is uncertain; reopen and reconcile the key list before taking another action")
		default:
			a.noticeAbout(principal, "a pairing was confirmed and its credential could not be put on the list of keys; pair the phone again")
		}
		return seatkeys.StoredKey{}, err
	}
	return stored, nil
}

// PairHold confirms an add for a key-add card without writing the key list.
// The caller takes the credential, claim and principal. A mismatched pending
// id leaves the pairing alone. Once confirmed, even a failed list check ends it.
func (a *Auth) PairHold(pendingID string) (seatkeys.NewKey, error) {
	a.pmu.Lock()
	defer a.pmu.Unlock()
	if !a.pr.add {
		return seatkeys.NewKey{}, ErrNoPairing
	}
	mono, _ := a.cfg.Now()
	key, err := a.confirmLocked(mono, pendingID)
	if err != nil {
		return seatkeys.NewKey{}, err
	}
	_, keys, err := a.usableKeys()
	if err != nil {
		return seatkeys.NewKey{}, err
	}
	id := seatkeys.KeyDisplayID(key.CredentialID)
	live := false
	for _, k := range keys {
		if k.ID == id {
			return seatkeys.NewKey{}, ErrCredentialInvalid
		}
		if keyOf(k, key.Principal) && k.Class == seatkeys.ClassOwner && !k.Revoked {
			live = true
		}
	}
	if !live {
		return seatkeys.NewKey{}, ErrOwnerRecovery
	}
	if len(keys) >= seatkeys.MaxKeys {
		return seatkeys.NewKey{}, ErrKeysFull
	}
	a.pr.card = true
	return key, nil
}

// confirmLocked consumes the matching pending credential and binds its
// registration claim and principal under pmu for either confirmation path.
func (a *Auth) confirmLocked(mono time.Time, pendingID string) (seatkeys.NewKey, error) {
	cred, err := a.pr.p.Confirm(mono, pendingID)
	switch {
	case err == nil:
	case errors.Is(err, seatpair.ErrNotPending):
		return seatkeys.NewKey{}, ErrNoPairing
	case errors.Is(err, seatpair.ErrPendingID):
		return seatkeys.NewKey{}, ErrPairingChanged
	case errors.Is(err, seatpair.ErrPendingExpired):
		a.pr.drop()
		return seatkeys.NewKey{}, ErrPairingExpired
	default:
		return seatkeys.NewKey{}, fmt.Errorf("seatauth: the pairing could not be confirmed: %w", err)
	}
	claim, principal := a.pr.claim, a.pr.principal
	a.pr.live = false
	a.pr.drop()
	// The claim is the confirmed credential's: PairPresent kept it with the
	// credential it made pending, and the pending id named that one.
	if claim == nil || !bytes.Equal(claim.CredentialID, cred.ID) {
		return seatkeys.NewKey{}, ErrCredentialInvalid
	}
	return seatkeys.NewKey{
		CredentialID: cred.ID, PublicKey: cred.SPKI, PairedAt: cred.PairedAt.Round(0),
		Words: cred.Fingerprint().String(), Principal: principal,
		Kind: claim.Kind, AAGUID: claim.AAGUID, Counter: claim.SignCount,
		BackupEligible: claim.BackupEligible, BackupState: claim.BackupState && claim.BackupEligible,
	}, nil
}

// PairReject drops the pending credential and ends the pairing, and journals it
// with the credential's display id and fingerprint words and no key. pendingID
// names the credential by its pending id, as for [Auth.PairConfirm]: another
// credential's id is [ErrPairingChanged] and nothing changes. It is
// [ErrNoPairing] when none waits. The list is checked before the pairing is
// touched, so a list that cannot be used leaves the credential pending. Once
// that check has passed the credential is dropped and the pairing ended, before
// the journal is written, because a drop only lowers what anyone may do; when
// the journal then fails (an error of the store, or the cap on rejected
// pairings) the call answers that error although the rejection took effect, and
// the credential is not pending any more, which the status shows. The caller
// has checked who may reject.
func (a *Auth) PairReject(pendingID string) error {
	a.pmu.Lock()
	defer a.pmu.Unlock()
	mono, now := a.cfg.Now()
	ks, _, err := a.usableKeys()
	if err != nil {
		return err
	}
	fp, ok := a.pr.p.Pending(mono)
	id := a.pr.id
	rejectErr := func() error {
		switch err := a.pr.p.Reject(pendingID); {
		case err == nil:
			return nil
		case errors.Is(err, seatpair.ErrPendingID):
			return ErrPairingChanged
		default:
			return ErrNoPairing
		}
	}
	if !ok {
		// The pending credential's time may be over; it is still dropped
		// (seatpair's Reject needs no time), but it has no words to journal.
		if err := rejectErr(); err != nil {
			return err
		}
		a.pr.live = false
		a.pr.drop()
		return nil
	}
	if err := rejectErr(); err != nil {
		return err
	}
	a.pr.live = false
	a.pr.drop()
	if err := ks.RecordPairRejection(seatkeys.RejectedPairing{ID: id, Words: strings.Join(fp[:], " "), At: now}); err != nil {
		a.notice("a rejected pairing could not be journaled")
		return KeysErr(err)
	}
	return nil
}
