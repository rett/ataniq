package main

import (
	"fmt"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"ataniq/internal/clientapi"
	"ataniq/internal/terminalconsole/deskgrid"
)

// drop ends the parent's connection and returns the screens until the desk is
// connected again: the disconnected one, and w.screen is the first after it.
func (w *controlWorker) drop(f *controlFixture) (disconnected *deskScreen) {
	w.t.Helper()
	f.mu.Lock()
	parent := f.parent
	f.mu.Unlock()
	parent.Close()
	for w.next(); w.screen.waiting == ""; w.next() {
	}
	disconnected = w.screen
	for w.next(); w.screen.waiting != ""; w.next() {
	}
	return disconnected
}

// row is one row of the worker's screen, as a terminal shows it.
func (w *controlWorker) row(n int) string {
	w.t.Helper()
	return w.screen.painted(testRows, testCols)[n-1]
}

// After a reconnect the desk selects the first lead again, which need not be the
// one of the last result.
func TestDeskResultNamesItsLead(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newControlPeer(t)
		other := addOtherLead(f)
		f.sendOffered, f.sendGranted = true, true
		w := f.worker()
		w.press('w')
		f.approveWorkerWindow(w)
		w.compose("hello")
		w.press('y')
		sent := "lead.send: sent (" + f.sends()[0].CommandID + ")"
		if got := w.row(testRows - 2); got != sent {
			t.Fatalf("at its own lead: %q, want %q", got, sent)
		}
		f.set(func() { f.epoch, f.row.Removed = 0, true }) // lists it after the other lead
		if got := w.drop(f).painted(testRows, testCols)[testRows-3]; got != sent+"  for tools/lead" {
			t.Errorf("while disconnected: %q", got)
		}
		if w.screen.row().Target != other.Target {
			t.Fatal("the other lead is not selected")
		}
		if got := w.row(testRows - 2); got != sent+"  for tools/lead" {
			t.Errorf("at the other lead: %q", got)
		}
		w.press('j')
		w.press('j')
		if strings.Contains(w.painted(), "lead.send") {
			t.Errorf("j did not end the result: %s", w.painted())
		}
		w.drop(f)
		if strings.Contains(w.painted(), "lead.send") {
			t.Errorf("the result came back: %s", w.painted())
		}
	})
}

// A result that does not say what happened comes back after a reconnect also
// when j took it off the screen, and names its lead.
func TestDeskUncertainResultStays(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newControlPeer(t)
		addOtherLead(f)
		f.interruptOffered, f.interruptGranted = true, true
		f.interruptReceipts = []clientapi.LeadReceipt{{Result: "uncertain", Reason: clientapi.InterruptUnproven}}
		w := f.worker()
		w.press('w')
		f.approveWorkerWindow(w)
		w.press('i')
		w.press('y')
		const words = "lead.interrupt: uncertain: look at the view ("
		if got := w.row(testRows - 2); !strings.HasPrefix(got, words) || w.screen.pending.count != 0 {
			t.Fatalf("%d unresolved, %q", w.screen.pending.count, got)
		}
		w.press('j')
		f.set(func() { f.epoch, f.row.Removed = 0, true })
		w.drop(f)
		if got := w.row(testRows - 2); !strings.HasPrefix(got, words) || !strings.HasSuffix(got, ")  for tools/lead") {
			t.Errorf("after the reconnect: %q", got)
		}
	})
}

// An unresolved command stays on the screen of every lead, with its own lead.
func TestDeskUnresolvedNamesItsLead(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f, w := deskStart(t, "open", true)
		f.set(func() { f.dropOp = clientapi.OpLeadStop })
		w.press('x')
		w.press('y')
		id := w.screen.pending.current().Command.CommandID
		if w.screen.waiting == "" || id == "" {
			t.Fatal("the reply was not lost:", w.painted())
		}
		f.set(func() { f.epoch = 0 })
		w.next()
		unknown := "lead.stop: unknown (" + id + ")"
		if got := w.row(testRows - 2); got != unknown {
			t.Errorf("at its own lead: %q, want %q", got, unknown)
		}
		w.press('j')
		if got := w.row(testRows - 2); got != unknown+"  for tools/lead" {
			t.Errorf("at the other lead: %q", got)
		}
		w.press('k')
		f.set(func() { f.row.Launch = &clientapi.DirectoryLaunch{Epoch: 13, Intent: strings.Repeat("d", 32)} })
		w.next()
		if got := w.row(testRows - 2); got != unknown+"  for launch 12" {
			t.Errorf("at a new launch: %q", got)
		}
	})
}

func TestDeskOtherLead(t *testing.T) {
	f := newControlPeer(t)
	other := addOtherLead(f)
	twin := f.row
	twin.ProjectID = "twin"
	twin.Target = twin.DirectoryTarget.ID()
	gone := other.DirectoryTarget
	gone.LeadRole = "gone/lead"
	s := deskState{rows: []clientapi.DirectoryRow{f.row, other, twin}}
	launch := f.row.Launch.ID()
	command := func(op, target, launch string) commandLead {
		return pendingCommand{target, clientapi.ReceiptLookup{Op: op, Command: clientapi.LeadCommand{Launch: launch}}, "unknown"}.lead()
	}
	old := clientapi.DirectoryLaunch{Epoch: 11, Intent: strings.Repeat("b", 32)}.ID()
	for name, tc := range map[string]struct {
		lead commandLead
		want string
	}{
		"no lead":                       {commandLead{}, ""},
		"the selected lead":             {command(clientapi.OpLeadStop, f.row.Target, launch), ""},
		"an older launch":               {command(clientapi.OpLeadStop, f.row.Target, old), "launch 11"},
		"a start, which makes a launch": {command(clientapi.OpLeadStart, f.row.Target, old), ""},
		"a first start":                 {command(clientapi.OpLeadStart, f.row.Target, ""), ""},
		"another lead":                  {command(clientapi.OpLeadStart, other.Target, ""), "other/lead"},
		"the same role elsewhere":       {command(clientapi.OpLeadStop, twin.Target, launch), "another tools/lead"},
		"a lead without a row":          {command(clientapi.OpLeadStop, gone.ID(), launch), "gone/lead"},
		"a target that names none":      {command(clientapi.OpLeadStop, "lead2/9:short", launch), "another lead"},
		"a launch that names none":      {command(clientapi.OpLeadStop, f.row.Target, "old"), "another launch"},
	} {
		if got := s.otherLead(tc.lead); got != tc.want {
			t.Errorf("%s: %q, want %q", name, got, tc.want)
		}
	}
}

// The name costs no row on 80 columns for the unresolved commands, and never
// hides a digit of an ID or the first words of a result.
func TestDeskResultRows(t *testing.T) {
	const id = "0123456789abcdef0123456789abcdef"
	long := strings.Repeat("long-name/", 12) + "lead"
	for _, role := range []string{"tools/lead", long} {
		target := clientapi.DirectoryTarget{Authority: "a", ProjectID: "p", LeadRole: role, Generation: 1, BindingID: "b"}.ID()
		var s deskState
		for _, op := range []string{clientapi.OpLeadStart, clientapi.OpLeadStop, clientapi.OpBrakeStop, clientapi.OpLeadSend, clientapi.OpLeadInterrupt} {
			for _, words := range []string{"unknown", "uncertain: look at the view", "not sent: the composer holds other text; stop and start the lead"} {
				result := op + ": " + words
				note := result + " (" + id + ")"
				for cols := 24; cols <= 200; cols++ {
					rows := s.resultRows(note, commandLead{target: target}, cols)
					all := strings.Join(rows, "")
					at := strings.Index(all, id)
					if len(rows) > 3 || at < 0 || !strings.Contains(all[at:], "for ") {
						t.Fatalf("%d columns: %q", cols, rows)
					}
					if !strings.HasPrefix(result, rows[0][:min(len(rows[0]), 12)]) && !strings.HasPrefix(result, "lead."+rows[0][:min(len(rows[0]), 12)]) {
						t.Errorf("%d columns: the words are not first: %q", cols, rows)
					}
					for _, row := range rows[1:] {
						if deskgrid.TextWidth(row) > cols {
							t.Errorf("%d columns: a row of %d: %q", cols, deskgrid.TextWidth(row), rows)
						}
					}
					if role != long && cols >= 80 && (!strings.HasSuffix(all, "for "+role) || words == "unknown" && len(rows) != 1) {
						t.Errorf("%d columns: %q", cols, rows)
					}
				}
			}
		}
		// Without an ID.
		const refused = "not sent: six messages a minute at most; send it again later"
		if rows := s.resultRows(refused, commandLead{target: target}, 60); len(rows) != 2 || rows[0] != refused || !strings.HasPrefix(rows[1], "for "+role[:8]) {
			t.Errorf("%q", rows)
		}
	}
	for cols, want := range map[int]string{24: "a", 1: "…", 4: "abc…"} {
		text := "abcdef"
		if cols == 24 {
			text = "a"
		}
		if got := cutText(text, cols); got != want {
			t.Errorf("%d columns: %q, want %q", cols, got, want)
		}
	}
}

// The rows of the smallest screen are the most that a name can take.
func TestDeskResultOnSmallestScreen(t *testing.T) {
	s := viewScreen(t, nil)
	id := strings.Repeat("0a", 16)
	p := pendingCommand{target: "elsewhere", result: "unknown"}
	p.Op, p.Command.CommandID = clientapi.OpBrakeStop, id
	s.pending.add(p)
	lines := s.paintedAt(8, 24, time.Now())
	if got, want := fmt.Sprintf("%q", lines[3:6]), fmt.Sprintf("%q", []string{"lead.brake-stop: unknown", id[:24], id[24:] + "  for another l…"}); got != want {
		t.Errorf("%s, want %s", got, want)
	}
}
