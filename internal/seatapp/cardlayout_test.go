package seatapp

import (
	"io/fs"
	"regexp"
	"strings"
	"testing"
)

// voicedCard is a card whose texts each say whose they are: LEAD in every
// text a lead or an agent wrote, HOST in the host's.
func voicedCard() Card {
	c := sampleCard()
	c.Feature, c.Class, c.Role = "HOST feature", "HOST class", "HOST role"
	c.Line = "HOST line"
	c.Note = []Lead{NewLead("LEAD note")}
	c.Plan = []Lead{NewLead("LEAD plan")}
	c.Refs = []Ref{{Kind: "HOST ref kind", Ref: NewLead("LEAD ref"), Old: strings.Repeat("1", 40),
		MergedInto: &MergedInto{Ref: NewLead("LEAD merged"), Tip: strings.Repeat("4", 40)}}}
	c.Diff.Rows = []PathRow{{Path: NewLead("LEAD changed path"), Status: "HOST status", Added: 1}}
	c.Lists = []List{{Label: "HOST list", Paths: []Lead{NewLead("LEAD listed path")}}}
	c.Flagged = []Flagged{{Kind: "HOST flag kind", Reason: "HOST flag reason", Path: NewLead("LEAD flagged path"), Pattern: NewLead("LEAD pattern")}}
	c.Evidence = []Evidence{{Kind: "HOST evidence", RecordID: "HOST record"}}
	c.Differs = &Differs{EarlierID: "HOST earlier", ReadAt: c.Asked, Lines: []string{"HOST moved"},
		PathsAdded: []Lead{NewLead("LEAD path added")}, PathsRemoved: []Lead{NewLead("LEAD path removed")},
		RefsAdded: []Lead{NewLead("LEAD ref added")}, RefsRemoved: []Lead{NewLead("LEAD ref removed")}}
	return c
}

// TestLeadVoiceOnACard: on a project card and its path pages, every text of a
// lead stands in the lead's block, under a label of the seat, and no text of
// the host or of the seat does.
func TestLeadVoiceOnACard(t *testing.T) {
	r := newRig(t)
	s := r.login(t)
	r.daemon.card = voicedCard()
	page := r.body(t, "/cards/"+testCardID, s)
	wantVoices(t, "the card", page, []string{
		"LEAD note", "LEAD plan", "LEAD ref", "LEAD merged", "LEAD changed path", "LEAD listed path", "LEAD flagged path", "LEAD pattern",
		"LEAD path added", "LEAD path removed", "LEAD ref added", "LEAD ref removed",
	}, []string{
		"HOST feature", "HOST class", "HOST role", "HOST line", "HOST ref kind", "HOST status", "HOST list", "HOST flag kind", "HOST flag reason",
		"HOST evidence", "HOST record", "HOST earlier", "HOST moved", "Lead-stated, not checked.", "The planner's words, as they were written.",
		"Names a lead may have chosen, not the seat's words.", "silver lotus river aurora",
	})
	blocks, seat := twoVoices(page)
	for _, b := range blocks {
		if !strings.Contains(b, "LEAD") || strings.Contains(b, "HOST") {
			t.Errorf("a lead's block says %q", b)
		}
	}
	if strings.Contains(seat, "LEAD") {
		t.Error("a lead's text stands outside its block")
	}
	// Each group that holds a block says whose words they are, above the
	// first of them.
	for _, section := range regexp.MustCompile(`(?s)<(?:section class="fact-group"|fieldset).*?</(?:section|fieldset)>`).FindAllString(page, -1) {
		block, label := strings.Index(section, `class="lead`), strings.Index(section, `<p class="label">`)
		if block >= 0 && (label < 0 || label > block) {
			t.Errorf("no label above the lead's words:\n%s", section)
		}
	}

	r.daemon.page = PathsPage{Pages: 1, Review: strings.Repeat("ef", 32), Rows: []PathRow{{Path: NewLead("LEAD paged path"), Status: "HOST status"}}}
	wantVoices(t, "the path page", r.body(t, "/cards/"+testCardID+"/paths/0", s), []string{"LEAD paged path"},
		[]string{"HOST status", "Names a lead may have chosen, not the seat's words."})
}

// TestLeadVoiceInTheTemplates: in the templates, the function that shows a
// lead's text stands alone in an element of the class lead, and such an
// element holds nothing else. The conversation takes the class by the entry,
// and TestLeadVoiceInAConversation reads it.
func TestLeadVoiceInTheTemplates(t *testing.T) {
	alone := regexp.MustCompile(`^(?:\{\{range [^}]*\}\})?\{\{lead [^}]*\}\}\n?(?:\{\{end\}\})?$`)
	wrong := func(tpl string) (out []string) {
		for _, m := range leadBlockRe.FindAllStringSubmatch(tpl, -1) {
			if !alone.MatchString(m[1]) {
				out = append(out, m[0])
			}
		}
		if rest := leadBlockRe.ReplaceAllString(tpl, ""); strings.Contains(rest, "{{lead ") {
			out = append(out, "a lead's text outside its block")
		}
		return out
	}
	files, err := fs.Glob(templateFS, "templates/*.html")
	if err != nil {
		t.Fatal(err)
	}
	blocks := 0
	for _, f := range files {
		b, _ := templateFS.ReadFile(f)
		blocks += len(leadBlockRe.FindAllString(string(b), -1))
		for _, w := range wrong(string(b)) {
			t.Errorf("%s: %s", f, w)
		}
	}
	if blocks < 8 {
		t.Errorf("%d blocks of a lead in the templates", blocks)
	}
	// The rule sees what it looks for.
	for _, tpl := range []string{
		`<p>{{lead .Note maxText}}</p>`, `<p class="lead">{{text .Line maxLine}}</p>`, `<p class="lead">The seat says {{lead .Note maxText}}</p>`,
	} {
		if len(wrong(tpl)) == 0 {
			t.Errorf("the rule takes %s", tpl)
		}
	}
}

// TestProjectCardOrder: a project card reads as a control card does: what is
// asked, its binding and its end, the lead's note, the facts in named groups,
// and then the decision, with every flagged path's sign-off before the button
// that needs it.
func TestProjectCardOrder(t *testing.T) {
	r := newRig(t)
	s := r.login(t)
	r.daemon.card = voicedCard()
	page := r.body(t, "/cards/"+testCardID, s)
	last := -1
	for _, want := range []string{
		`<p class="kicker">Project card</p>`, "<h1>ataniq · feature finish HOST feature</h1>", `<p class="sub">Into develop, asked by HOST role</p>`,
		"<dt>Binding</dt>", "<dt>This card ends</dt>",
		`<h2 id="note">`, `<h2 id="request">`, `<h2 id="plan">`, `<h2 id="refs">`, `<h2 id="diff">`, "<h2>HOST list</h2>", `<h2 id="flagged">`,
		`<h2 id="differs">`, `<h2 id="evidence">`, `<h2 id="this-card">`,
		`<section id="decide" class="decision"`, `<fieldset id="signoffs"`, `<button id="approve"`, `<p id="or" class="or" hidden>or</p>`,
		`<textarea id="reason"`, `<button id="deny"`, `<div id="confirm" hidden>`, `<h3 id="confirm-action"`, `<h4 id="confirm-doing">`,
		`<button id="confirm-go"`, `<button id="confirm-cancel"`, `<p id="decide-status"`, `<a id="back"`,
	} {
		at := strings.Index(page, want)
		if at < 0 || strings.Count(page, want) != 1 {
			t.Errorf("not one %q on the card", want)
			continue
		}
		if at < last {
			t.Errorf("%q stands too early", want)
		}
		last = at
	}
	// The end is said once more by nothing that could differ from it.
	if want := "2026-11-22 15:00 UTC, in "; strings.Count(page, want) != 1 {
		t.Errorf("the card does not say once when it ends")
	}
	r.daemon.card.State, r.daemon.card.Ended = "expired", true
	page = r.body(t, "/cards/"+testCardID, s)
	wantAll(t, "an expired card", page, `<section class="panel ended expired" aria-labelledby="after">`, "<p>expired: HOST line</p>")
}

// TestProjectCardSaysItsEnd: a card that waits says when it ends and how long
// that is; an expired one when it expired; and one that ended in any other way
// until when it could be decided, which is not when it ended.
func TestProjectCardSaysItsEnd(t *testing.T) {
	r := newRig(t)
	s := r.login(t)
	const at = "2026-11-22 15:00 UTC"
	for _, tc := range []struct {
		state string
		ended bool
		want  string
	}{
		{"", false, "<dt>This card ends</dt><dd>" + at + ", in 3 h</dd>"},
		{"expired", true, "<dt>This card expired</dt><dd>" + at + "</dd>"},
		{"approved", true, "<dt>It could be decided until</dt><dd>" + at + "</dd>"},
		{"applied", true, "<dt>It could be decided until</dt><dd>" + at + "</dd>"},
		{"denied", true, "<dt>It could be decided until</dt><dd>" + at + "</dd>"},
		{"unknown", true, "<dt>It could be decided until</dt><dd>" + at + "</dd>"},
	} {
		r.daemon.card.State, r.daemon.card.Ended = tc.state, tc.ended
		page := r.body(t, "/cards/"+testCardID, s)
		if !strings.Contains(page, tc.want) || strings.Count(page, at) != 1 {
			t.Errorf("state %q: the card lacks %q, or says its end more than once", tc.state, tc.want)
		}
		if strings.Contains(page, ", ended") {
			t.Errorf("state %q: the card says that it ends and ended", tc.state)
		}
	}
}

// TestProjectCardApartDecisions: approve is the filled button and stands
// above; the divider and the reason stand between it and deny, which is
// outlined and below; and the divider is there only when both are offered.
func TestProjectCardApartDecisions(t *testing.T) {
	r := newRig(t)
	s := r.login(t)
	const divider = `<p id="or" class="or" hidden>or</p>`
	for _, tc := range []struct {
		name    string
		offer   Offer
		divider bool
	}{
		{"both", Offer{Approve: true, Deny: true}, true},
		{"deny alone", Offer{ApproveWhy: "of a reason", Deny: true}, false},
		{"approve alone", Offer{Approve: true, DenyWhy: "of a reason"}, false},
	} {
		r.daemon.offer = tc.offer
		page := r.body(t, "/cards/"+testCardID, s)
		approve, or, deny := strings.Index(page, `<button id="approve"`), strings.Index(page, divider), strings.Index(page, `<button id="deny" type="button" class="deny"`)
		if (approve >= 0) != tc.offer.Approve || (deny >= 0) != tc.offer.Deny || (or >= 0) != tc.divider {
			t.Errorf("%s: approve at %d, the divider at %d, deny at %d", tc.name, approve, or, deny)
		}
		if tc.divider && (approve > or || or > deny || strings.Count(page[approve:deny], "<button") != 1) {
			t.Errorf("%s: the divider does not stand between approve and deny", tc.name)
		}
		// The page has no buttons side by side: each is a row of its own.
		if strings.Count(page, `class="deny"`) > 1 {
			t.Errorf("%s: more than one button looks like deny", tc.name)
		}
	}
	b, err := assetFS.ReadFile("assets/app.css")
	if err != nil {
		t.Fatal(err)
	}
	css := string(b)
	wantAll(t, "the divider", ruleOf(t, css, "\n.or {"), "display: flex;", "margin: 0 16px 16px;")
	wantAll(t, "the divider's line", ruleOf(t, css, "\n.or::before,"), "height: 1px;", "background: var(--line);")
	wantAll(t, "deny", ruleOf(t, css, "\nbutton.deny {"), "background: transparent;", "color: var(--stop);", "border-color: var(--stop);")
	wantAll(t, "the buttons that decide", ruleOf(t, css, "\n#decide button {"), "min-height: 52px;", "margin: 0 0 16px;")
}
