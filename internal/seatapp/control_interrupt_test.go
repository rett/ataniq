package seatapp

import (
	"strings"
	"testing"
)

// interruptWords are the plain words a card adds below its operations when
// they list interrupt. The owner reads these before they are used at a
// sitting and may change them: this is the one place the test holds them.
const interruptWords = "<dt>Interrupts</dt><dd>The desk may stop what a lead named above is doing now, until the window closes. The lead keeps running. An interrupt approves nothing.</dd>\n"

// interruptSentence is the last sentence of the words, the one a card
// without the word must never carry.
const interruptSentence = "An interrupt approves nothing"

// allowsLineNoSend is the Allows line of the sample window card.
const allowsLineNoSend = "<dt>Allows</dt><dd>stop · start (each start needs its own card)</dd>\n"

// TestControlWindowInterrupt holds the words of a window card on interrupts:
// only a card whose operations list interrupt says what the desk may then do
// and that an interrupt approves nothing; every other card stays as it was.
func TestControlWindowInterrupt(t *testing.T) {
	t.Run("WithoutInterruptAsBefore", func(t *testing.T) {
		r, f, s := controlRig(t, openWindowState())
		if got := windowBlock(t, r.body(t, "/cards/"+ctlWindowID, s)); got != windowBlockNoSend {
			t.Errorf("the window card without interrupt changed:\n got %q\nwant %q", got, windowBlockNoSend)
		}
		for _, ops := range [][]string{{"stop", "start"}, {"send"}, {"stop", "start", "send"}, {"Interrupt"}, {"interrupt "}, {"interrupts"}, {"stop", "Interrupt"}} {
			c := windowCard()
			c.Window.Ops = ops
			f.cards[c.ID] = c
			page := r.body(t, "/cards/"+c.ID, s)
			if strings.Contains(page, "<dt>Interrupts</dt>") || strings.Contains(page, interruptSentence) {
				t.Errorf("ops %q: the card speaks of interrupts", ops)
			}
		}
	})

	t.Run("WithInterruptSaysPlainWords", func(t *testing.T) {
		r, f, s := controlRig(t, openWindowState())
		c := windowCard()
		c.Window.Ops = []string{"stop", "start", "interrupt"}
		f.cards[c.ID] = c
		page := r.body(t, "/cards/"+c.ID, s)
		// The block is the one without interrupt, with the word in the
		// Allows line and the words below it, and nothing else changed.
		want := strings.Replace(windowBlockNoSend, allowsLineNoSend,
			"<dt>Allows</dt><dd>stop · start (each start needs its own card) · interrupt</dd>\n"+interruptWords, 1)
		if got := windowBlock(t, page); got != want {
			t.Errorf("the window card with interrupt:\n got %q\nwant %q", got, want)
		}
		if n := strings.Count(page, interruptSentence); n != 1 {
			t.Errorf("the words are on the page %d times, want once", n)
		}
		if strings.Contains(page, "<dt>Messages</dt>") {
			t.Error("a card with interrupt and no send speaks of messages")
		}
		// The words are fixed text: the card stays whole and approvable.
		if !strings.Contains(page, `id="approve"`) || strings.Contains(page, `id="cut"`) {
			t.Error("a card with interrupt is not offered whole for approval")
		}
	})

	t.Run("WithSendAndInterrupt", func(t *testing.T) {
		r, f, s := controlRig(t, openWindowState())
		for _, ops := range [][]string{{"stop", "start", "send", "interrupt"}, {"interrupt", "send"}} {
			for _, base := range []ControlCard{windowCard(), renewCard()} {
				c := base
				c.Window.Ops = ops
				f.cards[c.ID] = c
				page := r.body(t, "/cards/"+c.ID, s)
				if n := strings.Count(page, sendWords); n != 1 {
					t.Errorf("%s with ops %q: the messages row is on the page %d times, want once", c.ID, ops, n)
				}
				if n := strings.Count(page, interruptWords); n != 1 {
					t.Errorf("%s with ops %q: the interrupts row is on the page %d times, want once", c.ID, ops, n)
				}
				a, m, i := strings.Index(page, "<dt>Allows</dt>"), strings.Index(page, sendWords), strings.Index(page, interruptWords)
				if a < 0 || m < a || i < m {
					t.Errorf("%s with ops %q: the rows are not in order Allows, Messages, Interrupts", c.ID, ops)
				}
				if !strings.Contains(page, sendWords+interruptWords+closesGroup) {
					t.Errorf("%s with ops %q: the rows do not sit together above the group of the Closes line", c.ID, ops)
				}
			}
		}
	})

	t.Run("OtherCards", func(t *testing.T) {
		r, f, s := controlRig(t, openWindowState())
		remove := ControlCard{ID: "cc-remove", Kind: "key-remove", RemoveKeyID: testDisplayID, BindingSHA256: ctlDigest('e'),
			SeatKeys: 2, Requested: ctlTime("11:58:07"), Expires: ctlTime("12:03:07")}
		f.cards[remove.ID] = remove
		add := keyAddCard()
		f.cards[add.ID] = add
		for _, id := range []string{ctlStartID, ctlUnlockID, add.ID, remove.ID} {
			page := r.body(t, "/cards/"+id, s)
			if strings.Contains(page, "<dt>Interrupts</dt>") || strings.Contains(page, interruptSentence) {
				t.Errorf("%s speaks of interrupts", id)
			}
		}
	})

	t.Run("AllowsInterrupt", func(t *testing.T) {
		for _, tc := range []struct {
			ops  []string
			want bool
		}{
			{nil, false}, {[]string{}, false}, {[]string{"stop", "start"}, false}, {[]string{"send"}, false},
			{[]string{"Interrupt"}, false}, {[]string{"INTERRUPT"}, false}, {[]string{"interrupt "}, false},
			{[]string{" interrupt"}, false}, {[]string{"interrupts"}, false}, {[]string{"interrup"}, false},
			{[]string{"interrupt"}, true}, {[]string{"stop", "interrupt"}, true},
			{[]string{"stop", "start", "send", "interrupt"}, true}, {[]string{"interrupt", "interrupt"}, true},
		} {
			if got := (ControlWindowCard{Ops: tc.ops}).AllowsInterrupt(); got != tc.want {
				t.Errorf("ops %q: AllowsInterrupt %v, want %v", tc.ops, got, tc.want)
			}
		}
	})
}
