package seatapp

import (
	"regexp"
	"strings"
	"testing"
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
