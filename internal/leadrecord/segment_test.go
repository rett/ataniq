package leadrecord_test

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"hash/crc32"
	"io"
	"math"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"ataniq/internal/leadholder/wire"
	"ataniq/internal/leadrecord"
)

// The layout, in the tests' own numbers.
const (
	leadLenAt  = 64 // the length of the lead's name
	leadAt     = 65
	recordHead = 21 // what a record has before its payload
)

func header() leadrecord.Header {
	return leadrecord.Header{
		Lead:   "demo/lead",
		Launch: wire.LaunchID{Epoch: 3, Intent: "000102030405060708090a0b0c0d0e0f"},
		Start:  time.UnixMilli(1700000000000).UTC(),
		Size:   wire.Size{Columns: 80, Rows: 24},
	}
}

func rec(at time.Duration, typ byte, payload string) leadrecord.Record {
	return leadrecord.Record{At: at, Frame: wire.Frame{Type: typ, Payload: []byte(payload)}}
}

// sample has every frame type of a recording and a second snapshot, as after a
// resync. No payload is more than its type and length say: the package does not
// look into one.
func sample() []leadrecord.Record {
	return []leadrecord.Record{
		rec(0, wire.TypeSnapshot, "\x00\x00\x00\x00\x00\x00\x00\x07not a snapshot"),
		rec(0, wire.TypeModes, "{}"),
		rec(1, wire.TypeSize, "no JSON"),
		rec(1, wire.TypeState, "{}"),
		rec(2, wire.TypeRole, "{}"),
		rec(time.Second, wire.TypeOutput, "\x00\x00\x00\x00\x00\x00\x00\x07\x1b[31m\xff\x00"),
		rec(time.Minute, wire.TypeCheck, "{}"),
		rec(time.Minute, wire.TypeNotice, "{}"),
		rec(time.Hour, wire.TypeSnapshot, "\x00\x00\x00\x00\x00\x00\x00\x09"),
		rec(leadrecord.MaxAt, wire.TypeExit, "{}"),
	}
}

func segment(t testing.TB, h leadrecord.Header, recs ...leadrecord.Record) []byte {
	t.Helper()
	var buf bytes.Buffer
	w, err := leadrecord.NewWriter(&buf, h)
	if err != nil {
		t.Fatal(err)
	}
	for i, r := range recs {
		if err := w.Append(r); err != nil {
			t.Fatalf("record %d: %v", i, err)
		}
	}
	return buf.Bytes()
}

// read reads a whole segment. A nil Reader means that the header was refused.
func read(r io.Reader) (*leadrecord.Reader, []leadrecord.Record, error) {
	rd, err := leadrecord.NewReader(r)
	if err != nil {
		return nil, nil, err
	}
	var recs []leadrecord.Record
	for {
		rec, err := rd.Next()
		if err != nil {
			return rd, recs, err
		}
		recs = append(recs, rec)
	}
}

// mend makes the checksums of a segment right for whatever else it holds, so
// that a test reaches the checks behind them.
func mend(b []byte) []byte {
	b = bytes.Clone(b)
	if len(b) < leadAt {
		return b
	}
	end := leadAt + int(b[leadLenAt])
	if len(b) < end+4 {
		return b
	}
	binary.BigEndian.PutUint32(b[end:], crc32.ChecksumIEEE(b[:end]))
	for r := b[end+4:]; len(r) >= recordHead; {
		next := recordHead + min(int(binary.BigEndian.Uint32(r[17:])), len(r)-recordHead)
		binary.BigEndian.PutUint32(r[8:], crc32.ChecksumIEEE(r[recordHead:next]))
		binary.BigEndian.PutUint32(r[12:], crc32.ChecksumIEEE(append(bytes.Clone(r[:12]), r[16:recordHead]...)))
		r = r[next:]
	}
	return b
}

func TestRoundTrip(t *testing.T) {
	long := header()
	long.Lead = strings.Repeat("a", wire.MaxLead)
	long.Launch.Epoch = math.MaxUint64
	long.Size = wire.Size{Columns: 500, Rows: 200}
	for _, h := range []leadrecord.Header{header(), long} {
		b := segment(t, h, sample()...)
		for name, src := range map[string]io.Reader{
			"whole":    bytes.NewReader(b),
			"one byte": iotest.OneByteReader(bytes.NewReader(b)),
			"data+EOF": iotest.DataErrReader(bytes.NewReader(b)),
		} {
			rd, recs, err := read(src)
			if err != io.EOF || rd.CutOff() {
				t.Fatalf("%s: error %v, want a clean end", name, err)
			}
			if rd.Header() != h {
				t.Errorf("%s: header %+v, want %+v", name, rd.Header(), h)
			}
			if !reflect.DeepEqual(recs, sample()) {
				t.Errorf("%s: records %q", name, recs)
			}
		}
	}
}

func TestStartIsWholeMillisecondsUTC(t *testing.T) {
	h := header()
	h.Start = h.Start.Add(999 * time.Microsecond).In(time.FixedZone("x", 3600))
	rd, _, err := read(bytes.NewReader(segment(t, h)))
	if err != io.EOF || rd.Header() != header() {
		t.Fatalf("header %+v, error %v", rd.Header(), err)
	}
}

func TestLargestSnapshot(t *testing.T) {
	big := rec(0, wire.TypeSnapshot, strings.Repeat("x", wire.MaxSnapshotPayload))
	_, recs, err := read(bytes.NewReader(segment(t, header(), big)))
	if err != io.EOF || len(recs) != 1 || !bytes.Equal(recs[0].Frame.Payload, big.Frame.Payload) {
		t.Fatalf("%d records, error %v", len(recs), err)
	}
}

// TestLayout pins format version 1. The bytes were computed outside this
// package. A change that needs new ones here needs a new version.
func TestLayout(t *testing.T) {
	const want = "" +
		"6174616e69714c52" + "00000001" + "0000018bcfe56800" + "0000000000000003" +
		"3030303130323033303430353036303730383039306130623063306430653066" +
		"0050" + "0018" + "09" + "64656d6f2f6c656164" + "4e24cd7f" +
		"0000000000000000" + "6cf504ed" + "eca34c5c" + "530000000c" + "0000000000000000736e6170" +
		"0000000059682f00" + "7ac05025" + "2d23f80b" + "4f0000000a" + "00000000000000006869"
	got := segment(t, header(),
		rec(0, wire.TypeSnapshot, "\x00\x00\x00\x00\x00\x00\x00\x00snap"),
		rec(1500*time.Millisecond, wire.TypeOutput, "\x00\x00\x00\x00\x00\x00\x00\x00hi"))
	if hex.EncodeToString(got) != want {
		t.Errorf("segment\n%x, want\n%s", got, want)
	}
}

// TestCutOffTail cuts a segment at every byte. Each cut is a normal end after
// the records that are whole, and CutOff tells a cut from a clean end.
func TestCutOffTail(t *testing.T) {
	want := sample()
	ends := map[int]int{} // length of a whole segment to its number of records
	for i := range len(want) + 1 {
		ends[len(segment(t, header(), want[:i]...))] = i
	}
	b := segment(t, header(), want...)
	headerLen, whole := leadAt+len(header().Lead)+4, 0
	for n := range len(b) + 1 {
		rd, recs, err := read(bytes.NewReader(b[:n]))
		if err != io.EOF {
			t.Fatalf("cut at %d: error %v, want EOF", n, err)
		}
		if n < headerLen {
			if rd != nil {
				t.Fatalf("cut at %d: a header came out of a part of one", n)
			}
			continue
		}
		i, clean := ends[n]
		if clean {
			whole = i
		}
		if rd.CutOff() == clean || len(recs) != whole {
			t.Fatalf("cut at %d: CutOff %v with %d records, want %v with %d", n, rd.CutOff(), len(recs), !clean, whole)
		}
		if _, err := rd.Next(); err != io.EOF {
			t.Fatalf("cut at %d: a second Next returned %v", n, err)
		}
	}
}

// TestDamage changes every byte of a segment in turn. None of them passes for a
// good segment or for a cut-off tail, and the records before it are kept.
func TestDamage(t *testing.T) {
	want := sample()
	b := segment(t, header(), want...)
	whole := 0
	for i := range b {
		for whole < len(want) && len(segment(t, header(), want[:whole+1]...)) <= i {
			whole++
		}
		for _, mask := range []byte{0x01, 0x80, 0xff} {
			bad := bytes.Clone(b)
			bad[i] ^= mask
			_, recs, err := read(bytes.NewReader(bad))
			wantErr := leadrecord.ErrDamaged
			if i >= 8 && i < 12 {
				wantErr = leadrecord.ErrVersion
			}
			if !errors.Is(err, wantErr) {
				t.Fatalf("byte %d ^ %#x: error %v, want %v", i, mask, err, wantErr)
			}
			if len(recs) != whole || whole > 0 && !reflect.DeepEqual(recs, want[:whole]) {
				t.Fatalf("byte %d ^ %#x: %d records before the damage, want %d", i, mask, len(recs), whole)
			}
		}
	}
	if _, _, err := read(bytes.NewReader([]byte("PK"))); !errors.Is(err, leadrecord.ErrDamaged) {
		t.Errorf("no recording: error %v, want ErrDamaged", err)
	}
}

// TestZeroTail ends a segment in zeros, as a power loss may. However many zeros
// it left, up to the bound, the end is a cut-off one after the same records.
func TestZeroTail(t *testing.T) {
	want := sample()
	b := segment(t, header(), want...)
	zeros := func(n int) []byte { return make([]byte, n) }
	for _, c := range []struct {
		name string
		tail []byte
		cut  bool
	}{
		{"1 zero", zeros(1), true},
		{"20 zeros", zeros(20), true},
		{"21 zeros", zeros(21), true},
		{"4096 zeros", zeros(4096), true},
		{"the bound", zeros(leadrecord.MaxZeroTail), true},
		{"over the bound", zeros(leadrecord.MaxZeroTail + 1), false},
		{"a byte after zeros", append(zeros(4096), 1), false},
		{"a byte after 21 zeros", append(zeros(21), 1), false},
		{"a record after zeros", append(zeros(4096), segment(t, header(), want...)[leadAt+len(header().Lead)+4:]...), false},
	} {
		for name, src := range map[string]io.Reader{
			"whole":    bytes.NewReader(append(bytes.Clone(b), c.tail...)),
			"one byte": iotest.OneByteReader(bytes.NewReader(append(bytes.Clone(b), c.tail...))),
		} {
			rd, recs, err := read(src)
			if !reflect.DeepEqual(recs, want) {
				t.Errorf("%s, %s: %d records, want %d", c.name, name, len(recs), len(want))
			}
			switch {
			case c.cut && (err != io.EOF || !rd.CutOff()):
				t.Errorf("%s, %s: error %v, CutOff %v, want a cut-off end", c.name, name, err, rd.CutOff())
			case !c.cut && !errors.Is(err, leadrecord.ErrDamaged):
				t.Errorf("%s, %s: error %v, want ErrDamaged", c.name, name, err)
			}
		}
	}
	// A file of zeros only is a segment cut inside its header.
	for _, n := range []int{1, 11, 12, 300, leadrecord.MaxZeroTail} {
		if rd, _, err := read(bytes.NewReader(zeros(n))); rd != nil || err != io.EOF {
			t.Errorf("%d zeros: error %v, want EOF", n, err)
		}
	}
	for name, bad := range map[string][]byte{
		"over the bound": zeros(leadrecord.MaxZeroTail + 1),
		"a byte after":   append(zeros(300), 1),
	} {
		if rd, _, err := read(bytes.NewReader(bad)); rd != nil || !errors.Is(err, leadrecord.ErrDamaged) {
			t.Errorf("zeros only, %s: error %v, want ErrDamaged", name, err)
		}
	}
	// A source of zeros that never ends still ends the reader.
	rest := &endless{zero: true}
	_, recs, err := read(io.MultiReader(bytes.NewReader(b), rest))
	if !errors.Is(err, leadrecord.ErrDamaged) || len(recs) != len(want) || rest.n > 2*leadrecord.MaxZeroTail {
		t.Errorf("endless zeros: %d records, %d bytes read, error %v", len(recs), rest.n, err)
	}
	// A disk that fails inside the zeros is neither an end nor damage.
	broken := errors.New("broken disk")
	_, _, err = read(io.MultiReader(bytes.NewReader(b), bytes.NewReader(zeros(4096)), iotest.ErrReader(broken)))
	if err != broken {
		t.Errorf("an error inside the zeros: %v", err)
	}
	// Zeros after a whole header and no record.
	rd, recs, err := read(bytes.NewReader(append(segment(t, header()), zeros(100)...)))
	if err != io.EOF || !rd.CutOff() || len(recs) != 0 {
		t.Errorf("zeros after the header: %d records, error %v", len(recs), err)
	}
}

// TestZeroEndInsideRecord ends the last record in zeros from inside its
// payload, as a power loss does at a block boundary there.
func TestZeroEndInsideRecord(t *testing.T) {
	before := sample()[:9] // the last of them is a snapshot
	last := rec(leadrecord.MaxAt, wire.TypeOutput, "\x00\x00\x00\x00\x00\x00\x00\x09"+strings.Repeat("x", 4000))
	b := segment(t, header(), append(append([]leadrecord.Record(nil), before...), last)...)
	zeroEnd := func(n int) []byte {
		z := bytes.Clone(b)
		clear(z[len(z)-n:])
		return z
	}
	for _, n := range []int{1, 7, 100, 4000, 4008} {
		for name, src := range map[string]io.Reader{
			"whole":    bytes.NewReader(zeroEnd(n)),
			"one byte": iotest.OneByteReader(bytes.NewReader(zeroEnd(n))),
		} {
			rd, recs, err := read(src)
			if err != io.EOF || !rd.CutOff() || !reflect.DeepEqual(recs, before) {
				t.Errorf("%d zeros, %s: %d records, error %v, CutOff %v, want a cut-off end", n, name, len(recs), err, rd.CutOff())
			}
		}
		for name, bad := range map[string][]byte{
			"a byte after":   append(zeroEnd(n), 1),
			"a record after": append(zeroEnd(n), segment(t, header(), sample()...)[leadAt+len(header().Lead)+4:]...),
		} {
			if _, recs, err := read(bytes.NewReader(bad)); !errors.Is(err, leadrecord.ErrDamaged) || !reflect.DeepEqual(recs, before) {
				t.Errorf("%d zeros, %s: %d records, error %v, want ErrDamaged", n, name, len(recs), err)
			}
		}
	}
	// A last record with a flipped bit and no zero at its end.
	flipped := bytes.Clone(b)
	flipped[len(flipped)-2000] ^= 0x01
	if _, recs, err := read(bytes.NewReader(flipped)); !errors.Is(err, leadrecord.ErrDamaged) || !reflect.DeepEqual(recs, before) {
		t.Errorf("a flipped bit: %d records, error %v, want ErrDamaged", len(recs), err)
	}
	// A record that is not the last, whose payload now ends in a zero.
	middle := segment(t, header(), before[:8]...)
	mid := bytes.Clone(b)
	mid[len(middle)-1] = 0 // the end of the record before the second snapshot
	if _, recs, err := read(bytes.NewReader(mid)); !errors.Is(err, leadrecord.ErrDamaged) || !reflect.DeepEqual(recs, before[:7]) {
		t.Errorf("zero at the end of a middle record: %d records, error %v, want ErrDamaged", len(recs), err)
	}
	// The run of zeros has the same bound as the zeros after a record.
	big := rec(0, wire.TypeSnapshot, strings.Repeat("x", leadrecord.MaxZeroTail+100))
	b = segment(t, header(), big)
	for _, c := range []struct {
		n   int
		cut bool
	}{{leadrecord.MaxZeroTail, true}, {leadrecord.MaxZeroTail + 1, false}} {
		rd, recs, err := read(bytes.NewReader(zeroEnd(c.n)))
		switch {
		case len(recs) != 0:
			t.Errorf("%d zeros in a snapshot: %d records", c.n, len(recs))
		case c.cut && (err != io.EOF || !rd.CutOff()):
			t.Errorf("%d zeros in a snapshot: error %v, want a cut-off end", c.n, err)
		case !c.cut && !errors.Is(err, leadrecord.ErrDamaged):
			t.Errorf("%d zeros in a snapshot: error %v, want ErrDamaged", c.n, err)
		}
	}
}

func TestUnknownVersion(t *testing.T) {
	for _, v := range []uint32{0, leadrecord.Version + 1, math.MaxUint32} {
		b := segment(t, header(), sample()...)
		binary.BigEndian.PutUint32(b[8:], v)
		// Only the version is known of another version's header.
		for _, b := range [][]byte{mend(b), b[:12]} {
			if _, _, err := read(bytes.NewReader(b)); !errors.Is(err, leadrecord.ErrVersion) || errors.Is(err, leadrecord.ErrDamaged) {
				t.Errorf("version %d: error %v, want ErrVersion", v, err)
			}
		}
	}
}

func TestHeaderRefused(t *testing.T) {
	for name, change := range map[string]func(*leadrecord.Header){
		"no lead":           func(h *leadrecord.Header) { h.Lead = "" },
		"long lead":         func(h *leadrecord.Header) { h.Lead = strings.Repeat("a", wire.MaxLead+1) },
		"control in lead":   func(h *leadrecord.Header) { h.Lead = "a\x1b[2J" },
		"bidi in lead":      func(h *leadrecord.Header) { h.Lead = "a\u202eb" },
		"bad UTF-8 in lead": func(h *leadrecord.Header) { h.Lead = "a\xff" },
		"no epoch":          func(h *leadrecord.Header) { h.Launch.Epoch = 0 },
		"no intent":         func(h *leadrecord.Header) { h.Launch.Intent = "" },
		"bad intent":        func(h *leadrecord.Header) { h.Launch.Intent = strings.Repeat("A", 32) },
		"no start":          func(h *leadrecord.Header) { h.Start = time.Time{} },
		"far start":         func(h *leadrecord.Header) { h.Start = time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC) },
		"no columns":        func(h *leadrecord.Header) { h.Size.Columns = 0 },
		"no rows":           func(h *leadrecord.Header) { h.Size.Rows = 0 },
		"wide":              func(h *leadrecord.Header) { h.Size.Columns = 501 },
		"high":              func(h *leadrecord.Header) { h.Size.Rows = 201 },
	} {
		h := header()
		change(&h)
		var buf bytes.Buffer
		if _, err := leadrecord.NewWriter(&buf, h); err == nil || buf.Len() != 0 {
			t.Errorf("%s: the writer wrote %d bytes, error %v", name, buf.Len(), err)
		}
	}
	// The same rules hold for the bytes of a hostile file.
	for name, change := range map[string]func([]byte) []byte{
		"start at 0":      func(b []byte) []byte { clear(b[12:20]); return b },
		"start overflows": func(b []byte) []byte { b[12] = 0xff; return b },
		"far start":       func(b []byte) []byte { b[12] = 0x7f; return b },
		"epoch 0":         func(b []byte) []byte { clear(b[20:28]); return b },
		"intent":          func(b []byte) []byte { b[28] = 'G'; return b },
		"columns 0":       func(b []byte) []byte { clear(b[60:62]); return b },
		"columns 65535":   func(b []byte) []byte { b[60], b[61] = 0xff, 0xff; return b },
		"rows 0":          func(b []byte) []byte { clear(b[62:64]); return b },
		"rows 65535":      func(b []byte) []byte { b[62], b[63] = 0xff, 0xff; return b },
		"escape in lead":  func(b []byte) []byte { b[leadAt] = 0x1b; return b },
		"no lead":         func(b []byte) []byte { b[leadLenAt] = 0; return b },
		"lead of 129":     func(b []byte) []byte { b[leadLenAt] = 129; return append(b, make([]byte, 200)...) },
	} {
		rd, _, err := read(bytes.NewReader(mend(change(segment(t, header())))))
		if rd != nil || !errors.Is(err, leadrecord.ErrDamaged) {
			t.Errorf("%s: error %v, want ErrDamaged", name, err)
		}
	}
}

// raw is a record with right checksums that the Writer may refuse. size is the
// length it declares.
func raw(at uint64, typ byte, size uint32, payload []byte) []byte {
	b := binary.BigEndian.AppendUint64(nil, at)
	b = binary.BigEndian.AppendUint32(b, crc32.ChecksumIEEE(payload))
	head := binary.BigEndian.AppendUint32([]byte{typ}, size)
	b = binary.BigEndian.AppendUint32(b, crc32.ChecksumIEEE(append(bytes.Clone(b), head...)))
	return append(append(b, head...), payload...)
}

// TestRecordsRefused gives both ends the same wrong records after a good
// start. The Writer writes nothing of them and goes on.
func TestRecordsRefused(t *testing.T) {
	snap := rec(5, wire.TypeSnapshot, "12345678")
	for _, c := range []struct {
		name string
		good []leadrecord.Record
		bad  leadrecord.Record
	}{
		{"output first", nil, rec(0, wire.TypeOutput, "12345678")},
		{"check first", nil, rec(0, wire.TypeCheck, "{}")},
		{"exit first", nil, rec(0, wire.TypeExit, "{}")},
		{"welcome", []leadrecord.Record{snap}, rec(5, wire.TypeWelcome, "{}")},
		{"history", []leadrecord.Record{snap}, rec(5, wire.TypeHistory, strings.Repeat("x", 64))},
		{"input", []leadrecord.Record{snap}, rec(5, wire.TypeInput, "x")},
		{"control request", []leadrecord.Record{snap}, rec(5, wire.TypeRequest, "{}")},
		{"no type", []leadrecord.Record{snap}, rec(5, 0, "{}")},
		{"short output", []leadrecord.Record{snap}, rec(5, wire.TypeOutput, "1234567")},
		{"short snapshot", nil, rec(0, wire.TypeSnapshot, "")},
		{"long output", []leadrecord.Record{snap}, rec(5, wire.TypeOutput, strings.Repeat("x", wire.MaxHolderPayload+1))},
		{"time goes back", []leadrecord.Record{snap}, rec(4, wire.TypeOutput, "12345678")},
		{"negative time", nil, rec(-1, wire.TypeSnapshot, "12345678")},
		{"late", []leadrecord.Record{snap}, rec(leadrecord.MaxAt+1, wire.TypeOutput, "12345678")},
	} {
		var buf bytes.Buffer
		w, err := leadrecord.NewWriter(&buf, header())
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range c.good {
			if err := w.Append(r); err != nil {
				t.Fatal(err)
			}
		}
		before := bytes.Clone(buf.Bytes())
		if err := w.Append(c.bad); err == nil || !bytes.Equal(buf.Bytes(), before) {
			t.Errorf("%s: the writer wrote %d bytes, error %v", c.name, buf.Len()-len(before), err)
		}
		if err := w.Append(snap); err != nil {
			t.Errorf("%s: a good record after it: %v", c.name, err)
		}
		p := c.bad.Frame.Payload
		_, recs, err := read(bytes.NewReader(append(before, raw(uint64(c.bad.At), c.bad.Frame.Type, uint32(len(p)), p)...)))
		if !errors.Is(err, leadrecord.ErrDamaged) || len(recs) != len(c.good) {
			t.Errorf("%s: %d records, error %v, want %d and ErrDamaged", c.name, len(recs), err, len(c.good))
		}
	}
}

// endless is a file that never ends. It counts what is read of it. With zero
// set it holds zeros, else whatever the caller's buffer held.
type endless struct {
	n    int
	zero bool
}

func (e *endless) Read(p []byte) (int, error) {
	if e.zero {
		clear(p)
	}
	e.n += len(p)
	return len(p), nil
}

// allocated runs f and returns the heap bytes that it allocated.
func allocated(f func()) uint64 {
	var a, b runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&a)
	f()
	runtime.ReadMemStats(&b)
	return b.TotalAlloc - a.TotalAlloc
}

// TestDeclaredSnapshotNeverCame declares the largest snapshot and sends ten
// bytes of it. That is a cut-off end, and the reader's buffer grew only as the
// bytes came: it holds nothing near the declared size.
func TestDeclaredSnapshotNeverCame(t *testing.T) {
	const rounds = 100
	b := append(segment(t, header()), raw(0, wire.TypeSnapshot, wire.MaxSnapshotPayload, nil)...)
	b = append(b, "0123456789"...)
	spent := allocated(func() {
		for range rounds {
			rd, recs, err := read(bytes.NewReader(b))
			if err != io.EOF || !rd.CutOff() || len(recs) != 0 {
				t.Fatalf("%d records, error %v, want a cut-off end", len(recs), err)
			}
		}
	})
	if limit := uint64(rounds * 96 << 10); spent > limit {
		t.Errorf("a declared %d bytes that never came allocated %d bytes in %d rounds, limit %d", wire.MaxSnapshotPayload, spent, rounds, limit)
	}
}

// TestOversizedLength declares lengths over the cap. The reader refuses each
// from the head of the record and reads none of the payload beyond its buffer.
func TestOversizedLength(t *testing.T) {
	for _, c := range []struct {
		typ  byte
		size uint32
	}{
		{wire.TypeSnapshot, wire.MaxSnapshotPayload + 1},
		{wire.TypeSnapshot, math.MaxUint32},
		{wire.TypeOutput, wire.MaxHolderPayload + 1},
		{wire.TypeOutput, math.MaxInt32 + 1},
		{wire.TypeSize, wire.MaxHolderPayload + 1},
	} {
		b := segment(t, header(), rec(0, wire.TypeSnapshot, "12345678"))
		rest := &endless{}
		_, recs, err := read(io.MultiReader(bytes.NewReader(append(b, raw(0, c.typ, c.size, nil)...)), rest))
		if !errors.Is(err, leadrecord.ErrDamaged) || !errors.Is(err, wire.ErrTooLarge) || len(recs) != 1 {
			t.Errorf("%c of %d bytes: %d records, error %v", c.typ, c.size, len(recs), err)
		}
		if rest.n > 64<<10 {
			t.Errorf("%c of %d bytes: %d bytes of the payload were read", c.typ, c.size, rest.n)
		}
	}
}

// TestReadError gives the caller an error of the file as it is, wherever it
// comes: a disk that fails is neither an end nor damage.
func TestReadError(t *testing.T) {
	broken := errors.New("broken disk")
	b := segment(t, header(), sample()...)
	for n := range len(b) + 1 {
		rd, _, err := read(io.MultiReader(bytes.NewReader(b[:n]), iotest.ErrReader(broken)))
		if err != broken {
			t.Fatalf("after %d bytes: error %v", n, err)
		}
		if rd == nil {
			continue
		}
		if _, err := rd.Next(); err != broken || rd.CutOff() {
			t.Fatalf("after %d bytes: a second Next returned %v, CutOff %v", n, err, rd.CutOff())
		}
	}
}

// sink takes left calls and then writes one byte of each, with err.
type sink struct {
	left, calls int
	err         error
}

func (s *sink) Write(p []byte) (int, error) {
	s.calls++
	if s.left--; s.left < 0 {
		return 1, s.err
	}
	return len(p), nil
}

func TestWriteError(t *testing.T) {
	full := errors.New("disk full")
	snap := rec(0, wire.TypeSnapshot, strings.Repeat("x", 1<<20))
	for _, c := range []struct{ err, want error }{{full, full}, {nil, io.ErrShortWrite}} {
		if _, err := leadrecord.NewWriter(&sink{err: c.err}, header()); err != c.want {
			t.Errorf("header: error %v, want %v", err, c.want)
		}
		s := &sink{left: 2, err: c.err}
		w, err := leadrecord.NewWriter(s, header())
		if err != nil {
			t.Fatal(err)
		}
		if err := w.Append(snap); err != nil || s.calls != 2 {
			t.Fatalf("a record took %d calls, error %v", s.calls-1, err)
		}
		for range 2 {
			if err := w.Append(snap); err != c.want {
				t.Errorf("record: error %v, want %v", err, c.want)
			}
		}
		if s.calls != 3 {
			t.Errorf("%d calls: the writer went on after an error", s.calls)
		}
	}
}

// FuzzReader reads arbitrary bytes as they are and with right checksums. The
// Reader never panics and ends with one of its errors, and what it returns is
// exactly what the Writer makes of it, so a segment has one form only.
func FuzzReader(f *testing.F) {
	b := segment(f, header(), sample()...)
	f.Add([]byte{})
	f.Add(b)
	f.Add(b[:len(b)-1])
	f.Add(append(segment(f, header()), raw(0, wire.TypeSnapshot, math.MaxUint32, nil)...))
	f.Add(append(segment(f, header()), raw(math.MaxUint64, wire.TypeSnapshot, 8, make([]byte, 8))...))
	f.Add(append(bytes.Clone(b), make([]byte, 64)...))
	f.Add(make([]byte, 64))
	f.Add(segment(f, header(), rec(0, wire.TypeSnapshot, strings.Repeat("x", 200))))
	f.Fuzz(func(t *testing.T, data []byte) {
		// The third and fourth forms end the repaired bytes in zeros, as a
		// power loss may: after them, and over their last bytes.
		m := mend(data)
		z := append(bytes.Clone(m), make([]byte, 1+len(data)%64)...)
		over := bytes.Clone(m)
		clear(over[len(over)-min(len(over), 1+len(data)%64):])
		if rd, recs, err := read(bytes.NewReader(m)); rd != nil && err == io.EOF && !rd.CutOff() {
			zrd, zrecs, zerr := read(bytes.NewReader(z))
			if zerr != io.EOF || !zrd.CutOff() || !reflect.DeepEqual(zrecs, recs) {
				t.Fatalf("zeros after a whole segment: %d records of %d, error %v", len(zrecs), len(recs), zerr)
			}
		}
		for _, b := range [][]byte{data, m, z, over} {
			rd, recs, err := read(bytes.NewReader(b))
			if err != io.EOF && !errors.Is(err, leadrecord.ErrDamaged) && (rd != nil || !errors.Is(err, leadrecord.ErrVersion)) {
				t.Fatalf("error %v", err)
			}
			if rd == nil {
				continue
			}
			again := segment(t, rd.Header(), recs...)
			if !bytes.HasPrefix(b, again) {
				t.Fatalf("read %x, which writes as %x", b, again)
			}
			if err == io.EOF && rd.CutOff() == (len(again) == len(b)) {
				t.Fatalf("CutOff %v after %d of %d bytes", rd.CutOff(), len(again), len(b))
			}
			if _, next := rd.Next(); next != err {
				t.Fatalf("the reader went on after %v: %v", err, next)
			}
		}
	})
}
