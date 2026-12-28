package main

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"ataniq/internal/clientapi"
)

func TestDeskRequestAcrossLaunches(t *testing.T) {
	for _, approved := range []bool{false, true} {
		name := "pending on original launch"
		if approved {
			name = "opened"
		}
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f, w := deskStart(t, "pending", true)
				if approved {
					f.approveWorkerWindow(w)
					w.press('s')
					f.mu.Lock()
					f.pending, f.approved = "", true
					f.mu.Unlock()
					w.next()
					before := f.requestIndex()
					w.press('j')
					if w.screen.row().Target != f.row.Target {
						t.Fatal("selection moved while holding the approved start card")
					}
					w.press('s')
					w.press('y')
					f.checkOperations(before, clientapi.OpLeadStart)
				}
				launch := &clientapi.DirectoryLaunch{Epoch: 13, Intent: strings.Repeat("b", 32)}
				f.mu.Lock()
				original := f.row.Launch
				held := original.ID()
				f.windowLaunch = &held
				f.row.Launch = launch
				if !approved {
					f.pending = "" // the replacement row has no pending card
				}
				f.mu.Unlock()
				w.next()
				if !approved {
					if w.screen.requestID != windowID || !w.screen.can(clientapi.OpWindowClose) || w.screen.can(clientapi.OpWindowRequest) || w.observe().code {
						t.Fatal("replacement launch lost the unresolved request or showed its code")
					}
					w.press('j')
					if w.screen.row().Target != f.row.Target {
						t.Fatal("replacement launch released selection")
					}
					f.mu.Lock()
					f.row.Launch, f.pending = original, windowID
					f.mu.Unlock()
					w.next()
					w.observe().check(t, "original launch returns", showsPending)
					f.setWorld(deskWorld{"ended", "readable"})
					w.next()
				} else {
					if w.screen.requestLaunch != original.ID() || !w.screen.can(clientapi.OpWindowClose) || w.screen.can(clientapi.OpLeadStop) {
						t.Fatal("used or lost the window while it still held the original launch")
					}
					f.mu.Lock()
					rebound := launch.ID()
					f.windowLaunch = &rebound
					f.mu.Unlock()
					w.next()
					if w.screen.requestLaunch != launch.ID() {
						t.Error("opening did not rebind to the new launch")
					}
					f.setWorld(deskWorld{"ended", "refused"})
					w.next()
					if w.screen.requestID != windowID {
						t.Fatal("refusal retired the opening")
					}
					f.setWorld(deskWorld{"ended", "readable"})
					w.next()
				}
				if w.screen.requestID != "" || w.screen.can(clientapi.OpWindowClose) || !w.screen.can(clientapi.OpWindowRequest) {
					t.Fatal("ended request still held after a successful read on its new launch")
				}
			})
		})
	}
}

func TestDeskRebindNeedsHeldLaunch(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f, w := deskStart(t, "open", true)
		before := f.requestIndex()
		f.mu.Lock()
		f.omitHeldLaunch = true // older peer reports the connection-wide ID
		f.row.Launch = &clientapi.DirectoryLaunch{Epoch: 13, Intent: strings.Repeat("c", 32)}
		f.mu.Unlock()
		select {
		case screen := <-w.updates:
			t.Fatalf("published ambiguous opening with epoch %d", screen.status.Epoch)
		case err := <-w.done:
			w.stopped = true
			if !errors.Is(err, clientapi.ErrBadResponse) {
				t.Fatalf("ambiguous opening: %v", err)
			}
		}
		f.checkOperations(before)
	})
}

func TestDeskStartNeedsItsOwnApproval(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f, w := deskStart(t, "open", true)
		w.press('s')
		f.mu.Lock()
		f.approveOnStatus = true // A is approved between hello and status
		f.mu.Unlock()
		w.next()
		if w.screen.startCard != startID || w.screen.can(clientapi.OpLeadStart) {
			t.Error("approval between reads was lost or immediately actionable")
		}
		f.mu.Lock()
		f.noRows = true
		f.mu.Unlock()
		w.next() // forget the approved card while its grant remains live
		f.mu.Lock()
		f.noRows = false
		f.nextStartID = "cc-" + strings.Repeat("a", 32)
		f.mu.Unlock()
		w.next()
		w.press('s')
		if w.screen.startCard != f.nextStartID {
			t.Fatal("missing second pending card")
		}
		f.mu.Lock()
		f.pending = "" // deny B while hello still offers start for A
		f.mu.Unlock()
		w.next()
		if w.screen.startCard != "" || w.screen.can(clientapi.OpLeadStart) {
			t.Fatal("denied card inherited the first grant")
		}
	})
}

func TestDeskReplacementOpeningRetiresRequest(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f, w := deskStart(t, "open", true)
		f.mu.Lock()
		f.openingID = strings.Repeat("c", 32)
		f.mu.Unlock()
		w.next()
		if w.screen.requestID != "" || w.screen.can(clientapi.OpWindowClose) {
			t.Fatal("retained a request superseded by a different opening on the same row")
		}
	})
}

func TestDeskDeferredDecisionAtCardDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f, w := deskStart(t, "open", false)
		w.press('s')
		f.setWorld(deskWorld{"start", "refused"})
		time.Sleep(time.Until(w.screen.card.Expires))
		w.next()
		w.next() // read the refusal after the original deadline
		if w.screen.startCard != startID || w.observe().startCode || w.screen.can(clientapi.OpLeadStart) {
			t.Fatal("deferred decision lost the pending identity or enabled the start")
		}
		f.setWorld(deskWorld{"open", "readable"})
		f.mu.Lock()
		f.approved = true
		f.mu.Unlock()
		w.next()
		if !w.screen.can(clientapi.OpLeadStart) {
			t.Fatal("could not reconcile the settled grant")
		}
	})
}

func TestDeskLatePendingStartDecision(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f, w := deskStart(t, "open", false)
		w.press('s')
		f.mu.Lock()
		f.lateExpiry = true
		f.mu.Unlock()
		w.next()
		if w.screen.startCard != startID || w.observe().startCode || w.screen.can(clientapi.OpLeadStart) {
			t.Fatal("late pending status lost the card identity or exposed an expired offer")
		}
		f.mu.Lock()
		f.pending, f.approved = "", true
		f.mu.Unlock()
		w.next()
		if !w.screen.can(clientapi.OpLeadStart) {
			t.Fatal("matching live grant could not settle the pending card")
		}
	})
}

func TestDeskUnopenedRequestExpiresOnReplacementLaunch(t *testing.T) {
	for _, expired := range []bool{false, true} {
		name := "original request deadline"
		if expired {
			name = "card already expired on original row"
		}
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f, w := deskStart(t, "pending", true)
				deadline := w.screen.card.Expires
				f.mu.Lock()
				f.lateExpiry = expired
				f.mu.Unlock()
				w.next() // refresh the projection or discard the expired card
				if expired && w.screen.card.ID != "" {
					t.Fatal("expected expired card")
				}
				f.mu.Lock()
				f.row.Launch = &clientapi.DirectoryLaunch{Epoch: 13, Intent: strings.Repeat("b", 32)}
				f.pending = ""
				f.mu.Unlock()
				w.next()
				if !expired {
					if w.screen.requestID != windowID {
						t.Fatal("fresh request dropped on launch change")
					}
					time.Sleep(time.Until(deadline))
					w.next()
					w.next() // the worker has observed the request deadline
				}
				if w.screen.requestID != "" || w.screen.card.ID != "" || w.screen.can(clientapi.OpWindowClose) || !w.screen.can(clientapi.OpWindowRequest) || !w.screen.viewAt(time.Now()).Select {
					t.Fatal("expired request still pins the replacement launch")
				}
			})
		})
	}
}

func TestDeskWallStepDuringPendingReply(t *testing.T) {
	for _, op := range []string{clientapi.OpWindowRequest, clientapi.OpWindowStatus} {
		t.Run(op, func(t *testing.T) {
			f := newControlFixture(t)
			f.ready()
			if op == clientapi.OpWindowStatus {
				f.request()
			}
			paused, resume := f.pauseReplyWithWallOffset(op, -2*time.Minute)
			defer resume()
			expiry, remaining := "expires_at", "remaining_ns"
			if op == clientapi.OpWindowRequest {
				f.key("w")
			} else {
				expiry, remaining = "pending_expires_at", "pending_remaining_ns"
			}
			select {
			case result := <-paused:
				reply := result.(map[string]any)
				if !reply[expiry].(time.Time).Before(time.Now()) || reply[remaining] != time.Minute {
					t.Fatalf("expected past projection and one minute remaining, got %v and %v", reply[expiry], reply[remaining])
				}
			case <-time.After(5 * time.Second):
				t.Fatal("peer did not form the pending reply")
			}
			// Step the peer's wall forward to the desk's current wall while
			// the serialized expiry is in flight. Neither elapsed clock steps.
			f.mu.Lock()
			f.replyWallOffset = 0
			f.row.Launch = &clientapi.DirectoryLaunch{Epoch: 13, Intent: strings.Repeat("b", 32)}
			f.pending, f.dialog = "", true
			f.mu.Unlock()
			resume()
			f.sees(testRows-2, "Waiting on a dialog")
			// The information row can arrive before the footer of the same
			// picture, so wait for the footer itself and judge that snapshot.
			// In the status case the older footers offer close too, so only a
			// footer that follows the new information row counts.
			var footer string
			waitFor(t, "footer keeping the request on launch B after the "+op+" reply (a lost request never shows \"c close window\")", func() bool {
				text := f.screen.String()
				if strings.LastIndex(text, fmt.Sprintf("\x1b[%d;1H", testRows)) < strings.LastIndex(text, "Waiting on a dialog") {
					return false
				}
				footer = f.line(testRows)
				return strings.Contains(footer, "c close window") && strings.Contains(footer, "L lock desk")
			})
			if strings.Contains(footer, "w request window") {
				t.Fatalf("live request lost across %s reply on launch B: %q", op, footer)
			}
			if f.wholeLine(3) != ruleText("", testCols) {
				t.Fatal("replacement launch displayed the old comparison code")
			}
		})
	}
}

// The wire loses the monotonic reading. Check both sources of the deadline
// on a real clock (synctest's clock has no monotonic component).
func TestDeskRequestRetirementClock(t *testing.T) {
	f := newControlPeer(t)
	conn, _ := f.dial()
	c, err := clientapi.OpenDesk(conn)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	var s deskState
	refresh := func() {
		t.Helper()
		if err := s.refresh(t.Context(), c); err != nil {
			t.Fatal(err)
		}
	}
	checkClock := func(source string) {
		t.Helper()
		if s.requestExpires == s.requestExpires.Round(0) {
			t.Errorf("%s left a wall-only retirement deadline", source)
		}
	}
	refresh()
	if err := s.request(t.Context(), c, clientapi.OpWindowRequest); err != nil {
		t.Fatal(err)
	}
	checkClock("window.request")
	f.mu.Lock()
	f.lateExpiry = true
	f.mu.Unlock()
	refresh()
	checkClock("window.status")
	if s.requestExpires.After(time.Now()) {
		t.Fatal("ignored shortened pending deadline")
	}
	f.mu.Lock()
	f.row.Launch = &clientapi.DirectoryLaunch{Epoch: 13, Intent: strings.Repeat("b", 32)}
	f.pending = ""
	f.mu.Unlock()
	refresh()
	if s.requestID != "" || s.can(clientapi.OpWindowClose) {
		t.Fatal("kept the expired request on launch B")
	}
}

func TestDeskShorterDeadlineAfterCodeHidden(t *testing.T) {
	f := newControlFixture(t)
	f.ready()
	f.mu.Lock()
	f.replyWallOffset = -2 * time.Minute
	f.mu.Unlock()
	f.key("w")
	f.sees(1, "request pending or unknown")
	// The code row can arrive after the header of the same picture. The
	// footer comes after both, and only a held request offers close.
	waitFor(t, "footer of the pending request", func() bool {
		footer := f.line(testRows)
		return strings.Contains(footer, "c close window") && strings.Contains(footer, "L lock desk")
	})
	if code := f.wholeLine(3); code != ruleText("", testCols) {
		t.Fatalf("wall-expired comparison code still visible: %q", code)
	}

	// A subsequent status on the original launch corrects the remaining
	// lifetime to zero. Mark that reply in the frame before changing rows.
	f.mu.Lock()
	f.lateExpiry, f.dialog = true, true
	f.mu.Unlock()
	f.sees(testRows-2, "Waiting on a dialog")
	f.mu.Lock()
	f.row.Launch = &clientapi.DirectoryLaunch{Epoch: 13, Intent: strings.Repeat("b", 32)}
	f.pending, f.dialog = "", false
	f.mu.Unlock()
	var footer string
	waitFor(t, "retired request on replacement launch", func() bool {
		footer = f.line(testRows)
		return strings.Contains(footer, "w request window") && strings.Contains(footer, "L lock desk")
	})
	if strings.Contains(footer, "c close window") {
		t.Fatalf("launch B after corrected deadline: %q", footer)
	}
}
