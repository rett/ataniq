package seatauth_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"syscall"
	"testing"

	"ataniq/internal/approval/credkind"
	"ataniq/internal/approval/gatehost"
	"ataniq/internal/approval/ownerwire"
	"ataniq/internal/approval/seatauth"
	"ataniq/internal/approval/seatkeys"
	"ataniq/internal/approval/seatpair"
	"ataniq/internal/approval/webauthntest"
	"ataniq/internal/seatgate"
)

// The leaf is the seat gate's login and pairing ports.
var (
	_ gatehost.LoginPort = (*seatauth.Auth)(nil)
	_ gatehost.PairPort  = (*seatauth.Auth)(nil)
)

// phone is a passkey the seat presents, with the registration it relays.
type phone struct {
	a *webauthntest.Authenticator
}

func newPhone(t *testing.T, rpID, origin string, change func(*webauthntest.Authenticator)) phone {
	t.Helper()
	a, err := webauthntest.New(rpID, origin)
	if err != nil {
		t.Fatal(err)
	}
	if change != nil {
		change(a)
	}
	return phone{a: a}
}

// params are the seat.pair params of the phone with the code: with the
// registration's authenticator data and relying party id when reg is set.
func (p phone) params(code string, reg bool) ownerwire.SeatPairParams {
	out := ownerwire.SeatPairParams{Code: code, CredentialID: bytes.Clone(p.a.CredentialID), PublicKey: p.a.SPKI()}
	if reg {
		r := p.a.Create(bytes.Repeat([]byte{1}, 32))
		out.AuthenticatorData, out.RPID = r.AuthenticatorData, p.a.RPID
	}
	return out
}

func (w *world) present(src seatSource, p ownerwire.SeatPairParams) (ownerwire.SeatPairResult, error) {
	w.t.Helper()
	return w.auth.PairPresent(context.Background(), src, p)
}

// seatSource is a source of the seat, to be read as such.
type seatSource = ownerwire.Source

func (w *world) start() string {
	w.t.Helper()
	code, ends, err := w.auth.PairStart(false)
	if err != nil {
		w.t.Fatalf("PairStart: %v", err)
	}
	if want := w.clock.t.Add(seatpair.CodeLifetime); !ends.Equal(want) {
		w.t.Fatalf("the code ends at %v, want %v", ends, want)
	}
	return code
}

func TestPairStartSeparatesFirstAndAdd(t *testing.T) {
	w := newWorld(t)
	if code, ends, err := seatauth.PairStart(w.auth, false, true); !errors.Is(err, seatauth.ErrNotEnrolled) ||
		!strings.Contains(err.Error(), "not-enrolled") || code != "" || !ends.IsZero() || w.auth.PairStatus().Phase != ownerwire.PairNone {
		t.Fatalf("add on a pristine list: %v", err)
	}
	src := seatSrc
	src.Principal = "owner-a"
	ph := newPhone(t, testGate.RPID, testGate.Origin, nil)
	if _, err := w.present(src, ph.params(w.start(), true)); err != nil {
		t.Fatal(err)
	}
	id := w.auth.PairStatus().PendingID
	if _, err := w.auth.PairHold(id); !errors.Is(err, seatauth.ErrNoPairing) {
		t.Fatalf("held a first pairing: %v", err)
	}
	if _, err := w.auth.PairConfirm(id); err != nil || w.keys.added != 1 || w.auth.PairStatus().Phase != ownerwire.PairNone {
		t.Fatalf("first confirmation: %v", err)
	}
	if _, _, err := w.auth.PairStart(false); !errors.Is(err, seatauth.ErrEnrolled) {
		t.Fatalf("second plain start: %v", err)
	}
}

func TestPairReplaceAddPublishesOnlyAfterWithdrawal(t *testing.T) {
	w := newWorld(t)
	w.pair("", nil)
	code, _, err := seatauth.PairStart(w.auth, false, true)
	if err != nil {
		t.Fatal(err)
	}
	failed := errors.New("withdrawal failed")
	if got, ends, err := seatauth.ReplaceAdd(w.auth, func() error { return failed }); err != failed || got != "" || !ends.IsZero() {
		t.Fatalf("failed replacement returned a code or expiry, or lost the error: %v", err)
	}
	ph := newPhone(t, testGate.RPID, testGate.Origin, nil)
	if _, err := w.present(seatSrc, ph.params(code, true)); err != nil {
		t.Fatalf("old code lost: %v", err)
	}
}

func TestPairHoldHandsOffOnceWithoutAppending(t *testing.T) {
	w := newWorld(t)
	src := seatSrc
	src.Principal = "owner-a"
	_, first := w.pair(src.Principal, nil)
	code, ends, err := seatauth.PairStart(w.auth, false, true)
	if err != nil || !ends.Equal(start.Add(seatpair.CodeLifetime)) {
		t.Fatalf("start add: %v, ends %v", err, ends)
	}
	ph := newPhone(t, testGate.RPID, testGate.Origin, func(a *webauthntest.Authenticator) {
		a.AAGUID = [16]byte{1, 2, 3}
		a.Flags = webauthntest.FlagUP | webauthntest.FlagUV | webauthntest.FlagBE | webauthntest.FlagBS
		a.SignCount = 7
	})
	p := ph.params(code, true)
	res, err := w.present(src, p)
	if err != nil {
		t.Fatal(err)
	}
	st := w.auth.PairStatus()
	if st.Phase != ownerwire.PairPending || st.PendingID == "" {
		t.Fatalf("pending add: %+v", st)
	}
	if _, err := w.auth.PairConfirm(st.PendingID); !errors.Is(err, seatauth.ErrEnrolled) {
		t.Fatalf("plain confirmation of add: %v", err)
	}
	if _, err := w.auth.PairHold("wrong"); !errors.Is(err, seatauth.ErrPairingChanged) {
		t.Fatalf("wrong pending id: %v", err)
	}
	held, err := w.auth.PairHold(st.PendingID)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(held.CredentialID, p.CredentialID) || !bytes.Equal(held.PublicKey, p.PublicKey) ||
		held.Words != strings.Join(res.Words, " ") || held.Principal != src.Principal ||
		held.Kind != credkind.Lookup(ph.a.AAGUID).Kind || held.AAGUID != ph.a.AAGUID ||
		!held.BackupEligible || !held.BackupState || held.Counter != 7 {
		t.Fatal("the hold lost the presented credential, claim or principal")
	}
	if _, err := w.auth.PairHold(st.PendingID); !errors.Is(err, seatauth.ErrNoPairing) {
		t.Fatalf("second hold: %v", err)
	}
	if w.keys.added != 1 || len(w.keys.keys) != 1 || w.keys.keys[0].ID != first.ID || len(w.keys.rejected) != 0 {
		t.Fatal("the hold changed the key list or rejection journal")
	}
	if got := w.auth.PairStatus(); got.Phase != "card" || got.PendingID != "" || got.Words != nil || got.Kind != "" || got.ExpiresAt != "" {
		t.Fatalf("card status: %+v", got)
	}
	if _, _, err := seatauth.PairStart(w.auth, false, true); err != nil || w.auth.PairStatus().Phase != ownerwire.PairWaiting {
		t.Fatalf("the next pairing did not clear the card phase: %v", err)
	}
}

func TestPairHoldRefusalsConsumeTheConfirmedAdd(t *testing.T) {
	for _, tc := range []struct {
		name string
		want error
	}{
		{"other principal", seatauth.ErrOwnerRecovery},
		{"revoked", seatauth.ErrOwnerRecovery},
		{"other class", seatauth.ErrOwnerRecovery},
		{"damaged", seatauth.ErrOwnerRecovery},
		{"full", seatauth.ErrKeysFull},
		{"already listed", seatauth.ErrCredentialInvalid},
		{"missing registration", seatauth.ErrCredentialInvalid},
		{"expired", seatauth.ErrPairingExpired},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newWorld(t)
			src := seatSrc
			src.Principal = "owner-a"
			w.pair("owner-b", nil)
			var owner seatkeys.StoredKey
			if tc.name != "other principal" && tc.name != "other class" {
				_, owner = w.pair(src.Principal, nil)
			}
			code, _, err := seatauth.PairStart(w.auth, false, true)
			if err != nil {
				t.Fatal(err)
			}
			ph := newPhone(t, testGate.RPID, testGate.Origin, nil)
			if _, err := w.present(src, ph.params(code, tc.name != "missing registration")); err != nil {
				t.Fatal(err)
			}
			id := w.auth.PairStatus().PendingID
			switch tc.name {
			case "revoked":
				w.keys.revoke(owner.ID)
			case "other class":
				w.keys.put(seatkeys.StoredKey{Class: "other", Principal: src.Principal})
			case "damaged":
				w.keys.recovery = true
			case "full":
				for len(w.keys.keys) < seatkeys.MaxKeys {
					w.keys.revoke(w.filler("passkey", src.Principal).ID)
				}
			case "already listed":
				w.keys.put(seatkeys.StoredKey{ID: seatkeys.KeyDisplayID(ph.a.CredentialID), Class: seatkeys.ClassOwner, Principal: src.Principal})
			case "expired":
				w.clock.advance(seatpair.PendingLifetime)
			}
			before := len(w.keys.keys)
			if held, err := w.auth.PairHold(id); !errors.Is(err, tc.want) || held.CredentialID != nil || held.PublicKey != nil {
				t.Fatalf("hold: %v, want %v and no credential", err, tc.want)
			}
			if st := w.auth.PairStatus(); st.Phase != ownerwire.PairNone && st.Phase != ownerwire.PairExpired {
				t.Fatalf("pairing still open: %+v", st)
			}
			if _, err := w.auth.PairHold(id); !errors.Is(err, seatauth.ErrNoPairing) || len(w.keys.keys) != before {
				t.Fatalf("retry after refused hold: %v", err)
			}
		})
	}
}

func TestPairConfirmReportsOwnerRecovery(t *testing.T) {
	w := newWorld(t)
	ph := newPhone(t, testGate.RPID, testGate.Origin, nil)
	src := seatSrc
	src.Principal = "owner-a"
	if _, err := w.present(src, ph.params(w.start(), true)); err != nil {
		t.Fatal(err)
	}
	w.keys.failAdd = errors.Join(seatkeys.ErrOwnerRecovery, syscall.ENOSPC)
	_, err := w.auth.PairConfirm(w.auth.PairStatus().PendingID)
	if !errors.Is(err, seatauth.ErrOwnerRecovery) || gateCodeOf(t, err) != ownerwire.CodeOwnerRecovery {
		t.Fatalf("confirmation: %v, want owner-recovery-needed", err)
	}
	told := w.told()
	if len(told) != 1 || told[0].principal != src.Principal || !strings.Contains(told[0].line, "owner recovery") ||
		strings.Contains(told[0].line, "pair the phone again") {
		t.Fatalf("confirmation notice: %+v", told)
	}
}

func TestPairConfirmUncertainCredential(t *testing.T) {
	w := newWorld(t)
	ph := newPhone(t, testGate.RPID, testGate.Origin, nil)
	if _, err := w.present(seatSrc, ph.params(w.start(), true)); err != nil {
		t.Fatal(err)
	}
	w.keys.failAdd = errors.Join(seatkeys.ErrOwnerRecovery, seatkeys.ErrFirstCredentialUncertain, seatkeys.ErrUncertain, syscall.ENOSPC)
	_, err := w.auth.PairConfirm(w.auth.PairStatus().PendingID)
	if !errors.Is(err, syscall.ENOSPC) || !errors.Is(err, seatkeys.ErrUncertain) || gateCodeOf(t, err) != ownerwire.CodeOwnerRecovery {
		t.Errorf("confirmation error: %v", err)
	}
	told := w.told()
	if len(told) != 1 || told[0].line != seatauth.FirstCredentialRecovery {
		t.Fatalf("notice: %+v", told)
	}
}

func pairRedeemedOnce(t *testing.T) {
	w := newWorld(t)
	lead := seatSrc
	lead.Principal = "lead-a"
	ph := newPhone(t, testGate.RPID, testGate.Origin, func(a *webauthntest.Authenticator) {
		a.AAGUID = [16]byte{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16}
		a.Flags = webauthntest.FlagUP | webauthntest.FlagUV | webauthntest.FlagBE | webauthntest.FlagBS
		a.SignCount = 7
	})
	code := w.start()
	if st := w.auth.PairStatus(); st.Phase != ownerwire.PairWaiting {
		t.Fatalf("after the start: %+v", st)
	}
	res, err := w.present(lead, ph.params(code, true))
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Words) != seatkeys.FingerprintWords {
		t.Fatalf("%d words, want %d", len(res.Words), seatkeys.FingerprintWords)
	}
	st := w.auth.PairStatus()
	if st.Phase != ownerwire.PairPending || st.PendingID == "" || len(st.Words) != 8 || strings.Join(st.Words, " ") != strings.Join(res.Words, " ") {
		t.Fatalf("after the present: %+v", st)
	}
	if strings.Contains(string(mustJSON(t, st)), code) {
		t.Fatal("the status holds the code")
	}
	// The same code a second time, from another phone: refused, never saying
	// why, and the credential pending is still the first.
	other := newPhone(t, testGate.RPID, testGate.Origin, nil)
	if _, err := w.present(lead, other.params(code, true)); !errors.Is(err, seatauth.ErrPairRefused) {
		t.Fatalf("a second present of the code: %v", err)
	}
	if got := w.auth.PairStatus().PendingID; got != st.PendingID {
		t.Fatalf("the pending credential changed: %q, was %q", got, st.PendingID)
	}
	if len(w.keys.keys) != 0 {
		t.Fatal("a credential was put on the list before the confirm")
	}

	// The confirm puts exactly one key on the list, with the claim's kind,
	// AAGUID, backup flags and counter, for the principal that presented it.
	want, err := credkind.Register(credkind.RegistrationInput{
		RPID: testGate.RPID, CredentialID: ph.a.CredentialID, SPKI: ph.a.SPKI(), AuthenticatorData: ph.a.RegistrationAuthData(),
	})
	if err != nil {
		t.Fatal(err)
	}
	k, err := w.auth.PairConfirm(st.PendingID)
	if err != nil {
		t.Fatal(err)
	}
	if w.keys.added != 1 || len(w.keys.keys) != 1 {
		t.Fatalf("%d credentials added, %d listed", w.keys.added, len(w.keys.keys))
	}
	if k.Kind != want.Kind || k.AAGUID != want.AAGUID || !k.BackupEligible || !k.BackupState || k.Counter != 7 ||
		k.Principal != "lead-a" || !bytes.Equal(k.CredentialID, ph.a.CredentialID) || k.ID != seatkeys.KeyDisplayID(ph.a.CredentialID) {
		t.Fatalf("the key is %+v, want the claim of %+v", k, want)
	}
	if k.Words != strings.Join(res.Words, " ") {
		t.Fatalf("the key's words %q, the seat's %q", k.Words, res.Words)
	}
	// A second confirm has nothing to confirm; one with another pending id is
	// not the credential pending.
	if _, err := w.auth.PairConfirm(st.PendingID); !errors.Is(err, seatauth.ErrEnrolled) {
		t.Fatalf("a second confirm: %v", err)
	}
	w = newWorld(t)
	code = w.start()
	if _, err := w.present(seatSrc, other.params(code, true)); err != nil {
		t.Fatal(err)
	}
	if _, err := w.auth.PairConfirm(st.PendingID); !errors.Is(err, seatauth.ErrPairingChanged) {
		t.Fatalf("a confirm of another pending id: %v", err)
	}
	if w.keys.added != 0 {
		t.Fatal("a confirm of another pending id added a key")
	}

	// A reject drops the pending credential first and then journals it.
	pend := w.auth.PairStatus().PendingID
	if err := w.auth.PairReject(st.PendingID); !errors.Is(err, seatauth.ErrPairingChanged) {
		t.Fatalf("a reject of another pending id: %v", err)
	}
	if err := w.auth.PairReject(pend); err != nil {
		t.Fatal(err)
	}
	if len(w.keys.rejected) != 1 || w.keys.rejected[0].ID != seatkeys.KeyDisplayID(other.a.CredentialID) || w.keys.rejected[0].Words == "" ||
		!w.keys.rejected[0].At.Equal(w.clock.t) {
		t.Fatalf("journaled %+v", w.keys.rejected)
	}
	if err := w.auth.PairReject(pend); !errors.Is(err, seatauth.ErrNoPairing) {
		t.Fatalf("a second reject: %v", err)
	}
	// A list that fails to journal still drops: the answer is the error, and
	// the credential is not pending any more.
	code = w.start()
	if _, err := w.present(seatSrc, newPhone(t, testGate.RPID, testGate.Origin, nil).params(code, false)); err != nil {
		t.Fatal(err)
	}
	w.keys.failReject = errors.New("the store is down")
	if err := w.auth.PairReject(w.auth.PairStatus().PendingID); !errors.Is(err, seatauth.ErrKeysUnavailable) {
		t.Fatalf("a reject on a list that fails: %v", err)
	}
	if st := w.auth.PairStatus(); st.Phase == ownerwire.PairPending {
		t.Fatalf("the rejected credential is still pending: %+v", st)
	}
	if n := len(w.noticed()); n != 1 || !strings.Contains(w.noticed()[0], "rejected pairing could not be journaled") {
		t.Fatalf("notices %q", w.noticed())
	}

	// Five wrong codes burn the code: the fifth is refused as the others are,
	// and the operator is told once.
	w = newWorld(t)
	code = w.start()
	ph = newPhone(t, testGate.RPID, testGate.Origin, nil)
	for i := 1; i <= seatpair.MaxTries; i++ {
		wrong := wrongOf(code, i)
		if _, err := w.present(seatSrc, ph.params(wrong, true)); !errors.Is(err, seatauth.ErrPairRefused) {
			t.Fatalf("wrong code %d: %v", i, err)
		}
		if got, want := len(w.noticed()), map[bool]int{false: 0, true: 1}[i == seatpair.MaxTries]; got != want {
			t.Fatalf("after wrong code %d the operator was told %d times, want %d: %q", i, got, want, w.noticed())
		}
	}
	if !strings.Contains(w.noticed()[0], "burnt") || strings.Contains(w.noticed()[0], code) {
		t.Fatalf("the line is %q", w.noticed()[0])
	}
	if _, err := w.present(seatSrc, ph.params(code, true)); !errors.Is(err, seatauth.ErrPairRefused) {
		t.Fatalf("the right code after it was burnt: %v", err)
	}
	if st := w.auth.PairStatus(); st.Phase != ownerwire.PairExpired {
		t.Fatalf("a burnt code reads as %+v", st)
	}
	if n := len(w.noticed()); n != 1 {
		t.Fatalf("told %d times: %q", n, w.noticed())
	}

	// A credential that is on the list already is refused after the code was
	// right, and the pairing ends.
	w = newWorld(t)
	code = w.start()
	listed, key := w.pair("", nil)
	if _, err := w.present(seatSrc, phone{a: listed}.params(wrongOf(code, 0), false)); !errors.Is(err, seatauth.ErrPairRefused) {
		t.Fatalf("a listed credential with a wrong code: %v, want the code's refusal", err)
	}
	if _, err := w.present(seatSrc, phone{a: listed}.params(code, false)); !errors.Is(err, seatauth.ErrCredentialInvalid) {
		t.Fatalf("a listed credential: %v", err)
	}
	if st := w.auth.PairStatus(); st.Phase == ownerwire.PairPending || st.Phase == ownerwire.PairWaiting {
		t.Fatalf("the pairing did not end: %+v", st)
	}
	if _, err := w.present(seatSrc, newPhone(t, testGate.RPID, testGate.Origin, nil).params(code, false)); !errors.Is(err, seatauth.ErrPairRefused) {
		t.Fatalf("the code after it was spent: %v", err)
	}
	if len(w.keys.keys) != 1 || w.keys.keys[0].ID != key.ID {
		t.Fatal("the list changed")
	}
}

// wrongOf is the code with one character changed to another of the alphabet.
func wrongOf(code string, i int) string {
	b := []byte(code)
	b[i] = "0123456789"[(strings.IndexByte("0123456789ABCDEFGHJKMNPQRSTVWXYZ", b[i])+1)%10]
	if string(b) == code {
		b[i] = 'Z'
	}
	return string(b)
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func pairForOtherRelyingPartyRefused(t *testing.T) {
	w := newWorld(t)
	code := w.start()

	// A registration whose authenticator data was made for another relying
	// party than the params name: the credential is invalid and the code stays
	// unused.
	wrongRP := newPhone(t, "seat.other.example", testGate.Origin, nil)
	p := wrongRP.params(code, true)
	p.RPID = testGate.RPID
	if _, err := w.present(seatSrc, p); !errors.Is(err, seatauth.ErrCredentialInvalid) {
		t.Fatalf("a registration for another relying party: %v", err)
	}
	if st := w.auth.PairStatus(); st.Phase != ownerwire.PairWaiting {
		t.Fatalf("the code was spent: %+v", st)
	}
	good := newPhone(t, testGate.RPID, testGate.Origin, nil)
	if _, err := w.present(seatSrc, good.params(code, true)); err != nil {
		t.Fatalf("a second present with a good registration: %v", err)
	}

	// A credential honestly registered for another relying party, once
	// confirmed, cannot log in at this gate: the relying party id its
	// assertions are made for is not the gate's.
	w = newWorld(t)
	code = w.start()
	honest := newPhone(t, "seat.other.example", testGate.Origin, nil)
	if _, err := w.present(seatSrc, honest.params(code, true)); err != nil {
		t.Fatal(err)
	}
	if _, err := w.auth.PairConfirm(w.auth.PairStatus().PendingID); err != nil {
		t.Fatal(err)
	}
	_, err := w.login(honest.a)
	if !errors.Is(err, seatauth.ErrAssertionInvalid) || !errors.Is(err, credkind.ErrRPID) {
		t.Fatalf("a login of a credential for another relying party: %v", err)
	}
}

// The gate's handler, made with one Auth for both ports, serves the pairing
// and the login of the seat and nothing else.
func servesGatePorts(t *testing.T) {
	w := newWorld(t)
	h, err := gatehost.NewControl(w.auth, w.auth, testGate, pinned, nil)
	if err != nil {
		t.Fatal(err)
	}
	call := func(op string, params any) (json.RawMessage, error) {
		t.Helper()
		var raw json.RawMessage
		if params != nil {
			raw = mustJSON(t, params)
		}
		return h.Handle(context.Background(), peer, op, raw)
	}

	// seat.pair of a code the test started on the Auth itself.
	code := w.start()
	ph := newPhone(t, testGate.RPID, testGate.Origin, nil)
	sp := ph.params(code, true)
	enc, err := ownerwire.EncodeSeatPairParams(sp)
	if err != nil {
		t.Fatal(err)
	}
	out, err := h.Handle(context.Background(), peer, ownerwire.OpSeatPair, enc)
	if err != nil {
		t.Fatalf("seat.pair: %v", err)
	}
	pr, err := ownerwire.DecodeSeatPairResult(out)
	if err != nil || len(pr.Words) != seatkeys.FingerprintWords {
		t.Fatalf("seat.pair answered %s: %v", out, err)
	}
	// The desk's side is the test's own: the confirm.
	st := w.auth.PairStatus()
	if st.Phase != ownerwire.PairPending || strings.Join(st.Words, " ") != strings.Join(pr.Words, " ") {
		t.Fatalf("%+v after seat.pair answered %q", st, pr.Words)
	}
	key, err := w.auth.PairConfirm(st.PendingID)
	if err != nil {
		t.Fatal(err)
	}

	// seat.login-challenge and seat.login with the authenticator's assertion.
	out, err = call(ownerwire.OpSeatLoginChallenge, nil)
	if err != nil {
		t.Fatalf("seat.login-challenge: %v", err)
	}
	lc, err := ownerwire.DecodeSeatLoginChallengeResult(out)
	if err != nil || len(lc.Allow) != 1 || !bytes.Equal(lc.Allow[0], key.CredentialID) {
		t.Fatalf("seat.login-challenge answered %s: %v", out, err)
	}
	a := sign(t, ph.a, lc.Challenge)
	encLogin, err := ownerwire.EncodeSeatLoginParams(ownerwire.SeatLoginParams{ChallengeID: lc.ChallengeID, Assertion: a})
	if err != nil {
		t.Fatal(err)
	}
	out, err = h.Handle(context.Background(), peer, ownerwire.OpSeatLogin, encLogin)
	if err != nil {
		t.Fatalf("seat.login: %v", err)
	}
	lr, err := ownerwire.DecodeSeatLoginResult(out)
	if err != nil || lr.Credential != key.ID || !bytes.Equal(lr.CredentialID, key.CredentialID) || lr.Kind != key.Kind {
		t.Fatalf("seat.login answered %s: %v", out, err)
	}
	// The login is used once.
	_, err = h.Handle(context.Background(), peer, ownerwire.OpSeatLogin, encLogin)
	var ce seatgate.CodedError
	if !errors.As(err, &ce) || ce.Code() != ownerwire.CodeChallengeStale {
		t.Fatalf("a second seat.login: %v", err)
	}

	// Nothing else is served: the reads of the owner connection are unknown.
	_, err = call(ownerwire.OpList, nil)
	if !errors.As(err, &ce) || ce.Code() != gatehost.CodeUnknownOp {
		t.Fatalf("owner.list: %v, want %s", err, gatehost.CodeUnknownOp)
	}
}

// pairErrorsHoldNothing holds that no refusal of a pairing holds the code, the
// credential id, the key or what the seat gave as reason.
func pairErrorsHoldNothing(t *testing.T) {
	w := newWorld(t)
	code := w.start()
	listed, _ := w.pair("", nil)
	ph := newPhone(t, testGate.RPID, testGate.Origin, nil)
	secrets := func(p ownerwire.SeatPairParams) []string {
		return []string{p.Code, hexOf(p.CredentialID), b64(p.CredentialID), hexOf(p.PublicKey), b64(p.PublicKey), hexOf(p.AuthenticatorData), p.RPID}
	}
	// A wrong code.
	p := ph.params(wrongOf(code, 0), true)
	_, err := w.present(seatSrc, p)
	holdsNone(t, "a wrong code", err, secrets(p)...)
	// A registration that does not hold.
	bad := newPhone(t, "seat.other.example", testGate.Origin, nil)
	p = bad.params(code, true)
	p.RPID = testGate.RPID
	_, err = w.present(seatSrc, p)
	holdsNone(t, "a registration for another relying party", err, append(secrets(p), code)...)
	// A key that is not a key.
	p = ph.params(code, false)
	p.PublicKey = bytes.Repeat([]byte{9}, 91)
	_, err = w.present(seatSrc, p)
	holdsNone(t, "a key that is not one", err, append(secrets(p), code)...)
	// A credential on the list already, after the right code.
	p = phone{a: listed}.params(code, false)
	_, err = w.present(seatSrc, p)
	holdsNone(t, "a listed credential", err, append(secrets(p), code)...)
	// A list that cannot be read, and one that cannot take the credential.
	w.keys.failRead = errors.New("the store is down")
	_, err = w.present(seatSrc, ph.params(code, false))
	holdsNone(t, "a list that cannot be read", err, append(secrets(ph.params(code, false)), code)...)
	w = newWorld(t)
	w.keys.failAdd = errors.New("the store is down")
	code = w.start()
	if _, err := w.present(seatSrc, ph.params(code, true)); err != nil {
		t.Fatal(err)
	}
	_, err = w.auth.PairConfirm(w.auth.PairStatus().PendingID)
	holdsNone(t, "a confirm on a list that cannot take it", err, code, hexOf(ph.a.CredentialID), b64(ph.a.CredentialID))
	// Refusals of the seat's source and params.
	notSeat := seatSrc
	notSeat.Surface = "console"
	_, err = w.present(notSeat, p)
	holdsNone(t, "a source that is not a seat", err, secrets(p)...)
	badSession := seatSrc
	badSession.Session = "SESSION-NOT-OF-ITS-FORM"
	_, err = w.present(badSession, p)
	holdsNone(t, "a session not of its form", err, append(secrets(p), badSession.Session)...)
	_, err = w.present(seatSrc, ownerwire.SeatPairParams{Code: code})
	holdsNone(t, "params not of their form", err, code)
}
