package seatapp

import (
	"regexp"
	"strings"
	"testing"
)

// TestPairPageOrder: what to do with the words, and the warning that they do
// not match, stand above the words; the words are a numbered list, a row for
// each; and the page has one action.
func TestPairPageOrder(t *testing.T) {
	page := newRig(t).do("GET", "/pair/", nil, nil).Body.String()
	last := -1
	for _, want := range []string{
		"<h1>Pair this phone</h1>", `<p id="status" role="status">`, `<button id="start"`, `<section id="result"`,
		`<p id="compare">Compare every word, in order, with the desk console, then confirm there. Nothing is trusted until you confirm at the desk.</p>`,
		`<p id="mismatch" class="panel ended expired flag" hidden>The words the seat sent do not match`, `<ol id="words" class="panel"></ol>`, `<p id="login-next" hidden>`,
	} {
		at := strings.Index(page, want)
		if at < 0 || at < last {
			t.Errorf("%q at %d, after %d", want, at, last)
		}
		last = max(last, at)
	}
	if n := strings.Count(page, "<button"); n != 1 {
		t.Errorf("%d buttons, want one", n)
	}
	b, err := assetFS.ReadFile("assets/app.css")
	if err != nil {
		t.Fatal(err)
	}
	css := string(b)
	wantAll(t, "the words", ruleOf(t, css, "\n#words {"), "font-size: min(1.75rem, 14vw);", "font-weight: 700;")
	wantAll(t, "what to do with them", ruleOf(t, css, "\n#compare {"), "font-weight: 700;")
	// The number is the list's own, so the first of the words is 1.
	if strings.Contains(ruleOf(t, css, "\n#words {"), "list-style") {
		t.Error("the words have lost their numbers")
	}
}

// TestLoginPageIsOneAction: who can log in is said before the one button.
func TestLoginPageIsOneAction(t *testing.T) {
	page := newRig(t).do("GET", "/login/", nil, nil).Body.String()
	who, button := strings.Index(page, "Only a passkey paired at the desk can log in."), strings.Index(page, `<button id="start"`)
	if who < 0 || button < who || strings.Count(page, "<button") != 1 {
		t.Errorf("who can log in at %d, the button at %d", who, button)
	}
}

// TestDirectoryMarksItsSection: the directory of the instances says which of
// its lists is open by aria-current, as the main navigation does, and has the
// one title.
func TestDirectoryMarksItsSection(t *testing.T) {
	h, err := OpenGates(Config{Origin: testOrigin, RPID: testRPID}, []Gate{
		{"first", strings.Repeat("a", 64), newRig(t).daemon}, {"second", strings.Repeat("b", 64), newRig(t).daemon}})
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	r := &rig{h: h}
	current := regexp.MustCompile(`<a href="([^"]*)" aria-current="page">`)
	for path, want := range map[string]string{"/": "/cards/", "/projects/": "/projects/", "/leads/": "/leads/", "/pair/": ""} {
		page := r.getWith(path).Body.String()
		got := ""
		if m := current.FindAllStringSubmatch(page, -1); len(m) == 1 {
			got = m[0][1]
		} else if len(m) > 1 {
			t.Errorf("%s marks %d sections", path, len(m))
		}
		if got != want {
			t.Errorf("%s marks %q, want %q", path, got, want)
		}
		if strings.Count(page, "<h1>Seat instances</h1>") != 1 || strings.Count(page, "<h1") != 1 {
			t.Errorf("%s has not the one title", path)
		}
	}
}
