package seatapp

import (
	"bytes"
	"html"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

// panel is one panel of a control card's page, or one group of its facts: its
// id, and its facts in order, each as "name: value" in plain text.
type panel struct {
	id    string
	facts []string
}

var (
	panelRe = regexp.MustCompile(`(?s)<section class="(?:panel|fact-group)[^"]*" id="([a-z-]+)">(.*?)</section>`)
	factRe  = regexp.MustCompile(`(?s)<dt>(.*?)</dt><dd[^>]*>(.*?)</dd>`)
)

// plain is the text of a fragment of a page, a line break as " / ".
func plain(fragment string) string {
	fragment = strings.TrimSuffix(fragment, "<br>")
	fragment = strings.ReplaceAll(fragment, "<br>", " / ")
	return html.UnescapeString(tagRe.ReplaceAllString(fragment, ""))
}

// panelsOf are the panels of a page above its decision, in order. It fails
// the test for a fact that is in no panel.
func panelsOf(t *testing.T, page string) []panel {
	t.Helper()
	page, _, _ = strings.Cut(page, `<section id="decide"`)
	var out []panel
	in := 0
	for _, m := range panelRe.FindAllStringSubmatch(page, -1) {
		p := panel{id: m[1]}
		for _, f := range factRe.FindAllStringSubmatch(m[2], -1) {
			p.facts = append(p.facts, plain(f[1])+": "+plain(f[2]))
		}
		in += strings.Count(m[2], "<dt>")
		if len(p.facts) != strings.Count(m[2], "<dt>") {
			t.Errorf("%s: %d facts read of %d", p.id, len(p.facts), strings.Count(m[2], "<dt>"))
		}
		out = append(out, p)
	}
	if n := strings.Count(page, "<dt>"); n != in {
		t.Errorf("%d facts of %d are in no panel", n-in, n)
	}
	return out
}

// wantPanels fails the test unless the page's panels, and the facts of each,
// are exactly those wanted, in order. A fact is on the page once: in its
// group.
func wantPanels(t *testing.T, what, page string, want []panel) {
	t.Helper()
	got := panelsOf(t, page)
	for i := 0; i < len(got) || i < len(want); i++ {
		switch {
		case i >= len(got):
			t.Errorf("%s: no panel %s", what, want[i].id)
		case i >= len(want):
			t.Errorf("%s: a panel %s that is not listed: %q", what, got[i].id, got[i].facts)
		case got[i].id != want[i].id || !slices.Equal(got[i].facts, want[i].facts):
			t.Errorf("%s, panel %d:\n got %s %q\nwant %s %q", what, i, got[i].id, got[i].facts, want[i].id, want[i].facts)
		}
	}
}

// fullWindowCard is a window card with every row a window card can show.
func fullWindowCard() ControlCard {
	c := windowCard()
	c.Window.Ops = []string{"stop", "start", "send", "interrupt"}
	c.Window.Leads[1].Launch = ""
	return c
}

// fullStartCard is a start card with every row a start card can show.
func fullStartCard() ControlCard {
	c := startCard()
	c.Start.SkillsPinned = true
	c.Start.InstructionSHA256 = strings.Repeat("a", 64)
	c.Start.Skills = []ControlSkillPack{{Name: "sample", SHA256: strings.Repeat("b", 64)}}
	return c
}

const countsFact = "Counts: Operations, connections, sends, keys and times on this card are reported by the AI host. The seat shows them and checks none of them."

// TestControlCardGroups: each fact of a card is on its page once, in its
// group, and the groups are in the agreed order.
func TestControlCardGroups(t *testing.T) {
	r, f, s := controlRig(t, openWindowState())
	desk := "Desk: account ataniq-desk-owner · principal desk:owner"
	conn := desk + " / desk session opened 11:41:55 UTC, 1 control connection (reported by the AI host)"
	home := "Home: tools home · gate 3f9a1c…e2"
	oneKey := "Seat keys: 1 paired credential (reported by the AI host)"
	leads := "Leads: tools / lead @ 9e8d7c… · launch 12·a3f09c / web / lead @ 9e8d7c… · "
	closes := "Closes: after 30 min without an operation that changed a lead, at 19:50:07 UTC at the latest (8 h), or when the ssh session ends"
	held := "Held sends: 2 waiting (release them at the console after this window opens) (reported by the AI host)"
	remove := ControlCard{ID: "cc-remove", Kind: "key-remove", Code: "T4N-2QX", RemoveKeyID: testDisplayID, BindingSHA256: ctlDigest('e'),
		HomeName: "tools home", Gate: windowCard().Gate, SeatKeys: 1, Requested: ctlTime("11:58:07"), Expires: ctlTime("12:03:07")}
	add := keyAddCard()
	for _, tc := range []struct {
		card ControlCard
		want []panel
	}{
		{fullWindowCard(), []panel{
			{"code", []string{"This request ends: 2026-11-22 12:05 UTC, in 5 min"}},
			{"facts-scope", []string{
				leads + "no launch yet",
				"Allows: stop · start (each start needs its own card) · send · interrupt",
				"Messages: The desk may send messages to the leads named above until the window closes. A message approves nothing.",
				"Interrupts: The desk may stop what a lead named above is doing now, until the window closes. The lead keeps running. An interrupt approves nothing.",
			}},
			{"facts-closes", []string{closes}},
			{"facts-now", []string{"Now: no other window open · last window closed 09:58:00 UTC (idle)", held}},
			{"facts-request", []string{conn, home, "Requested: 11:50:07 UTC", oneKey}},
			{"facts-card", []string{"Request: cc-win-0001", "Digest: aaaaaaaaaaaa", countsFact}},
		}},
		{renewCard(), []panel{
			{"code", []string{"This request ends: 2026-11-22 12:05 UTC, in 5 min"}},
			{"facts-scope", []string{leads + "launch 3·77c1e0", "Allows: stop · start (each start needs its own card)"}},
			{"facts-closes", []string{closes}},
			{"facts-now", []string{"Now: another window is open · last window closed 09:58:00 UTC (idle)", held}},
			{"facts-renew", []string{
				"Current window: epoch 3, opened 10:43:00 UTC · 14 operations (reported by the AI host)",
				"Sends that become held: tools / lead @ 9e8d7c…: 2 (reported by the AI host)",
			}},
			{"facts-request", []string{conn, home, "Requested: 11:50:07 UTC", oneKey}},
			{"facts-card", []string{"Request: cc-renew-0001", "Digest: bbbbbbbbbbbb", countsFact}},
		}},
		{fullStartCard(), []panel{
			{"code", []string{"This request ends: 2026-11-22 12:10 UTC, in 10 min"}},
			{"facts-lead", []string{
				"Lead: tools / lead @ 9e8d7c… / the launch after 12·a3f09c (stopped)",
				"Ownership: generation 4 · binding 5e21b7c0…",
				"Definition: revision 7 · sha256 5d1e…a0",
				"Skills: Skill sample: bbbbbbbbbbbb… / Instruction file: aaaaaaaaaaaa…",
				"Profile: 7777…77",
			}},
			{"facts-run", []string{
				"Provider: provider-a · build 2.1.119",
				"Permission mode: acceptEdits (class edit)",
				"Remote control: off",
				"Workspace hooks: off",
				"Hook settings: read-only",
				"Network: egress provider-only rev 2",
				"Sandbox profile: lead-default rev 4",
			}},
			{"facts-work", []string{"Workspace: tools/main", "Budget: provider budget: 62% of the day left"}},
			{"facts-request", []string{conn, home, "Requested: 11:55:00 UTC", oneKey}},
			{"facts-card", []string{"Request: cc-start-0001", "Digest: cccccccccccc", countsFact}},
		}},
		{unlockCard(), []panel{
			{"code", []string{"This request ends: 2026-11-22 12:13 UTC, in 13 min"}},
			{"facts-lock", []string{"Locked: 11:30:00 UTC by the seat", "Held sends: 3 waiting (reported by the AI host)", "Brake: the brake comes back on"}},
			{"facts-request", []string{desk, home, "Requested: 11:58:00 UTC", "Seat keys: 2 paired credentials (reported by the AI host)"}},
			{"facts-card", []string{"Request: cc-unlock-0001", "Digest: dddddddddddd", countsFact}},
		}},
		{remove, []panel{
			{"code", []string{"This request ends: 2026-11-22 12:03 UTC, in 3 min"}},
			{"facts-key", []string{"Passkey to remove: " + testDisplayID,
				"Last owner passkey: Removing this key requires owner recovery. Root cannot pair a replacement."}},
			{"facts-request", []string{home, oneKey}},
			{"facts-card", []string{"Request: cc-remove", "Digest: eeeeeeeeeeee", countsFact}},
		}},
		{add, []panel{
			{"code", []string{"This request ends: 2026-11-22 12:03:07 UTC, in 3 min"}},
			{"facts-key", []string{
				"Fingerprint words: acorn bridge cedar delta ember falcon garden harbor",
				"Principal: seat-owner",
				"Passkey ID: " + testDisplayID,
				"Credential ID SHA-256: " + add.AddKey.CredentialSHA256,
				"Public key SHA-256: " + add.AddKey.KeySHA256,
			}},
			{"facts-claimed", []string{
				`Kind and model: vault-passkey · vault <test>\u202e`,
				"AAGUID: " + add.AddKey.AAGUID,
				"Backup eligible: yes",
				"Backup state: not backed up",
			}},
			{"facts-request", []string{"Home: tools home · gate " + add.Gate, "Requested: 2026-11-22 11:58:07 UTC", "Seat keys: 2 paired credentials (reported by the AI host)"}},
			{"facts-card", []string{"Request: cc-add", "Digest: aaaaaaaaaaaa", countsFact}},
		}},
	} {
		t.Run(tc.card.Kind, func(t *testing.T) {
			f.cards[tc.card.ID] = tc.card
			page := r.body(t, "/cards/"+tc.card.ID, s)
			wantPanels(t, tc.card.Kind, page, tc.want)
			// The code is before the first group of facts, and the buttons
			// after the last.
			code := strings.Index(page, `<p class="code-value mono">`+strings.Replace(tc.card.Code, "-", "-<wbr>", 1)+`</p>`)
			above, _, _ := strings.Cut(page, `<section id="decide"`)
			first, last := strings.Index(above, `<section class="fact-group"`), strings.LastIndex(above, `<section class="fact-group"`)
			last += strings.Index(page[last:], "</section>")
			approve, or, deny := strings.Index(page, `<button id="approve"`), strings.Index(page, `<p id="or" class="or" hidden>or</p>`), strings.Index(page, `<button id="deny"`)
			if code < 0 || first < code || approve < last || or < approve || deny < or {
				t.Errorf("not in order: code %d, facts %d to %d, approve %d, or %d, deny %d", code, first, last, approve, or, deny)
			}
			if h := strings.Index(page, `<h1 class="title">`); h < 0 || h > code {
				t.Error("the heading is not above the code")
			}
		})
	}
}

// TestControlCardTimesApart: the time the request ends and the time the window
// would close are in different panels, each there alone; the request's is the
// time first and then how far off it is.
func TestControlCardTimesApart(t *testing.T) {
	r, f, s := controlRig(t, openWindowState())
	f.cards[ctlWindowID] = fullWindowCard()
	for _, p := range panelsOf(t, r.body(t, "/cards/"+ctlWindowID, s)) {
		all := strings.Join(p.facts, "\n")
		if got := strings.Contains(all, "12:05"); got != (p.id == "code") {
			t.Errorf("%s: the request's end is in it: %t", p.id, got)
		}
		if got := strings.Contains(all, "19:50:07"); got != (p.id == "facts-closes") {
			t.Errorf("%s: the window's end is in it: %t", p.id, got)
		}
	}
}

// TestControlWindowNote: only a window card that allows start says that a
// window starts nothing, between the code and the facts.
func TestControlWindowNote(t *testing.T) {
	const note = "A window starts nothing. Each start needs its own card."
	r, f, s := controlRig(t, openWindowState())
	page := r.body(t, "/cards/"+ctlWindowID, s)
	i := strings.Index(page, note)
	if strings.Count(page, note) != 1 || i < strings.Index(page, `id="code"`) || i > strings.Index(page, `class="fact-group"`) {
		t.Errorf("the note is not once between the code and the facts: %d", i)
	}
	for _, ops := range [][]string{{"stop"}, {"send"}, {"stop", "Start"}, {"starts"}} {
		c := windowCard()
		c.Window.Ops = ops
		f.cards[c.ID] = c
		if strings.Contains(r.body(t, "/cards/"+c.ID, s), note) {
			t.Errorf("ops %q: the note is on a card that allows no start", ops)
		}
	}
	for _, id := range []string{ctlRenewID, ctlStartID, ctlUnlockID} {
		if strings.Contains(r.body(t, "/cards/"+id, s), note) {
			t.Errorf("%s has the window card's note", id)
		}
	}
}

// TestControlCardAsks: the heading, the two buttons and the confirmation say
// what each kind of card asks for, and the confirmation names it again with
// its target, its code, its card and its digest.
func TestControlCardAsks(t *testing.T) {
	r, f, s := controlRig(t, openWindowState())
	add := keyAddCard()
	remove := ControlCard{ID: "cc-remove", Kind: "key-remove", Code: "T4N-2QX", RemoveKeyID: otherDisplayID, BindingSHA256: ctlDigest('e'),
		HomeName: "tools home", SeatKeys: 2, Expires: ctlTime("12:03:07")}
	f.cards[add.ID], f.cards[remove.ID] = add, remove
	desk := "Desk: desk:owner"
	leads := "Leads: tools / lead @ 9e8d7c… / web / lead @ 9e8d7c…"
	for _, tc := range []struct {
		id, kind, heading, what, sub string
		target                       []string
	}{
		{ctlWindowID, "window", "Open a control window", "window", "Desk desk:owner on tools home", []string{desk, leads}},
		{ctlRenewID, "renew", "Renew the control window", "renewal", "Desk desk:owner on tools home", []string{desk, leads}},
		{ctlStartID, "start", "Start tools / lead once", "start", "Desk desk:owner, under the window opened 10:43:00 UTC (epoch 3)", []string{desk, "Lead: tools / lead @ 9e8d7c…"}},
		{ctlUnlockID, "unlock", "Unlock a desk", "unlock", "Desk desk:owner on tools home", []string{desk}},
		{add.ID, "key-add", "Add an owner passkey", "key addition", "On tools home", []string{"New passkey: " + testDisplayID}},
		{remove.ID, "key-remove", "Remove an owner passkey", "key removal", "On tools home", []string{"Passkey to remove: " + otherDisplayID}},
	} {
		page := r.body(t, "/cards/"+tc.id, s)
		// A card that only allows a desk operation is approved by a hold or a tap; one
		// that changes the passkeys by a tap and the confirmation.
		approve := `<button id="approve" type="button" data-offer="open" hidden disabled>Approve ` + tc.what + `</button>`
		if tc.id != add.ID && tc.id != remove.ID {
			approve = `<button id="approve" type="button" class="hold" data-hold="idle" data-offer="open" hidden disabled>` +
				`<progress id="hold-fill" max="1" value="0" aria-hidden="true"></progress><span class="hold-idle">Hold to approve ` + tc.what + ` <small>or tap for two steps</small></span>`
		}
		// The kind above the heading, and the quiet line right below it.
		wantAll(t, tc.id, page, "<p class=\"kicker\">Desk control · "+tc.kind+"</p>\n<h1 class=\"title\">"+tc.heading+"</h1>\n<p class=\"sub\">"+tc.sub+"</p>\n",
			approve,
			`<button id="deny" type="button" class="deny" data-offer="open" hidden>Deny `+tc.what+`</button>`,
			`data-what="`+tc.what+`"`)
		_, box, _ := strings.Cut(page, `<div id="confirm" hidden>`)
		box, _, _ = strings.Cut(box, "</div>")
		var got []string
		for _, m := range factRe.FindAllStringSubmatch(box, -1) {
			got = append(got, plain(m[1])+": "+plain(m[2]))
		}
		c := f.cards[tc.id]
		if want := slices.Concat([]string{"What: " + tc.heading}, tc.target, []string{"Code: " + c.Code, "Card: " + c.ID, "Digest: " + c.BindingSHA256[:12]}); !slices.Equal(got, want) {
			t.Errorf("%s: the confirmation holds %q, want %q", tc.id, got, want)
		}
	}
	// With one of the two offered there is no word between them.
	r.daemon.offer = Offer{ApproveWhy: "of a reason", Deny: true}
	page := r.body(t, "/cards/"+ctlWindowID, s)
	wantAll(t, "deny alone", page, "Approve is not offered: of a reason.", `id="deny"`)
	if strings.Contains(page, `id="or"`) || strings.Contains(page, `id="approve"`) {
		t.Error("a choice of one is drawn as a choice of two")
	}
}

// TestControlStartLoudRules: a launch rule the card does not hold has a mark
// and words beside its colour, in its own row; the others stay quiet.
func TestControlStartLoudRules(t *testing.T) {
	for name, tc := range map[string]struct {
		change func(*ControlStartCard)
		row    string
	}{
		"remote control":  {func(s *ControlStartCard) { s.RemoteControlOff = false }, "Remote control: ! remote control ON"},
		"workspace hooks": {func(s *ControlStartCard) { s.WorkspaceHooksOff = false }, "Workspace hooks: ! workspace hooks ON"},
		"hook settings":   {func(s *ControlStartCard) { s.HookSettingsReadOnly = false }, "Hook settings: ! hook settings WRITABLE"},
	} {
		r, f, s := controlRig(t, openWindowState())
		c := startCard()
		tc.change(c.Start)
		f.cards[c.ID] = c
		page := r.body(t, "/cards/"+c.ID, s)
		if n := strings.Count(page, `<strong class="loud"><span class="mark" aria-hidden="true">!</span> `); n != 1 {
			t.Errorf("%s: %d marked values, want 1", name, n)
		}
		found := false
		for _, p := range panelsOf(t, page) {
			found = found || p.id == "facts-run" && slices.Contains(p.facts, tc.row)
		}
		if !found {
			t.Errorf("%s: no row %q", name, tc.row)
		}
	}
}

// TestControlCardEnded: a card that ended says first what ended and when, and
// that nothing can be decided here. It says that nothing was approved only in
// the two states that prove it.
func TestControlCardEnded(t *testing.T) {
	const (
		nothing = "Nothing was approved."
		never   = "Nothing can be decided here any more."
		unsaid  = "The card does not say when. The request was good until 2026-11-22 12:05 UTC at the latest."
	)
	for _, tc := range []struct {
		state, class, heading, when, end string
		proven                           bool
	}{
		{"expired", " expired", "This request expired", "State: expired. It ended 2026-11-22 12:05 UTC, unused.", never, true},
		{"denied", "", "This request was denied", "State: denied. " + unsaid, never, true},
		{"approved", " approved", "This request was approved", "State: approved. " + unsaid, never, false},
		{"withdrawn", "", "This request was withdrawn", "State: withdrawn. " + unsaid, never, false},
		{"void", "", "This request was voided", "State: void. " + unsaid, never, false},
		{"uncertain", " unsure", "The outcome of this request is uncertain", "State: uncertain. " + unsaid, never, false},
		{"deciding", " unsure", "This request is being decided", "State: deciding. Its outcome is not known yet.", "Nothing can be decided here now.", false},
		{"another-word", "", "This request ended", "State: another-word. " + unsaid, never, false},
		{"", "", "This request ended", unsaid, never, false},
	} {
		t.Run("state "+tc.state, func(t *testing.T) {
			r, f, s := controlRig(t, openWindowState())
			c := windowCard()
			c.State, c.Ended = tc.state, true
			f.cards[c.ID] = c
			page := r.body(t, "/cards/"+c.ID, s)
			_, top, ok := strings.Cut(page, `<section class="panel ended`+tc.class+`" id="ended">`)
			if !ok || strings.Index(page, `id="ended"`) > strings.Index(page, `id="code"`) {
				t.Fatal("the page does not say at the top that the card ended")
			}
			top, _, _ = strings.Cut(top, "</section>")
			wantAll(t, "the top", top, "<h2>"+tc.heading+"</h2>", "<p>"+tc.when+"</p>", tc.end)
			if got := strings.Contains(page, nothing); got != tc.proven {
				t.Errorf("says that nothing was approved: %t, want %t", got, tc.proven)
			}
			if strings.Contains(page, `id="decide"`) || strings.Contains(page, "decide.js") {
				t.Error("an ended card has the form")
			}
			end := "<dt>This request ends</dt><dd>2026-11-22 12:05 UTC, ended</dd>"
			switch tc.state {
			case "expired":
				end = "<dt>This request expired</dt><dd>2026-11-22 12:05 UTC</dd>"
			case "deciding":
				end = "<dt>This request ends</dt><dd>2026-11-22 12:05 UTC</dd>"
			}
			wantAll(t, "the code panel", page, end)
			wantCodeAlone(t, page, c.Code)
		})
	}

	// A card read as pending, past its time: the host did not say what became
	// of it, so the page claims nothing of an approval.
	t.Run("past its time", func(t *testing.T) {
		r, f, s := controlRig(t, openWindowState())
		c := windowCard()
		c.Expires = r.clock.Now().Add(-time.Minute)
		f.cards[c.ID] = c
		r.daemon.offer = Offer{ApproveWhy: "the card's time ran out", DenyWhy: "the card's time ran out"}
		page := r.body(t, "/cards/"+c.ID, s)
		wantAll(t, "the page", page, `<section class="panel ended expired" id="ended">`, "<dt>This request expired</dt><dd>"+when(c.Expires)+",", "<h2>This request expired</h2>", "It ended "+when(c.Expires)+". "+never,
			"This card cannot be decided now: the card&#39;s time ran out.")
		if strings.Contains(page, nothing) || strings.Contains(page, `id="decide"`) {
			t.Error("the page claims what the record does not prove, or has the form")
		}
		wantCodeAlone(t, page, c.Code)
	})

	// While a decision of this session is unsettled, the page does not say
	// that nothing was approved, whatever an older read shows.
	t.Run("unsettled", func(t *testing.T) {
		c := windowCard()
		c.State, c.Ended = "expired", true
		var buf bytes.Buffer
		if err := pages["controlcard"].Execute(&buf, controlCardData{Title: "x", Now: ctlTime("12:10:00"), Card: c, Whole: true, Unsettled: true}); err != nil {
			t.Fatal(err)
		}
		if page := buf.String(); strings.Contains(page, nothing) || !strings.Contains(page, "The decision was sent. Its outcome is still unknown.") {
			t.Error("an unsettled decision is told as nothing approved, or not told")
		}
	})

	// No instruction for a decision is on an ended key card either.
	t.Run("key cards", func(t *testing.T) {
		r, f, s := controlRig(t, openWindowState())
		remove := ControlCard{ID: "cc-remove", Kind: "key-remove", Code: "T4N-2QX", RemoveKeyID: otherDisplayID, BindingSHA256: ctlDigest('e'),
			HomeName: "tools home", SeatKeys: 2, Expires: ctlTime("12:03:07")}
		for _, c := range []ControlCard{keyAddCard(), remove} {
			f.cards[c.ID] = c
			if n := strings.Count(codePanel(t, r.body(t, "/cards/"+c.ID, s)), "<p>"); n != 1 {
				t.Errorf("%s pending: %d instructions with the code, want 1", c.Kind, n)
			}
			c.State, c.Ended = "denied", true
			f.cards[c.ID] = c
			wantCodeAlone(t, r.body(t, "/cards/"+c.ID, s), c.Code)
		}
	})

	// A pending card has no such panel.
	r, _, s := controlRig(t, openWindowState())
	if strings.Contains(r.body(t, "/cards/"+ctlWindowID, s), `id="ended"`) {
		t.Error("a pending card is told as ended")
	}
}

// codePanel is the panel of a page that shows the code.
func codePanel(t *testing.T, page string) string {
	t.Helper()
	_, code, ok := strings.Cut(page, `<section class="panel code-panel" id="code">`)
	if !ok {
		t.Fatal("the page has no panel of the code")
	}
	code, _, _ = strings.Cut(code, "</section>")
	return code
}

// wantCodeAlone fails the test unless the page shows the code without an
// instruction to compare it: there is nothing to approve any more.
func wantCodeAlone(t *testing.T, page, code string) {
	t.Helper()
	p := codePanel(t, page)
	if !strings.Contains(plain(p), code) {
		t.Errorf("the code %s is not on the ended card", code)
	}
	for _, bad := range []string{"<p>", "approve only if", "compare it with", "check the passkey"} {
		if strings.Contains(p, bad) {
			t.Errorf("the code of an ended card has an instruction: %q", bad)
		}
	}
}

// TestCodeParts: only a short code with one hyphen inside has a place where a
// line may break, after the hyphen, and no part is lost.
func TestCodeParts(t *testing.T) {
	for code, want := range map[string][]string{
		"K7Q-4MZ": {"K7Q-", "4MZ"}, "K7Q4MZ": {"K7Q4MZ"}, "": {""}, "-K7Q": {"-K7Q"}, "K7Q-": {"K7Q-", ""},
		"a-b-c": {"a-b-c"}, "0123456789-abcdef": {"0123456789-abcdef"},
	} {
		if got := codeParts(code); !slices.Equal(got, want) {
			t.Errorf("%q: %q, want %q", code, got, want)
		}
	}
}
