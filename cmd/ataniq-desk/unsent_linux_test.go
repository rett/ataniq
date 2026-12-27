package main

import (
	"strings"
	"testing"
	"testing/synctest"

	"ataniq/internal/clientapi"
	"ataniq/internal/terminalconsole/deskgrid"
	"ataniq/internal/terminalconsole/leadctl/desk"
)

// lostReason ends the row on a confirmation that went away with its connection.
const lostReason = ": the connection was lost before the confirmation."

// promptOf is a worker with two leads whose confirmation of op is open.
func promptOf(t *testing.T, op string) (*controlFixture, *controlWorker) {
	t.Helper()
	f := newControlPeer(t)
	addOtherLead(f)
	f.sendOffered, f.sendGranted, f.interruptOffered, f.interruptGranted = true, true, true, true
	w := f.worker()
	w.press('w')
	f.approveWorkerWindow(w)
	switch op {
	case clientapi.OpLeadSend:
		w.compose("hello")
	case clientapi.OpLeadStart:
		w.press('s')
		f.set(func() { f.pending, f.approved = "", true })
		w.next()
		w.press('s')
	default:
		for _, b := range bindings {
			if b.op == op {
				w.press(b.key)
			}
		}
	}
	if !w.screen.promptLive() || w.screen.confirm.Op != op {
		t.Fatalf("no confirmation of %s: %s", op, w.painted())
	}
	return f, w
}

// A confirmation that goes away with its connection says that nothing was sent,
// also when a y was typed that the desk had not taken.
func TestDeskPromptLostWithConnection(t *testing.T) {
	for op, what := range map[string]string{
		clientapi.OpLeadSend: "Message not sent for tools/lead", clientapi.OpLeadStart: "Start not sent for tools/lead",
		clientapi.OpLeadStop: "Stop not sent for tools/lead", clientapi.OpLeadInterrupt: "Interrupt not sent for tools/lead",
		clientapi.OpBrakeStop:   "Brake-stop not sent for tools/lead",
		clientapi.OpWindowClose: "Window close not sent", clientapi.OpDeskLock: "Desk lock not sent",
	} {
		for _, at := range []string{"idle", "in a read"} {
			t.Run(op+" "+at, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					f, w := promptOf(t, op)
					before := f.requestIndex()
					f.set(func() { f.epoch, f.approved, f.row.Removed = 0, false, true }) // lists it after the other lead
					var lost *deskScreen
					if at == "idle" {
						lost = w.drop(f)
					} else {
						f.set(func() { f.dropOp = clientapi.OpDirectoryList })
						for w.next(); w.screen.waiting == ""; w.next() {
						}
						lost = w.screen
						w.next()
					}
					want := what + lostReason
					if got := lost.painted(testRows, testCols)[testRows-3]; got != want {
						t.Errorf("while disconnected: %q, want %q", got, want)
					}
					stays := func(when string) {
						t.Helper()
						if got := w.row(testRows - 2); got != want || w.screen.promptLive() {
							t.Errorf("%s: %q, want %q", when, got, want)
						}
					}
					stays("connected again")
					w.next() // a refresh
					stays("after a read")
					w.press('y')
					stays("after a y")
					w.drop(f)
					stays("after another loss")
					f.checkOperations(before)
					w.press('j')
					if strings.Contains(w.painted(), "not sent") {
						t.Errorf("j did not end it: %s", w.painted())
					}
					w.drop(f)
					if strings.Contains(w.painted(), "not sent") {
						t.Errorf("it came back: %s", w.painted())
					}
				})
			})
		}
	}
}

// Once a key was taken at the confirmation, the desk does not say so: after a y
// it cannot always know, and after another key nothing was asked any more.
func TestDeskPromptTakenBeforeLoss(t *testing.T) {
	for name, tc := range map[string]struct {
		dropOp string // at which the daemon closes the connection after a y
		want   string
	}{
		"y, lost at the command":    {clientapi.OpLeadStop, "lead.stop: unknown ("},
		"y, lost at the check":      {clientapi.OpHello, ""},
		"another key":               {"", ""},
		"cancelled, key not taken":  {"", ""},
		"no prompt was ever opened": {"", ""},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f, w := promptOf(t, clientapi.OpLeadStop)
				if tc.dropOp != "" {
					f.set(func() { f.dropOp = tc.dropOp })
					w.press('y')
					for w.screen.waiting == "" {
						w.next()
					}
					w.next()
				} else {
					switch name {
					case "another key":
						w.press('q')
					case "cancelled, key not taken":
						w.screen.generation.cancelled.Store(true)
					default:
						w.press('n')
						w.next()
					}
					w.drop(f)
				}
				if page := w.painted(); strings.Contains(page, "not sent") || !strings.Contains(page, tc.want) {
					t.Errorf("want %q: %s", tc.want, page)
				}
			})
		})
	}
}

// The word on the confirmation hides no uncertain result, neither one that is
// settled nor one that waits for its receipt, and does not read as its answer: it
// names what was not sent, as a later one.
func TestDeskPromptLostKeepsUncertain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newControlPeer(t)
		f.interruptOffered, f.interruptGranted = true, true
		f.interruptReceipts = []clientapi.LeadReceipt{{Result: "uncertain", Reason: clientapi.InterruptUnproven}}
		w := f.worker()
		w.press('w')
		f.approveWorkerWindow(w)
		w.press('i')
		w.press('y')
		w.press('x')
		if !w.screen.promptLive() {
			t.Fatal("no confirmation:", w.painted())
		}
		w.drop(f)
		if got := w.row(testRows - 2); !strings.HasPrefix(got, "lead.interrupt: uncertain") {
			t.Errorf("the uncertain result: %q", got)
		}
		if got := w.row(testRows - 1); got != "Later stop not sent"+lostReason {
			t.Errorf("the lost confirmation: %q", got)
		}
	})
	synctest.Test(t, func(t *testing.T) {
		f := newControlPeer(t)
		w := f.workerHolding(0, unresolved(clientapi.OpLeadSend, f.row.Target, f.row.Launch.ID()))
		w.press('n')
		w.press('b')
		if !w.screen.promptLive() {
			t.Fatal("no confirmation:", w.painted())
		}
		w.drop(f)
		if got := w.row(testRows - 2); !strings.HasPrefix(got, "lead.send: unknown (") {
			t.Errorf("the unresolved command: %q", got)
		}
		if got := w.row(testRows - 1); got != "Later brake-stop not sent"+lostReason {
			t.Errorf("the lost confirmation: %q", got)
		}
	})
	// A result that is certain gives its place.
	synctest.Test(t, func(t *testing.T) {
		f, w := promptOf(t, clientapi.OpLeadInterrupt)
		w.press('y')
		w.press('x')
		w.drop(f)
		if got := w.row(testRows - 2); got != "Stop not sent"+lostReason || strings.Contains(w.painted(), "key sent") {
			t.Errorf("%q: %s", got, w.painted())
		}
	})
}

// Every operation that asks for a confirmation has its word.
func TestDeskUnsentWords(t *testing.T) {
	asks := 0
	for _, b := range bindings {
		c := desk.Confirmation{Op: b.op, Selection: desk.Selection{Launch: (&clientapi.DirectoryLaunch{Epoch: 12, Intent: strings.Repeat("a", 32)}).ID(),
			Role: "tools/lead", Count: 1, Epoch: 1, CardID: "x"}}
		if c.Line() == "" {
			continue
		}
		asks++
		if unsentWords[b.op] == "" {
			t.Errorf("%s has a confirmation and no word", b.op)
		}
	}
	if asks != len(unsentWords) {
		t.Errorf("%d confirmations, %d words", asks, len(unsentWords))
	}
}

// Under an uncertain result of the same operation and the same lead, the row still
// says that it is about a later one. On every width what was not sent comes first,
// then the lead, and the reason is cut before them. A cut has its mark.
func TestDeskUnsentRow(t *testing.T) {
	f := newControlPeer(t)
	other := addOtherLead(f)
	const whole = 200
	for _, tc := range []struct {
		name, note string
		unresolved bool
		lead       clientapi.DirectoryRow
		want       string
	}{
		{"alone", "", false, f.row, "Message not sent"},
		{"alone, another lead", "", false, other, "Message not sent for other/lead"},
		{"under a settled result", "lead.send: uncertain (" + strings.Repeat("0a", 16) + ")", false, f.row, "Later message not sent"},
		{"under an unresolved send", "", true, f.row, "Later message not sent"},
		{"under an unresolved send, another lead", "", true, other, "Later message not sent for other/lead"},
	} {
		s := &deskScreen{deskState: deskState{rows: []clientapi.DirectoryRow{f.row, other}, note: tc.note}}
		if tc.unresolved {
			s.pending.add(unresolved(clientapi.OpLeadSend, f.row.Target, f.row.Launch.ID()))
		}
		s.unsent = unsentPrompt{open: true, op: clientapi.OpLeadSend, lead: commandLead{tc.lead.Target, tc.lead.Launch.ID()}}
		for cols := 24; cols <= whole; cols++ {
			lines := s.painted(testRows, cols)
			got := ""
			for _, line := range lines {
				if strings.Contains(line, "essage") {
					got = line
				}
			}
			want := tc.want + lostReason
			if deskgrid.TextWidth(want) > cols {
				want = want[:cols-1] + "…"
			}
			if got != strings.TrimRight(want, " ") {
				t.Fatalf("%s, %d columns: %q, want %q", tc.name, cols, got, want)
			}
		}
	}
}
