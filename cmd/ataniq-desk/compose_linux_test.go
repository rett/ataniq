package main

import (
	"bytes"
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
	"ataniq/internal/terminalconsole/deskgrid"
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
	// An empty queue does not prove that the y was read: it may not have come.
	early := make(chan struct{})
	f.terminal.mu.Lock()
	read := f.terminal.read
	f.terminal.read = func(buf []byte) (int, error) { // called under mu
		n, err := read(buf)
		if bytes.IndexByte(buf[:max(n, 0)], 'y') >= 0 {
			f.terminal.read = read
			close(early)
		}
		return n, err
	}
	f.terminal.mu.Unlock()
	f.key("y")
	select {
	case <-early:
	case <-time.After(5 * time.Second):
		t.Fatal("the terminal did not read the early y")
	}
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

// A full table and a table without room for a send each withhold m alone.
// Every full table also blocks a send, so no table shows the first guard.
func TestDeskComposeOfferGuards(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		_, w := composeStart(t)
		for name, tc := range map[string]struct {
			full, blocked, send, stop bool
		}{
			"room":        {send: true, stop: true},
			"TableFull":   {full: true},
			"SendBlocked": {blocked: true, stop: true},
		} {
			in := w.screen.viewInput(time.Now())
			in.TableFull, in.SendBlocked = tc.full, tc.blocked
			if ops := deriveView(in).Ops; ops.Send != tc.send || ops.Stop != tc.stop {
				t.Errorf("%s: send %v, stop %v", name, ops.Send, ops.Stop)
			}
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
		// The narrow footer of each note, and the first width with room for a help.
		narrow := map[keyNote]string{keyMissed: composeMissedNarrow, keyWaits: composeWaitsNarrow}
		room := map[keyNote]int{keyMissed: 45, keyWaits: 31}
		for _, cols := range []int{24, 30, 31, 40, 44, 45, 60, 80} {
			for _, note := range []keyNote{noKeyNote, keyMissed, keyWaits} {
				s := *w.screen
				s.missed = note
				help := composeHelpFor(cols)
				if note != noKeyNote {
					help = composeNotedFor(cols, note)
				}
				if page := string(s.paint(12, cols, time.Now())); !strings.Contains(help, "^C quit") || len(help) > cols || !strings.Contains(page, help) {
					t.Errorf("%d columns, note %v: footer %q", cols, note, help)
				}
				if note != noKeyNote && cols >= room[note] && !strings.HasPrefix(help, note.words()+"   ") {
					t.Errorf("%d columns: the note %v is not shown: %q", cols, note, help)
				}
				if note != noKeyNote && cols < room[note] && help != narrow[note] {
					t.Errorf("%d columns: footer %q with the note %v", cols, help, note)
				}
			}
		}
		s := *w.screen
		s.missed = keyMissed
		if page := string(s.paint(12, 60, time.Now())); !strings.Contains(page, missedNote+"   "+composeHelpShort) {
			t.Errorf("60 columns: no missed note: %q", page)
		}
	})
}

// While a paste is open every key goes into it, Ctrl-C too, so the footer names
// no key and shows no note on one. After the paste the usual footer is back.
func TestDeskComposePastingFooter(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		_, w := composeStart(t)
		w.press('m')
		c := w.screen.compose
		check := func(when string, want func(cols int, note keyNote) string) {
			t.Helper()
			for _, cols := range []int{24, 37, 38, 40, 80} {
				for _, note := range []keyNote{noKeyNote, keyMissed, keyWaits} {
					s := *w.screen
					s.missed = note
					if got := s.painted(12, cols)[11]; got != want(cols, note) {
						t.Errorf("%s, %d columns, note %v: footer %q, want %q", when, cols, note, got, want(cols, note))
					}
				}
			}
		}
		usual := func(cols int, note keyNote) string {
			if note != noKeyNote {
				return composeNotedFor(cols, note)
			}
			return composeHelpFor(cols)
		}
		check("before", usual)
		if key := c.input([]byte("\x1b[200~ab\x03")); key != 0 {
			t.Fatalf("the open paste gave the key %#x", key)
		}
		check("open", func(cols int, _ keyNote) string {
			if cols < 38 {
				return "Pasting"
			}
			return "Pasting: every key goes into the paste"
		})
		c.input([]byte("\x1b[201~"))
		check("after", usual)
	})
}

// The confirmation marks the blank cells at the end of a line, which nobody could
// see otherwise. The editor does not, and the rows and the text sent stay the same.
func TestDeskComposeTrailingSpaces(t *testing.T) {
	// marks draws rows with # for each reversed cell and _ for each other space,
	// without the runes that have no cell, which the screen does not draw.
	marks := func(rows [][]deskgrid.Cell) string {
		var lines []string
		for _, row := range rows {
			var b strings.Builder
			for _, c := range row {
				switch {
				case deskgrid.RuneWidth(c.Rune) == 0:
				case c.Attrs&deskgrid.Reverse != 0:
					b.WriteRune('#')
				case c.Rune == ' ':
					b.WriteRune('_')
				default:
					b.WriteRune(c.Rune)
				}
			}
			lines = append(lines, b.String())
		}
		return strings.Join(lines, "\n")
	}
	// Eight cells of text fit on a row of ten.
	text := "a b\nend  \n   \n\n  in\nabcdefg   \n12345678 9"
	plain := "#_a_b\n#_end__\n#____\n#_\n#___in\n#_abcdefg_\n____\n#_12345678\n___9"
	want := "#_a_b\n#_end##\n#_###\n#_\n#___in\n#_abcdefg#\n__##\n#_12345678\n___9"
	if got := marks(sendPrompt{text: text}.grid(10).Rows); got != want {
		t.Errorf("the confirmation draws\n%s\nwant\n%s", got, want)
	}
	draft, _ := desk.Draft{}.Apply(desk.Paste(text))
	// The editor's cursor is the one other reversed cell, after the last 9.
	if got := marks(newComposeSession(draft).grid(20, 10).Rows); !strings.HasSuffix(got, "\n"+plain+"#") {
		t.Errorf("the editor draws\n%s\nwant at its end\n%s#", got, plain)
	}
	// Spaces before a mark that is not drawn, and the other blank cells.
	for text, want := range map[string]string{
		"abc   \u0301":      "#_abc###",
		"abc\u2800":         "#_abc#",
		"abc\U00013441":     "#_abc#",
		"abc\U00013442":     "#_abc#",
		"abc\U0001d159":     "#_abc#",
		"abc \u2800\u0301 ": "#_abc###",
		"a \u2800b":         "#_a_\u2800b",
		"abc\u0301":         "#_abc",
	} {
		if draft, refusal := (desk.Draft{}).Apply(desk.Paste(text)); refusal != "" || draft.Body() != text {
			t.Errorf("the draft does not take %q: %q", text, refusal)
		}
		// A line above the text can say how many marks are not drawn.
		if got := marks(sendPrompt{text: text}.grid(10).Rows); !strings.HasSuffix("\n"+got, "\n"+want) {
			t.Errorf("the confirmation draws %q as %q, want %q", text, got, want)
		}
	}
	// A marked cell moves neither a cell nor the cursor's row.
	lines := strings.Split(text, "\n")
	for line := range lines {
		for off := range len(lines[line]) + 1 {
			rows, at := textRows(lines, 10, line, off, false)
			marked, markedAt := textRows(lines, 10, line, off, true)
			if len(marked) != len(rows) || markedAt != at || at < 0 {
				t.Fatalf("cursor %d,%d: %d rows, at %d, marked %d rows, at %d", line, off, len(rows), at, len(marked), markedAt)
			}
		}
	}
	synctest.Test(t, func(t *testing.T) {
		f, w := composeStart(t)
		w.compose("x  \r  ")
		if page := string(w.screen.paint(30, testCols, time.Now())); !strings.Contains(page, " x\x1b[0;7m  \x1b[0m") {
			t.Fatal("the spaces are not marked on the confirmation:", page)
		}
		w.press('y')
		if sent := f.sends(); len(sent) != 1 || sent[0].Text != "x  \n  " {
			t.Fatalf("sent %q", sent[0].Text)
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

// unresolved is a command whose outcome the desk does not know.
func unresolved(op, target, launch string) pendingCommand {
	return pendingCommand{target, clientapi.ReceiptLookup{Op: op,
		Command: clientapi.LeadCommand{CommandID: freshID(), Launch: launch}}, "unknown"}
}

// workerHolding is a worker whose earlier connection left items unresolved,
// with the cursor on one of them. Its first screen is from before any tick.
func (f *controlFixture) workerHolding(cursor int, items ...pendingCommand) *controlWorker {
	f.t.Helper()
	w := &controlWorker{t: f.t, updates: make(chan *deskScreen), keys: make(chan deskKey)}
	for _, it := range items {
		w.outcome.pending.add(it)
	}
	w.outcome.pending.cursor = cursor
	conn, _ := f.dial()
	f.client = conn
	ctx, cancel := context.WithCancel(f.t.Context())
	done := make(chan error, 1)
	w.cancel, w.done, f.views = cancel, done, testViews()
	go func() { done <- w.outcome.manageDesk(ctx, conn, f.dial, f.views, w.updates, w.keys) }()
	f.t.Cleanup(w.end)
	w.next()
	return w
}

// end stops the worker, which then has handed back its outcome.
func (w *controlWorker) end() {
	w.cancel()
	if w.stopped {
		return
	}
	w.stopped = true
	if err := <-w.done; err != nil {
		w.t.Error(err)
	}
}

func launchOf(epoch uint64, intent string) *clientapi.DirectoryLaunch {
	return &clientapi.DirectoryLaunch{Epoch: epoch, Intent: strings.Repeat(intent, 32)}
}

// Six messages of a launch withhold m. Once the lead has a newer launch they
// are dropped with a note, and m is offered in a new window.
func TestDeskComposeEndedLaunchFreesRoom(t *testing.T) {
	t.Run("m is offered again", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			f := newControlPeer(t)
			f.steady = time.Now()
			f.sendOffered, f.sendGranted = true, true
			var items []pendingCommand
			for range maxSends {
				items = append(items, unresolved(clientapi.OpLeadSend, f.row.Target, f.row.Launch.ID()))
			}
			w := f.workerHolding(0, items...)
			w.press('w')
			f.approveWorkerWindow(w)
			if w.screen.can(clientapi.OpLeadSend) || !w.screen.can(clientapi.OpLeadStop) {
				t.Fatal("six messages do not withhold m alone:", w.painted())
			}
			f.set(func() { f.row.Launch, f.epoch = launchOf(13, "b"), 0 })
			w.next()
			if page := w.painted(); w.screen.pending.count != 0 || !strings.Contains(page, "arrival of 6 unknown") {
				t.Fatalf("%d unresolved: %s", w.screen.pending.count, page)
			}
			w.press('w')
			f.approveWorkerWindow(w)
			if !w.screen.can(clientapi.OpLeadSend) || !strings.Contains(w.painted(), "m message") {
				t.Fatal("m is not offered for the new launch:", w.painted())
			}
			f.checkOperations(0, clientapi.OpWindowRequest, clientapi.OpWindowRequest)
		})
	})
	// Another read showed the newer launch. The tick then only drops.
	t.Run("the drop alone publishes", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			f := newControlPeer(t)
			f.steady = time.Now()
			other := addOtherLead(f)
			w := f.workerHolding(0, unresolved(clientapi.OpLeadSend, other.Target, other.Launch.ID()))
			w.next() // the first tick still publishes
			f.set(func() { f.others[0].Launch = launchOf(15, "d") })
			w.press('w')
			shown := w.screen
			if shown.pending.count != 1 || shown.rows[1].Launch.Epoch != 15 {
				t.Fatalf("%d unresolved, rows %+v", shown.pending.count, shown.rows)
			}
			start := time.Now()
			w.next()
			if after := time.Since(start); after > f.views.refreshEvery {
				t.Errorf("published after %v, not by the tick that dropped", after)
			}
			rest := *w.screen
			rest.note, rest.result, rest.pending = shown.note, shown.result, shown.pending
			if w.screen.pending.count != 0 || !strings.Contains(w.painted(), "launch ended") || !rest.unchanged(shown) {
				t.Fatalf("%d unresolved, nothing else changed: %v", w.screen.pending.count, rest.unchanged(shown))
			}
		})
	})
}

// A drop waits while the screen has another note, which can be the only word on
// a settled command. It goes on once a key has cleared that note.
func TestDeskComposeEndedLaunchKeepsNote(t *testing.T) {
	stays := func(w *controlWorker, words string) {
		w.t.Helper()
		for range 3 {
			w.next()
			if w.screen.pending.count != 1 || !strings.Contains(w.painted(), words) {
				w.t.Fatalf("%d unresolved, want %q: %s", w.screen.pending.count, words, w.painted())
			}
		}
	}
	follows := func(w *controlWorker, id string) {
		w.t.Helper()
		w.next()
		if w.screen.pending.count != 0 || !strings.Contains(w.painted(), "launch ended ("+id+")") {
			w.t.Fatalf("%d unresolved after the note was cleared: %s", w.screen.pending.count, w.painted())
		}
	}
	// The refused start itself made the higher epoch.
	t.Run("refused start", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			f := newControlPeer(t)
			send := unresolved(clientapi.OpLeadSend, f.row.Target, f.row.Launch.ID())
			w := f.workerHolding(0, send)
			w.press('w')
			f.approveWorkerWindow(w)
			w.press('s')
			f.set(func() { f.pending, f.approved, f.leadResult = "", true, "uncertain" })
			w.next()
			w.press('s')
			w.press('y')
			start := w.screen.pending.current()
			f.set(func() {
				f.lookupReply = clientapi.Admitted{CommandID: start.Command.CommandID, Admission: "adm",
					Receipt: clientapi.LeadReceipt{Result: "not-done", Reason: "holder-preflight-refused-launch-dir"}}
			})
			w.press('r')
			refusal := "lead.start: refused: launch-dir (" + start.Command.CommandID + ")"
			f.set(func() { f.row.Launch, f.epoch, f.approved = launchOf(13, "b"), 0, false })
			stays(w, refusal)
			f.set(func() { f.parent.Close() })
			for w.next(); w.screen.waiting == ""; w.next() {
			}
			stays(w, refusal) // the outcome kept it too
			w.press('n')
			follows(w, send.Command.CommandID)
		})
	})
	// n has no other command to show here, and r gets no answer. m clears the note.
	t.Run("no receipt", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			f := newControlPeer(t)
			f.sendOffered, f.sendGranted = true, true
			send := unresolved(clientapi.OpLeadSend, f.row.Target, f.row.Launch.ID())
			w := f.workerHolding(0, send)
			f.set(func() { f.refuseOp = clientapi.OpReceiptLookup })
			w.press('r')
			f.set(func() { f.row.Launch = launchOf(13, "b") })
			w.press('n')
			stays(w, "Receipt unavailable.")
			w.press('w')
			f.approveWorkerWindow(w)
			stays(w, "Receipt unavailable.")
			w.press('m')
			follows(w, send.Command.CommandID)
			if w.screen.compose == nil {
				t.Error("the drop closed the compose screen")
			}
		})
	})
	// The note of a drop is no such word: the next drop takes its place.
	t.Run("another drop", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			f := newControlPeer(t)
			other := addOtherLead(f)
			first := unresolved(clientapi.OpLeadSend, f.row.Target, f.row.Launch.ID())
			second := unresolved(clientapi.OpLeadSend, other.Target, other.Launch.ID())
			f.row.Launch = launchOf(13, "b")
			w := f.workerHolding(0, first, second)
			w.next()
			if !strings.Contains(w.painted(), first.Command.CommandID) {
				t.Fatal("no first drop:", w.painted())
			}
			f.set(func() { f.others[0].Launch = launchOf(15, "d") })
			follows(w, second.Command.CommandID)
			w.end()
			if got, want := w.outcome.diagnostic(), droppedSend(first.Command.CommandID)+"\n"+droppedSend(second.Command.CommandID); got != want {
				t.Errorf("exit diagnostic %q, want %q", got, want)
			}
		})
	})
}

// Only a fresh row of the same lead with a launch of a higher epoch proves that
// the launch of a message has ended. Other commands stay in any case.
func TestDeskComposeEndedLaunchNeedsProof(t *testing.T) {
	for name, tc := range map[string]struct {
		world  func(*controlFixture)
		launch string   // of the commands, the fixture's epoch 12 when empty
		ops    []string // lead.send when empty
		drops  bool
	}{
		"newer launch": {world: func(f *controlFixture) { f.row.Launch = launchOf(13, "b") }, drops: true},
		"no row":       {world: func(f *controlFixture) { f.noRows = true }},
		"stale row": {world: func(f *controlFixture) {
			f.row.Launch, f.row.Stale, f.row.StaleReason = launchOf(13, "b"), true, "no-snapshot"
		}},
		"no launch":     {world: func(f *controlFixture) { f.row.Launch = nil }},
		"same launch":   {world: func(*controlFixture) {}},
		"same epoch":    {world: func(f *controlFixture) { f.row.Launch = launchOf(12, "b") }},
		"lower epoch":   {world: func(f *controlFixture) { f.row.Launch = launchOf(11, "b") }},
		"another lead":  {world: func(f *controlFixture) { addOtherLead(f) }}, // at epoch 14
		"unreadable ID": {world: func(f *controlFixture) { f.row.Launch = launchOf(13, "b") }, launch: "launch/012/" + strings.Repeat("a", 32)},
		"other commands": {world: func(f *controlFixture) { f.row.Launch = launchOf(13, "b") },
			ops: []string{clientapi.OpLeadStop, clientapi.OpLeadStart, clientapi.OpBrakeStop}},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := newControlPeer(t)
				if tc.launch == "" {
					tc.launch = f.row.Launch.ID()
				}
				if tc.ops == nil {
					tc.ops = []string{clientapi.OpLeadSend}
				}
				var items []pendingCommand
				for _, op := range tc.ops {
					items = append(items, unresolved(op, f.row.Target, tc.launch))
				}
				tc.world(f)
				w := f.workerHolding(0, items...)
				before := w.screen.pending
				for range 3 {
					w.next()
				}
				if dropped := w.screen.pending.count == 0; dropped != tc.drops || (!dropped && (w.screen.pending != before || w.screen.note != "")) {
					t.Fatalf("%d of %d unresolved, note %q", w.screen.pending.count, len(items), w.screen.note)
				}
				f.checkOperations(0)
			})
		})
	}
}

// After a drop no command is shown, wherever the cursor was: r reads nothing,
// and n goes through the commands that remain, in their order.
func TestDeskComposeEndedLaunchCursor(t *testing.T) {
	for cursor := range 5 {
		t.Run(fmt.Sprint("cursor ", cursor), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := newControlPeer(t)
				other := addOtherLead(f)
				ended := func() pendingCommand { return unresolved(clientapi.OpLeadSend, f.row.Target, f.row.Launch.ID()) }
				live := func() pendingCommand {
					return unresolved(clientapi.OpLeadSend, other.Target, other.Launch.ID())
				}
				items := []pendingCommand{live(), ended(), live(), ended(), live()}
				kept := []pendingCommand{items[0], items[2], items[4]}
				f.row.Launch = launchOf(13, "b")
				w := f.workerHolding(cursor, items...)
				if w.screen.pending.current() != items[cursor] {
					t.Fatal("the first screen does not show the command at the cursor")
				}
				w.next()
				p := w.screen.pending
				if !slices.Equal(p.items[:p.count], kept) || p.cursor != p.count {
					t.Fatalf("%d unresolved, cursor %d", p.count, p.cursor)
				}
				w.press('r')
				f.checkOperations(0)
				for _, want := range append(kept, kept[0]) {
					w.press('n')
					if got := w.screen.pending.current(); got != want {
						t.Fatalf("n shows %q, want %q", got.Command.CommandID, want.Command.CommandID)
					}
				}
			})
		})
	}
}

// The note names the only or the newest dropped message whole, also on a narrow
// screen and after a lost connection. The exit names all, then what remains.
func TestDeskComposeEndedLaunchNote(t *testing.T) {
	for n, words := range map[int]string{1: "lead.send: arrival unknown, launch ended", 3: "lead.send: arrival of 3 unknown, launch ended"} {
		t.Run(fmt.Sprint(n, " dropped"), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := newControlPeer(t)
				stop := unresolved(clientapi.OpLeadStop, f.row.Target, f.row.Launch.ID())
				items := []pendingCommand{stop}
				for range n {
					items = append(items, unresolved(clientapi.OpLeadSend, f.row.Target, f.row.Launch.ID()))
				}
				newest := items[n].Command.CommandID
				f.row.Launch = launchOf(13, "b")
				w := f.workerHolding(0, items...)
				w.next()
				if !strings.Contains(w.painted(), words+" ("+newest+")") {
					t.Fatal("no note:", w.painted())
				}
				// The words take one row, with the operation's group left out if
				// they would not fit, and the ID has the next.
				rows := w.screen.painted(testRows, 40)
				if at := slices.Index(rows, newest); at < 1 || !strings.HasSuffix(words, rows[at-1]) || !strings.HasPrefix(rows[at-1], "lead.send: ") && !strings.HasPrefix(rows[at-1], "send: ") {
					t.Errorf("at 40 columns the words or the ID are not whole on a row: %q", rows)
				}
				f.set(func() { f.parent.Close() })
				for w.next(); w.screen.waiting == ""; w.next() {
				}
				for range 2 { // the waiting screen and the new connection's first
					if !strings.Contains(w.painted(), newest) {
						t.Error("the lost connection took the note:", w.painted())
					}
					w.next()
				}
				w.end()
				var want strings.Builder
				for _, it := range items[1:] {
					fmt.Fprintf(&want, "lead.send: arrival unknown, launch ended (%s)\n", it.Command.CommandID)
				}
				want.WriteString("lead.stop: Outcome unknown for command " + stop.Command.CommandID)
				if got := w.outcome.diagnostic(); got != want.String() {
					t.Errorf("exit diagnostic %q, want %q", got, want.String())
				}
			})
		})
	}
	// The terminal takes no screen any more: the worker ends while it waits to
	// publish the drop.
	t.Run("never published", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			f := newControlPeer(t)
			send := unresolved(clientapi.OpLeadSend, f.row.Target, f.row.Launch.ID())
			w := f.workerHolding(0, send)
			f.set(func() { f.row.Launch = launchOf(13, "b") })
			time.Sleep(2 * f.views.refreshEvery)
			synctest.Wait()
			w.end()
			if w.screen.pending.count != 1 || w.screen.note != "" {
				t.Fatalf("the drop was on a screen: %d unresolved, note %q", w.screen.pending.count, w.screen.note)
			}
			if got, want := w.outcome.diagnostic(), droppedSend(send.Command.CommandID); got != want {
				t.Errorf("exit diagnostic %q, want %q", got, want)
			}
		})
	})
	// The oldest go beyond the bound.
	t.Run("bound", func(t *testing.T) {
		row := newControlFixture(t).row
		var o deskOutcome
		var want []string
		for range maxDropped + 3 {
			s := deskState{rows: []clientapi.DirectoryRow{row}}
			it := unresolved(clientapi.OpLeadSend, row.Target, launchOf(1, "a").ID())
			s.pending.add(it)
			s.dropEndedSends(&o)
			want = append(want, droppedSend(it.Command.CommandID))
		}
		if got := strings.Split(o.diagnostic(), "\n"); !slices.Equal(got, want[3:]) {
			t.Errorf("%d lines at the exit, want the newest %d in order", len(got), maxDropped)
		}
	})
}

// sendRPC answers every send with receipt, or with err when it is set, and
// keeps the requests.
type sendRPC struct {
	admitRPC
	receipt clientapi.LeadReceipt
	err     error
	sent    []clientapi.LeadSend
}

func (r *sendRPC) Call(_ context.Context, _, _ string, params, result any) error {
	s, ok := params.(clientapi.LeadSend)
	if !ok {
		return errors.New("not a send")
	}
	r.sent = append(r.sent, s)
	if r.err != nil {
		return r.err
	}
	raw, err := json.Marshal(clientapi.Admitted{CommandID: s.CommandID, Admission: "adm", Receipt: r.receipt})
	*result.(*json.RawMessage) = raw
	return err
}

// sendTo confirms and submits a message to a launch. It returns the request.
func (r *sendRPC) sendTo(t *testing.T, s *deskState, target, launch string) (clientapi.LeadSend, error) {
	t.Helper()
	s.send = sendPrompt{
		request:   clientapi.LeadSend{Version: 1, CommandID: sendCommandID(), Launch: launch, WindowEpoch: 7, Text: "hello"},
		uncertain: s.pending.uncertainSend(target, launch),
	}
	shown := desk.Confirmation{Selection: desk.Selection{Target: target, Launch: launch, Epoch: 7}, Op: clientapi.OpLeadSend}
	n := len(r.sent)
	var outcome string
	err := s.submitSend(t.Context(), r, shown, &outcome)
	if len(r.sent) != n+1 {
		t.Fatalf("%d sends for one confirmation", len(r.sent)-n)
	}
	return r.sent[n], err
}

// unsettledBy is the receipt of a send that the daemon refused because the
// launch is held for the message id.
func unsettledBy(id string) clientapi.LeadReceipt {
	return clientapi.LeadReceipt{Result: "not-done", Reason: clientapi.SendUnsettled, UncertainID: id}
}

// namedStart is a worker whose first send, of the text hello, was refused for
// the message id, which this desk did not know.
func namedStart(t *testing.T, id string) (*controlFixture, *controlWorker) {
	t.Helper()
	f, w := composeStart(t)
	f.set(func() { f.sendReceipts = []clientapi.LeadReceipt{unsettledBy(id)} })
	w.compose("hello")
	if w.screen.send.uncertain != "" {
		t.Fatalf("a new desk names %q", w.screen.send.uncertain)
	}
	w.press('y')
	if sent := f.sends(); len(sent) != 1 || sent[0].UncertainID != "" {
		t.Fatalf("the first send: %v", sent)
	}
	return f, w
}

// asksAbout checks that the confirmation on the screen names the message id, and
// that its request does not do so yet.
func (w *controlWorker) asksAbout(id string) {
	w.t.Helper()
	page := string(w.screen.paint(30, testCols, time.Now()))
	if w.screen.send.uncertain != id || !strings.Contains(page, "Message "+id+" to this launch is uncertain.") {
		w.t.Fatalf("the confirmation names %q, want %q: %s", w.screen.send.uncertain, id, page)
	}
	if named := w.screen.send.request.UncertainID; named != "" {
		w.t.Fatalf("the request names %q before the confirm key", named)
	}
}

// A desk that knows of no uncertain message learns its ID from the refusal. The
// next confirmation shows it, and only y there names it to the daemon.
func TestDeskComposeNamed(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const k = "from-another.desk"
		f, w := namedStart(t, k)
		if !strings.Contains(w.painted(), "not sent: an earlier message's outcome is uncertain; look at it first") ||
			w.screen.draft.Body() != "hello" || w.screen.pending.count != 0 || w.screen.promptLive() {
			t.Fatalf("%d unresolved, draft %q: %s", w.screen.pending.count, w.screen.draft.Body(), w.painted())
		}
		w.compose("")
		w.asksAbout(k)
		w.press('n')
		if w.screen.promptLive() || len(f.sends()) != 1 {
			t.Fatal("another key did not cancel, or it sent")
		}
		w.compose("")
		w.asksAbout(k)
		w.press('y')
		sent := f.sends()
		if len(sent) != 2 || sent[1].UncertainID != k {
			t.Fatalf("after the confirm key: %v", sent)
		}
		if text, err := clientapi.SendText(sent[1]); err != nil || strings.Contains(text, k) {
			t.Fatalf("the lead receives %q, %v", text, err)
		}
		if !strings.Contains(w.painted(), "lead.send: sent") || w.screen.pending != (pendingCommands{}) {
			t.Fatalf("after done %+v is kept: %s", w.screen.pending.named, w.painted())
		}
		w.compose("again")
		if page := string(w.screen.paint(30, testCols, time.Now())); w.screen.send.uncertain != "" || strings.Contains(page, "is uncertain") {
			t.Fatalf("after done the confirmation names %q: %s", w.screen.send.uncertain, page)
		}
	})
}

// The daemon's ID counts before the desk's own latest entry, which stays in the
// table and is named once the daemon's is settled.
func TestDeskComposeNamedAfterLostSend(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const k = "k1"
		f, w := composeStart(t)
		f.set(func() { f.dropOp = clientapi.OpLeadSend })
		w.compose("one")
		lost := w.screen.send.request.CommandID
		w.press('y')
		if w.screen.waiting == "" {
			t.Fatal("the reply was not lost:", w.painted())
		}
		f.set(func() {
			f.epoch = 0
			f.sendReceipts = []clientapi.LeadReceipt{unsettledBy(k), {Result: "done"}}
		})
		w.next()
		w.press('w')
		f.approveWorkerWindow(w)
		w.compose("two")
		w.asksAbout(lost)
		w.press('y')
		w.compose("")
		w.asksAbout(k)
		w.press('y')
		if sent := f.sends(); len(sent) != 3 || sent[1].UncertainID != lost || sent[2].UncertainID != k {
			t.Fatalf("sends %v", sent)
		}
		if p := w.screen.pending; p.count != 1 || p.items[0].Command.CommandID != lost || p.named != (namedSend{}) {
			t.Fatalf("%d unresolved, kept %+v", p.count, p.named)
		}
		w.press('n')
		if w.screen.pending.current().Command.CommandID != lost || !strings.Contains(w.painted(), "lead.send: unknown ("+lost+")") {
			t.Fatal("n does not show the lost send:", w.painted())
		}
		w.compose("four")
		w.asksAbout(lost)
	})
}

// What each end of a send leaves of the ID the daemon named before, and of the
// table. Every send here names that ID, and an older send of the desk is in the
// table, which no end of another send takes out.
func TestDeskComposeNamedOutcomes(t *testing.T) {
	const target, launch, k = "t", "launch/1/a", "k1"
	type end struct {
		receipt clientapi.LeadReceipt
		err     error
		kept    string // the ID kept afterwards
		counts  bool   // this send is in the table afterwards, and is the one named next
		fails   bool   // the outcome is unknown
	}
	ends := map[string]end{
		"refused before admission": {err: &clientapi.Error{Code: clientapi.CodeSendRefused, Message: clientapi.SendRefusedRate}, kept: k},
		"typed refusal":            {err: &clientapi.Error{Code: clientapi.CodeBusy, Message: "busy"}, kept: k},
		"unsettled with an ID":     {receipt: unsettledBy("k2"), kept: "k2"},
		"unsettled without an ID":  {receipt: unsettledBy(""), kept: k},
		"done":                     {receipt: clientapi.LeadReceipt{Result: "done"}},
		"launch changed":           {receipt: clientapi.LeadReceipt{Result: "not-done", Reason: "launch-changed"}, kept: k},
		"no reason":                {receipt: clientapi.LeadReceipt{Result: "not-done"}, kept: k},
		"uncertain":                {receipt: clientapi.LeadReceipt{Result: "uncertain", Reason: "died"}, counts: true},
		"reply lost":               {err: errors.New("connection closed"), counts: true, fails: true},
		"reply not readable":       {receipt: clientapi.LeadReceipt{Result: "done", UncertainID: "k2"}, counts: true, fails: true},
	}
	for _, reason := range holderReasons {
		ends["holder: "+reason] = end{receipt: clientapi.LeadReceipt{Result: "not-done", Reason: reason}}
	}
	for name, tc := range ends {
		t.Run(name, func(t *testing.T) {
			var s deskState
			older := unresolved(clientapi.OpLeadSend, target, launch)
			s.pending.add(older)
			s.pending.named = namedSend{target, launch, k}
			req, err := (&sendRPC{receipt: tc.receipt, err: tc.err}).sendTo(t, &s, target, launch)
			if (err != nil) != tc.fails || req.UncertainID != k {
				t.Fatalf("the send named %q and ended with %v", req.UncertainID, err)
			}
			want := namedSend{}
			if tc.kept != "" {
				want = namedSend{target, launch, tc.kept}
			}
			if s.pending.named != want {
				t.Errorf("kept %+v, want %+v", s.pending.named, want)
			}
			table, next := []string{older.Command.CommandID}, tc.kept
			if tc.counts {
				table = append(table, req.CommandID)
			}
			if next == "" {
				next = table[len(table)-1]
			}
			var got []string
			for _, it := range s.pending.items[:s.pending.count] {
				got = append(got, it.Command.CommandID)
			}
			if !slices.Equal(got, table) {
				t.Errorf("the table has %q, want %q", got, table)
			}
			if named := s.pending.uncertainSend(target, launch); named != next {
				t.Errorf("the next confirmation names %q, want %q", named, next)
			}
		})
	}
	// The daemon can name an entry of the desk's own. Its settlement takes that
	// entry out and no newer one.
	t.Run("an older entry of its own", func(t *testing.T) {
		var s deskState
		first, second := unresolved(clientapi.OpLeadSend, target, launch), unresolved(clientapi.OpLeadSend, target, launch)
		s.pending.add(first)
		s.pending.add(second)
		s.pending.named = namedSend{target, launch, first.Command.CommandID}
		req, err := (&sendRPC{receipt: clientapi.LeadReceipt{Result: "done"}}).sendTo(t, &s, target, launch)
		if err != nil || req.UncertainID != first.Command.CommandID {
			t.Fatalf("the send named %q, %v", req.UncertainID, err)
		}
		if s.pending.count != 1 || s.pending.items[0] != second || s.pending.uncertainSend(target, launch) != second.Command.CommandID {
			t.Errorf("%d unresolved, the next is %q", s.pending.count, s.pending.uncertainSend(target, launch))
		}
	})
}

// The kept ID counts for its own lead and launch only, and only another lead's
// refusal that names a message takes its place.
func TestDeskComposeNamedElsewhere(t *testing.T) {
	const a, b, launch, newer, k = "a", "b", "launch/1/a", "launch/2/b", "k1"
	kept := namedSend{a, launch, k}
	start := func() *deskState {
		s := new(deskState)
		s.pending.named = kept
		return s
	}
	if s := start(); s.pending.uncertainSend(a, launch) != k || s.pending.uncertainSend(b, launch) != "" || s.pending.uncertainSend(a, newer) != "" {
		t.Fatal("the kept ID is not that of its own lead and launch alone")
	}
	for name, rpc := range map[string]*sendRPC{
		"done":      {receipt: clientapi.LeadReceipt{Result: "done"}},
		"uncertain": {receipt: clientapi.LeadReceipt{Result: "uncertain"}},
		"lost":      {err: errors.New("connection closed")},
		"unsettled": {receipt: unsettledBy("")},
	} {
		for _, to := range [][2]string{{b, launch}, {a, newer}} {
			s := start()
			req, err := rpc.sendTo(t, s, to[0], to[1])
			if (err != nil) != (rpc.err != nil) || req.UncertainID != "" || s.pending.named != kept || s.pending.uncertainSend(a, launch) != k {
				t.Errorf("%s, to %v: named %q, %v, then kept %+v", name, to, req.UncertainID, err, s.pending.named)
			}
		}
	}
	s := start()
	if _, err := (&sendRPC{receipt: unsettledBy("k2")}).sendTo(t, s, b, launch); err != nil || s.pending.named != (namedSend{b, launch, "k2"}) || s.pending.uncertainSend(a, launch) != "" {
		t.Errorf("after the refusal for another lead: kept %+v, %v", s.pending.named, err)
	}
}

// A prompt whose ID no longer counts cannot be confirmed.
func TestDeskComposeNamedPromptHolds(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		_, w := namedStart(t, "k1")
		w.compose("")
		w.asksAbout("k1")
		shown := w.screen.confirm
		if !w.screen.canSubmit(shown) {
			t.Fatal("the prompt cannot be confirmed as it is shown")
		}
		for _, id := range []string{"k2", ""} {
			s := w.screen.deskState
			s.pending.named.id = id
			if s.canSubmit(shown) {
				t.Errorf("the prompt names k1 and can be confirmed with %q kept", id)
			}
			var outcome string
			rpc := new(sendRPC)
			if err := s.submit(t.Context(), rpc, shown, &outcome); err != nil || len(rpc.sent) != 0 || s.note != "Selection or permission changed. Action cancelled." {
				t.Errorf("with %q kept: %d sends, %v, note %q", id, len(rpc.sent), err, s.note)
			}
		}
	})
}

// The end of another lead's launch takes its sends out of the table and leaves
// the kept ID, and a prompt that shows it, alone.
func TestDeskComposeNamedAfterDrop(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f, w := namedStart(t, "k1")
		w.compose("")
		w.asksAbout("k1")
		s := w.screen.deskState
		other := addOtherLead(f)
		ended := unresolved(clientapi.OpLeadSend, other.Target, other.Launch.ID())
		other.Launch = launchOf(15, "d")
		s.rows = append(slices.Clone(s.rows), other)
		s.pending.add(ended)
		s.note = ""
		kept := s.pending.named
		s.dropEndedSends(new(deskOutcome))
		if s.pending.count != 0 || s.note != droppedSend(ended.Command.CommandID) || kept.id != "k1" || s.pending.named != kept {
			t.Fatalf("%d unresolved, kept %+v, note %q", s.pending.count, s.pending.named, s.note)
		}
		var outcome string
		rpc := &sendRPC{receipt: clientapi.LeadReceipt{Result: "done"}}
		if err := s.submit(t.Context(), rpc, s.confirm, &outcome); err != nil || len(rpc.sent) != 1 || rpc.sent[0].UncertainID != "k1" {
			t.Fatalf("the prompt after the drop: %v, %v, note %q", rpc.sent, err, s.note)
		}
	})
}

// The kept ID crosses a lost connection. Nothing is sent by it, and the exit
// does not list it, since it is no command of this desk.
func TestDeskComposeNamedReconnect(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f, w := namedStart(t, "k1")
		f.set(func() {
			f.epoch = 0
			f.parent.Close()
		})
		for w.next(); w.screen.waiting == ""; w.next() {
		}
		w.next()
		if w.screen.waiting != "" || w.screen.pending.named.id != "k1" || w.screen.draft.Body() != "" {
			t.Fatalf("after the reconnect: kept %+v: %s", w.screen.pending.named, w.painted())
		}
		w.press('w')
		f.approveWorkerWindow(w)
		if len(f.sends()) != 1 {
			t.Fatalf("sent by itself: %v", f.sends())
		}
		w.compose("hello")
		w.asksAbout("k1")
		w.end()
		if got := w.outcome.diagnostic(); w.outcome.pending.named.id != "k1" || got != "" {
			t.Errorf("exit diagnostic %q, kept %+v", got, w.outcome.pending.named)
		}
	})
}
