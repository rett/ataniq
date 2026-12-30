package controljournal

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

func checkOpenKeyAdds(t *testing.T, j *Journal, want ...OpenKeyAdd) {
	t.Helper()
	if got := j.OpenKeyAdds(); !slices.Equal(got, want) {
		t.Fatalf("OpenKeyAdds: %+v, want %+v", got, want)
	}
}

func TestKeyAddAppendOrder(t *testing.T) {
	dir, opts := newDir(t), testOpts()
	j := mustCreate(t, dir, opts)
	refuse := func(reasons ...string) {
		t.Helper()
		before := fileBytes(t, dir)
		for _, reason := range reasons {
			if err := j.Event(keyAddRecord(reason)); !errors.Is(err, ErrInvalid) {
				t.Fatalf("%s: %v", reason, err)
			}
		}
		if !bytes.Equal(before, fileBytes(t, dir)) || !j.Available() {
			t.Fatal("out-of-order event changed or broke the journal")
		}
	}
	refuse("approved", "applied", "void", "expired", "denied", "withdrawn")
	if _, err := os.Lstat(filepath.Join(dir, "key-add.used")); !os.IsNotExist(err) {
		t.Fatal("refused event created the marker")
	}
	for _, reason := range []string{"raised", "approved", "applied"} {
		if err := j.Event(keyAddRecord(reason)); err != nil {
			t.Fatal(err)
		}
		switch reason {
		case "raised":
			refuse("raised", "applied", "void")
		case "approved":
			refuse("raised", "approved", "expired", "denied", "withdrawn")
		}
	}
	all := []string{"raised", "approved", "applied", "void", "expired", "denied", "withdrawn"}
	refuse(all...)
	if err := j.Close(); err != nil {
		t.Fatal(err)
	}
	j = mustOpen(t, dir, opts)
	refuse(all...)
}

// Encode each line independently so even an impossible history is canonical.
func keyAddHistory(t *testing.T, reasons ...string) []byte {
	t.Helper()
	var b bytes.Buffer
	b.WriteString(mustEncode(t, sample(KindHeader, 1)))
	b.WriteString(mustEncode(t, sample(KindRun, 2)))
	for i, reason := range reasons {
		r := keyAddRecord(reason)
		r.N = uint64(i + 3)
		b.WriteString(mustEncode(t, r))
	}
	return b.Bytes()
}

func TestKeyAddReplayRejectsBadOrder(t *testing.T) {
	for _, reasons := range [][]string{
		{"approved"}, {"applied"}, {"void"}, {"denied"}, {"expired"}, {"withdrawn"},
		{"raised", "raised"},
		{"raised", "applied"},
		{"raised", "approved", "raised"},
		{"raised", "approved", "approved"},
		{"raised", "approved", "denied"},
		{"raised", "approved", "expired"},
		{"raised", "approved", "withdrawn"},
		{"raised", "denied", "denied"},
		{"raised", "expired", "expired"},
		{"raised", "withdrawn", "withdrawn"},
		{"raised", "approved", "applied", "applied"},
		{"raised", "approved", "void", "void"},
		{"raised", "void", "void"},
		{"raised", "denied", "approved"},
		{"raised", "approved", "applied", "void"},
		{"raised", "approved", "applied", "raised"},
	} {
		t.Run(strings.Join(reasons, "-"), func(t *testing.T) {
			data := keyAddHistory(t, reasons...)
			visited := 0
			err := Replay(bytes.NewReader(data), func(Record) error {
				visited++
				return nil
			})
			// Header, run and all but the last key-add are valid.
			if !errors.Is(err, ErrCorrupt) || visited != len(reasons)+1 {
				t.Errorf("Replay visited %d records, error %v", visited, err)
			}

			dir := newDir(t)
			writeFile(t, dir, data)
			if j, err := Open(dir, testOpts()); j != nil || !errors.Is(err, ErrCorrupt) {
				if j != nil {
					_ = j.Close()
				}
				t.Fatalf("Open: %v", err)
			}
			if !bytes.Equal(fileBytes(t, dir), data) {
				t.Fatal("Open changed the corrupt journal")
			}
			if _, err := os.Lstat(filepath.Join(dir, keyAddMarker)); !os.IsNotExist(err) {
				t.Fatalf("marker after failed Open: %v", err)
			}
		})
	}
}

func TestKeyAddReplayHistoricalVoid(t *testing.T) {
	data := keyAddHistory(t, "raised", "void")
	if err := Replay(bytes.NewReader(data), nil); err != nil {
		t.Fatal(err)
	}
	dir := newDir(t)
	writeFile(t, dir, data)
	j := mustOpen(t, dir, testOpts())
	checkOpenKeyAdds(t, j)
	if err := j.Event(keyAddRecord("raised")); !errors.Is(err, ErrInvalid) {
		t.Fatalf("reused voided card: %v", err)
	}
}

func TestOpenKeyAddsEnds(t *testing.T) {
	for _, end := range []string{"applied", "denied", "expired", "withdrawn", "void"} {
		t.Run(end, func(t *testing.T) {
			dir, opts := newDir(t), testOpts()
			j := mustCreate(t, dir, opts)
			appendReason := func(reason string) {
				t.Helper()
				if err := j.Event(keyAddRecord(reason)); err != nil {
					t.Fatal(err)
				}
			}
			restart := func() {
				t.Helper()
				if err := j.Close(); err != nil {
					t.Fatal(err)
				}
				j = mustOpen(t, dir, opts)
			}

			appendReason("raised")
			want := OpenKeyAdd{CardID: "cc-add-1", Reason: "raised", NewKeyID: hex64a[:16],
				CredentialSHA256: hex64a, KeySHA256: hex32a + hex32b}
			checkOpenKeyAdds(t, j, want)
			if end == "applied" || end == "void" {
				appendReason("approved")
				want.Reason = "approved"
				checkOpenKeyAdds(t, j, want)
				// An uncertain key list append leaves no journal end.
				if err := j.Event(keyAddRecord("uncertain")); !errors.Is(err, ErrInvalid) {
					t.Fatalf("uncertain: %v", err)
				}
			}
			if end == "withdrawn" || want.Reason == "approved" {
				restart()
				checkOpenKeyAdds(t, j, want)
			}
			appendReason(end)
			checkOpenKeyAdds(t, j)
			restart()
			checkOpenKeyAdds(t, j)
		})
	}
}

func TestOpenKeyAddsReplayOrder(t *testing.T) {
	dir, opts := newDir(t), testOpts()
	now := testAt
	opts.Now = func() time.Time { return now }
	j := mustCreate(t, dir, opts)
	first, second := keyAddRecord("raised"), keyAddRecord("raised")
	first.CardID = "cc-z"
	second.NewKeyID, second.CredentialSHA256 = hex64b[:16], hex64b
	approve := keyAddRecord("approved")
	approve.CardID = first.CardID
	for _, r := range []Record{first, event(KindClosed, 1), second, approve} {
		now = now.Add(-time.Second)
		if err := j.Event(r); err != nil {
			t.Fatal(err)
		}
	}
	mustAdmit(t, j, "cmd-1", 2)
	want := []OpenKeyAdd{
		{CardID: first.CardID, Reason: "approved", NewKeyID: first.NewKeyID,
			CredentialSHA256: first.CredentialSHA256, KeySHA256: first.KeySHA256},
		{CardID: second.CardID, Reason: "raised", NewKeyID: second.NewKeyID,
			CredentialSHA256: second.CredentialSHA256, KeySHA256: second.KeySHA256},
	}
	checkOpenKeyAdds(t, j, want...)
	j.OpenKeyAdds()[0].Reason = "changed"
	checkOpenKeyAdds(t, j, want...)
	if err := j.Close(); err != nil {
		t.Fatal(err)
	}
	j = mustOpen(t, dir, opts)
	checkOpenKeyAdds(t, j, want...)
	if u := j.Uncertain(); len(u) != 1 || u[0].CommandID != "cmd-1" {
		t.Fatalf("Uncertain: %+v", u)
	}
	end := keyAddRecord("applied")
	end.CardID = first.CardID
	if err := j.Event(end); err != nil {
		t.Fatal(err)
	}
	checkOpenKeyAdds(t, j, want[1])
}

func TestNewestAt(t *testing.T) {
	dir, opts := newDir(t), testOpts()
	now := testAt
	opts.Now = func() time.Time {
		at := now
		now = now.Add(-time.Second)
		return at
	}
	j := mustCreate(t, dir, opts)
	check := func(want time.Time) {
		t.Helper()
		if got := j.NewestAt(); !got.Equal(want) {
			t.Fatalf("NewestAt: %v, want %v", got, want)
		}
	}
	check(testAt) // header later than the first run
	now = testAt.Add(time.Minute)
	if err := j.Event(keyAddRecord("raised")); err != nil {
		t.Fatal(err)
	}
	check(testAt.Add(time.Minute))
	now = testAt.Add(2 * time.Minute)
	mustAdmit(t, j, "cmd-1", 1)
	check(testAt.Add(2 * time.Minute))
	now = testAt.Add(3 * time.Minute)
	mustSettle(t, j, "cmd-1", ResultDone, "", "")
	if err := j.Event(event(KindClosed, 2)); err != nil {
		t.Fatal(err)
	}
	check(testAt.Add(3 * time.Minute))
	if err := j.Close(); err != nil {
		t.Fatal(err)
	}
	j = mustOpen(t, dir, opts)
	check(testAt.Add(3 * time.Minute))
	if err := j.Close(); err != nil {
		t.Fatal(err)
	}
	now = testAt.Add(4 * time.Minute)
	j = mustOpen(t, dir, opts)
	check(testAt.Add(4 * time.Minute)) // new run
}

func TestKeyAddIndexAfterFailedAppend(t *testing.T) {
	dir, opts := newDir(t), testOpts()
	j := mustCreate(t, dir, opts)
	floor := j.NewestAt()
	j.fault = crashAt("append.written")
	if err := j.Event(keyAddRecord("raised")); !errors.Is(err, ErrBroken) {
		t.Fatalf("failed append: %v", err)
	}
	checkOpenKeyAdds(t, j)
	if !j.NewestAt().Equal(floor) {
		t.Fatal("failed append advanced the clock floor")
	}
	if err := j.Close(); err != nil {
		t.Fatal(err)
	}
	// The complete line survived. Only replay can tell.
	opts.Now = func() time.Time { return testAt }
	j = mustOpen(t, dir, opts)
	checkOpenKeyAdds(t, j, OpenKeyAdd{CardID: "cc-add-1", Reason: "raised", NewKeyID: hex64a[:16],
		CredentialSHA256: hex64a, KeySHA256: hex32a + hex32b})
	if !j.NewestAt().Equal(floor.Add(time.Millisecond)) {
		t.Fatal("replay missed the surviving record time")
	}
}

func checkKeyAddMarker(t *testing.T, path string) {
	t.Helper()
	info, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	if !privateOwned(info, false) || info.Size() != 0 {
		t.Fatalf("unsafe or nonempty marker: %v", info)
	}
}

func TestKeyAddMarkerBeforeEveryAppend(t *testing.T) {
	dir := newDir(t)
	j := mustCreate(t, dir, testOpts())
	path := filepath.Join(dir, "key-add.used")
	for _, reason := range []string{"raised", "approved", "applied"} {
		before := fileBytes(t, dir)
		var order []string
		j.s.syncFile = func(f *os.File) error {
			switch f {
			case j.s.file:
				order = append(order, "journal")
			case j.s.dir:
				order = append(order, "directory")
			default:
				order = append(order, f.Name())
			}
			if f != j.s.file && !bytes.Equal(fileBytes(t, dir), before) {
				t.Fatal("journal changed before the marker was durable")
			}
			return f.Sync()
		}
		if err := j.Event(keyAddRecord(reason)); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(order, []string{"key-add.used", "directory", "journal"}) {
			t.Fatalf("%s sync order: %v", reason, order)
		}
		checkKeyAddMarker(t, path)
		if reason == "approved" {
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func TestKeyAddMarkerRefusal(t *testing.T) {
	dir := newDir(t)
	j := mustCreate(t, dir, testOpts())
	path := filepath.Join(dir, "key-add.used")
	before := fileBytes(t, dir)
	raise := keyAddRecord("raised")
	refused := func(want error) {
		t.Helper()
		if err := j.Event(raise); !errors.Is(err, want) {
			t.Fatalf("got %v, want %v", err, want)
		}
		if !bytes.Equal(fileBytes(t, dir), before) || !j.Available() {
			t.Fatal("marker failure changed or broke the journal")
		}
	}
	if err := os.Symlink("missing", path); err != nil {
		t.Fatal(err)
	}
	refused(ErrUnsafe)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	for _, failDir := range []bool{false, true} {
		j.s.syncFile = func(f *os.File) error {
			if (f == j.s.dir) == failDir {
				return syscall.EIO
			}
			return f.Sync()
		}
		refused(syscall.EIO)
		checkKeyAddMarker(t, path)
	}
	j.s.syncFile = (*os.File).Sync
	if err := j.Event(raise); err != nil {
		t.Fatal(err)
	}
}

func TestKeyAddMarkerOnOpen(t *testing.T) {
	dir, opts := newDir(t), testOpts()
	path := filepath.Join(dir, "key-add.used")
	j := mustCreate(t, dir, opts)
	if err := j.Event(event(KindClosed, 1)); err != nil {
		t.Fatal(err)
	}
	if err := j.Event(keyAddRecord("invalid")); !errors.Is(err, ErrInvalid) {
		t.Fatalf("invalid key-add: %v", err)
	}
	if err := j.Close(); err != nil {
		t.Fatal(err)
	}
	j = mustOpen(t, dir, opts)
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		t.Fatalf("marker without a key-add record: %v", err)
	}
	for _, reason := range []string{"raised", "withdrawn"} {
		if err := j.Event(keyAddRecord(reason)); err != nil {
			t.Fatal(err)
		}
	}
	if err := j.Close(); err != nil {
		t.Fatal(err)
	}
	before := fileBytes(t, dir)
	if err := os.WriteFile(path, []byte("occupied"), 0600); err != nil {
		t.Fatal(err)
	}
	if got, err := Open(dir, opts); got != nil || !errors.Is(err, ErrUnsafe) {
		t.Fatalf("open with nonempty marker: %v", err)
	}
	if !bytes.Equal(fileBytes(t, dir), before) {
		t.Fatal("failed open wrote a run")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	mustOpen(t, dir, opts)
	checkKeyAddMarker(t, path)
}
