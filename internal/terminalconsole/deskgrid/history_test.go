package deskgrid

import (
	"bytes"
	"errors"
	"io"
	"runtime"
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
