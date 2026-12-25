package main

import (
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"ataniq/internal/clientapi"
	"ataniq/internal/terminalconsole/leadctl/desk"
)

// interruptStart is the worker with a seat window open on the fixture's lead,
// whose status offers send and interrupt and whose window holds both.
func interruptStart(t *testing.T) (*controlFixture, *controlWorker) {
	t.Helper()
	f := newControlPeer(t)
	f.sendOffered, f.sendGranted = true, true
	f.interruptOffered, f.interruptGranted = true, true
	w := f.worker()
	w.press('w')
	f.approveWorkerWindow(w)
	return f, w
}

// interrupts are the lead.interrupt requests the fixture received, decoded.
func (f *controlFixture) interrupts() []clientapi.LeadCommand {
	f.t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []clientapi.LeadCommand
	for _, r := range f.requests {
		if r.Op != clientapi.OpLeadInterrupt {
			continue
		}
		cmd, err := clientapi.DecodeLeadCommand(r.Op, r.Params)
		if err != nil {
			f.t.Fatalf("lead.interrupt params: %v", err)
		}
		out = append(out, cmd)
	}
	return out
}

// confirmInterrupt presses i and y and returns the command the daemon got.
func (w *controlWorker) confirmInterrupt(f *controlFixture) clientapi.LeadCommand {
	w.t.Helper()
	before := len(f.interrupts())
	w.press('i')
	if w.screen.confirm.Op != clientapi.OpLeadInterrupt || !w.screen.promptLive() {
		w.t.Fatal("no confirmation of the interrupt:", w.painted())
	}
	w.press('y')
	sent := f.interrupts()
	if len(sent) != before+1 {
		w.t.Fatalf("%d interrupts, want %d", len(sent), before+1)
	}
	return sent[before]
}

// afterSpacing waits until the desk may interrupt the same lead again.
func (w *controlWorker) afterSpacing() {
	w.t.Helper()
	for until := w.screen.interrupted.at.Add(clientapi.InterruptSpacing); time.Now().Before(until); {
		w.next()
	}
}

// The key i is offered only while the open window's status offers interrupt for
// the selected lead and the window holds it. Otherwise it does nothing and the
// footer does not show it. It opens the ordinary confirmation: only y sends.
func TestDeskInterruptKey(t *testing.T) {
	for _, tc := range []struct {
		name             string
		offered, granted bool
		open             bool
		locked           bool // after the window opened
		want             bool
	}{
		{"offered and held", true, true, true, false, true},
		{"held, not offered", false, true, true, false, false},
		{"offered, not held", true, false, true, false, false},
		{"no open window", true, true, false, false, false},
		{"desk locked", true, true, true, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := newControlPeer(t)
				f.interruptOffered, f.interruptGranted = tc.offered, tc.granted
				w := f.worker()
				w.press('w')
				if tc.open {
					f.approveWorkerWindow(w)
				}
				if tc.locked {
					if !w.screen.can(clientapi.OpLeadInterrupt) {
						t.Fatal("interrupt is not offered before the lock, so this case proves nothing")
					}
					// The lock alone withholds it, before the window's end does.
					s := w.screen.deskState
					s.status.Locked = true
					if s.can(clientapi.OpLeadInterrupt) {
						t.Fatal("interrupt offered at a locked desk")
					}
					f.set(func() { f.locked, f.epoch = true, 0 })
					w.next()
					checkLocked(t, w)
				}
				if got := w.screen.can(clientapi.OpLeadInterrupt); got != tc.want {
					t.Fatalf("interrupt offered %v, want %v", got, tc.want)
				}
				if got := strings.Contains(w.painted(), "i interrupt"); got != tc.want {
					t.Fatalf("footer shows i %v, want %v: %s", got, tc.want, w.painted())
				}
				before := f.requestIndex()
				w.press('i')
				if got := w.screen.confirm.Op == clientapi.OpLeadInterrupt && w.screen.promptLive(); got != tc.want {
					t.Fatalf("confirmation %v, want %v", got, tc.want)
				}
				if tc.want && !strings.Contains(w.painted(), "Interrupt tools/lead (launch 12·aaaaaa)? It keeps running.") {
					t.Fatal("no confirmation line:", w.painted())
				}
				w.press('n')
				if w.screen.promptLive() {
					t.Fatal("another key kept the prompt")
				}
				w.press('y')
				f.checkOperations(before)
				if !tc.want {
					return
				}
				w.press('i')
				w.press('y')
				f.checkOperations(before, clientapi.OpLeadInterrupt)
				var params map[string]any
				if err := json.Unmarshal(f.operation(clientapi.OpLeadInterrupt).Params, &params); err != nil {
					t.Fatal(err)
				}
				want := map[string]any{"v": 1.0, "command_id": params["command_id"], "launch": f.row.Launch.ID(), "window_epoch": 7.0}
				if id, _ := params["command_id"].(string); len(id) != 32 || !maps.Equal(params, want) {
					t.Fatalf("params %v, want %v", params, want)
				}
			})
		})
	}
}

// The hint of i comes after those of the stops, so on a terminal of 80 columns
// they stay as visible as without an interrupt.
func TestDeskInterruptFooter(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		_, w := interruptStart(t)
		for _, op := range []string{clientapi.OpLeadStop, clientapi.OpLeadSend, clientapi.OpBrakeStop, clientapi.OpLeadInterrupt} {
			if !w.screen.can(op) {
				t.Fatalf("%s is not offered", op)
			}
		}
		footer := w.screen.painted(testRows, 80)[testRows-1]
		if !strings.Contains(footer, "x stop") || !strings.Contains(footer, "b brake-stop") {
			t.Errorf("a stop is cut from the footer %q", footer)
		}
		wide := w.screen.painted(testRows, testCols)[testRows-1]
		if !strings.Contains(wide, "m message   b brake-stop   i interrupt   c close window") {
			t.Errorf("footer %q", wide)
		}
	})
}

// A window request names send and interrupt, in this order after stop and start,
// each only when the row's status offers it.
func TestDeskInterruptWindowRequest(t *testing.T) {
	for _, tc := range []struct {
		send, interrupt bool
		want            []string
	}{
		{false, false, []string{"stop", "start"}},
		{true, false, []string{"stop", "start", "send"}},
		{false, true, []string{"stop", "start", "interrupt"}},
		{true, true, []string{"stop", "start", "send", "interrupt"}},
	} {
		t.Run(fmt.Sprintf("send %v interrupt %v", tc.send, tc.interrupt), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := newControlPeer(t)
				f.sendOffered, f.interruptOffered = tc.send, tc.interrupt
				w := f.worker()
				w.press('w')
				var params struct{ Ops []string }
				if err := json.Unmarshal(f.operation(clientapi.OpWindowRequest).Params, &params); err != nil {
					t.Fatal(err)
				}
				if !slices.Equal(params.Ops, tc.want) {
					t.Fatalf("ops %q, want %q", params.Ops, tc.want)
				}
			})
		})
	}
}

// Between i and y a changed coordinator count or start card does not cancel the
// interrupt, whose line names neither. Another launch, role or window does.
func TestDeskInterruptStillShown(t *testing.T) {
	for _, tc := range []struct {
		name   string
		card   bool // an approved start card is held at i
		change func(*controlFixture)
		sent   bool
	}{
		{"nothing", false, func(*controlFixture) {}, true},
		{"count", false, func(f *controlFixture) { f.count = 3 }, true},
		{"count unknown", false, func(f *controlFixture) { f.row.Coordinators = new(9) }, true},
		{"start card ends", true, func(f *controlFixture) { f.approved = false }, true},
		{"launch", false, func(f *controlFixture) {
			f.row.Launch = &clientapi.DirectoryLaunch{Epoch: 13, Intent: strings.Repeat("d", 32)}
		}, false},
		{"role", false, func(f *controlFixture) { // a target names its role, so both change
			f.row.LeadRole = "tools/other"
			f.row.Target = f.row.DirectoryTarget.ID()
		}, false},
		{"epoch", false, func(f *controlFixture) { f.epoch = 8 }, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f, w := interruptStart(t)
				if tc.card {
					w.press('s')
					f.set(func() { f.pending, f.approved = "", true })
					w.next()
				}
				w.press('i')
				shown := w.screen.confirm
				if !w.screen.promptLive() || (shown.CardID != "") != tc.card {
					t.Fatalf("prompt %+v", shown)
				}
				// Each member of the comparison by itself, which no daemon sends.
				for name, change := range map[string]func(*desk.Confirmation){
					"target": func(c *desk.Confirmation) { c.Target = "x" },
					"launch": func(c *desk.Confirmation) { c.Launch = "x" },
					"role":   func(c *desk.Confirmation) { c.Role = "x" },
					"epoch":  func(c *desk.Confirmation) { c.Epoch++ },
				} {
					other := shown
					if change(&other); !w.screen.canSubmit(shown) || w.screen.canSubmit(other) {
						t.Errorf("another %s: the interrupt can still be submitted", name)
					}
				}
				f.set(func() { tc.change(f) })
				before := f.requestIndex()
				w.press('y')
				if !tc.sent {
					f.checkOperations(before)
					return
				}
				f.checkOperations(before, clientapi.OpLeadInterrupt)
				if cmd := f.interrupts()[0]; cmd.Launch != shown.Launch || cmd.WindowEpoch != shown.Epoch {
					t.Fatalf("sent %+v, confirmed %+v", cmd, shown)
				}
				if now := w.screen.selection(); tc.name != "nothing" && now.Count == shown.Count && now.CardID == shown.CardID {
					t.Fatalf("the test changed nothing: %+v", now)
				}
			})
		})
	}
}

// interruptRefusalCases are the refusals before the admission and their words.
var interruptRefusalCases = []struct{ reason, words string }{
	{clientapi.SendRefusedWaiver, "not sent: the waiver does not permit interrupts now"},
	{clientapi.SendRefusedRate, "not sent: one interrupt in five seconds for a lead"},
	{clientapi.SendRefusedNotOffered, "not sent: this lead takes no interrupt now"},
	{clientapi.SendRefusedNoSession, "not sent: the home has no session"},
	{clientapi.SendRefusedWindow, "not sent: no open window allows interrupts for this lead"},
	{clientapi.SendRefusedAdmission, "not sent: refused before it was admitted"},
	{"", "not sent: refused before it was admitted"},
	{"a-newer-word", "not sent: refused before it was admitted"},
}

// Every receipt and refusal has its fixed words. A word of the daemon that the
// desk does not know is not on the screen, and no words say what the lead did.
func TestDeskInterruptWords(t *testing.T) {
	check := func(t *testing.T, w *controlWorker, line, unknown string) {
		t.Helper()
		page := w.painted()
		if !strings.Contains(page, line) {
			t.Fatalf("no line %q: %s", line, page)
		}
		if unknown != "" && strings.Contains(page, unknown) {
			t.Fatalf("the daemon's own word %q is shown: %s", unknown, page)
		}
		if strings.Contains(page, "stopped") || strings.Contains(page, "ended") {
			t.Fatalf("the screen says what the lead did: %s", page)
		}
	}
	for _, tc := range []struct {
		result, reason, words string
		settled               bool
	}{
		{"done", "", "key sent; look at the view", true},
		{"not-done", clientapi.InterruptBusy, "not sent: the lead's terminal is busy; try again", true},
		{"not-done", clientapi.InterruptDisabled, "not sent: this lead takes no interrupt", true},
		{"not-done", "launch-changed", "not sent: the lead's launch changed", true},
		{"not-done", "", "not sent", true},
		{"not-done", "a-newer-word", "not sent", true},
		{"uncertain", clientapi.InterruptUnproven, "uncertain: look at the view", true},
		{"uncertain", "daemon-restart", "uncertain: look at the view", true},
		{"uncertain", "in-progress", "uncertain: look at the view", false},
		{"uncertain", "journal-unavailable", "uncertain: look at the view", false},
		{"uncertain", "a-newer-word", "uncertain: look at the view", false},
	} {
		t.Run(tc.result+" "+tc.reason, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f, w := interruptStart(t)
				f.set(func() { f.interruptReceipts = []clientapi.LeadReceipt{{Result: tc.result, Reason: tc.reason}} })
				cmd := w.confirmInterrupt(f)
				unknown := tc.reason
				if unknown == clientapi.InterruptBusy {
					unknown = "" // a word of the desk too
				}
				check(t, w, "lead.interrupt: "+tc.words+" ("+cmd.CommandID+")", unknown)
				if got := w.screen.pending.count == 0; got != tc.settled {
					t.Fatalf("settled %v, want %v", got, tc.settled)
				}
			})
		})
	}
	for _, tc := range interruptRefusalCases {
		t.Run("refused "+tc.reason, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f, w := interruptStart(t)
				f.set(func() { f.interruptRefusals = []string{tc.reason} })
				w.confirmInterrupt(f)
				unknown := ""
				if tc.reason == "a-newer-word" {
					unknown = tc.reason
				}
				check(t, w, tc.words, unknown)
				if w.screen.note != tc.words {
					t.Fatalf("note %q, want %q", w.screen.note, tc.words)
				}
			})
		})
	}
}

// After a refusal nothing is unresolved, and the session, the window and its
// operations stay. The next interrupt gets a new command ID.
func TestDeskInterruptRefusalKeepsTheDesk(t *testing.T) {
	for _, tc := range interruptRefusalCases {
		t.Run("refused "+tc.reason, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f, w := interruptStart(t)
				f.set(func() { f.interruptRefusals = []string{tc.reason} })
				first := w.confirmInterrupt(f)
				if w.screen.waiting != "" || w.screen.pending.count != 0 || w.screen.selection().Epoch != 7 {
					t.Fatalf("waiting %q, %d unresolved, epoch %d", w.screen.waiting, w.screen.pending.count, w.screen.selection().Epoch)
				}
				for _, op := range []string{clientapi.OpLeadStop, clientapi.OpStartRequest, clientapi.OpBrakeStop, clientapi.OpLeadSend, clientapi.OpWindowClose} {
					if !w.screen.can(op) {
						t.Errorf("%s is not offered after the refusal", op)
					}
				}
				w.afterSpacing()
				second := w.confirmInterrupt(f)
				if second.CommandID == first.CommandID || !strings.Contains(w.painted(), "lead.interrupt: key sent; look at the view ("+second.CommandID+")") {
					t.Fatalf("the next interrupt %v after %v: %s", second, first, w.painted())
				}
			})
		})
	}
}

// After one interrupt i is withheld for that lead until the spacing has passed,
// whatever the answer was. The time is looked at for each paint, so the footer
// shows i again without a new read. Another lead is not concerned.
func TestDeskInterruptSpacing(t *testing.T) {
	for name, answer := range map[string]func(*controlFixture){
		"done": func(*controlFixture) {},
		"busy": func(f *controlFixture) {
			f.interruptReceipts = []clientapi.LeadReceipt{{Result: "not-done", Reason: "busy"}}
		},
		"uncertain": func(f *controlFixture) { f.interruptReceipts = []clientapi.LeadReceipt{{Result: "uncertain"}} },
		"refused":   func(f *controlFixture) { f.interruptRefusals = []string{clientapi.SendRefusedRate} },
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f, w := interruptStart(t)
				f.set(func() { answer(f) })
				w.confirmInterrupt(f)
				at := w.screen.interrupted.at
				if at.IsZero() || w.screen.interrupted.target != f.row.Target {
					t.Fatalf("interrupted %+v", w.screen.interrupted)
				}
				for wait, want := range map[time.Duration]bool{0: false, clientapi.InterruptSpacing - 1: false, clientapi.InterruptSpacing: true} {
					now := at.Add(wait)
					page := string(w.screen.paint(testRows, testCols, now))
					if v := w.screen.viewAt(now); v.Ops.Interrupt != want || !v.Ops.Send || !v.Ops.Stop || !v.Ops.Brake {
						t.Errorf("%v after an interrupt: %+v, want interrupt %v and the rest", wait, v.Ops, want)
					}
					if strings.Contains(page, "i interrupt") != want || !strings.Contains(page, "m message") {
						t.Errorf("%v after an interrupt, want i %v: %s", wait, want, page)
					}
				}
				before := f.requestIndex()
				w.press('i')
				if w.screen.promptLive() {
					t.Fatal("i works within the spacing")
				}
				w.press('y')
				f.checkOperations(before)

				other := w.screen.deskState
				other.interrupted.target = "another lead"
				if !other.can(clientapi.OpLeadInterrupt) {
					t.Fatal("an interrupt of another lead withholds i")
				}
				w.afterSpacing()
				w.confirmInterrupt(f)
			})
		})
	}
}

// An unresolved interrupt never withholds a stop, a start or a brake, keeps its
// command ID over a lost connection, and is read only by r. The desk never sends
// it again. One whose key is unproven, or that a restart cut off, is final.
func TestDeskInterruptUnresolved(t *testing.T) {
	offersAll := func(t *testing.T, w *controlWorker) {
		t.Helper()
		for _, op := range []string{clientapi.OpLeadStop, clientapi.OpStartRequest, clientapi.OpBrakeStop} {
			if !w.screen.can(op) {
				t.Errorf("an unresolved interrupt withholds %s: %s", op, w.painted())
			}
		}
	}
	answer := func(f *controlFixture, id string, receipt clientapi.LeadReceipt) {
		f.set(func() { f.lookupReply = clientapi.Admitted{CommandID: id, Admission: "adm", Receipt: receipt} })
	}

	t.Run("lost answer", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			f, w := interruptStart(t)
			before := f.requestIndex()
			f.set(func() { f.dropOp = clientapi.OpLeadInterrupt })
			cmd := w.confirmInterrupt(f)
			if w.screen.waiting == "" || !strings.Contains(w.painted(), "lead.interrupt: unknown") {
				t.Fatal("missing disconnect notice:", w.painted())
			}
			checkLostReplyID(t, w.screen, cmd.CommandID)
			f.set(func() { f.epoch = 0 })
			for range 5 { // the reconnected viewer and its reads
				w.next()
			}
			checkLostReplyID(t, w.screen, cmd.CommandID)
			if !w.screen.can(clientapi.OpBrakeStop) || !w.screen.can(clientapi.OpWindowRequest) {
				t.Fatal("the lost interrupt withholds the brake or a new window:", w.painted())
			}
			f.checkOperations(before, clientapi.OpLeadInterrupt)
			answer(f, cmd.CommandID, clientapi.LeadReceipt{Result: "done"})
			w.press('r')
			q, err := clientapi.DecodeReceiptLookup(f.operation(clientapi.OpReceiptLookup).Params)
			if err != nil || q.Op != clientapi.OpLeadInterrupt || q.Command != cmd {
				t.Fatalf("lookup %+v, %v; sent %+v", q, err, cmd)
			}
			if w.screen.pending.count != 0 || !strings.Contains(w.painted(), "lead.interrupt: key sent; look at the view ("+cmd.CommandID+")") {
				t.Fatal("the receipt did not settle the interrupt:", w.painted())
			}
			f.checkOperations(before, clientapi.OpLeadInterrupt, clientapi.OpReceiptLookup)
		})
	})

	t.Run("in progress, then unproven", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			f, w := interruptStart(t)
			before := f.requestIndex()
			f.set(func() { f.interruptReceipts = []clientapi.LeadReceipt{{Result: "uncertain", Reason: "in-progress"}} })
			cmd := w.confirmInterrupt(f)
			offersAll(t, w)
			for range 5 {
				w.next()
			}
			offersAll(t, w)
			answer(f, cmd.CommandID, clientapi.LeadReceipt{Result: "uncertain", Reason: "journal-unavailable"})
			w.press('r')
			if w.screen.pending.count != 1 || w.screen.pending.current().Command != cmd {
				t.Fatal("an uncertain lookup settled the interrupt:", w.painted())
			}
			answer(f, cmd.CommandID, clientapi.LeadReceipt{Result: "uncertain", Reason: clientapi.InterruptUnproven})
			w.press('r')
			if w.screen.pending.count != 0 || !strings.Contains(w.painted(), "lead.interrupt: uncertain: look at the view ("+cmd.CommandID+")") {
				t.Fatal("a final uncertain receipt is not shown and settled:", w.painted())
			}
			f.checkOperations(before, clientapi.OpLeadInterrupt, clientapi.OpReceiptLookup, clientapi.OpReceiptLookup)
		})
	})

	// The daemon restarts before the interrupt has an outcome. With the table
	// full of sends and interrupts, its receipt frees a place for i and m.
	t.Run("lost over a restart", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			f, w := interruptStart(t)
			for range maxSends {
				f.set(func() { f.interruptReceipts = []clientapi.LeadReceipt{{Result: "uncertain", Reason: "in-progress"}} })
				w.confirmInterrupt(f)
				w.afterSpacing()
			}
			cmd := w.screen.pending.current().Command
			if w.screen.pending.count != maxSends || w.screen.can(clientapi.OpLeadInterrupt) || w.screen.can(clientapi.OpLeadSend) {
				t.Fatalf("%d unresolved: %s", w.screen.pending.count, w.painted())
			}
			answer(f, cmd.CommandID, clientapi.LeadReceipt{Result: "uncertain", Reason: "daemon-restart"})
			w.press('r')
			if w.screen.pending.count != maxSends-1 || !strings.Contains(w.painted(), "lead.interrupt: uncertain: look at the view ("+cmd.CommandID+")") {
				t.Fatal("the receipt of a restart is not shown and settled:", w.painted())
			}
			if !w.screen.can(clientapi.OpLeadInterrupt) || !w.screen.can(clientapi.OpLeadSend) {
				t.Fatal("the place is not free again:", w.painted())
			}
		})
	})

	// These reasons are final for an interrupt only.
	t.Run("another command", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			_, w := interruptStart(t)
			for _, op := range []string{clientapi.OpLeadStop, clientapi.OpLeadSend} {
				for _, reason := range []string{clientapi.InterruptUnproven, "daemon-restart"} {
					s := w.screen.deskState
					id := freshID()
					s.pending.add(pendingCommand{"target", clientapi.ReceiptLookup{Op: op, Command: clientapi.LeadCommand{CommandID: id}}, "unknown"})
					raw, err := json.Marshal(clientapi.Admitted{CommandID: id, Admission: "adm", Receipt: clientapi.LeadReceipt{Result: "uncertain", Reason: reason}})
					if err != nil {
						t.Fatal(err)
					}
					var outcome string
					if _, err := s.readReceipt(raw, &outcome); err != nil || s.pending.count != 1 {
						t.Fatalf("%s was settled by %s: %d unresolved, %v", op, reason, s.pending.count, err)
					}
				}
			}
		})
	})

	t.Run("an approved start", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			f, w := interruptStart(t)
			f.set(func() { f.interruptReceipts = []clientapi.LeadReceipt{{Result: "uncertain"}} })
			w.confirmInterrupt(f)
			w.press('s')
			f.set(func() { f.pending, f.approved = "", true })
			w.next()
			if !w.screen.can(clientapi.OpLeadStart) || !w.screen.can(clientapi.OpLeadStop) {
				t.Fatal("an unresolved interrupt withholds an approved start or a stop:", w.painted())
			}
			before := f.requestIndex()
			w.press('x')
			w.press('y')
			f.checkOperations(before, clientapi.OpLeadStop)
		})
	})

	// Sends and interrupts share maxSends places, so two stay for other commands.
	t.Run("table", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			_, w := interruptStart(t)
			s := w.screen.deskState
			sel := s.selection()
			ops := []string{clientapi.OpLeadInterrupt, clientapi.OpLeadSend}
			for i := range maxSends {
				if !s.can(clientapi.OpLeadInterrupt) || !s.can(clientapi.OpLeadSend) {
					t.Fatalf("i or m withheld with %d unresolved", i)
				}
				s.pending.add(pendingCommand{sel.Target, clientapi.ReceiptLookup{Op: ops[i%2],
					Command: clientapi.LeadCommand{CommandID: freshID(), Launch: sel.Launch}}, "uncertain"})
			}
			if s.can(clientapi.OpLeadInterrupt) || s.can(clientapi.OpLeadSend) {
				t.Fatalf("i or m offered with %d unresolved", maxSends)
			}
			for _, op := range []string{clientapi.OpLeadStop, clientapi.OpStartRequest, clientapi.OpBrakeStop} {
				if !s.can(op) {
					t.Errorf("%s withheld with %d unresolved sends and interrupts", op, maxSends)
				}
			}
			// An unresolved stop withholds both keys, and so does a full table.
			s.pending = pendingCommands{}
			s.pending.add(pendingCommand{sel.Target, clientapi.ReceiptLookup{Op: clientapi.OpLeadStop}, "unknown"})
			if s.can(clientapi.OpLeadInterrupt) {
				t.Error("i offered with an unresolved stop")
			}
			in := w.screen.viewInput(time.Now())
			in.TableFull = true
			if deriveView(in).Ops.Interrupt {
				t.Error("i offered with a full table")
			}
		})
	})
}

// With no interrupt offered the desk's screens, footer, keys and requests are
// what they were: those of a daemon that knows no interrupt, whose footer is
// here word for word.
func TestDeskInterruptAbsent(t *testing.T) {
	ids := regexp.MustCompile("[0-9a-f]{32}")
	drive := func(t *testing.T, set func(*controlFixture)) (screens, requests []string) {
		synctest.Test(t, func(t *testing.T) {
			f := newControlPeer(t)
			set(f)
			w := f.worker()
			see := func() {
				screens = append(screens, ids.ReplaceAllString(w.painted(), "ID"), ids.ReplaceAllString(string(w.screen.paint(8, 60, time.Now())), "ID"))
			}
			see()
			w.press('w')
			see()
			f.approveWorkerWindow(w)
			see()
			if footer := w.screen.painted(testRows, testCols)[testRows-1]; strings.TrimSpace(footer) !=
				"q quit   v view   s request start   x stop   b brake-stop   c close window   L lock desk" {
				t.Errorf("footer %q", footer)
			}
			for _, key := range "iyxyijb" {
				w.press(byte(key))
				see()
			}
			f.mu.Lock()
			defer f.mu.Unlock()
			for _, r := range f.requests {
				requests = append(requests, r.Op+" "+r.Target+" "+ids.ReplaceAllString(string(r.Params), "ID"))
			}
		})
		return screens, requests
	}
	wantScreens, wantRequests := drive(t, func(*controlFixture) {})
	// The window would hold both, but the status offers neither.
	gotScreens, gotRequests := drive(t, func(f *controlFixture) { f.sendGranted, f.interruptGranted = true, true })
	if !slices.Equal(gotScreens, wantScreens) {
		t.Errorf("screens %q, want %q", gotScreens, wantScreens)
	}
	if !slices.Equal(gotRequests, wantRequests) {
		t.Errorf("requests %q, want %q", gotRequests, wantRequests)
	}
	for _, r := range wantRequests {
		if strings.Contains(r, "interrupt") {
			t.Errorf("request %q", r)
		}
	}
	if !slices.ContainsFunc(wantRequests, func(r string) bool {
		return strings.HasPrefix(r, clientapi.OpWindowRequest) && strings.Contains(r, `"ops":["stop","start"]`)
	}) {
		t.Errorf("no request of stop and start alone: %q", wantRequests)
	}
}
