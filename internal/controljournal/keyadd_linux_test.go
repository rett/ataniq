package controljournal

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"testing"
)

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
