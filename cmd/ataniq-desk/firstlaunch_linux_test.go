package main

import (
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"ataniq/internal/clientapi"
)

func (w *controlWorker) painted() string {
	return string(w.screen.paint(testRows, testCols, time.Now()))
}

func (f *controlFixture) approveWorkerWindow(w *controlWorker) {
	f.t.Helper()
	f.mu.Lock()
	f.epoch, f.pending = 7, ""
	f.mu.Unlock()
	w.next()
	if w.screen.selection().Epoch != 7 {
		f.t.Fatal("window did not open on this connection")
	}
}

func (f *controlFixture) operation(op string) clientapi.Request {
	f.t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	var matches []clientapi.Request
	for _, r := range f.requests {
		if r.Op == op {
			matches = append(matches, r)
		}
	}
	if len(matches) != 1 {
		f.t.Fatalf("got %d calls of %s", len(matches), op)
	}
	return matches[0]
}

func init() {
	n4Case("FirstLaunchWindowRequested", func(t *testing.T) {
		f := newControlPeer(t)
		f.row.Launch = nil
		w := f.worker()
		page := w.painted()
		if !strings.Contains(page, "w request window") || strings.Contains(page, "v view") || strings.Contains(page, "x stop") {
			t.Fatalf("footer: %s", page)
		}
		w.press('w')
		r := f.operation(clientapi.OpWindowRequest)
		req, ok := clientapi.DecodeWindowRequest(r.Params)
		if !ok || r.Target != f.row.Target || !slices.Equal(req.Targets, []clientapi.WindowTarget{{Target: f.row.Target}}) || !slices.Equal(req.Ops, []string{"stop", "start"}) || len(req.Nonce) != 32 || !strings.Contains(w.painted(), "K7Q-4MZ") {
			t.Fatalf("window request: %+v", r)
		}
		f.approveWorkerWindow(w)
		if page = w.painted(); !strings.Contains(page, "s request start") || strings.Contains(page, "x stop") {
			t.Fatalf("open footer: %s", page)
		}
		w.press('s')
		r = f.operation(clientapi.OpStartRequest)
		cmd, err := clientapi.DecodeLeadCommand(r.Op, r.Params)
		if err != nil || cmd.Launch != "" || cmd.WindowEpoch != 7 {
			t.Fatalf("start request: %+v %v", cmd, err)
		}
	})
	n4Case("FirstLaunchStaleRowNotOffered", func(t *testing.T) {
		f := newControlPeer(t)
		f.row.Launch = nil
		f.row.Stale = true
		w := f.worker()
		if strings.Contains(w.painted(), "w request window") {
			t.Fatal("stale first launch offered")
		}
		before := f.requestIndex()
		w.press('w')
		f.checkOperations(before)
	})
	n4Case("FirstLaunchStartConfirmation", func(t *testing.T) {
		f := newControlPeer(t)
		f.row.Launch = nil
		w := f.worker()
		w.press('w')
		f.approveWorkerWindow(w)
		w.press('s')
		f.mu.Lock()
		f.pending, f.approved = "", true
		f.mu.Unlock()
		w.next()
		w.press('s')
		if got := w.screen.confirm.Line(); got != "Start tools/lead (first launch) with its seat card?" {
			t.Fatalf("confirmation: %q", got)
		}
		w.press('y')
		r := f.operation(clientapi.OpLeadStart)
		cmd, err := clientapi.DecodeLeadCommand(r.Op, r.Params)
		if err != nil || r.Target != f.row.Target || cmd.Launch != "" || cmd.WindowEpoch != 7 || cmd.Card != startID {
			t.Fatalf("start: %+v %v", cmd, err)
		}
		f.mu.Lock()
		f.row.Launch = &clientapi.DirectoryLaunch{Epoch: 1, Intent: strings.Repeat("a", 32)}
		f.approved = false
		f.mu.Unlock()
		w.next()
		if sel := w.screen.selection(); sel.Launch == "" || sel.Epoch != 7 || sel.CardID != "" {
			t.Fatalf("rebound selection: %+v", sel)
		}
	})
}

func TestDeskStartOfferAfterFirstLaunchRowGoesStale(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newControlPeer(t)
		f.row.Launch = nil
		w := f.worker()
		w.press('w')
		f.approveWorkerWindow(w)
		for _, op := range []string{clientapi.OpStartRequest, clientapi.OpLeadStart} {
			if op == clientapi.OpLeadStart {
				f.mu.Lock()
				f.row.Stale, f.row.StaleReason = false, ""
				f.mu.Unlock()
				w.next()
				w.press('s')
				f.mu.Lock()
				f.pending, f.approved = "", true
				f.mu.Unlock()
				w.next()
			}
			if !w.screen.can(op) {
				t.Fatalf("missing fresh %s", op)
			}
			f.mu.Lock()
			f.row.Stale, f.row.StaleReason = true, "home-unreachable"
			f.mu.Unlock()
			w.next() // hello still offers the operation, directory.list is stale
			if !w.screen.offered(op) || w.screen.can(op) {
				t.Errorf("stale first-launch row did not suppress %s", op)
			}
		}
	})
}
