package snapshotcodec_test

import (
	"errors"
	"fmt"
	"regexp"
	"runtime"
	"strconv"
	"testing"

	"ataniq/internal/terminalconsole/sessionpane"
	"ataniq/internal/terminalconsole/sessionpane/snapshotcodec"
)

// The tests live in an external package so that they can make real snapshots
// with the pane, which imports the codec; the codec itself imports nothing of
// this repository.

// richStream leaves a pane with something in every part of the state a
// snapshot carries: a title, a scroll region, styles of every colour kind,
// hyperlinks, character sets, tab stops, modes, session colours, wide and
// combining characters, the alternate screen and an open cluster.
const richStream = "\x1b]0;a title\x07\x1b[2;5r\x1b[?69h\x1b[3;9s\x1b[?69l\x1b[r" +
	"\x1b[1;4;38;2;5;6;7;48;5;99;58;2;1;2;3mstyled\x1b[0m " +
	"\x1b]8;id=x;http://a.example/one\x1b\\link one\x1b]8;;\x1b\\ \x1b]8;;http://a.example/two\x1b\\two" +
	"\x1b(0lqk\x1b(B\x0e\x0f\x1b)A\x1b[3;3H\x1b7\x1b[5;1H\x1bH\x1b[3g\x1b[1;20H\x1bH" +
	"\x1b[?1000h\x1b[?1006h\x1b[?2004h\x1b[?25l\x1b[4 q\x1b[?7l\x1b[?9999h" +
	"\x1b]10;#ff0000\x07\x1b]11;rgb:00/ff/00\x07\x1b[?1049h\x1b[1;31malt \u4e16\u754c" +
	"\x1b]8;;http://a.example/alt\x1b\\x\x1b7\x1b[?1049l\x1b[?1049h\x1b[3;1Hz\u0301"

// realSnapshot is what a pane of that size holds after the stream.
func realSnapshot(tb testing.TB, cols, rows int, stream string) []byte {
	tb.Helper()
	p := sessionpane.New(cols, rows, sessionpane.Options{})
	tb.Cleanup(p.Close)
	p.Write([]byte(stream))
	if !p.Quiescent() {
		tb.Fatal("the stream ends in a sequence")
	}
	b, err := p.AppendSnapshot(nil)
	if err != nil {
		tb.Fatal(err)
	}
	return b
}

// realSnapshots are the snapshots the tests and the fuzz target start from.
func realSnapshots(tb testing.TB) map[string][]byte {
	tb.Helper()
	return map[string][]byte{
		"rich":  realSnapshot(tb, 30, 8, richStream),
		"fresh": realSnapshot(tb, 8, 3, ""),
		"small": realSnapshot(tb, 2, 1, "\x1b[31mx"),
	}
}

// badSnapshot is the error text the decoder gives for a fault at a byte.
func badSnapshot(what string, at int) string {
	return fmt.Sprintf("%s: %s (at byte %d)", snapshotcodec.ErrBadSnapshot, what, at)
}

// refused checks that Decode refused b, as an invalid snapshot, with exactly
// the error text want, and returned no state.
func refused(t *testing.T, b []byte, want string) {
	t.Helper()
	st, title, err := snapshotcodec.Decode(b)
	if !errors.Is(err, snapshotcodec.ErrBadSnapshot) {
		t.Fatalf("error %v, want one that wraps ErrBadSnapshot", err)
	}
	if err.Error() != want {
		t.Fatalf("error %q, want %q", err, want)
	}
	if title != "" || st.Width != 0 || st.Height != 0 || st.Screens[0].Cells != nil || st.Screens[1].Cells != nil {
		t.Fatalf("a refused snapshot returned state: %dx%d, title %q", st.Width, st.Height, title)
	}
}

func TestDecodeRealSnapshots(t *testing.T) {
	st, title, err := snapshotcodec.Decode(realSnapshots(t)["rich"])
	if err != nil {
		t.Fatal(err)
	}
	if title != "a title" || st.Width != 30 || st.Height != 8 || !st.Alt {
		t.Errorf("decoded %dx%d, alt %v, title %q", st.Width, st.Height, st.Alt, title)
	}
	for i, sc := range st.Screens {
		if len(sc.Cells) != 30*8 {
			t.Errorf("screen %d has %d cells, want %d", i, len(sc.Cells), 30*8)
		}
	}
	if len(st.Modes) == 0 || len(st.TabStops) == 0 || st.Foreground == nil || st.Background == nil {
		t.Errorf("the rich snapshot lost modes, tab stops or colours: %d, %d, %v, %v", len(st.Modes), len(st.TabStops), st.Foreground, st.Background)
	}
	// The pane's error is the codec's.
	if !errors.Is(snapshotcodec.ErrBadSnapshot, sessionpane.ErrBadSnapshot) || !errors.Is(sessionpane.ErrBadSnapshot, snapshotcodec.ErrBadSnapshot) {
		t.Error("sessionpane.ErrBadSnapshot is not snapshotcodec.ErrBadSnapshot")
	}
}

var truncatedAt = regexp.MustCompile(`^` + regexp.QuoteMeta(snapshotcodec.ErrBadSnapshot.Error()) + `: truncated \(at byte (\d+)\)$`)

// A snapshot cut short at any byte is refused as truncated, at a byte no later
// than the cut: nothing cut short is read as a shorter snapshot.
func TestDecodeTruncated(t *testing.T) {
	for name, snap := range realSnapshots(t) {
		t.Run(name, func(t *testing.T) {
			if _, _, err := snapshotcodec.Decode(snap); err != nil {
				t.Fatalf("the whole snapshot: %v", err)
			}
			for n := range len(snap) {
				_, _, err := snapshotcodec.Decode(snap[:n])
				if !errors.Is(err, snapshotcodec.ErrBadSnapshot) {
					t.Fatalf("cut at %d of %d bytes: error %v, want ErrBadSnapshot", n, len(snap), err)
				}
				m := truncatedAt.FindStringSubmatch(err.Error())
				if m == nil {
					t.Fatalf("cut at %d of %d bytes: error %q, want a truncation", n, len(snap), err)
				}
				if at, _ := strconv.Atoi(m[1]); at > n {
					t.Fatalf("cut at %d bytes: the fault is at byte %d, past the end", n, at)
				}
			}
		})
	}
}

func TestDecodeTrailing(t *testing.T) {
	for name, snap := range realSnapshots(t) {
		t.Run(name, func(t *testing.T) {
			for _, extra := range [][]byte{{0}, {1}, {0xff}, {0, 0, 0, 0, 0}, snap} {
				b := append(append([]byte(nil), snap...), extra...)
				refused(t, b, badSnapshot(fmt.Sprintf("%d trailing bytes", len(extra)), len(snap)))
			}
		})
	}
}

// blank is a snapshot of an empty pane of that size, built by hand, with a
// style table of styles entries the caller says (the count is written as
// count). Entry i is the style with attribute bits i+1 and nothing else, so
// the entries are all different and none is empty (up to 255 of them).
func blank(cols, rows, count int, styles int) []byte {
	var b []byte
	uv := func(v int) {
		u := uint64(v)
		for u >= 0x80 {
			b = append(b, byte(u)|0x80)
			u >>= 7
		}
		b = append(b, byte(u))
	}
	b = append(b, snapshotcodec.Version)
	uv(cols)
	uv(rows)
	b = append(b, 0)                           // flags
	uv(0)                                      // GL
	uv(0)                                      // GR
	uv(0)                                      // single shift
	b = append(b, 0, 0, 0, 0)                  // character sets
	uv(0)                                      // last character
	b = append(b, 0, 0, 0)                     // no session colours
	uv(0)                                      // no modes
	b = append(b, make([]byte, (cols+7)/8)...) // no tab stops
	b = append(b, 0)                           // no open cluster
	uv(0)                                      // empty title
	uv(count)
	for i := range styles {
		b = append(b, byte(i+1), 0, 0, 0, 0)
	}
	for range 2 {
		for _, v := range []int{0, 0, cols, rows} {
			uv(v)
		}
		for range 2 { // the cursor and the saved cursor
			uv(0) // column
			uv(0) // row
			uv(0) // shape
			b = append(b, 0)
			uv(0) // pen
			uv(0) // link URL
			uv(0) // link parameters
		}
		uv(0) // no links
		uv(0) // link wait
		uv(cols * rows)
		uv(1)
		b = append(b, ' ')
		uv(1) // width
		uv(0) // style
		uv(0) // link
	}
	return b
}

// varintLen is the length of the varint of v.
func varintLen(v int) int {
	n := 1
	for ; v >= 0x80; v >>= 7 {
		n++
	}
	return n
}

// countEnd is the offset after the style count of a blank snapshot of that size
// and count, which is where the decoder is when it judges the count.
func countEnd(cols, rows, count int) int {
	// The version, the size, the flags, the three shifts, the four character
	// sets, the last character, the three session colours, the mode count, the
	// tab stops, the open cluster flag, the title length, then the count.
	return 1 + varintLen(cols) + varintLen(rows) + 1 + 3 + 4 + 1 + 3 + 1 + (cols+7)/8 + 1 + 1 + varintLen(count)
}

// The style table has at most one style for every cell of both screens and
// one for each of the four pens, which is all the encoder can name.
func TestDecodeStyleLimit(t *testing.T) {
	for _, g := range []struct{ cols, rows int }{{2, 1}, {3, 2}, {8, 3}, {20, 6}} {
		limit := 2*g.cols*g.rows + 4
		t.Run(fmt.Sprintf("%dx%d", g.cols, g.rows), func(t *testing.T) {
			st, _, err := snapshotcodec.Decode(blank(g.cols, g.rows, limit, limit))
			if err != nil {
				t.Fatalf("%d styles, the limit: %v", limit, err)
			}
			if st.Width != g.cols || st.Height != g.rows || len(st.Screens[0].Cells) != g.cols*g.rows {
				t.Errorf("decoded %dx%d with %d cells", st.Width, st.Height, len(st.Screens[0].Cells))
			}
			// The count is judged before the table is read: one over the limit
			// is refused as such, with the table present or not.
			want := badSnapshot(fmt.Sprintf("styles %d outside 0..%d", limit+1, limit), countEnd(g.cols, g.rows, limit+1))
			refused(t, blank(g.cols, g.rows, limit+1, limit+1), want)
			refused(t, blank(g.cols, g.rows, limit+1, 0), want)
		})
	}
	// The limit of the largest pane is no limit of a small one.
	count := 2*sessionpane.MaxCols*sessionpane.MaxRows + 4
	refused(t, blank(2, 1, count, 0), badSnapshot(fmt.Sprintf("styles %d outside 0..8", count), countEnd(2, 1, count)))
}

// A claimed style table that the input cannot hold is refused before anything
// of its size is allocated, whatever the geometry says it could be.
func TestDecodeRejectsBeforeAllocating(t *testing.T) {
	const maxStyles = 2*sessionpane.MaxCols*sessionpane.MaxRows + 4
	b := blank(sessionpane.MaxCols, sessionpane.MaxRows, maxStyles, 0)
	refused(t, b, badSnapshot("truncated", countEnd(sessionpane.MaxCols, sessionpane.MaxRows, maxStyles)))
	const runs = 50
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	for range runs {
		snapshotcodec.Decode(b)
	}
	runtime.ReadMemStats(&after)
	// A table of this many styles is several MiB; the refusal takes well under
	// a KiB, and the bound leaves room for the runtime's own allocation.
	if per := (after.TotalAlloc - before.TotalAlloc) / runs; per > 64<<10 {
		t.Errorf("a refused style table allocated %d bytes", per)
	}
}

// The varints are of their shortest form and fit 64 bits: a longer or a larger
// one is refused as such, a value that fits but is out of range is refused by
// its range, and one that stops short is truncated.
func TestDecodeVarint(t *testing.T) {
	snap := realSnapshots(t)["rich"]
	// The version is the first byte; the column count is the varint after it.
	// The row count follows its one byte.
	if snap[1] != 30 || snap[2] != 8 {
		t.Fatalf("the header is %v", snap[:3])
	}
	with := func(cols []byte) []byte {
		return append(append([]byte{snap[0]}, cols...), snap[2:]...)
	}
	ones := func(n int) []byte {
		b := make([]byte, n)
		for i := range b {
			b[i] = 0xff
		}
		return b
	}
	cases := []struct {
		name string
		cols []byte
		want string
	}{
		{"not shortest, two bytes", []byte{0x9e, 0x00}, badSnapshot("number not in its shortest form", 3)},
		{"not shortest, three bytes", []byte{0x9e, 0x80, 0x00}, badSnapshot("number not in its shortest form", 4)},
		{"not shortest, ten bytes", append(append([]byte{0x9e}, 0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x80), 0x00), badSnapshot("number not in its shortest form", 11)},
		{"zero is one byte", []byte{0x80, 0x00}, badSnapshot("number not in its shortest form", 3)},
		{"over 64 bits, last byte 2", append(ones(9), 0x02), badSnapshot("number over 64 bits", 11)},
		{"over 64 bits, last byte 0x7f", append(ones(9), 0x7f), badSnapshot("number over 64 bits", 11)},
		{"over-long, eleven bytes", append(ones(9), 0x81, 0x00), badSnapshot("number over 64 bits", 11)},
		{"over-long, every byte continues", ones(12), badSnapshot("number over 64 bits", 11)},
		{"2^64-1 is out of range", append(ones(9), 0x01), badSnapshot("columns 18446744073709551615 outside 2..500", 11)},
		{"2^63 is out of range", append(append([]byte(nil), 0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x80), 0x01), badSnapshot("columns 9223372036854775808 outside 2..500", 11)},
		{"501 is out of range", []byte{0xf5, 0x03}, badSnapshot("columns 501 outside 2..500", 3)},
		{"1 is out of range", []byte{0x01}, badSnapshot("columns 1 outside 2..500", 2)},
		{"ends in a continuation", []byte{0x9e}, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			b := with(c.cols)
			if c.want == "" {
				// Nothing follows the continuation byte.
				b = b[:2]
				c.want = badSnapshot("truncated", 2)
			}
			refused(t, b, c.want)
		})
	}
	// The same rule holds for a varint past the header.
	t.Run("title length", func(t *testing.T) {
		b := blank(2, 1, 0, 0)
		at := countEnd(2, 1, 0) - 2 // the title length, then the style count
		if b[at] != 0 {
			t.Fatalf("the title length is %d", b[at])
		}
		long := append(append(append([]byte(nil), b[:at]...), 0x80, 0x00), b[at+1:]...)
		refused(t, long, badSnapshot("number not in its shortest form", at+2))
	})
	// The ends of the range are accepted in their shortest form.
	for _, n := range []int{2, 127, 128, 500} {
		var cols []byte
		if n < 0x80 {
			cols = []byte{byte(n)}
		} else {
			cols = []byte{byte(n)&0x7f | 0x80, byte(n >> 7)}
		}
		b := append([]byte{snapshotcodec.Version}, cols...)
		if _, _, err := snapshotcodec.Decode(b); !truncatedAt.MatchString(err.Error()) {
			t.Errorf("%d columns: error %v, want the cut that follows the header", n, err)
		}
	}
}

func FuzzDecode(f *testing.F) {
	for _, snap := range realSnapshots(f) {
		f.Add(snap)
	}
	f.Add(blank(2, 1, 8, 8))
	f.Add(blank(2, 1, 9, 9))
	f.Add(blank(sessionpane.MaxCols, sessionpane.MaxRows, 2*sessionpane.MaxCols*sessionpane.MaxRows+4, 0))
	f.Add([]byte{})
	f.Add([]byte{snapshotcodec.Version})
	f.Fuzz(func(t *testing.T, data []byte) {
		st, title, err := snapshotcodec.Decode(data)
		if err != nil {
			if !errors.Is(err, snapshotcodec.ErrBadSnapshot) {
				t.Fatalf("error %v does not wrap ErrBadSnapshot", err)
			}
			if title != "" || st.Width != 0 || st.Screens[0].Cells != nil {
				t.Fatalf("a refused snapshot returned state: %dx%d, title %q", st.Width, st.Height, title)
			}
			return
		}
		if st.Width < snapshotcodec.MinCols || st.Width > snapshotcodec.MaxCols || st.Height < snapshotcodec.MinRows || st.Height > snapshotcodec.MaxRows {
			t.Fatalf("accepted a pane of %dx%d", st.Width, st.Height)
		}
		for i, sc := range st.Screens {
			if len(sc.Cells) != st.Width*st.Height {
				t.Fatalf("screen %d has %d cells for %dx%d", i, len(sc.Cells), st.Width, st.Height)
			}
		}
		if clean, cut := snapshotcodec.CleanTitle([]byte(title)); cut || clean != title {
			t.Fatalf("accepted the title %q, which is not clean", title)
		}
		// An accepted snapshot is read to its last byte and no further: a
		// shorter or a longer input is another input, and a refused one.
		if _, _, err := snapshotcodec.Decode(data[:len(data)-1]); !errors.Is(err, snapshotcodec.ErrBadSnapshot) {
			t.Fatalf("accepted the snapshot and its prefix: %v", err)
		}
		if _, _, err := snapshotcodec.Decode(append(append([]byte(nil), data...), 0)); !errors.Is(err, snapshotcodec.ErrBadSnapshot) {
			t.Fatalf("accepted the snapshot and a trailing byte: %v", err)
		}
	})
}
