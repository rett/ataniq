package screen

import (
	"bytes"
	"reflect"
	"strings"
	"testing"
)

const (
	idA = "1111111111111111111111111111111111111111"
	idB = "2222222222222222222222222222222222222222"
	idC = "3333333333333333333333333333333333333333"
)

// readRecords feeds out to a recordReader in pieces of size step (all at
// once when step is 0) and returns what it read.
func readRecords(out []byte, step int) (headers []string, recs []record, err error) {
	r := &recordReader{
		header: func(id string) error { headers = append(headers, id); return nil },
		record: func(rec record) error { recs = append(recs, rec); return nil },
	}
	if step <= 0 {
		step = len(out) + 1
	}
	for len(out) > 0 {
		k := min(step, len(out))
		n, werr := r.Write(out[:k])
		if werr != nil {
			return headers, recs, werr
		}
		if n != k {
			return headers, recs, errBadOutput
		}
		out = out[k:]
	}
	return headers, recs, r.finish()
}

// TestRecordReader: the raw -z output of diff-tree --stdin is read the same
// in any pieces; a path over maxPath is cut and marked; malformed output is
// refused.
func TestRecordReader(t *testing.T) {
	long := strings.Repeat("p", maxPath+10)
	out := []byte(idA + "\x00:000000 100644 " + zeroID + " " + idB + " A\x00dir/new\nname\x00" +
		":100644 000000 " + idB + " " + zeroID + " D\x00old\x00" +
		idC + "\x00:000000 120000 " + zeroID + " " + idA + " A\x00" + long + "\x00")
	wantRecs := []record{
		{oldMode: 0, newMode: modeFile, oldID: zeroID, newID: idB, status: 'A', path: "dir/new\nname"},
		{oldMode: modeFile, newMode: 0, oldID: idB, newID: zeroID, status: 'D', path: "old"},
		{oldMode: 0, newMode: modeLink, oldID: zeroID, newID: idA, status: 'A', path: long[:maxPath+1], long: true},
	}
	for _, step := range []int{0, 1, 2, 7, 64, 4096} {
		h, recs, err := readRecords(out, step)
		if err != nil {
			t.Fatalf("step %d: %v", step, err)
		}
		if !reflect.DeepEqual(h, []string{idA, idC}) || !reflect.DeepEqual(recs, wantRecs) {
			t.Fatalf("step %d: headers %q records %+v", step, h, recs)
		}
	}
	for _, bad := range []string{
		":000000 100644 " + zeroID + " " + idB + " A\x00",               // no path
		":000000 100644 " + zeroID + " " + idB + " A\x00\x00",           // empty path
		":000000 100644 " + zeroID + " " + idB + " A\x00path",           // no end
		":000000 100644 " + zeroID + " " + idB + " M\x00path\x00",       // M with no old mode
		":100644 100644 " + zeroID + " " + idB + " R100\x00path\x00",    // a rename
		":100644 100644 " + zeroID + " " + idB + " X\x00path\x00",       // unknown status
		":100644 10064 " + zeroID + " " + idB + " M\x00path\x00",        // short mode
		":100644 100648 " + zeroID + " " + idB + " M\x00path\x00",       // not octal
		":100644 100644 " + zeroID + " abc M\x00path\x00",               // short id
		"100644 100644 " + zeroID + " " + idB + " M\x00path\x00",        // no colon
		strings.Repeat(":", maxMetaField+1) + "\x00",                    // long field
		":100644 100644 " + zeroID + " " + idB + " M " + "\x00path\x00", // extra part
	} {
		if _, _, err := readRecords([]byte(bad), 0); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}

// FuzzRecordReader: no input makes the reader fail in a way other than an
// error, and the result does not depend on how the input is cut.
func FuzzRecordReader(f *testing.F) {
	f.Add([]byte(idA+"\x00:000000 100644 "+zeroID+" "+idB+" A\x00a/b\x00"), 3)
	f.Add([]byte(":100755 120000 "+idA+" "+idB+" T\x00x\x00"), 1)
	f.Add([]byte(idA+"\x00"+idA+"\x00:100644 000000 "+idB+" "+zeroID+" D\x00d\x00"), 0)
	f.Add([]byte("\x00\x00:"), 2)
	f.Fuzz(func(t *testing.T, data []byte, step int) {
		h1, r1, e1 := readRecords(data, 0)
		h2, r2, e2 := readRecords(data, step%97)
		if (e1 == nil) != (e2 == nil) || !reflect.DeepEqual(h1, h2) || !reflect.DeepEqual(r1, r2) {
			t.Fatalf("whole: %q %+v %v; in pieces of %d: %q %+v %v", h1, r1, e1, step%97, h2, r2, e2)
		}
		for _, rec := range r1 {
			if len(rec.path) > maxPath+1 || rec.path == "" || rec.long != (len(rec.path) > maxPath) {
				t.Fatalf("record %+v", rec)
			}
		}
	})
}

// TestMarkerScanFindsAMarkerAcrossPieces: the search carries bytes from one
// piece to the next, so a marker is found wherever the pieces are cut.
func TestMarkerScanFindsAMarkerAcrossPieces(t *testing.T) {
	c := testConfig()
	c.Markers = append(c.Markers, []byte("second-sample"))
	s, err := New(c)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range []string{sampleMarker, "second-sample"} {
		content := []byte(strings.Repeat("x", 50) + m + strings.Repeat("y", 50))
		for step := 1; step <= len(content); step++ {
			scan := markerScan{s: s}
			for p := content; len(p) > 0; p = p[min(step, len(p)):] {
				scan.write(p[:min(step, len(p))])
			}
			if !scan.found {
				t.Fatalf("%s: not found in pieces of %d", m, step)
			}
			if len(scan.tail) > s.keep {
				t.Fatalf("tail of %d bytes", len(scan.tail))
			}
		}
	}
	clean := []byte(strings.Repeat("exchange-sample-marke", 20))
	for step := 1; step <= len(clean); step++ {
		scan := markerScan{s: s}
		for p := clean; len(p) > 0; p = p[min(step, len(p)):] {
			scan.write(p[:min(step, len(p))])
		}
		if scan.found {
			t.Fatalf("found in pieces of %d", step)
		}
	}
}

// TestBatchReader: the output of cat-file --batch is read in any pieces, and
// a missing object, another type, another size, another id or trailing bytes
// are refused.
func TestBatchReader(t *testing.T) {
	out := idA + " blob 3\nabc\n" + idB + " blob 0\n\n"
	read := func(out string, step int, sizes []int64) ([]string, error) {
		var got []string
		var cur bytes.Buffer
		b := &batchReader{
			want: []string{idA, idB}, sizes: sizes, typ: "blob",
			content: func(_ int, p []byte) error { cur.Write(p); return nil },
			end:     func(int) error { got = append(got, cur.String()); cur.Reset(); return nil },
		}
		for p := []byte(out); len(p) > 0; p = p[min(step, len(p)):] {
			if _, err := b.Write(p[:min(step, len(p))]); err != nil {
				return got, err
			}
		}
		return got, b.finish()
	}
	for step := 1; step <= len(out); step++ {
		got, err := read(out, step, []int64{3, 0})
		if err != nil || !reflect.DeepEqual(got, []string{"abc", ""}) {
			t.Fatalf("step %d: %q %v", step, got, err)
		}
	}
	for _, bad := range []struct {
		out   string
		sizes []int64
	}{
		{idA + " missing\n", nil},
		{idA + " commit 3\nabc\n" + idB + " blob 0\n\n", nil},
		{idA + " blob 3\nabc\n" + idB + " blob 0\n\n", []int64{2, 0}},
		{idB + " blob 3\nabc\n", nil},
		{idA + " blob 3\nabcd\n", nil},
		{idA + " blob 3\nabc\n", nil},
		{out + "x", nil},
		{idA + " blob -3\nabc\n", nil},
		{idA + " blob +3\nabc\n", nil},
	} {
		if _, err := read(bad.out, 5, bad.sizes); err == nil {
			t.Errorf("accepted %q", bad.out)
		}
	}
}

// TestCommitHead: the parents are read from the start of a raw commit, in
// any pieces, and no further than the header.
func TestCommitHead(t *testing.T) {
	raw := "tree " + idA + "\nparent " + idB + "\nparent " + idC + "\nparent " + idB +
		"\nauthor A <a@example.invalid> 1 +0000\n\nparent " + idA + "\n"
	for step := 1; step <= len(raw); step++ {
		var h commitHead
		for p := []byte(raw); len(p) > 0; p = p[min(step, len(p)):] {
			if err := h.write(p[:min(step, len(p))]); err != nil {
				t.Fatal(err)
			}
		}
		if err := h.finish(); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(h.parents, []string{idB, idC, idB}) || len(h.distinct()) != 2 {
			t.Fatalf("step %d: parents %q", step, h.parents)
		}
	}
	for _, bad := range []string{"", "parent " + idA + "\n", "tree abc\n", "tree " + idA + "\nparent xyz\n"} {
		var h commitHead
		err := h.write([]byte(bad))
		if err == nil {
			err = h.finish()
		}
		if err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}
