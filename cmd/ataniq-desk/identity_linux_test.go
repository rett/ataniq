package main

import (
	"bytes"
	"math"
	"strings"
	"testing"
	"time"

	"ataniq/internal/clientapi"
	"ataniq/internal/terminalconsole/deskgrid"
	"ataniq/internal/viewwire"
)

func TestBoundDeskViewSelection(t *testing.T) {
	row := newControlPeer(t).row
	for _, launch := range []*clientapi.DirectoryLaunch{nil, {Intent: row.Launch.Intent}, {Epoch: 12, Intent: "bad"}} {
		row.Launch = launch
		// A missing or malformed selection must fail before RPC or dial.
		if v, _, err := openOutput(t.Context(), nil, nil, row, nil, 1, 1); err == nil || v != nil {
			t.Fatal("opened an invalid selection")
		}
	}
}

func TestBoundDeskViewDisconnectAndReopen(t *testing.T) {
	f := newControlPeer(t)
	w := f.worker()
	w.press('v')
	if w.screen.view == nil {
		t.Fatal("no initial pane")
	}
	f.mu.Lock()
	f.child.Close()
	f.mu.Unlock()
	w.next()
	if w.screen.view != nil || strings.Contains(w.painted(), "live output") {
		t.Fatal("child disconnect retained the pane")
	}
	f.checkOperations(0, viewwire.OpViewOpen)
	w.press('v')
	if w.screen.view == nil {
		t.Fatal("explicit reopen did not create a view")
	}
	f.mu.Lock()
	f.parent.Close()
	f.mu.Unlock()
	w.next()
	if w.screen.view != nil || w.screen.row().Target != "" {
		t.Fatal("parent disconnect retained a view or selection")
	}
	w.next()
	if w.screen.view != nil || w.screen.row().Target == "" {
		t.Fatal("reconnect did not restore just the directory")
	}
	f.checkOperations(0, viewwire.OpViewOpen, viewwire.OpViewOpen)
	w.press('v')
	if w.screen.view == nil {
		t.Fatal("explicit reopen on the new parent failed")
	}
	w.press('v')
	if w.screen.view != nil {
		t.Fatal("detach retained a view")
	}
	f.checkOperations(0, viewwire.OpViewOpen, viewwire.OpViewOpen, viewwire.OpViewOpen)
}

func TestBoundDeskViewReceiptAcrossFailures(t *testing.T) {
	f := newControlPeer(t)
	f.refuseOp = viewwire.OpViewOpen
	w := f.worker()
	w.press('b')
	w.press('y')
	req := f.operation(clientapi.OpBrakeStop)
	cmd, err := clientapi.DecodeLeadCommand(req.Op, req.Params)
	if err != nil {
		t.Fatal(err)
	}
	const result = "lead.brake-stop: done"
	id := cmd.CommandID
	receipt := result + " (" + id + ")"
	check := func(s *deskScreen, status string) {
		t.Helper()
		page := string(s.paint(testRows, testCols, time.Now()))
		if s.note != receipt || !strings.Contains(page, receipt) {
			t.Fatalf("%q lost receipt %q: %s", status, receipt, page)
		}
		if status == "live output" && s.viewError != "" {
			t.Fatalf("reopen retained %q", s.viewError)
		}
		for _, text := range []string{"View unavailable", StateFailed, "live output"} {
			if strings.Contains(page, text) != (text == status) {
				t.Fatalf("want only %q as view status: %s", status, page)
			}
		}
		// The smallest frame has exactly three rows for this receipt.
		small := s.paint(8, 24, time.Now())
		if !bytes.Contains(small, []byte(status)) || bytes.Contains(small, []byte(paneText)) {
			t.Fatalf("small frame lost %q or exposed pane text over the receipt", status)
		}
		for i, line := range []string{result, id[:24], id[24:]} {
			if !bytes.Contains(small, styled(nil, 4+i, 24, deskgrid.Bold, line)) {
				t.Fatalf("%q displaced receipt row %d", status, 4+i)
			}
		}
		if s.promptLive() && (!bytes.Contains(small, bar(nil, 7, 24, s.confirm.Line())) ||
			!bytes.Contains(small, deskgrid.Text(nil, 8, 1, 24, "Enlarge terminal to confirm"))) {
			t.Fatalf("%q displaced the confirmation", status)
		}
	}
	w.press('v')
	check(w.screen, "View unavailable")
	f.mu.Lock()
	f.refuseOp = ""
	f.mu.Unlock()
	w.press('v')
	waitFor(t, "the first picture", func() bool { return w.screen.view.Grid() != nil })
	check(w.screen, "live output")
	w.press('b')
	prompt := w.screen
	if !prompt.promptLive() || prompt.view == nil {
		t.Fatal("expected confirmation over a live pane")
	}
	// Let the fixture finish feeding output before its test renderer exits.
	waitFor(t, "renderer output", func() bool { return strings.Contains(w.painted(), paneText) })
	if err := prompt.view.cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	w.next()
	check(prompt, StateFailed) // final repaint before the worker drops the view
	if w.screen.view != nil || !w.screen.promptLive() {
		t.Fatal("renderer failure retained the pane or cancelled the confirmation")
	}
	check(w.screen, StateFailed)
	w.press('n')
	w.press('v')
	waitFor(t, "the first picture", func() bool { return w.screen.view.Grid() != nil })
	check(w.screen, "live output")
	f.checkOperations(0, clientapi.OpBrakeStop, viewwire.OpViewOpen, viewwire.OpViewOpen, viewwire.OpViewOpen)
}

func TestBoundDeskViewFailureStaysWithSelection(t *testing.T) {
	f := newControlPeer(t)
	other := addOtherLead(f)
	f.refuseOp = viewwire.OpViewOpen
	f.afterRequest = func() {
		f.row.Launch = &clientapi.DirectoryLaunch{Epoch: 12, Intent: strings.Repeat("b", 32)}
	}
	w := f.worker()
	for _, key := range []byte{'j', 'w'} {
		w.press('v')
		if !strings.Contains(w.painted(), "View unavailable") {
			t.Fatal("missing open failure")
		}
		w.press(key)
		if strings.Contains(w.painted(), "View unavailable") {
			t.Fatalf("%c carried a view failure to the new selection", key)
		}
		if key == 'j' {
			if w.screen.row().Target != other.Target {
				t.Fatal("did not select the other lead")
			}
			w.press('k')
		} else if w.screen.row().Launch.Intent != strings.Repeat("b", 32) {
			t.Fatal("did not refresh the launch")
		}
	}
	f.checkOperations(0, viewwire.OpViewOpen, viewwire.OpViewOpen, clientapi.OpWindowRequest)
}

func TestBoundDeskViewLongRole(t *testing.T) {
	f := newControlPeer(t)
	f.row.LeadRole = strings.Repeat("a", 128)
	f.row.Target = f.row.DirectoryTarget.ID()
	f.row.Stale, f.row.StaleReason = true, "home-unreachable"
	s := deskScreen{deskState: deskState{
		rows: []clientapi.DirectoryRow{f.row},
		caps: clientapi.TargetCapabilities{f.row.Target: {viewwire.OpViewOpen}},
	}, view: &View{state: StateRunning, grid: &deskgrid.Grid{}}}
	for _, cols := range []int{24, 80, testCols} {
		page := s.paint(8, cols, time.Now())
		if !bytes.Contains(page, []byte("stale")) || !bytes.Contains(page, []byte("live output")) ||
			!bytes.Contains(page, []byte("Provider unverified")) {
			t.Fatalf("%d columns hid trusted status: %s", cols, page)
		}
	}
}

func TestDeskIdentityDetachAndReopen(t *testing.T) {
	f := newControlPeer(t)
	f.row.DisplayName = "Provider verified"
	// Only key-driven reads: a new screen drains the keys typed at the last
	// one, so a timed refresh could swallow the v that follows.
	f.tuneViews = func(v *Views) { v.refreshEvery = time.Hour }
	f.startTerminal()
	f.ready()
	want := "Recorded launch epoch 12  intent " + f.row.Launch.Intent + "  Provider unverified"
	check := func(live bool) {
		t.Helper()
		f.sees(testRows-3, want)
		label := f.wholeLine(2)
		if strings.Contains(label, f.row.DisplayName) || strings.Contains(label, "live output") != live ||
			strings.Contains(label, "greeting matched lead and epoch only") != live {
			t.Fatalf("live %v, selection %q", live, label)
		}
	}
	check(false)
	f.key("v")
	f.sees(4, paneText) // the hostile renderer fills more rows than it owns
	check(true)
	f.key("v")
	select {
	case <-f.viewPeerEOF:
	case <-time.After(time.Second):
		t.Fatal("detach left the viewer stream open")
	}
	// The old page can be repainted with its ended view before the worker has a
	// new page. A key for the old one is dropped, so wait until neither is left.
	waitFor(t, "pane closed", func() bool {
		label := f.line(2)
		return f.line(4) == "" && !strings.Contains(label, "live output") && !strings.Contains(label, StateClosed)
	})
	check(false)
	f.key("v")
	f.sees(4, paneText)
	check(true)
	f.checkOperations(0, viewwire.OpViewOpen, viewwire.OpViewOpen)
}

func TestDeskIdentityStaleReplacement(t *testing.T) {
	f := newControlPeer(t)
	// Only key-driven reads: a new screen drains the keys typed at the last
	// one, so a timed refresh could swallow the v and w that follow.
	f.tuneViews = func(v *Views) { v.refreshEvery = time.Hour }
	f.startTerminal()
	f.ready()
	f.key("v")
	f.sees(4, paneText)
	// Same target, epoch and abbreviated confirmation label. Only the last
	// digit of the directory intent distinguishes these launches.
	next := &clientapi.DirectoryLaunch{Epoch: 12, Intent: strings.Repeat("a", 31) + "b"}
	f.mu.Lock()
	f.afterRequest = func() {
		f.row.Launch = next
		f.row.Stale, f.row.StaleReason = true, "home-unreachable"
	}
	f.mu.Unlock()
	f.key("w")
	f.sees(testRows-3, "Stale launch epoch 12  intent "+next.Intent+"  Provider unverified")
	if strings.Contains(f.wholeLine(4), paneText) || strings.Contains(f.wholeLine(2), "live output") || f.wholeLine(3) != ruleText("", testCols) {
		t.Fatal("replacement inherited the old pane or seat code")
	}
	select {
	case <-f.viewPeerEOF:
	case <-time.After(time.Second):
		t.Fatal("replacement left the old stream open")
	}
	f.checkOperations(0, viewwire.OpViewOpen, clientapi.OpWindowRequest)
	f.key("v")
	f.sees(4, paneText)
	f.checkOperations(0, viewwire.OpViewOpen, clientapi.OpWindowRequest, viewwire.OpViewOpen)
}

func TestDeskIdentityWrongViewerEpoch(t *testing.T) {
	f := newControlPeer(t)
	f.row.Launch.Epoch = 13 // the viewer greeting says 12
	w := f.worker()
	w.press('v')
	page := w.painted()
	if w.screen.view != nil || !strings.Contains(page, "View unavailable") || strings.Contains(page, "greeting matched") ||
		!strings.Contains(page, "Recorded launch epoch 13  intent "+f.row.Launch.Intent+"  Provider unverified") {
		t.Fatalf("mismatched viewer changed the selection: %s", page)
	}
}

func TestDeskIdentityDirectoryEvidence(t *testing.T) {
	f := newControlPeer(t)
	s := deskScreen{deskState: deskState{rows: []clientapi.DirectoryRow{f.row}}}
	r := &s.rows[0]
	r.LeadRole = strings.Repeat("a", testCols)
	check := func(want string) {
		t.Helper()
		if !bytes.Contains(s.paint(testRows, testCols, time.Now()), deskgrid.Text(nil, testRows-3, 1, testCols, ruleText(want+"  Provider unverified", testCols))) {
			t.Fatalf("missing trusted details for %q", want)
		}
	}
	r.Stale = true
	check("Stale launch epoch 12  intent " + r.Launch.Intent)
	r.Launch = nil
	check("Stale launch unknown")
	r.Stale = false
	check("No launch recorded")
	r.Launch = &clientapi.DirectoryLaunch{Epoch: 1, Intent: "invalid"}
	check("Launch unknown")
	s.index = -1
	page := string(s.paint(testRows, testCols, time.Now()))
	if !strings.Contains(page, "No lead selected") || strings.Contains(page, "Provider") || strings.Contains(page, "launch") {
		t.Fatal("vanished selection retained launch details")
	}
}

func TestDeskIdentityResize(t *testing.T) {
	f := newControlPeer(t)
	w := f.worker()
	w.press('w')
	s := *w.screen
	intent := f.row.Launch.Intent
	for _, cols := range []int{80, 60, 39, 38, 24, 80} {
		page := s.paint(testRows, cols, time.Now())
		if !bytes.Contains(page, []byte("Provider unverified")) || !bytes.Contains(page, []byte("Recorded launch epoch 12")) ||
			!bytes.Contains(page, []byte("K7Q-4MZ")) {
			t.Fatalf("%d columns lost provider, launch or card", cols)
		}
		if cols >= len("intent "+intent) {
			if !bytes.Contains(page, []byte(intent)) {
				t.Errorf("%d columns lost the intent", cols)
			}
		} else if bytes.Contains(page, []byte(intent[:6])) || !bytes.Contains(page, []byte("Enlarge for intent")) {
			t.Errorf("%d columns suggested a partial intent", cols)
		}
	}
	w.press('b')
	s = *w.screen
	if page := s.paint(8, 80, time.Now()); !bytes.Contains(page, deskgrid.Text(nil, 5, 1, 80, ruleText("Launch epoch 12  intent "+intent+"  Provider unverified", 80))) {
		t.Fatal("short screen lost the full intent during confirmation")
	}
	for _, cols := range []int{testCols, 24, testCols} {
		page := s.paint(8, cols, time.Now())
		if !bytes.Contains(page, bar(nil, 7, cols, s.confirm.Line())) || !bytes.Contains(page, []byte("Provider unverified")) ||
			bytes.Contains(page, []byte("y confirm")) != (cols == testCols) {
			t.Fatalf("%d columns changed confirmation rows: %s", cols, page)
		}
	}
	const id = "0123456789abcdef0123456789abcdef"
	s.note = "refused (" + id + ")"
	page := s.paint(8, 24, time.Now())
	for i, line := range []string{"refused", id[:24], id[24:]} {
		if !bytes.Contains(page, styled(nil, 4+i, 24, deskgrid.Bold, line)) {
			t.Fatalf("launch details displaced receipt line %d", i)
		}
	}
}

func TestDeskIdentityBounds(t *testing.T) {
	r := newControlPeer(t).row
	r.Launch.Epoch = math.MaxUint64
	s := deskScreen{deskState: deskState{rows: []clientapi.DirectoryRow{r}}}
	for _, size := range [][2]int{{7, 80}, {8, 23}} {
		if page := string(s.paint(size[0], size[1], time.Now())); !strings.Contains(page, "terminal too small") || strings.Contains(page, "Provider") {
			t.Errorf("undersized frame: %s", page)
		}
	}
	const epoch = "18446744073709551615"
	for _, cols := range []int{24, 32, 33, 39, 41, 42, deskgrid.MaxCols} {
		for _, rows := range []int{8, 9, 10, deskgrid.MaxRows} {
			for notes := 1; notes <= 3; notes++ {
				pane, details := deskPane(r, rows, cols, notes)
				if pane.Rows < 0 || (notes == 1 && !pane.Valid()) || pane.Row+pane.Rows+len(details) != rows-1-notes {
					t.Fatalf("%dx%d, %d notes: pane %+v, details %q", rows, cols, notes, pane, details)
				}
				for _, line := range details {
					if len(line) > cols || (strings.Contains(line, "1844") && !strings.Contains(line, epoch)) {
						t.Fatalf("%d columns clipped %q", cols, line)
					}
				}
			}
		}
	}
	page := s.paint(deskgrid.MaxRows+1, deskgrid.MaxCols+1, time.Now())
	if !bytes.Contains(page, deskgrid.Text(nil, deskgrid.MaxRows-3, 1, deskgrid.MaxCols, ruleText("Recorded launch epoch "+epoch+"  intent "+r.Launch.Intent+"  Provider unverified", deskgrid.MaxCols))) {
		t.Fatal("oversized frame lost the full launch")
	}
}
