package seatapp

import (
	"strings"
	"testing"
)

// windowBlockNoSend is the window block of the sample window card, from its
// leads to the line before the seat keys, as the seat draws it for a card
// that does not speak of messages. A card whose operations do not list send
// must keep it byte for byte.
const windowBlockNoSend = `<dt>Leads</dt><dd>tools / lead @ 9e8d7c… · launch <span class="mono">12·a3f09c</span><br>web / lead @ 9e8d7c… · launch <span class="mono">3·77c1e0</span><br></dd>
<dt>Allows</dt><dd>stop · start (each start needs its own card)</dd>
` + closesGroup + `<dd>after 30 min without an operation that changed a lead, at 19:50:07 UTC at the latest (8 h), or when the ssh session ends</dd>
</dl>
</section>
<section class="fact-group" id="facts-now">
<h2>The desk now</h2>
<dl class="facts">
<dt>Now</dt><dd>no other window open · last window closed 09:58:00 UTC (idle)</dd>
<dt>Held sends</dt><dd>2 waiting (release them at the console after this window opens) <span class="meta">(reported by the AI host)</span></dd>
</dl>
</section>
<section class="fact-group" id="facts-request">
<h2>The request</h2>
<dl class="facts">
<dt>Desk</dt><dd>account ataniq-desk-owner · principal desk:owner<br>desk session opened 11:41:55 UTC, 1 control connection <span class="meta">(reported by the AI host)</span></dd>
<dt>Home</dt><dd>tools home · gate <span class="mono">3f9a1c…e2</span></dd>
<dt>Requested</dt><dd>11:50:07 UTC</dd>
`

// closesGroup is what follows the last row of what a window allows: the end
// of that group and the group of the window's own end, up to its value.
const closesGroup = `</dl>
</section>
<section class="fact-group" id="facts-closes">
<h2>When the window would close</h2>
<dl class="facts">
<dt>Closes</dt>`

// sendWords are the plain words a card adds below its operations when they
// list send.
const sendWords = "<dt>Messages</dt><dd>The desk may send messages to the leads named above until the window closes. A message approves nothing.</dd>\n"

// windowBlock cuts the window block out of a card page: from the leads to
// the seat keys.
func windowBlock(t *testing.T, page string) string {
	t.Helper()
	i, j := strings.Index(page, "<dt>Leads</dt>"), strings.Index(page, "<dt>Seat keys</dt>")
	if i < 0 || j < i {
		t.Fatalf("the page has no window block: %q", page)
	}
	return page[i:j]
}

// TestControlWindowSend holds the words of a window card on messages: only
// a card whose operations list send says that the desk may send messages to
// the named leads until the window closes and that a message approves
// nothing; every other card stays as it was.
func TestControlWindowSend(t *testing.T) {
	t.Run("WithoutSendAsBefore", func(t *testing.T) {
		r, f, s := controlRig(t, openWindowState())
		if got := windowBlock(t, r.body(t, "/cards/"+ctlWindowID, s)); got != windowBlockNoSend {
			t.Errorf("the window card without send changed:\n got %q\nwant %q", got, windowBlockNoSend)
		}
		for _, ops := range [][]string{{"stop"}, {"start"}, {"stop", "start", "interrupt"}, {"stop", "Send"}, {"sender"}} {
			c := windowCard()
			c.Window.Ops = ops
			f.cards[c.ID] = c
			page := r.body(t, "/cards/"+c.ID, s)
			if strings.Contains(page, "<dt>Messages</dt>") || strings.Contains(page, "A message approves nothing") {
				t.Errorf("ops %q: the card speaks of messages", ops)
			}
		}
		for _, id := range []string{ctlRenewID, ctlStartID, ctlUnlockID} {
			if page := r.body(t, "/cards/"+id, s); strings.Contains(page, "approves nothing") {
				t.Errorf("%s speaks of messages", id)
			}
		}
	})

	t.Run("WithSendSaysPlainWords", func(t *testing.T) {
		r, f, s := controlRig(t, openWindowState())
		c := windowCard()
		c.Window.Ops = []string{"stop", "start", "send"}
		f.cards[c.ID] = c
		page := r.body(t, "/cards/"+c.ID, s)
		// The block is the one without send, with send in its operations
		// and the words below them, and nothing else changed.
		want := strings.Replace(windowBlockNoSend,
			"<dt>Allows</dt><dd>stop · start (each start needs its own card)</dd>\n",
			"<dt>Allows</dt><dd>stop · start (each start needs its own card) · send</dd>\n"+sendWords, 1)
		if got := windowBlock(t, page); got != want {
			t.Errorf("the window card with send:\n got %q\nwant %q", got, want)
		}
		if n := strings.Count(page, "approves nothing"); n != 1 {
			t.Errorf("the words are on the page %d times, want once", n)
		}
		// The words are fixed text: the card stays whole and approvable.
		if !strings.Contains(page, `id="approve"`) || strings.Contains(page, `id="cut"`) {
			t.Error("a card with send is not offered whole for approval")
		}
	})

	t.Run("AnyListWithSend", func(t *testing.T) {
		r, f, s := controlRig(t, openWindowState())
		for _, ops := range [][]string{{"send"}, {"stop", "send"}, {"stop", "start", "send", "interrupt"}} {
			for _, base := range []ControlCard{windowCard(), renewCard()} {
				c := base
				c.Window.Ops = ops
				f.cards[c.ID] = c
				page := r.body(t, "/cards/"+c.ID, s)
				if n := strings.Count(page, sendWords); n != 1 {
					t.Errorf("%s with ops %q: the words are on the page %d times, want once", c.ID, ops, n)
				}
				if i, j := strings.Index(page, "<dt>Allows</dt>"), strings.Index(page, sendWords); i < 0 || j < i {
					t.Errorf("%s with ops %q: the words are not below the operations", c.ID, ops)
				}
			}
		}
	})

	t.Run("AllowsSend", func(t *testing.T) {
		for _, tc := range []struct {
			ops  []string
			want bool
		}{
			{nil, false}, {[]string{}, false}, {[]string{"stop", "start"}, false},
			{[]string{"Send"}, false}, {[]string{"send "}, false}, {[]string{"sends"}, false},
			{[]string{"send"}, true}, {[]string{"stop", "start", "send", "interrupt"}, true},
		} {
			if got := (ControlWindowCard{Ops: tc.ops}).AllowsSend(); got != tc.want {
				t.Errorf("ops %q: AllowsSend %v, want %v", tc.ops, got, tc.want)
			}
		}
	})
}
