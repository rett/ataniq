package phoneapp

import (
	"bytes"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"ataniq/internal/approval/credkind"
	"ataniq/internal/approval/seatkeys"
	"ataniq/internal/approval/seatpair"
)

const (
	// SessionLife is how long a sign-in lasts.
	SessionLife = 12 * time.Hour

	codeLife      = 5 * time.Minute
	challengeLife = 5 * time.Minute
	maxSessions   = 16

	// The prefix makes a browser refuse the cookie from any other host.
	sessionCookie = "__Host-phone"
	visitorCookie = "__Host-phone-visitor" // before the sign-in
)

// The cookies are kept only as their hash.
type cookieHash [sha256.Size]byte

type session struct {
	key   string // the display id of the passkey
	start time.Time
}

type challenge struct {
	pairing bool // for a new passkey, else for a sign-in
	bytes   []byte
	start   time.Time
}

var b64 = base64.RawURLEncoding

func sameText(a, b string) bool { return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1 }

// token is what a page must send with a change, next to the cookie.
func (a *App) token(cookie string) string {
	mac := hmac.New(sha256.New, a.secret[:])
	mac.Write([]byte(cookie))
	return b64.EncodeToString(mac.Sum(nil))
}

func newCookie(w http.ResponseWriter, name string, life time.Duration) string {
	var raw [32]byte
	_, _ = rand.Read(raw[:]) // never returns an error
	value := b64.EncodeToString(raw[:])
	setCookie(w, name, value, int(life/time.Second))
	return value
}

func setCookie(w http.ResponseWriter, name, value string, maxAge int) {
	http.SetCookie(w, &http.Cookie{
		Name: name, Value: value, Path: "/", MaxAge: maxAge,
		Secure: true, HttpOnly: true, SameSite: http.SameSiteStrictMode,
	})
}

// cookie returns the cookie's value, or nothing if it is not one of the app's
// form or comes twice.
func cookie(r *http.Request, name string) string {
	c := r.CookiesNamed(name)
	if len(c) != 1 || len(c[0].Value) != b64.EncodedLen(32) {
		return ""
	}
	return c[0].Value
}

// signedIn gives h only requests with a live session, and changes only with
// their token.
func (a *App) signedIn(h func(http.ResponseWriter, *http.Request, session)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		value := cookie(r, sessionCookie)
		s, ok := a.session(value)
		change := r.Method == http.MethodPost
		switch {
		case !ok && change:
			http.Redirect(w, r, "/sign-in?done=again", http.StatusSeeOther)
		case !ok:
			http.Redirect(w, r, "/sign-in", http.StatusSeeOther)
		case !change || a.readForm(w, r, value):
			h(w, r, s)
		}
	}
}

// session finds the session of a cookie. Its passkey must still be good.
func (a *App) session(value string) (session, bool) {
	a.mu.Lock()
	s, ok := a.sessions[sha256.Sum256([]byte(value))]
	a.mu.Unlock()
	if !ok || over(s.start, a.cfg.Clock.Now(), SessionLife) {
		a.endSession(value)
		return session{}, false
	}
	good := a.goodKeys()
	_, ok = good[s.key]
	return s, ok
}

func (a *App) endSession(value string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	delete(a.sessions, sha256.Sum256([]byte(value)))
}

// goodKeys returns the passkeys that are not revoked, by their display id. It
// returns none if the list cannot be read.
func (a *App) goodKeys() map[string]seatkeys.StoredKey {
	keys, err := a.cfg.Keys.Keys()
	if err != nil {
		a.cfg.Log("the list of passkeys cannot be read: " + err.Error())
		return nil
	}
	good := map[string]seatkeys.StoredKey{}
	for _, k := range keys {
		if !k.Revoked {
			good[k.ID] = k
		}
	}
	return good
}

// visitor is for the changes before the sign-in.
func (a *App) visitor(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		limit := &a.signIns
		if strings.HasPrefix(r.URL.Path, "/pair") {
			limit = &a.pairs
		}
		a.mu.Lock()
		ok := limit.allow(a.cfg.Clock.Now())
		a.mu.Unlock()
		if !ok {
			http.Error(w, "Too many tries. Wait a few minutes.", http.StatusTooManyRequests)
			return
		}
		if a.readForm(w, r, cookie(r, visitorCookie)) {
			h(w, r)
		}
	}
}

// visitorToken returns the token of a page before the sign-in.
func (a *App) visitorToken(w http.ResponseWriter, r *http.Request) string {
	value := cookie(r, visitorCookie)
	if value == "" {
		value = newCookie(w, visitorCookie, 0)
	}
	return a.token(value)
}

// newChallenge answers a challenge and keeps it for this visitor. It replaces
// the last one.
func (a *App) newChallenge(w http.ResponseWriter, r *http.Request, pairing bool) {
	c := challenge{pairing: pairing, bytes: make([]byte, 32), start: a.cfg.Clock.Now()}
	_, _ = rand.Read(c.bytes) // never returns an error
	a.mu.Lock()
	for k, old := range a.challenges {
		if over(old.start, c.start, challengeLife) {
			delete(a.challenges, k)
		}
	}
	a.challenges[sha256.Sum256([]byte(cookie(r, visitorCookie)))] = c
	a.mu.Unlock()
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = w.Write([]byte(b64.EncodeToString(c.bytes)))
}

// challenge returns the challenge of this visitor, or nil. With take it is gone.
func (a *App) challenge(r *http.Request, pairing, take bool) []byte {
	k := cookieHash(sha256.Sum256([]byte(cookie(r, visitorCookie))))
	a.mu.Lock()
	defer a.mu.Unlock()
	c, ok := a.challenges[k]
	if !ok || c.pairing != pairing {
		return nil
	}
	if take {
		delete(a.challenges, k)
	}
	if over(c.start, a.cfg.Clock.Now(), challengeLife) {
		return nil
	}
	return c.bytes
}

// sent decodes fields of a form that hold bytes.
func sent(r *http.Request, names ...string) ([][]byte, bool) {
	list := make([][]byte, len(names))
	for i, name := range names {
		b, err := b64.DecodeString(r.PostForm.Get(name))
		if err != nil || len(b) == 0 {
			return nil, false
		}
		list[i] = b
	}
	return list, true
}

const tooLate = "This took too long. Try again."

func (a *App) signInPage(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.session(cookie(r, sessionCookie)); ok {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	w.Header().Set("Permissions-Policy", permissions("()", "(self)"))
	a.show(w, r, "sign-in", view{Title: "Sign in", Token: a.visitorToken(w, r), Data: a.cfg.RPID})
}

func (a *App) signInChallenge(w http.ResponseWriter, r *http.Request) { a.newChallenge(w, r, false) }

func (a *App) signIn(w http.ResponseWriter, r *http.Request) {
	want := a.challenge(r, false, true)
	if want == nil {
		http.Error(w, tooLate, http.StatusForbidden)
		return
	}
	in, ok := sent(r, "id", "client", "auth", "signature")
	if !ok {
		http.Error(w, "This form cannot be read.", http.StatusBadRequest)
		return
	}
	k, ok := a.goodKeys()[seatkeys.KeyDisplayID(in[0])]
	if !ok {
		a.log(r, "a sign-in with an unknown passkey was refused")
		http.Error(w, "This passkey is not paired with this computer.", http.StatusForbidden)
		return
	}
	res, err := credkind.Verify(credkind.Credential{
		Kind: k.Kind, CredentialID: k.CredentialID, SPKI: k.PublicKey, AAGUID: k.AAGUID,
		BackupEligible: k.BackupEligible, BackupState: k.BackupState, SignCount: k.Counter,
	}, credkind.AssertionInput{CredentialID: in[0], ClientDataJSON: in[1], AuthenticatorData: in[2], Signature: in[3]},
		credkind.Expect{Challenge: want, Origin: a.cfg.Origin, RPID: a.cfg.RPID})
	if err != nil {
		a.log(r, "a sign-in with the passkey %s was refused: %v", k.ID, err)
		http.Error(w, "The passkey was not accepted. Try again.", http.StatusForbidden)
		return
	}
	now := a.cfg.Clock.Now()
	if res.CounterSuspect {
		a.log(r, "the passkey %s counted its uses wrong, so there may be a copy of it", k.ID)
	} else if res.Counter > k.Counter {
		if err := a.cfg.Keys.RaiseCounter(k.ID, res.Counter, now.Round(0)); err != nil {
			a.log(r, "the counter of the passkey %s could not be kept: %v", k.ID, err)
		}
	}
	a.endSession(cookie(r, sessionCookie))
	value := newCookie(w, sessionCookie, SessionLife)
	a.mu.Lock()
	if len(a.sessions) >= maxSessions {
		var oldest cookieHash
		first := now
		for k, s := range a.sessions {
			if !s.start.After(first) {
				oldest, first = k, s.start
			}
		}
		delete(a.sessions, oldest)
	}
	a.sessions[sha256.Sum256([]byte(value))] = session{key: k.ID, start: now}
	a.mu.Unlock()
	a.log(r, "signed in with the passkey %s", k.ID)
	w.WriteHeader(http.StatusNoContent)
}

func (a *App) signOut(w http.ResponseWriter, r *http.Request, _ session) {
	a.endSession(cookie(r, sessionCookie))
	setCookie(w, sessionCookie, "", -1)
	http.Redirect(w, r, "/sign-in", http.StatusSeeOther)
}

// PairState is where a pairing stands.
type PairState struct {
	// Open says that the code can still be used.
	Open bool
	// Words are those of the key that a phone made, if one waits for
	// ConfirmPairing. ID names that key.
	Words string
	ID    string
}

// StartPairing opens a pairing for five minutes and returns its code, 20 letters
// and digits. The code is good for one phone and five wrong tries. A pairing that
// is open ends. The address of the page is Origin/pair, and Origin/pair#CODE
// fills in the code.
func (a *App) StartPairing() (code string, err error) {
	a.pairMu.Lock()
	defer a.pairMu.Unlock()
	code, err = a.pairing.Start(true)
	if err == nil {
		a.codeTime = a.cfg.Clock.Now()
	}
	return code, err
}

// codeOpen needs pairMu.
func (a *App) codeOpen() bool {
	now := a.cfg.Clock.Now()
	return !a.codeTime.IsZero() && !over(a.codeTime, now, codeLife) && a.pairing.Phase(now) == seatpair.PhaseOpen
}

// Pairing says where the pairing stands.
func (a *App) Pairing() PairState {
	a.pairMu.Lock()
	defer a.pairMu.Unlock()
	s := PairState{Open: a.codeOpen()}
	now := a.cfg.Clock.Now()
	if words, ok := a.pairing.Pending(now); ok {
		s.Words = words.String()
		s.ID, _ = a.pairing.PendingID(now)
	}
	return s
}

// ConfirmPairing puts the key with this id of PairState on the list. The user
// has compared the words.
func (a *App) ConfirmPairing(id string) error {
	a.pairMu.Lock()
	defer a.pairMu.Unlock()
	c, err := a.pairing.Confirm(a.cfg.Clock.Now(), id)
	if err != nil {
		return err
	}
	_, err = a.cfg.Keys.AddKey(seatkeys.NewKey{
		CredentialID: c.ID, PublicKey: c.SPKI, Kind: a.claim.Kind, AAGUID: a.claim.AAGUID,
		BackupEligible: a.claim.BackupEligible, BackupState: a.claim.BackupState, Counter: a.claim.SignCount,
		PairedAt: c.PairedAt.Round(0), Words: c.Fingerprint().String(),
	})
	return err
}

// EndPairing closes the code and drops a key that waits.
func (a *App) EndPairing() {
	a.pairMu.Lock()
	defer a.pairMu.Unlock()
	a.codeTime = time.Time{}
	if id, ok := a.pairing.PendingID(a.cfg.Clock.Now()); ok {
		_ = a.pairing.Reject(id)
	}
}

const pairClosed = "Pairing is not open. Start it on the computer."

func (a *App) pairPage(w http.ResponseWriter, r *http.Request) {
	a.pairMu.Lock()
	open := a.codeOpen()
	a.pairMu.Unlock()
	v := view{Title: "Pair this phone"}
	if open {
		w.Header().Set("Permissions-Policy", permissions("(self)", "()"))
		v.Token, v.Data = a.visitorToken(w, r), a.cfg.RPID
	}
	a.show(w, r, "pair", v)
}

func (a *App) pairChallenge(w http.ResponseWriter, r *http.Request) {
	a.pairMu.Lock()
	open := a.codeOpen()
	a.pairMu.Unlock()
	if !open {
		http.Error(w, pairClosed, http.StatusForbidden)
		return
	}
	a.newChallenge(w, r, true)
}

// typed is a code as a person types it: with gaps, in small letters, and with
// the letters that the code never has for the digits they look like.
var typed = strings.NewReplacer(" ", "", "-", "", "O", "0", "I", "1", "L", "1")

func (a *App) pair(w http.ResponseWriter, r *http.Request) {
	a.pairMu.Lock()
	defer a.pairMu.Unlock()
	if !a.codeOpen() {
		http.Error(w, pairClosed, http.StatusForbidden)
		return
	}
	want := a.challenge(r, true, false)
	if want == nil {
		http.Error(w, tooLate, http.StatusForbidden)
		return
	}
	in, ok := sent(r, "id", "client", "auth", "key")
	if !ok || !madeHere(in[1], want, a.cfg.Origin) {
		http.Error(w, "The passkey was not accepted. Try again.", http.StatusBadRequest)
		return
	}
	claim, err := credkind.Register(credkind.RegistrationInput{
		RPID: a.cfg.RPID, CredentialID: in[0], AuthenticatorData: in[2], SPKI: in[3],
	})
	if err != nil {
		a.log(r, "a new passkey was refused: %v", err)
		http.Error(w, "The passkey was not accepted. This phone needs a lock with a face, finger or passcode.", http.StatusBadRequest)
		return
	}
	code := typed.Replace(strings.ToUpper(r.PostForm.Get("code")))
	words, err := a.pairing.Present(code, in[0], in[3], a.cfg.Clock.Now())
	if errors.Is(err, seatpair.ErrWrongCode) {
		a.log(r, "a wrong pairing code was refused")
		// The challenge stays, so the same passkey can come with the right code.
		http.Error(w, "This code is not right. Look at it again.", http.StatusForbidden)
		return
	}
	if err != nil {
		http.Error(w, pairClosed, http.StatusForbidden)
		return
	}
	a.challenge(r, true, true)
	a.claim = claim
	a.log(r, "a phone with the right code waits for the yes on the computer")
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = w.Write([]byte(words.String()))
}

// madeHere checks the client data of a new passkey. Nothing signs it, so this
// finds a mistake or a page of another origin, and the code does the rest.
func madeHere(data, challenge []byte, origin string) bool {
	var c struct {
		Type        string `json:"type"`
		Challenge   string `json:"challenge"`
		Origin      string `json:"origin"`
		CrossOrigin bool   `json:"crossOrigin"`
	}
	if err := json.Unmarshal(data, &c); err != nil {
		return false
	}
	got, err := b64.DecodeString(c.Challenge)
	return err == nil && c.Type == "webauthn.create" && bytes.Equal(got, challenge) && c.Origin == origin && !c.CrossOrigin
}
