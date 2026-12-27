package seatapp

import (
	"regexp"
	"slices"
	"strings"
	"testing"
)

// actsForm is one form of the seat's acts on a desk: its hidden fields, each
// as "name=value", and its buttons, each as "act: words", in order.
type actsForm struct {
	fields, acts []string
}

var (
	actsFormRe  = regexp.MustCompile(`(?s)<form method="post" action="/control/act" class="acts">(.*?)</form>`)
	actsFieldRe = regexp.MustCompile(`<input type="hidden" name="([a-z_]+)" value="([^"]*)">`)
	actsAskRe   = regexp.MustCompile(`<button type="submit" name="act" value="([a-z-]+)">([^<]*)</button>`)
	stripRe     = regexp.MustCompile(`(?s)<section id="control-banner" class="strip"[^>]*>.*?</section>`)
)

// actsForms are the forms of the seat's acts in a fragment of a page, in
// order. It fails the test for a form, a field or a button it cannot read.
func actsForms(t *testing.T, fragment string) []actsForm {
	t.Helper()
	var out []actsForm
	for _, m := range actsFormRe.FindAllStringSubmatch(fragment, -1) {
		var f actsForm
		for _, i := range actsFieldRe.FindAllStringSubmatch(m[1], -1) {
			f.fields = append(f.fields, i[1]+"="+i[2])
		}
		for _, b := range actsAskRe.FindAllStringSubmatch(m[1], -1) {
			f.acts = append(f.acts, b[1]+": "+b[2])
		}
		if n, b := strings.Count(m[1], "<input"), strings.Count(m[1], "<button"); n != len(f.fields) || b != len(f.acts) {
			t.Errorf("%d fields of %d and %d buttons of %d read in %s", len(f.fields), n, len(f.acts), b, m[1])
		}
		out = append(out, f)
	}
	if n := strings.Count(fragment, "<form"); n != len(out) {
		t.Errorf("%d forms of %d are not a plain form of the seat's acts", n-len(out), n)
	}
	return out
}

// wantForms fails the test unless the forms are exactly those wanted.
func wantForms(t *testing.T, what string, got, want []actsForm) {
	t.Helper()
	if !slices.EqualFunc(got, want, func(a, b actsForm) bool {
		return slices.Equal(a.fields, b.fields) && slices.Equal(a.acts, b.acts)
	}) {
		t.Errorf("%s: the forms are\n%q, want\n%q", what, got, want)
	}
}

// twoWindowState is a desk with an open window and a second one, whose brake is
// off, with a window of its own.
func twoWindowState() ControlState {
	st := openWindowState()
	st.Desks = append(st.Desks, ControlDesk{Principal: "desk:second", Account: "ataniq-desk-second", BrakeOff: true,
		Window: &ControlWindow{Epoch: 7, Opened: ctlTime("11:43:00"), Leads: 1, Operations: 1}})
	return st
}

// TestControlStrip: while a control window is open the strip stands before the
// content of every page, a block for each window with its sentence whole and
// its acts, in the order the markup shows them and with nothing to tap first;
// the brake's act goes when the brake is off.
func TestControlStrip(t *testing.T) {
	r, _, s := controlRig(t, twoWindowState())
	for _, path := range []string{"/cards/", "/cards/" + ctlWindowID, "/control/"} {
		page := r.body(t, path, s)
		at := stripRe.FindStringIndex(page)
		if at == nil {
			t.Fatalf("%s: no strip", path)
		}
		if !(strings.Index(page, "</header>") < at[0] && at[1] < strings.Index(page, "<main")) {
			t.Errorf("%s: the strip is not between the header and the content", path)
		}
		strip := page[at[0]:at[1]]
		wantForms(t, path, actsForms(t, strip), []actsForm{
			{[]string{"principal=desk:owner", "epoch=3"}, []string{"close: Close window", "lock: Lock this desk", "brake-off: Brake off for this desk"}},
			{[]string{"principal=desk:second", "epoch=7"}, []string{"close: Close window", "lock: Lock this desk"}},
		})
		// The sentence of a window is one text, with its desk, above its acts.
		text := plain(strip)
		for _, want := range []string{
			"Desk control is open", "The desk page",
			"Desk control open since 2026-11-22 10:43 UTC for 2 leads · 14 operations " + reported + ". Desk desk:owner.",
			"Desk control open since 2026-11-22 11:43 UTC for 1 lead · 1 operation " + reported + ". Desk desk:second.",
		} {
			if strings.Count(text, want) != 1 {
				t.Errorf("%s: the strip does not say once %q:\n%s", path, want, text)
			}
		}
		if n := strings.Count(strip, `</p>`+"\n"+`<form`); n != 2 {
			t.Errorf("%s: %d sentences right above their acts, want 2", path, n)
		}
		for _, bad := range []string{"<details", "<script", "hidden>", "hidden ", "style=", `class="quiet"`, "disabled"} {
			if strings.Contains(strip, bad) {
				t.Errorf("%s: the strip holds %q", path, bad)
			}
		}
	}
}

// TestStyleSheetStrip checks the look of the strip and of the seat's acts:
// the state with a shape beside its words; a sentence that stays in its line;
// acts that are outlined, side by side and apart, wrap when they do not fit
// and are as tall as a touch target; and no rule that fills one.
func TestStyleSheetStrip(t *testing.T) {
	css := newRig(t).do("GET", "/static/app.css", nil, nil).Body.String()
	for head, wants := range map[string][]string{
		"\n.strip {":        {"background: var(--panel);", "box-shadow: inset 5px 0 0 var(--warn);"},
		"\n.strip.flag {":   {"box-shadow: inset 5px 0 0 var(--stop);"},
		"\n.strip .meta,":   {"display: inline;"},
		"\n.strip-head a {": {"min-width: 44px;", "min-height: 44px;"},
		"\n.ring {":         {"border: 2px solid;", "width: 12px;", "height: 12px;"},
		"\n.acts {":         {"display: flex;", "flex-wrap: wrap;", "gap: 8px;"},
		"\n.acts button {":  {"background: transparent;", "border-color: var(--muted);", "color: var(--fg);", "width: auto;", "max-width: 100%;"},
		"\nbutton {":        {"min-height: 44px;", "border: 2px solid"},
	} {
		rule := ruleOf(t, css, head)
		for _, want := range wants {
			if !strings.Contains(rule, want) {
				t.Errorf("%s lacks %q", strings.TrimSpace(head), want)
			}
		}
	}
	for _, rule := range regexp.MustCompile(`([^{}]+)\{([^{}]*)\}`).FindAllStringSubmatch(css, -1) {
		if strings.Contains(rule[1], ".acts") && strings.Contains(rule[1], "button") &&
			regexp.MustCompile(`background(-color)?: [^t]|min-height:`).MatchString(rule[2]) {
			t.Errorf("a rule that fills an act or changes its height: %s", strings.TrimSpace(rule[1]))
		}
	}
}
