package phoneapp

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"ataniq/internal/approval/seatkeys"
	"ataniq/internal/approval/webauthntest"
)

func TestPairing(t *testing.T) {
	w := newWorld(t, nil)
	key := authenticator(t)
	b := w.browser()
	if got := b.get("/pair").Body.String(); !strings.Contains(got, "Pairing is not open") || strings.Contains(got, "<form") {
		t.Errorf("without a code: %s", got)
	}
	code, err := w.app.StartPairing()
	if err != nil {
		t.Fatal(err)
	}
	if s := w.app.Pairing(); !s.Open || s.Words != "" || s.ID != "" {
		t.Errorf("the pairing is %+v", s)
	}
	made := key.Create(b.challenge("/pair"))
	wrong := b.sendPair("0000 0000 0000 0000 0000", made)
	if wrong.Code != http.StatusForbidden || !strings.Contains(wrong.Body.String(), "not right") {
		t.Errorf("a wrong code: %d %s", wrong.Code, wrong.Body)
	}
	// The same passkey, and the code as a person types it.
	typed := strings.NewReplacer("0", "o", "1", "l").Replace(strings.ToLower(code[:4] + " " + code[4:8] + "-" + code[8:]))
	rec := b.sendPair(" "+typed+" ", made)
	if rec.Code != http.StatusOK || len(strings.Fields(rec.Body.String())) != 8 {
		t.Fatalf("the right code: %d %s", rec.Code, rec.Body)
	}
	s := w.app.Pairing()
	if s.Words != rec.Body.String() || s.Open || s.ID == "" {
		t.Errorf("the computer has %+v, the phone %s", s, rec.Body)
	}

	// Before the yes the key is worth nothing, and the code is used.
	if rec := w.browser().signIn(key); rec.Code != http.StatusForbidden {
		t.Errorf("a sign-in before the yes: %d", rec.Code)
	}
	if rec := b.sendPair(code, made); rec.Code != http.StatusForbidden {
		t.Errorf("the code again: %d", rec.Code)
	}
	if err := w.app.ConfirmPairing("0000000000000000"); err == nil {
		t.Error("a yes for another key was taken")
	}
	if err := w.app.ConfirmPairing(s.ID); err != nil {
		t.Fatal(err)
	}
	if err := w.app.ConfirmPairing(s.ID); err == nil {
		t.Error("a second yes was taken")
	}
	if keys, _ := w.keys.Keys(); len(keys) != 1 || keys[0].Words != s.Words {
		t.Errorf("the list holds %+v", keys)
	}
	if rec := w.browser().signIn(key); rec.Code != http.StatusNoContent {
		t.Errorf("a sign-in after the yes: %d %s", rec.Code, rec.Body)
	}
	if strings.Contains(w.logText(), code) {
		t.Error("the code is in the log")
	}
}

func TestPairingRefusals(t *testing.T) {
	for name, c := range map[string]struct {
		key    func(*webauthntest.Authenticator)
		before func(w *world, b *browser, code string, made *webauthntest.Registration)
	}{
		"no face, finger or passcode": {key: func(k *webauthntest.Authenticator) { k.Flags = webauthntest.FlagUP }},
		"nobody there":                {key: func(k *webauthntest.Authenticator) { k.Flags = webauthntest.FlagUV }},
		"a passkey of another site":   {key: func(k *webauthntest.Authenticator) { k.RPID = "evil.test" }},
		"a page of another site":      {key: func(k *webauthntest.Authenticator) { k.Origin = "https://evil.test" }},
		"the key of another passkey": {before: func(w *world, _ *browser, _ string, made *webauthntest.Registration) {
			made.PublicKey = authenticator(w.t).SPKI()
		}},
		"an old challenge": {before: func(w *world, b *browser, _ string, made *webauthntest.Registration) { b.challenge("/pair") }},
		"the challenge of another visitor": {before: func(w *world, b *browser, _ string, _ *webauthntest.Registration) {
			*b = *w.browser()
			b.get("/pair")
		}},
		"a sign-in's client data": {before: func(_ *world, _ *browser, _ string, made *webauthntest.Registration) {
			made.ClientDataJSON = []byte(strings.Replace(string(made.ClientDataJSON), "webauthn.create", "webauthn.get", 1))
		}},
		"five minutes": {before: func(w *world, _ *browser, _ string, _ *webauthntest.Registration) { w.pass(codeLife) }},
		"a pairing that was ended": {before: func(w *world, _ *browser, _ string, _ *webauthntest.Registration) {
			w.app.EndPairing()
		}},
		"the code of before": {before: func(w *world, _ *browser, _ string, _ *webauthntest.Registration) {
			if _, err := w.app.StartPairing(); err != nil {
				w.t.Fatal(err)
			}
		}},
		"five wrong codes": {before: func(w *world, b *browser, _ string, made *webauthntest.Registration) {
			for range 5 {
				b.sendPair(strings.Repeat("0", 20), *made)
			}
		}},
		"a restart": {before: func(w *world, _ *browser, _ string, _ *webauthntest.Registration) { w.restart() }},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t, nil)
			key := authenticator(t)
			if c.key != nil {
				c.key(key)
			}
			code, err := w.app.StartPairing()
			if err != nil {
				t.Fatal(err)
			}
			b := w.browser()
			made := key.Create(b.challenge("/pair"))
			if c.before != nil {
				c.before(w, b, code, &made)
			}
			if rec := b.sendPair(code, made); rec.Code < 400 {
				t.Errorf("it was taken: %d", rec.Code)
			}
			if s := w.app.Pairing(); s.ID != "" {
				t.Errorf("a key waits: %+v", s)
			}
		})
	}
}

// The code ends five minutes after it was made, also for a challenge that is young.
func TestPairingTime(t *testing.T) {
	for last, code := range map[time.Duration]int{time.Minute - time.Second: http.StatusOK, time.Minute: http.StatusForbidden} {
		w := newWorld(t, nil)
		typed, err := w.app.StartPairing()
		if err != nil {
			t.Fatal(err)
		}
		w.pass(codeLife - time.Minute)
		b := w.browser()
		made := authenticator(t).Create(b.challenge("/pair"))
		w.pass(last)
		if rec := b.sendPair(typed, made); rec.Code != code {
			t.Errorf("after 4 minutes and %v: %d, want %d", last, rec.Code, code)
		}
	}
}

// A challenge for a new passkey does not sign anybody in.
func TestChallengeOfAPairing(t *testing.T) {
	w := newWorld(t, nil)
	key := authenticator(t)
	w.paired(key)
	if _, err := w.app.StartPairing(); err != nil {
		t.Fatal(err)
	}
	b := w.browser()
	made, err := key.Get(b.challenge("/pair"))
	if err != nil {
		t.Fatal(err)
	}
	if rec := b.sendSignIn(made); rec.Code != http.StatusForbidden {
		t.Errorf("it signed in: %d", rec.Code)
	}
}

// A key that waits is gone when the user says no or the pairing starts again.
func TestPairingDropped(t *testing.T) {
	for name, drop := range map[string]func(*App){
		"no":        (*App).EndPairing,
		"once more": func(a *App) { _, _ = a.StartPairing() },
	} {
		w := newWorld(t, nil)
		key := authenticator(t)
		code, err := w.app.StartPairing()
		if err != nil {
			t.Fatal(err)
		}
		b := w.browser()
		if rec := b.sendPair(code, key.Create(b.challenge("/pair"))); rec.Code != http.StatusOK {
			t.Fatal(rec.Code, rec.Body)
		}
		id := w.app.Pairing().ID
		drop(w.app)
		if err := w.app.ConfirmPairing(id); err == nil {
			t.Errorf("%s: the key was still taken", name)
		}
		if keys, _ := w.keys.Keys(); len(keys) != 0 {
			t.Errorf("%s: %d keys", name, len(keys))
		}
	}
}

func TestSignInRefusals(t *testing.T) {
	for name, c := range map[string]struct {
		key    func(*webauthntest.Authenticator)
		before func(w *world, b *browser, made *webauthntest.Assertion)
	}{
		"no face, finger or passcode": {key: func(k *webauthntest.Authenticator) { k.Flags = webauthntest.FlagUP }},
		"a passkey of another site":   {key: func(k *webauthntest.Authenticator) { k.RPID = "evil.test" }},
		"a page of another site":      {key: func(k *webauthntest.Authenticator) { k.Origin = "https://evil.test" }},
		"another key under the name of this one": {key: func(k *webauthntest.Authenticator) {
			other, _ := webauthntest.New(testHost, testOrigin)
			k.Key = other.Key
		}},
		"a passkey that is not paired": {key: func(k *webauthntest.Authenticator) {
			other, _ := webauthntest.New(testHost, testOrigin)
			*k = *other
		}},
		"a changed signature": {before: func(_ *world, _ *browser, made *webauthntest.Assertion) { made.Signature[len(made.Signature)-1] ^= 1 }},
		"the same answer again": {before: func(w *world, b *browser, made *webauthntest.Assertion) {
			if rec := b.sendSignIn(*made); rec.Code != http.StatusNoContent {
				w.t.Fatal(rec.Code, rec.Body)
			}
			delete(b.cookies, sessionCookie)
		}},
		"another challenge": {before: func(_ *world, b *browser, _ *webauthntest.Assertion) { b.challenge("/sign-in") }},
		"the challenge of another visitor": {before: func(w *world, b *browser, _ *webauthntest.Assertion) {
			*b = *w.browser()
			b.challenge("/sign-in")
		}},
		"five minutes": {before: func(w *world, _ *browser, _ *webauthntest.Assertion) { w.pass(challengeLife) }},
		"a revoked passkey": {before: func(w *world, _ *browser, _ *webauthntest.Assertion) {
			keys, _ := w.keys.Keys()
			if err := w.keys.RevokeKeys([]string{keys[0].ID}, w.now); err != nil {
				w.t.Fatal(err)
			}
		}},
		"a list that cannot be read": {before: func(w *world, _ *browser, _ *webauthntest.Assertion) { w.keys.Close() }},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t, nil)
			key := authenticator(t)
			w.paired(key)
			if c.key != nil {
				c.key(key)
			}
			b := w.browser()
			made, err := key.Get(b.challenge("/sign-in"))
			if err != nil {
				t.Fatal(err)
			}
			if c.before != nil {
				c.before(w, b, &made)
			}
			if rec := b.sendSignIn(made); rec.Code < 400 {
				t.Errorf("it was taken: %d", rec.Code)
			}
			if b.cookies[sessionCookie] != "" {
				t.Error("it got a session")
			}
		})
	}
}

func TestSession(t *testing.T) {
	w := newWorld(t, nil)
	b, _ := w.signedIn()
	in := func() bool { return b.get("/").Code == http.StatusOK }
	w.pass(SessionLife - time.Second)
	if !in() {
		t.Error("it ended before 12 hours")
	}
	w.pass(time.Second)
	if in() {
		t.Error("it lasts longer than 12 hours")
	}
	w.pass(-time.Hour)
	if in() {
		t.Error("it came back when the clock was set back")
	}

	b, _ = w.signedIn()
	old := b.cookies[sessionCookie]
	b.post("/sign-out")
	b.cookies[sessionCookie] = old
	if in() {
		t.Error("it is good after the sign-out")
	}

	b, _ = w.signedIn()
	keys, _ := w.keys.Keys()
	if err := w.keys.RevokeKeys([]string{keys[len(keys)-1].ID}, w.now); err != nil {
		t.Fatal(err)
	}
	if in() {
		t.Error("it is good after its passkey was revoked")
	}

	b, _ = w.signedIn()
	w.restart()
	if in() {
		t.Error("it is good after a restart")
	}
}

// A sign-in ends the session that the browser had, and there are never many.
func TestSessionsReplaced(t *testing.T) {
	w := newWorld(t, nil)
	b, key := w.signedIn()
	old := b.cookies[sessionCookie]
	w.pass(time.Second)
	// The page sends a signed-in phone to the list, so ask as a second window does.
	again := w.browser()
	again.challenge("/sign-in")
	made, err := key.Get(again.challenge("/sign-in"))
	if err != nil {
		t.Fatal(err)
	}
	again.cookies[sessionCookie] = old
	if rec := again.sendSignIn(made); rec.Code != http.StatusNoContent || again.cookies[sessionCookie] == old {
		t.Fatal("the cookie stayed the same")
	}
	if b.get("/").Code == http.StatusOK {
		t.Error("the old session is still good")
	}
	for range maxSessions + 3 {
		w.pass(2 * time.Second)
		w.browser().signIn(key)
	}
	if n := len(w.app.sessions); n != maxSessions {
		t.Errorf("there are %d sessions", n)
	}
	if again.get("/").Code == http.StatusOK {
		t.Error("the oldest session is still there")
	}
}

// The counter of a passkey that has one is kept, and a copy is told.
func TestCounter(t *testing.T) {
	w := newWorld(t, nil)
	key := authenticator(t)
	key.SignCount, key.CounterStep = 5, 1
	w.paired(key)
	w.browser().signIn(key)
	if keys, _ := w.keys.Keys(); keys[0].Counter != 6 {
		t.Errorf("the counter is %d", keys[0].Counter)
	}
	key.SignCount = 2
	w.browser().signIn(key)
	if !strings.Contains(w.logText(), "there may be a copy of it") {
		t.Error("a counter that went back is not in the log")
	}
}

// The machine sleeps: the monotonic clock stands still and the wall clock goes
// on. Somebody sets the clock: it is the other way round.
func TestOver(t *testing.T) {
	t0 := time.Now()
	wall := func(d time.Duration) time.Time { return t0.Round(0).Add(d) } // has no monotonic part
	for _, c := range []struct {
		now  time.Time
		over bool
	}{
		{t0, false}, {t0.Add(time.Hour - 1), false}, {t0.Add(time.Hour), true},
		{wall(time.Hour - 1), false}, {wall(time.Hour), true}, {wall(-time.Second), false}, {wall(-time.Hour), true},
	} {
		if over(t0, c.now, time.Hour) != c.over {
			t.Errorf("over at %v: %v", c.now.Sub(t0), !c.over)
		}
	}
}

// A second phone is paired like the first, and the key file opens again with both.
func TestTwoPhones(t *testing.T) {
	w := newWorld(t, nil)
	first, second := authenticator(t), authenticator(t)
	w.paired(first)
	w.paired(second)
	if err := w.keys.Close(); err != nil {
		t.Fatal(err)
	}
	keys, err := seatkeys.OpenKeys(w.keysPath)
	if err != nil {
		t.Fatal(err)
	}
	w.keys, w.cfg.Keys = keys, keys
	w.restart()
	for i, key := range []*webauthntest.Authenticator{first, second} {
		if rec := w.browser().signIn(key); rec.Code != http.StatusNoContent {
			t.Errorf("phone %d: %d %s", i+1, rec.Code, rec.Body)
		}
	}
}
