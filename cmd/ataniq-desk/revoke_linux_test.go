package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"ataniq/internal/clientapi"
)

func checkRevocation(t *testing.T, f *controlFixture, op, target string) {
	t.Helper()
	r := f.operation(op)
	if r.Target != target || string(r.Params) != "{}" {
		t.Fatalf("revocation: %+v", r)
	}
}

func checkLocked(t *testing.T, w *controlWorker) {
	t.Helper()
	page := w.painted()
	if !strings.Contains(page, "view tier   desk locked; unlock on the seat") || strings.Contains(page, "w request window") || strings.Contains(page, "L lock desk") {
		t.Fatalf("locked screen: %s", page)
	}
}

func init() {
	n4Case("CloseKeyClosesWindow", func(t *testing.T) {
		for _, unavailable := range []bool{false, true} {
			synctest.Test(t, func(t *testing.T) {
				f := newControlPeer(t)
				f.journalUnavailable = unavailable
				w := f.worker()
				if strings.Contains(w.painted(), "c close window") {
					t.Fatal("offered close without a window")
				}
				w.press('c')
				f.checkOperations(0)
				w.press('w')
				f.approveWorkerWindow(w)
				before := f.requestIndex()
				w.press('c')
				if line := w.screen.confirm.Line(); line != "Close this desk's window or withdraw its request?" || !strings.Contains(w.painted(), line) {
					t.Fatalf("close prompt: %q", line)
				}
				f.checkOperations(before)
				f.mu.Lock()
				f.count++
				f.epoch++ // only a reduction, even when the displayed epoch moves
				f.mu.Unlock()
				w.press('y')
				f.checkOperations(before, clientapi.OpWindowClose)
				checkRevocation(t, f, clientapi.OpWindowClose, "dir-0")
				want := "Window closed."
				if unavailable {
					want = "Window closed; the control journal is unavailable, so the close may be unrecorded."
				}
				if !strings.Contains(w.painted(), "no active control window") || w.screen.note != want || w.screen.requestID != "" || w.screen.confirm.Op != "" {
					t.Fatalf("after close: %s", w.painted())
				}
			})
		}
	})
	n4Case("CloseKeyWithdrawsPendingRequest", func(t *testing.T) {
		f := newControlPeer(t)
		w := f.worker()
		w.press('w')
		w.press('c')
		if line := w.screen.confirm.Line(); line != "Close this desk's window or withdraw its request?" {
			t.Fatal(line)
		}
		// The prompt must be confirmable on a 60-column terminal.
		if page := string(w.screen.paint(testRows, 60, time.Now())); !w.screen.fits(testRows, 60) || !strings.Contains(page, "y confirm") || strings.Contains(page, "Enlarge terminal") {
			t.Fatalf("close prompt on 60 columns: %s", page)
		}
		w.press('y')
		checkRevocation(t, f, clientapi.OpWindowClose, "dir-0")
		if strings.Contains(w.painted(), "K7Q-4MZ") || w.screen.requestID != "" || w.screen.card.ID != "" {
			t.Fatal("withdrawn card still shown")
		}
	})
	n4Case("LockKeyLocksDesk", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			f := newControlPeer(t)
			w := f.worker()
			w.press('l')
			if w.screen.confirm.Op != "" {
				t.Fatal("lowercase l opened a prompt")
			}
			w.press('L')
			if line := w.screen.confirm.Line(); line != "Lock this desk? Only the seat or root can unlock it." || !strings.Contains(w.painted(), line) {
				t.Fatal(line)
			}
			f.checkOperations(0)
			old := f.parent
			w.press('y')
			if w.screen.waiting == "" {
				t.Fatal("parent did not disconnect")
			}
			w.next()
			checkLocked(t, w)
			if f.parent == old || w.screen.note != "Desk locked. Unlock it on the seat." {
				t.Fatalf("reconnect: %s", w.painted())
			}
			checkRevocation(t, f, clientapi.OpDeskLock, "dir-0")
		})
	})
	n4Case("LockKeyReceiptLost", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			f := newControlPeer(t)
			f.loseLockReceipt = true
			w := f.worker()
			w.press('L')
			w.press('y')
			if w.screen.waiting == "" {
				t.Fatal("expected reconnect")
			}
			w.next()
			checkLocked(t, w)
			if w.screen.note != "" {
				t.Fatalf("claimed a receipt: %q", w.screen.note)
			}
			f.checkOperations(0, clientapi.OpDeskLock)
		})
	})
	n4Case("CloseAndLockNeedConfirmation", func(t *testing.T) {
		f := newControlPeer(t)
		w := f.worker()
		w.press('w')
		f.approveWorkerWindow(w)
		before := f.requestIndex()
		for _, key := range []byte{'c', 'L'} {
			w.press(key)
			w.press('n')
			if w.screen.confirm.Op != "" {
				t.Fatal("confirmation survived cancel")
			}
			w.press(key)
			if page := string(w.screen.paint(testRows, 30, time.Now())); !strings.Contains(page, "Enlarge terminal to confirm") {
				t.Fatalf("narrow screen: %s", page)
			}
			w.keys <- deskKey{w.screen, 'y', testRows, 30, 0}
			w.next()
			f.checkOperations(before)
		}
		r, keyboard, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		defer r.Close()
		defer keyboard.Close()
		keys := new(deskTerminal).readKeys(t.Context(), r)
		for _, part := range []string{"\x1b[200~", "c", "y", "L", "y", "\x1b[201~"} {
			if _, err := keyboard.WriteString(part); err != nil {
				t.Fatal(err)
			}
			k := <-keys
			if k.err != nil {
				t.Fatal(k.err)
			}
			var key byte
			if len(k.data) == 1 {
				key = k.data[0]
			}
			w.press(key)
			if w.screen.confirm.Op != "" {
				t.Fatalf("paste opened %s", w.screen.confirm.Op)
			}
		}
		f.checkOperations(before)
		f.mu.Lock()
		f.refuseOp = clientapi.OpWindowClose
		f.mu.Unlock()
		w.press('c')
		w.press('y')
		if !strings.Contains(w.screen.note, "forbidden") || w.screen.selection().Epoch != 7 {
			t.Fatalf("after refusal: %s", w.painted())
		}
		f.checkOperations(before, clientapi.OpWindowClose)
	})
	n4Case("LockedHeaderShown", func(t *testing.T) {
		f := newControlPeer(t)
		f.locked = true
		checkLocked(t, f.worker())
	})
}

func TestDeskRevokeOnDirectory(t *testing.T) {
	for _, key := range []byte{'L', 'c'} {
		synctest.Test(t, func(t *testing.T) {
			f := newControlPeer(t)
			w := f.worker()
			w.press('w')
			f.approveWorkerWindow(w)
			// The row disappears, but the parent's directory can still receive
			// either operation. Lock also works when the change happens on y.
			if key == 'L' {
				w.press(key)
			}
			f.mu.Lock()
			f.noRows = true
			f.mu.Unlock()
			if key == 'c' {
				for range 2 {
					w.next()
					if page := w.painted(); strings.Contains(page, "control window open") || !strings.Contains(page, "window status unavailable") {
						t.Fatal("missing row still reports a window state")
					}
					f.mu.Lock()
					f.epoch = 0 // the seat closes it while the row is absent
					f.mu.Unlock()
				}
				w.press(key)
			}
			w.press('y')
			if key == 'c' {
				checkRevocation(t, f, clientapi.OpWindowClose, "dir-0")
			} else {
				checkRevocation(t, f, clientapi.OpDeskLock, "dir-0")
				w.next()
			}
		})
	}
}

// The row can vanish after the window request and before the seat's decision:
// no epoch is remembered yet. The header must not claim a pending decision and
// the comparison code must not stay up while the row cannot be queried, but
// the request still permits the connection-wide close.
func TestDeskRowVanishesBeforeApproval(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newControlPeer(t)
		w := f.worker()
		w.press('w')
		if page := w.painted(); !strings.Contains(page, "seat decision pending") || !strings.Contains(page, "K7Q-4MZ") {
			t.Fatalf("before the row vanishes: %s", page)
		}
		f.mu.Lock()
		f.noRows = true
		f.mu.Unlock()
		w.next()
		page := w.painted()
		for _, shown := range []string{"seat decision pending", "K7Q-4MZ", "control window open"} {
			if strings.Contains(page, shown) {
				t.Fatalf("a missing row still shows %q: %s", shown, page)
			}
		}
		if !strings.Contains(page, "window status unavailable") {
			t.Fatalf("a missing row does not say its status is unavailable: %s", page)
		}
		w.press('c')
		w.press('y')
		checkRevocation(t, f, clientapi.OpWindowClose, "dir-0")
	})
}

// The selected row vanishes while another lead stays in the directory. Two
// refreshes later the desk must still hold the connection-wide close of the
// request or window this parent made: the second refresh does not move the
// selection to the other lead and forget the card and the epoch.
func TestDeskRowVanishesWhileAnotherStays(t *testing.T) {
	for _, approved := range []bool{false, true} {
		name := "pending"
		if approved {
			name = "open"
		}
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := newControlPeer(t)
				other := f.row
				other.ProjectID, other.LeadRole, other.BindingID = "other", "other/lead", "binding-other"
				other.Target = other.DirectoryTarget.ID()
				f.others = []clientapi.DirectoryRow{other}
				w := f.worker()
				w.press('w')
				if approved {
					f.approveWorkerWindow(w)
				}
				f.mu.Lock()
				f.noRows = true
				f.mu.Unlock()
				for range 2 {
					w.next()
					if page := w.painted(); strings.Contains(page, "control window open") || !strings.Contains(page, "window status unavailable") {
						t.Fatalf("after a refresh without the selected row: %s", page)
					}
				}
				w.press('c')
				w.press('y')
				checkRevocation(t, f, clientapi.OpWindowClose, "dir-0")
			})
		})
	}
}

// The selected row vanishes after the window request and returns, as the only
// row, before the desk has read the seat's approval. The desk must find its
// lead again and read the window status, so that the connection-wide close
// stays offered after the card expires.
func TestDeskRowReturnsAfterApproval(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newControlPeer(t)
		w := f.worker()
		w.press('w')
		f.mu.Lock()
		f.epoch, f.pending, f.noRows = 7, "", true // approved on the seat, row gone
		f.mu.Unlock()
		w.next()
		if page := w.painted(); !strings.Contains(page, "window status unavailable") {
			t.Fatalf("without the row: %s", page)
		}
		for range 40 { // the 1 minute card runs out with the row still absent
			w.next()
		}
		if w.screen.card.ID != "" || !w.screen.can(clientapi.OpWindowClose) {
			t.Fatal("close unavailable after the card expired with its row absent")
		}
		f.mu.Lock()
		f.noRows = false
		f.mu.Unlock()
		for range 40 {
			w.next()
		}
		if page := w.painted(); !strings.Contains(page, "control window open") || !w.screen.can(clientapi.OpWindowClose) {
			t.Fatalf("after the row returned and the card expired: %s", page)
		}
		w.press('c')
		w.press('y')
		checkRevocation(t, f, clientapi.OpWindowClose, "dir-0")
	})
}

// The seat denies the request while the row is listed. The status read then
// shows neither a pending request nor an open window, so the desk holds no
// request any more: a row that vanishes afterwards must not bring back the
// connection-wide close, and a row that stays must not be kept from the
// automatic selection of the sole row.
func TestDeskDeniedRequestIsRetired(t *testing.T) {
	t.Run("close not offered", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			f := newControlPeer(t)
			w := f.worker()
			w.press('w')
			f.mu.Lock()
			f.pending = "" // denied on the seat
			f.mu.Unlock()
			w.next()
			f.mu.Lock()
			f.noRows = true
			f.mu.Unlock()
			for range 3 {
				w.next()
				if w.screen.can(clientapi.OpWindowClose) {
					t.Fatal("close offered for a request the seat denied")
				}
			}
			w.press('c')
			if op := w.screen.confirm.Op; op != "" {
				t.Fatalf("a denied request opened the confirmation %q", op)
			}
			if got := f.effects(); len(got) != 0 {
				t.Fatalf("a denied request's close sent %+v", got)
			}
		})
	})
	t.Run("sole row is selected", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			f := newControlPeer(t)
			other := f.row
			other.ProjectID, other.LeadRole, other.BindingID = "other", "other/lead", "binding-other"
			other.Target = other.DirectoryTarget.ID()
			w := f.worker()
			w.press('w')
			f.mu.Lock()
			f.pending = "" // denied on the seat
			f.mu.Unlock()
			w.next()
			f.mu.Lock()
			f.noRows, f.others = true, []clientapi.DirectoryRow{other}
			f.mu.Unlock()
			for range 3 {
				w.next()
			}
			if got := w.screen.row().Target; got != other.Target {
				t.Fatalf("selected %q after the denied request's row vanished, want %q", got, other.Target)
			}
		})
	})
	// A status read the daemon refuses (the row left between the directory
	// read and the status read, say) is no reason to end the live session:
	// ending it closes the parent, and the daemon withdraws the request the
	// desk promises to keep. The worker below is the live path.
	statusRefused := func(t *testing.T) (*controlFixture, *controlWorker) {
		f := newControlPeer(t)
		w := f.worker()
		w.press('w')
		f.mu.Lock()
		f.pending, f.refuseOp = "", clientapi.OpWindowStatus // the denial cannot be read
		f.mu.Unlock()
		w.next()
		return f, w
	}
	t.Run("unreadable status keeps the live desk and the request", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			f, w := statusRefused(t)
			if w.screen.requestID != windowID || !w.screen.can(clientapi.OpWindowClose) {
				t.Fatal("desk lost the request while its status was unavailable")
			}
			page := w.painted()
			if !strings.Contains(page, "window status unavailable") || strings.Contains(page, "K7Q-4MZ") {
				t.Fatalf("unreadable status must show no window state and no comparison code: %s", page)
			}
			for _, op := range []string{clientapi.OpWindowRequest, clientapi.OpStartRequest, clientapi.OpLeadStart, clientapi.OpLeadStop, clientapi.OpBrakeStop} {
				if w.screen.can(op) {
					t.Fatalf("%s offered from a status the desk could not read", op)
				}
			}
			f.mu.Lock()
			f.refuseOp = ""
			f.mu.Unlock()
			w.next()
			if w.screen.requestID != "" || w.screen.can(clientapi.OpWindowClose) {
				t.Fatal("desk retained the request after reading the denial")
			}
			if page := w.painted(); strings.Contains(page, "window status unavailable") || !strings.Contains(page, "no active control window") {
				t.Fatalf("a readable status must replace the unavailable notice: %s", page)
			}
		})
	})
	t.Run("unreadable status still lets the desk close its request", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			f, w := statusRefused(t)
			w.press('c')
			if w.screen.confirm.Op != clientapi.OpWindowClose {
				t.Fatalf("close confirmation = %q", w.screen.confirm.Op)
			}
			w.press('y')
			checkRevocation(t, f, clientapi.OpWindowClose, "dir-0")
			if w.screen.requestID != "" {
				t.Fatal("desk kept the request it closed")
			}
		})
	})
	// The next refresh after a refused read finds the row listed but hello no
	// longer offers window.status (the seat denied the request and root opened
	// a break-glass window before the desk read the denial). The desk has no
	// status reply to support a pending decision, so the comparison code must
	// stay hidden, and the request it holds stays closable.
	t.Run("unoffered status after a refused read hides the card", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			f, w := statusRefused(t)
			f.mu.Lock()
			f.omitStatusOp = true
			f.mu.Unlock()
			w.next()
			checkStatusUnreadable(t, w)
		})
	})
	t.Run("status no longer offered while the decision is pending", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			f := newControlPeer(t)
			w := f.worker()
			w.press('w')
			if page := w.painted(); !strings.Contains(page, "seat decision pending") || !strings.Contains(page, "K7Q-4MZ") {
				t.Fatalf("before the status is withdrawn: %s", page)
			}
			f.mu.Lock()
			f.omitStatusOp = true
			f.mu.Unlock()
			w.next()
			checkStatusUnreadable(t, w)
		})
	})
	// Only a refusal is read as an unavailable status. A lost connection or
	// an answer that is not a status still ends the session, as before.
	t.Run("other status failures still end the refresh", func(t *testing.T) {
		for name, failure := range map[string]error{
			"lost connection": io.ErrClosedPipe,
			"bad response":    fmt.Errorf("%w: not a status", clientapi.ErrBadResponse),
		} {
			t.Run(name, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					f := newControlPeer(t)
					conn, _ := f.dial()
					c, err := openDesk(t.Context(), conn)
					if err != nil {
						t.Fatal(err)
					}
					defer c.Close()
					var s deskState
					if err := s.refresh(t.Context(), statusFails{c, failure}); !errors.Is(err, failure) {
						t.Fatalf("refresh = %v, want %v", err, failure)
					}
				})
			})
		}
	})
}

// checkStatusUnreadable checks a screen whose window status cannot be read
// while the desk holds a request: no window state, no pending claim and no
// comparison code, no command but the close of the request.
func checkStatusUnreadable(t *testing.T, w *controlWorker) {
	t.Helper()
	page := w.painted()
	if !strings.Contains(page, "window status unavailable") || strings.Contains(page, "K7Q-4MZ") || strings.Contains(page, "seat decision pending") {
		t.Fatalf("unreadable status must show no window state, no pending claim and no comparison code: %s", page)
	}
	if w.screen.requestID != windowID || !w.screen.can(clientapi.OpWindowClose) {
		t.Fatal("desk lost the request it cannot read")
	}
	for _, op := range []string{clientapi.OpWindowRequest, clientapi.OpStartRequest, clientapi.OpLeadStart, clientapi.OpLeadStop} {
		if w.screen.can(op) {
			t.Fatalf("%s offered from a status the desk could not read", op)
		}
	}
}

// Only a refused window.status read keeps the session (see the test above).
// The other failures of that read follow the rules of every read: a lost
// connection reconnects the desk as a viewer with nothing carried over, and a
// malformed reply or any other refusal ends the session.
func TestDeskStatusReadFailures(t *testing.T) {
	t.Run("lost connection reconnects as a viewer", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			f := newControlPeer(t)
			w := f.worker()
			w.press('w')
			f.mu.Lock()
			old := f.parent
			f.dropOp = clientapi.OpWindowStatus
			f.mu.Unlock()
			w.next()
			if w.screen.waiting == "" {
				t.Fatal("a lost connection during the status read did not reach the reconnect screen")
			}
			w.next()
			f.mu.Lock()
			fresh := f.parent != old
			f.mu.Unlock()
			if !fresh || w.screen.waiting != "" || w.screen.requestID != "" || w.screen.card.ID != "" || w.screen.can(clientapi.OpWindowClose) {
				t.Fatalf("the new parent inherited the old request: %s", w.painted())
			}
			if page := w.painted(); strings.Contains(page, "K7Q-4MZ") || strings.Contains(page, "seat decision pending") {
				t.Fatalf("the new parent shows the old card: %s", page)
			}
		})
	})
	for name, tc := range map[string]struct {
		set  func(*controlFixture)
		want func(error) bool
	}{
		"malformed status": {
			func(f *controlFixture) { f.badStatus = true },
			func(err error) bool { return errors.Is(err, clientapi.ErrBadResponse) },
		},
		"other refusal": {
			func(f *controlFixture) { f.refuseOp, f.refuseCode = clientapi.OpWindowStatus, clientapi.CodeInternal },
			func(err error) bool {
				var refusal *clientapi.Error
				return errors.As(err, &refusal) && refusal.Code == clientapi.CodeInternal
			},
		},
	} {
		t.Run(name+" ends the session", func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := newControlPeer(t)
				w, done := f.startWorker()
				w.next()
				w.press('w')
				f.mu.Lock()
				tc.set(f)
				f.mu.Unlock()
				select {
				case err := <-done:
					if !tc.want(err) {
						t.Fatalf("session ended with %v", err)
					}
				case <-w.updates:
					t.Fatal("the desk published another screen instead of ending")
				}
			})
		})
	}
}

// statusFails makes the window.status read fail with err and passes the rest
// to the real connection.
type statusFails struct {
	deskRPC
	err error
}

func (s statusFails) Call(ctx context.Context, target, op string, params, result any) error {
	if op == clientapi.OpWindowStatus {
		return s.err
	}
	return s.deskRPC.Call(ctx, target, op, params, result)
}

// Every confirmation must be confirmable on a 60-column terminal for the
// fixture's lead, as the close prompt is: a prompt that does not fit makes
// the desk say "Enlarge terminal to confirm" and the action cannot be taken.
func TestDeskConfirmationsFitSixtyColumns(t *testing.T) {
	fits := func(t *testing.T, w *controlWorker, what string) {
		t.Helper()
		line := w.screen.confirm.Line()
		if page := string(w.screen.paint(testRows, 60, time.Now())); line == "" || !w.screen.fits(testRows, 60) || !strings.Contains(page, "y confirm") || strings.Contains(page, "Enlarge terminal") {
			t.Fatalf("%s prompt %q (%d bytes) on 60 columns: %s", what, line, len(line), page)
		}
		checkMissedFooter(t, w.screen)
		w.press('n')
	}
	for _, first := range []bool{false, true} {
		name := "recorded launch"
		if first {
			name = "first launch"
		}
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := newControlPeer(t)
				if first {
					f.row.Launch = nil
				}
				f.interruptOffered, f.interruptGranted = true, true
				w := f.worker()
				w.press('w')
				f.approveWorkerWindow(w)
				if !first {
					w.press('x')
					fits(t, w, "stop")
					w.press('b')
					fits(t, w, "brake-stop")
					w.press('i')
					fits(t, w, "interrupt")
				}
				w.press('s')
				f.mu.Lock()
				f.pending, f.approved = "", true
				f.mu.Unlock()
				w.next()
				w.press('s')
				fits(t, w, "start")
			})
		})
	}
}

func TestDeskDirectoryRevocationOffer(t *testing.T) {
	for _, directoryOffers := range []bool{false, true} {
		synctest.Test(t, func(t *testing.T) {
			f := newControlPeer(t)
			w := f.worker()
			w.press('w')
			f.mu.Lock()
			f.omitWindowOps = directoryOffers
			if !directoryOffers {
				f.directoryOps = []string{clientapi.OpDirectoryList}
			}
			f.mu.Unlock()
			w.next()
			for _, op := range []string{clientapi.OpWindowClose, clientapi.OpDeskLock} {
				if got := w.screen.can(op); got != directoryOffers {
					t.Errorf("%s offered = %t, directory offer = %t", op, got, directoryOffers)
				}
			}
		})
	}
}

func TestDeskCloseAfterDenial(t *testing.T) {
	for _, state := range []string{"pending", "open"} {
		t.Run(state, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f, w := deskStart(t, state, true)
				w.press('c')
				f.setWorld(deskWorld{"ended", "readable"})
				before := f.requestIndex()
				w.press('y')
				f.checkOperations(before)
			})
		})
	}
}

func TestDeskLockAfterRowDisappears(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newControlPeer(t)
		f.locked = true
		w := f.worker()
		checkLocked(t, w)
		f.mu.Lock()
		f.locked, f.noRows = false, true
		f.mu.Unlock()
		w.next()
		if page := w.painted(); strings.Contains(page, "desk locked") || !strings.Contains(page, "L lock desk") {
			t.Fatal("old row lock suppressed directory lock")
		}
		w.press('L')
		w.press('y')
		w.next() // reconnected viewer
		checkRevocation(t, f, clientapi.OpDeskLock, "dir-0")
	})
}
