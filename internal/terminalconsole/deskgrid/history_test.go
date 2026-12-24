package deskgrid

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// historyBytes is n bytes that differ from one chunk to the next.
func historyBytes(n int) []byte {
	b := make([]byte, n)
	for i := range b {
		b[i] = byte(i % 251)
	}
	return b
}

// historyFrames is the frames WriteHistory makes for data.
func historyFrames(t *testing.T, data []byte) []Frame {
	t.Helper()
	var b bytes.Buffer
	if err := WriteHistory(&b, data); err != nil {
		t.Fatal(err)
	}
	var fs []Frame
	for b.Len() > 0 {
		f, err := ReadFrame(&b)
		if err != nil {
			t.Fatal(err)
		}
		fs = append(fs, f)
	}
	return fs
}

func TestHistoryFrames(t *testing.T) {
	for _, n := range []int{1, chunkSize, chunkSize + 1, HistoryLimit} {
		src := historyBytes(n)
		var b bytes.Buffer
		if err := WriteHistory(&b, src); err != nil {
			t.Fatal(err)
		}
		chunks := (n + chunkSize - 1) / chunkSize
		if want := n + chunks*(5+chunkHeader); b.Len() != want {
			t.Fatalf("%d bytes: %d on the pipe, want %d", n, b.Len(), want)
		}
		// What follows the last chunk stays on the pipe.
		b.Write(kindFrame(KindReset, nil))
		first, err := ReadFrame(&b)
		if err != nil || first.Kind != KindHistory {
			t.Fatalf("%d bytes: first frame of kind %d, %v", n, first.Kind, err)
		}
		data, err := ReadHistory(&b, first)
		if err != nil || !bytes.Equal(data, src) {
			t.Fatalf("%d bytes: %d came back, %v", n, len(data), err)
		}
		if f, err := ReadFrame(&b); err != nil || f.Kind != KindReset || b.Len() != 0 {
			t.Fatalf("%d bytes: after the history: %+v %v", n, f, err)
		}
	}
	for _, n := range []int{0, HistoryLimit + 1} {
		var b bytes.Buffer
		wantFrameError(t, WriteHistory(&b, make([]byte, n)), "history of")
		if b.Len() != 0 {
			t.Fatalf("%d bytes written for %d", b.Len(), n)
		}
	}
	// A total of zero or over the limit is refused by both directions of a
	// frame, and by ReadHistory before it reads or allocates anything for it.
	// The larger limit of a snapshot does not count.
	for _, total := range []uint32{0, HistoryLimit + 1, SnapshotLimit, 0xFFFFFFFF} {
		p := rawChunk(total, 0, chunkSize)
		var b bytes.Buffer
		wantFrameError(t, WriteFrame(&b, KindHistory, p), "history total")
		if b.Len() != 0 {
			t.Fatalf("total %d: %d bytes written", total, b.Len())
		}
		_, err := ReadFrame(bytes.NewReader(kindFrame(KindHistory, p)))
		wantFrameError(t, err, "history total")
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		data, err := ReadHistory(panicReader{t}, Frame{KindHistory, p})
		runtime.ReadMemStats(&after)
		wantFrameError(t, err, "history total")
		if data != nil {
			t.Fatalf("total %d: data returned", total)
		}
		if got := after.TotalAlloc - before.TotalAlloc; got > 1<<20 {
			t.Fatalf("total %d: %d bytes allocated for a refused total", total, got)
		}
	}
}

func TestHistoryChunkOrder(t *testing.T) {
	data := historyBytes(2*chunkSize + 5)
	hist, snap := historyFrames(t, data), snapshotFrames(t, data)
	longer := historyFrames(t, historyBytes(2*chunkSize+6))
	if len(hist) != 3 || len(snap) != 3 || len(longer) != 3 {
		t.Fatalf("%d, %d and %d frames, want 3 each", len(hist), len(snap), len(longer))
	}
	stream := func(fs ...Frame) []byte {
		var b []byte
		for _, f := range fs {
			b = append(b, kindFrame(f.Kind, f.Payload)...)
		}
		return b
	}
	rest := stream(hist[1], hist[2])

	// The control: the chunks in order give the history back.
	if got, err := ReadHistory(bytes.NewReader(rest), hist[0]); err != nil || !bytes.Equal(got, data) {
		t.Fatalf("in order: %d bytes, %v", len(got), err)
	}

	cases := []struct {
		name  string
		read  func(io.Reader, Frame) ([]byte, error)
		first Frame
		in    []byte
		want  string // text of an ErrFrame, or "" for io.ErrUnexpectedEOF
	}{
		{"snapshot chunk inside a history", ReadHistory, hist[0], stream(snap[1], hist[2]), "kind 4 inside a history"},
		{"history chunk inside a snapshot", ReadSnapshot, snap[0], stream(hist[1], snap[2]), "kind 5 inside a snapshot"},
		{"bytes frame inside a history", ReadHistory, hist[0], stream(hist[1], Frame{KindBytes, []byte("never render")}), "kind 1 inside a history"},
		{"wrong total", ReadHistory, hist[0], stream(longer[1], hist[2]), "history chunk at 65528 of 131062, want 65528 of 131061"},
		{"repeated chunk", ReadHistory, hist[0], stream(hist[1], hist[1], hist[2]), "history chunk at 65528 of 131061, want 131056 of 131061"},
		{"repeated first chunk", ReadHistory, hist[0], stream(hist[0], hist[1], hist[2]), "history chunk at 0 of 131061, want 65528 of 131061"},
		{"skipped chunk", ReadHistory, hist[0], stream(hist[2]), "history chunk at 131056 of 131061, want 65528 of 131061"},
		{"first chunk is a later one", ReadHistory, hist[1], stream(hist[2]), "history starts at offset 65528"},
		{"history that starts with a snapshot", ReadHistory, snap[0], stream(snap[1], snap[2]), "kind 4 starts a history"},
		{"snapshot that starts with a history", ReadSnapshot, hist[0], rest, "kind 5 starts a snapshot"},
		{"stream ends after the first chunk", ReadHistory, hist[0], nil, ""},
		{"stream ends between chunks", ReadHistory, hist[0], stream(hist[1]), ""},
		{"stream ends inside a header", ReadHistory, hist[0], rest[:3], ""},
		{"stream ends one byte short", ReadHistory, hist[0], rest[:len(rest)-1], ""},
	}
	for _, c := range cases {
		got, err := c.read(bytes.NewReader(c.in), c.first)
		if got != nil {
			t.Errorf("%s: %d bytes escaped", c.name, len(got))
		}
		switch {
		case c.want == "" && !errors.Is(err, io.ErrUnexpectedEOF):
			t.Errorf("%s: error %v, want io.ErrUnexpectedEOF", c.name, err)
		case c.want != "" && (!errors.Is(err, ErrFrame) || !strings.Contains(err.Error(), c.want)):
			t.Errorf("%s: error %v, want ErrFrame about %q", c.name, err, c.want)
		}
	}
}

func TestScrollFrame(t *testing.T) {
	for _, dir := range []Scroll{ScrollOlder, ScrollNewer, ScrollLive} {
		for _, rows := range []int{1, MaxRows} {
			p, err := ScrollPayload(dir, rows)
			if want := []byte{byte(dir), byte(rows >> 8), byte(rows)}; err != nil || !bytes.Equal(p, want) {
				t.Fatalf("direction %d, %d rows: payload %v, want %v, %v", dir, rows, p, want, err)
			}
			var b bytes.Buffer
			if err := WriteFrame(&b, KindScroll, p); err != nil {
				t.Fatal(err)
			}
			f, err := ReadFrame(&b)
			if err != nil || f.Kind != KindScroll || b.Len() != 0 {
				t.Fatalf("direction %d, %d rows: %+v %v", dir, rows, f, err)
			}
			if d, r, err := ParseScroll(f.Payload); err != nil || d != dir || r != rows {
				t.Fatalf("direction %d, %d rows: came back as %d, %d, %v", dir, rows, d, r, err)
			}
		}
	}

	for _, c := range []struct {
		dir  Scroll
		rows int
		want string
	}{
		{0, 1, "scroll direction 0"},
		{4, 1, "scroll direction 4"},
		{ScrollOlder, 0, "pane of 0 rows"},
		{ScrollOlder, -1, "pane of -1 rows"},
		{ScrollOlder, MaxRows + 1, "pane of 257 rows"},
		// Cut to the two bytes of a payload, this would be one row.
		{ScrollLive, 1<<16 + 1, "pane of 65537 rows"},
	} {
		p, err := ScrollPayload(c.dir, c.rows)
		wantFrameError(t, err, c.want)
		if p != nil {
			t.Errorf("direction %d, %d rows: payload %v", c.dir, c.rows, p)
		}
	}
	for _, c := range []struct {
		payload []byte
		want    string
	}{
		{[]byte{0, 0, 1}, "scroll direction 0"},
		{[]byte{4, 0, 1}, "scroll direction 4"},
		{[]byte{1, 0, 0}, "pane of 0 rows"},
		{[]byte{1, 1, 1}, "pane of 257 rows"},
		{nil, "scroll payload of 0 bytes"},
		{[]byte{1, 1}, "scroll payload of 2 bytes"},
		{[]byte{1, 0, 1, 0}, "scroll payload of 4 bytes"},
	} {
		d, r, err := ParseScroll(c.payload)
		wantFrameError(t, err, c.want)
		if d != 0 || r != 0 {
			t.Errorf("%v: parsed as %d, %d", c.payload, d, r)
		}
		var b bytes.Buffer
		wantFrameError(t, WriteFrame(&b, KindScroll, c.payload), c.want)
		if b.Len() != 0 {
			t.Errorf("%v: %d bytes written", c.payload, b.Len())
		}
		_, err = ReadFrame(bytes.NewReader(kindFrame(KindScroll, c.payload)))
		wantFrameError(t, err, c.want)
	}
}

// placeTrailer is the five bytes after a grid's last row, unchecked.
func placeTrailer(above, kept uint16, flags byte) []byte {
	b := binary.BigEndian.AppendUint16(nil, above)
	return append(binary.BigEndian.AppendUint16(b, kept), flags)
}

func TestGridPlace(t *testing.T) {
	rows := [][]Cell{{{Rune: 'x'}}}
	body := rawGrid(rawCell('x', 0, 0, 0))
	for _, c := range []struct {
		name    string
		grid    Grid
		trailer []byte
	}{
		{"above", Grid{Above: 1}, placeTrailer(1, 0, 0)},
		{"above at its bound with none kept", Grid{Above: MaxRows}, placeTrailer(256, 0, 0)},
		{"kept", Grid{Kept: 1}, placeTrailer(0, 1, 0)},
		{"kept at its bound", Grid{Kept: MaxKept}, placeTrailer(0, 2000, 0)},
		{"full screen", Grid{FullScreen: true}, placeTrailer(0, 0, 1)},
		{"oldest", Grid{Above: 1, Oldest: true}, placeTrailer(1, 0, 2)},
		{"all at their bounds", Grid{Above: MaxKept + MaxRows, Kept: MaxKept, FullScreen: true, Oldest: true}, placeTrailer(2256, 2000, 3)},
	} {
		g := c.grid
		g.Rows = rows
		var b bytes.Buffer
		if err := EncodeGrid(&b, &g); err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if want := rawFrame(append(bytes.Clone(body), c.trailer...)); !bytes.Equal(b.Bytes(), want) {
			t.Errorf("%s: bytes %x, want %x", c.name, b.Bytes(), want)
		}
		got, err := DecodeGrid(&b)
		if err != nil || b.Len() != 0 || !reflect.DeepEqual(got, &g) {
			t.Errorf("%s: came back as %+v, %v", c.name, got, err)
		}
	}

	// What Check refuses is not written, and is refused when a peer sends it.
	// A number that does not fit the trailer has no bytes to send.
	for _, c := range []struct {
		name    string
		grid    Grid
		trailer []byte
	}{
		{"kept over its bound", Grid{Kept: MaxKept + 1}, placeTrailer(0, 2001, 0)},
		{"above over its bound with none kept", Grid{Above: MaxRows + 1}, placeTrailer(257, 0, 0)},
		{"above over its bound", Grid{Above: MaxKept + MaxRows + 1, Kept: MaxKept}, placeTrailer(2257, 2000, 0)},
		{"oldest at the live part", Grid{Kept: 5, Oldest: true}, placeTrailer(0, 5, 2)},
		{"oldest alone", Grid{Oldest: true}, placeTrailer(0, 0, 2)},
		{"negative kept", Grid{Kept: -1}, nil},
		{"negative above", Grid{Above: -1, Kept: 5}, nil},
		{"above past two bytes", Grid{Above: 1<<16 + 1, Kept: 5}, nil},
	} {
		g := c.grid
		g.Rows = rows
		if err := g.Check(); !errors.Is(err, ErrGrid) {
			t.Errorf("%s: Check gave %v", c.name, err)
		}
		var b bytes.Buffer
		if err := EncodeGrid(&b, &g); !errors.Is(err, ErrGrid) || b.Len() != 0 {
			t.Errorf("%s: %d bytes written, %v", c.name, b.Len(), err)
		}
		if c.trailer == nil {
			continue
		}
		got, err := DecodeGrid(bytes.NewReader(rawFrame(append(bytes.Clone(body), c.trailer...))))
		if got != nil || !errors.Is(err, ErrGrid) {
			t.Errorf("%s: decoded as %+v, %v", c.name, got, err)
		}
	}

	// Trailers that no grid has.
	good := placeTrailer(1, 1, 0)
	for name, trailer := range map[string][]byte{
		"of zeros":            placeTrailer(0, 0, 0),
		"with flag bit 2":     placeTrailer(1, 1, 1<<2),
		"of flag bit 2 alone": placeTrailer(0, 0, 1<<2),
		"with flag bit 7":     placeTrailer(1, 1, 1<<7),
		"of one byte":         good[:1],
		"of four bytes":       good[:4],
		"of six bytes":        append(bytes.Clone(good), 0),
		"that is there twice": append(bytes.Clone(good), good...),
	} {
		got, err := DecodeGrid(bytes.NewReader(rawFrame(append(bytes.Clone(body), trailer...))))
		if got != nil || !errors.Is(err, ErrGrid) {
			t.Errorf("a trailer %s: decoded as %+v, %v", name, got, err)
		}
	}

	// The largest grid with a trailer is exactly the largest body.
	full := &Grid{Above: 1}
	for range MaxRows {
		full.Rows = append(full.Rows, slices.Repeat([]Cell{{Rune: 'x'}}, MaxCols))
	}
	var b bytes.Buffer
	if err := EncodeGrid(&b, full); err != nil || b.Len() != 4+MaxGridBytes {
		t.Fatalf("full grid: %d bytes, want %d, %v", b.Len(), 4+MaxGridBytes, err)
	}
	if got, err := DecodeGrid(&b); err != nil || !reflect.DeepEqual(got, full) {
		t.Fatalf("full grid did not come back: %v", err)
	}

	// The place changes nothing that is drawn.
	pane := Rect{Row: 2, Col: 3, Rows: 2, Cols: 4}
	placed := &Grid{Rows: rows, Above: 7, Kept: 9, FullScreen: true, Oldest: true}
	if got, want := Draw(nil, pane, placed), Draw(nil, pane, &Grid{Rows: rows}); !bytes.Equal(got, want) {
		t.Errorf("drawn as %q, want %q", got, want)
	}
}

func TestGridWithoutPlaceUnchanged(t *testing.T) {
	g := &Grid{Rows: [][]Cell{{{Rune: 'a', FG: Indexed(9), BG: RGB(1, 2, 3), Attrs: Bold | Underline}, {Rune: 'b'}}}}
	want := rawFrame(rawGrid(rawCell('a', 1<<24|9, 2<<24|1<<16|2<<8|3, 1|8), rawCell('b', 0, 0, 0)))
	var b bytes.Buffer
	if err := EncodeGrid(&b, g); err != nil || !bytes.Equal(b.Bytes(), want) {
		t.Fatalf("bytes %x, want %x, %v", b.Bytes(), want, err)
	}
	if got, err := DecodeGrid(&b); err != nil || !reflect.DeepEqual(got, g) {
		t.Fatalf("came back as %+v, %v", got, err)
	}
	if err := EncodeGrid(&b, &Grid{}); err != nil || !bytes.Equal(b.Bytes(), rawFrame([]byte{0, 0})) {
		t.Fatalf("empty grid: %x, %v", b.Bytes(), err)
	}
}
