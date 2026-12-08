package seatlink

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"ataniq/internal/approval/webauthntest"
	"ataniq/internal/seatapp"
)

// TestControlThroughTheApp: the seat app over the real link and a desk that
// serves seat.control, with a software authenticator in the phone's place:
// the banner while a window is open, the desk page with its credential and
// its notice, the control card on the Card page, and the owner's decision of
// it, which the desk verifies over the control challenge; and the seat's
// close, which names the window the banner showed.
func TestControlThroughTheApp(t *testing.T) {
	r := newPhoneCtlRig(t, "login", "control")
	r.desk.state = ctlStateResult{
		Desks: []ctlDesk{{Principal: "desk:owner", Account: "ataniq-desk-owner",
			Window: &ctlWindow{Epoch: 3, Opened: "2026-11-22T10:43:00Z", Leads: 2, Operations: 14}}},
		Pending:     []ctlPending{{ID: "cc-start-0001", Kind: "start", Principal: "desk:owner", Asked: "2026-11-22T11:55:00Z", ExpiresAt: "2026-11-22T12:10:00Z"}},
		Credentials: []ctlKey{{ID: "0123456789abcdef", Kind: "platform-passkey", Paired: "2026-11-22T08:00:00Z", New: true}},
	}
	r.hold(t, mkStart(r.desk.gate), "pending")
	h, err := seatapp.New(seatapp.Config{Origin: seatOrigin, RPID: seatRPID, Daemon: r.link, Now: func() time.Time { return r.now }})
	if err != nil {
		t.Fatal(err)
	}
	b := newBrowser(h)
	if w := b.loginWith(t, r.phone); w.Code != 200 {
		t.Fatalf("login: %d %s", w.Code, w.Body)
	}
	desk := b.do("GET", "/control/", "")
	if desk.Code != 200 {
		t.Fatalf("the desk page: %d %s", desk.Code, desk.Body)
	}
	for _, want := range []string{
		`id="control-banner"`, "for 2 leads · 14 operations", "(reported by the AI host)",
		`<input type="hidden" name="epoch" value="3">`, `id="new-keys-notice"`, "0123456789abcdef", "platform-passkey",
		`href="/cards/cc-start-0001"`, `id="nav-control"`,
	} {
		if !strings.Contains(desk.Body.String(), want) {
			t.Errorf("the desk page lacks %q", want)
		}
	}
	// The card, and the decision of it with the phone.
	page := b.do("GET", "/cards/cc-start-0001", "").Body.String()
	form := pageForm(page)
	if form == "" || !strings.Contains(page, "R2D-9XK") || !strings.Contains(page, "the launch after") || !strings.Contains(page, `id="approve"`) {
		t.Fatalf("the card page: form %q\n%s", form, page)
	}
	body, _ := json.Marshal(map[string]any{"card": "cc-start-0001", "form": form, "action": "approve", "signed_off": []int{}, "reason": ""})
	tapped := b.do("POST", "/api/decide-challenge", string(body))
	if tapped.Code != 200 {
		t.Fatalf("tap: %d %s", tapped.Code, tapped.Body)
	}
	var ch struct {
		ID        string `json:"challenge_id"`
		Challenge string `json:"challenge"`
	}
	json.Unmarshal(tapped.Body.Bytes(), &ch)
	challenge, err := b64url(ch.Challenge)
	if err != nil {
		t.Fatal(err)
	}
	as, err := r.phone.Get(challenge)
	if err != nil {
		t.Fatal(err)
	}
	done := b.do("POST", "/api/decide", decideJSON(ch.ID, as))
	if done.Code != 200 {
		t.Fatalf("decide: %d %s", done.Code, done.Body)
	}
	if got := said(t, done); got["state"] != "approved" {
		t.Errorf("answer %v", got)
	}
	r.desk.mu.Lock()
	decides := append([]ctlDecide(nil), r.dd.decides...)
	r.desk.mu.Unlock()
	if len(decides) != 1 || decides[0].Card != "cc-start-0001" || decides[0].CardSHA256 != r.digest("cc-start-0001") || decides[0].Decision != "approve" {
		t.Errorf("decides %+v", decides)
	}
	// The seat closes the window the banner showed, by its epoch.
	closed := b.postForm("/control/act", url.Values{"act": {"close"}, "principal": {"desk:owner"}, "epoch": {"3"}})
	if closed.Code != 303 || closed.Header().Get("Location") != "/control/?note=closed" {
		t.Fatalf("close: %d to %q", closed.Code, closed.Header().Get("Location"))
	}
	r.desk.mu.Lock()
	acts := append([]ctlAct(nil), r.desk.acts...)
	r.desk.mu.Unlock()
	if len(acts) != 1 || acts[0] != (ctlAct{Credential: DisplayID(r.phone.CredentialID), Verb: "act", Act: "close", Principal: "desk:owner", Epoch: 3}) {
		t.Errorf("acts %+v", acts)
	}
}

func TestControlActRemovedCallerEndsSessions(t *testing.T) {
	for _, code := range []string{"key-unknown", "key-revoked"} {
		t.Run(code, func(t *testing.T) {
			login := newFakeDesk("")
			desk := &controlDesk{actCode: code, other: (&decisionDesk{login: login}).other}
			link, _ := pipeLink(t, newIdentity(t, "seat"), []string{CapLogin, CapControl}, desk.handle)
			login.instance = link.pin
			phone, err := webauthntest.New(seatRPID, seatOrigin)
			if err != nil {
				t.Fatal(err)
			}
			login.pair(t, phone)
			h, err := seatapp.New(seatapp.Config{Origin: seatOrigin, RPID: seatRPID, Daemon: link})
			if err != nil {
				t.Fatal(err)
			}
			first, second := newBrowser(h), newBrowser(h)
			for _, b := range []*browser{first, second} {
				if w := b.loginWith(t, phone); w.Code != http.StatusOK {
					t.Fatalf("login: %d %s", w.Code, w.Body)
				}
			}
			w := first.postForm("/control/act", url.Values{"act": {"lock"}, "principal": {"desk:owner"}})
			if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "Use another paired key or owner recovery.") {
				t.Fatalf("removed caller: %d %s", w.Code, w.Body)
			}
			for _, b := range []*browser{first, second} {
				if w := b.do("GET", "/control/", ""); w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/login/" {
					t.Fatalf("session survived: %d %s", w.Code, w.Body)
				}
			}
		})
	}
}
