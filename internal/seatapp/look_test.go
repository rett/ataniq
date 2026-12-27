package seatapp

import (
	"math"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// TestPagesAreWellFormedForAPhone renders the two pages and checks what a
// phone browser and a screen reader need: the viewport, the language, a title
// that tells the pages apart, one level-one heading and the landmarks.
func TestPagesAreWellFormedForAPhone(t *testing.T) {
	r := newRig(t)
	titles := map[string]string{}
	for _, path := range []string{"/", "/pair/"} {
		body := r.do("GET", path, nil, nil).Body.String()
		for _, want := range []string{
			"<!doctype html>",
			`<html lang="en">`,
			`<meta charset="utf-8">`,
			`<meta name="viewport" content="width=device-width, initial-scale=1">`,
			`<meta name="color-scheme" content="light dark">`,
			`<link rel="stylesheet" href="/static/app.css">`,
			"<header>", "<main>", "</main>",
		} {
			if !strings.Contains(body, want) {
				t.Errorf("%s: lacks %s", path, want)
			}
		}
		m := regexp.MustCompile(`<title>([^<]+)</title>`).FindStringSubmatch(body)
		if m == nil || strings.TrimSpace(m[1]) == "" {
			t.Errorf("%s: no title", path)
			continue
		}
		titles[path] = m[1]
		if n := strings.Count(body, "<h1"); n != 1 {
			t.Errorf("%s: %d level-one headings", path, n)
		}
		if n := strings.Count(body, "<main"); n != 1 {
			t.Errorf("%s: %d main landmarks", path, n)
		}
		// The viewport does not stop the person from zooming.
		if strings.Contains(body, "user-scalable") || strings.Contains(body, "maximum-scale") {
			t.Errorf("%s: the viewport stops zooming", path)
		}
	}
	if titles["/"] == titles["/pair/"] {
		t.Errorf("the pages share the title %q", titles["/"])
	}
}

func TestPairPageStatesAreWords(t *testing.T) {
	body := newRig(t).do("GET", "/pair/", nil, nil).Body.String()
	// The status line is a live region for the result, and the script's
	// failures are words (see the script's messages); the page works without
	// script by saying so.
	for _, want := range []string{`role="status"`, "<noscript>", "needs script"} {
		if !strings.Contains(body, want) {
			t.Errorf("the pair page lacks %q", want)
		}
	}
}

var cssVar = regexp.MustCompile(`--([a-z-]+):\s*#([0-9a-f]{6});`)

// luminance is the relative luminance of an sRGB colour, per WCAG.
func luminance(hex string) float64 {
	v, _ := strconv.ParseUint(hex, 16, 32)
	ch := func(shift uint) float64 {
		c := float64((v>>shift)&0xff) / 255
		if c <= 0.03928 {
			return c / 12.92
		}
		return math.Pow((c+0.055)/1.055, 2.4)
	}
	return 0.2126*ch(16) + 0.7152*ch(8) + 0.0722*ch(0)
}

func contrast(a, b string) float64 {
	x, y := luminance(a), luminance(b)
	if x < y {
		x, y = y, x
	}
	return (x + 0.05) / (y + 0.05)
}

// TestStyleSheet checks the rules of the look that a test can: both colour
// schemes, their contrast, text no smaller than 16 px, touch targets of 44 px,
// a visible focus, nothing wider than the smallest phone and nothing fetched.
func TestStyleSheet(t *testing.T) {
	css := newRig(t).do("GET", "/static/app.css", nil, nil).Body.String()

	for _, want := range []string{
		"prefers-color-scheme: dark", "color-scheme: light dark", ":focus-visible", "min-height: 44px",
		"min-width: 44px", "overflow-wrap: anywhere", "padding-left: 16px", "padding-right: 16px",
		"font-family: system-ui", "[hidden]",
	} {
		if !strings.Contains(css, want) {
			t.Errorf("the style sheet lacks %q", want)
		}
	}
	for _, bad := range []string{"url(", "@import", "@font-face", "http:", "https:"} {
		if strings.Contains(css, bad) {
			t.Errorf("the style sheet holds %q", bad)
		}
	}

	// Text is at least 16 px: every font-size is in rem or em of at least 1,
	// or in px of at least 16.
	for _, m := range regexp.MustCompile(`font-size:\s*([0-9.]+)(px|rem|em|%)`).FindAllStringSubmatch(css, -1) {
		v, _ := strconv.ParseFloat(m[1], 64)
		min := map[string]float64{"px": 16, "rem": 1, "em": 1, "%": 100}[m[2]]
		if v < min {
			t.Errorf("font-size %s%s is under 16 px", m[1], m[2])
		}
	}
	// Nothing sets a width that does not fit 320 px with its 16 px gutters.
	for _, m := range regexp.MustCompile(`(?m)(?:^|\s)(?:min-)?width:\s*([0-9.]+)(px|rem)`).FindAllStringSubmatch(css, -1) {
		v, _ := strconv.ParseFloat(m[1], 64)
		if m[2] == "rem" {
			v *= 16
		}
		if v > 288 && !inMedia(css, m[0]) {
			t.Errorf("a width of %s%s does not fit 320 px", m[1], m[2])
		}
	}

	// The two colour schemes are the two blocks of variables; each is
	// checked for contrast (WCAG 2.2: 4.5 for text, 7 for the main text, 3
	// for the lines and the focus ring that mark a control).
	root := css[strings.Index(css, ":root {"):]
	dark := root[strings.Index(root, "prefers-color-scheme: dark"):]
	light := root[:strings.Index(root, "@media")]
	for name, block := range map[string]string{"light": light, "dark": dark} {
		v := map[string]string{}
		for _, m := range cssVar.FindAllStringSubmatch(block, -1) {
			v[m[1]] = m[2]
		}
		for _, k := range []string{
			"bg", "fg", "muted", "line", "focus", "seat", "approve", "approve-ink", "approve-edge",
			"stop", "stop-on", "warn", "ok", "field", "panel", "tint", "hair", "bubble", "bubble-ink", "bubble-line",
		} {
			if v[k] == "" {
				t.Fatalf("%s scheme: no --%s", name, k)
			}
		}
		// Approve is a slab with an edge: in the dark scheme the slab
		// (deep blue) sits near the ground, so the edge is what marks the
		// control and must reach 3:1; in the light scheme the slab is.
		edge := "approve-edge"
		if name == "light" {
			edge = "approve"
		}
		for _, c := range []struct {
			a, b string
			min  float64
		}{
			{"fg", "bg", 7}, {"muted", "bg", 4.5}, {"approve-ink", "approve", 7},
			{edge, "bg", 3}, {"seat", "bg", 4.5}, {"line", "bg", 3}, {"focus", "bg", 3},
			{"stop", "bg", 4.5}, {"stop", "field", 4.5}, {"stop-on", "stop", 4.5},
			{"warn", "bg", 4.5}, {"ok", "bg", 4.5},
			// The cards: lead text on its bubble, the bubble's edge on the
			// ground it stands on, the STAND-IN banner's word and text on
			// the raised surface, and a flagged path's edge.
			{"bubble-ink", "bubble", 4.5}, {"bubble-line", "bg", 3}, {"warn", "field", 4.5}, {"fg", "field", 7},
			{"stop", "bubble", 3}, {"bubble-line", "panel", 3},
			// The panels: values, names, a value that must not be missed
			// and what ended, with its edges, on a panel; the danger
			// colour's edge on the ground is above. Then the code panel's
			// text and its label.
			{"fg", "panel", 7}, {"muted", "panel", 4.5}, {"stop", "panel", 4.5}, {"seat", "panel", 4.5},
			{"ok", "panel", 3}, {"warn", "panel", 4.5}, {"focus", "panel", 3},
			{"fg", "tint", 7}, {"muted", "tint", 4.5}, {"seat", "tint", 4.5}, {"focus", "tint", 3},
		} {
			if got := contrast(v[c.a], v[c.b]); got < c.min {
				t.Errorf("%s scheme: --%s on --%s is %.2f:1, under %.1f:1", name, c.a, c.b, got, c.min)
			}
		}
	}
}

// TestStyleSheetPanels checks the look of a page of panels: the large title
// between a short line and a quiet one; panels without an edge; the code
// panel, tinted and centred, with the code large; a group's name in line with
// the text of its panel, and a hairline between the rows that starts there
// and runs to the right edge; rows that stack in a narrow panel; the buttons;
// what ended; a lead's words, warm and strongly rounded, with an edge that
// stands apart from them; and no corner over 6px but theirs.
func TestStyleSheetPanels(t *testing.T) {
	css := newRig(t).do("GET", "/static/app.css", nil, nil).Body.String()
	for head, wants := range map[string][]string{
		"\n.kicker {":                       {"color: var(--seat);", "font-weight: 700;"},
		"\n.title {":                        {"font-size: 2.125rem;", "font-weight: 800;"},
		".sub {\n  margin: 4px":             {"color: var(--muted);"},
		"\n.panel {":                        {"background: var(--panel);", "border-radius: 6px;", "padding: 16px;"},
		"\n.code-panel {":                   {"background: var(--tint);", "text-align: center;"},
		".code-panel .code-value {":         {"font-size: 2.75rem;", "letter-spacing: 0.08em;"},
		".code-panel dt,\n.code-panel dd {": {"display: inline;", "font-weight: 700;", "color: var(--fg);"},
		".side-note {":                      {"border-left: 3px solid var(--line);"},
		".fact-group > h2,\n.fact-group > h4,\n.decision > h2 {": {"padding: 0 16px 8px;", "color: var(--muted);", "font-weight: 700;"},
		".fact-group .facts {":                        {"display: grid;", "grid-template-columns: minmax(0, 1fr);", "padding-left: 16px;", "border-radius: 6px;", "background: var(--panel);"},
		".fact-group .facts dt:not(:first-of-type) {": {"border-top: 1px solid var(--hair);"},
		"#decide button {\n  min-height":              {"min-height: 52px;", "border-radius: 6px;"},
		".decision button {":                          {"width: 100%;"},
		".decision .confirm-action {":                 {"font-size: 2.125rem;", "font-weight: 800;"},
		".ended.expired {":                            {"border: 2px solid var(--stop);"},
		".ended.expired h2 {":                         {"color: var(--stop);"},
		".ended.approved {":                           {"border-left-color: var(--ok);"},
		".ended.unsure {":                             {"border-left-color: var(--warn);"},
		".loud {":                                     {"color: var(--stop);", "font-weight: 700;"},
		".mark {":                                     {"border: 2px solid;"},
		"\n.lead {":                                   {"border-radius: 18px;", "background: var(--bubble);", "color: var(--bubble-ink);", "margin: 0 0 4px 12px;"},
		"\n.lead::before {":                           {"left: -13px;", "width: 4px;", "background: var(--bubble-line);"},
		"\n.readonly {":                               {"color: var(--fg);"},
		"button.deny:disabled {":                      {"color: var(--muted);", "border-color: var(--line);"},
	} {
		rule := ruleOf(t, css, head)
		for _, want := range wants {
			if !strings.Contains(rule, want) {
				t.Errorf("%s lacks %q", head, want)
			}
		}
	}
	// The hairline is decoration: no control and no edge that tells something
	// takes it. A panel has no edge at all.
	if n := strings.Count(css, "var(--hair)"); n != 2 {
		t.Errorf("--hair is used %d times, want the two rules between rows", n)
	}
	for _, head := range []string{"\n.panel {", "\n.code-panel {", ".fact-group {", ".fact-group .facts {"} {
		if strings.Contains(ruleOf(t, css, head), "border:") {
			t.Errorf("%s has an edge", strings.TrimSpace(head))
		}
	}
	// By the panel's own width: a wide screen can hold a narrow panel.
	if !strings.Contains(ruleOf(t, css, "\n.fact-group {"), "container: facts / inline-size;") ||
		!strings.Contains(mediaBlock(css, "@container facts (min-width: 26rem)"), "grid-template-columns: minmax(8rem, 1fr) minmax(0, 2fr);") ||
		!strings.Contains(mediaBlock(css, "@container facts (min-width: 26rem)"), "dd:not(:first-of-type) {\n    border-top: 1px solid var(--hair);") {
		t.Error("the rows do not go side by side by the width of their panel")
	}
	rounds := 0
	for _, rule := range regexp.MustCompile(`([^{}]+)\{([^{}]*)\}`).FindAllStringSubmatch(css, -1) {
		m := regexp.MustCompile(`border(?:-[a-z]+)*-radius:\s*([^;]+);`).FindStringSubmatch(rule[2])
		if m == nil {
			continue
		}
		rounds++
		px, err := strconv.Atoi(strings.TrimSuffix(m[1], "px"))
		if m[1] == "0" {
			px, err = 0, nil
		}
		if strings.HasSuffix(strings.TrimSpace(rule[1]), ".lead") {
			continue
		}
		if err != nil || px > 6 {
			t.Errorf("a corner of %s on %q, over 6px", m[1], strings.TrimSpace(rule[1]))
		}
	}
	if rounds < 4 {
		t.Errorf("%d corners found: this test needs to follow", rounds)
	}
	for _, bad := range []string{"position: fixed", "animation", "transition"} {
		if strings.Contains(css, bad) {
			t.Errorf("the style sheet holds %q", bad)
		}
	}
}

// TestStyleSheetNavigation checks the look of the main navigation: its
// links 44 px targets, the current one marked by more than a colour (bold,
// no underline, a bar), the skip link out of sight only while it has no
// focus, nothing fixed to the screen (which on a phone could cover the
// content, the keyboard or the home indicator), and !important in the rule
// of [hidden] alone.
func TestStyleSheetNavigation(t *testing.T) {
	css := newRig(t).do("GET", "/static/app.css", nil, nil).Body.String()
	for _, bad := range []string{"position: fixed", "@import", "url(", "@font-face", "http:", "https:"} {
		if strings.Contains(css, bad) {
			t.Errorf("the style sheet holds %q", bad)
		}
	}
	if strings.Count(css, "!important") != 1 || !strings.Contains(css, "[hidden] {\n  display: none !important;\n}") {
		t.Error("!important outside the rule of [hidden]")
	}
	skip := ruleOf(t, css, ".skip {")
	if !strings.Contains(css, ".skip:not(:focus) {") || !strings.Contains(skip, "min-height: 44px;") || !strings.Contains(skip, "position: absolute;") {
		t.Errorf("the skip link is not shown on focus as a 44 px target:\n%s", skip)
	}
	link := ruleOf(t, css, ".nav a {")
	for _, want := range []string{"min-height: 44px;", "min-width: 44px;"} {
		if !strings.Contains(link, want) {
			t.Errorf("the navigation's link lacks %q", want)
		}
	}
	for _, selector := range []string{`a[href="/login/"],`, "#watch-status a,", "#retry,"} {
		rule := ruleOf(t, css, selector)
		if !strings.Contains(rule, "min-height: 44px;") || !strings.Contains(rule, "min-width: 44px;") {
			t.Errorf("%s link lacks a 44 px target", selector)
		}
	}
	for _, selector := range []string{"#decide-status:empty", "#logout-status:empty", "#watch-status:empty"} {
		if strings.Contains(ruleOf(t, css, selector), "display: none") {
			t.Errorf("%s disappears while empty", selector)
		}
	}
	cur := ruleOf(t, css, `.nav a[aria-current="page"] {`)
	for _, want := range []string{"font-weight: 700;", "text-decoration: none;", "box-shadow: inset"} {
		if !strings.Contains(cur, want) {
			t.Errorf("the current link lacks %q, a mark that is not a colour", want)
		}
	}
	// The row wraps in the page's flow, so no link is lost in large text, and
	// the header's one other link is as tall as the row's.
	row := ruleOf(t, css, "\n.nav {")
	if !strings.Contains(row, "flex-wrap: wrap;") || strings.Contains(row, "overflow") || strings.Contains(row, "position") {
		t.Errorf("the row of links does not wrap in the page's flow:\n%s", row)
	}
	if brand := ruleOf(t, css, "\n.brand a {"); !strings.Contains(brand, "min-height: 44px;") || !strings.Contains(brand, "min-width: 44px;") {
		t.Errorf("the link beside the brand lacks a 44 px target:\n%s", brand)
	}
}

// ruleOf is the text of the first rule of the style sheet that opens with
// head, up to its closing brace.
func ruleOf(t *testing.T, css, head string) string {
	t.Helper()
	i := strings.Index(css, head)
	if i < 0 {
		t.Fatalf("the style sheet has no rule %q", head)
	}
	j := strings.Index(css[i:], "}")
	return css[i : i+j+1]
}

// mediaBlock is the text of the style sheet's media block that opens with
// head, up to its closing brace at the start of a line, or "".
func mediaBlock(css, head string) string {
	i := strings.Index(css, head+" {\n")
	if i < 0 {
		return ""
	}
	j := strings.Index(css[i:], "\n}")
	if j < 0 {
		return ""
	}
	return css[i : i+j+2]
}

// TestStyleSheetWideScreen checks the wide-screen layout: the phone's
// breakpoint (30rem) and the wide screen's (60rem), and no other; the rail,
// the reading column and the wider lists inside the wide block; and the
// class of the pages with the navigation styled only there, so nothing
// below 60rem changes.
func TestStyleSheetWideScreen(t *testing.T) {
	css := newRig(t).do("GET", "/static/app.css", nil, nil).Body.String()
	phone, wide := mediaBlock(css, "@media (min-width: 30rem)"), mediaBlock(css, "@media (min-width: 60rem)")
	if phone == "" || wide == "" {
		t.Fatalf("the style sheet lacks a breakpoint: 30rem %t, 60rem %t", phone != "", wide != "")
	}
	if n := strings.Count(css, "@media (min-width:"); n != 2 {
		t.Errorf("%d width breakpoints, want 30rem and 60rem", n)
	}
	for _, want := range []string{".nav-page {", "display: grid;", "grid-template-columns:", "position: sticky;", "border-right:", "height: 100vh;", "height: 100dvh;", "overflow-y: auto;",
		"max-width: 44rem;", ".nav-page > main:has(.cards) {", ".chat-aside {", ".chat-layout {", "minmax(10rem, 1fr) minmax(0, 2.5fr)", ".chat-thread {", "max-width: 60rem;", "flex-direction: column;"} {
		if !strings.Contains(wide, want) {
			t.Errorf("the wide block lacks %q", want)
		}
	}
	if n, in := strings.Count(css, ".nav-page"), strings.Count(wide, ".nav-page"); n != in {
		t.Errorf("%d of %d rules of .nav-page outside the wide block", n-in, n)
	}
}

// TestStyleSheetWideNotices checks where the wide screen puts the notices
// between the header and the content: in the content's column, above it, and
// never in the rail's, in a grid with a row for each of them and one for the
// content. Then that a page holds nothing there but such sections, at most
// two, so the rule reaches all of it.
func TestStyleSheetWideNotices(t *testing.T) {
	state := twoWindowState()
	state.Credentials[0].New = true
	r, _, s := controlRig(t, state)
	wide := mediaBlock(r.do("GET", "/static/app.css", nil, nil).Body.String(), "@media (min-width: 60rem)")
	for head, wants := range map[string][]string{
		".nav-page {":          {"grid-template-columns: 14rem minmax(0, 1fr);", "grid-template-rows: auto auto 1fr;", "align-items: start;"},
		".nav-page > header {": {"grid-column: 1;", "grid-row: 1 / -1;"},
		".nav-page > section,\n  .nav-page > main {": {"grid-column: 2;"},
	} {
		rule := ruleOf(t, wide, head)
		for _, want := range wants {
			if !strings.Contains(rule, want) {
				t.Errorf("%s lacks %q", head, want)
			}
		}
	}
	sections := regexp.MustCompile(`(?s)<section [^>]*>.*?</section>`)
	for _, path := range []string{"/cards/", "/cards/" + ctlWindowID, "/control/"} {
		_, between, _ := strings.Cut(r.body(t, path, s), "</header>")
		between, _, _ = strings.Cut(between, "<main")
		if n := len(sections.FindAllString(between, -1)); n != 2 {
			t.Errorf("%s: %d notices before the content, want the window's and the passkey's", path, n)
		}
		if rest := strings.TrimSpace(sections.ReplaceAllString(between, "")); rest != "" {
			t.Errorf("%s: before the content, and in no section: %s", path, rest)
		}
	}
}

func TestChatCockpitWidths(t *testing.T) {
	css := newRig(t).do("GET", "/static/app.css", nil, nil).Body.String()
	wide := mediaBlock(css, "@media (min-width: 60rem)")
	cockpit := mediaBlock(css, "@container cockpit (min-width: 72rem)")
	if !strings.Contains(ruleOf(t, css, ".chat-layout {"), `"thread" "context" "directory" "evidence" "timeline"`) ||
		!strings.Contains(ruleOf(t, css, ".chat-aside {"), "display: contents;") {
		t.Error("phone pane order")
	}
	if !strings.Contains(ruleOf(t, wide, ".nav-page > main:has(.chat-layout) {"), "container: cockpit / inline-size;") ||
		!strings.Contains(wide, `"aside thread" "aside evidence" "timeline timeline"`) ||
		!strings.Contains(cockpit, `"aside thread evidence" "timeline timeline timeline"`) {
		t.Error("pane layout after the navigation rail")
	}
}

// inMedia reports whether the declaration is inside a media block.
func inMedia(css, decl string) bool {
	i := strings.Index(css, decl)
	open := strings.LastIndex(css[:i], "@media")
	if open < 0 {
		return false
	}
	// A media block closes with a brace at the start of a line.
	return !strings.Contains(css[open:i], "\n}")
}
