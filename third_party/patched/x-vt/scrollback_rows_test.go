package vt

import (
	"fmt"
	"math/rand/v2"
	"reflect"
	"slices"
	"strings"
	"testing"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
)

// A line that is marked whole (blank.go) goes to the scrollback from its mark,
// and a full scrollback starts its list one line later instead of moving it.
// These tests compare the rows with what reading the cells gave, and bound the
// work: what is read, written, made and moved, and not the time.

// refPush and refPushN are Scrollback.Push and PushN as they were before the
// marked lines and before the list that starts one line later.
func refPush(s *Scrollback, line uv.Line) {
	if s == nil || s.maxLines <= 0 {
		return
	}

	lastNonEmpty := -1
	for i := len(line) - 1; i >= 0; i-- {
		c := &line[i]
		if !c.IsZero() && !c.Equal(&uv.EmptyCell) {
			lastNonEmpty = i
			break
		}
	}

	cloned := slices.Clone(line[:lastNonEmpty+1])

	if len(s.lines) >= s.maxLines {
		s.lines = slices.Delete(s.lines, 0, 1)
	}
	s.lines = append(s.lines, cloned)
}

func refPushN(s *Scrollback, buf *uv.RenderBuffer, y, n int) {
	if s == nil || buf == nil || n <= 0 {
		return
	}

	for i := range min(n, buf.Height()-y) {
		if line := buf.Line(y + i); line != nil {
			refPush(s, line)
		}
	}
}

// keptRowsDiff returns the first difference of two lists of rows, cell for
// cell and with a nil row told from an empty one, or "".
func keptRowsDiff(got, want []uv.Line) string {
	if len(got) != len(want) {
		return fmt.Sprintf("%d rows, want %d", len(got), len(want))
	}
	for y := range got {
		g, w := got[y], want[y]
		if (g == nil) != (w == nil) {
			return fmt.Sprintf("row %d: nil is %v, want %v", y, g == nil, w == nil)
		}
		if len(g) != len(w) {
			return fmt.Sprintf("row %d: %d cells, want %d", y, len(g), len(w))
		}
		for x := range g {
			// Most cells are equal as they stand, which is quicker to see.
			if g[x] != w[x] && !reflect.DeepEqual(g[x], w[x]) {
				return fmt.Sprintf("row %d column %d: %#v, want %#v", y, x, g[x], w[x])
			}
		}
	}
	return ""
}

// keptRowIsAll reports whether a row has cells and ok holds for each of them.
func keptRowIsAll(row uv.Line, ok func(c *uv.Cell) bool) bool {
	for x := range row {
		if !ok(&row[x]) {
			return false
		}
	}
	return len(row) > 0
}

// The rows of the scrollback are what they were when every one was read from
// the cells of its line. One emulator runs a stream whole and keeps its marks
// from one sequence to the next. The other gets the same bytes cut before
// every control character, with the marks dropped before each part, so that a
// sequence that scrolls finds no mark and reads its rows from the cells, and
// it never drops a row.
func TestScrolledRowsAreWhatTheyWere(t *testing.T) {
	const bottom = "\x1b[999;1H"
	extra := []string{
		"\x1b[200S", "\x1b[3S", "\x1b[S",
		"\x1b[H\x1b[200M", "\x1b[H\x1b[2M", "\x1b[H\x1b[M",
		"\x1b[J", "\x1b[1J", "\x1b[2J", "\x1b[3J",
		bottom + "\n", bottom + "\n\n\n", bottom + "\x1bD", "\x1b[999;4H\x1b[1K\n",
		"\x1b[2T", "\x1b[L",
		"\x1b[44m", "\x1b[42m", "\x1b[m", "\x1b[7m",
		"\x1b[2;3r", "\x1b[r",
		"\x1b[?69h\x1b[2;4s", "\x1b[?69l",
		"\x1b[?1049h", "\x1b[?1049l",
		"\x1bc",
		"\x1b]8;;http://b.example/\x1b\\link\x1b]8;;\x1b\\",
		"\x1b[31mred\x1b[39m",
		"\u4e16\u754c",
		"word",
		"q\x1b[400b",
	}
	const unbounded = 1 << 20
	seeds := uint64(60)
	if raceEnabled {
		seeds = 12 // the race detector is slow
	}
	compared, backgrounds, letters, dropped := 0, 0, 0, 0
	for seed := uint64(1); seed <= seeds; seed++ {
		rng := rand.New(rand.NewPCG(seed, 41))
		w, h, ops := stateStream(rng, 150)
		a, c := NewEmulator(w, h), NewEmulator(w, h)
		size := []int{1, 3, 50, 2001}[seed%4]
		a.SetScrollbackSize(size)
		c.SetScrollbackSize(unbounded)

		write := func(data []byte) {
			a.Write(data)
			for len(data) > 0 {
				n := 1
				for n < len(data) && data[n] >= 0x20 {
					n++
				}
				dropMarks(c)
				c.Write(data[:n])
				data = data[n:]
			}
		}
		check := func(i int, what string) {
			t.Helper()
			where := fmt.Sprintf("seed %d, op %d (%s), screen %dx%d, scrollback %d", seed, i, what, a.Width(), a.Height(), size)
			if d := stateDiff(a.State(), c.State()); d != "" {
				t.Fatalf("%s: %s", where, d)
			}
			for j := range a.scrs {
				if ta, tc := touchedOf(&a.scrs[j]), touchedOf(&c.scrs[j]); !reflect.DeepEqual(ta, tc) {
					t.Fatalf("%s: the touched lines of screen %d differ: %v and %v", where, j, ta, tc)
				}
				a.scrs[j].ClearTouched()
				c.scrs[j].ClearTouched()
			}
			if d := checkMarks(a); d != "" {
				t.Fatalf("%s: %s", where, d)
			}
			got, want := a.Scrollback().Lines(), c.Scrollback().Lines()
			if len(want) > size {
				want = want[len(want)-size:]
				dropped++
			}
			if d := keptRowsDiff(got, want); d != "" {
				t.Fatalf("%s: %s", where, d)
			}
			for _, row := range got {
				if keptRowIsAll(row, func(c *uv.Cell) bool { return c.Content == " " && c.Style.Bg != nil }) {
					backgrounds++
				}
				if len(row) > 1 && keptRowIsAll(row, func(c *uv.Cell) bool { return c.Content == "z" }) {
					letters++
				}
			}
			compared++
		}

		for i, op := range ops {
			if op.data == nil {
				applyStateOp(a, op)
				applyStateOp(c, op)
				check(i, "resize")
				continue
			}
			write(op.data)
			check(i, fmt.Sprintf("%q", op.data))
			pair := extra[rng.IntN(len(extra))] + extra[rng.IntN(len(extra))]
			write([]byte(pair))
			check(i, fmt.Sprintf("%q", pair))
			if rng.IntN(6) == 0 && a.Quiescent() {
				// The lines that a repeat fills keep their marks when the
				// scrollback comes back, and go to it later.
				a.SetScrollbackSize(0)
				c.SetScrollbackSize(0)
				write([]byte("z\x1b[300b"))
				a.SetScrollbackSize(size)
				c.SetScrollbackSize(unbounded)
				check(i, "a repeat without a scrollback")
			}
		}
	}
	t.Logf("%d operations compared; %d rows of a background, %d of one letter, %d times a full scrollback that had dropped rows", compared, backgrounds, letters, dropped)
	if backgrounds == 0 {
		t.Error("no row was all background")
	}
	if letters == 0 {
		t.Error("no row was all z")
	}
	if dropped == 0 {
		t.Error("no scrollback was full and had dropped rows")
	}
}

// The list of the scrollback is the newest lines, whatever was pushed, from a
// line or from a mark, and however the size changed, and a row is not the line
// it was made of.
func TestScrollbackListIsTheNewestLines(t *testing.T) {
	blank, zero := uv.EmptyCell, uv.Cell{}
	blue, green, letter := uv.EmptyCell, uv.EmptyCell, uv.EmptyCell
	blue.Style.Bg = ansi.Blue
	green.Style.Bg = ansi.Green
	letter.Content = "k"
	cells := []*uv.Cell{&blank, &zero, &blue, &green, &letter}
	sizes := []int{0, 1, 3, 4, 40, 300}
	full := map[int]int{}
	for seed := uint64(1); seed <= 40; seed++ {
		rng := rand.New(rand.NewPCG(seed, 43))
		size := sizes[1+rng.IntN(len(sizes)-1)]
		got, want := NewScrollback(size), NewScrollback(size)
		for step := 0; step < 2000; step++ {
			var what string
			switch r := rng.IntN(400); {
			case r == 0:
				what = "Clear"
				got.Clear()
				want.Clear()
			case r < 4:
				size = sizes[rng.IntN(len(sizes))]
				what = fmt.Sprintf("SetMaxLines(%d)", size)
				got.SetMaxLines(size)
				want.SetMaxLines(size)
			case r < 200:
				line := make(uv.Line, rng.IntN(5))
				for x := range line {
					line[x] = *cells[rng.IntN(len(cells))]
				}
				what = fmt.Sprintf("Push of %d cells", len(line))
				got.Push(line)
				refPush(want, line)
				for x := range line {
					line[x].Content = "changed"
				}
			default:
				c, width := cells[rng.IntN(len(cells))], 1+rng.IntN(3)
				counts := []int{1, 1, 1, 0, 2, 3, size - 1, size, size + 1, 2 * size}
				count := counts[rng.IntN(len(counts))]
				what = fmt.Sprintf("pushMarked(%q, %d, %d)", c.Content, width, count)
				line := make(uv.Line, width)
				for x := range line {
					line[x] = *c
				}
				if size > 0 && count > 0 && got.Len() == size {
					full[size]++
				}
				got.pushMarked(c, width, count)
				for range count {
					refPush(want, line)
				}
			}
			if d := keptRowsDiff(got.Lines(), want.Lines()); d != "" {
				t.Fatalf("seed %d step %d, %s, size %d: %s", seed, step, what, size, d)
			}
		}
	}
	for _, size := range sizes[1:] {
		if full[size] == 0 {
			t.Errorf("a full scrollback of %d never took a line", size)
		}
	}
}

// A scroll neither reads nor writes the cells of a line that is marked whole,
// also with a scrollback that keeps it.
func TestScrollReadsNoMarkedLine(t *testing.T) {
	const w, h = 20, 6
	text := strings.Repeat("x", w*h)
	for _, pen := range []string{"", "\x1b[44m"} {
		e := NewEmulator(w, h)
		// The pen is set before the scroll that marks the lines and stays, or
		// the marks would be of another cell than the scrolls below blank with.
		e.Write([]byte(text + pen + "\x1b[200S"))
		if d := checkMarks(e); d != "" {
			t.Fatal(d)
		}
		for y := range e.scr.buf.Lines {
			if !e.scr.markedWhole(y) {
				t.Fatalf("pen %q: line %d is not marked after the scroll", pen, y)
			}
			e.scr.buf.Lines[y][w-1].Content = "Z" // behind the marks' back
		}
		for _, s := range []struct{ at, seq string }{
			{"\x1b[H", "\x1b[200S"},
			{"\x1b[H", "\x1b[S"},
			{"\x1b[H", "\x1b[200M"},
			{"\x1b[H", "\x1b[M"},
			{"\x1b[6;1H", "\n"},
			{"\x1b[6;1H", "\x1bD"},
		} {
			e.ClearScrollback()
			e.Write([]byte(s.at + strings.Repeat(s.seq, 40)))
			for y, line := range e.scr.buf.Lines {
				if line[w-1].Content != "Z" {
					t.Errorf("pen %q, %q: line %d was written", pen, s.seq, y)
				}
			}
			if n := e.ScrollbackLen(); n < 40 {
				t.Errorf("pen %q, %q: %d rows were kept, want at least 40", pen, s.seq, n)
			}
			for y, row := range e.Scrollback().Lines() {
				if slices.ContainsFunc(row, func(c uv.Cell) bool { return c.Content == "Z" }) {
					t.Fatalf("pen %q, %q: row %d was read from the cells of a marked line", pen, s.seq, y)
				}
			}
		}
	}

	// Between two writes of a stream no line is written: every line that a
	// scroll blanked is still stale after the next one.
	e := NewEmulator(w, h)
	e.Write([]byte(text))
	for i := range 3 {
		e.scr.ScrollUp(h)
		if e.scr.stale != h {
			t.Errorf("scroll %d: %d stale lines, want %d", i, e.scr.stale, h)
		}
	}

	// A stale line that is not blank, on a screen whose cells are: the rows are
	// what the marks say, and the cells do not say it yet.
	z := uv.EmptyCell
	z.Content = "z"
	for _, save := range []struct {
		name string
		do   func(s *Screen)
	}{
		{"ClearWithScrollback", func(s *Screen) { s.ClearWithScrollback() }},
		{"ScrollUp", func(s *Screen) { s.ScrollUp(h) }},
	} {
		e := NewEmulator(w, h)
		s := e.scr
		for y := range h {
			s.fillLine(y, s.fillCell(&z))
		}
		if s.stale != h {
			t.Fatalf("%s: %d stale lines before, want %d", save.name, s.stale, h)
		}
		save.do(s)
		if s.stale != h {
			t.Errorf("%s: %d stale lines, want %d", save.name, s.stale, h)
		}
		// A line that was written is marked stale again, so the count above
		// cannot tell: the cells must still be the blank ones the screen had.
		for y, line := range s.buf.Lines {
			if x := slices.IndexFunc(line, func(c uv.Cell) bool { return c != uv.EmptyCell }); x >= 0 {
				t.Errorf("%s: cell %d,%d is %#v, want the blank cell: the line was written", save.name, x, y, line[x])
				break
			}
		}
		rows := e.Scrollback().Lines()
		if len(rows) != h {
			t.Errorf("%s: %d rows were kept, want %d", save.name, len(rows), h)
		}
		for y, row := range rows {
			if len(row) != w || !keptRowIsAll(row, func(c *uv.Cell) bool { return *c == z }) {
				t.Errorf("%s: row %d is %q, want %d times z", save.name, y, row.String(), w)
			}
		}
	}
}

// The rows of lines with the same mark share one line of cells, and the
// scrollback lets go of it when it is cleared or keeps nothing.
func TestMarkedRowsShareOneLine(t *testing.T) {
	const w, h, size = 500, 200, 2001
	e := NewEmulator(w, h)
	e.SetScrollbackSize(size)
	scroll := []byte("\x1b[200S")
	e.Write([]byte("\x1b[44m" + strings.Repeat(string(scroll), 15)))
	rows := e.Scrollback().Lines()
	if len(rows) != size {
		t.Fatalf("%d rows were kept, want %d", len(rows), size)
	}
	for y, row := range rows {
		if len(row) != w {
			t.Fatalf("row %d has %d cells, want %d", y, len(row), w)
		}
		if &row[0] != &rows[0][0] {
			t.Fatalf("row %d has cells of its own", y)
		}
	}
	if n := testing.AllocsPerRun(100, func() { e.Write(scroll) }); n > 20 {
		t.Errorf("a scroll of %d marked lines makes %v allocations, want at most 20", h, n)
	}

	sb := e.Scrollback()
	for _, drop := range []struct {
		name string
		do   func()
	}{
		{"Clear", sb.Clear},
		{"SetMaxLines(0)", func() { sb.SetMaxLines(0) }},
	} {
		e.Write(scroll)
		if sb.row == nil || sb.rowCell == nil {
			t.Fatalf("before %s: the scrollback holds no row of a mark", drop.name)
		}
		drop.do()
		if sb.row != nil || sb.rowCell != nil {
			t.Errorf("%s: the scrollback still holds the row of a mark", drop.name)
		}
	}
}

// A full scrollback that takes a line seldom moves the others: its list starts
// at the entry that was the second.
func TestFullScrollbackMovesFewRows(t *testing.T) {
	const size, more = 2001, 20000
	s := NewScrollback(size)
	line := uv.Line{{Content: "x", Width: 1}}
	for range size {
		s.Push(line)
	}
	moves := 0
	for i := range more {
		first, second := &s.lines[0], &s.lines[1]
		if i%2 == 0 {
			s.Push(line)
		} else {
			s.pushMarked(&blankFill, 1, 1)
		}
		if &s.lines[0] != second {
			moves++
		}
		// The line that was dropped is not kept by the array.
		if *first != nil {
			t.Fatalf("line %d: the entry of the line that was dropped still holds it", i)
		}
	}
	t.Logf("the list moved %d times for %d lines", moves, more)
	if s.Len() != size {
		t.Errorf("the scrollback holds %d lines, want %d", s.Len(), size)
	}
	if limit := more * 8 / size; moves > limit {
		t.Errorf("the list moved %d times for %d lines, want at most %d", moves, more, limit)
	}

	// A push of as many lines as the scrollback holds drops all of them, and the
	// list starts again where it is: at most once does it start at another
	// entry (when the array of a list that was shifted has no room, which is not
	// the case here), and not 100 times, one for each push, as when the lines
	// are added one after another or the list always starts later.
	changes := 0
	for range 100 {
		first := &s.lines[0]
		s.pushMarked(&blankFill, 1, size)
		if s.Len() != size {
			t.Fatalf("the scrollback holds %d lines after a push of %d, want %d", s.Len(), size, size)
		}
		if &s.lines[0] != first {
			changes++
		}
	}
	if changes > 1 {
		t.Errorf("the list started at another entry %d times in 100 pushes of %d lines, want at most 1", changes, size)
	}
}
