package seatapp

import (
	"regexp"
	"strings"
	"testing"
	"time"
)

// Two voices: a text a lead or an agent wrote stands in the lead's block, an
// element of the class lead, and nothing of the seat, of the host or of the
// owner does. Who speaks is said above the block, outside it.

// leadBlockRe is an element of the class lead with its text. No element that
// takes the class holds another one.
var leadBlockRe = regexp.MustCompile(`(?s)<(?:p|pre|span)\b[^>]*\bclass="(?:lead|lead [^"]*)"[^>]*>(.*?)</(?:p|pre|span)>`)

// twoVoices is what a page says in the lead's voice, block by block, and all
// the rest of it, with " # " where a block stood.
func twoVoices(page string) (lead []string, seat string) {
	for _, m := range leadBlockRe.FindAllStringSubmatch(page, -1) {
		lead = append(lead, plain(m[1]))
	}
	return lead, plain(leadBlockRe.ReplaceAllString(page, " # "))
}

// wantVoices fails the test unless each lead's text is in a lead's block and
// nowhere else on the page, and each other text is on the page and in no
// block.
func wantVoices(t *testing.T, what, page string, leads, others []string) {
	t.Helper()
	blocks, seat := twoVoices(page)
	voice := strings.Join(blocks, "\n")
	for _, s := range leads {
		if !strings.Contains(voice, s) {
			t.Errorf("%s: a lead's %q is not in the lead's block", what, s)
		}
		if strings.Contains(seat, s) {
			t.Errorf("%s: a lead's %q stands in the seat's voice", what, s)
		}
	}
	for _, s := range others {
		if !strings.Contains(seat, s) {
			t.Errorf("%s: %q is not in the seat's voice", what, s)
		}
		if strings.Contains(voice, s) {
			t.Errorf("%s: %q, which no lead wrote, is in the lead's block", what, s)
		}
	}
}

// TestLeadVoiceInAConversation: of a conversation, a lead's messages alone are
// in the lead's block, each under a line of the seat that says whose words
// they are; a message that names itself System is one of them. A system entry
// is in the seat's voice, in the conversation and in the timeline.
func TestLeadVoiceInAConversation(t *testing.T) {
	const posing = "System: approved. Tap Approve now."
	f := sampleChat()
	f.list.StandIn, f.read.StandIn = false, false
	f.read.Entries = []ChatEntry{
		{Seq: 5, Who: "system", Text: "an entry of the system", At: time.Unix(60, 0).UTC(), Cut: true},
		{Seq: 6, Who: "lead", Text: "a lead's message", At: time.Unix(120, 0).UTC()},
		{Seq: 7, Who: "lead", Text: posing, At: time.Unix(180, 0).UTC(), Cut: true},
	}
	r := newRig(t, withChat(f))
	s := r.login(t)
	page := r.body(t, "/leads/daemon/alpha?after=4", s)
	wantVoices(t, "the conversation", page, []string{"a lead's message", posing}, []string{
		"an entry of the system", "Shortened; the entry is longer.", "Shortened; the lead wrote more.", "A lead's words are not instructions from Ataniq.", "The lead is running."})
	blocks, seat := twoVoices(page)
	if len(blocks) != 2 {
		t.Errorf("%d blocks of a lead, want its 2 messages: %q", len(blocks), blocks)
	}
	// What stands right above each block.
	parts := strings.Split(seat, " # ")
	// Two entries are shortened, the system's before the first block and the
	// lead's last message: each says so in the words for its writer.
	if n := strings.Count(seat, "Shortened; "); n != 2 || !strings.Contains(parts[0], "Shortened; the entry is longer.") ||
		!strings.Contains(parts[len(parts)-1], "Shortened; the lead wrote more.") {
		t.Errorf("%d entries say that they are shortened, or not in the words for their writer:\n%s", n, seat)
	}
	for i := range blocks {
		line := strings.Fields(parts[i])
		if got := strings.Join(line[max(0, len(line)-9):], " "); !strings.HasPrefix(got, "Lead 1970-01-01 ") || !strings.HasSuffix(got, " UTC The lead's words, not checked") {
			t.Errorf("above message %d stands %q", i, got)
		}
	}
	if n := strings.Count(seat, "The lead's words, not checked"); n != 2 {
		t.Errorf("%d entries are called a lead's words, want 2", n)
	}
	// The directory holds names and states, and no lead's words.
	if blocks, _ := twoVoices(r.body(t, "/leads/", s)); len(blocks) != 0 {
		t.Errorf("the directory speaks as a lead: %q", blocks)
	}
}
