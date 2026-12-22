package main

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"ataniq/internal/clientapi"
	"ataniq/internal/terminalconsole/deskgrid"
	"ataniq/internal/viewwire"

	"github.com/charmbracelet/x/vt"
)

// viewScreen is a desk with one lead whose view shows g.
func viewScreen(t *testing.T, g *deskgrid.Grid) *deskScreen {
	f := newControlPeer(t)
	f.row.Target = f.row.DirectoryTarget.ID()
	v := newView(nil, nil)
	v.grid = g
	return &deskScreen{deskState: deskState{
		rows: []clientapi.DirectoryRow{f.row},
		caps: clientapi.TargetCapabilities{f.row.Target: {viewwire.OpViewOpen}},
	}, view: v}
}

// painted is what a terminal of that size shows after a paint, row by row.
func (s *deskScreen) painted(rows, cols int) []string { return s.paintedAt(rows, cols, time.Now()) }

func (s *deskScreen) paintedAt(rows, cols int, now time.Time) []string {
	e := vt.NewEmulator(cols, rows)
	defer e.Close()
	e.Write(append([]byte("\x1b[?7l"), s.paint(rows, cols, now)...))
	lines := make([]string, rows)
	for y := range lines {
		var b strings.Builder
		for x := range cols {
			if c := e.CellAt(x, y); c != nil && c.Content != "" {
				b.WriteString(c.Content)
			} else {
				b.WriteByte(' ')
			}
		}
		lines[y] = strings.TrimRight(b.String(), " ")
	}
	return lines
}

func TestPaintShowsBottomRows(t *testing.T) {
	const tall = 40
	// A grid of rows of the pane's text "row N", numbered from 1, for the rows
	// that content names, and blank rows of spaces for the others.
	grid := func(rows int, content ...int) *deskgrid.Grid {
		g := &deskgrid.Grid{}
		for range rows {
			g.Rows = append(g.Rows, []deskgrid.Cell{{Rune: ' '}, {Rune: ' ', FG: deskgrid.Indexed(3), Attrs: deskgrid.Bold}})
		}
		for _, n := range content {
			g.Rows[n-1] = nil
			for _, r := range fmt.Sprintf("row %d", n) {
				g.Rows[n-1] = append(g.Rows[n-1], deskgrid.Cell{Rune: r})
			}
		}
		return g
	}
	// Row 30 has no text, only a cell that shows.
	mark := func(c deskgrid.Cell) *deskgrid.Grid {
		g := grid(tall, 1)
		g.Rows[29] = []deskgrid.Cell{{Rune: ' '}, c}
		return g
	}
	row := viewScreen(t, nil).row()
	pane, _ := deskPane(row, testRows, testCols, 1)
	narrow, _ := deskPane(row, testRows, 40, 1)
	if narrow.Rows >= pane.Rows || pane.Rows >= 20 {
		t.Fatalf("panes of %d and %d rows", pane.Rows, narrow.Rows)
	}
	for _, tc := range []struct {
		name string
		grid *deskgrid.Grid
		last int // the last row with content
	}{
		{"content at the bottom", grid(tall, 1, tall-1, tall), tall},
		{"content ends above the bottom", grid(tall, 1, 20, 21), 21},
		{"content one row too tall", grid(tall, 1, pane.Rows+1), pane.Rows + 1},
		{"content near the top", grid(tall, 1, 3), 3},
		{"content as tall as the pane", grid(tall, pane.Rows), pane.Rows},
		{"all blank", grid(tall), 0},
		{"grid that fits", grid(pane.Rows, 1, pane.Rows), pane.Rows},
		{"short grid", grid(2, 2), 2},
		{"no rows", grid(0), 0},
		{"background", mark(deskgrid.Cell{Rune: ' ', BG: deskgrid.Indexed(1)}), 30},
		{"reverse", mark(deskgrid.Cell{Rune: ' ', Attrs: deskgrid.Reverse}), 30},
		{"underline", mark(deskgrid.Cell{Rune: ' ', Attrs: deskgrid.Underline}), 30},
		{"strike", mark(deskgrid.Cell{Rune: ' ', Attrs: deskgrid.Strike}), 30},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := viewScreen(t, tc.grid)
			was := &deskgrid.Grid{}
			for _, r := range tc.grid.Rows {
				was.Rows = append(was.Rows, append([]deskgrid.Cell(nil), r...))
			}
			all := strings.Split(gridText(tc.grid), "\n")
			for cols, pane := range map[int]deskgrid.Rect{testCols: pane, 40: narrow} {
				lines := s.painted(testRows, cols)
				hidden := max(tc.last-pane.Rows, 0)
				for y := range pane.Rows {
					want := ""
					if hidden+y < len(all) {
						want = all[hidden+y]
					}
					if got := lines[pane.Row-1+y]; got != want {
						t.Errorf("%d columns, pane row %d: %q, want %q", cols, y+1, got, want)
					}
				}
				label, want := lines[1], "live output   1/1"
				switch {
				case hidden == 1:
					want = "live output   1 row hidden above   "
				case hidden > 1:
					want = fmt.Sprintf("live output   %d rows hidden above", hidden)
				}
				if !strings.HasPrefix(label+"   ", want) || strings.Contains(label, "greeting") != (cols == testCols) {
					t.Errorf("%d columns: label %q, want %q", cols, label, want)
				}
			}
			if s.view.Grid() != tc.grid || len(tc.grid.Rows) != len(was.Rows) {
				t.Fatal("the shared grid was replaced or resized")
			}
			for i, r := range tc.grid.Rows {
				if len(r) != len(was.Rows[i]) || len(r) > 0 && !reflect.DeepEqual(r, was.Rows[i]) {
					t.Fatalf("row %d of the shared grid changed", i+1)
				}
			}
		})
	}

	// A receipt of three rows leaves the pane of the smallest screen none.
	s := viewScreen(t, grid(tall, tall))
	s.note = "lead.stop: done (" + strings.Repeat("a", 32) + ")"
	if none, _ := deskPane(row, 8, 24, len(noteRows(s.note, 24))); none.Rows > 0 {
		t.Fatalf("a pane of %d rows", none.Rows)
	}
	if label := s.painted(8, 24)[1]; label != "live output   40 rows hi" {
		t.Errorf("smallest screen: label %q", label)
	}
}

func TestPaintWaitingForScreen(t *testing.T) {
	s := viewScreen(t, nil)
	check := func(want string, picture bool) {
		t.Helper()
		lines := s.painted(testRows, testCols)
		if !strings.HasPrefix(lines[1], want+"   1/1") || strings.Contains(strings.Join(lines, "\n"), "PICTURE") != picture {
			t.Fatalf("want %q, picture %v:\n%s", want, picture, strings.Join(lines, "\n"))
		}
	}
	check("waiting for screen", false)
	g := &deskgrid.Grid{Rows: [][]deskgrid.Cell{nil}}
	for _, r := range "PICTURE" {
		g.Rows[0] = append(g.Rows[0], deskgrid.Cell{Rune: r})
	}
	s.view.mu.Lock()
	s.view.reserveLocked(deskgrid.KindBytes)
	s.view.mu.Unlock()
	s.view.acceptGrid(g)
	check("live output", true)
	s.view.invalidate()
	check("waiting for screen", false)
	s.view.mu.Lock()
	s.view.grid = g
	s.view.failLocked()
	s.view.mu.Unlock()
	check(StateFailed, false)
}
