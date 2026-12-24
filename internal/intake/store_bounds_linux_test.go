//go:build linux

package intake

import (
	"errors"
	"fmt"
	"os"
	"runtime"
	"strings"
	"testing"
	"time"

	"ataniq/internal/intake/verify"
)

// largeRecordText is the text of a verification record of the tip whose one
// gate has an argument of 3/4 of maxRecordBytes. It is made in a folder of its
// own, so that the folder under test holds exactly the records a test writes.
// The text has the marker "duration_ms": 1500, for a test to change.
func largeRecordText(t *testing.T, tip string) string {
	t.Helper()
	s, dir := newTestStore(t)
	gates := []verify.Gate{{Name: "test", Argv: []string{"make", strings.Repeat("x", maxRecordBytes/4*3)}}}
	res := passResult(tip)
	res.PlanDigest = verify.PlanDigest(gates)
	if _, err := s.PutVerification(testProject, res, gates); err != nil {
		t.Fatal(err)
	}
	text, err := os.ReadFile(only(t, dir, ".json"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(text), `"duration_ms": 1500`) {
		t.Fatalf("the record has no duration to change:\n%.300s", text)
	}
	return string(text)
}

// TestLookupsKeepFewRecords: a lookup holds a number of records that does not
// depend on the folder. The folder has 32 records of one tip, each of 3/4 of
// the largest record, which is 24 MiB all held; the lookups hold at most three
// and so stay far under the bound of 8 MiB. The heap is read, after a garbage
// collection, right before the walk and at its last record, where a lookup that
// keeps every match holds them all. The records that come back are the right
// ones and the number is that of all of them.
func TestLookupsKeepFewRecords(t *testing.T) {
	const (
		count = 32
		bound = 8 << 20
	)
	tip := idOf('a')
	text := largeRecordText(t, tip)
	s, dir := newTestStore(t)
	for i := 0; i < count; i++ {
		rec := strings.Replace(text, `"duration_ms": 1500`, fmt.Sprintf(`"duration_ms": %d`, 100+i), 1)
		writeRecord(t, dir, fmt.Sprintf("20300101T0000%02d.000000000Z", i), "verification", rec)
	}
	if got := len(mustReadDir(t, dir)); got != count {
		t.Fatalf("the folder has %d files, want %d", got, count)
	}

	heap := func() uint64 {
		runtime.GC()
		var m runtime.MemStats
		runtime.ReadMemStats(&m)
		return m.HeapAlloc
	}
	// walk runs one lookup and returns the heap before it and at its last
	// record. run gives its keep, which says yes to all.
	walk := func(t *testing.T, run func(keep func(VerificationRecord) bool)) (first, last uint64) {
		t.Helper()
		seen := 0
		first = heap()
		run(func(VerificationRecord) bool {
			seen++
			if seen == count {
				last = heap()
			}
			return true
		})
		if seen != count {
			t.Fatalf("keep was called %d times, want %d: every record is read", seen, count)
		}
		return first, last
	}
	within := func(t *testing.T, first, last uint64) {
		t.Helper()
		// No subtraction: the values are unsigned and last may be the smaller.
		if last > first+bound {
			t.Errorf("the heap grew from %d to %d bytes during the walk: more than %d", first, last, bound)
		}
	}
	durations := func(recs []VerificationRecord) []int64 {
		var out []int64
		for _, r := range recs {
			out = append(out, r.DurationMS)
		}
		return out
	}

	t.Run("firstVerification", func(t *testing.T) {
		var rec VerificationRecord
		var ok bool
		var err error
		first, last := walk(t, func(keep func(VerificationRecord) bool) {
			rec, ok, err = s.firstVerification(keep)
		})
		within(t, first, last)
		if err != nil || !ok || rec.DurationMS != 100 {
			t.Errorf("duration %d, %v, %v, want the oldest record, with the duration 100", rec.DurationMS, ok, err)
		}
	})
	for _, max := range []int{1, 3} {
		t.Run(fmt.Sprintf("lastVerifications of %d", max), func(t *testing.T) {
			var recs []VerificationRecord
			var n int
			var err error
			first, last := walk(t, func(keep func(VerificationRecord) bool) {
				recs, n, err = s.lastVerifications(max, keep)
			})
			within(t, first, last)
			want := []int64{131}
			if max == 3 {
				want = []int64{129, 130, 131}
			}
			if got := durations(recs); err != nil || n != count || fmt.Sprint(got) != fmt.Sprint(want) {
				t.Errorf("durations %v, %d records, %v; want %v and %d", got, n, err, want, count)
			}
		})
	}
	t.Run("LastVerifications", func(t *testing.T) {
		recs, n, err := s.LastVerifications(testProject, tip, 2)
		if got := durations(recs); err != nil || n != count || fmt.Sprint(got) != "[130 131]" {
			t.Errorf("durations %v, %d records, %v; want [130 131] and %d", got, n, err, count)
		}
	})
}

// TestLastVerifications: the newest records of a project for a tip, oldest
// first, with the number of all of them, and no record after an error.
func TestLastVerifications(t *testing.T) {
	s, dir := newTestStore(t)
	tipA, tipB := idOf('a'), idOf('b')
	put := func(project, tip string, pass bool, ms int) {
		t.Helper()
		res := passResult(tip)
		if !pass {
			res = failResult(tip)
		}
		res.Duration = time.Duration(ms) * time.Millisecond
		if _, err := s.PutVerification(project, res, testGates); err != nil {
			t.Fatal(err)
		}
	}
	put(testProject, tipA, true, 1)
	put("other", tipA, true, 2)
	put(testProject, tipB, true, 3)
	put(testProject, tipA, false, 4)
	put(testProject, tipA, true, 5)
	ver, err := s.PutVerification(testProject, passResult(tipA), testGates)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.putIntake(sampleIntake(ver)); err != nil {
		t.Fatal(err)
	}
	put(testProject, tipA, true, 6)

	ms := func(recs []VerificationRecord) string {
		var out []string
		for _, r := range recs {
			out = append(out, fmt.Sprint(r.DurationMS))
		}
		return strings.Join(out, ",")
	}
	for _, tc := range []struct {
		max  int
		want string
	}{
		// The record that has no duration of its own has 1500, and is
		// between 5 and 6.
		{2, "1500,6"},
		{10, "1,4,5,1500,6"},
		{1, "6"},
		{0, ""},
	} {
		recs, n, err := s.LastVerifications(testProject, tipA, tc.max)
		if err != nil || n != 5 || ms(recs) != tc.want {
			t.Errorf("max %d: durations %q, %d records, %v; want %q and 5", tc.max, ms(recs), n, err, tc.want)
		}
	}
	if recs, n, err := s.LastVerifications("other", tipA, 3); err != nil || n != 1 || ms(recs) != "2" {
		t.Errorf("another project: %q, %d, %v", ms(recs), n, err)
	}
	if recs, n, err := s.LastVerifications(testProject, idOf('c'), 3); err != nil || n != 0 || len(recs) != 0 {
		t.Errorf("a tip without records: %d records, %d, %v", len(recs), n, err)
	}
	if recs, n, err := s.LastVerifications(testProject, tipA, -1); err == nil || len(recs) != 0 || n != 0 {
		t.Errorf("a negative max: %d records, %d, %v, want an error", len(recs), n, err)
	}

	// A record that cannot be read stops the lookup, of whatever tip it is.
	name := writeRecord(t, dir, "20300101T000000.000000000Z", "verification", "{broken")
	recs, n, err := s.LastVerifications(testProject, tipB, 3)
	if !errors.Is(err, ErrStore) || !strings.Contains(err.Error(), name) || len(recs) != 0 || n != 0 {
		t.Errorf("a malformed record of another tip: %d records, %d, %v; want an ErrStore that names %s and no record", len(recs), n, err, name)
	}
}

// TestFirstVerificationReadsPastTheMatch: a record that cannot be read stops
// the lookup although a match came before it, and gives no record.
func TestFirstVerificationReadsPastTheMatch(t *testing.T) {
	s, dir := newTestStore(t)
	tip := idOf('a')
	if _, err := s.PutVerification(testProject, passResult(tip), testGates); err != nil {
		t.Fatal(err)
	}
	if rec, ok, err := s.firstVerification(func(v VerificationRecord) bool { return v.Tip == tip }); err != nil || !ok || rec.Tip != tip {
		t.Fatalf("the match alone: %v, %v", ok, err)
	}
	name := writeRecord(t, dir, "20300101T000000.000000000Z", "verification", "{broken")
	rec, ok, err := s.firstVerification(func(v VerificationRecord) bool { return v.Tip == tip })
	if !errors.Is(err, ErrStore) || !strings.Contains(err.Error(), name) || ok || rec.Tip != "" {
		t.Errorf("%+v, %v, %v; want an ErrStore that names %s and no record", rec, ok, err, name)
	}
}

// TestNewestVerificationCounts: the refusal for a newest record that is no
// pass counts the records of the project for the tip and no others.
func TestNewestVerificationCounts(t *testing.T) {
	s, _ := newTestStore(t)
	tip := idOf('a')
	for _, p := range []struct {
		project string
		res     verify.Result
	}{
		{testProject, passResult(tip)},
		{"other", passResult(tip)},
		{testProject, failResult(tip)},
	} {
		if _, err := s.PutVerification(p.project, p.res, testGates); err != nil {
			t.Fatal(err)
		}
	}
	_, err := NewestVerification(s, testProject, &Review{Tip: tip})
	if !errors.Is(err, ErrNotVerified) || !strings.Contains(err.Error(), "the newest of 2 record(s) for tip "+tip+" is not a clean pass") {
		t.Errorf("%v, want ErrNotVerified that says the newest of 2 record(s)", err)
	}
	if _, err := NewestVerification(s, "third", &Review{Tip: tip}); !errors.Is(err, ErrNotVerified) || !strings.Contains(err.Error(), "no verification record for tip "+tip) {
		t.Errorf("a project without records: %v", err)
	}
}
