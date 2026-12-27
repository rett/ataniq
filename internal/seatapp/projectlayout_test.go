package seatapp

import (
	"strings"
	"testing"
)

// TestProjectPagesSayItBeforeTheButton: on the pages of a new project, what an
// answer, a change, a finish and a discard do, and what they do not allow,
// stands above the button that does it; the progress stands under the title;
// and a note of the page is said before the questions.
func TestProjectPagesSayItBeforeTheButton(t *testing.T) {
	r, g, s := genesisRig(t)
	path := "/projects/" + testThread
	inOrder := func(what, page string, wants ...string) {
		t.Helper()
		last := -1
		for _, want := range wants {
			at := strings.Index(page, want)
			if at < 0 || at < last {
				t.Errorf("%s: %q at %d, after %d", what, want, at, last)
			}
			last = max(last, at)
		}
	}
	inOrder("the questions", r.body(t, path+"?note=stale", s),
		"<h1>New project</h1>", `<p class="sub">Round 2 of 6. `, `<p id="answer-note" class="panel ended" role="status">That round was already answered.</p>`,
		`<form id="answer"`, `<fieldset class="question panel"`,
		`<p class="readonly">An answer only describes the project. Nothing starts, and no agent is given it.</p>`, `<button id="send"`, `id="discard-link"`)
	inOrder("a change", r.body(t, path+"/change/kind", s),
		"<h1>Change an answer</h1>", `<p class="panel">Now: `, `<p class="readonly">A change clears the later answers that depended on it;`,
		`<fieldset class="question panel"`, `<button id="send"`, `<a id="keep"`)
	inOrder("a discard", r.body(t, path+"/discard", s),
		"<h1>Discard this project?</h1>", "They cannot be brought back.", `<button id="discard-go" type="submit" class="stop">`, `<a id="keep"`)

	sum := sampleSummary()
	sum.PlanReady = true
	g.set(GenesisVerbRound, &sum, nil)
	inOrder("the summary", r.body(t, path, s),
		"<h1>Your new project</h1>", "required answers given. Read it through; change what is not right.", "Reading it gives no permission to start work.",
		`<a id="see-plan"`, `<form id="finish"`, "Finishing starts no work and sends nothing to an agent.", `<button id="finish-go"`)
}

// TestProjectPagesHaveNoLeadVoice: what a project page shows is the desk's own
// catalog or the owner's own words, so none of it is in the lead's block, and
// the owner's words keep their quotes and their mark.
func TestProjectPagesHaveNoLeadVoice(t *testing.T) {
	r, g, s := genesisRig(t)
	path := "/projects/" + testThread
	pages := map[string]string{"the list": r.body(t, "/projects/", s), "the questions": r.body(t, path, s), "a change": r.body(t, path+"/change/kind", s)}
	sum := sampleSummary()
	g.set(GenesisVerbRound, &sum, nil)
	pages["the summary"] = r.body(t, path, s)
	for what, page := range pages {
		if blocks, _ := twoVoices(page); len(blocks) != 0 {
			t.Errorf("%s speaks as a lead: %q", what, blocks)
		}
	}
	if q, mark := strings.Index(pages["the summary"], `<q class="owners">`), strings.Index(pages["the summary"], "(your own words)"); q < 0 || mark < q {
		t.Errorf("the owner's words at %d, their mark at %d", q, mark)
	}
}
