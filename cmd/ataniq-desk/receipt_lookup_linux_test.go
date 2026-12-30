package main

import (
	"errors"
	"net"
	"os"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"ataniq/internal/clientapi"
	"ataniq/internal/terminalconsole/leadctl/desk"
)

// checkLostReplyID checks that the smallest screen shows the whole ID on the two
// rows above the confirmation line. Only the name of another lead may follow it.
func checkLostReplyID(t *testing.T, s *deskScreen, id string) {
	t.Helper()
	page := s.painted(8, 24)
	if len(id) != 32 || page[4] != id[:24] || page[5] != id[24:] && !strings.HasPrefix(page[5], id[24:]+"  for ") {
		t.Fatalf("missing command ID %q at minimum size: %q", id, page)
	}
}

func TestLostReplyReconnect(t *testing.T) {
	for _, tc := range []struct {
		op  string
		key byte
	}{
		{clientapi.OpLeadStart, 's'},
		{clientapi.OpLeadStop, 'x'},
		{clientapi.OpBrakeStop, 'b'},
	} {
		t.Run(tc.op, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f, w := deskStart(t, "open", true)
				if tc.op == clientapi.OpLeadStart {
					w.press('s')
					f.mu.Lock()
					f.pending, f.approved = "", true
					f.mu.Unlock()
					w.next()
				}
				w.press(tc.key)
				if w.screen.confirm.Op != tc.op {
					t.Fatal("missing prompt", w.screen.confirm)
				}
				before := f.requestIndex()
				f.mu.Lock()
				f.dropOp = tc.op
				f.mu.Unlock()
				w.press('y')
				sent := f.operation(tc.op)
				cmd, err := clientapi.DecodeLeadCommand(sent.Op, sent.Params)
				if err != nil || cmd.Launch != f.row.Launch.ID() ||
					(tc.op != clientapi.OpBrakeStop && cmd.WindowEpoch != 7) ||
					(tc.op == clientapi.OpLeadStart && cmd.Card != startID) {
					t.Fatalf("submitted %+v, %v", cmd, err)
				}
				if w.screen.waiting == "" || !strings.Contains(w.painted(), "unknown") {
					t.Fatal("missing disconnect notice", w.painted())
				}
				checkLostReplyID(t, w.screen, cmd.CommandID)
				f.mu.Lock()
				f.approved, f.epoch, f.dialog = false, 0, true
				f.row.Launch = &clientapi.DirectoryLaunch{Epoch: 15, Intent: strings.Repeat("d", 32)}
				f.refuseOp = clientapi.OpReceiptLookup
				f.mu.Unlock()
				w.next()
				if w.screen.selection().Epoch != 0 || w.screen.startCard != "" || w.screen.confirm.Op != "" ||
					!strings.Contains(string(w.screen.paint(8, 24, time.Now())), "r receipt") {
					t.Fatal("expected viewer with lookup", w.painted())
				}
				checkLostReplyID(t, w.screen, cmd.CommandID)
				w.next() // periodic refresh must not try recovery
				w.press('b')
				w.press('y')
				w.press('j')
				if w.screen.selection().Target == sent.Target {
					t.Fatal("selection did not change")
				}
				f.checkOperations(before, tc.op)
				w.press('r')
				req := f.operation(clientapi.OpReceiptLookup)
				q, err := clientapi.DecodeReceiptLookup(req.Params)
				if err != nil || req.Target != sent.Target || q.Op != sent.Op || q.Command != cmd {
					t.Fatalf("lookup changed identity: %+v, %v", req, err)
				}
				if !strings.Contains(w.painted(), "unknown") || !strings.Contains(w.painted(), "Receipt unavailable") {
					t.Fatal("refusal settled command", w.painted())
				}
				checkLostReplyID(t, w.screen, cmd.CommandID)
				reply := func(id, result string) {
					f.mu.Lock()
					f.refuseOp = ""
					f.lookupReply = clientapi.Admitted{CommandID: id, Admission: "adm", Receipt: clientapi.LeadReceipt{Result: result}}
					f.mu.Unlock()
					w.press('r')
				}
				reply("wrong", "done")
				if w.screen.waiting == "" {
					t.Fatal("kept malformed stream")
				}
				w.next()
				checkLostReplyID(t, w.screen, cmd.CommandID)
				reply(cmd.CommandID, "uncertain")
				if w.screen.pending.current().ReceiptLookup != q || !strings.Contains(w.painted(), "uncertain") {
					t.Fatal("lost uncertain command", w.painted())
				}
				reply(cmd.CommandID, "done")
				checkLostReplyID(t, w.screen, cmd.CommandID)
				if w.screen.pending.count != 0 || !strings.Contains(w.painted(), tc.op+": done") || !w.screen.can(clientapi.OpBrakeStop) {
					t.Fatal("receipt did not settle command", w.painted())
				}
				w.press('r')
				const read = clientapi.OpReceiptLookup
				f.checkOperations(before, tc.op, read, read, read, read)
			})
		})
	}
}

func TestReceiptLookupUncertainReply(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f, w := deskStart(t, "open", false)
		f.mu.Lock()
		f.leadResult = "uncertain"
		f.dropOp = clientapi.OpReceiptLookup
		f.mu.Unlock()
		before := f.requestIndex()
		w.press('x')
		w.press('y')
		pending := w.screen.pending
		if pending.current().Op != clientapi.OpLeadStop || pending.current().result != "uncertain" || w.screen.selection().Epoch != 7 {
			t.Fatal("uncertain receipt lost", w.painted())
		}
		for _, key := range "sxb" {
			w.press(byte(key))
			if w.screen.promptLive() || w.screen.pending != pending {
				t.Fatal("second action could replace pending command")
			}
		}
		w.press('c')
		w.press('y')
		if w.screen.pending != pending || w.screen.selection().Epoch != 0 {
			t.Fatal("window close did not preserve pending command")
		}
		w.press('r')
		w.next()
		if w.screen.pending != pending {
			t.Fatal("lost lookup reply replaced pending command")
		}
		f.checkOperations(before, clientapi.OpLeadStop, clientapi.OpWindowClose, clientapi.OpReceiptLookup)
	})
}

func TestReceiptLookupSurvivesLock(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newControlPeer(t)
		f.dropOp = clientapi.OpBrakeStop
		w := f.worker()
		w.press('b')
		w.press('y')
		pending := w.screen.pending
		w.next()
		w.press('L')
		w.press('y')
		w.next()
		if w.screen.pending != pending || !strings.Contains(w.painted(), "Desk locked") {
			t.Fatal("lock replaced unresolved command", w.painted())
		}
		f.mu.Lock()
		f.noRows = true
		f.lookupReply = clientapi.Admitted{CommandID: pending.current().Command.CommandID, Admission: "adm", Receipt: clientapi.LeadReceipt{Result: "not-done"}}
		f.mu.Unlock()
		w.next()
		if w.screen.row().Target != "" {
			t.Fatal("row still present")
		}
		w.press('r')
		if w.screen.pending.count != 0 || !strings.Contains(w.painted(), "lead.brake-stop: not-done") {
			t.Fatal("missing final receipt", w.painted())
		}
		f.checkOperations(0, clientapi.OpBrakeStop, clientapi.OpDeskLock, clientapi.OpReceiptLookup)
	})
}

// Lose an approved start and a separately confirmed brake on another lead.
// Return on the disconnected screen before the second reconnect.
func loseTwoReplies(t *testing.T, refuseReconnect bool) (*controlFixture, *controlWorker, int, pendingCommand, pendingCommand) {
	t.Helper()
	f, w := deskStart(t, "open", true)
	w.press('s')
	f.mu.Lock()
	f.pending, f.approved, f.dropOp = "", true, clientapi.OpLeadStart
	f.otherOps = append(f.otherOps, clientapi.OpBrakeStop)
	f.mu.Unlock()
	w.next()
	before := f.requestIndex()
	w.press('s')
	w.press('y')
	first := w.screen.pending.current()
	if first.Op != clientapi.OpLeadStart || first.Command.Card != startID || first.Command.WindowEpoch != 7 {
		t.Fatal("missing start evidence")
	}
	checkLostReplyID(t, w.screen, first.Command.CommandID)
	f.mu.Lock()
	f.approved, f.epoch = false, 0
	f.mu.Unlock()
	w.next()
	w.press('j')
	w.press('b')
	prompt := w.screen.confirm
	if prompt.Op != clientapi.OpBrakeStop || prompt.Target != f.others[0].Target || prompt.Count != 2 {
		t.Fatal("missing independent brake confirmation", prompt)
	}
	// Even in an emergency the verified read must still agree.
	f.mu.Lock()
	f.count = 1
	f.mu.Unlock()
	w.press('y')
	if w.screen.promptLive() || w.screen.pending.current() != first {
		t.Fatal("count change did not cancel the brake safely")
	}
	f.checkOperations(before, first.Op)
	w.press('b')
	f.mu.Lock()
	f.dropOp = clientapi.OpBrakeStop
	if refuseReconnect {
		f.refuseOpens = 4
	}
	f.mu.Unlock()
	w.press('y')
	second := w.screen.pending.current()
	if w.screen.pending.count != 2 || second.Op != clientapi.OpBrakeStop ||
		second.target != prompt.Target || second.Command.Launch != prompt.Launch ||
		second.Command.CommandID == first.Command.CommandID || second.Command.WindowEpoch != 0 || second.Command.Card != "" {
		t.Fatal("second command reused or displaced first command")
	}
	checkLostReplyID(t, w.screen, second.Command.CommandID)
	return f, w, before, first, second
}

func TestLostReplyFatalWorker(t *testing.T) {
	for _, end := range []string{"refresh", "reconnect"} {
		t.Run(end, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f, w, before, first, second := loseTwoReplies(t, end == "reconnect")
				if end == "refresh" {
					w.next()
					f.mu.Lock()
					f.badStatus = true
					f.mu.Unlock()
				}
				select {
				case err := <-w.done:
					w.stopped = true
					want := first.Op + ": Outcome unknown for command " + first.Command.CommandID +
						"\n" + second.Op + ": Outcome unknown for command " + second.Command.CommandID
					if err == nil || w.outcome.diagnostic() != want {
						t.Fatalf("fatal %s: error %v, diagnostic %q", end, err, w.outcome.diagnostic())
					}
				case <-time.After(6 * time.Second):
					t.Fatal("worker did not exit")
				}
				f.checkOperations(before, first.Op, second.Op)
			})
		})
	}
}

func TestLostReplyIndependentBrake(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f, w, before, first, second := loseTwoReplies(t, false)
		w.next()
		if w.screen.selection().Epoch != 0 || w.screen.can(clientapi.OpBrakeStop) || w.screen.promptLive() {
			t.Fatal("reconnect restored control or allowed another brake on the first target")
		}
		if page := string(w.screen.paint(8, 24, time.Now())); !strings.Contains(page, "r receipt  n next 2/2") {
			t.Fatal("missing narrow receipt controls", page)
		}
		w.press('j')
		if w.screen.can(clientapi.OpBrakeStop) {
			t.Fatal("second target allowed a duplicate brake")
		}
		checkLostReplyID(t, w.screen, second.Command.CommandID)
		w.press('n')
		checkLostReplyID(t, w.screen, first.Command.CommandID)
		f.checkOperations(before, first.Op, second.Op)
		for i, item := range []pendingCommand{first, second} {
			if w.screen.pending.current() != item {
				t.Fatal("wrong receipt selection")
			}
			f.mu.Lock()
			f.lookupReply = clientapi.Admitted{CommandID: item.Command.CommandID, Admission: "adm", Receipt: clientapi.LeadReceipt{Result: "done"}}
			f.mu.Unlock()
			w.press('r')
			effects := f.effects()
			if len(effects) != 3+i {
				t.Fatalf("expected one explicit lookup for command %d, got %d operations", i+1, len(effects))
			}
			req := effects[2+i]
			q, err := clientapi.DecodeReceiptLookup(req.Params)
			if err != nil || req.Target != item.target || q != item.ReceiptLookup {
				t.Fatal("lookup retargeted", req, err)
			}
			checkLostReplyID(t, w.screen, item.Command.CommandID)
			w.press('r') // a settled result must not silently select another ID
			if w.screen.pending.count != 1-i || !strings.Contains(w.painted(), item.Op+": done") {
				t.Fatal("unexpected settlement", w.painted())
			}
			if i == 0 {
				if !strings.Contains(string(w.screen.paint(8, 24, time.Now())), "n pending") {
					t.Fatal("remaining receipt hidden")
				}
				w.press('n')
				checkLostReplyID(t, w.screen, second.Command.CommandID)
			}
		}
		f.checkOperations(before, first.Op, second.Op, clientapi.OpReceiptLookup, clientapi.OpReceiptLookup)
	})
}

func TestLostReplyFatalSession(t *testing.T) {
	f := newControlPeer(t)
	f.dropOp = clientapi.OpBrakeStop
	master, tty := openPty(t)
	resizeDeskPTY(t, tty, testRows, testCols)
	f.master, f.screen = master, newSink(master)
	d, _, _ := testDeps(t, tty, tty, nil, 0)
	f.signals = make(chan os.Signal)
	d.signals = func() (<-chan os.Signal, func()) { return f.signals, func() {} }
	f.ticks = make(chan time.Time)
	terminal := deskTerminal{ticks: f.ticks}
	f.advancePrompt = advanceAndArm(t, &terminal, fakePromptClock(&terminal))
	conn, _ := f.dial()
	defer conn.Close()
	dial := func() (net.Conn, error) { return nil, errors.New("untrusted\x1b[2J" + startID) }
	done := make(chan error, 1)
	go func() { done <- terminal.session(d, conn, dial, NewViews()) }()
	defer close(f.signals)
	f.ready()
	f.key("b")
	f.sees(testRows, "y confirm")
	f.key("y")
	select {
	case err := <-done:
		waitFor(t, "terminal restoration", func() bool { return strings.HasSuffix(f.screen.String(), screenOff) })
		f.checkOperations(0, clientapi.OpBrakeStop)
		req := f.operation(clientapi.OpBrakeStop)
		cmd, decodeErr := clientapi.DecodeLeadCommand(req.Op, req.Params)
		if decodeErr != nil || err == nil || err.Error() != req.Op+": Outcome unknown for command "+cmd.CommandID {
			t.Fatalf("unsafe or missing post-screen diagnostic: %v, decode %v", err, decodeErr)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("session did not finish")
	}
}

func TestLostReplyCapacity(t *testing.T) {
	f := newControlPeer(t)
	w := f.worker()
	s := w.screen.deskState
	prompt := desk.Confirmation{Selection: s.selection(), Op: clientapi.OpBrakeStop}
	for range s.pending.items {
		if !s.canSubmit(prompt) {
			t.Fatal("unrelated brake blocked with room for evidence")
		}
		s.pending.add(pendingCommand{target: freshID(), ReceiptLookup: clientapi.ReceiptLookup{
			Op: clientapi.OpBrakeStop, Command: clientapi.LeadCommand{CommandID: freshID()},
		}})
	}
	if s.canSubmit(prompt) || s.can(clientapi.OpBrakeStop) {
		t.Fatal("capacity allowed eviction")
	}
	s.pending.settle()
	if !s.canSubmit(prompt) {
		t.Fatal("settled command did not free capacity")
	}
}
