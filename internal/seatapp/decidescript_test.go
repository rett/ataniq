package seatapp

import (
	"fmt"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"
)

// TestSeatDecideScriptKeepsEveryOfferOffWhileStale: while the document is
// marked stale, no path of decide.js turns an offer control (the controls the
// page marks with data-offer) on: back() does not enable the confirm button
// when the page went stale at the confirm step, and refresh() keeps it off as
// it does Approve and Deny. The repository has no JavaScript engine, so this
// reads the text: every assignment to the disabled property of an offer
// control is true or follows stale().
func TestSeatDecideScriptKeepsEveryOfferOffWhileStale(t *testing.T) {
	r := newRig(t)
	dec := r.do("GET", "/static/decide.js", nil, nil).Body.String()
	assigned := 0
	for _, m := range regexp.MustCompile(`(\w+)\.disabled = ([^;]+);`).FindAllStringSubmatch(dec, -1) {
		ctl, val := m[1], m[2]
		switch ctl {
		case "cancelBtn":
			// Cancel is no offer: it carries no data-offer (checked below).
		case "approveBtn", "denyBtn", "goBtn":
			assigned++
			if val != "true" && !strings.Contains(val, "stale()") {
				t.Errorf("decide.js sets %s.disabled = %s, which may turn an offer on while stale", ctl, val)
			}
		default:
			t.Errorf("decide.js sets disabled on %s: this test names the controls it knows", ctl)
		}
	}
	if assigned < 4 {
		t.Errorf("decide.js assigns disabled of an offer %d times: this test needs to follow", assigned)
	}
	if !strings.Contains(dec, "goBtn.disabled = stale();") {
		t.Error("back() does not take the confirm button's state from stale()")
	}
	if !strings.Contains(dec, "if (stale()) { goBtn.disabled = true; }") {
		t.Error("refresh() does not keep the confirm button off on a stale page")
	}
	// Cancel carries no data-offer, so the live script never turns it off.
	r.daemon.card = sampleCard()
	page := r.getWith("/cards/"+testCardID, r.login(t)).Body.String()
	cancel := regexp.MustCompile(`<button id="confirm-cancel"[^>]*>`).FindString(page)
	if cancel == "" || strings.Contains(cancel, "data-offer") {
		t.Errorf("the cancel button is missing, or carries data-offer: %q", cancel)
	}
}

// TestSeatDecideScriptFocusesTheHeading: once the challenge is there the
// script moves the focus to the heading of the confirmation. The one other focus
// call it makes is that of Cancel, which gives the focus back to the button that
// opened the confirmation, once that is shown again: the button that decides, the
// confirm button, is never focused by script. The heading can take the focus on
// both pages that load the script, and no element of either asks for it by itself.
func TestSeatDecideScriptFocusesTheHeading(t *testing.T) {
	r := newRig(t)
	dec := r.do("GET", "/static/decide.js", nil, nil).Body.String()
	calls := regexp.MustCompile(`([\w.]+)\.focus\(`).FindAllStringSubmatch(dec, -1)
	if len(calls) != 2 || calls[0][1] != "confirmAction" || calls[1][1] != "tapped" || strings.Count(dec, "focus(") != 2 {
		t.Errorf("decide.js moves the focus to %q, want the confirmation's heading, and the button tapped", calls)
	}
	const cancel = `
  cancelBtn.addEventListener("click", function () {
    if (!pending || busy) { return; }
    var tapped = pending.action !== "deny" ? approveBtn : denyBtn;
    back(SAY.cancelled);
    tapped.focus();`
	if !strings.Contains(dec, cancel) || strings.Count(dec, "tapped") != 3 {
		t.Error("Cancel does not give the focus back to the button that opened the confirmation, after the form is shown again")
	}
	ask := funcBody(t, dec, "ask")
	shown, focused := strings.Index(ask, "confirmEl.hidden = false;"), strings.Index(ask, "confirmAction.focus();")
	if shown < 0 || focused < shown {
		t.Error("ask() does not focus the heading after it shows the confirmation")
	}
	// Nor does the confirm button take a click right after it appears.
	wantAll(t, "decide.js", dec, "var SETTLE_MS = 700;", "confirmEl.hidden = false;\n    shown = performance.now();",
		"if (busy || stale() || !pending || performance.now() - shown < SETTLE_MS) { return; }")
	for name, page := range decidePages(t) {
		if n := strings.Count(page, ` id="confirm-action" class="confirm-action" tabindex="-1"></h3>`); n != 1 {
			t.Errorf("%s: %d confirmation headings that can take the focus, want 1", name, n)
		}
		if strings.Contains(page, "autofocus") {
			t.Errorf("%s: an element takes the focus by itself", name)
		}
	}
}

// TestSeatDecideScriptKeepsTheDenyLook: Deny is the one outlined button of
// the page, and the confirm button takes its class for a deny and loses it for
// an approve, before the confirmation is shown. The one other class the script
// sets is that of the status line, once this page's part has ended.
func TestSeatDecideScriptKeepsTheDenyLook(t *testing.T) {
	r := newRig(t)
	dec := r.do("GET", "/static/decide.js", nil, nil).Body.String()
	const toggle = `goBtn.classList.toggle("deny", action === "deny");`
	ask := funcBody(t, dec, "ask")
	if i := strings.Index(ask, toggle); i < 0 || i > strings.Index(ask, "confirmEl.hidden = false;") {
		t.Error("ask() does not give the confirm button the look of the action before it is shown")
	}
	if n := strings.Count(dec, "classList") + strings.Count(dec, "className"); n != 2 ||
		!strings.Contains(funcBody(t, dec, "onlyLook"), `statusEl.classList.add("answer");`) {
		t.Errorf("decide.js touches a class %d times, want the confirm button's and the answer's", n)
	}
	for name, page := range decidePages(t) {
		deny := regexp.MustCompile(`<button id="deny"[^>]*>`).FindString(page)
		if !strings.Contains(deny, `class="deny"`) || strings.Count(page, `class="deny"`) != 1 {
			t.Errorf("%s: Deny %q is not the one button with its class", name, deny)
		}
		if cancel := regexp.MustCompile(`<button id="confirm-cancel"[^>]*>`).FindString(page); !strings.Contains(cancel, `class="quiet"`) {
			t.Errorf("%s: Cancel is not plain: %q", name, cancel)
		}
	}
	css := r.do("GET", "/static/app.css", nil, nil).Body.String()
	for _, want := range []string{"background: transparent;", "color: var(--stop);", "border-color: var(--stop);"} {
		if !strings.Contains(ruleOf(t, css, "button.deny {"), want) {
			t.Errorf("the rule of Deny lacks %q", want)
		}
	}
}

// TestSeatDecideScriptNamesTheAction: the confirmation's heading names the
// action and what the page asks for, which is a word of the page's own markup
// and "card" on a page that names nothing; and the word between the two
// buttons is shown and hidden with them.
func TestSeatDecideScriptNamesTheAction(t *testing.T) {
	r := newRig(t)
	dec := r.do("GET", "/static/decide.js", nil, nil).Body.String()
	for _, want := range []string{
		`var what = root.dataset.what || "card";`,
		`approve: ["Approve this " + what + "?", "Approve with your passkey", "You are approving"],`,
		`deny: ["Deny this " + what + "?", "Deny with your passkey", "You are denying"]`,
		`if (confirmDoing) { confirmDoing.textContent = ACTIONS[action][2]; }`,
		`[approveBtn, orEl, denyBtn, reasonEl, reasonLabel, signoffs].forEach(function (el) { if (el) { el.hidden = !on; } });`,
	} {
		if !strings.Contains(dec, want) {
			t.Errorf("decide.js lacks %q", want)
		}
	}
	for id, what := range map[string]string{testCardID: "", ctlWindowID: "window", ctlRenewID: "renewal", ctlStartID: "start",
		ctlUnlockID: "unlock", "cc-add": "key addition"} {
		page := decidePages(t)[id]
		if what == "" {
			if strings.Contains(page, "data-what") {
				t.Errorf("%s names what it asks for: the script's own word is for it", id)
			}
			continue
		}
		if !strings.Contains(page, `data-what="`+what+`"`) {
			t.Errorf("%s does not name %q for the confirmation", id, what)
		}
	}
}

// TestSeatDecideScriptPointsNowhere: the script's status line stands under the
// buttons and the confirmation, so none of its words says that they are below.
func TestSeatDecideScriptPointsNowhere(t *testing.T) {
	dec := newRig(t).do("GET", "/static/decide.js", nil, nil).Body.String()
	for _, want := range []string{
		`ready: "Approve or deny. Nothing is sent until you confirm with your passkey.",`,
		`check: "Check the card, then confirm with your passkey.",`,
	} {
		if !strings.Contains(dec, want) {
			t.Errorf("decide.js lacks %q", want)
		}
	}
	if s := regexp.MustCompile(`"[^"\n]*\bbelow\b[^"\n]*"`).FindString(dec); s != "" {
		t.Errorf("decide.js says that something is below its status line: %s", s)
	}
	for name, page := range decidePages(t) {
		if strings.Index(page, `id="decide-status"`) < strings.Index(page, `id="confirm-cancel"`) {
			t.Errorf("%s: the status line is not under the confirmation: its words may need to follow", name)
		}
	}
}

// TestSeatApproveHoldPages: Approve is one press and hold, or a tap and the
// confirmation, on the cards that only allow a desk operation (a window, its
// renewal, a start and an unlock), and its own words say both. A card that adds or removes a passkey, one of a kind the app does
// not know, and a project card keep their two steps; and Deny keeps them on
// every page. What is approved and its code stand right above the button.
func TestSeatApproveHoldPages(t *testing.T) {
	pages := decidePages(t)
	r, f, s := controlRig(t, openWindowState())
	for id, change := range map[string]func(*ControlCard){
		"cc-remove": func(c *ControlCard) { c.Kind, c.RemoveKeyID = "key-remove", otherDisplayID },
		"cc-mixed":  func(c *ControlCard) { c.RemoveKeyID = otherDisplayID },
		"cc-new":    func(c *ControlCard) { c.Kind = "another" },
	} {
		c := windowCard()
		c.ID = id
		change(&c)
		f.cards[id] = c
		pages[id] = r.body(t, "/cards/"+id, s)
	}
	holds := map[string]string{ctlWindowID: "window", ctlRenewID: "renewal", ctlStartID: "start", ctlUnlockID: "unlock"}
	codes := map[string]string{ctlWindowID: "K7Q-4MZ", ctlRenewID: "R5T-8WD", ctlStartID: "R2D-9XK", ctlUnlockID: "M3P-6HJ"}
	for id, page := range pages {
		if strings.Count(page, `<button id="deny" type="button" class="deny" data-offer="open" hidden>Deny`) != 1 {
			t.Errorf("%s: Deny is not the plain button of two steps", id)
		}
		what, hold := holds[id]
		if !hold {
			for _, bad := range []string{"data-hold", "hold-facts", "hold-note", "hold the button", "Hold to approve", "Or tap it", "two steps"} {
				if strings.Contains(page, bad) {
					t.Errorf("%s: a card of two steps holds %q", id, bad)
				}
			}
			if !strings.Contains(page, `<button id="approve" type="button" data-offer="open" hidden disabled>Approve`) {
				t.Errorf("%s: Approve is not the plain button of two steps", id)
			}
			continue
		}
		wantAll(t, id, page, `<span class="hold-idle">Hold to approve `+what+` <small>or tap for two steps</small></span><span class="hold-wait">Keep holding</span><span class="hold-ready">Release to approve</span></button>`,
			"To approve, hold the button until it says Release to approve, then let go. Slide off it to stop. Or tap it, and confirm in a second step.</p>",
			"</dl>\n</section>\n<button id=\"approve\"", `<p id="hold-say" class="unseen" role="status"></p>`, `<p id="hold-note" role="status"></p>`)
		_, facts, _ := strings.Cut(page, `<section class="fact-group" id="hold-facts" hidden>`)
		facts, _, _ = strings.Cut(facts, "</section>")
		rows := factRe.FindAllStringSubmatch(facts, -1)
		if len(rows) < 3 || plain(rows[0][1]) != "What" || plain(rows[1][1]) != "Desk" || plain(rows[len(rows)-1][2]) != codes[id] {
			t.Errorf("%s: above the button stands %q, want what is asked, the desk and the code", id, plain(facts))
		}
	}
	// Approve withheld: there is nothing to hold.
	r.daemon.offer = Offer{ApproveWhy: "of a reason", Deny: true}
	if page := r.body(t, "/cards/"+ctlWindowID, s); strings.Contains(page, "hold-facts") || strings.Contains(page, "hold the button") {
		t.Error("a card whose Approve is withheld says to hold a button")
	}
}

// TestSeatApproveHoldSendsNothing: every way out of a hold but its release goes
// through drop, which forgets the press with its challenge and neither asks the
// passkey nor sends anything, with words that say that nothing was sent. The
// tests package runs the script through each of them, where node is installed.
func TestSeatApproveHoldSendsNothing(t *testing.T) {
	js := newRig(t).do("GET", "/static/decide.js", nil, nil).Body.String()
	for _, name := range []string{"letGo", "drop", "show", "question", "press"} {
		for _, bad := range []string{"confirm(", "decide(", "release(", "credentials", "/api/decide"} {
			if strings.Contains(strings.Replace(funcBody(t, js, name), "function "+name+"(", "", 1), bad) {
				t.Errorf("%s() holds %q", name, bad)
			}
		}
	}
	if !strings.Contains(funcBody(t, js, "letGo"), "hold = null;") || !strings.Contains(funcBody(t, js, "drop"), "letGo();") {
		t.Error("a dropped press is not forgotten")
	}
	for _, m := range regexp.MustCompile(`hold_(\w+): "([^"]+)"`).FindAllStringSubmatch(js, -1) {
		switch m[1] {
		case "ready", "wait", "release":
		default:
			if !strings.Contains(m[2], "Nothing was sent.") {
				t.Errorf("the words of %s do not say that nothing was sent: %q", m[1], m[2])
			}
		}
	}
	wantAll(t, "decide.js", js,
		`document.addEventListener("pointercancel",`, `document.addEventListener("pointermove",`, `document.addEventListener("scroll",`,
		`document.addEventListener("visibilitychange",`, `window.addEventListener("blur", away);`, `window.addEventListener("pagehide", away);`,
		`document.addEventListener("pointerdown", second, true);`,
		`document.addEventListener("keydown", function (e) { if (hold && !(e.repeat && e.key === hold.key)) { second(e); } }, true);`)
	wantAll(t, "second()", funcBody(t, js, "second"), "if (!hold) { return; }", "stopper = e;", "drop(SAY.hold_second);")
	if n := strings.Count(js, "e !== stopper"); n != 2 || !strings.Contains(js, "e.button !== 0 || e === stopper) { return; }") {
		t.Error("a finger or key that ended a hold can begin a press")
	}
}

// TestSeatApproveTapOpensTheTwoSteps: a press as short as a tap opens the
// confirmation through the path of every other tap, and so with a challenge of its
// own, and does not come near the passkey. Nothing opens it while a request, a
// hold or a confirmation goes on.
func TestSeatApproveTapOpensTheTwoSteps(t *testing.T) {
	js := newRig(t).do("GET", "/static/decide.js", nil, nil).Body.String()
	release := funcBody(t, js, "release")
	const tap = `if (performance.now() - p.since < TAP_MS) { letGo(); start("approve"); return; }`
	why, taps, early := strings.Index(release, "if (why) { drop(why); return; }"), strings.Index(release, tap), strings.Index(release, "if (!p.ready) { drop(SAY.hold_early); return; }")
	if why < 0 || taps < why || early < taps || strings.Count(release, "start(") != 1 {
		t.Error("release() does not open the two steps for a tap that was not dropped, and for nothing else")
	}
	for _, name := range []string{"start", "press"} {
		wantAll(t, name+"()", funcBody(t, js, name), "if (busy || hold || pending || stale()) { return; }")
	}
	for _, bad := range []string{"confirm(", "decide(", "credentials", "/api/decide"} {
		if strings.Contains(funcBody(t, js, "start"), bad) {
			t.Errorf("start() holds %q", bad)
		}
	}
}

// TestSeatApproveHoldAsksInTheRelease: the passkey is asked within the event
// that ends the hold. From release() to the one call for the assertion nothing
// is awaited and nothing is put off, and only the press's own challenge is
// taken, once the button said that it may be released. The frames of the hold
// are the one thing the script repeats by itself. They draw, and ask for the
// press's challenge once, when it has lasted longer than a tap; they never ask
// the passkey and never send (TestSeatApproveHoldSendsNothing).
func TestSeatApproveHoldAsksInTheRelease(t *testing.T) {
	js := newRig(t).do("GET", "/static/decide.js", nil, nil).Body.String()
	release, decide := funcBody(t, js, "release"), funcBody(t, js, "decide")
	confirm, _, _ := strings.Cut(funcBody(t, js, "confirm"), "cred = await navigator.credentials.get(")
	for name, body := range map[string]string{"release": release, "decide": decide, "confirm": strings.Replace(confirm, "async function", "", 1)} {
		for _, bad := range []string{"await", "async", ".then(", "requestAnimationFrame", "queueMicrotask", "post(", "inTurn("} {
			if strings.Contains(body, bad) {
				t.Errorf("%s() holds %q before the passkey is asked", name, bad)
			}
		}
	}
	ready, taken := strings.Index(release, "if (!p.ready) {"), strings.Index(release, "decide(p.got, true);")
	if ready < 0 || taken < ready || strings.Count(js, "decide(p.got") != 1 || strings.Count(js, "p.ready = true;") != 1 ||
		!strings.Contains(js, "if (!p.ready && p.got && held >= HOLD_MS) {") {
		t.Error("a hold goes on that did not say it may be released")
	}
	if n := strings.Count(js, "release();"); n != 2 {
		t.Errorf("%d places release a hold, want the pointer's and the key's", n)
	}
	if n := strings.Count(js, "requestAnimationFrame("); n != 2 || strings.Count(js, "frame = requestAnimationFrame(show);") != n {
		t.Errorf("%d calls for a frame, want two, each for show", n)
	}
	const asks = "if (!p.asked && held >= TAP_MS) { question(p); }"
	if strings.Count(js, "question(p)") != 2 || !strings.Contains(funcBody(t, js, "show"), asks) ||
		!strings.Contains(funcBody(t, js, "question"), "p.asked = true;") || strings.Count(js, ".asked = ") != 2 ||
		!strings.Contains(funcBody(t, js, "press"), "p.asked = false;") {
		t.Error("the frames do not ask for the challenge once for each press, after a tap's length")
	}
	for _, name := range []string{"press", "show"} {
		for _, bad := range []string{"inTurn(", "challenge(", "post(", "ask(", "start("} {
			if strings.Contains(funcBody(t, js, name), bad) {
				t.Errorf("%s() holds %q: the challenge is asked in question() alone", name, bad)
			}
		}
	}
	wantAll(t, "decide.js", js, "var HOLD_MS = 800;", "var TAP_MS = 300;", "var READY_MS = 10000;")
	// The one place that says why a press can no longer approve is asked in every
	// frame, and first of all at the release.
	const why = "var why = ended(p);\n    if (why) { drop(why); return; }"
	if i := strings.Index(release, why); i < 0 || i > ready || !strings.Contains(funcBody(t, js, "show"), why) {
		t.Error("a press that ended is not dropped in a frame or at the release")
	}
	wantAll(t, "ended()", funcBody(t, js, "ended"), "if (stale()) { return SAY.hold_stale; }", "if (!over(p)) { return SAY.hold_off; }",
		"if (p.got && Date.now() >= p.got.deadline) { return SAY.hold_late; }",
		"if (p.ready && performance.now() - p.readySince >= READY_MS) { return SAY.hold_long; }")
}

// TestSeatApproveHoldFallsBack: a passkey call that a hold began and that is
// refused before the owner can have answered opens the two-step confirmation,
// through the path of a tap and so with a challenge of its own. A later refusal is
// a cancel, whose words name the tap as the other way, and any refusal of the
// confirmation's button is a cancel. It does not open on a stale card.
func TestSeatApproveHoldFallsBack(t *testing.T) {
	js := newRig(t).do("GET", "/static/decide.js", nil, nil).Body.String()
	wantAll(t, "decide.js", js, "var UNASKED_MS = 700;", "decide(p.got, true);", "decide(p, false);")
	wantAll(t, "confirm()", funcBody(t, js, "confirm"),
		`if (held && e && e.name === "NotAllowedError" && performance.now() - began < UNASKED_MS) { unasked(); return; }`,
		"back(held ? SAY.hold_cancelled : SAY.cancelled); // NotAllowedError",
		"if (!cred || !cred.response) { back(held ? SAY.hold_cancelled : SAY.cancelled); return; }")
	body := funcBody(t, js, "unasked")
	wantAll(t, "unasked()", body, "if (stale()) { back(SAY.hold_stale); return; }", "back(SAY.unasked);", `start("approve", SAY.unasked);`)
	if strings.Index(body, "back(SAY.unasked);") > strings.Index(body, "start(") {
		t.Error("the confirmation is asked for before the card is as it was, without the sent mark")
	}
	wantAll(t, "ask()", funcBody(t, js, "ask"), `if (unusual && stale()) { throw { code: "stale", say: SAY.hold_stale }; }`)
}

// TestSeatApproveHoldWords: on a page with a button to hold, the script has words
// of its own for each refusal of the seat whose words speak of a tap, and they do
// not. The refusals are read from decide.go, so a new one is not forgotten.
func TestSeatApproveHoldWords(t *testing.T) {
	js := newRig(t).do("GET", "/static/decide.js", nil, nil).Body.String()
	_, try, _ := strings.Cut(js, "  var TRY = {\n")
	try, _, ok := strings.Cut(try, "\n  };")
	if !ok {
		t.Fatal("decide.js has no words of its own")
	}
	src, err := os.ReadFile("decide.go")
	if err != nil {
		t.Fatal(err)
	}
	says := map[string]string{}
	for _, m := range regexp.MustCompile(`(?m)^\t(say\w+)\s+= "([^"]+)"$`).FindAllStringSubmatch(string(src), -1) {
		says[m[1]] = m[2]
	}
	speaksOfTap := regexp.MustCompile(`(?i)\btaps?\b`)
	own := map[string]string{}
	for _, m := range regexp.MustCompile(`(?m)^    (\w+): "([^"]+)",?$`).FindAllStringSubmatch(try, -1) {
		own[m[1]] = m[2]
		if speaksOfTap.MatchString(m[2]) {
			t.Errorf("the page's own words of %s speak of a tap: %q", m[1], m[2])
		}
	}
	found := 0
	for _, m := range regexp.MustCompile(`= decideError\{http\.\w+, "(\w+)", (say\w+)\}`).FindAllStringSubmatch(string(src), -1) {
		if says[m[2]] == "" {
			t.Errorf("%s has no words in decide.go that this test reads", m[1])
		}
		if !speaksOfTap.MatchString(says[m[2]]) {
			continue
		}
		found++
		if own[m[1]] == "" {
			t.Errorf("%s says %q on a page with a button to hold", m[1], says[m[2]])
		}
	}
	if found != len(own) || found == 0 {
		t.Errorf("%d refusals speak of a tap, and the page has %d words of its own", found, len(own))
	}
	wantAll(t, "decide.js", js, `function words(e) { return (holds && TRY[e.code]) || e.say || ""; }`,
		"SAY.unreachable : words(e) || SAY.failed;", "back(words(e) || SAY.failed);", "back(holds ? TRY.challenge_expired : SAY.expired);")
}

// TestSeatApproveHoldLook: a long press on the button selects no text and opens
// no menu, a finger that moves up or down still scrolls, only the words of the
// moment are seen, the note under the button keeps its room while it is held,
// and the fill is gone where less motion is asked for.
func TestSeatApproveHoldLook(t *testing.T) {
	r := newRig(t)
	css := r.do("GET", "/static/app.css", nil, nil).Body.String()
	wantAll(t, "the button to hold", ruleOf(t, css, ".decision button.hold {"),
		"padding: 4px 20px;", "line-height: 1.2;", "-webkit-touch-callout: none;", "-webkit-user-select: none;", "\n  user-select: none;", "touch-action: pan-y pinch-zoom;")
	// Two lines of 16px at 1.2, the padding and the edge are 50.4px of the 52px that
	// every button that decides has at least.
	wantAll(t, "its second line", ruleOf(t, css, ".hold small {"), "display: block;", "font-size: 1rem;", "font-weight: 400;")
	wantAll(t, "its words", ruleOf(t, css, ".hold > span {"), "visibility: hidden;", "grid-area: 1 / 1;")
	wantAll(t, "the words of the moment", css, `.hold[data-hold="idle"] > .hold-idle,
.hold[data-hold="wait"] > .hold-wait,
.hold[data-hold="ready"] > .hold-ready {
  visibility: visible;`)
	wantAll(t, "the note", ruleOf(t, css, `.hold:not([data-hold="idle"]) ~ #hold-note {`), "visibility: hidden;")
	wantAll(t, "less motion", mediaBlock(css, "@media (prefers-reduced-motion: reduce)"), ".hold > progress {\n    display: none;")
	js := r.do("GET", "/static/decide.js", nil, nil).Body.String()
	wantAll(t, "decide.js", js, `approveBtn.addEventListener("contextmenu", function (e) { e.preventDefault(); });`,
		`document.addEventListener("selectstart", function (e) { if (hold) { e.preventDefault(); } });`)
	if strings.Contains(js, ".style") {
		t.Error("decide.js sets a style")
	}
}

// TestSeatDecideLimitInTheDocs: the guide and the design state the limit on the
// challenges of one credential as the code has it.
func TestSeatDecideLimitInTheDocs(t *testing.T) {
	if decideWindow != time.Minute {
		t.Fatalf("the window is %v: the docs and this test say a minute", decideWindow)
	}
	want := fmt.Sprintf("at most %d challenges a minute", decideRequests)
	for _, path := range []string{"../../docs/seat-gate.md", "../../docs/design/seat-gate.md"} {
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if n := strings.Count(strings.Join(strings.Fields(string(b)), " "), want); n != 1 {
			t.Errorf("%s says %q %d times, want once", path, want, n)
		}
	}
}

// decidePages are the pages that load decide.js, by name: the Card page of a
// Qargi card, and of each kind of control card.
func decidePages(t *testing.T) map[string]string {
	t.Helper()
	r, f, s := controlRig(t, openWindowState())
	f.cards["cc-add"] = keyAddCard()
	r.daemon.card = sampleCard()
	pages := map[string]string{}
	for _, id := range []string{testCardID, ctlWindowID, ctlRenewID, ctlStartID, ctlUnlockID, "cc-add"} {
		page := r.body(t, "/cards/"+id, s)
		if !strings.Contains(page, `<script src="/static/decide.js"></script>`) {
			t.Fatalf("%s: the page does not load decide.js", id)
		}
		pages[id] = page
	}
	return pages
}
