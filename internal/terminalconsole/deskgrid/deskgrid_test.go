package deskgrid

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
	"testing"

	"github.com/charmbracelet/x/vt"
)

// rawCell builds one cell's bytes without the checks of EncodeGrid.
func rawCell(r, fg, bg uint32, attrs byte) []byte {
	b := binary.BigEndian.AppendUint32(nil, r)
	b = binary.BigEndian.AppendUint32(b, fg)
	b = binary.BigEndian.AppendUint32(b, bg)
	return append(b, attrs)
}

// rawFrame wraps a body in the frame header.
func rawFrame(body []byte) []byte {
	return append(binary.BigEndian.AppendUint32(nil, uint32(len(body))), body...)
}

// rawGrid is a one-row grid body of the given cells.
func rawGrid(cells ...[]byte) []byte {
	b := binary.BigEndian.AppendUint16(nil, 1)
	b = binary.BigEndian.AppendUint16(b, uint16(len(cells)))
	for _, c := range cells {
		b = append(b, c...)
	}
	return b
}

// vtScreen runs bytes through the emulator, which is a real terminal's reading
// of them, with autowrap off as the broker sets it.
func vtScreen(t *testing.T, cols, rows int, out ...[]byte) *vt.Emulator {
	t.Helper()
	e := vt.NewEmulator(cols, rows)
	t.Cleanup(func() { e.Close() })
	go io.Copy(io.Discard, e)
	if _, err := e.Write([]byte("\x1b[?7l")); err != nil {
		t.Fatal(err)
	}
	for _, o := range out {
		if _, err := e.Write(o); err != nil {
			t.Fatal(err)
		}
	}
	return e
}

func screenText(e *vt.Emulator, row, col, n int) string {
	var b strings.Builder
	for x := col; x < col+n; x++ {
		if c := e.CellAt(x, row); c != nil {
			if c.Content == "" {
				continue
			}
			b.WriteString(c.Content)
		}
	}
	return b.String()
}

func TestN4(t *testing.T) {
	t.Run("GridValidated", func(t *testing.T) {
		good := &Grid{Rows: [][]Cell{
			{{Rune: 'a', FG: Indexed(9), BG: RGB(1, 2, 3), Attrs: Bold | Underline}, {Rune: '漢'}},
			{},
			{{Rune: ' '}},
		}}
		var buf bytes.Buffer
		if err := EncodeGrid(&buf, good); err != nil {
			t.Fatal(err)
		}
		got, err := DecodeGrid(&buf)
		if err != nil {
			t.Fatal(err)
		}
		if fmt.Sprint(got.Rows) != fmt.Sprint(good.Rows) {
			t.Fatalf("round trip: %v, want %v", got.Rows, good.Rows)
		}
		if _, err := DecodeGrid(&buf); err != io.EOF {
			t.Fatalf("after the frame: %v, want io.EOF", err)
		}

		ok := rawCell('x', 0, 0, 0)
		refused := []struct {
			name string
			data []byte
		}{
			{"BEL", rawFrame(rawGrid(rawCell(7, 0, 0, 0)))},
			{"ESC", rawFrame(rawGrid(rawCell(0x1b, 0, 0, 0)))},
			{"NUL", rawFrame(rawGrid(rawCell(0, 0, 0, 0)))},
			{"DEL", rawFrame(rawGrid(rawCell(0x7f, 0, 0, 0)))},
			{"C1 CSI", rawFrame(rawGrid(rawCell(0x9b, 0, 0, 0)))},
			{"newline", rawFrame(rawGrid(rawCell('\n', 0, 0, 0)))},
			{"zero width joiner", rawFrame(rawGrid(rawCell(0x200d, 0, 0, 0)))},
			{"right-to-left override", rawFrame(rawGrid(rawCell(0x202e, 0, 0, 0)))},
			{"line separator", rawFrame(rawGrid(rawCell(0x2028, 0, 0, 0)))},
			{"tag character", rawFrame(rawGrid(rawCell(0xe0041, 0, 0, 0)))},
			{"private use", rawFrame(rawGrid(rawCell(0xe000, 0, 0, 0)))},
			{"surrogate", rawFrame(rawGrid(rawCell(0xd800, 0, 0, 0)))},
			{"past U+10FFFF", rawFrame(rawGrid(rawCell(0x110000, 0, 0, 0)))},
			{"colour kind 3", rawFrame(rawGrid(rawCell('x', 3<<24, 0, 0)))},
			{"indexed with extra bits", rawFrame(rawGrid(rawCell('x', 1<<24|0x100, 0, 0)))},
			{"default with bits", rawFrame(rawGrid(rawCell('x', 0, 5, 0)))},
			{"unknown attribute", rawFrame(rawGrid(rawCell('x', 0, 0, 0x80)))},
			{"too many rows", rawFrame(append(binary.BigEndian.AppendUint16(nil, MaxRows+1), 0, 0))},
			{"too many columns", rawFrame(append(binary.BigEndian.AppendUint16(binary.BigEndian.AppendUint16(nil, 1), MaxCols+1), make([]byte, 0)...))},
			{"row cut short", rawFrame(rawGrid(ok)[:len(rawGrid(ok))-1])},
			{"bytes after the last row", rawFrame(append(rawGrid(ok), 0))},
			{"fewer rows than counted", rawFrame(binary.BigEndian.AppendUint16(nil, 2))},
			{"body too short for a count", rawFrame([]byte{0})},
			{"body over the limit", binary.BigEndian.AppendUint32(nil, MaxGridBytes+1)},
		}
		for _, c := range refused {
			g, err := DecodeGrid(bytes.NewReader(c.data))
			if err == nil || g != nil {
				t.Errorf("%s: accepted (%v)", c.name, g)
			}
		}
		for _, name := range []string{"BEL", "C1 CSI", "unknown attribute", "too many rows", "colour kind 3"} {
			for _, c := range refused {
				if c.name == name && !errors.Is(func() error { _, err := DecodeGrid(bytes.NewReader(c.data)); return err }(), ErrGrid) {
					t.Errorf("%s: error does not match ErrGrid", name)
				}
			}
		}
		// An oversize length is refused from the header alone: nothing after
		// it is read.
		over := io.MultiReader(bytes.NewReader(binary.BigEndian.AppendUint32(nil, 1<<31)), failReader{})
		if _, err := DecodeGrid(over); !errors.Is(err, ErrGrid) {
			t.Errorf("oversize: %v", err)
		}
		// A frame cut inside its body is an unexpected end, not a clean one.
		whole := rawFrame(rawGrid(ok))
		if _, err := DecodeGrid(bytes.NewReader(whole[:len(whole)-3])); !errors.Is(err, io.ErrUnexpectedEOF) {
			t.Errorf("cut frame: %v", err)
		}
		// EncodeGrid refuses what DecodeGrid would, and writes nothing.
		for _, bad := range []*Grid{
			{Rows: [][]Cell{{{Rune: 0x1b}}}},
			{Rows: [][]Cell{{{Rune: 'x', Attrs: 0x80}}}},
			{Rows: [][]Cell{{{Rune: 'x', FG: 7 << 24}}}},
			{Rows: make([][]Cell, MaxRows+1)},
			{Rows: [][]Cell{make([]Cell, MaxCols+1)}},
		} {
			var out bytes.Buffer
			if err := EncodeGrid(&out, bad); err == nil || out.Len() != 0 {
				t.Errorf("encoded an invalid grid: %v, %d bytes", err, out.Len())
			}
		}
	})

	t.Run("BrokerComputesWidths", func(t *testing.T) {
		for r, want := range map[rune]int{'a': 1, ' ': 1, '漢': 2, 'ｱ': 1, '😀': 2, 0x301: 0, 0x1b: 0, 0x9b: 0, 0x200d: 0} {
			if got := RuneWidth(r); got != want {
				t.Errorf("RuneWidth(%q) = %d, want %d", r, got, want)
			}
		}
		if got := TextWidth("a漢b\x1b[0m"); got != 1+2+1+1+3 {
			// the ESC becomes one replacement, the rest is plain text
			t.Errorf("TextWidth = %d", got)
		}
		// The grid has no width member: two grids with the same runes lay out
		// the same whatever a renderer thought. A wide rune takes two cells of
		// the pane, so the next rune lands in the third.
		g := &Grid{Rows: [][]Cell{{{Rune: '漢'}, {Rune: 'b'}, {Rune: 0x301}, {Rune: 'c'}}}}
		e := vtScreen(t, 10, 2, Draw(nil, Rect{1, 1, 1, 6}, g))
		if got := screenText(e, 0, 0, 6); got != "漢bc  " {
			t.Errorf("row = %q", got)
		}
		if c := e.CellAt(2, 0); c == nil || c.Content != "b" {
			t.Errorf("cell 2 = %+v, want b", c)
		}
		// A wide rune with one cell left becomes a space, so nothing crosses
		// the pane's edge.
		e = vtScreen(t, 10, 1, []byte("\x1b[1;1H##########"), Draw(nil, Rect{1, 1, 1, 3}, &Grid{Rows: [][]Cell{{{Rune: 'a'}, {Rune: 'b'}, {Rune: '漢'}}}}))
		if got := screenText(e, 0, 0, 10); got != "ab #######" {
			t.Errorf("edge = %q", got)
		}
	})

	t.Run("GridBoundedToPane", func(t *testing.T) {
		const cols, rows = 20, 8
		pane := Rect{Row: 3, Col: 5, Rows: 2, Cols: 6}
		huge := &Grid{}
		for range MaxRows {
			row := make([]Cell, MaxCols)
			for i := range row {
				row[i] = Cell{Rune: 'X', FG: RGB(9, 9, 9)}
			}
			huge.Rows = append(huge.Rows, row)
		}
		var fill []byte
		for y := 1; y <= rows; y++ {
			fill = MoveTo(fill, y, 1)
			fill = append(fill, strings.Repeat("#", cols)...)
		}
		out := Draw(nil, pane, huge)
		e := vtScreen(t, cols, rows, fill, out)
		for y := range rows {
			for x := range cols {
				in := y >= pane.Row-1 && y < pane.Row-1+pane.Rows && x >= pane.Col-1 && x < pane.Col-1+pane.Cols
				want := "#"
				if in {
					want = "X"
				}
				if c := e.CellAt(x, y); c == nil || c.Content != want {
					t.Fatalf("cell (%d,%d) = %+v, want %q", x, y, c, want)
				}
			}
		}
		// The bytes themselves stay small: the pane's cells, not the grid's.
		if len(out) > 2*pane.Rows*(pane.Cols+64) {
			t.Errorf("%d bytes for a %dx%d pane", len(out), pane.Rows, pane.Cols)
		}
		// A short grid blanks the rest of the pane, which clears stale text.
		e = vtScreen(t, cols, rows, fill, Draw(nil, pane, &Grid{Rows: [][]Cell{{{Rune: 'a'}}}}))
		if got := screenText(e, 2, 4, 6); got != "a     " || screenText(e, 3, 4, 6) != "      " {
			t.Errorf("short grid left %q / %q", got, screenText(e, 3, 4, 6))
		}
		if got := Draw([]byte("keep"), Rect{}, huge); string(got) != "keep" {
			t.Errorf("an invalid pane drew %q", got)
		}
	})

	t.Run("HostileGridDrawsNoEscape", func(t *testing.T) {
		// A grid nobody checked: hostile runes, colours and attributes. Draw
		// writes only its own sequences and printable runes.
		var cells []Cell
		for _, r := range []rune{0x1b, 0x07, 0x9b, 0x9d, 0x90, 0x7f, '\n', 0x200d, 0x202e, 0, -1, 0x110000, 'o', 'k'} {
			cells = append(cells, Cell{Rune: r, FG: 0xff000000, BG: 3<<24 | 0xffff, Attrs: 0xff})
		}
		out := Draw(nil, Rect{2, 3, 2, 40}, &Grid{Rows: [][]Cell{cells}})
		own := regexp.MustCompile(`\x1b\[[0-9;]*[Hm]`)
		rest := own.ReplaceAll(out, nil)
		for _, r := range string(rest) {
			if r < 0x20 || r == 0x7f || (r >= 0x80 && r < 0xa0) || r == 0x200d || r == 0x202e {
				t.Fatalf("output holds %#x: %q", r, out)
			}
		}
		if !strings.Contains(string(rest), "ok") {
			t.Errorf("the plain text was lost: %q", rest)
		}
	})

	t.Run("DaemonTextFiltered", func(t *testing.T) {
		hostile := "a\x1b]52;c;AAAA\x07b\x1b[2Jc\x9b31m‮dcba‍\n\t\x00\x7fz\xff\xfe ok nbsp 漢"
		got := FilterText(hostile)
		for _, r := range got {
			if !Printable(r) {
				t.Fatalf("filtered text holds %#x: %q", r, got)
			}
		}
		for _, want := range []string{"a", "b", "c", "dcba", "z", " ok", "nbsp 漢"} {
			if !strings.Contains(got, want) {
				t.Errorf("%q lost %q", got, want)
			}
		}
		if strings.ContainsAny(got, "\x1b\x07\n\t\x00\x7f") || strings.Contains(got, "\xff") {
			t.Errorf("control bytes survived: %q", got)
		}
		// Each bad byte or rune is one replacement, so lengths stay in step.
		if got := FilterText("\xff\xfe\x1b"); got != "���" {
			t.Errorf("replacements = %q", got)
		}
		if got := FilterText("plain 漢字 text"); got != "plain 漢字 text" {
			t.Errorf("plain text changed: %q", got)
		}
		// What is drawn from daemon text holds no control character either.
		out := Text(nil, 5, 2, 12, hostile)
		rest := regexp.MustCompile(`\x1b\[[0-9;]*[Hm]`).ReplaceAll(out, nil)
		if bytes.ContainsAny(rest, "\x1b\x07\n\t\x00\x7f") {
			t.Errorf("drawn text holds a control byte: %q", out)
		}
		e := vtScreen(t, 20, 6, out)
		if got := strings.TrimSpace(screenText(e, 4, 13, 7)); got != "" {
			t.Errorf("text spilled past its 12 cells: %q", got)
		}
	})

	t.Run("Frames", func(t *testing.T) {
		var buf bytes.Buffer
		resize, _ := ResizePayload(24, 80)
		for _, f := range []Frame{{KindBytes, []byte("hi\x1b[0m")}, {KindResize, resize}, {KindReset, nil}, {KindBytes, bytes.Repeat([]byte{'x'}, MaxPayload)}} {
			if err := WriteFrame(&buf, f.Kind, f.Payload); err != nil {
				t.Fatal(err)
			}
		}
		for _, want := range []Kind{KindBytes, KindResize, KindReset, KindBytes} {
			f, err := ReadFrame(&buf)
			if err != nil || f.Kind != want {
				t.Fatalf("frame %d: %+v %v", want, f, err)
			}
		}
		if _, err := ReadFrame(&buf); err != io.EOF {
			t.Fatalf("after the last frame: %v", err)
		}
		// Refused when written: nothing goes out.
		for _, c := range []Frame{{KindBytes, nil}, {KindBytes, make([]byte, MaxPayload+1)}, {KindResize, []byte{0, 0, 0, 0}}, {KindResize, []byte{1}}, {KindReset, []byte{1}}, {9, []byte{1}}} {
			var out bytes.Buffer
			if err := WriteFrame(&out, c.Kind, c.Payload); !errors.Is(err, ErrFrame) || out.Len() != 0 {
				t.Errorf("wrote %d/%d: %v", c.Kind, len(c.Payload), err)
			}
		}
		// Refused when read.
		for name, raw := range map[string][]byte{
			"length over the limit": append(binary.BigEndian.AppendUint32(nil, MaxPayload+1), byte(KindBytes)),
			"unknown kind":          {0, 0, 0, 1, 7, 'x'},
			"empty bytes":           {0, 0, 0, 0, byte(KindBytes)},
			"reset with payload":    {0, 0, 0, 1, byte(KindReset), 'x'},
			"resize of zero":        {0, 0, 0, 4, byte(KindResize), 0, 0, 0, 1},
			"resize over the cap":   {0, 0, 0, 4, byte(KindResize), 0xff, 0xff, 0, 1},
		} {
			if _, err := ReadFrame(io.MultiReader(bytes.NewReader(raw), failReader{})); !errors.Is(err, ErrFrame) {
				t.Errorf("%s: %v", name, err)
			}
		}
		if _, err := ReadFrame(bytes.NewReader([]byte{0, 0, 0, 5, 1, 'a'})); !errors.Is(err, io.ErrUnexpectedEOF) {
			t.Errorf("cut frame: %v", err)
		}
		if _, err := ReadFrame(bytes.NewReader([]byte{0, 0})); !errors.Is(err, io.ErrUnexpectedEOF) {
			t.Errorf("cut header: %v", err)
		}
	})
}

// failReader fails the test run if it is read: it follows a header that must
// be refused before the body is read.
type failReader struct{}

func (failReader) Read([]byte) (int, error) { panic("read past a refused header") }
