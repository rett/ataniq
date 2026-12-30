package main

import (
	"encoding/json"
	"math"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"ataniq/internal/clientapi"
	"ataniq/internal/terminalconsole/deskgrid"
	"ataniq/internal/viewwire"
)

// markedRow is a launched lead's row, as the directory lists it. The first
// letter of the role's name also fills the launch's intent.
func markedRow(name string, removed bool) clientapi.DirectoryRow {
	r := clientapi.DirectoryRow{
		DirectoryTarget: clientapi.DirectoryTarget{Authority: "test-home", ProjectID: name, LeadRole: name + "/lead", Generation: 1, BindingID: "binding"},
		Launch:          &clientapi.DirectoryLaunch{Epoch: 12, Intent: strings.Repeat(name[:1], 32)},
		Removed:         removed,
	}
	r.Target = r.DirectoryTarget.ID()
	return r
}

// markedPeer lists rows in their order. The peer's own row is the first.
func markedPeer(t *testing.T, rows ...clientapi.DirectoryRow) *controlFixture {
	f := newControlPeer(t)
	f.row, f.others = rows[0], rows[1:]
	f.otherOps = []string{viewwire.OpViewOpen, clientapi.OpBrakeStop}
	f.omitWindowOps = true
	return f
}

// selectProject presses j until the project's row is selected.
func (w *controlWorker) selectProject(project string) {
	w.t.Helper()
	for range w.screen.rows {
		if w.screen.row().ProjectID == project {
			return
		}
		w.press('j')
	}
	if got := w.screen.row().ProjectID; got != project {
		w.t.Fatalf("j does not reach %q, the selection is %q", project, got)
	}
}

func TestDeskRemovedRowsSortLast(t *testing.T) {
	a, b, c, d := markedRow("a", true), markedRow("b", false), markedRow("c", true), markedRow("d", false)
	order := func(rows []clientapi.DirectoryRow) (names string) {
		for _, r := range rows {
			names += r.ProjectID
		}
		return names
	}

	listed := []clientapi.DirectoryRow{a, b, c, d}
	if got := order(removedLast(listed)); got != "bdac" || order(listed) != "abcd" {
		t.Fatalf("ordered %q, and the listing itself became %q", got, order(listed))
	}

	f := markedPeer(t, listed...)
	conn, _ := f.dial()
	desk, err := clientapi.OpenDesk(conn)
	if err != nil {
		t.Fatal(err)
	}
	defer desk.Close()
	var s deskState
	refresh := func(when, wantOrder, wantSelected string) {
		t.Helper()
		if err := s.refresh(t.Context(), desk); err != nil {
			t.Fatal(err)
		}
		if got, selected := order(s.rows), s.row().ProjectID; got != wantOrder || selected != wantSelected {
			t.Fatalf("%s: rows %q with %q selected, want %q with %q", when, got, selected, wantOrder, wantSelected)
		}
	}
	refresh("first pick", "bdac", "b")
	f.mu.Lock()
	f.others[0].Removed = true
	f.mu.Unlock()
	refresh("selected row marked", "dabc", "b")
	f.mu.Lock()
	f.others[0].Removed = false
	f.mu.Unlock()
	refresh("selected row not marked any more", "bdac", "b")

	f.mu.Lock()
	f.others[0].Removed, f.others[2].Removed = true, true
	f.mu.Unlock()
	s = deskState{}
	refresh("only marked rows", "abcd", "a")
}

func TestDeskRemovedRowStaysReachable(t *testing.T) {
	type sent struct {
		op, target string
		params     map[string]any
	}
	// use selects the row of project a and presses every key that needs no
	// open window. It returns what the desk sent for them.
	use := func(t *testing.T, removed bool) []sent {
		f := markedPeer(t, markedRow("a", removed), markedRow("b", false), markedRow("c", true), markedRow("d", false))
		f.omitWindowOps = false
		w := f.worker()
		if removed {
			w.selectProject("d") // the last row without the mark
			w.press('j')
			if got := w.screen.row(); got.ProjectID != "a" || !got.Removed {
				t.Fatalf("j from the last plain row selected %+v", got)
			}
			w.press('k')
			if got := w.screen.row().ProjectID; got != "d" {
				t.Fatalf("k from the first marked row selected %q", got)
			}
		}
		w.selectProject("a")
		if got := w.screen.row().Removed; got != removed {
			t.Fatalf("the selected row's mark is %v, want %v", got, removed)
		}
		before := f.requestIndex()
		for _, key := range []byte("vvbyw") { // view, detach, brake and its yes, window
			w.press(key)
		}
		f.checkOperations(before, viewwire.OpViewOpen, clientapi.OpBrakeStop, clientapi.OpWindowRequest)

		f.mu.Lock()
		defer f.mu.Unlock()
		var all []sent
		for _, r := range f.requests[before:] {
			switch r.Op {
			case viewwire.OpViewOpen, clientapi.OpBrakeStop, clientapi.OpWindowRequest:
			default:
				continue
			}
			got := sent{op: r.Op, target: r.Target}
			if err := json.Unmarshal(r.Params, &got.params); err != nil {
				t.Fatal(err)
			}
			delete(got.params, "command_id") // these two are random
			delete(got.params, "nonce")
			if r.Target != f.row.Target || !strings.Contains(string(r.Params), f.row.Launch.Intent) {
				t.Fatalf("%s went to %q with %s", r.Op, r.Target, r.Params)
			}
			all = append(all, got)
		}
		return all
	}
	plain, marked := use(t, false), use(t, true)
	if !reflect.DeepEqual(plain, marked) {
		t.Fatalf("the mark changed what the desk sends:\nwithout %+v\nwith    %+v", plain, marked)
	}
}

func TestDeskRemovedRowBrakeCount(t *testing.T) {
	// The counts come from the directory alone: the peer offers no status.
	counts := func(removed bool) map[string]string {
		rows := []clientapi.DirectoryRow{markedRow("a", removed), markedRow("b", false), markedRow("c", false)}
		for i := range rows {
			count := i + 2
			rows[i].Coordinators = &count
		}
		w := markedPeer(t, rows...).worker()
		lines := map[string]string{}
		for _, project := range []string{"a", "b", "c"} {
			w.selectProject(project)
			w.press('b')
			lines[project] = w.screen.confirm.Line()
			w.press('x') // cancels
			if w.screen.confirm.Op != "" {
				t.Fatal("the brake confirmation stayed")
			}
		}
		return lines
	}
	plain, marked := counts(false), counts(true)
	for project, want := range map[string]string{"a": "), 2 coordinators?", "b": "), 3 coordinators?", "c": "), 4 coordinators?"} {
		if !strings.Contains(plain[project], want) || marked[project] != plain[project] {
			t.Errorf("project %s: %q without the mark, %q with it, want %q in both", project, plain[project], marked[project], want)
		}
	}
}

func TestDeskRemovedRowWords(t *testing.T) {
	const provider = "Provider unverified"
	intent := "intent " + strings.Repeat("a", 32)
	row := markedRow("a", false)

	// A row without the mark shows what it always did.
	for _, tc := range []struct {
		cols, room int
		want       []string
	}{
		{80, 1, []string{"Launch epoch 12  " + intent + "  " + provider}},
		{80, 2, []string{"Recorded launch epoch 12  " + intent, provider}},
		{80, 3, []string{"Recorded launch epoch 12  " + intent, provider}},
		{132, 1, []string{"Recorded launch epoch 12  " + intent + "  " + provider}},
		{132, 2, []string{"Recorded launch epoch 12  " + intent + "  " + provider}},
		{132, 3, []string{"Recorded launch epoch 12  " + intent + "  " + provider}},
	} {
		if got := launchRows(row, tc.room, tc.cols); !slices.Equal(got, tc.want) {
			t.Errorf("no mark, %d columns, room for %d: %q, want %q", tc.cols, tc.room, got, tc.want)
		}
	}

	rows := map[string]clientapi.DirectoryRow{"launched": row}
	r := row
	r.Launch = &clientapi.DirectoryLaunch{Epoch: math.MaxUint64, Intent: row.Launch.Intent}
	rows["longest epoch"] = r
	r.Stale = true
	rows["stale"] = r
	r.Launch = nil
	rows["stale, launch unknown"] = r
	r.Stale = false
	rows["never launched"] = r
	r.Launch = &clientapi.DirectoryLaunch{Epoch: 1, Intent: "invalid"}
	rows["launch not valid"] = r
	for name, plain := range rows {
		marked := plain
		marked.Removed = true
		if got := launchRows(marked, 0, 80); got != nil {
			t.Errorf("%s: %q without room", name, got)
		}
		for _, cols := range []int{80, 132} {
			for room := 1; room <= 3; room++ {
				got := launchRows(marked, room, cols)
				if len(got) == 0 || len(got) > room || got[0] != "Removed project" {
					t.Fatalf("%s, %d columns, room for %d: %q", name, cols, room, got)
				}
				if want := launchRows(plain, room-1, cols); !slices.Equal(got[1:], want) {
					t.Errorf("%s, %d columns, room for %d: %q after the first line, want %q", name, cols, room, got[1:], want)
				}
				for _, line := range got {
					if len(line) > cols {
						t.Errorf("%s: %q is longer than %d columns", name, line, cols)
					}
					if _, rest, ok := strings.Cut(line, "epoch "); ok {
						epoch, _, _ := strings.Cut(rest, " ")
						if want := strings.TrimPrefix(plain.Launch.ID(), "launch/"); !strings.HasPrefix(want, epoch+"/") {
							t.Errorf("%s: a cut epoch in %q", name, line)
						}
					}
					if strings.Contains(line, "intent ") && !strings.Contains(line, intent) {
						t.Errorf("%s: a cut intent in %q", name, line)
					}
				}
			}
		}
	}

	// The screen shows the line above the launch.
	row.Removed = true
	s := deskScreen{deskState: deskState{rows: []clientapi.DirectoryRow{row}}}
	page := string(s.paint(testRows, testCols, time.Now()))
	for at, line := range map[int]string{testRows - 4: ruleText("Removed project", testCols), testRows - 3: "Recorded launch epoch 12  " + intent + "  " + provider} {
		if !strings.Contains(page, string(deskgrid.Text(nil, at, 1, testCols, line))) {
			t.Errorf("no %q on row %d of the screen", line, at)
		}
	}
	if pane, _ := deskPane(row, testRows, testCols, 1); pane != (deskgrid.Rect{Row: 4, Col: 1, Rows: 6, Cols: testCols}) {
		t.Errorf("the pane beside two lines of details is %+v", pane)
	}
}
