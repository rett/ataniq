package main

import (
	"strings"
	"testing"
	"testing/synctest"

	"ataniq/internal/clientapi"
)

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
	for _, op := range []string{clientapi.OpLeadSend, clientapi.OpLeadStart, clientapi.OpLeadStop, clientapi.OpLeadInterrupt,
		clientapi.OpBrakeStop, clientapi.OpWindowClose, clientapi.OpDeskLock} {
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
					want := unsentNote
					if !revocation(op) {
						want += "  for tools/lead"
					}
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
					if strings.Contains(w.painted(), "Not sent") {
						t.Errorf("j did not end it: %s", w.painted())
					}
					w.drop(f)
					if strings.Contains(w.painted(), "Not sent") {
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
				if page := w.painted(); strings.Contains(page, "Not sent") || !strings.Contains(page, tc.want) {
					t.Errorf("want %q: %s", tc.want, page)
				}
			})
		})
	}
}

// The word on the confirmation hides no uncertain result, neither one that is
// settled nor one that waits for its receipt.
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
		if got := w.row(testRows - 1); got != unsentNote {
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
		if got := w.row(testRows - 1); got != unsentNote {
			t.Errorf("the lost confirmation: %q", got)
		}
	})
	// A result that is certain gives its place.
	synctest.Test(t, func(t *testing.T) {
		f, w := promptOf(t, clientapi.OpLeadInterrupt)
		w.press('y')
		w.press('x')
		w.drop(f)
		if got := w.row(testRows - 2); got != unsentNote || strings.Contains(w.painted(), "key sent") {
			t.Errorf("%q: %s", got, w.painted())
		}
	})
}
