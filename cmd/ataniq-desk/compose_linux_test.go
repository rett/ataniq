package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"ataniq/internal/clientapi"
	"ataniq/internal/terminalconsole/leadctl/desk"
)

// composeStart is the worker with a seat window open on the fixture's lead,
// whose status offers send and whose window holds it.
func composeStart(t *testing.T) (*controlFixture, *controlWorker) {
	t.Helper()
	f := newControlPeer(t)
	f.sendOffered, f.sendGranted = true, true
	w := f.worker()
	w.press('w')
	f.approveWorkerWindow(w)
	return f, w
}

// compose opens the compose screen, types text into it as the keyboard
// reader would, and reviews it.
func (w *controlWorker) compose(text string) {
	w.t.Helper()
	w.press('m')
	if w.screen.compose == nil {
		w.t.Fatal("m opened no compose screen:", w.painted())
	}
	if key := w.screen.compose.input([]byte(text)); key != 0 {
		w.t.Fatalf("the text gave the key %#x", key)
	}
	w.press(keyReview)
	if w.screen.confirm.Op != clientapi.OpLeadSend || !w.screen.promptLive() {
		w.t.Fatal("no confirmation of the send:", w.painted())
	}
}

// sends are the lead.send requests the fixture received, decoded.
func (f *controlFixture) sends() []clientapi.LeadSend {
	f.t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []clientapi.LeadSend
	for _, r := range f.requests {
		if r.Op != clientapi.OpLeadSend {
			continue
		}
		s, err := clientapi.DecodeLeadSend(r.Params)
		if err != nil {
			f.t.Fatalf("lead.send params: %v", err)
		}
		out = append(out, s)
	}
	return out
}

// The editor's byte budget is the send request's limit.
func TestDeskComposeMaxBody(t *testing.T) {
	if desk.MaxBodyBytes != clientapi.MaxSendText {
		t.Fatalf("desk.MaxBodyBytes %d, clientapi.MaxSendText %d", desk.MaxBodyBytes, clientapi.MaxSendText)
	}
	full, r := desk.Draft{}.Apply(desk.Paste(strings.Repeat("a", desk.MaxBodyBytes)))
	if r != desk.Accepted || clientapi.CheckSendText(full.Body()) != nil {
		t.Fatalf("a full draft: %q, %v", r, clientapi.CheckSendText(full.Body()))
	}
}

// A send's command ID is a message ID, so that clientapi takes it.
func TestDeskComposeCommandID(t *testing.T) {
	seen := map[string]bool{}
	for range 100 {
		id := sendCommandID()
		if _, err := clientapi.SendHeader(id); err != nil || seen[id] {
			t.Fatalf("command ID %q: %v, seen %v", id, err, seen[id])
		}
		seen[id] = true
	}
}

// The key m is offered only while the open window's status offers send for
// the selected lead and the window holds send. Otherwise it does nothing and
// the footer does not show it.
func TestDeskComposeKey(t *testing.T) {
	for _, tc := range []struct {
		name             string
		offered, granted bool
		open             bool
		want             bool
	}{
		{"offered and held", true, true, true, true},
		{"held, not offered", false, true, true, false},
		{"offered, not held", true, false, true, false},
		{"no open window", true, true, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := newControlPeer(t)
				f.sendOffered, f.sendGranted = tc.offered, tc.granted
				w := f.worker()
				w.press('w')
				if tc.open {
					f.approveWorkerWindow(w)
				}
				if got := w.screen.can(clientapi.OpLeadSend); got != tc.want {
					t.Fatalf("send offered %v, want %v", got, tc.want)
				}
				if got := strings.Contains(w.painted(), "m message"); got != tc.want {
					t.Fatalf("footer shows m %v, want %v: %s", got, tc.want, w.painted())
				}
				before := f.requestIndex()
				w.press('m')
				if (w.screen.compose != nil) != tc.want {
					t.Fatalf("compose screen %v, want %v", w.screen.compose != nil, tc.want)
				}
				f.checkOperations(before)
			})
		})
	}
}

// A window request names send only when the row's status offers it.
func TestDeskComposeWindowRequest(t *testing.T) {
	for _, offered := range []bool{true, false} {
		t.Run(fmt.Sprint("offered ", offered), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := newControlPeer(t)
				f.sendOffered = offered
				w := f.worker()
				w.press('w')
				var params struct{ Ops []string }
				if err := json.Unmarshal(f.operation(clientapi.OpWindowRequest).Params, &params); err != nil {
					t.Fatal(err)
				}
				want := []string{"stop", "start"}
				if offered {
					want = append(want, "send")
				}
				if !slices.Equal(params.Ops, want) {
					t.Fatalf("ops %q, want %q", params.Ops, want)
				}
			})
		})
	}
}

// The confirmation shows the lead, the launch and the whole text the lead
// receives; the request carries the draft's body, and clientapi.SendText of
// the request that is sent is that confirmed text, byte for byte.
func TestDeskComposeSendText(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f, w := composeStart(t)
		w.compose("first line\rq y é\r\x1b[200~pasted\r\nlines\x1b[201~")
		shown := w.screen.send.text
		id := w.screen.send.request.CommandID
		want := "[ataniq-msg id=" + id + " from=ataniq kind=desk]\nfirst line\nq y é\npasted\nlines"
		if shown != want {
			t.Fatalf("confirmed %q, want %q", shown, want)
		}
		page := string(w.screen.paint(30, testCols, time.Now()))
		for _, line := range strings.Split(shown, "\n") {
			if !strings.Contains(page, line) {
				t.Errorf("the confirmation lacks %q", line)
			}
		}
		wantLine := "Send the message above to tools/lead (launch 12·aaaaaa)?"
		if line := w.screen.confirmationLine(); line != wantLine {
			t.Errorf("confirmation line %q, want %q", line, wantLine)
		}
		if len(f.sends()) != 0 {
			t.Fatal("sent before the confirm key")
		}
		w.press('y')
		sent := f.sends()
		if len(sent) != 1 {
			t.Fatalf("%d sends", len(sent))
		}
		text, err := clientapi.SendText(sent[0])
		if err != nil || text != shown {
			t.Fatalf("SendText of the request %q (%v), confirmed %q", text, err, shown)
		}
		if sent[0].CommandID != id || sent[0].Launch != f.row.Launch.ID() || sent[0].WindowEpoch != 7 || sent[0].UncertainID != "" {
			t.Fatalf("sent %v", sent[0])
		}
		if !strings.Contains(w.painted(), "lead.send: sent ("+id+")") || w.screen.draft.Body() != "" {
			t.Fatal("no result, or the draft stayed:", w.painted())
		}
	})
}

// After not sent the draft is kept, and the next try has a new command ID.
func TestDeskComposeNotSent(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f, w := composeStart(t)
		f.mu.Lock()
		f.sendReceipts = []clientapi.LeadReceipt{{Result: "not-done", Reason: clientapi.SendNotReady}}
		f.mu.Unlock()
		w.compose("hello")
		first := w.screen.send.request.CommandID
		w.press('y')
		if !strings.Contains(w.painted(), "not sent: the lead is working or not at its prompt") {
			t.Fatal("missing words:", w.painted())
		}
		w.press('m')
		if d, _, _ := w.screen.compose.state(); d.Body() != "hello" {
			t.Fatalf("draft %q after not sent", d.Body())
		}
		w.press(keyReview)
		second := w.screen.send.request.CommandID
		if second == first || second == "" {
			t.Fatalf("second try has command ID %q, first %q", second, first)
		}
		w.press('y')
		if sent := f.sends(); len(sent) != 2 || sent[1].CommandID != second || sent[1].Text != "hello" {
			t.Fatalf("sends %v", sent)
		}
	})
}

// An uncertain send is said in plain words and kept for its launch; it never
// blocks a stop. The next send's confirmation names it, and the request sets
// UncertainID to it only after the confirm key. A refusal for unsettled says
// an earlier message must be looked at first; a send that reached the holder
// settles the uncertain one. The text appears in no note, receipt or
// diagnostic.
func TestDeskComposeUncertain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f, w := composeStart(t)
		f.mu.Lock()
		f.sendReceipts = []clientapi.LeadReceipt{
			{Result: "uncertain", Reason: "send-unproven"},
			{Result: "not-done", Reason: clientapi.SendUnsettled},
			{Result: "not-done", Reason: clientapi.SendNotReady},
		}
		f.mu.Unlock()
		const secret = "secret words 41"
		w.compose(secret)
		uncertain := w.screen.send.request.CommandID
		w.press('y')
		if !strings.Contains(w.painted(), "lead.send: uncertain: look at the view; it is not sent again") {
			t.Fatal("missing uncertain words:", w.painted())
		}
		if w.screen.draft.Body() != "" || w.screen.pending.uncertainSend(f.row.Target, f.row.Launch.ID()) != uncertain {
			t.Fatal("the uncertain send was not kept for its launch, or its text was kept")
		}
		if !w.screen.can(clientapi.OpLeadStop) || !w.screen.can(clientapi.OpBrakeStop) || !w.screen.can(clientapi.OpLeadSend) {
			t.Fatal("an uncertain send blocks a stop, a brake or the next send:", w.painted())
		}

		w.compose("second")
		if w.screen.send.request.UncertainID != "" || w.screen.send.uncertain != uncertain {
			t.Fatalf("before the confirm key: UncertainID %q, named %q", w.screen.send.request.UncertainID, w.screen.send.uncertain)
		}
		if page := string(w.screen.paint(30, testCols, time.Now())); !strings.Contains(page, "Message "+uncertain+" to this launch is uncertain.") {
			t.Fatal("the confirmation does not name the uncertain message:", page)
		}
		if len(f.sends()) != 1 {
			t.Fatal("sent before the confirm key")
		}
		w.press('y')
		sent := f.sends()
		if len(sent) != 2 || sent[1].UncertainID != uncertain {
			t.Fatalf("after the confirm key: %v", sent)
		}
		const unsettled = "not sent: an earlier message's outcome is uncertain; look at it first"
		if !strings.Contains(w.painted(), unsettled) || w.screen.draft.Body() != "second" {
			t.Fatal("missing unsettled words, or the draft was dropped:", w.painted())
		}
		if got := deskReceiptResult(clientapi.OpLeadSend, clientapi.LeadReceipt{Result: "not-done", Reason: clientapi.SendUnsettled}); got != unsettled {
			t.Fatalf("unsettled words %q", got)
		}
		if w.screen.pending.uncertainSend(f.row.Target, f.row.Launch.ID()) != uncertain {
			t.Fatal("a send the lock refused settled the uncertain one")
		}

		// The next send reaches the holder, which writes nothing: that settles
		// the uncertain send, and the draft stays.
		w.compose("")
		if w.screen.send.uncertain != uncertain {
			t.Fatal("the third confirmation does not name the uncertain send")
		}
		w.press('y')
		sent = f.sends()
		if len(sent) != 3 || sent[2].UncertainID != uncertain || sent[2].Text != "second" {
			t.Fatalf("third send %v", sent)
		}
		if w.screen.pending.count != 0 || !strings.Contains(w.painted(), "not sent: the lead is working") || w.screen.draft.Body() != "second" {
			t.Fatal("the uncertain send was not settled:", w.painted())
		}

		// The text reaches no note, receipt, lookup or diagnostic.
		seen := []string{w.screen.note, w.painted(), fmt.Sprint(w.screen.send)}
		for _, s := range sent {
			lookup, _ := json.Marshal(clientapi.ReceiptLookup{Op: clientapi.OpLeadSend, Command: s.Command()})
			seen = append(seen, string(lookup), fmt.Sprint(s), fmt.Sprintf("%+v", s))
		}
		for _, s := range seen {
			if strings.Contains(s, secret) || strings.Contains(s, "second") {
				t.Fatalf("the text reached %q", s)
			}
		}
	})
}

// A send that is sent settles the uncertain one it names; a new uncertain
// send takes the place of the one it names.
func TestDeskComposeSettled(t *testing.T) {
	for _, next := range []string{"done", "uncertain"} {
		t.Run(next, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f, w := composeStart(t)
				f.mu.Lock()
				f.sendReceipts = []clientapi.LeadReceipt{{Result: "uncertain", Reason: "died"}, {Result: next}}
				f.mu.Unlock()
				w.compose("one")
				first := w.screen.send.request.CommandID
				w.press('y')
				w.compose("two")
				second := w.screen.send.request.CommandID
				w.press('y')
				if sent := f.sends(); len(sent) != 2 || sent[1].UncertainID != first {
					t.Fatalf("sends %v", sent)
				}
				want, count := "", 0
				if next == "uncertain" {
					want, count = second, 1
				}
				if got := w.screen.pending.uncertainSend(f.row.Target, f.row.Launch.ID()); got != want || w.screen.pending.count != count || w.screen.draft.Body() != "" {
					t.Fatalf("kept %q of %d, want %q of %d; draft %q", got, w.screen.pending.count, want, count, w.screen.draft.Body())
				}
			})
		})
	}
}

// An unresolved send's lost reply leaves the diagnostic without the text.
func TestDeskComposeLostReply(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f, w := composeStart(t)
		f.mu.Lock()
		f.dropOp = clientapi.OpLeadSend
		f.mu.Unlock()
		const secret = "lost words 17"
		w.compose(secret)
		id := w.screen.send.request.CommandID
		w.press('y')
		if w.screen.waiting == "" || !strings.Contains(w.painted(), "lead.send: unknown ("+id+")") {
			t.Fatal("missing lost reply:", w.painted())
		}
		w.next()
		if w.screen.draft.Body() != "" || w.screen.compose != nil {
			t.Fatal("the draft crossed the reconnect")
		}
		if w.screen.pending.uncertainSend(f.row.Target, f.row.Launch.ID()) != id {
			t.Fatal("the lost send is not kept for its launch")
		}
		o := deskOutcome{note: w.screen.note, pending: w.screen.pending}
		for _, s := range []string{w.painted(), o.diagnostic()} {
			if strings.Contains(s, secret) {
				t.Fatalf("the text reached %q", s)
			}
		}
		if !strings.Contains(o.diagnostic(), "lead.send: Outcome unknown for command "+id) {
			t.Fatalf("diagnostic %q", o.diagnostic())
		}
	})
}

// A confirmation whose whole text does not fit cannot be confirmed.
func TestDeskComposeFits(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f, w := composeStart(t)
		w.compose(strings.Repeat("line\r", 20) + "end")
		if w.screen.fits(testRows, testCols) || !strings.Contains(w.painted(), "Enlarge terminal to confirm") {
			t.Fatal("a text taller than the pane fits:", w.painted())
		}
		if !w.screen.fits(40, testCols) {
			t.Fatal("the text does not fit 40 rows")
		}
		// Wrapped, one line of the text needs more rows on a narrow screen.
		long := sendPrompt{text: "[ataniq-msg id=a from=ataniq kind=desk]\n" + strings.Repeat("x", 200)}
		if rows := len(long.grid(80).Rows); rows != 4 {
			t.Fatalf("200 cells at 80 columns, with the header: %d rows", rows)
		}
		// A mark the screen leaves out is counted where it can be seen.
		var drawn strings.Builder
		for _, row := range (sendPrompt{text: long.text + "e\u0301"}).grid(80).Rows {
			for _, c := range row {
				drawn.WriteRune(c.Rune)
			}
		}
		if !strings.Contains(drawn.String(), "does not draw: 1.") {
			t.Fatalf("an undrawn mark is not counted: %q", drawn.String())
		}
		w.press('y')
		if len(f.sends()) != 0 {
			t.Fatal("sent a text that did not fit")
		}
	})
}

// The compose screen says that a message approves nothing, and names the
// kinds of character it refuses after a refusal.
func TestDeskComposeScreen(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		_, w := composeStart(t)
		w.press('m')
		c := w.screen.compose
		page := w.painted()
		for _, want := range []string{noApprovalLine, "0 of 3840 bytes", composeHelp, "Message to tools/lead"} {
			if !strings.Contains(page, want) {
				t.Errorf("the compose screen lacks %q: %s", want, page)
			}
		}
		c.input([]byte("\x1b[200~a\tb\x1b[201~"))
		page = w.painted()
		if !strings.Contains(page, string(desk.RefusedCharacter)) || !strings.Contains(page, "controls such as tab and escape") {
			t.Fatal("a refused paste is not explained:", page)
		}
		w.press(keyReview)
		if w.screen.compose == nil || !strings.Contains(w.painted(), emptyDraftNote) {
			t.Fatal("an empty draft was reviewed:", w.painted())
		}
		w.screen.compose.input([]byte("kept"))
		w.press(keyComposeClose)
		if w.screen.compose != nil || w.screen.draft.Body() != "kept" {
			t.Fatal("close did not keep the draft")
		}
		w.press('m')
		if d, _, _ := w.screen.compose.state(); d.Body() != "kept" {
			t.Fatalf("reopened with %q", d.Body())
		}
	})
}

// The confirmation's line names the lead and the launch, and only with an
// open window.
func TestDeskComposeLine(t *testing.T) {
	sel := desk.Selection{Target: "t", Role: "tools/lead", Launch: "launch/12/" + strings.Repeat("a", 32), Epoch: 7}
	if got := (desk.Confirmation{Selection: sel, Op: clientapi.OpLeadSend}).Line(); got != "Send the message above to tools/lead (launch 12·aaaaaa)?" {
		t.Fatalf("line %q", got)
	}
	sel.Epoch = 0
	if got := (desk.Confirmation{Selection: sel, Op: clientapi.OpLeadSend}).Line(); got != "" {
		t.Fatalf("line without a window %q", got)
	}
}

// The compose screen's reader: text and keys, pastes kept whole across reads
// and refused whole, its own keys, and nothing of a paste lost to a sequence.
func TestDeskComposeInput(t *testing.T) {
	body := func(c *composeSession) string { d, _, _ := c.state(); return d.Body() }
	refusal := func(c *composeSession) desk.Refusal { _, r, _ := c.state(); return r }
	for _, tc := range []struct {
		name  string
		reads []string
		want  string
		r     desk.Refusal
		key   byte // the key the last read gives
	}{
		{"typed", []string{"hi q", "y"}, "hi qy", desk.Accepted, 0},
		{"enter and backspace", []string{"ab\rc\x7fd"}, "ab\nd", desk.Accepted, 0},
		{"arrows", []string{"ac", "\x1b[D", "b", "\x1bOH", ">"}, ">abc", desk.Accepted, 0},
		{"delete and end", []string{"abc", "\x1b[1~", "\x1b[3~", "\x1b[4~", "!"}, "bc!", desk.Accepted, 0},
		{"paste", []string{"\x1b[200~one\r\ntwo\rthree\x1b[201~"}, "one\ntwo\nthree", desk.Accepted, 0},
		{"paste across reads", []string{"\x1b[200~pa", "rt\x1b[2", "01~"}, "part", desk.Accepted, 0},
		{"paste with a tab", []string{"x", "\x1b[200~a\tb\x1b[201~"}, "x", desk.RefusedCharacter, 0},
		{"paste with a sequence", []string{"\x1b[200~a\x1b[31mb\x1b[201~"}, "", desk.RefusedCharacter, 0},
		{"paste too long", []string{"\x1b[200~" + strings.Repeat("a", pasteLimit+10) + "\x1b[201~"}, "", desk.RefusedRoom, 0},
		{"typed tab", []string{"\t"}, "", desk.RefusedCharacter, 0},
		{"split character", []string{"\xc3", "\xa9"}, "é", desk.Accepted, 0},
		{"broken character", []string{"\xe2a"}, "", desk.RefusedEncoding, 0},
		{"lone escape", []string{"\x1b", "z"}, "z", desk.Accepted, 0},
		{"modified arrow ignored", []string{"a\x1b[1;5D"}, "a", desk.Accepted, 0},
		{"review stops the read", []string{"ab\x13cd"}, "ab", desk.Accepted, keyReview},
		{"close", []string{"\x18"}, "", desk.Accepted, keyComposeClose},
		{"quit", []string{"\x03"}, "", desk.Accepted, 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := newComposeSession(desk.Draft{})
			var key byte
			for _, r := range tc.reads {
				key = c.input([]byte(r))
			}
			if body(c) != tc.want || refusal(c) != tc.r || key != tc.key {
				t.Fatalf("draft %q, refusal %q, key %#x; want %q, %q, %#x", body(c), refusal(c), key, tc.want, tc.r, tc.key)
			}
		})
	}
}

// The terminal hands the compose screen every byte, a paste among them, also
// those an input flush reads, and gives back single keys after it.
func TestDeskComposeTerminal(t *testing.T) {
	master, input := openPty(t)
	restore, err := makeRaw(input)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(restore)
	var term deskTerminal
	term.keyboard(input)
	c := newComposeSession(desk.Draft{})
	write := func(s string) {
		t.Helper()
		if _, err := master.WriteString(s); err != nil {
			t.Fatal(err)
		}
		waitFor(t, "queued input", func() bool { n, _ := term.queued(); return n > 0 })
	}
	read := func() keyMsg {
		t.Helper()
		return term.readKey(term.painted.Load(), make([]byte, 256))
	}
	if err := term.publishPaint(inputPrompt{compose: c}); err != nil {
		t.Fatal(err)
	}
	write("hello")
	if k := read(); k.err != nil || k.data != nil {
		t.Fatalf("typed text gave %q, %v", k.data, k.err)
	}
	// A repaint of the same screen flushes input into the draft, a paste
	// that is not finished among it.
	write("\x1b[200~ab")
	if err := term.publishPaint(inputPrompt{compose: c}); err != nil {
		t.Fatal(err)
	}
	write("c\x1b[201~")
	read()
	if d, r, _ := c.state(); d.Body() != "helloabc" || r != desk.Accepted {
		t.Fatalf("draft %q, %q", d.Body(), r)
	}
	write("\x13")
	if k := read(); string(k.data) != "\x13" {
		t.Fatalf("review key gave %q", k.data)
	}
	if err := term.publishPaint(inputPrompt{}); err != nil {
		t.Fatal(err)
	}
	write("y")
	if k := read(); string(k.data) != "y" {
		t.Fatalf("after the compose screen y gave %q", k.data)
	}
	if d, _, _ := c.state(); d.Body() != "helloabc" {
		t.Fatalf("the closed screen took %q", d.Body())
	}
}

// At the terminal: m, typing and a paste, the review key, a y that comes
// before the prompt's wait is over and does nothing, and the y that sends.
func TestDeskComposeAtTerminal(t *testing.T) {
	f := newControlPeer(t)
	f.sendOffered, f.sendGranted = true, true
	f.startTerminal()
	f.open()
	f.sees(testRows, "m message")
	f.key("m")
	f.sees(testRows, composeHelp)
	f.sees(4, noApprovalLine)
	f.key("hello\r")
	f.key("\x1b[200~two\r\nthree\x1b[201~")
	f.sees(7, "three")
	f.key(string(rune(keyReview)))
	// The terminal has published the confirmation as its prompt: a y now is
	// read at the prompt, within its first 600 ms, which the fake clock holds.
	var prompt *confirmationGeneration
	waitFor(t, "the published prompt", func() bool { prompt = f.terminal.publishedPrompt(); return prompt != nil })
	f.key("y")
	waitFor(t, "the early y read", func() bool { n, err := f.terminal.queued(); return err == nil && n == 0 })
	for range 50 {
		if len(f.sends()) != 0 {
			t.Fatal("a y within the prompt's wait sent the message")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if prompt.cancelled.Load() || f.terminal.publishedPrompt() != prompt {
		t.Fatal("the early y ended the prompt")
	}
	f.sees(testRows-1, "Send the message above to tools/lead")
	f.key("y")
	waitFor(t, "the send", func() bool { return len(f.sends()) == 1 })
	sent := f.sends()[0]
	text, err := clientapi.SendText(sent)
	if err != nil || text != "[ataniq-msg id="+sent.CommandID+" from=ataniq kind=desk]\nhello\ntwo\nthree" {
		t.Fatalf("sent %q, %v", text, err)
	}
	f.sees(testRows-2, "lead.send: sent")
	if len(f.sends()) != 1 {
		t.Fatal("the message was sent more than once")
	}
}

// publishedPrompt is the confirmation the terminal has published as its
// prompt, if any.
func (t *deskTerminal) publishedPrompt() *confirmationGeneration {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.prompt.generation
}

// admitRPC answers every submitted lead command with an admitted receipt of
// result.
type admitRPC struct{ result string }

func (admitRPC) Hello(context.Context) (clientapi.ManagedHelloResult, error) {
	return clientapi.ManagedHelloResult{}, errors.New("not here")
}

func (admitRPC) Directory(context.Context, clientapi.TargetCapabilities) (clientapi.DirectoryListResult, error) {
	return clientapi.DirectoryListResult{}, errors.New("not here")
}

func (a admitRPC) Call(_ context.Context, _, _ string, params, result any) error {
	cmd, ok := params.(clientapi.LeadCommand)
	if !ok {
		return errors.New("not a lead command")
	}
	raw, err := json.Marshal(clientapi.Admitted{CommandID: cmd.CommandID, Admission: "adm", Receipt: clientapi.LeadReceipt{Result: a.result}})
	*result.(*json.RawMessage) = raw
	return err
}

// Unresolved sends leave room for a stop: with maxSends of them x is offered
// and its ID is added, and m is not. A full table offers neither x nor m,
// a submit adds nothing, and add itself refuses.
func TestDeskComposeTableRoom(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		_, w := composeStart(t)
		s := w.screen.deskState
		sel := s.selection()
		for range maxSends {
			if !s.pending.add(pendingCommand{sel.Target, clientapi.ReceiptLookup{Op: clientapi.OpLeadSend,
				Command: clientapi.LeadCommand{CommandID: freshID(), Launch: sel.Launch}}, "uncertain"}) {
				t.Fatal("no room for a send")
			}
		}
		if s.can(clientapi.OpLeadSend) || !s.can(clientapi.OpLeadStop) || !s.can(clientapi.OpBrakeStop) {
			t.Fatalf("with %d unresolved sends: send %v, stop %v, brake %v", maxSends,
				s.can(clientapi.OpLeadSend), s.can(clientapi.OpLeadStop), s.can(clientapi.OpBrakeStop))
		}
		stop := func() desk.Confirmation {
			s.generation = new(confirmationGeneration)
			s.generation.rootExpires = s.root.ExpiresAt
			s.confirm = desk.Confirmation{Selection: s.selectionFor(clientapi.OpLeadStop), Op: clientapi.OpLeadStop}
			return s.confirm
		}
		var outcome string
		if err := s.submit(t.Context(), admitRPC{"uncertain"}, stop(), &outcome); err != nil {
			t.Fatal(err)
		}
		if s.pending.count != maxSends+1 || s.pending.items[maxSends].Op != clientapi.OpLeadStop {
			t.Fatalf("the stop was not kept: %d unresolved", s.pending.count)
		}
		// A brake of another target fills the table.
		if !s.pending.add(pendingCommand{freshID(), clientapi.ReceiptLookup{Op: clientapi.OpBrakeStop,
			Command: clientapi.LeadCommand{CommandID: freshID()}}, "unknown"}) || !s.pending.full() {
			t.Fatal("the table is not full")
		}
		for _, op := range []string{clientapi.OpLeadStop, clientapi.OpLeadStart, clientapi.OpLeadSend, clientapi.OpBrakeStop} {
			if s.can(op) {
				t.Errorf("a full table offers %s", op)
			}
		}
		before := s.pending
		if err := s.submit(t.Context(), admitRPC{"done"}, stop(), &outcome); err != nil || s.pending != before ||
			s.note != "Selection or permission changed. Action cancelled." {
			t.Fatalf("a submit at a full table: %v, %d unresolved, note %q", err, s.pending.count, s.note)
		}
		if s.pending.add(pendingCommand{}) || s.pending != before {
			t.Fatal("add took a ninth command")
		}
	})
}

// The compose screen keeps its line on what a message is whole, and the way
// to leave, down to the narrowest frame.
func TestDeskComposeNarrow(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		_, w := composeStart(t)
		w.press('m')
		for _, cols := range []int{24, 40} {
			var rows []string
			for _, row := range w.screen.compose.grid(12, cols).Rows {
				var b strings.Builder
				for _, c := range row {
					b.WriteRune(c.Rune)
				}
				if b.Len() > cols {
					t.Errorf("%d columns: row %q is too wide", cols, b.String())
				}
				rows = append(rows, b.String())
			}
			if !strings.HasPrefix(strings.Join(rows, " "), noApprovalLine) {
				t.Errorf("%d columns: %q", cols, rows)
			}
		}
		for _, cols := range []int{24, 40, 44, 45, 60, 80} {
			for _, missed := range []bool{false, true} {
				s := *w.screen
				s.missed = missed
				help := composeHelpFor(cols)
				if missed {
					help = composeMissedFor(cols)
				}
				if page := string(s.paint(12, cols, time.Now())); !strings.Contains(help, "^C quit") || len(help) > cols || !strings.Contains(page, help) {
					t.Errorf("%d columns, missed %v: footer %q", cols, missed, help)
				}
				if missed && cols >= 45 && !strings.HasPrefix(help, missedNote+"   ") {
					t.Errorf("%d columns: the missed note is not shown: %q", cols, help)
				}
				if missed && cols < 45 && help != composeMissedNarrow {
					t.Errorf("%d columns: missed footer %q", cols, help)
				}
			}
		}
		s := *w.screen
		s.missed = true
		if page := string(s.paint(12, 60, time.Now())); !strings.Contains(page, missedNote+"   "+composeHelpShort) {
			t.Errorf("60 columns: no missed note: %q", page)
		}
	})
}

// On a low frame the sentence on what a message is leaves a row for the
// draft's cursor.
func TestDeskComposeLowFrame(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		_, w := composeStart(t)
		w.press('m')
		w.screen.compose.input([]byte("zq"))
		for _, size := range [][2]int{{11, 40}, {12, 24}} {
			rows, cols := size[0], size[1]
			if page := string(w.screen.paint(rows, cols, time.Now())); !strings.Contains(page, "zq") || !strings.Contains(page, "Nothing") {
				t.Errorf("%dx%d: the draft's cursor row is not on screen: %q", cols, rows, page)
			}
		}
		for _, cols := range []int{24, 40} {
			for paneRows := 1; paneRows <= 4; paneRows++ {
				g := w.screen.compose.grid(paneRows, cols)
				if len(g.Rows) > paneRows {
					t.Errorf("%d rows at %d columns: %d rows", paneRows, cols, len(g.Rows))
				}
				var first strings.Builder
				for _, c := range g.Rows[0] {
					first.WriteRune(c.Rune)
				}
				if !strings.HasPrefix(first.String(), "Nothing here") {
					t.Errorf("%d rows at %d columns: first row %q", paneRows, cols, first.String())
				}
				if paneRows >= 2 {
					var last strings.Builder
					for _, c := range g.Rows[len(g.Rows)-1] {
						last.WriteRune(c.Rune)
					}
					if !strings.Contains(last.String(), "zq") {
						t.Errorf("%d rows at %d columns: last row %q is not the draft's", paneRows, cols, last.String())
					}
				}
			}
		}
	})
}

// A paste cut off when the screen was left is not joined to a later one.
func TestDeskComposeEnter(t *testing.T) {
	c := newComposeSession(desk.Draft{})
	c.enter(false)
	c.input([]byte("\x1b[200~cut"))
	c.enter(false)
	c.input([]byte("x"))
	c.input([]byte("\x1b[200~ab"))
	c.enter(true)
	c.input([]byte("cd\x1b[201~"))
	c.input([]byte("\x1b["))
	c.enter(false)
	c.input([]byte("A"))
	if d, r, _ := c.state(); d.Body() != "xcdA" || r != desk.Accepted {
		t.Fatalf("draft %q, %q", d.Body(), r)
	}
}
