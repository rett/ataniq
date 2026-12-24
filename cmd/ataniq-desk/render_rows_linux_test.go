package main

import (
	"fmt"
	"testing"

	"ataniq/internal/terminalconsole/deskgrid"
)

// numberedRow is a row that says its number.
func numberedRow(n int) []deskgrid.Cell { return plainRow(fmt.Sprintf("row %d", n)) }

// numberedRows is n rows that count from first.
func numberedRows(first, n int) [][]deskgrid.Cell {
	var rows [][]deskgrid.Cell
	for i := range n {
		rows = append(rows, numberedRow(first+i))
	}
	return rows
}

// rowsSpan reads the numbers of the first and the last row of g, and fails
// unless the rows between them count up by one and g is one the broker takes.
func rowsSpan(t *testing.T, g *deskgrid.Grid) (first, last int) {
	t.Helper()
	if err := g.Check(); err != nil {
		t.Fatal(err)
	}
	for i, row := range g.Rows {
		var n int
		if _, err := fmt.Sscanf(gridText(&deskgrid.Grid{Rows: [][]deskgrid.Cell{row}}), "row %d", &n); err != nil {
			t.Fatalf("row %d of the part: %v in\n%s", i, err, gridText(g))
		}
		if i == 0 {
			first = n
		} else if n != last+1 {
			t.Fatalf("row %d follows row %d", n, last)
		}
		last = n
	}
	return first, last
}

func TestKeptRowsScrollEveryRow(t *testing.T) {
	for _, kept := range []int{0, 1, 5, 30, 2000} {
		for _, height := range []int{1, 5, 24, 200} {
			for _, pane := range []int{1, 2, 16, 24, 60} {
				t.Run(fmt.Sprintf("%d kept, %d on screen, pane of %d", kept, height, pane), func(t *testing.T) {
					total := kept + height
					rows := numberedRows(0, total)
					var k keptRows
					for _, row := range rows[:kept] {
						k.add(row, height)
					}
					shown := make([]bool, total)
					// see marks the rows the pane shows of g. Of the live part the
					// broker draws the last rows, up to the last one with content:
					// with a full screen, which is the least it shows of the rows
					// above, that is the bottom of it.
					see := func(g *deskgrid.Grid) (first, last int) {
						t.Helper()
						first, last = rowsSpan(t, g)
						if g.Kept != kept {
							t.Fatalf("%d rows kept", g.Kept)
						}
						if g.Above == 0 {
							if first != kept || last != total-1 || g.Oldest {
								t.Fatalf("the live part is rows %d to %d, oldest %v", first, last, g.Oldest)
							}
							first = max(first, total-pane)
						} else {
							if last != total-1-g.Above || last-first+1 > pane || g.Oldest != (first == 0) {
								t.Fatalf("%d above: rows %d to %d, oldest %v", g.Above, first, last, g.Oldest)
							}
						}
						for i := first; i <= last; i++ {
							shown[i] = true
						}
						return first, last
					}
					grid := func() *deskgrid.Grid { return k.grid(rows[kept:]) }

					first, last := see(grid())
					steps := 0
					for {
						was := k.above
						k.scroll(deskgrid.ScrollOlder, pane, height)
						if k.above == was {
							break
						}
						steps++
						f, l := see(grid())
						if l < first-1 || f > first {
							t.Fatalf("rows %d to %d come before %d to %d", f, l, first, last)
						}
						first, last = f, l
					}
					for i, ok := range shown {
						if !ok {
							t.Fatalf("no part on the way up shows row %d", i)
						}
					}
					if can := kept > 0 || height > pane; can != (steps > 0) || can != grid().Oldest {
						t.Fatalf("%d steps up, oldest %v", steps, grid().Oldest)
					}

					clear(shown)
					see(grid())
					for down := 0; k.above > 0; down++ {
						if down > steps {
							t.Fatalf("%d steps down do not reach the live part, %d up", down, steps)
						}
						k.scroll(deskgrid.ScrollNewer, pane, height)
						f, l := see(grid())
						if f > last+1 || l < last {
							t.Fatalf("rows %d to %d come after %d to %d", f, l, first, last)
						}
						first, last = f, l
					}
					for i, ok := range shown {
						if !ok {
							t.Fatalf("no part on the way down shows row %d", i)
						}
					}
					k.scroll(deskgrid.ScrollNewer, pane, height)
					if k.above != 0 {
						t.Fatalf("newer than the live part is %d above", k.above)
					}
					for range 3 {
						k.scroll(deskgrid.ScrollOlder, pane, height)
					}
					k.scroll(deskgrid.ScrollLive, pane, height)
					if k.above != 0 {
						t.Fatalf("the live part is %d above", k.above)
					}
				})
			}
		}
	}
}

func TestKeptRowsStandStill(t *testing.T) {
	const height, pane = 24, 10
	var k keptRows
	next := 0 // the number of the next row to scroll off
	add := func() {
		k.add(numberedRow(next), height)
		next++
	}
	span := func() (first, last int) {
		t.Helper()
		return rowsSpan(t, k.grid(numberedRows(next, height)))
	}
	for range 100 {
		add()
		if first, last := span(); k.above != 0 || first != next || last != next+height-1 {
			t.Fatalf("live, after %d rows: rows %d to %d, %d above", next, first, last, k.above)
		}
	}
	for range 5 {
		k.scroll(deskgrid.ScrollOlder, pane, height)
	}
	first, last := span()
	if last-first+1 != pane || last >= next {
		t.Fatalf("scrolled to rows %d to %d of %d", first, last, next)
	}
	// They stand until the first of them is evicted; from then on the part is
	// the oldest there is.
	for next < 2*deskgrid.MaxKept+100 {
		add()
		oldest := max(0, next-deskgrid.MaxKept)
		wantFirst, wantLast := max(first, oldest), max(last, oldest+pane-1)
		f, l := span()
		if f != wantFirst || l != wantLast {
			t.Fatalf("after %d rows: rows %d to %d, want %d to %d", next, f, l, wantFirst, wantLast)
		}
		if g := k.grid(numberedRows(next, height)); g.Oldest != (f == oldest) || g.Kept != min(next, deskgrid.MaxKept) {
			t.Fatalf("after %d rows: oldest %v, %d kept", next, g.Oldest, g.Kept)
		}
	}
	k.scroll(deskgrid.ScrollLive, pane, height)
	add()
	if first, _ := span(); first != next || k.above != 0 {
		t.Fatalf("back live: row %d first, want %d, %d above", first, next, k.above)
	}

	// Only the blanks at the end that carry nothing are cut.
	red := deskgrid.Cell{Rune: ' ', BG: deskgrid.Indexed(1)}
	blank := deskgrid.Cell{Rune: ' '}
	for _, c := range []struct {
		row  []deskgrid.Cell
		want int
	}{
		{[]deskgrid.Cell{blank, blank}, 0},
		{[]deskgrid.Cell{blank, {Rune: 'x'}, blank}, 2},
		{[]deskgrid.Cell{{Rune: 'x'}, red, blank}, 2},
		{[]deskgrid.Cell{{Rune: ' ', Attrs: deskgrid.Reverse}}, 1},
	} {
		k = keptRows{}
		k.add(c.row, height)
		if got := len(k.rows[0]); got != c.want {
			t.Errorf("%v is kept as %d cells, want %d", c.row, got, c.want)
		}
	}
}
