package vt

import (
	"fmt"
	"math/rand/v2"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	uv "github.com/charmbracelet/ultraviolet"
)

// A parameter is a number of up to two billion, and four sequences looped
// that many times: a tab forward or backward that had reached the last tab
// stop went on, an erase of characters filled past the edge, and a repeat of
// the last character printed it two billion times. One sequence of eight
// bytes kept the process busy for minutes, and the pane's lock with it. Each
// is now bounded, and means what it meant.
func TestSequencesWithHugeCountsReturn(t *testing.T) {
	const huge = "2147483646"
	for _, tc := range []struct {
		name  string
		seq   string // %s is the count
		same  string // the count that gives the same result
		setup string
	}{
		{"CHT", "\x1b[%sI", "500", "abc\x1b[3;5H"},
		{"CHT with tab stops cleared", "\x1b[%sI", "500", "\x1b[3g\x1b[3;5H\x1bH\x1b[3;40H\x1bH\x1b[3;5H"},
		{"CHT at the last column", "\x1b[%sI", "500", "\x1b[3;80H"},
		{"CBT", "\x1b[%sZ", "500", "abc\x1b[3;70H"},
		{"CBT at the first column", "\x1b[%sZ", "500", "\x1b[3;1H"},
		{"CBT with the left margin", "\x1b[%sZ", "500", "\x1b[?69h\x1b[10;50s\x1b[?6h\x1b[3;30H"},
		{"ECH", "\x1b[%sX", "500", "abcdefgh\x1b[3;1Hwxyz\x1b[3;3H"},
		{"ECH at the last column", "\x1b[%sX", "500", "\x1b[3;80Hz\x1b[3;80H"},
		{"ECH over a wide character", "\x1b[%sX", "500", "世界\x1b[3;1H世界\x1b[3;2H"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			run := func(count string) State {
				e := NewEmulator(80, 24)
				e.Write([]byte(tc.setup))
				done := make(chan struct{})
				go func() {
					defer close(done)
					e.Write([]byte(fmt.Sprintf(tc.seq, count)))
				}()
				select {
				case <-done:
				case <-time.After(20 * time.Second):
					t.Fatalf("count %s: the sequence did not return", count)
				}
				return e.State()
			}
			if d := stateDiff(run(huge), run(tc.same)); d != "" {
				t.Errorf("a count of %s and of %s differ: %s", huge, tc.same, d)
			}
		})
	}
}

// repeatTyped is the reference of a repeat: the character typed again, count
// times, in one write.
func repeatTyped(c byte, count int) []byte {
	return []byte(strings.Repeat(string(c), count))
}

// The states a repeat is tried in (see TestRepeatEqualsTyping and
// TestRepeatWithAScrollbackLeavesTheSameScreen): what is written before the
// character, what after it, and the characters.
var repeatPrefixes = []string{"", "", "", "\x1b[?7l", "\x1b[41m", "\x1b[?69h\x1b[2;4s", "\x1b[2;4r", "\x1b[2;4r\x1b[3;1H", "\x1b(0", "\x1b]8;;http://a.example/1\x1b\\",
	"\x1b[1;1H", "\x1b[99;99H", "\x1b[3;3H\x1b[?6h\x1b[2;3r", "\x1b)0\x0e", "\x1b[?1049h", "\x1b[7;31m\x1b[1;1H"}
var repeatAfters = []string{"", "", "", "", "\x1bN", "\x1bO", "\x1b7\x1b[H\x1b8", "\x1b[5C", "\x1b[3;2H"}

const repeatChars = "abcq_ xlk~"

// A repeat is the character typed again: for every count, on small screens
// in every state the property streams reach (any pen, margins, modes, charsets
// and shifts, a scroll region, links, wide characters before it), the state
// after a repeat is the state after the character typed that many times, and
// the same again after the next bytes. A repeat of more than two lines is not
// printed one character at a time where it can be done a line at a time (see
// repeatInBulk), which gives the same state; where it cannot (the pen is under
// a link, the region is not as wide as the screen, the cursor is outside it)
// it is cut to two lines and two characters, counted, and the state is the one
// of that many characters typed. The screens keep scrollbacks of 0, 1, 3, 40
// and the default size, both the same, and the rows they hold are the same too:
// a repeat leaves in the scrollback the rows that the typing leaves.
func TestRepeatEqualsTyping(t *testing.T) {
	var cases, bulk, cutCases, bulkKept, bulkFull int
	var cuts uint64
	seeds := uint64(150)
	if raceEnabled {
		seeds = 30 // the race detector is slow
	}
	for seed := uint64(1); seed <= seeds; seed++ {
		rng := rand.New(rand.NewPCG(seed, 11))
		w, h, ops := stateStream(rng, 10+rng.IntN(40))
		prefix, after := repeatPrefixes[rng.IntN(len(repeatPrefixes))], repeatAfters[rng.IntN(len(repeatAfters))]
		c := repeatChars[rng.IntN(len(repeatChars))]
		cells := w * h
		limit := 2*w + 2
		counts := []int{1, 2, 3, w, w + 1, limit, limit + 1, limit + 2, 3 * w, 5*w + 1, cells, cells + w, cells + w + 1,
			2*cells + 3, 3*cells + 2*w + 1, 1 + rng.IntN(8*cells), 1 + rng.IntN(8*cells)}
		size := []int{0, 1, 3, 40, DefaultScrollbackSize}[seed%5]
		build := func() *Emulator {
			e := NewEmulator(w, h)
			e.SetScrollbackSize(size)
			for _, op := range ops {
				applyStateOp(e, op)
			}
			e.Write([]byte(prefix))
			e.Write([]byte{c})
			e.Write([]byte(after))
			return e
		}
		for _, count := range counts {
			a, b := build(), build()
			typed := count
			isBulk := false
			if limit := 2*a.Width() + 2; count > limit && !a.repeatBulkable() {
				typed = limit
				cutCases++
			} else if count > limit {
				bulk++
				isBulk = true
			}
			before := a.Counters().RepeatsCut
			a.Write([]byte(fmt.Sprintf("\x1b[%db", count)))
			b.Write(repeatTyped(c, typed))
			cases++
			if d := stateDiff(a.State(), b.State()); d != "" {
				t.Fatalf("seed %d (%dx%d, prefix %q, after %q, %q): a repeat of %d differs from typing %d: %s", seed, w, h, prefix, after, c, count, typed, d)
			}
			if d := keptRowsDiff(a.Scrollback().Lines(), b.Scrollback().Lines()); d != "" {
				t.Fatalf("seed %d (%dx%d, scrollback %d, prefix %q, after %q, %q): a repeat of %d keeps other rows than typing %d: %s", seed, w, h, size, prefix, after, c, count, typed, d)
			}
			if isBulk && size > 0 && !a.IsAltScreen() {
				bulkKept++
				if a.ScrollbackLen() == size {
					bulkFull++
				}
			}
			cuts += a.Counters().RepeatsCut - before
			// What comes next goes the same way.
			a.Write([]byte("zz\x1b[2b\n"))
			b.Write([]byte("zz\x1b[2b\n"))
			if d := stateDiff(a.State(), b.State()); d != "" {
				t.Fatalf("seed %d (%dx%d, prefix %q, after %q, %q): after a repeat of %d and more output: %s", seed, w, h, prefix, after, c, count, d)
			}
			if d := keptRowsDiff(a.Scrollback().Lines(), b.Scrollback().Lines()); d != "" {
				t.Fatalf("seed %d (%dx%d, scrollback %d, prefix %q, after %q, %q): after a repeat of %d and more output the rows differ: %s", seed, w, h, size, prefix, after, c, count, d)
			}
		}
	}
	t.Logf("%d repeats compared with typing: %d done a line at a time (%d of them on the main screen with a scrollback, %d leaving it full), %d cut to two lines, %d counted as cut", cases, bulk, bulkKept, bulkFull, cutCases, cuts)
	if want := int(seeds) * 3 / 2; bulk < want || cutCases < want/5 {
		t.Errorf("the streams reach too few states: %d bulk, %d cut", bulk, cutCases)
	}
	if bulkKept < bulk/4 || bulkFull < bulkKept/10 {
		t.Errorf("the streams reach too few repeats that keep rows: %d of %d bulk ones with a scrollback, %d leaving it full", bulkKept, bulk, bulkFull)
	}
}

// The repeat of a count over two lines is counted as cut, however it is done;
// a count of up to two lines and two characters is not.
func TestRepeatCutCounter(t *testing.T) {
	const cols, rows = 30, 5
	limit := 2*cols + 2
	for _, tc := range []struct {
		count int
		cut   uint64
	}{{1, 0}, {cols, 0}, {limit, 0}, {limit + 1, 1}, {cols * rows, 1}, {1_000_000, 1}, {2147483646, 1}} {
		e := NewEmulator(cols, rows)
		e.Write([]byte(fmt.Sprintf("x\x1b[%db", tc.count)))
		if got := e.Counters().RepeatsCut; got != tc.cut {
			t.Errorf("a repeat of %d: RepeatsCut = %d, want %d", tc.count, got, tc.cut)
		}
	}

	// A big repeat leaves every line of the screen but the last full of the
	// character, as the printing of two billion of them does, and the last
	// holds the rest: the characters from the third cell of the second line
	// on are 2147483647 (the typed one and the repeat), which is 71582788
	// lines of 30 and 7 over, and the first line has 2 cells before them, so
	// the last line holds 9.
	e := NewEmulator(cols, rows)
	e.SetScrollbackSize(0)
	e.Write([]byte("abc\x1b[2;3Hx\x1b[2147483646b"))
	for y := 0; y < rows; y++ {
		for x := 0; x < cols; x++ {
			want := "x"
			if y == rows-1 && x >= 9 {
				want = " "
			}
			if c := e.CellAt(x, y); c.Content != want {
				t.Fatalf("cell %d,%d is %q, want %q", x, y, c.Content, want)
			}
		}
	}
	if pos := e.CursorPosition(); pos.X != 9 || pos.Y != rows-1 {
		t.Errorf("the cursor is at %v", pos)
	}

	// Below the cap a repeat is what it was.
	e = NewEmulator(10, 2)
	e.Write([]byte("ab\x1b[3b"))
	if got := termText(e)[0]; got != "abbbb     " {
		t.Errorf("a repeat of 3 gave %q", got)
	}
	if e.Counters().RepeatsCut != 0 {
		t.Errorf("counters %+v", e.Counters())
	}
}

// The longest repeat on the largest screen (500 by 200) does not keep the
// emulator, and the pane's lock with it, for more than about twenty times what
// the same number of bytes of line feeds take (see timing_test.go), whatever
// state the cursor and the pen are in: at the top and at the bottom of a full
// screen, after a line feed, with autowrap off, in a scroll region, under a
// link (cut to two lines), with a margin (the same). The repeat of the first
// version was cut to the cells of the screen: one of them took 17 ms and 100
// of them with the cursor at the bottom 25 s, so 64 KiB of them would have
// taken half an hour. The lines a repeat fills are marked and not written
// (patch 14), so that the bulk costs the lines. The cases that are not the
// first send 8 KiB.
func TestRepeatsOnTheLargestScreenAreBounded(t *testing.T) {
	kib := lineFeedKiB(t)
	const rep = "\x1b[2147483646b"
	for _, tc := range []struct {
		name   string
		setup  string
		unit   string
		budget int
		race   bool // also under the race detector
	}{
		{"at the bottom", "x", rep, 64 << 10, true},
		{"at the top each time", "x", "\x1b[H" + rep, 8 << 10, true},
		{"after a line feed", "x", "\n" + rep, 8 << 10, false},
		{"autowrap off", "\x1b[?7lx", "\x1b[H" + rep, 8 << 10, false},
		{"a scroll region", "\x1b[50;150rx", "\x1b[50;1H" + rep, 8 << 10, false},
		{"a scroll region and the cursor below it", "\x1b[50;150rx\x1b[190;1H", rep, 8 << 10, false},
		{"under a link", "\x1b]8;;http://a.example/1\x1b\\x", "\x1b[H" + rep, 8 << 10, false},
		{"a margin", "\x1b[?69h\x1b[10;400sx", "\x1b[H" + rep, 8 << 10, false},
		{"each with a character of its own", "", "q\x1b[H" + rep, 8 << 10, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			budget := tc.budget
			if raceEnabled {
				// The race detector is slow: three of the states, each a
				// thirty-second of the bytes.
				if !tc.race {
					t.Skip("not under the race detector")
				}
				budget /= 32
			}
			e := NewEmulator(500, 200)
			e.SetScrollbackSize(0)
			e.Write([]byte(tc.setup))
			input := []byte(strings.Repeat(tc.unit, max(1, budget/len(tc.unit))))
			checkRelative(t, writeBounded(t, e, input), len(input), kib)
		})
	}
}

// A long repeat leaves the screen it leaves without a scrollback, whatever the
// size of the scrollback is and whatever the state: the cursor, the pending
// wrap, the cells, the touched lines and the counters are those of the same
// bytes written to an emulator that keeps no line. The counts are those that
// nothing can type (two billion), and those near the limit where the repeat
// is cut or done at a cost of its own. A state of the streams that cannot be
// done a line at a time (a pen under a link, a region narrower than the
// screen, a cursor outside it) is cut with and without a scrollback alike.
// The bounds are totals over the seeds: a seed makes one repeat, and most of
// the states the streams reach cut it. The rate of repeats done a line at a
// time is an estimate from TestRepeatEqualsTyping, not a measure of this test.
func TestRepeatWithAScrollbackLeavesTheSameScreen(t *testing.T) {
	seeds := uint64(200)
	if raceEnabled {
		seeds = 40 // the race detector is slow
	}
	var bulk, cut int
	for seed := uint64(1); seed <= seeds; seed++ {
		rng := rand.New(rand.NewPCG(seed, 47))
		w, h, ops := stateStream(rng, 60)
		size := []int{1, 3, 40, 2001}[seed%4]
		a, b := NewEmulator(w, h), NewEmulator(w, h)
		a.SetScrollbackSize(size)
		b.SetScrollbackSize(0)
		check := func(what string) {
			t.Helper()
			where := fmt.Sprintf("seed %d (%dx%d, scrollback %d), %s", seed, a.Width(), a.Height(), size, what)
			if d := stateDiff(a.State(), b.State()); d != "" {
				t.Fatalf("%s: %s", where, d)
			}
			for j := range a.scrs {
				if ta, tb := touchedOf(&a.scrs[j]), touchedOf(&b.scrs[j]); !reflect.DeepEqual(ta, tb) {
					t.Fatalf("%s: the touched lines of screen %d differ: %v and %v", where, j, ta, tb)
				}
				a.scrs[j].ClearTouched()
				b.scrs[j].ClearTouched()
			}
			if ca, cb := a.Counters(), b.Counters(); ca != cb {
				t.Fatalf("%s: the counters differ: %+v and %+v", where, ca, cb)
			}
			if d := checkMarks(a); d != "" {
				t.Fatalf("%s: %s", where, d)
			}
		}

		quarter := len(ops) / 4
		for i, op := range ops {
			applyStateOp(a, op)
			applyStateOp(b, op)
			if i != quarter {
				continue
			}
			prefix, after := repeatPrefixes[rng.IntN(len(repeatPrefixes))], repeatAfters[rng.IntN(len(repeatAfters))]
			c := repeatChars[rng.IntN(len(repeatChars))]
			cells, limit := a.Width()*a.Height(), 2*a.Width()+2
			count := []int{limit + 1, cells + 1, 1 + rng.IntN(8*cells), 999999, 2147483645, 2147483646}[rng.IntN(6)]
			// CAN ends any sequence that the stream left open.
			seq := fmt.Sprintf("\x18%s%c%s", prefix, c, after)
			a.Write([]byte(seq))
			b.Write([]byte(seq))
			if count > limit {
				if !a.repeatBulkable() {
					cut++
				} else if !a.IsAltScreen() {
					bulk++
				}
			}
			seq = fmt.Sprintf("\x1b[%db", count)
			a.Write([]byte(seq))
			b.Write([]byte(seq))
			check(fmt.Sprintf("a repeat of %d of %q after %q and %q", count, c, prefix, after))
		}
		a.Write([]byte("zz\x1b[2b"))
		b.Write([]byte("zz\x1b[2b"))
		a.Write([]byte("\n"))
		b.Write([]byte("\n"))
		check("the end")
	}
	t.Logf("%d seeds: %d repeats done a line at a time on the main screen with a scrollback, %d cut", seeds, bulk, cut)
	if want := int(seeds) / 10; bulk < want || cut < want {
		t.Errorf("the streams reach too few states: %d bulk repeats and %d cut ones, want at least %d of each", bulk, cut, want)
	}
}

// keptRowTexts returns what the rows of the scrollback say: the contents of the
// cells of each, so that a row with no cells is "" and a row of blanks is not.
func keptRowTexts(e *Emulator) []string {
	var out []string
	for _, row := range e.Scrollback().Lines() {
		var sb strings.Builder
		for x := range row {
			sb.WriteString(row[x].Content)
		}
		out = append(out, sb.String())
	}
	return out
}

// A long repeat keeps in the scrollback the rows that typing the character
// leaves in it, the newest of them as many as the scrollback holds, and none
// when it keeps nothing. Four columns by three rows, with the rows worked out
// by hand: "x and CSI n b" draws n+1 of x, the typed one and the n of the
// repeat, so that n = 1+3*4 is 14 of x after "cc", which fill the line (two),
// and then three lines of four, each of which scrolls the line that was there
// off.
func TestLongRepeatKeepsTheNewestRows(t *testing.T) {
	const text = "1111aaaabbbbcc" // scrolls 1111 off
	const rep = "\x1b[%db"
	const huge = 2147483646
	for _, tc := range []struct {
		name string
		size int
		seq  string // what is written before the repeat
		n    int
		want []string
	}{
		{"three lines", 10, text + "x", 1 + 3*4, []string{"1111", "aaaa", "bbbb", "ccxx"}},
		{"five lines", 10, text + "x", 1 + 5*4, []string{"1111", "aaaa", "bbbb", "ccxx", "xxxx", "xxxx"}},
		{"five lines and one more", 10, text + "x", 2 + 5*4, []string{"1111", "aaaa", "bbbb", "ccxx", "xxxx", "xxxx", "xxxx"}},
		{"the newest four", 4, text + "x", 1 + 5*4, []string{"bbbb", "ccxx", "xxxx", "xxxx"}},
		{"the newest two", 2, text + "x", 1 + 5*4, []string{"xxxx", "xxxx"}},
		{"a count of two billion", 50, text + "x", huge, slices.Repeat([]string{"xxxx"}, 50)},
		{"a scrollback that keeps nothing", 0, text + "x", 1 + 5*4, nil},
		{"a blank", 10, text + " ", 1 + 5*4, []string{"1111", "aaaa", "bbbb", "cc", "", ""}},
		{"from the top", 10, text + "\x1b[Hx", 3 + 4*4, []string{"1111", "xxxx", "xxxx"}},
		{"in a scroll region", 10, "aaaabbbbcccc\x1b[2;3r\x1b[3;1Hx", 3 + 4*4, []string{"bbbb", "xxxx", "xxxx", "xxxx"}},
		{"under a link, cut to two lines and two characters", 10, text + "\x1b]8;;http://a.example/1\x1b\\x", 1 + 50*4, []string{"1111", "aaaa", "bbbb", "ccxx"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := NewEmulator(4, 3)
			e.SetScrollbackSize(tc.size)
			e.Write([]byte(tc.seq + fmt.Sprintf(rep, tc.n)))
			if got := keptRowTexts(e); !slices.Equal(got, tc.want) {
				t.Errorf("the rows are %q, want %q", got, tc.want)
			}
			if tc.name == "a blank" {
				// The blank rows have no cells and are not nil.
				rows := e.Scrollback().Lines()
				for y := 4; y < len(rows); y++ {
					if rows[y] == nil || len(rows[y]) != 0 {
						t.Errorf("row %d has %d cells (nil: %v), want an empty row that is not nil", y, len(rows[y]), rows[y] == nil)
					}
				}
			}
		})
	}
}

// A long repeat writes no line that it fills, and the lines of the region that
// it saves are saved from their marks, not from their cells: a line that is
// stale is written at the end of a Write (see blank.go), and these calls do
// not go through one. Without it every repeat of the largest screen writes
// the 40 lines of its region, which costs a millisecond.
func TestLongRepeatWritesNoMarkedLine(t *testing.T) {
	const w, h = 20, 40
	e := NewEmulator(w, h)
	e.SetScrollbackSize(1000)
	e.Write([]byte("\x1b[40;1Hx"))
	for _, r := range "xyz" {
		e.lastChar = r
		e.repeatPreviousCharacter(w*50 + 10)
	}
	written := 0
	for _, line := range e.scr.buf.Lines {
		if slices.ContainsFunc(line, func(c uv.Cell) bool { return c != uv.EmptyCell }) {
			written++
		}
	}
	if written > 6 {
		t.Errorf("%d lines were written, want at most 6 (two for each repeat)", written)
	}
	for _, r := range "xy" {
		n := 0
		for _, row := range e.Scrollback().Lines() {
			if keptRowIsAll(row, func(c *uv.Cell) bool { return c.Content == string(r) }) {
				n++
			}
		}
		if n < h {
			t.Errorf("%d rows full of %c were kept, want at least %d", n, r, h)
		}
	}
}

// The work of a long repeat on the largest screen is the screen and the size
// of the scrollback, whatever the count is: with a scrollback of 2001 lines
// the repeat makes at most 40 allocations more than without one, where a
// repeat that made a row of its own for each line, or pushed each line one by
// one, or was cut to two lines (which does not keep the rows) would make more.
// It is counted by allocations and not by time.
func TestLongRepeatWorkIsBounded(t *testing.T) {
	const w, h, size = 500, 200, 2001
	for _, tc := range []struct {
		name, setup, unit string
	}{
		{"the longest count", "x", "\x1b[2147483646b"},
		{"most rows are new", "x", "\x1b[1099500b"},
		{"two characters", "", "x\x1b[99999by\x1b[99999b"},
		{"two pens", "", "\x1b[41mx\x1b[2147483646b\x1b[42mx\x1b[2147483646b"},
		{"then an erase", "x", "\x1b[999999b\x1b[2J"},
		{"a region of two lines", "\x1b[199;200r\x1b[200;1Hx", "\x1b[2147483646b"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var allocs [2]float64
			for i, kept := range []int{0, size} {
				e := NewEmulator(w, h)
				e.SetScrollbackSize(kept)
				e.Write([]byte(tc.setup))
				for range 8 {
					e.Write([]byte(tc.unit))
				}
				if n := e.ScrollbackLen(); n != kept {
					t.Fatalf("a scrollback of %d holds %d rows", kept, n)
				}
				allocs[i] = testing.AllocsPerRun(10, func() { e.Write([]byte(tc.unit)) })
			}
			t.Logf("%v allocations without a scrollback, %v with one of %d", allocs[0], allocs[1], size)
			if allocs[1] > allocs[0]+40 {
				t.Errorf("%v allocations with a scrollback and %v without, want at most 40 more", allocs[1], allocs[0])
			}
		})
	}

	// The rows of the longest repeat are one row of cells, shared.
	e := NewEmulator(w, h)
	e.SetScrollbackSize(size)
	e.Write([]byte("x\x1b[2147483646b"))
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
}

// An erase of the display that has text to save saves each line once, and an
// erase of a display that is blank saves nothing and writes nothing: a frame
// of 64 KiB of CSI 2 J is 16,384 erases of the largest screen, and none of
// them may read or write a line that is blank already. A frame that is a full
// screen of text and an erase, in turn, costs the lines of text and not the
// cells. It is counted by allocations, rows and cells, and not by time.
func TestEraseOfTextSavesEachLineOnce(t *testing.T) {
	const w, h = 500, 200
	e := NewEmulator(w, h)
	e.SetScrollbackSize(1 << 20) // nothing is dropped, so the length counts
	e.Write([]byte(strings.Repeat("x", w*h) + "\x1b[2J"))
	if n := e.ScrollbackLen(); n != h {
		t.Fatalf("%d rows were kept by the first erase, want %d", n, h)
	}
	for y := range h {
		if !e.scr.markedWhole(y) {
			t.Fatalf("line %d is not marked whole after the erase", y)
		}
		e.scr.buf.Lines[y][w-1].Content = "Z" // behind the marks' back
	}
	frame := []byte(strings.Repeat("\x1b[2J", 64<<10/4))
	if n := testing.AllocsPerRun(1, func() { e.Write(frame) }); n > 10 {
		t.Errorf("a frame of %d erases of a blank screen makes %v allocations, want at most 10", len(frame)/4, n)
	}
	for y, line := range e.scr.buf.Lines {
		if line[w-1].Content != "Z" {
			t.Fatalf("line %d was written by an erase of a blank screen", y)
		}
	}
	if n := e.ScrollbackLen(); n != h {
		t.Errorf("%d rows are kept after the erases of a blank screen, want %d", n, h)
	}

	// Text and an erase in turn, with the cursor sent home between them: an
	// erase leaves the cursor where it is, and the next text would scroll.
	const cols, rows = 80, 24
	unit := "\x1b[H" + strings.Repeat("x", cols*rows) + "\x1b[2J"
	frame = []byte(strings.Repeat(unit, 64<<10/len(unit)))
	lines := len(frame) / len(unit) * rows
	var allocs [2]float64
	for i, kept := range []int{0, 1 << 20} {
		e := NewEmulator(cols, rows)
		e.SetScrollbackSize(kept)
		allocs[i] = testing.AllocsPerRun(1, func() { e.Write(frame) })
		// The run wrote the frame twice, and each screen of text left its rows
		// in the scrollback that keeps them, and none in the other.
		want := 0
		if kept > 0 {
			want = 2 * lines
		}
		if n := e.ScrollbackLen(); n != want {
			t.Errorf("a scrollback of %d holds %d rows after %d screens of text, want %d (%d for each)", kept, n, 2*len(frame)/len(unit), want, rows)
		}
	}
	t.Logf("%v allocations for %d lines of text without a scrollback, %v with one", allocs[0], lines, allocs[1])
	if allocs[1] > allocs[0]+float64(lines)+40 {
		t.Errorf("%v allocations with a scrollback and %v without, want at most one for each of the %d lines of text and 40 more", allocs[1], allocs[0], lines)
	}
}
