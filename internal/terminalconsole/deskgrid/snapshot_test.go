package deskgrid

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"runtime"
	"strings"
	"testing"
)

// rawFrame is a frame as bytes on the pipe, built without WriteFrame's checks
// so a test can send what a broken peer would.
func kindFrame(kind Kind, payload []byte) []byte {
	b := binary.BigEndian.AppendUint32(nil, uint32(len(payload)))
	return append(append(b, byte(kind)), payload...)
}

// rawChunk is a KindSnapshot payload with any header and any n bytes of data.
func rawChunk(total, off uint32, n int) []byte {
	b := binary.BigEndian.AppendUint32(nil, total)
	b = binary.BigEndian.AppendUint32(b, off)
	return append(b, bytes.Repeat([]byte{'z'}, n)...)
}

// snapshotFrames is the frames WriteSnapshot makes for data.
func snapshotFrames(t *testing.T, data []byte) []Frame {
	t.Helper()
	var b bytes.Buffer
	if err := WriteSnapshot(&b, data); err != nil {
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

// wantFrameError fails unless err is ErrFrame and its text holds part.
func wantFrameError(t *testing.T, err error, part string) {
	t.Helper()
	if !errors.Is(err, ErrFrame) || !strings.Contains(err.Error(), part) {
		t.Fatalf("error %v, want ErrFrame about %q", err, part)
	}
}

// panicReader fails the test if anything reads it.
type panicReader struct{ t *testing.T }

func (p panicReader) Read([]byte) (int, error) {
	p.t.Helper()
	p.t.Error("read after a refused first chunk")
	return 0, io.EOF
}

func TestReplacementFrames(t *testing.T) {
	for _, n := range []int{1, chunkSize, chunkSize + 1, 3*chunkSize + 5, SnapshotLimit} {
		src := bytes.Repeat([]byte("a"), n)
		var b bytes.Buffer
		if err := WriteSnapshot(&b, src); err != nil {
			t.Fatal(err)
		}
		first, err := ReadFrame(&b)
		if err != nil {
			t.Fatal(err)
		}
		data, err := ReadSnapshot(&b, first)
		if err != nil || b.Len() != 0 || !bytes.Equal(data, src) {
			t.Fatalf("size %d failed", n)
		}
	}
	for _, n := range []int{0, SnapshotLimit + 1} {
		var b bytes.Buffer
		if WriteSnapshot(&b, make([]byte, n)) == nil || b.Len() != 0 {
			t.Fatal("invalid size accepted")
		}
	}
}

func TestInterruptedReplacement(t *testing.T) {
	var b bytes.Buffer
	if err := WriteSnapshot(&b, make([]byte, chunkSize+32)); err != nil {
		t.Fatal(err)
	}
	first, err := ReadFrame(&b)
	if err != nil {
		t.Fatal(err)
	}
	tail := b.Bytes()
	for _, n := range []int{0, 1, 4, 5, 10, len(tail) - 1} {
		if data, err := ReadSnapshot(bytes.NewReader(tail[:n]), first); err == nil || data != nil {
			t.Fatal("partial state escaped")
		}
	}
	var other bytes.Buffer
	if err := WriteFrame(&other, KindBytes, []byte("never render")); err != nil {
		t.Fatal(err)
	}
	var dup bytes.Buffer
	if err := WriteFrame(&dup, KindSnapshot, first.Payload); err != nil {
		t.Fatal(err)
	}
	gap := bytes.Clone(tail)
	binary.BigEndian.PutUint32(gap[9:13], chunkSize+1)
	wrong := bytes.Clone(tail)
	binary.BigEndian.PutUint32(wrong[5:9], chunkSize+31)
	for _, bad := range [][]byte{other.Bytes(), dup.Bytes(), gap, wrong} {
		if data, err := ReadSnapshot(bytes.NewReader(bad), first); err == nil || data != nil {
			t.Fatal("interleaved or reordered state escaped")
		}
	}
}

func TestSnapshotFirstChunkOffset(t *testing.T) {
	fs := snapshotFrames(t, make([]byte, 2*chunkSize+1))
	if len(fs) != 3 {
		t.Fatalf("%d frames, want 3", len(fs))
	}
	// Every later chunk is a valid chunk on its own and still no way in.
	for i, f := range fs[1:] {
		data, err := ReadSnapshot(panicReader{t}, f)
		wantFrameError(t, err, "starts at offset")
		if data != nil {
			t.Fatalf("chunk %d gave %d bytes", i+1, len(data))
		}
	}
	// An offset off a chunk boundary never reaches ReadSnapshot at all.
	for _, off := range []uint32{1, chunkSize - 1, chunkSize + 1} {
		p := rawChunk(2*chunkSize, off, 1)
		_, _, err := ChunkBounds(p)
		wantFrameError(t, err, "offset")
		_, err = ReadFrame(bytes.NewReader(kindFrame(KindSnapshot, p)))
		wantFrameError(t, err, "offset")
		if err := WriteFrame(io.Discard, KindSnapshot, p); err == nil {
			t.Fatalf("offset %d written", off)
		}
		data, err := ReadSnapshot(panicReader{t}, Frame{KindSnapshot, p})
		wantFrameError(t, err, "offset")
		if data != nil {
			t.Fatalf("offset %d gave data", off)
		}
	}
	// A first frame of another kind is no start either.
	data, err := ReadSnapshot(panicReader{t}, Frame{KindBytes, []byte("x")})
	wantFrameError(t, err, "starts a snapshot")
	if data != nil {
		t.Fatal("bytes frame gave data")
	}
}

func TestSnapshotTotalBounds(t *testing.T) {
	totals := map[string]uint32{"zero": 0, "over the limit": SnapshotLimit + 1, "4 GiB less one": 0xFFFFFFFF}
	for name, total := range totals {
		for _, n := range []int{1, chunkSize} {
			p := rawChunk(total, 0, n)
			if _, _, err := ChunkBounds(p); err == nil {
				t.Fatalf("%s: ChunkBounds accepted %d data bytes", name, n)
			} else {
				wantFrameError(t, err, "total")
			}
			if err := WriteFrame(io.Discard, KindSnapshot, p); err == nil {
				t.Fatalf("%s: written", name)
			}
			_, err := ReadFrame(bytes.NewReader(kindFrame(KindSnapshot, p)))
			wantFrameError(t, err, "total")

			var before, after runtime.MemStats
			runtime.ReadMemStats(&before)
			data, err := ReadSnapshot(panicReader{t}, Frame{KindSnapshot, p})
			runtime.ReadMemStats(&after)
			wantFrameError(t, err, "total")
			if data != nil {
				t.Fatalf("%s: data returned", name)
			}
			if got := after.TotalAlloc - before.TotalAlloc; got > 1<<20 {
				t.Fatalf("%s: %d bytes allocated for a refused total", name, got)
			}
		}
	}
	// The limit itself is the last total taken: its final chunk is whole.
	last := SnapshotLimit % chunkSize
	if last == 0 {
		last = chunkSize
	}
	if total, off, err := ChunkBounds(rawChunk(SnapshotLimit, SnapshotLimit-uint32(last), last)); err != nil || total != SnapshotLimit || off != SnapshotLimit-last {
		t.Fatalf("limit chunk: %d %d %v", total, off, err)
	}
	// The writer refuses both ends before it writes a byte.
	for _, n := range []int{0, SnapshotLimit + 1} {
		var b bytes.Buffer
		wantFrameError(t, WriteSnapshot(&b, make([]byte, n)), "snapshot of")
		if b.Len() != 0 {
			t.Fatalf("%d bytes written for %d", b.Len(), n)
		}
	}
}

// scriptedWriter accepts what its script says for each Write, in order, and
// everything after the script in full.
type scriptedWriter struct {
	script []func(n int) (int, error)
	writes int
}

func (w *scriptedWriter) Write(p []byte) (int, error) {
	i := w.writes
	w.writes++
	if i < len(w.script) {
		return w.script[i](len(p))
	}
	return len(p), nil
}

func full(n int) (int, error) { return n, nil }

func TestSnapshotShortWriter(t *testing.T) {
	boom := errors.New("pipe broke")
	short := func(n int) (int, error) { return n - 1, nil }
	none := func(int) (int, error) { return 0, nil }
	half := func(n int) (int, error) { return n / 2, boom }
	cases := []struct {
		name   string
		script []func(int) (int, error)
		want   error
		writes int
	}{
		{"short at the first frame", []func(int) (int, error){short}, io.ErrShortWrite, 1},
		{"nothing accepted", []func(int) (int, error){none}, io.ErrShortWrite, 1},
		{"short at the second frame", []func(int) (int, error){full, short}, io.ErrShortWrite, 2},
		{"failure at the first frame", []func(int) (int, error){half}, boom, 1},
		{"failure midway", []func(int) (int, error){full, half}, boom, 2},
		{"failure at the last frame", []func(int) (int, error){full, full, half}, boom, 3},
	}
	for _, c := range cases {
		w := &scriptedWriter{script: c.script}
		if err := WriteSnapshot(w, make([]byte, 2*chunkSize+1)); !errors.Is(err, c.want) {
			t.Errorf("%s: error %v, want %v", c.name, err, c.want)
		}
		if w.writes != c.writes {
			t.Errorf("%s: %d writes, want %d: later chunks went out after the error", c.name, w.writes, c.writes)
		}
		// The same writer fails a single frame the same way.
		w = &scriptedWriter{script: c.script[len(c.script)-1:]}
		if err := WriteFrame(w, KindBytes, []byte("hi")); !errors.Is(err, c.want) {
			t.Errorf("%s: WriteFrame error %v, want %v", c.name, err, c.want)
		}
	}
	// A writer that takes everything is not an error.
	w := &scriptedWriter{script: []func(int) (int, error){full}}
	if err := WriteFrame(w, KindBytes, []byte("hi")); err != nil {
		t.Fatal(err)
	}
}

func TestSnapshotChunkOrder(t *testing.T) {
	data := make([]byte, 3*chunkSize+5)
	for i := range data {
		data[i] = byte(i % 251)
	}
	fs := snapshotFrames(t, data)
	if len(fs) != 4 {
		t.Fatalf("%d frames, want 4", len(fs))
	}
	other := snapshotFrames(t, make([]byte, 3*chunkSize+6))
	stream := func(parts ...[]byte) io.Reader { return bytes.NewReader(bytes.Join(parts, nil)) }
	enc := func(i int) []byte { return kindFrame(KindSnapshot, fs[i].Payload) }
	cut := fs[3].Payload
	chunkAt := func(off, want int) string {
		return fmt.Sprintf("snapshot chunk at %d of %d, want %d of %d", off, len(data), want, len(data))
	}

	// The control: the chunks in order give the snapshot back.
	got, err := ReadSnapshot(stream(enc(1), enc(2), enc(3)), fs[0])
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("in order: %d bytes, %v", len(got), err)
	}

	cases := []struct {
		name string
		in   io.Reader
		want string // text of an ErrFrame, or "" for io.ErrUnexpectedEOF
	}{
		{"duplicated chunk", stream(enc(1), enc(1), enc(2), enc(3)), chunkAt(chunkSize, 2*chunkSize)},
		{"duplicated first chunk", stream(enc(0), enc(1), enc(2), enc(3)), chunkAt(0, chunkSize)},
		{"reordered chunks", stream(enc(2), enc(1), enc(3)), chunkAt(2*chunkSize, chunkSize)},
		{"last chunk early", stream(enc(3), enc(1), enc(2)), chunkAt(3*chunkSize, chunkSize)},
		{"skipped chunk", stream(enc(1), enc(3)), chunkAt(3*chunkSize, 2*chunkSize)},
		{"chunk of another snapshot", stream(enc(1), kindFrame(KindSnapshot, other[2].Payload), enc(3)), "snapshot chunk at 131056 of 196590, want 131056 of 196589"},
		{"offset inside the previous chunk", stream(enc(1), kindFrame(KindSnapshot, rawChunk(uint32(len(data)), chunkSize+chunkSize/2, chunkSize))), "offset"},
		{"offset one byte back", stream(enc(1), kindFrame(KindSnapshot, rawChunk(uint32(len(data)), 2*chunkSize-1, chunkSize))), "offset"},
		{"chunk a byte short", stream(enc(1), enc(2), kindFrame(KindSnapshot, cut[:len(cut)-1])), "data bytes"},
		{"chunk a byte long", stream(enc(1), enc(2), kindFrame(KindSnapshot, append(bytes.Clone(cut), 'x'))), "data bytes"},
		{"middle chunk a byte short", stream(enc(1), kindFrame(KindSnapshot, fs[2].Payload[:len(fs[2].Payload)-1])), "data bytes"},
		{"chunk of no data", stream(enc(1), kindFrame(KindSnapshot, rawChunk(uint32(len(data)), 2*chunkSize, 0))), "snapshot chunk of"},
		{"bytes frame inside", stream(enc(1), kindFrame(KindBytes, []byte("never render"))), "inside a snapshot"},
		{"reset frame inside", stream(enc(1), kindFrame(KindReset, nil)), "inside a snapshot"},
		{"unknown kind inside", stream(enc(1), kindFrame(9, []byte{1})), "kind 9"},
		{"stream ends after the first chunk", stream(), ""},
		{"stream ends after a chunk", stream(enc(1), enc(2)), ""},
		{"stream ends inside a header", stream(enc(1), enc(2)[:3]), ""},
		{"stream ends inside a payload", stream(enc(1), enc(2)[:20]), ""},
		{"stream ends one byte short", stream(enc(1), enc(2), enc(3)[:len(enc(3))-1]), ""},
	}
	for _, c := range cases {
		got, err := ReadSnapshot(c.in, fs[0])
		if got != nil {
			t.Errorf("%s: %d bytes of a snapshot escaped", c.name, len(got))
		}
		switch {
		case c.want == "" && !errors.Is(err, io.ErrUnexpectedEOF):
			t.Errorf("%s: error %v, want io.ErrUnexpectedEOF", c.name, err)
		case c.want != "" && (!errors.Is(err, ErrFrame) || !strings.Contains(err.Error(), c.want)):
			t.Errorf("%s: error %v, want ErrFrame about %q", c.name, err, c.want)
		}
	}
}

// failingReader gives its bytes then an error that is not an end of stream.
type failingReader struct {
	r   io.Reader
	err error
}

func (f failingReader) Read(p []byte) (int, error) {
	n, err := f.r.Read(p)
	if err == io.EOF {
		err = f.err
	}
	return n, err
}

func TestSnapshotReadError(t *testing.T) {
	fs := snapshotFrames(t, make([]byte, 2*chunkSize))
	boom := errors.New("pipe broke")
	got, err := ReadSnapshot(failingReader{bytes.NewReader(nil), boom}, fs[0])
	if got != nil || !errors.Is(err, boom) || errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("read error: %d bytes, %v", len(got), err)
	}
}
