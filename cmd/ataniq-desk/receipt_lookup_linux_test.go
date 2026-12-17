package main

import (
	"bytes"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"ataniq/internal/clientapi"
	"ataniq/internal/terminalconsole/deskgrid"
)

func checkLostReplyID(t *testing.T, s *deskScreen, id string) {
	t.Helper()
	page := s.paint(8, 24, time.Now())
	if len(id) != 32 || !bytes.Contains(page, deskgrid.Text(nil, 5, 1, 24, id[:24])) ||
		!bytes.Contains(page, deskgrid.Text(nil, 6, 1, 24, id[24:])) {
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
				if w.screen.pending.ReceiptLookup != q || !strings.Contains(w.painted(), "uncertain") {
					t.Fatal("lost uncertain command", w.painted())
				}
				reply(cmd.CommandID, "done")
				checkLostReplyID(t, w.screen, cmd.CommandID)
				if w.screen.pending.Op != "" || !strings.Contains(w.painted(), tc.op+": done") || !w.screen.can(clientapi.OpBrakeStop) {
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
		if pending.Op != clientapi.OpLeadStop || pending.result != "uncertain" || w.screen.selection().Epoch != 7 {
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
		f.lookupReply = clientapi.Admitted{CommandID: pending.Command.CommandID, Admission: "adm", Receipt: clientapi.LeadReceipt{Result: "not-done"}}
		f.mu.Unlock()
		w.next()
		if w.screen.row().Target != "" {
			t.Fatal("row still present")
		}
		w.press('r')
		if w.screen.pending.Op != "" || !strings.Contains(w.painted(), "lead.brake-stop: not-done") {
			t.Fatal("missing final receipt", w.painted())
		}
		f.checkOperations(0, clientapi.OpBrakeStop, clientapi.OpDeskLock, clientapi.OpReceiptLookup)
	})
}
