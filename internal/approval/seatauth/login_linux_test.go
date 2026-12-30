package seatauth_test

import (
	"bytes"
	"context"
	crand "crypto/rand"
	"errors"
	"io"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"ataniq/internal/approval/credkind"
	"ataniq/internal/approval/ownerwire"
	"ataniq/internal/approval/seatauth"
	"ataniq/internal/approval/seatkeys"
	"ataniq/internal/approval/webauthntest"
)

func loginRoundTrip(t *testing.T) {
	w := newWorld(t)
	phone, key := w.pair("", nil)
	// The credentials that must not be offered: a revoked one, one of another
	// principal, a legacy one asked for by a principal, one of a kind the
	// verifier does not know and one of the kind "unverified".
	revoked := w.filler(key.Kind, "")
	w.keys.revoke(revoked.ID)
	w.filler(key.Kind, "lead-a")
	w.filler("made-up-kind", "")
	w.filler("unverified", "")

	lc := w.challenge(seatSrc)
	if len(lc.Allow) != 1 || !bytes.Equal(lc.Allow[0], key.CredentialID) {
		t.Fatalf("the allow list is %d credentials, want the one good one", len(lc.Allow))
	}
	if len(lc.ChallengeID) != ownerwire.ChallengeIDLength || len(lc.Nonce) != ownerwire.NonceBytes {
		t.Fatalf("the challenge id %q and a nonce of %d bytes", lc.ChallengeID, len(lc.Nonce))
	}
	want, err := ownerwire.LoginChallenge(testGate.Instance, lc.Nonce)
	if err != nil || !bytes.Equal(lc.Challenge, want) {
		t.Fatalf("the challenge is not ownerwire.LoginChallenge of the instance and the nonce: %v", err)
	}
	if lc.ExpiresAt == "" {
		t.Fatal("no expiry")
	}
	phone.SignCount = 5
	res, err := w.loginWith(seatSrc, phone, lc)
	if err != nil {
		t.Fatal(err)
	}
	if res.Credential != key.ID || !bytes.Equal(res.CredentialID, key.CredentialID) || res.Kind != key.Kind {
		t.Fatalf("the answer %+v does not hold the credential's display id, raw id and kind", res)
	}
	if got := w.keys.counter(key.ID); got != 5 || w.keys.raises != 1 {
		t.Fatalf("the counter is %d after %d raises", got, w.keys.raises)
	}
	// The same id a second time is stale: the challenge is used once.
	if _, err := w.auth.SeatLogin(context.Background(), seatSrc, testGate, ownerwire.SeatLoginParams{ChallengeID: lc.ChallengeID, Assertion: sign(t, phone, lc.Challenge)}); !errors.Is(err, seatauth.ErrChallengeStale) {
		t.Fatalf("a second login with the id: %v", err)
	}

	// Newest first, and at most ownerwire.MaxLoginAllow: more good credentials
	// than that push the oldest out.
	var newest []seatkeys.StoredKey
	for i := 0; i < ownerwire.MaxLoginAllow; i++ {
		newest = append(newest, w.filler(key.Kind, ""))
	}
	lc = w.challenge(seatSrc)
	if len(lc.Allow) != ownerwire.MaxLoginAllow {
		t.Fatalf("%d credentials allowed, want %d", len(lc.Allow), ownerwire.MaxLoginAllow)
	}
	for i, id := range lc.Allow {
		if wantID := newest[len(newest)-1-i].CredentialID; !bytes.Equal(id, wantID) {
			t.Fatalf("allow[%d] is not the %dth newest credential", i, i+1)
		}
	}
	// A principal is offered its own credentials only.
	lead := ownerwire.Source{Surface: ownerwire.SurfaceSeat, Session: "ee56ee56ee56ee56", Principal: "lead-a"}
	if lc = w.challenge(lead); len(lc.Allow) != 1 {
		t.Fatalf("a principal is offered %d credentials", len(lc.Allow))
	}
}

func staleChallengeRefused(t *testing.T) {
	stale := func(what string, err error) {
		t.Helper()
		if !errors.Is(err, seatauth.ErrChallengeStale) {
			t.Errorf("%s: %v, want %v", what, err, seatauth.ErrChallengeStale)
		}
	}
	w := newWorld(t)
	phone, _ := w.pair("", nil)

	// An id no challenge has.
	_, err := w.auth.SeatLogin(context.Background(), seatSrc, testGate, ownerwire.SeatLoginParams{ChallengeID: "0123456789abcdef", Assertion: sign(t, phone, make([]byte, 32))})
	stale("an unknown id", err)

	// An id already used.
	lc := w.challenge(seatSrc)
	if _, err := w.loginWith(seatSrc, phone, lc); err != nil {
		t.Fatal(err)
	}
	_, err = w.loginWith(seatSrc, phone, lc)
	stale("an id already used", err)

	// At exactly ChallengeLife it is stale, one nanosecond before it is not.
	lc = w.challenge(seatSrc)
	w.clock.advance(seatauth.ChallengeLife - time.Nanosecond)
	if _, err := w.loginWith(seatSrc, phone, lc); err != nil {
		t.Fatalf("one nanosecond before the end: %v", err)
	}
	lc = w.challenge(seatSrc)
	w.clock.advance(seatauth.ChallengeLife)
	_, err = w.loginWith(seatSrc, phone, lc)
	stale("an id at exactly its end", err)
	if n := w.auth.Store().Len(seatauth.KindLogin); n != 0 {
		t.Errorf("the expired challenge was not burnt: %d held", n)
	}

	// A login id taken as a decision: not found, and not burnt.
	lc = w.challenge(seatSrc)
	_, err = w.auth.Store().Take(lc.ChallengeID, seatauth.KindDecision, seatSrc.Session, start)
	stale("a login id taken as a decision", err)
	if _, err := w.loginWith(seatSrc, phone, lc); err != nil {
		t.Fatalf("the login whose id was tried as a decision: %v", err)
	}

	// An id of another gate session: stale for it, and not burnt, so its owner
	// still logs in.
	lc = w.challenge(seatSrc)
	_, err = w.loginWith(otherSrc, phone, lc)
	stale("an id of another gate session", err)
	if _, err := w.loginWith(seatSrc, phone, lc); err != nil {
		t.Fatalf("the owner of the id after another session tried it: %v", err)
	}

	// An id drawn for another principal: stale, and burnt, as the taker holds
	// the session but not the principal.
	asLead := seatSrc
	asLead.Principal = "lead-a"
	lc = w.challenge(asLead)
	_, err = w.loginWith(seatSrc, phone, lc)
	stale("an id drawn for another principal", err)
	_, err = w.loginWith(asLead, phone, lc)
	stale("the same id after it was burnt", err)
}

func wrongOriginRefused(t *testing.T) {
	// Client data that names another origin.
	w := newWorld(t)
	phone, key := w.pair("", nil)
	lc := w.challenge(seatSrc)
	phone.Origin = "https://evil.example"
	_, err := w.loginWith(seatSrc, phone, lc)
	if !errors.Is(err, seatauth.ErrAssertionInvalid) || !errors.Is(err, credkind.ErrOrigin) {
		t.Fatalf("another origin: %v, want %v wrapping %v", err, seatauth.ErrAssertionInvalid, credkind.ErrOrigin)
	}
	if !strings.HasPrefix(err.Error(), seatauth.ErrAssertionInvalid.Error()) {
		t.Errorf("the text %q does not begin with the sentinel's", err)
	}
	phone.Origin = testGate.Origin
	if _, err := w.loginWith(seatSrc, phone, lc); !errors.Is(err, seatauth.ErrChallengeStale) {
		t.Fatalf("the challenge after a refusal: %v, want it burnt", err)
	}
	if got := w.keys.counter(key.ID); got != 0 {
		t.Errorf("a refused assertion raised the counter to %d", got)
	}

	// A gate with another relying party id: the phone's assertion is made for
	// the origin of that gate and the relying party of this one.
	other := ownerwire.Gate{Instance: testGate.Instance, Origin: "https://seat.other.example", RPID: "seat.other.example"}
	lc, err = w.auth.SeatLoginChallenge(context.Background(), seatSrc, other)
	if err != nil {
		t.Fatal(err)
	}
	phone.Origin = other.Origin
	_, err = w.auth.SeatLogin(context.Background(), seatSrc, other, ownerwire.SeatLoginParams{ChallengeID: lc.ChallengeID, Assertion: sign(t, phone, lc.Challenge)})
	if !errors.Is(err, seatauth.ErrAssertionInvalid) || !errors.Is(err, credkind.ErrRPID) {
		t.Fatalf("another relying party id: %v, want %v wrapping %v", err, seatauth.ErrAssertionInvalid, credkind.ErrRPID)
	}
	if _, err := w.auth.SeatLogin(context.Background(), seatSrc, other, ownerwire.SeatLoginParams{ChallengeID: lc.ChallengeID, Assertion: sign(t, phone, lc.Challenge)}); !errors.Is(err, seatauth.ErrChallengeStale) {
		t.Fatalf("the challenge after a refusal: %v, want it burnt", err)
	}
}

func revokedKeyRefused(t *testing.T) {
	w := newWorld(t)
	phone, key := w.pair("", nil)
	other, _ := w.pair("lead-a", nil)

	// Revoked: not offered, and its login is refused.
	lc := w.challenge(seatSrc)
	if len(lc.Allow) != 1 {
		t.Fatalf("%d credentials offered", len(lc.Allow))
	}
	w.keys.revoke(key.ID)
	if got := w.challenge(seatSrc); len(got.Allow) != 0 {
		t.Fatalf("a revoked credential is offered: %d", len(got.Allow))
	}
	if _, err := w.loginWith(seatSrc, phone, lc); !errors.Is(err, seatauth.ErrKeyRevoked) {
		t.Fatalf("a revoked key: %v, want %v", err, seatauth.ErrKeyRevoked)
	}

	// A key of another principal, and a legacy key asked for by a principal,
	// are not on the list as far as the caller can tell, revoked or not.
	asLead := seatSrc
	asLead.Principal = "lead-a"
	lcLead := w.challenge(asLead)
	if _, err := w.loginWith(asLead, phone, lcLead); !errors.Is(err, seatauth.ErrKeyUnknown) {
		t.Fatalf("a legacy key asked for by a principal: %v, want %v", err, seatauth.ErrKeyUnknown)
	}
	lcLegacy := w.challenge(seatSrc)
	if _, err := w.loginWith(seatSrc, other, lcLegacy); !errors.Is(err, seatauth.ErrKeyUnknown) {
		t.Fatalf("a key of another principal: %v, want %v", err, seatauth.ErrKeyUnknown)
	}
	// A credential id no row has.
	stranger, err := webauthntest.New(testGate.RPID, testGate.Origin)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.loginWith(seatSrc, stranger, w.challenge(seatSrc)); !errors.Is(err, seatauth.ErrKeyUnknown) {
		t.Fatalf("a key that is not on the list: %v", err)
	}

	// A kind the verifier does not know, "unverified" included.
	for _, kind := range []string{"made-up-kind", "unverified"} {
		w := newWorld(t)
		a, k := w.pair("", nil)
		w.keys.mu.Lock()
		w.keys.keys[0].Kind = kind
		w.keys.mu.Unlock()
		lc := w.challenge(seatSrc)
		if len(lc.Allow) != 0 {
			t.Errorf("%s: a credential of that kind is offered", kind)
		}
		if _, err := w.loginWith(seatSrc, a, lc); !errors.Is(err, seatauth.ErrKindRefused) {
			t.Errorf("%s: %v, want %v", kind, err, seatauth.ErrKindRefused)
		}
		_ = k
	}
}

func counterNeverLowered(t *testing.T) {
	// A login that reports 5 raises the list to 5; a later one that reports 3
	// still logs in, is told once with the key's principal, and leaves the
	// list at 5.
	w := newWorld(t)
	phone, key := w.pair("lead-a", nil)
	src := seatSrc
	src.Principal = "lead-a"
	login := func() error {
		t.Helper()
		_, err := w.loginWith(src, phone, w.challenge(src))
		return err
	}
	phone.SignCount = 5
	if err := login(); err != nil {
		t.Fatal(err)
	}
	if got := w.keys.counter(key.ID); got != 5 || len(w.told()) != 0 {
		t.Fatalf("the counter is %d, told %q", got, w.told())
	}
	phone.SignCount = 3
	if err := login(); err != nil {
		t.Fatalf("a counter that did not grow was refused: %v", err)
	}
	told := w.told()
	if len(told) != 1 || told[0].principal != "lead-a" || !strings.Contains(told[0].line, "may have been copied") ||
		!strings.Contains(told[0].line, key.ID) || !strings.Contains(told[0].line, src.Session) {
		t.Fatalf("told %q", told)
	}
	if got := w.keys.counter(key.ID); got != 5 || w.keys.raises != 1 {
		t.Fatalf("the counter is %d after %d raises", got, w.keys.raises)
	}
	// The clone line goes to NoticeAbout alone: the caller's own callback tells
	// the operator as well as the principal.
	if n := len(w.noticed()); n != 0 {
		t.Fatalf("Notice got %d lines of a line about a credential", n)
	}

	// A list with no room for counters keeps the highest in memory, tells "no
	// room" once per key, and tells a later lower counter as a clone against
	// the memory's.
	w = newWorld(t)
	phone, key = w.pair("", nil)
	w.keys.failRaise = seatkeys.ErrKeysFull
	login = func() error {
		t.Helper()
		_, err := w.loginWith(seatSrc, phone, w.challenge(seatSrc))
		return err
	}
	phone.SignCount = 5
	if err := login(); err != nil {
		t.Fatal(err)
	}
	if told := w.told(); len(told) != 1 || !strings.Contains(told[0].line, "no room left") || !strings.Contains(told[0].line, key.ID) {
		t.Fatalf("told %q", told)
	}
	phone.SignCount = 6
	if err := login(); err != nil {
		t.Fatal(err)
	}
	if n := len(w.told()); n != 1 {
		t.Fatalf("the lack of room was told again: %q", w.told())
	}
	phone.SignCount = 4
	if err := login(); err != nil {
		t.Fatal(err)
	}
	if told := w.told(); len(told) != 2 || !strings.Contains(told[1].line, "may have been copied") {
		t.Fatalf("a later 4 against the memory's 6: %q", told)
	}
	if got := w.keys.counter(key.ID); got != 0 || w.keys.raises != 0 {
		t.Fatalf("the list's counter is %d after %d raises", got, w.keys.raises)
	}
	// Any other failure of the list is told each time, with the error's text.
	w.keys.failRaise = errors.New("the store is down")
	phone.SignCount = 20
	if err := login(); err != nil {
		t.Fatal(err)
	}
	if told := w.told(); len(told) != 3 || !strings.Contains(told[2].line, "could not be kept") {
		t.Fatalf("told %q", told)
	}

	// A passkey that always reports 0, as a synced one does, is never told.
	w = newWorld(t)
	phone, _ = w.pair("", nil)
	for i := 0; i < 3; i++ {
		if _, err := w.loginWith(seatSrc, phone, w.challenge(seatSrc)); err != nil {
			t.Fatal(err)
		}
	}
	if len(w.told()) != 0 || len(w.noticed()) != 0 || w.keys.raises != 0 {
		t.Fatalf("a counter that is always 0 was told: %q, %d raises", w.told(), w.keys.raises)
	}
}

// countingRand counts the reads of its source. Each read starts with the byte
// ab, so that a challenge id always holds a letter: about one in 1800 random ids
// is all digits, and such an id is the same in upper case.
type countingRand struct{ reads atomic.Int64 }

func (c *countingRand) Read(p []byte) (int, error) {
	c.reads.Add(1)
	n, err := io.ReadFull(crand.Reader, p)
	if n > 0 {
		p[0] = 0xab
	}
	return n, err
}

// seatSourceDrawsNothing holds that a call from a source that is not a seat
// is refused before a challenge is drawn or burnt.
func seatSourceDrawsNothing(t *testing.T) {
	rnd := &countingRand{}
	w := newWorld(t, func(c *seatauth.Config) { c.ChallengeRand = rnd })
	phone, _ := w.pair("", nil)
	lc := w.challenge(seatSrc)
	reads := rnd.reads.Load()
	notSeat := seatSrc
	notSeat.Surface = "console"
	decider := seatSrc
	decider.Decider = true
	badPrincipal := seatSrc
	badPrincipal.Principal = "UPPER"
	for name, c := range map[string]struct {
		src  ownerwire.Source
		want error
	}{
		"another surface": {notSeat, seatauth.ErrNotSeat},
		"the decider":     {decider, seatauth.ErrNotSeat},
		"a bad principal": {badPrincipal, seatauth.ErrPrincipal},
	} {
		if _, err := w.auth.SeatLoginChallenge(context.Background(), c.src, testGate); err != c.want {
			t.Errorf("%s, a challenge: %v, want %v", name, err, c.want)
		}
		if _, err := w.auth.SeatLogin(context.Background(), c.src, testGate, ownerwire.SeatLoginParams{ChallengeID: lc.ChallengeID, Assertion: sign(t, phone, lc.Challenge)}); err != c.want {
			t.Errorf("%s, a login: %v, want %v", name, err, c.want)
		}
	}
	if got := rnd.reads.Load(); got != reads {
		t.Errorf("%d reads of the random source for refused calls", got-reads)
	}
	if n := w.auth.Store().Len(seatauth.KindLogin); n != 1 {
		t.Errorf("%d challenges held after refused calls, want the one drawn before", n)
	}
	// The gate's values and the envelope are refused before a challenge is
	// burnt as well.
	if _, err := w.auth.SeatLogin(context.Background(), seatSrc, ownerwire.Gate{}, ownerwire.SeatLoginParams{ChallengeID: lc.ChallengeID, Assertion: sign(t, phone, lc.Challenge)}); err != seatauth.ErrGate {
		t.Errorf("a gate of no form: %v", err)
	}
	if _, err := w.auth.SeatLogin(context.Background(), seatSrc, testGate, ownerwire.SeatLoginParams{ChallengeID: strings.ToUpper(lc.ChallengeID), Assertion: sign(t, phone, lc.Challenge)}); err != seatauth.ErrSeatParams {
		t.Errorf("a challenge id in upper case: %v", err)
	}
	if _, err := w.loginWith(seatSrc, phone, lc); err != nil {
		t.Fatalf("the challenge after the refused calls: %v", err)
	}
}

func errorsHoldNothingTheSeatSent(t *testing.T) {
	w := newWorld(t)
	phone, key := w.pair("", nil)
	secretsOf := func(a ownerwire.Assertion, challengeID string) []string {
		return []string{
			string(a.ClientDataJSON), hexOf(a.CredentialID), b64(a.CredentialID), b64(a.Signature),
			hexOf(a.Signature), hexOf(a.AuthenticatorData), challengeID, "evil.example",
		}
	}

	// A login that does not verify: its error names the check that failed and
	// holds nothing of what the seat sent.
	lc := w.challenge(seatSrc)
	phone.Origin = "https://evil.example"
	a := sign(t, phone, lc.Challenge)
	_, err := w.auth.SeatLogin(context.Background(), seatSrc, testGate, ownerwire.SeatLoginParams{ChallengeID: lc.ChallengeID, Assertion: a})
	holdsNone(t, "another origin", err, secretsOf(a, lc.ChallengeID)...)

	// The other refusals of a login, each with the same inputs.
	phone.Origin = testGate.Origin
	for name, try := range map[string]func() error{
		"a stale id": func() error {
			_, err := w.auth.SeatLogin(context.Background(), seatSrc, testGate, ownerwire.SeatLoginParams{ChallengeID: lc.ChallengeID, Assertion: a})
			return err
		},
		"an unknown key": func() error {
			stranger, _ := webauthntest.New(testGate.RPID, testGate.Origin)
			c := w.challenge(seatSrc)
			sa := sign(t, stranger, c.Challenge)
			_, err := w.auth.SeatLogin(context.Background(), seatSrc, testGate, ownerwire.SeatLoginParams{ChallengeID: c.ChallengeID, Assertion: sa})
			holdsNone(t, "an unknown key", err, secretsOf(sa, c.ChallengeID)...)
			return err
		},
		"a revoked key": func() error {
			w.keys.revoke(key.ID)
			c := w.challenge(seatSrc)
			sa := sign(t, phone, c.Challenge)
			_, err := w.auth.SeatLogin(context.Background(), seatSrc, testGate, ownerwire.SeatLoginParams{ChallengeID: c.ChallengeID, Assertion: sa})
			holdsNone(t, "a revoked key", err, secretsOf(sa, c.ChallengeID)...)
			return err
		},
		"a bad envelope": func() error {
			_, err := w.auth.SeatLogin(context.Background(), seatSrc, testGate, ownerwire.SeatLoginParams{ChallengeID: "NOT-HEX", Assertion: a})
			return err
		},
	} {
		err := try()
		if err == nil {
			t.Errorf("%s: no error", name)
			continue
		}
		holdsNone(t, name, err, secretsOf(a, lc.ChallengeID)...)
	}
	// A list that cannot be read holds the store's error for the log and no
	// word of what the seat sent.
	w.keys.failRead = errors.New("the store is down")
	_, err = w.auth.SeatLoginChallenge(context.Background(), seatSrc, testGate)
	if !errors.Is(err, seatauth.ErrKeysUnavailable) {
		t.Fatalf("an unreadable list: %v", err)
	}
}
