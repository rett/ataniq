package main

import (
	"maps"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"ataniq/internal/clientapi"
)

func TestDeskCodeNeedsStatus(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newControlPeer(t)
		w := f.worker()
		f.setWorld(deskWorld{"ended", "refused"})
		w.press('w')
		if strings.Contains(w.painted(), "K7Q-4MZ") {
			t.Fatal("painted a code before a status confirmed the card")
		}
		if w.screen.requestID != windowID {
			t.Fatal("lost the unconfirmed request")
		}
	})
}

func TestDeskWindowScope(t *testing.T) {
	for _, closed := range []bool{false, true} {
		name := "connection opening"
		if closed {
			name = "empty status"
		}
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f, w := deskStart(t, "open", true)
				f.mu.Lock()
				f.otherClosed = closed
				f.mu.Unlock()
				before := f.requestIndex()
				w.press('j')
				other := f.others[0]
				st := w.screen.status
				if !w.observe().second || st.Outcome != readOK || st.Target != other.Target || st.Launch != other.Launch.ID() || (st.Epoch == 0) != closed {
					t.Fatalf("second row's status = %+v", st)
				}
				if !slices.Contains(w.screen.caps[other.Target], clientapi.OpWindowRequest) {
					t.Fatal("second row must independently offer w")
				}
				for _, k := range []byte("wsx") {
					w.press(k)
				}
				f.checkOperations(before)
				if w.screen.confirm.Op != "" || w.screen.requestID != windowID || w.screen.viewAt(time.Now()).Header == headerOpen || !w.screen.can(clientapi.OpWindowClose) {
					t.Fatal("used or lost the first row's opening on the second row")
				}
				f.mu.Lock()
				f.refuseOp = clientapi.OpWindowStatus
				f.mu.Unlock()
				w.next()
				if w.screen.requestID != windowID || w.screen.status.Outcome != readRefused {
					t.Fatal("refusal on second row lost held request")
				}
				w.press('c')
				w.press('y')
				checkRevocation(t, f, clientapi.OpWindowClose, "dir-0")

			})
		})
	}

}

func TestDeskWindowDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newControlPeer(t)
		w := f.worker()
		w.press('w')
		f.mu.Lock()
		f.windowLifetime = time.Second
		f.mu.Unlock()
		f.approveWorkerWindow(w)
		time.Sleep(time.Second)
		before := f.requestIndex()
		if strings.Contains(w.painted(), "control window open") {
			t.Error("showed an open window at its deadline")
		}
		w.press('s')
		f.checkOperations(before)
	})
}

func TestDeskStatusEvidence(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		_, w := deskStart(t, "open", true)
		s := w.screen.deskState
		s.status.Locked = true // decoder refuses this inconsistent combination
		if v := s.viewAt(time.Now()); v.Ops.StartRequest || v.Ops.Stop {
			t.Error("locked view offered a window control")
		}
		s.status.Locked = false
		s.index = 1 // selection changed while status and card still refer to A
		if v := s.viewAt(time.Now()); v.Ops.StartRequest || v.Ops.Stop {
			t.Error("accepted a status read for another selection")
		}
		s.index = 0
		s.card = clientapi.DeskCard{ID: windowID, Code: "K7Q-4MZ", Expires: time.Now().Add(time.Minute)}
		s.status.PendingID = startID
		if s.viewAt(time.Now()).Code {
			t.Error("showed a code for a different pending ID")
		}
		s.requestID = ""
		s.card = clientapi.DeskCard{}
		s.status = statusRead{}
		s.caps = maps.Clone(s.caps)
		s.caps[s.row().Target] = []string{clientapi.OpWindowStatus, clientapi.OpWindowRequest}
		if s.can(clientapi.OpWindowRequest) {
			t.Error("treated a zero status as a successful read")
		}
	})
}

func TestDeskExpiredRequestHeader(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f, w := deskStart(t, "pending", true)
		f.mu.Lock()
		f.lateExpiry = true
		f.mu.Unlock()
		w.next()
		if !strings.Contains(w.painted(), "request pending or unknown") || !w.screen.can(clientapi.OpWindowClose) {
			t.Fatal("expired card hid the unresolved request")
		}
	})
}

// Selection keys pin an unresolved request. Exercise a changed selection
// directly on the same authenticated parent to check the state mapper and
// status reconciliation even when the key handler could not get there.
func TestDeskExpiredCardOnAnotherRow(t *testing.T) {
	f := newControlPeer(t)
	other := addOtherLead(f)
	c, peerErr := f.dial()
	if peerErr != nil {
		t.Fatal(peerErr)
	}
	client, err := openDesk(t.Context(), c)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	var s deskState
	refresh := func() {
		t.Helper()
		if err := s.refresh(t.Context(), client); err != nil {
			t.Fatal(err)
		}
	}
	refresh()
	if err := s.request(t.Context(), client, clientapi.OpWindowRequest); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	f.lateExpiry = true
	f.mu.Unlock()
	refresh()
	if s.card.ID != "" || s.requestID != windowID {
		t.Fatal("request should outlive its card")
	}
	s.index = 1
	refresh()
	in := s.viewInput(time.Now())
	if in.Selected.Target != other.Target || in.Read.Outcome != readOK || in.Read.Target != other.Target || in.Read.PendingID != "" || in.Read.Epoch != 0 || in.match(in.RequestRow) != otherTarget {
		t.Fatalf("changed selection: %+v", in)
	}
	before := f.requestIndex()
	if err := s.request(t.Context(), client, clientapi.OpWindowRequest); err != nil {
		t.Fatal(err)
	}
	f.checkOperations(before)
	v := deriveView(in)
	if !v.Ops.Close || v.Select || v.Ops.Request || v.Code {
		t.Fatalf("unresolved request on another row: %+v", v)
	}
}

func TestDeskViewInputFromSession(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f, w := deskStart(t, "open", true)
		w.press('s')
		row := clientapi.WindowTarget{Target: f.row.Target, Launch: f.row.Launch.ID()}
		now := time.Now()
		in := w.screen.viewInput(now)
		if in.Now != now || in.Read.Locked || in.Rows != 2 || in.Selected != row {
			t.Fatalf("selection and clock: %+v", in)
		}
		if in.RequestRow != row || in.RequestID != windowID || !in.Opened || in.StartRow != row || in.StartID != startID || in.StartEpoch != 7 || in.Card.ID != startID {
			t.Fatalf("held request and cards: %+v", in)
		}
		if in.Read.Outcome != readOK || in.Read.Target != row.Target || in.Read.Launch != row.Launch || in.Read.Epoch != 7 || in.Read.OpenedRequest != windowID || in.Read.PendingID != startID {
			t.Fatalf("status read: %+v", in.Read)
		}
		if !slices.Equal(in.DirectoryOps, []string{clientapi.OpDirectoryList, clientapi.OpWindowClose, clientapi.OpDeskLock}) || !slices.Contains(in.RowOps, clientapi.OpStartRequest) {
			t.Fatalf("offers: row %v, directory %v", in.RowOps, in.DirectoryOps)
		}
		for _, tc := range []struct {
			view    string
			outcome readOutcome
			match   rowMatch
		}{{"refused", readRefused, sameRow}, {"unoffered", notOffered, sameRow}, {"gone", notRead, noRow}} {
			f.setWorld(deskWorld{"start", tc.view})
			w.next()
			in = w.screen.viewInput(now)
			if in.Read.Outcome != tc.outcome || in.Read.Target != in.Selected.Target || in.Read.Launch != in.Selected.Launch || in.Read.OpenedRequest != "" || in.Read.PendingID != "" || in.RequestRow != row || in.match(in.RequestRow) != tc.match || in.Card.ID != startID {
				t.Fatalf("%s mapped to %+v", tc.view, in)
			}
		}
	})
}

// A retained start card for another launch must be discarded even if the
// daemon no longer offers status on the selected row.
func TestDeskDiscardMismatchedStartCard(t *testing.T) {
	f := newControlPeer(t)
	f.omitStatusOp = true
	conn, _ := f.dial()
	c, err := openDesk(t.Context(), conn)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	s := deskState{rows: []clientapi.DirectoryRow{f.row}, startTarget: f.row.Target, startLaunch: "old", startCard: startID, card: clientapi.DeskCard{ID: startID, Expires: time.Now().Add(time.Minute)}}
	if err := s.refresh(t.Context(), c); err != nil {
		t.Fatal(err)
	}
	if s.startCard != "" || s.card.ID != "" {
		t.Fatal("retained a start card for another launch after refresh")
	}
}

func TestDeskBreakGlassOnRequestedRow(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f, w := deskStart(t, "open", true)
		w.press('j')
		f.mu.Lock()
		f.omitStatusOp = true
		count := 2
		f.row.Coordinators = &count
		f.mu.Unlock()
		w.press('k')
		in := w.screen.viewInput(time.Now())
		v := deriveView(in)
		if in.Read.Outcome != notOffered || in.Read.Target != f.row.Target || v.Header != headerUnavailable || !v.Ops.Close || !v.Ops.Brake || v.Ops.Stop || v.Ops.Start || v.Ops.StartRequest {
			t.Fatalf("break-glass controls: %+v", v)
		}
		before := f.requestIndex()
		w.press('x')
		w.press('s')
		w.press('b')
		w.press('y')
		f.checkOperations(before, clientapi.OpBrakeStop)
	})
}

func TestDeskConfirmedStopRechecksPermission(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f, w := deskStart(t, "open", false)
		w.press('x')
		before := f.requestIndex()
		f.mu.Lock()
		f.windowLifetime = 0 // the reread keeps the same selection, count, card and epoch
		f.mu.Unlock()
		w.press('y')
		f.checkOperations(before)
		if !strings.Contains(w.screen.note, "cancelled") {
			t.Fatal("expired permission did not cancel stop")
		}
	})
}

func TestDeskSupersededPromptKey(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f, w := deskStart(t, "open", true)
		w.press('x')
		old := w.screen
		w.press('n')
		w.press('x')
		before := f.requestIndex()
		w.keys <- deskKey{old, 'y', testRows, testCols, 0}
		w.next()
		if w.screen.confirm.Op != clientapi.OpLeadStop {
			t.Fatal("stale key consumed the new confirmation")
		}
		f.checkOperations(before)
	})
}

func TestDeskMoveForgetsPreviousRead(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f, w := deskStart(t, "open", true)
		for _, key := range []byte("jk") {
			state := w.screen.deskState
			if !state.moveSelection(key) || state.status.Outcome != notRead || state.row().Target != f.others[0].Target || state.requestID != windowID {
				t.Fatalf("%c retained previous row evidence or lost the window", key)
			}
		}
	})
}

func TestDeskOffersOnlyConfirmableLeadCommands(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newControlPeer(t)
		f.row.LeadRole = "tools/lead extra"
		f.row.Target = f.row.DirectoryTarget.ID()
		w := f.worker()
		w.press('w')
		f.approveWorkerWindow(w)
		w.press('s') // request a card; this step does not interpolate a role
		f.mu.Lock()
		f.approved, f.pending = true, ""
		f.mu.Unlock()
		w.next()
		for _, hint := range []string{"b brake-stop", "x stop", "s start"} {
			if strings.Contains(w.painted(), hint) {
				t.Errorf("footer offered %s for unconfirmable role", hint)
			}
			w.press(hint[0])
			if w.screen.confirm.Op != "" {
				t.Fatal("opened unrenderable confirmation")
			}
		}
	})
}
