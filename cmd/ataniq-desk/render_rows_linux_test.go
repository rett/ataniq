package main

import (
	"bytes"
	"fmt"
	"math/rand/v2"
	"reflect"
	"strings"
	"testing"

	"ataniq/internal/terminalconsole/deskgrid"
	"ataniq/internal/terminalconsole/sessionpane/snapshotcodec"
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

// scroll adds a scroll frame.
func (f *frames) scroll(dir deskgrid.Scroll, pane int) {
	f.t.Helper()
	f.add(deskgrid.KindScroll, frameData(f.t)(deskgrid.ScrollPayload(dir, pane)))
}

// numberedLines is output that writes the numbered rows from first, each ended
// by a line feed.
func numberedLines(first, n int) string {
	var b strings.Builder
	for i := range n {
		fmt.Fprintf(&b, "row %d\r\n", first+i)
	}
	return b.String()
}

func TestRendererFullScreenKeepsNone(t *testing.T) {
	const rows = 5
	in := &frames{t: t}
	in.resize(rows, 40)
	in.output(numberedLines(0, 20)) // rows 0 to 15 scroll off
	in.output("\x1b[?1049h\x1b[H" + strings.Repeat("PAGE\r\n", 100))
	in.scroll(deskgrid.ScrollOlder, rows)
	in.scroll(deskgrid.ScrollOlder, rows)
	in.scroll(deskgrid.ScrollLive, rows)
	in.output("\x1b[?1049l")
	in.output(numberedLines(20, 1))
	grids := renderAll(t, in, 8)
	for i, want := range []struct {
		kept int
		full bool
	}{{0, false}, {16, false}, {16, true}, {16, true}, {16, true}, {16, true}, {16, false}, {17, false}} {
		if g := grids[i]; g.Kept != want.kept || g.FullScreen != want.full {
			t.Errorf("grid %d: %d rows kept, full screen %v, want %+v", i, g.Kept, g.FullScreen, want)
		}
	}
	if text := gridText(grids[3]); grids[3].Above == 0 || !strings.HasPrefix(text, "row 12\nrow 13\nrow 14\nrow 15\nPAGE") {
		t.Errorf("one part up from the page, %d above:\n%s", grids[3].Above, text)
	}
	if first, last := rowsSpan(t, grids[4]); first != 8 || last != 12 {
		t.Errorf("two parts up from the page: rows %d to %d", first, last)
	}
	if text := gridText(grids[5]); !strings.HasPrefix(text, "PAGE") {
		t.Errorf("live again on the page:\n%s", text)
	}
	if text := gridText(grids[7]); text != "row 17\nrow 18\nrow 19\nrow 20\n" {
		t.Errorf("back on the main screen:\n%s", text)
	}
}

func TestRendererDropsRows(t *testing.T) {
	const rows, cols = 5, 40
	snap := snapshotOf(t, cols, rows, "RESTORED")
	for _, up := range []bool{false, true} {
		in := &frames{t: t}
		in.resize(rows, cols)
		fill := func() {
			in.output(numberedLines(0, 30))
			dir := deskgrid.ScrollLive
			if up {
				dir = deskgrid.ScrollOlder
			}
			in.scroll(dir, rows)
		}
		fill()
		in.snapshot(snap)
		fill()
		in.add(deskgrid.KindReset, nil)
		grids := renderAll(t, in, 7)
		for _, i := range []int{2, 5} {
			if g := grids[i]; g.Kept < 26 || (g.Above > 0) != up {
				t.Fatalf("before: %d kept, %d above", g.Kept, g.Above)
			}
		}
		for i, want := range map[int]string{3: "RESTORED\n\n\n\n", 6: "\n\n\n\n"} {
			if g := grids[i]; g.Kept != 0 || g.Above != 0 || g.Oldest || gridText(g) != want {
				t.Errorf("scrolled %v, grid %d: %d kept, %d above, oldest %v:\n%s", up, i, g.Kept, g.Above, g.Oldest, gridText(g))
			}
		}
	}

	// A snapshot that is refused, before or by the emulator, changes nothing.
	p := newPicture(rows, cols)
	defer p.close()
	p.write([]byte(numberedLines(0, 30)))
	p.kept.scroll(deskgrid.ScrollOlder, rows, rows)
	was := p.grid()
	if was.Kept != 26 || was.Above == 0 {
		t.Fatalf("%d kept, %d above", was.Kept, was.Above)
	}
	var b bytes.Buffer
	if err := deskgrid.WriteSnapshot(&b, append(bytes.Clone(snap), 0)); err != nil {
		t.Fatal(err)
	}
	f, err := deskgrid.ReadFrame(&b)
	if err != nil {
		t.Fatal(err)
	}
	if err := p.apply(&b, f); err != errSnapshotDecode {
		t.Fatalf("a snapshot with a byte left over: %v", err)
	}
	st, _, err := snapshotcodec.Decode(snap)
	if err != nil {
		t.Fatal(err)
	}
	st.Screens[1].Cells = st.Screens[1].Cells[1:]
	if err := p.restore(st); err != errSnapshotState {
		t.Fatalf("a state with a cell missing: %v", err)
	}
	if got := p.grid(); !reflect.DeepEqual(got, was) {
		t.Errorf("a refused snapshot left %d kept, %d above:\n%s", got.Kept, got.Above, gridText(got))
	}
}

// The screen is what an emulator that has no scrollback and gets the output
// whole shows. A long repeat is what the scrollback would change.
func TestRendererLiveRowsWithoutScrollback(t *testing.T) {
	pieces := []string{
		"plain text ", "0b1b", "漢字", "e\u0301", "\U0001F469\u200d\U0001F680", "\r\n", "\n\n\n", "\t", "x\x1b[7b",
		"x\x1b[42b", "y\x1b[43b", "z\x1b[500b", "w\x1b[2147483646b", "\x1b[500", "b", "\x1b[3S", "\x1b[2T", "\x1b[2J", "\x1b[3J", "\x1b[H",
		"\x1b[2;4r", "\x1b[r", "\x1b[?7l", "\x1b[?7h", "\x1b[31;1m", "\x1b[44m", "\x1b[m", "\x1b[2M", "\x1b[L", "\x1b[?1049h", "\x1b[?1049l",
		strings.Repeat("long ", 500),
	}
	rnd := rand.New(rand.NewPCG(1, 2))
	for i := range 300 {
		var b strings.Builder
		for range 1 + rnd.IntN(40) {
			b.WriteString(pieces[rnd.IntN(len(pieces))])
		}
		p, control := newPicture(6, 20), newPicture(6, 20)
		p.write([]byte(b.String()))
		control.emu.SetScrollbackSize(0)
		control.emu.Write([]byte(b.String()))
		if got, want := p.grid(), control.grid(); !reflect.DeepEqual(got.Rows, want.Rows) || got.FullScreen != want.FullScreen {
			t.Errorf("stream %d, %q:\n%s\nwant\n%s", i, b.String(), gridText(got), gridText(want))
		}
		p.close()
		control.close()
	}

	// The rows before a long repeat and those after it are kept.
	p := newPicture(4, 20)
	defer p.close()
	p.write([]byte(numberedLines(0, 10) + "x\x1b[500b\r\n" + numberedLines(10, 10)))
	var all strings.Builder
	for _, row := range p.kept.rows {
		all.WriteString(gridText(&deskgrid.Grid{Rows: [][]deskgrid.Cell{row}}) + "\n")
	}
	if text := all.String(); !strings.HasPrefix(text, "row 0\nrow 1\n") || !strings.HasSuffix(text, "row 15\nrow 16\n") {
		t.Errorf("kept:\n%s", text)
	}
}
