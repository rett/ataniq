package main

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"math/rand/v2"
	"reflect"
	"strings"
	"testing"
	"time"

	"ataniq/internal/leadholder/wire"
	"ataniq/internal/terminalconsole/deskgrid"
	"ataniq/internal/terminalconsole/sessionpane"
	"ataniq/internal/terminalconsole/sessionpane/snapshotcodec"

	uv "github.com/charmbracelet/ultraviolet"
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

// The screen is what an emulator that has no scrollback and gets the output whole
// shows.
func TestRendererLiveRowsWithoutScrollback(t *testing.T) {
	compare := func(name, output string) {
		t.Helper()
		p, control := newPicture(6, 20), newPicture(6, 20)
		defer p.close()
		defer control.close()
		p.write([]byte(output))
		control.emu.SetScrollbackSize(0)
		control.emu.Write([]byte(output))
		if got, want := p.grid(), control.grid(); !reflect.DeepEqual(got.Rows, want.Rows) || got.FullScreen != want.FullScreen {
			t.Errorf("%s, %q:\n%s\nwant\n%s", name, output, gridText(got), gridText(want))
		}
	}
	pieces := []string{
		"plain text ", "0b1b", "漢字", "e\u0301", "\u0301", "\U0001F469\u200d\U0001F680", "\r\n", "\n\n\n", "\t", "x\x1b[7b",
		"x\x1b[42b", "y\x1b[43b", "z\x1b[500b", "v\x1b[500;b", "u\x1b[50\x000b", "w\x1b[2147483646b", "\x1b[500", "b",
		"\x1b[3S", "\x1b[2T", "\x1b[2J", "\x1b[3J", "\x1b[H",
		"\x1b[2;4r", "\x1b[r", "\x1b[?7l", "\x1b[?7h", "\x1b[31;1m", "\x1b[44m", "\x1b[m", "\x1b[2M", "\x1b[L", "\x1b[?1049h", "\x1b[?1049l",
		strings.Repeat("long ", 500),
	}
	rnd := rand.New(rand.NewPCG(1, 2))
	for i := range 300 {
		var b strings.Builder
		for range 1 + rnd.IntN(40) {
			b.WriteString(pieces[rnd.IntN(len(pieces))])
		}
		compare(fmt.Sprintf("stream %d", i), b.String())
	}

	// A combining mark at every place around the least length of a slice, with a
	// repeat after it.
	const marked = "qe\u0301\x1b[3b"
	for n := deskgrid.MaxKept - len(marked); n <= deskgrid.MaxKept+1; n++ {
		compare(fmt.Sprintf("%d letters", n), strings.Repeat("a", n)+marked)
		compare(fmt.Sprintf("%d letters and a new line", n-2), strings.Repeat("a", n-2)+"\r\n"+marked)
	}

	// The rows before a long repeat and those after it are kept, however the
	// repeat is written.
	for _, repeat := range []string{"\x1b[500b", "\x1b[500;b", "\x1b[50\x000b"} {
		p := newPicture(4, 20)
		p.write([]byte(numberedLines(0, 10) + "x" + repeat + "\r\n" + numberedLines(10, 10)))
		var all strings.Builder
		for _, row := range p.kept.rows {
			all.WriteString(gridText(&deskgrid.Grid{Rows: [][]deskgrid.Cell{row}}) + "\n")
		}
		p.close()
		before := strings.ReplaceAll(numberedLines(0, 7), "\r", "")
		after := strings.ReplaceAll(numberedLines(10, 7), "\r", "")
		if text := all.String(); !strings.HasPrefix(text, before) || !strings.HasSuffix(text, after) {
			t.Errorf("%q, kept:\n%s", repeat, text)
		}
	}
}

func TestRendererSliceEnds(t *testing.T) {
	const most = deskgrid.MaxKept
	letters := func(n int) string { return strings.Repeat("a", n) }
	for _, tc := range []struct {
		name, output string
		want         int
	}{
		{"short output", "ab\ncd", 5},
		{"letters alone", letters(3 * most), 3 * most},
		{"a line feed just before the least length", letters(most-1) + "\n" + letters(most), 2 * most},
		{"a line feed at the least length", letters(most) + "\n" + letters(most), most},
		{"an escape later", letters(most+7) + "\x1b\n" + letters(most), most + 7},
		{"line feeds alone", strings.Repeat("\n", 3*most), most},
	} {
		if got := sliceEnd([]byte(tc.output)); got != tc.want {
			t.Errorf("%s: the slice ends at %d, want %d", tc.name, got, tc.want)
		}
	}

	// An erase of the scrollback takes the rows of its own slice only.
	p := newPicture(4, 20)
	defer p.close()
	p.write([]byte(numberedLines(0, 1000) + "\x1b[3J"))
	if n := len(p.kept.rows); n < 500 {
		t.Errorf("%d rows kept after 1000 and an erase in one write", n)
	}
}

// harvestEachRow is a harvest that reads every line anew.
func harvestEachRow(p *picture) {
	lines := p.emu.Scrollback().Lines()
	for _, line := range lines[max(0, len(lines)-deskgrid.MaxKept):] {
		p.kept.add(rowCells(len(line), line.At), p.rows)
	}
	p.emu.SetScrollbackSize(0)
	p.emu.SetScrollbackSize(scrollWindow)
}

// The kept rows are, cell for cell, those of a harvest that shares none.
func TestRendererSharedRowsAreWhatTheyWere(t *testing.T) {
	pieces := []string{
		"plain text ", "漢字", "e\u0301", "abcdefghijklmnopqrst", "ABCDEFGHIJKLMNOPQRST", "\r\n", "\n\n\n",
		"x\x1b[99b", "y\x1b[99b", " \x1b[99b", "\x1b[8m", "\x1b[7m", "\x1b[S", "\x1b[200S", "\x1b[H\x1b[200M",
		"\x1b[2J", "\x1b[J", "\x1b[H", "\x1b[41m", "\x1b[42m", "\x1b[m", "\x1b[2;4r", "\x1b[r", "\x1b[?1049h", "\x1b[?1049l",
		strings.Repeat("\x1b[6S", 400),
	}
	rnd := rand.New(rand.NewPCG(3, 4))
	var shared, asLong, full bool
	for i := range 36 {
		var out strings.Builder
		for range 40 << (i % 6) {
			out.WriteString(pieces[rnd.IntN(len(pieces))])
		}
		p, control := newPicture(6, 20), newPicture(6, 20)
		p.write([]byte(out.String()))
		for b := []byte(out.String()); len(b) > 0; {
			n := sliceEnd(b)
			control.emu.Write(b[:n])
			harvestEachRow(control)
			b = b[n:]
		}
		p.close()
		control.close()
		if !reflect.DeepEqual(p.kept, control.kept) {
			t.Errorf("stream %d: %d rows kept, want %d, or their cells differ", i, len(p.kept.rows), len(control.kept.rows))
		}
		for j, row := range p.kept.rows {
			if j == 0 || len(row) == 0 || len(row) != len(p.kept.rows[j-1]) {
				continue
			}
			before := p.kept.rows[j-1]
			shared = shared || &row[0] == &before[0]
			asLong = asLong || !reflect.DeepEqual(row, before)
		}
		full = full || len(p.kept.rows) == deskgrid.MaxKept
	}
	if !shared || !asLong || !full {
		t.Errorf("the streams gave shared rows: %v, different rows of one length: %v, all the rows that are kept: %v", shared, asLong, full)
	}
}

func TestSameCellsIsTheSameArray(t *testing.T) {
	line := uv.Line{uv.EmptyCell, uv.EmptyCell, uv.EmptyCell, uv.EmptyCell}
	for _, tc := range []struct {
		name string
		a, b uv.Line
		want bool
	}{
		{"a line and itself", line, line, true},
		{"equal cells of another line", line, append(uv.Line(nil), line...), false},
		{"its first two cells and the line", line[:2], line, false},
		{"its first two cells and its last two", line[:2], line[2:], false},
		{"no cells and nil", uv.Line{}, nil, true},
		{"no cells and a line", uv.Line{}, line, false},
	} {
		if got := sameCells(tc.a, tc.b); got != tc.want {
			t.Errorf("%s: %v", tc.name, got)
		}
	}
}

// Lines that share their cells cost one row for each run of them, and text that
// looks like the end of a repeat costs no harvest.
func TestRendererConvertsSharedRowsOnce(t *testing.T) {
	p := newPicture(deskgrid.MaxRows, deskgrid.MaxCols)
	defer p.close()
	p.write([]byte("\x1b[41m" + strings.Repeat("\x1b[200S", 15)))
	rows := p.kept.rows
	if len(rows) != deskgrid.MaxKept {
		t.Fatalf("%d rows kept", len(rows))
	}
	for i, row := range rows {
		if len(row) != deskgrid.MaxCols || &row[0] != &rows[0][0] {
			t.Fatalf("row %d has %d cells, or not those of the first row", i, len(row))
		}
	}

	const loop = "\x1b[41m\x1b[200S1b"
	output := []byte(strings.Repeat(loop, deskgrid.MaxKept/len(loop)))
	if allocs := testing.AllocsPerRun(3, func() { p.write(output) }); allocs > 1500 {
		t.Errorf("%.0f allocations for %d bytes", allocs, len(output))
	}
}

// history adds the frames of an encoded history.
func (f *frames) history(b []byte) {
	f.t.Helper()
	if err := deskgrid.WriteHistory(f, b); err != nil {
		f.t.Fatal(err)
	}
}

// recentHistory is what a holder's pane keeps, as its history frame carries it.
func recentHistory(t *testing.T, p *sessionpane.Pane) []byte {
	t.Helper()
	r := p.Recent()
	h := wire.History{Oldest: r.Oldest, Approximate: r.Approximate}
	for _, e := range r.Entries {
		h.Entries = append(h.Entries, wire.HistoryEntry{Row: e.Row, Omitted: uint32(e.Omitted)})
	}
	return frameData(t)(wire.EncodeHistory(h.Fit()))
}

func TestRendererTakesHistory(t *testing.T) {
	const rows, cols, lines = 6, 40, 30
	var out strings.Builder
	for i := range lines {
		fmt.Fprintf(&out, "\x1b[%dm%d\x1b[m \x1b[1;48;5;%dm漢字\x1b[m e\u0301 \x1b[4;38;2;1;2;%dmend\x1b[41m  \x1b[m", 31+i%7, i, 100+i, i)
		if i < lines-1 {
			out.WriteString("\r\n")
		}
	}
	holder := sessionpane.New(cols, rows, sessionpane.Options{RecentRows: 100})
	defer holder.Close()
	holder.Write([]byte(out.String()))
	// The same output on a screen that holds all of it.
	tall := newPicture(lines, cols)
	defer tall.close()
	tall.write([]byte(out.String()))
	want := tall.grid().Rows

	in := &frames{t: t}
	in.resize(rows, cols)
	in.snapshot(frameData(t)(holder.AppendSnapshot(nil)))
	in.history(recentHistory(t, holder))
	const up = 7
	for range up {
		in.scroll(deskgrid.ScrollOlder, rows)
	}
	grids := renderAll(t, in, 3+up)
	before, after := grids[1], grids[2]
	if !reflect.DeepEqual(before.Rows, after.Rows) || !reflect.DeepEqual(after.Rows, want[lines-rows:]) {
		t.Errorf("the live rows:\n%s\nafter the history:\n%s", gridText(before), gridText(after))
	}
	if before.Kept != 0 || after.Kept != lines-rows || after.Above != 0 {
		t.Errorf("kept %d and then %d, %d above", before.Kept, after.Kept, after.Above)
	}
	for _, g := range grids[3:] {
		end := lines - g.Above
		for i, row := range g.Rows {
			if w := want[end-len(g.Rows)+i]; !reflect.DeepEqual(trimRow(row), trimRow(w)) {
				t.Errorf("%d above, row %d: %+v, want %+v", g.Above, i, row, w)
			}
		}
	}
	if !grids[len(grids)-1].Oldest {
		t.Errorf("%d parts up are not at the oldest row", up)
	}

	// Rows that the holder recorded with no content are one row that says so.
	holder.SetSensitive(true)
	holder.Write([]byte("\r\n" + numberedLines(5000, 20)))
	holder.SetSensitive(false)
	holder.Write([]byte(numberedLines(0, 20)))
	omitted, entries := 0, holder.Recent().Entries
	for _, e := range entries {
		omitted += e.Omitted
	}
	if omitted < 20 {
		t.Fatalf("the holder omitted %d rows", omitted)
	}
	in = &frames{t: t}
	in.snapshot(frameData(t)(holder.AppendSnapshot(nil)))
	in.history(recentHistory(t, holder))
	for range up {
		in.scroll(deskgrid.ScrollOlder, 40)
	}
	grids = renderAll(t, in, 2+up)
	top := grids[len(grids)-1]
	if top.Kept != len(entries) || !top.Oldest {
		t.Fatalf("%d of %d entries kept, oldest %v", top.Kept, len(entries), top.Oldest)
	}
	note := fmt.Sprintf("\n[%d rows not kept]\n", omitted)
	if text := gridText(top); strings.Count(text, note) != 1 || strings.Contains(text, "row 50") {
		t.Errorf("want %q once in\n%s", note, text)
	}

	t.Run("replaces the rows before it", historyReplacesRows)
}

// numberedHistory is a history of n numbered rows from first.
func numberedHistory(t *testing.T, first, n int) []byte {
	t.Helper()
	p := sessionpane.New(40, 5, sessionpane.Options{RecentRows: n})
	defer p.Close()
	// The screen keeps the last four rows and the empty one of the cursor.
	p.Write([]byte(numberedLines(first, n+4)))
	return recentHistory(t, p)
}

// historyReplacesRows is the part of TestRendererTakesHistory that asks that a
// history takes the place of every row that was kept before it.
func historyReplacesRows(t *testing.T) {
	const rows, cols, pane = 5, 40, 5
	// The rows that scrolled off before the history are not among its rows, nor
	// are they shown: above the screen comes the history's newest row.
	in := &frames{t: t}
	in.resize(rows, cols)
	in.output(numberedLines(0, 54)) // rows 0 to 49 scroll off
	in.history(numberedHistory(t, 1000, 20))
	for range 10 {
		in.scroll(deskgrid.ScrollOlder, pane)
	}
	grids := renderAll(t, in, 13)
	if before, after := grids[1], grids[2]; before.Kept != 50 || after.Kept != 20 || after.Above != 0 || !reflect.DeepEqual(before.Rows, after.Rows) {
		t.Errorf("%d rows kept, then %d, %d above:\n%s", before.Kept, after.Kept, after.Above, gridText(after))
	}
	if first, last := rowsSpan(t, grids[12]); !grids[12].Oldest || first != 1000 || last != 1000+pane-1 {
		t.Errorf("at the top: rows %d to %d, oldest %v", first, last, grids[12].Oldest)
	}
	for _, g := range grids[3:] {
		// Of the screen only its rows 50 to 53 may be seen under the history.
		for _, line := range strings.Split(gridText(g), "\n") {
			var n int
			if fmt.Sscanf(line, "row %d", &n); line != "" && n < 50 {
				t.Errorf("%d above, a row from before the history: %q", g.Above, line)
			}
		}
	}

	// Of more than 2,000 rows the newest are kept.
	const more = 500
	p := newPicture(rows, cols)
	defer p.close()
	if err := p.history(numberedHistory(t, 0, deskgrid.MaxKept+more)); err != nil {
		t.Fatal(err)
	}
	for range deskgrid.MaxKept / (pane - 1) * 2 {
		p.kept.scroll(deskgrid.ScrollOlder, pane, rows)
	}
	g := p.grid()
	if first, last := rowsSpan(t, g); g.Kept != deskgrid.MaxKept || !g.Oldest || first != more || last != more+pane-1 {
		t.Errorf("a long history: %d kept, at the top rows %d to %d, oldest %v", g.Kept, first, last, g.Oldest)
	}

	// At the top of a long history a shorter one comes: the place is cut to the
	// rows there are now, so its oldest rows are shown.
	if err := p.history(numberedHistory(t, 7000, 30)); err != nil {
		t.Fatal(err)
	}
	g = p.grid()
	if first, last := rowsSpan(t, g); g.Kept != 30 || g.Above != 30+rows-pane || !g.Oldest || first != 7000 || last != 7000+pane-1 {
		t.Errorf("a shorter history: %d kept, %d above, rows %d to %d, oldest %v", g.Kept, g.Above, first, last, g.Oldest)
	}
}

// Erasing the scrollback does not empty the kept rows, as in the holder.
func TestRendererKeepsRowsAfterErase(t *testing.T) {
	const rows, cols, pane = 5, 40, 5
	in := &frames{t: t}
	in.resize(rows, cols)
	in.output(numberedLines(0, 30))
	in.output("\x1b[3J")
	for range 10 {
		in.scroll(deskgrid.ScrollOlder, pane)
	}
	grids := renderAll(t, in, 13)
	if before, after := grids[1].Kept, grids[2].Kept; before != 26 || after != before {
		t.Errorf("%d rows kept, %d after the erase", before, after)
	}
	if first, last := rowsSpan(t, grids[12]); !grids[12].Oldest || first != 0 || last != pane-1 {
		t.Errorf("at the top: rows %d to %d, oldest %v", first, last, grids[12].Oldest)
	}
}

func TestRendererKeepsRowsThatScroll(t *testing.T) {
	const rows, cols = 10, 40
	holder := sessionpane.New(cols, rows, sessionpane.Options{RecentRows: deskgrid.MaxKept})
	defer holder.Close()
	holder.Write([]byte(numberedLines(0, 300)))

	const pane, up = 200, 12
	// see scrolls to the oldest row and returns the first and the last kept row,
	// after it has seen every row between them.
	see := func(in *frames, operations int) (first, last, kept int) {
		t.Helper()
		for range up {
			in.scroll(deskgrid.ScrollOlder, pane)
		}
		grids := renderAll(t, in, operations+up)
		kept = grids[operations-1].Kept
		for i, g := range grids[operations:] {
			// The part next to the screen may end in its last, empty row.
			if n := len(g.Rows); len(trimRow(g.Rows[n-1])) == 0 {
				g.Rows = g.Rows[:n-1]
			}
			f, l := rowsSpan(t, g)
			if i == 0 {
				last = l
			} else if l < first-1 {
				t.Fatalf("part %d ends with row %d, the one before starts with row %d", i, l, first)
			}
			first = f
		}
		if !grids[len(grids)-1].Oldest {
			t.Fatalf("%d parts up are not at the oldest row", up)
		}
		return first, last, kept
	}

	in := &frames{t: t}
	in.snapshot(frameData(t)(holder.AppendSnapshot(nil)))
	in.history(recentHistory(t, holder))
	in.output(numberedLines(300, 100))
	in.output(numberedLines(400, 150))
	// 550 rows and the empty one of the cursor, of which the screen has 10.
	if first, last, kept := see(in, 4); first != 0 || last < 540 || kept != 541 {
		t.Errorf("rows %d to %d, %d kept", first, last, kept)
	}

	tail := numberedLines(0, 2100)
	in = &frames{t: t}
	in.resize(rows, cols)
	in.output(strings.Repeat("\n", deskgrid.MaxPayload-len(tail)) + tail)
	if first, last, kept := see(in, 2); first != 2100-9-deskgrid.MaxKept || last < 2090 || kept != deskgrid.MaxKept {
		t.Errorf("after one frame: rows %d to %d, %d kept", first, last, kept)
	}
	in = &frames{t: t}
	in.output(strings.Repeat("\n", deskgrid.MaxPayload))
	if g := renderAll(t, in, 1)[0]; g.Kept != deskgrid.MaxKept || g.Above != 0 {
		t.Errorf("after a frame of line feeds: %d kept, %d above", g.Kept, g.Above)
	}
}

func TestRendererHistoryRefusals(t *testing.T) {
	const secret = "SECRET-IN-A-ROW"
	holder := sessionpane.New(500, 5, sessionpane.Options{RecentRows: 200})
	defer holder.Close()
	for range 200 {
		holder.Write([]byte(secret + strings.Repeat("x", 480) + "\r\n"))
	}
	good := recentHistory(t, holder)
	if len(good) <= deskgrid.MaxPayload {
		t.Fatalf("a history of %d bytes is one chunk", len(good))
	}
	version := bytes.Clone(good)
	version[0]++
	h, err := wire.DecodeHistory(good)
	if err != nil {
		t.Fatal(err)
	}
	last := &h.Entries[len(h.Entries)-1]
	last.Row = append(bytes.Clone(last.Row), 0) // the decoder reads every cell first
	badRow := frameData(t)(wire.EncodeHistory(h))
	whole := &frames{t: t}
	whole.history(good)
	first := whole.Next(5 + deskgrid.MaxPayload)

	const undecoded, frame = "render: history not decoded\n", "render: history frames refused\n"
	for _, tc := range []struct {
		name string
		in   func(*frames)
		log  string
	}{
		{"cut short", func(f *frames) { f.history(good[:len(good)-1]) }, undecoded},
		{"another version", func(f *frames) { f.history(version) }, undecoded},
		{"a row that does not decode", func(f *frames) { f.history(badRow) }, undecoded},
		{"text", func(f *frames) { f.history([]byte(secret)) }, undecoded},
		{"frame inside a history", func(f *frames) { f.Write(first); f.output(secret) }, frame},
		{"stream ends inside a history", func(f *frames) { f.Write(first) }, frame},
		{"starts with a later chunk", func(f *frames) { f.Write(whole.Bytes()) }, frame},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := &frames{t: t}
			in.resize(5, 20)
			tc.in(in)
			grids, log, code := render(t, in)
			if code != renderFailed || log != tc.log || len(grids) != 1 {
				t.Errorf("exit %d, log %q, %d grids, want log %q and one grid", code, log, len(grids), tc.log)
			}
		})
	}

	// The kept rows and the place are as before.
	p := newPicture(5, 20)
	defer p.close()
	p.write([]byte(numberedLines(0, 30)))
	p.kept.scroll(deskgrid.ScrollOlder, 5, 5)
	was := p.grid()
	for _, b := range [][]byte{good[:len(good)-1], version, badRow} {
		if err := p.history(b); err != errHistoryDecode {
			t.Errorf("a refused history: %v", err)
		}
	}
	if got := p.grid(); was.Above == 0 || !reflect.DeepEqual(got, was) {
		t.Errorf("a refused history left %d kept, %d above:\n%s", got.Kept, got.Above, gridText(got))
	}
}

// The decoder of a history and the kept rows need nothing that the confinement
// takes away: a real confined child takes a full one and scrolls to its top.
func TestRendererHistoryConfined(t *testing.T) {
	const rows, cols, pane = 24, 500, 200
	holder := sessionpane.New(cols, rows, sessionpane.Options{RecentRows: deskgrid.MaxKept})
	defer holder.Close()
	for i := range deskgrid.MaxKept + rows {
		text := fmt.Sprintf("row %d \x1b[%dm", i, 31+i%7)
		holder.Write([]byte(text + strings.Repeat("abcdefghij", 48) + "\x1b[m\r\n"))
	}
	history := recentHistory(t, holder)
	h, err := wire.DecodeHistory(history)
	if err != nil {
		t.Fatal(err)
	}
	kept := len(h.Entries)
	if kept < deskgrid.MaxKept/2 {
		t.Fatalf("a history of %d bytes has only %d rows", len(history), kept)
	}

	cmd, in, out, logr, err := spawn(staticTestRenderer(t), []string{renderArg})
	if err != nil {
		t.Fatal(err)
	}
	defer logr.Close()
	defer out.Close()
	defer in.Close()
	kill := time.AfterFunc(time.Minute, func() { cmd.Process.Kill() })
	defer kill.Stop()
	ended := func() (string, int) {
		in.Close()
		log, _ := io.ReadAll(logr)
		return string(log), exitCode(cmd.Wait())
	}
	r := bufio.NewReader(out)
	// ask writes one operation and reads its grid.
	ask := func(add func(*frames)) *deskgrid.Grid {
		t.Helper()
		f := &frames{t: t}
		add(f)
		_, werr := in.Write(f.Bytes())
		g, err := deskgrid.DecodeGrid(r)
		if werr != nil || err != nil {
			log, code := ended()
			if code == renderNoConfine {
				unavailable(t, log)
			}
			t.Fatalf("write %v, grid %v, exit %d, log %q", werr, err, code, log)
		}
		return g
	}
	ask(func(f *frames) { f.snapshot(frameData(t)(holder.AppendSnapshot(nil))) })
	if g := ask(func(f *frames) { f.history(history) }); g.Kept != kept || g.Above != 0 {
		t.Fatalf("%d of %d rows kept, %d above", g.Kept, kept, g.Above)
	}
	var g *deskgrid.Grid
	for range deskgrid.MaxKept/(pane-1) + 2 {
		g = ask(func(f *frames) { f.scroll(deskgrid.ScrollOlder, pane) })
	}
	first, last := rowsSpan(t, g)
	if want := deskgrid.MaxKept + 1 - kept; !g.Oldest || first != want || last != want+pane-1 || len(g.Rows[0]) < 480 {
		t.Errorf("at the top: rows %d to %d, oldest %v, %d cells", first, last, g.Oldest, len(g.Rows[0]))
	}
	g = ask(func(f *frames) { f.scroll(deskgrid.ScrollLive, pane) })
	if _, last := rowsSpan(t, &deskgrid.Grid{Rows: g.Rows[:rows-1]}); g.Above != 0 || last != deskgrid.MaxKept+rows-1 {
		t.Errorf("live again: %d above, last row %d", g.Above, last)
	}
	if log, code := ended(); code != renderOK || log != "" {
		t.Errorf("exit %d, log %q", code, log)
	}
}

// A resize takes rows away under a scrolled part: the part is brought back into
// the rows that are left, and is live when a pane shows them all.
func TestRendererResizeWhileScrolled(t *testing.T) {
	const cols, pane = 40, 10
	for _, tc := range []struct{ lines, kept, above int }{
		{lines: 100, kept: 1, above: 1},
		{lines: 99, kept: 0, above: 0},
	} {
		in := &frames{t: t}
		in.resize(100, cols)
		in.output(numberedLines(0, tc.lines))
		for range 20 {
			in.scroll(deskgrid.ScrollOlder, pane)
		}
		in.resize(5, cols)
		in.scroll(deskgrid.ScrollLive, pane)
		grids := renderAll(t, in, 24)
		if g := grids[21]; g.Kept != tc.kept || !g.Oldest || g.Above != 100+tc.kept-pane {
			t.Fatalf("%d lines, at the top: %d kept, %d above, oldest %v", tc.lines, g.Kept, g.Above, g.Oldest)
		}
		if g := grids[22]; g.Kept != tc.kept || g.Above != tc.above || g.Oldest != (tc.above > 0) || len(g.Rows) != 5 {
			t.Errorf("%d lines, resized: %d kept, %d above, oldest %v, %d rows", tc.lines, g.Kept, g.Above, g.Oldest, len(g.Rows))
		}
		if g := grids[23]; g.Above != 0 || len(g.Rows) != 5 {
			t.Errorf("%d lines, live: %d above, %d rows", tc.lines, g.Above, len(g.Rows))
		}
	}
}
