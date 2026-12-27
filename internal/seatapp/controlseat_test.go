package seatapp

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"
)

func (f *fakeControl) askedActs() []ControlActRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]ControlActRequest(nil), f.acts...)
}

func (f *fakeControl) stateReads() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.states
}

func TestSingleGateCardsNavigation(t *testing.T) {
	var offers GateOffers
	control := &fakeControl{state: openWindowState()}
	r := newRig(t, withControl(control), func(c *Config) {
		c.GateOffers = func() GateOffers { return offers }
	})
	s := r.login(t)
	check := func(name string, status int, desk, projects, leads, banner bool) {
		t.Helper()
		w := r.getWith(cardsPath, s)
		if w.Code != status {
			t.Errorf("%s: HTTP %d, want %d", name, w.Code, status)
		}
		page := w.Body.String()
		for id, want := range map[string]bool{
			"nav-control": desk, "nav-projects": projects, "nav-leads": leads, "control-banner": banner,
		} {
			if got := strings.Contains(page, `id="`+id+`"`); got != want {
				t.Errorf("%s: %s present = %t, want %t", name, id, got, want)
			}
		}
	}
	r.daemon.readErr = ErrDaemonUnavailable
	check("awaiting first hello", 503, true, false, false, false)
	offers = GateOffers{Known: true, Control: true, Projects: true, Leads: true}
	control.offered = true
	r.daemon.readErr = nil
	check("connected", 200, true, true, true, true)
	control.offered = false
	check("link lost after the list read", 200, true, true, true, false)
	r.daemon.readErr = ErrDaemonUnavailable
	check("link lost before the list read", 503, true, true, true, false)
	if w := r.getWith(controlPath, s); w.Code != problemNotOffered.status || !strings.Contains(w.Body.String(), problemNotOffered.message) {
		t.Errorf("offline Desk: %d %s", w.Code, w.Body)
	}
	r.daemon.readErr = nil
	offers = GateOffers{Known: true, Leads: true}
	check("new hello offers chat alone", 200, false, false, true, false)
}

func TestSectionPageAfterOfferIsWithdrawn(t *testing.T) {
	thread := projectsPath + testThread
	for _, tc := range []struct {
		path string
		want problem
	}{
		{projectsPath, problemGenesisNotOffered},
		{thread, problemGenesisNotOffered},
		{thread + "/change/kind", problemGenesisNotOffered},
		{thread + "/discard", problemGenesisNotOffered},
		{thread + "/plan", problemGenesisNotOffered},
		{"/leads/", problemChatNotOffered},
		{"/leads/daemon/alpha?after=4", problemChatNotOffered},
		{controlPath, problemNotOffered},
	} {
		t.Run(tc.path, func(t *testing.T) {
			offers := GateOffers{Known: true, Control: true, Projects: true, Leads: true}
			withdraw := func() { offers = GateOffers{Known: true} }
			chat := sampleChat()
			r := newRig(t, withGenesis(&fakeGenesis{}), withChat(chat), withControl(&fakeControl{offered: true}),
				func(c *Config) { c.GateOffers = func() GateOffers { return offers } })
			s := r.login(t)
			w := r.getWith(tc.path, s)
			if w.Code != http.StatusOK || strings.Count(w.Body.String(), `aria-current="page"`) != 1 {
				t.Fatalf("offered section: HTTP %d, want a page with one current link", w.Code)
			}
			if tc.path == "/leads/daemon/alpha?after=4" {
				chat.onRead = withdraw
			} else {
				withdraw()
			}
			w = r.getWith(tc.path, s)
			if w.Code != tc.want.status || !strings.Contains(w.Body.String(), tc.want.message) {
				t.Errorf("HTTP %d, want %d with %q", w.Code, tc.want.status, tc.want.message)
			}
			// The withdrawn section's link goes with it.
			checkProblemNav(t, tc.path, w.Body.String(), []string{"nav-cards"}, "")
		})
	}
}

// postAct posts the desk page's form of an act.
func (r *rig) postAct(form url.Values, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	return r.postForm("/control/act", form, cookies...)
}

// n4Seat holds the subtests of TestN4 about the seat's own side: the banner,
// the seat's acts and the unlock card.
func n4Seat(t *testing.T) {
	t.Run("BannerWhileOpen", func(t *testing.T) {
		r, f, s := controlRig(t, openWindowState())
		for _, path := range []string{"/cards/", "/cards/" + ctlWindowID, "/control/"} {
			page := r.body(t, path, s)
			wantAll(t, path, page, `id="control-banner"`,
				"Desk control open since 2026-11-22 10:43 UTC for 2 leads · 14 operations <span class=\"meta\">"+reported+"</span>",
				">Close window</button>", ">Lock this desk</button>", ">Brake off for this desk</button>",
				`<input type="hidden" name="epoch" value="3">`, `<input type="hidden" name="principal" value="desk:owner">`,
				`action="/control/act"`)
			// The banner is under the navigation and before the content.
			if b, m := strings.Index(page, `id="control-banner"`), strings.Index(page, "<main"); !(strings.Index(page, "</header>") < b && b < m) {
				t.Errorf("%s: the banner is not between the header and the content", path)
			}
		}
		// Every page asked for the state, and the gate was asked once.
		if n := f.stateReads(); n > 2 {
			t.Errorf("the state was read %d times for the pages of one moment", n)
		}
		// The window closes: the next page, after the state's life, has no
		// banner, and the card list is as it was.
		f.mu.Lock()
		f.state.Desks[0].Window = nil
		f.mu.Unlock()
		r.clock.Advance(controlFresh + time.Second)
		if page := r.body(t, "/cards/", s); strings.Contains(page, "control-banner") {
			t.Error("a closed window still has its banner")
		}
		// A port that is not offered, or fails, shows none and does not break the page.
		f.mu.Lock()
		f.state.Desks[0].Window = &ControlWindow{Epoch: 4, Opened: ctlTime("12:00:00"), Leads: 1, Operations: 0}
		f.stateErr = ErrDaemonUnavailable
		f.mu.Unlock()
		r.clock.Advance(controlFresh + time.Second)
		if w := r.getWith("/cards/", s); w.Code != 200 || strings.Contains(w.Body.String(), "control-banner") {
			t.Errorf("a state that cannot be read: %d, banner %v", w.Code, strings.Contains(w.Body.String(), "control-banner"))
		}
		f.mu.Lock()
		f.stateErr = nil
		f.offered = false
		f.mu.Unlock()
		r.clock.Advance(controlFresh + time.Second)
		if page := r.body(t, "/cards/", s); strings.Contains(page, "control-banner") || strings.Contains(page, `id="nav-control"`) {
			t.Error("a gate that does not offer control shows its banner or its link")
		}
		// One lead and no operation read in the singular.
		f.mu.Lock()
		f.offered = true
		f.mu.Unlock()
		r.clock.Advance(controlFresh + time.Second)
		wantAll(t, "the one-lead banner", r.body(t, "/cards/", s), "for 1 lead · 0 operations")
	})

	t.Run("LockFromSeat", func(t *testing.T) {
		r, f, s := controlRig(t, openWindowState())
		form := url.Values{"credential": {otherDisplayID}, "act": {"lock"}, "principal": {"desk:owner"}, "epoch": {"3"}}
		w := r.postAct(form, s)
		seeOtherTo(t, "lock", w, "/control/?note=locked")
		if got := f.askedActs(); len(got) != 1 || got[0] != (ControlActRequest{Credential: testDisplayID, Act: "lock", Principal: "desk:owner"}) {
			t.Errorf("acts %+v", got)
		}
		// A lock needs the seat's login and no card: no card was read or raised.
		if len(f.reads) != 0 {
			t.Errorf("a card was read: %v", f.reads)
		}
		wantAll(t, "the desk page", r.body(t, "/control/?note=locked", s), "The desk was locked. Its connections were ended.")
		// Without a session nothing is asked; another origin is refused.
		before := len(f.askedActs())
		if w := r.postAct(form); w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/login/" {
			t.Errorf("a lock without a session: %d to %q", w.Code, w.Header().Get("Location"))
		}
		req := newRequest("POST", "/control/act", strings.NewReader(form.Encode()))
		req.Header.Set("Origin", "https://elsewhere.example")
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.AddCookie(s)
		rec := httptest.NewRecorder()
		r.h.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Errorf("a lock from another origin: %d", rec.Code)
		}
		for _, bad := range []url.Values{
			{"act": {"lock"}, "principal": {"Desk:Owner"}},
			{"act": {"lock"}, "principal": {""}},
			{"act": {"lock"}},
			{"act": {"approve"}, "principal": {"desk:owner"}},
			{"principal": {"desk:owner"}},
		} {
			seeOtherTo(t, "a bad act", r.postAct(bad, s), "/control/?note=failed")
		}
		if got := len(f.askedActs()); got != before {
			t.Errorf("%d acts were asked beyond the lock", got-before)
		}
		// The desk's refusals are the page's fixed words.
		for err, note := range map[error]string{ErrBusy: "busy", ErrDaemonUnavailable: "unavailable", ErrNotOffered: "unavailable", ErrControlStale: "stale", ErrTooLarge: "failed"} {
			f.mu.Lock()
			f.actErr = err
			f.mu.Unlock()
			seeOtherTo(t, "lock refused", r.postAct(form, s), "/control/?note="+note)
		}
	})

	t.Run("CloseFromSeat", func(t *testing.T) {
		r, f, s := controlRig(t, openWindowState())
		seeOtherTo(t, "close", r.postAct(url.Values{"act": {"close"}, "principal": {"desk:owner"}, "epoch": {"3"}}, s), "/control/?note=closed")
		if got := f.askedActs(); len(got) != 1 || got[0] != (ControlActRequest{Credential: testDisplayID, Act: "close", Principal: "desk:owner", Epoch: 3}) {
			t.Errorf("acts %+v", got)
		}
		// The act names the window it closes: no epoch, a bad one or none at all is no act.
		for _, epoch := range []string{"", "0", "-1", "03", "x", "99999999999"} {
			seeOtherTo(t, "close with epoch "+epoch, r.postAct(url.Values{"act": {"close"}, "principal": {"desk:owner"}, "epoch": {epoch}}, s), "/control/?note=failed")
		}
		if len(f.askedActs()) != 1 {
			t.Errorf("acts %+v", f.askedActs())
		}
		// A window that is no longer the one the page showed is not closed.
		f.mu.Lock()
		f.actErr = ErrControlStale
		f.mu.Unlock()
		seeOtherTo(t, "close of another window", r.postAct(url.Values{"act": {"close"}, "principal": {"desk:owner"}, "epoch": {"2"}}, s), "/control/?note=stale")
		wantAll(t, "the desk page", r.body(t, "/control/?note=stale", s), "The window had changed. Nothing was done.")
		// The page's own form names the window's epoch, so its close is that one.
		wantAll(t, "the desk page", r.body(t, "/control/", s), `<input type="hidden" name="epoch" value="3">`, ">Close window</button>")
		// The acts of one credential are bounded.
		f.mu.Lock()
		f.actErr = nil
		f.mu.Unlock()
		var last *httptest.ResponseRecorder
		for i := 0; i < controlRequests+1; i++ {
			last = r.postAct(url.Values{"act": {"close"}, "principal": {"desk:owner"}, "epoch": {"3"}}, s)
		}
		seeOtherTo(t, "too many acts", last, "/control/?note=too-many")
	})

	t.Run("BrakeOffFromSeat", func(t *testing.T) {
		st := openWindowState()
		r, f, s := controlRig(t, st)
		seeOtherTo(t, "brake off", r.postAct(url.Values{"act": {"brake-off"}, "principal": {"desk:owner"}}, s), "/control/?note=brake-off")
		if got := f.askedActs(); len(got) != 1 || got[0] != (ControlActRequest{Credential: testDisplayID, Act: "brake-off", Principal: "desk:owner"}) {
			t.Errorf("acts %+v", got)
		}
		wantAll(t, "the desk page", r.body(t, "/control/?note=brake-off", s), "The brake was switched off for this desk.")
		// It is offered while the brake is on, and a desk with the brake off
		// says so and offers the unlock card, which brings it back.
		page := r.body(t, "/control/", s)
		if !strings.Contains(page, ">Brake off for this desk</button>") || strings.Contains(page, "The brake is switched off") {
			t.Error("the brake's state is not shown")
		}
		f.mu.Lock()
		f.state.Desks[0].BrakeOff = true
		f.mu.Unlock()
		page = r.body(t, "/control/", s)
		if !strings.Contains(page, "The brake is switched off for this desk.") || !strings.Contains(page, ">Unlock this desk</button>") {
			t.Error("a desk with the brake off does not say so")
		}
		if strings.Contains(page, `value="brake-off">`) {
			t.Error("brake off is offered again")
		}
	})

	t.Run("UnlockCard", func(t *testing.T) {
		st := openWindowState()
		st.Desks[0].Window = nil
		st.Desks[0].Locked = true
		r, f, s := controlRig(t, st)
		page := r.body(t, "/control/", s)
		wantAll(t, "the desk page", page, "Locked: the desk's requests are refused.", ">Unlock this desk</button>")
		if strings.Contains(page, ">Lock this desk</button>") || strings.Contains(page, "control-banner") {
			t.Error("a locked desk offers a lock, or has a banner")
		}
		// The unlock raises a card, and the seat goes to it.
		f.mu.Lock()
		f.actRes = ControlActResult{Card: ctlUnlockID}
		f.mu.Unlock()
		w := r.postAct(url.Values{"act": {"unlock"}, "principal": {"desk:owner"}}, s)
		seeOtherTo(t, "unlock", w, "/cards/"+ctlUnlockID)
		if got := f.askedActs(); len(got) != 1 || got[0] != (ControlActRequest{Credential: testDisplayID, Act: "unlock", Principal: "desk:owner"}) {
			t.Errorf("acts %+v", got)
		}
		card := r.body(t, "/cards/"+ctlUnlockID, s)
		wantAll(t, "the unlock card", card,
			"Unlock a desk", "tools home", "ataniq-desk-owner", "desk:owner", "M3P-6HJ",
			"11:30:00 UTC by the seat", "3 waiting", "the brake comes back on", "2 paired credentials",
			`id="approve"`, `id="deny"`)
		if strings.Contains(card, "control connection") {
			t.Error("an unlock names a control connection")
		}
		// It is decided as any card is: the tap draws a challenge of the card
		// and its digest, and the assertion goes with the frame the app kept.
		body := `{"card":"` + ctlUnlockID + `","action":"approve","signed_off":[],"reason":""}`
		ch := r.challengeOf(t, s, body)
		if n, _ := r.daemon.decideCounts(); n != 1 {
			t.Fatalf("challenges %d", n)
		}
		r.daemon.mu.Lock()
		asked := r.daemon.decideChs[0]
		r.daemon.mu.Unlock()
		if asked.ID != ctlUnlockID || asked.BindingSHA256 != ctlDigest('d') || !asked.Approve || asked.Reading.Whole != AllWhole {
			t.Errorf("the challenge was asked for %+v", asked)
		}
		if w := r.postWith("/api/decide", decideBodyOf(ch, testCredentialID), s); w.Code != 200 {
			t.Fatalf("decide: %d %s", w.Code, w.Body)
		}
		r.daemon.mu.Lock()
		got := r.daemon.decides
		r.daemon.mu.Unlock()
		if len(got) != 1 || got[0].Frame.ID != ctlUnlockID || got[0].Frame.BindingSHA256 != ctlDigest('d') || !got[0].Frame.Approve {
			t.Errorf("decides %+v", got)
		}
		// An unlock whose answer names no card, or a card of another family,
		// is not followed.
		for _, id := range []string{"", "ap-20261122-0001", "cc-", "cc-UP"} {
			f.mu.Lock()
			f.actRes = ControlActResult{Card: id}
			f.mu.Unlock()
			seeOtherTo(t, "unlock answered "+id, r.postAct(url.Values{"act": {"unlock"}, "principal": {"desk:owner"}}, s), "/control/?note=failed")
		}
	})

}

// seatCountsReported holds the counts of the desk page and of the banner to
// their label.
func seatCountsReported(t *testing.T, r *rig, s *http.Cookie) {
	// The banner and the desk page label theirs.
	desk := r.body(t, "/control/", s)
	wantReported(t, "the desk page's window", desk, "14 operations")
	wantAll(t, "the desk page", desk, "Every count and time on this page is reported by the AI host. The seat shows it and checks none of it.")
	wantReported(t, "the desk page's keys", desk, "The desk reports 1 paired passkey")
	banner := r.body(t, "/cards/", s)
	if !strings.Contains(banner, "14 operations <span class=\"meta\">"+reported+"</span>") {
		t.Error("the banner's count is not labelled")
	}
}

// TestControlCredentialList: the desk page lists the paired credentials, each
// with what the authenticator claims and when it was paired, and a notice for
// each new one; a hostile name is shown as text.
func TestControlCredentialList(t *testing.T) {
	st := openWindowState()
	st.Desks[0].Window = nil
	st.Credentials = append(st.Credentials, ControlCredential{ID: otherDisplayID, Kind: "<b>roaming</b>\x1b[2J", Paired: ctlTime("11:59:00"), New: true})
	r, _, s := controlRig(t, st)
	page := r.body(t, "/control/", s)
	wantAll(t, "the desk page", page, testDisplayID, "platform-passkey", otherDisplayID,
		"The desk reports 2 paired passkeys", "(claimed by the authenticator, not attested)",
		"New passkey, paired since you last looked. If you did not pair it, review it for removal.",
		"&lt;b&gt;roaming&lt;/b&gt;\\u001b[2J")
	if strings.Count(page, "New passkey, paired since you last looked") != 1 {
		t.Error("a credential that is not new has the notice, or the new one has none")
	}
	if strings.Contains(page, "<b>roaming") || strings.Contains(page, "\x1b") {
		t.Error("a credential's kind is not shown as text")
	}
	// A new credential is a notice on every page, with no window open; with
	// none new there is no notice.
	for _, path := range []string{"/cards/", "/control/"} {
		wantAll(t, path, r.body(t, path, s), `id="new-keys-notice"`, "1 passkey was paired since you last looked.")
	}
	if strings.Contains(r.body(t, "/cards/", s), "control-banner") {
		t.Error("a new credential opens the window's banner")
	}
	r2, _, s2 := controlRig(t, openWindowState())
	if strings.Contains(r2.body(t, "/cards/", s2), "new-keys-notice") {
		t.Error("a notice for a credential that is not new")
	}
}

// TestControlDeskWithoutThePort: a daemon without the control port, or a gate
// that does not offer it, shows no desk page, no banner and no link, and its
// acts go back to the page.
func TestControlDeskWithoutThePort(t *testing.T) {
	for name, mod := range map[string]func(*Config){
		"no port":     func(*Config) {},
		"not offered": withControl(&fakeControl{state: openWindowState()}),
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t, mod)
			s := r.login(t)
			if w := r.getWith("/control/", s); w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), problemNotOffered.title) {
				t.Errorf("the desk page: %d", w.Code)
			}
			cards := r.body(t, "/cards/", s)
			// The page says that this machine offers no desk requests, and has
			// nothing else of the desk: no link, no strip, no row.
			text := plain(cards)
			for _, says := range []string{"Desk requests not offered\n", "Desk requests are not offered by this machine.\n"} {
				if strings.Count(text, says) != 1 {
					t.Errorf("the card list does not say once %q", says)
				}
				text = strings.Replace(text, says, "", 1)
			}
			if strings.Contains(cards, "control") || strings.Contains(text, "Desk") {
				t.Error("the card list mentions the desk")
			}
			seeOtherTo(t, "an act", r.postAct(url.Values{"act": {"lock"}, "principal": {"desk:owner"}}, s), "/control/?note=unavailable")
		})
	}
}

// TestControlDeskLinksTheWaitingCard: the desk page links the control cards
// that wait.
func TestControlDeskLinksTheWaitingCard(t *testing.T) {
	r, _, s := controlRig(t, openWindowState())
	if m := regexp.MustCompile(`cards/cc-`).FindString(r.body(t, "/control/", s)); m == "" {
		t.Error("the desk page does not link the waiting card")
	}
}

func TestLastOwnerKeyRemovalPage(t *testing.T) {
	r, f, s := controlRig(t, openWindowState())
	const id = "cc-remove-1"
	const target = otherDisplayID
	f.mu.Lock()
	f.actRes = ControlActResult{Card: id}
	f.cards[id] = ControlCard{ID: id, Kind: "key-remove", RemoveKeyID: target, BindingSHA256: ctlDigest('e'), SeatKeys: 1, Expires: r.clock.Now().Add(time.Minute)}
	f.mu.Unlock()
	form := url.Values{"act": {"key-remove"}, "remove_key_id": {target}, "credential": {target}}
	seeOtherTo(t, "review removal", r.postAct(form, s), "/cards/"+id)
	got := f.askedActs()
	if len(got) != 1 || got[0].Credential != testDisplayID || got[0].RemoveKeyID != target {
		t.Fatalf("acts %+v", got)
	}
	wantAll(t, "removal", r.body(t, "/cards/"+id, s), "Remove an owner passkey", target, "Removing this key requires owner recovery", `id="approve"`)
}

func TestControlActKeyProbation(t *testing.T) {
	r, f, s := controlRig(t, openWindowState())
	f.actErr = ErrKeyProbation
	form := url.Values{"act": {"key-remove"}, "remove_key_id": {otherDisplayID}}
	const path = "/control/?note=key-probation"
	seeOtherTo(t, "probation", r.postAct(form, s), path)
	wantAll(t, "probation", r.body(t, path, s), "A newly added key cannot approve key changes for 24 hours.")
}

func TestControlActRevocationEndsLogins(t *testing.T) {
	r, f, s := controlRig(t, openWindowState())
	second := r.login(t)
	f.actErr = ErrControlStale
	form := url.Values{"act": {"key-remove"}, "remove_key_id": {otherDisplayID}}
	seeOtherTo(t, "unavailable target", r.postAct(form, s), "/control/?note=target-unavailable")
	for _, cookie := range []*http.Cookie{s, second} {
		if _, ok := r.sessionOf(cookie.Value); !ok {
			t.Fatal("target refusal ended a caller session")
		}
	}
	f.actErr = ErrKeyRevoked
	w := r.postAct(url.Values{"act": {"lock"}, "principal": {"desk:owner"}}, s)
	if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "Use another paired key or owner recovery.") {
		t.Errorf("revoked caller: HTTP %d %s", w.Code, w.Body)
	}
	if hasNav(w.Body.String()) || !strings.Contains(w.Body.String(), `<a id="back" href="/cards/">`) {
		t.Errorf("the page after the key's revocation: %s", w.Body)
	}
	for _, cookie := range []*http.Cookie{s, second} {
		if _, ok := r.sessionOf(cookie.Value); ok {
			t.Fatal("revoked caller can still read")
		}
	}
}
