package seatauth_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"strings"
	"sync"
	"testing"
	"time"

	"ataniq/internal/approval/credkind"
	"ataniq/internal/approval/ownerwire"
	"ataniq/internal/approval/seatauth"
	"ataniq/internal/approval/seatkeys"
	"ataniq/internal/approval/webauthntest"
)

// start is the fixed clock of the tests.
var start = time.Date(2026, 11, 20, 14, 2, 4, 0, time.UTC)

// The two seats of the tests, by their gate sessions.
var (
	seatSrc  = ownerwire.Source{Surface: ownerwire.SurfaceSeat, Session: "ab12ab12ab12ab12"}
	otherSrc = ownerwire.Source{Surface: ownerwire.SurfaceSeat, Session: "cd34cd34cd34cd34"}
)

const words = "acorn bridge cedar delta ember falcon garden harbor"

// fakeKeys is a list of deciding keys in memory, with the rules of the real
// one that the leaf depends on, and a way to make it fail.
type fakeKeys struct {
	mu       sync.Mutex
	keys     []seatkeys.StoredKey
	rejected []seatkeys.RejectedPairing
	// failRead, failAdd, failReject and failRaise are the errors the calls
	// answer with while set.
	failRead, failAdd, failReject, failRaise error
	// raises counts the counters raised, and added the credentials added.
	raises, added int
	// recovery makes the enrollment view answer owner recovery, as the real
	// list does when no usable owner key is left.
	recovery bool
}

func (f *fakeKeys) Keys() ([]seatkeys.StoredKey, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failRead != nil {
		return nil, f.failRead
	}
	out := make([]seatkeys.StoredKey, len(f.keys))
	for i, k := range f.keys {
		k.CredentialID = bytes.Clone(k.CredentialID)
		k.PublicKey = bytes.Clone(k.PublicKey)
		out[i] = k
	}
	return out, nil
}

func (f *fakeKeys) AddKey(n seatkeys.NewKey) (seatkeys.StoredKey, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failAdd != nil {
		return seatkeys.StoredKey{}, f.failAdd
	}
	id := seatkeys.KeyDisplayID(n.CredentialID)
	for _, k := range f.keys {
		if k.ID == id {
			return seatkeys.StoredKey{}, seatkeys.ErrKeyExists
		}
	}
	if len(f.keys) >= seatkeys.MaxKeys {
		return seatkeys.StoredKey{}, seatkeys.ErrKeysFull
	}
	k := seatkeys.StoredKey{
		ID: id, CredentialID: bytes.Clone(n.CredentialID), PublicKey: bytes.Clone(n.PublicKey),
		Class: "owner", Kind: n.Kind, AAGUID: n.AAGUID, BackupEligible: n.BackupEligible, BackupState: n.BackupState, Counter: n.Counter,
		PairedAt: n.PairedAt.Truncate(time.Second), Words: n.Words, Principal: n.Principal,
	}
	f.keys = append(f.keys, k)
	f.added++
	return k, nil
}

func (f *fakeKeys) AppendRejected(r seatkeys.RejectedPairing) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failReject != nil {
		return f.failReject
	}
	f.rejected = append(f.rejected, r)
	return nil
}

func (f *fakeKeys) RaiseCounter(id string, counter uint32, at time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failRaise != nil {
		return f.failRaise
	}
	for i := range f.keys {
		if f.keys[i].ID != id {
			continue
		}
		if f.keys[i].Revoked || counter <= f.keys[i].Counter {
			return nil
		}
		f.keys[i].Counter = counter
		f.raises++
		return nil
	}
	return seatkeys.ErrKeyUnknown
}

// put puts a row on the list as it is.
func (f *fakeKeys) put(k seatkeys.StoredKey) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.keys = append(f.keys, k)
}

// counter is the counter of a credential on the list.
func (f *fakeKeys) counter(id string) uint32 {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, k := range f.keys {
		if k.ID == id {
			return k.Counter
		}
	}
	return 0
}

// revoke marks a credential revoked, as the desk does.
func (f *fakeKeys) revoke(id string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := range f.keys {
		if f.keys[i].ID == id {
			f.keys[i].Revoked, f.keys[i].RevokedAt = true, start
		}
	}
}

// fakeClock is a clock moved by hand. Its raw reading is the wall reading,
// with no monotonic part, unless a test sets one that has.
type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) now() (raw, wall time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t, c.t.Round(0)
}

func (c *fakeClock) set(t time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = t
}

func (c *fakeClock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

// about is a line told about the credential of a principal.
type about struct{ principal, line string }

// world is an Auth with a fake list, a fake clock and what it told.
type world struct {
	t     *testing.T
	keys  *fakeKeys
	clock *fakeClock
	auth  *seatauth.Auth

	mu      sync.Mutex
	notices []string
	abouts  []about
	logs    []string
	// policy is the kind policy of "project-a"; nil accepts every kind.
	policy []string
}

// newWorld makes a world; change, when set, changes the Auth's config first.
func newWorld(t *testing.T, change ...func(*seatauth.Config)) *world {
	t.Helper()
	w := &world{t: t, keys: &fakeKeys{}, clock: &fakeClock{t: start}}
	cfg := seatauth.Config{
		Keys: w.keys,
		Now:  w.clock.now,
		KindPolicy: func(project string) (credkind.Policy, bool) {
			w.mu.Lock()
			defer w.mu.Unlock()
			if project != "project-a" {
				return credkind.Policy{}, false
			}
			return credkind.Policy{Accepted: append([]string(nil), w.policy...)}, true
		},
		SeatLog: func(line string) {
			w.mu.Lock()
			defer w.mu.Unlock()
			w.logs = append(w.logs, line)
		},
		Notice: func(line string) {
			w.mu.Lock()
			defer w.mu.Unlock()
			w.notices = append(w.notices, line)
		},
		NoticeAbout: func(principal, line string) {
			w.mu.Lock()
			defer w.mu.Unlock()
			w.abouts = append(w.abouts, about{principal, line})
		},
	}
	for _, c := range change {
		c(&cfg)
	}
	a, err := seatauth.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	w.auth = a
	return w
}

// told returns what NoticeAbout was called with, in order.
func (w *world) told() []about {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]about(nil), w.abouts...)
}

// noticed returns what Notice was called with, in order.
func (w *world) noticed() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]string(nil), w.notices...)
}

// pair makes a passkey for the gate's origin and puts it on the list as the
// desk's confirm does: registered by credkind from its registration, for the
// principal. change, when set, changes the authenticator first.
func (w *world) pair(principal string, change func(*webauthntest.Authenticator)) (*webauthntest.Authenticator, seatkeys.StoredKey) {
	w.t.Helper()
	a, err := webauthntest.New(testGate.RPID, testGate.Origin)
	if err != nil {
		w.t.Fatal(err)
	}
	if change != nil {
		change(a)
	}
	reg := a.Create(bytes.Repeat([]byte{1}, 32))
	c, err := credkind.Register(credkind.RegistrationInput{RPID: a.RPID, CredentialID: reg.CredentialID, SPKI: reg.PublicKey, AuthenticatorData: reg.AuthenticatorData})
	if err != nil {
		w.t.Fatal(err)
	}
	k, err := w.keys.AddKey(seatkeys.NewKey{
		CredentialID: c.CredentialID, PublicKey: c.SPKI, Kind: c.Kind, AAGUID: c.AAGUID,
		BackupEligible: c.BackupEligible, BackupState: c.BackupState, Counter: c.SignCount,
		PairedAt: start, Words: words, Principal: principal,
	})
	if err != nil {
		w.t.Fatal(err)
	}
	return a, k
}

// filler puts a good credential on the list that no authenticator holds.
func (w *world) filler(kind, principal string) seatkeys.StoredKey {
	w.t.Helper()
	id := make([]byte, 32)
	if _, err := rand.Read(id); err != nil {
		w.t.Fatal(err)
	}
	k := seatkeys.StoredKey{
		ID: seatkeys.KeyDisplayID(id), CredentialID: id, PublicKey: []byte("k"), Class: seatkeys.ClassOwner, Kind: kind,
		PairedAt: start, Words: words, Principal: principal,
	}
	w.keys.put(k)
	return k
}

// sign has the phone sign a challenge.
func sign(t *testing.T, a *webauthntest.Authenticator, challenge []byte) ownerwire.Assertion {
	t.Helper()
	got, err := a.Get(challenge)
	if err != nil {
		t.Fatal(err)
	}
	return ownerwire.Assertion{CredentialID: got.CredentialID, AuthenticatorData: got.AuthenticatorData, ClientDataJSON: got.ClientDataJSON, Signature: got.Signature}
}

// challenge asks a login challenge as src.
func (w *world) challenge(src ownerwire.Source) ownerwire.SeatLoginChallengeResult {
	w.t.Helper()
	lc, err := w.auth.SeatLoginChallenge(context.Background(), src, testGate)
	if err != nil {
		w.t.Fatal(err)
	}
	return lc
}

// loginWith logs in as src with the challenge lc, signed by the phone.
func (w *world) loginWith(src ownerwire.Source, a *webauthntest.Authenticator, lc ownerwire.SeatLoginChallengeResult) (ownerwire.SeatLoginResult, error) {
	w.t.Helper()
	return w.auth.SeatLogin(context.Background(), src, testGate, ownerwire.SeatLoginParams{ChallengeID: lc.ChallengeID, Assertion: sign(w.t, a, lc.Challenge)})
}

// login asks a challenge and logs in with it, as seatSrc.
func (w *world) login(a *webauthntest.Authenticator) (ownerwire.SeatLoginResult, error) {
	w.t.Helper()
	return w.loginWith(seatSrc, a, w.challenge(seatSrc))
}

// holdsNone fails when the text of err holds one of the things the seat sent.
func holdsNone(t *testing.T, what string, err error, secrets ...string) {
	t.Helper()
	if err == nil {
		t.Errorf("%s: no error", what)
		return
	}
	for _, s := range secrets {
		if s != "" && strings.Contains(err.Error(), s) {
			t.Errorf("%s: the error text %q holds %q", what, err, s)
		}
	}
}

func (f *fakeKeys) EnrollmentKeys() ([]seatkeys.StoredKey, error) {
	f.mu.Lock()
	rec := f.recovery
	f.mu.Unlock()
	if rec {
		return nil, seatkeys.ErrOwnerRecovery
	}
	return f.Keys()
}
func (f *fakeKeys) AddFirstKey(n seatkeys.NewKey) (seatkeys.StoredKey, error) { return f.AddKey(n) }

func (f *fakeKeys) RecordPairRejection(r seatkeys.RejectedPairing) error { return f.AppendRejected(r) }
