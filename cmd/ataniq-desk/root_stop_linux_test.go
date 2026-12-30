package main

import (
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"ataniq/internal/clientapi"
)

func rootStatusFor(row clientapi.DirectoryRow) *clientapi.DeskStopStatus {
	n := 2
	return &clientapi.DeskStopStatus{
		Version: 1, Target: row.Target, Launch: row.Launch.ID(), Epoch: 7,
		ExpiresAt: time.Now().UTC().Add(time.Minute), Coordinators: &n,
	}
}

func TestDeskRootStop(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newControlPeer(t)
		f.rootStatus = rootStatusFor(f.row)
		w := f.worker()
		page := w.painted()
		if !strings.Contains(page, "ROOT stop-only") || !strings.Contains(page, "epoch 7") ||
			!strings.Contains(page, "x stop") || w.screen.can(clientapi.OpBrakeStop) ||
			w.screen.can(clientapi.OpWindowClose) || w.screen.can(clientapi.OpWindowRequest) ||
			w.screen.can(clientapi.OpStartRequest) || w.screen.can(clientapi.OpLeadStart) {
			t.Fatal(page)
		}
		for _, key := range []byte("wsx") {
			w.press(key)
		}
		line := w.screen.confirmationLine()
		if !strings.Contains(w.painted(), "ROOT stop-only   Stop tools/lead") || !strings.Contains(line, "launch 12") ||
			!strings.Contains(line, "2 coordinators") || w.screen.fits(testRows, len(line)-1) || !w.screen.fits(testRows, len(line)) {
			t.Fatal(w.painted())
		}
		before := f.requestIndex()
		w.press('y')
		f.checkOperations(before, clientapi.OpWindowStopStatus, clientapi.OpLeadStop)
		sent := f.operation(clientapi.OpLeadStop)
		cmd, err := clientapi.DecodeLeadCommand(sent.Op, sent.Params)
		if err != nil || sent.Target != f.row.Target || cmd.WindowEpoch != 7 || cmd.Launch != f.row.Launch.ID() ||
			cmd.Card != "" || !strings.Contains(w.painted(), "lead.stop: done") {
			t.Fatalf("sent %+v (%v), screen %s", sent, err, w.painted())
		}
	})
}

func TestDeskRootStopNeedsLiveEvidence(t *testing.T) {
	f := newControlPeer(t)
	r := rootStatusFor(f.row)
	s := deskState{rows: []clientapi.DirectoryRow{f.row}, root: *r}
	s.status.Target, s.status.Launch, s.status.Outcome = r.Target, r.Launch, notOffered
	in := s.viewInput(time.Now())
	in.RowOps = []string{clientapi.OpLeadStop, clientapi.OpWindowStopStatus, clientapi.OpWindowRequest, clientapi.OpLeadStart, clientapi.OpStartRequest}
	if v := deriveView(in); !v.Ops.Stop || v.Ops.Start || v.Ops.StartRequest || v.Ops.Request || v.Code {
		t.Fatal(v)
	}
	for name, change := range map[string]func(*viewInput){
		"only status":        func(i *viewInput) { i.RowOps = i.RowOps[1:] },
		"only Stop":          func(i *viewInput) { i.RowOps = i.RowOps[:1] },
		"conflicting offers": func(i *viewInput) { i.RowOps = append(i.RowOps, clientapi.OpWindowStatus) },
		"other target":       func(i *viewInput) { i.Root.Target = "other" },
		"other launch":       func(i *viewInput) { i.Root.Launch += "a" },
		"deadline":           func(i *viewInput) { i.Now = i.Root.ExpiresAt },
		"locked":             func(i *viewInput) { i.Read.Locked = true },
		"receipt":            func(i *viewInput) { i.AwaitReceipt = true },
	} {
		changed := in
		change(&changed)
		if v := deriveView(changed); v.Ops.Stop || v.Ops.Start || v.Ops.Request || v.Ops.StartRequest || v.Code {
			t.Errorf("%s: %+v", name, v)
		}
	}
}

func TestDeskRootStopRefresh(t *testing.T) {
	for name, change := range map[string]func(*controlFixture){
		"epoch":             func(f *controlFixture) { f.rootStatus.Epoch++ },
		"expiry":            func(f *controlFixture) { f.rootStatus.ExpiresAt = f.rootStatus.ExpiresAt.Add(time.Minute) },
		"expired":           func(f *controlFixture) { f.rootStatus.ExpiresAt = time.Now() },
		"count":             func(f *controlFixture) { f.rootStatus.Coordinators = new(int) },
		"unknown count":     func(f *controlFixture) { f.rootStatus.Coordinators = nil },
		"conflicting count": func(f *controlFixture) { f.row.Coordinators = new(int) },
		"launch": func(f *controlFixture) {
			f.row.Launch = &clientapi.DirectoryLaunch{Epoch: 12, Intent: strings.Repeat("a", 31) + "b"}
			f.rootStatus.Launch = f.row.Launch.ID()
		},
		"target":  func(f *controlFixture) { f.noRows = true },
		"refused": func(f *controlFixture) { f.refuseOp = clientapi.OpWindowStopStatus },
		"locked":  func(f *controlFixture) { f.rootStatus, f.locked = nil, true },
		"old daemon with lead.stop only": func(f *controlFixture) {
			f.rootStatus, f.omitStatusOp, f.epoch = nil, true, 7
		},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := newControlPeer(t)
				f.rootStatus = rootStatusFor(f.row)
				w := f.worker()
				w.press('x')
				if !w.screen.promptLive() {
					t.Fatal("no Stop prompt")
				}
				f.mu.Lock()
				change(f)
				f.mu.Unlock()
				w.press('y')
				if w.screen.promptLive() || !strings.Contains(w.painted(), "Action cancelled") {
					t.Fatal(w.painted())
				}
				f.mu.Lock()
				defer f.mu.Unlock()
				for _, req := range f.requests {
					if req.Op == clientapi.OpLeadStop {
						t.Fatal("sent Stop after change")
					}
				}
			})
		})
	}
}

func TestDeskRootStopReplacesSeat(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f, w := deskStart(t, "open", false)
		w.press('x')
		if !w.screen.promptLive() || strings.Contains(w.screen.confirmationLine(), "ROOT") {
			t.Fatal(w.painted())
		}
		f.mu.Lock()
		f.rootStatus = rootStatusFor(f.row) // same epoch, count, launch and role
		f.mu.Unlock()
		before := f.requestIndex()
		w.press('y')
		f.checkOperations(before, clientapi.OpWindowStopStatus)
		if !w.screen.can(clientapi.OpLeadStop) || w.screen.requestID != "" || !strings.Contains(w.painted(), "Action cancelled") {
			t.Fatal(w.painted())
		}
	})
}

func TestDeskRootStopReleasesSelection(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f, w := deskStart(t, "pending", true)
		f.mu.Lock()
		f.rootStatus = rootStatusFor(f.others[0])
		f.refuseOp = clientapi.OpWindowStopStatus
		f.mu.Unlock()
		w.next()
		if w.screen.requestID == "" || w.screen.can(clientapi.OpLeadStop) {
			t.Fatal("refusal treated as a root window")
		}
		f.mu.Lock()
		f.refuseOp = ""
		f.mu.Unlock()
		w.next()
		if w.screen.requestID != "" || w.screen.card.ID != "" || !strings.Contains(w.painted(), "j/k select") ||
			w.screen.can(clientapi.OpLeadStop) || strings.Contains(w.painted(), "ROOT") {
			t.Fatal(w.painted())
		}
		w.press('j')
		if !w.screen.can(clientapi.OpLeadStop) || !strings.Contains(w.painted(), "ROOT stop-only") {
			t.Fatal(w.painted())
		}
		w.press('k')
		if w.screen.can(clientapi.OpLeadStop) || strings.Contains(w.painted(), "ROOT") {
			t.Fatal(w.painted())
		}
	})
}

func TestDeskRootStopBrakeAndRecovery(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newControlPeer(t)
		f.count = 0 // locked seat status must agree with the directory too
		f.row.Coordinators = new(int)
		f.rootStatus = rootStatusFor(f.row)
		f.rootStatus.Coordinators = nil
		w := f.worker()
		if w.screen.can(clientapi.OpLeadStop) || !w.screen.can(clientapi.OpBrakeStop) {
			t.Fatal(w.painted())
		}
		w.press('b')
		if strings.Contains(w.screen.confirmationLine(), "ROOT") {
			t.Fatal("brake labeled as root Stop")
		}
		w.press('y')
		brake := f.operation(clientapi.OpBrakeStop)
		if _, err := clientapi.DecodeLeadCommand(brake.Op, brake.Params); err != nil {
			t.Fatal(err)
		}
		f.mu.Lock()
		f.rootStatus.Coordinators = new(int)
		f.dropOp = clientapi.OpLeadStop
		f.mu.Unlock()
		w.next()
		w.press('x')
		w.press('y')
		sent := f.operation(clientapi.OpLeadStop)
		cmd, err := clientapi.DecodeLeadCommand(sent.Op, sent.Params)
		if err != nil || w.screen.waiting == "" || w.screen.root.Epoch != 0 || w.screen.promptLive() {
			t.Fatal("lost reply retained authority", err, w.painted())
		}
		f.mu.Lock()
		f.rootStatus, f.locked = nil, true
		f.lookupReply = clientapi.Admitted{CommandID: cmd.CommandID, Admission: "adm", Receipt: clientapi.LeadReceipt{Result: "done"}}
		f.mu.Unlock()
		w.next()
		if w.screen.can(clientapi.OpLeadStop) || w.screen.can(clientapi.OpBrakeStop) || !strings.Contains(w.painted(), "r receipt") {
			t.Fatal(w.painted())
		}
		w.press('r')
		req := f.operation(clientapi.OpReceiptLookup)
		q, err := clientapi.DecodeReceiptLookup(req.Params)
		if err != nil || req.Target != sent.Target || q.Command != cmd || q.Op != sent.Op ||
			w.screen.pending.count != 0 || !w.screen.can(clientapi.OpBrakeStop) {
			t.Fatalf("lookup %+v, %v, %s", q, err, w.painted())
		}
	})
}
