package leadregistry

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"ataniq/internal/instanceid"
	"ataniq/internal/leadrole"
)

func TestInitManagedInstance(t *testing.T) {
	for _, initial := range []string{"none", "empty"} {
		t.Run(initial, func(t *testing.T) {
			root, err := instanceid.OpenRoot(filepath.Join(t.TempDir(), "state"), true)
			if err != nil {
				t.Fatal(err)
			}
			defer root.Close()
			dir := filepath.Join(root.Name(), DirName)
			wantJournal := "none"
			if initial == "empty" {
				putJournal(t, dir, nil)
				wantJournal = "existing"
			}
			res, err := InitManagedInstanceAt(root, "sample")
			if err != nil || res.Journal != wantJournal || res.Label != "sample" {
				t.Fatalf("first init: %+v, %v", res, err)
			}
			if again, err := InitManagedInstanceAt(root, ""); err != nil || again != res {
				t.Fatalf("second init: %+v, %v; want %+v", again, err, res)
			}
			if initial == "empty" {
				wantUntouched(t, dir, nil, 0600)
			} else if _, err := os.Lstat(filepath.Join(dir, FileName)); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("expected no journal before the first start, got %v", err)
			}

			r, err := OpenManaged(dir, Options{}, v3Pins())
			if err != nil {
				t.Fatal(err)
			}
			if _, err := InitManagedInstanceAt(root, ""); !errors.Is(err, ErrLocked) {
				t.Errorf("init with a running daemon: %v", err)
			}
			if err := r.Close(); err != nil {
				t.Fatal(err)
			}
			h := frozenHeaderOf(t, dir)
			if h.Version != 3 || h.Authority != res.Authority || h.Incarnation != res.Incarnation {
				t.Fatalf("first start wrote header %+v for %+v", h, res.Binding)
			}
			data, mode := fileState(t, dir)
			again, err := InitManagedInstanceAt(root, "")
			if err != nil || again.Identity != res.Identity || again.Journal != "existing" {
				t.Fatalf("init after first start: %+v, %v", again, err)
			}
			wantUntouched(t, dir, data, mode)
		})
	}
}

func TestInitManagedRefusesOtherJournals(t *testing.T) {
	v1, _ := readV1Base(t)
	v2Dir, _ := instanceRegistry(t)
	v2, _ := fileState(t, v2Dir)
	managed := newV3Rig(t)
	for name, data := range map[string][]byte{
		"version 1 with records": v1,
		"version 2 header":       v2,
		"foreign version 3":      managed.journal(),
	} {
		t.Run(name, func(t *testing.T) {
			root, err := instanceid.OpenRoot(filepath.Join(t.TempDir(), "state"), true)
			if err != nil {
				t.Fatal(err)
			}
			defer root.Close()
			dir := filepath.Join(root.Name(), DirName)
			putJournal(t, dir, data)
			if name == "foreign version 3" {
				if _, err := instanceid.InitAt(root, ""); err != nil {
					t.Fatal(err)
				}
				if _, err := InitManagedInstanceAt(root, ""); !errors.Is(err, ErrForeignInstance) {
					t.Fatalf("foreign journal: %v", err)
				}
			} else {
				_, err := InitManagedInstanceAt(root, "")
				if err == nil || !strings.Contains(err.Error(), filepath.Join(dir, FileName)) ||
					!strings.Contains(err.Error(), "managed daemon cannot use") || !strings.Contains(err.Error(), "nothing was changed") {
					t.Fatalf("scratch journal refusal: %v", err)
				}
				for _, file := range []string{instanceid.FileName, instanceid.IncarnationFile} {
					if _, err := os.Lstat(filepath.Join(root.Name(), file)); !errors.Is(err, os.ErrNotExist) {
						t.Fatalf("expected no %s after refusal, got %v", file, err)
					}
				}
			}
			wantUntouched(t, dir, data, 0600)
		})
	}
}

func TestInitBindsLegacyJournal(t *testing.T) {
	data, _ := readV1Base(t)
	dir := writeJournal(t, data)
	if err := os.Chmod(filepath.Dir(dir), 0700); err != nil {
		t.Fatal(err)
	}
	before := openReg(t, dir)
	want := snapshot(t, before)
	before.Close()

	id, err := InitInstance(filepath.Dir(dir), filepath.Base(dir), "sample desk")
	if err != nil {
		t.Fatal(err)
	}
	r := openReg(t, dir)
	if !sameEntries(snapshot(t, r), want) || r.Recovery() != (Recovery{}) {
		t.Fatal("migration changed journal state")
	}
	r.Close()
	path := filepath.Join(dir, FileName)
	bound, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	head, _, _ := bytes.Cut(bound, []byte("\n"))
	if !bytes.Contains(head, []byte(id.Authority)) || !bytes.Contains(head, []byte(id.Incarnation)) || bytes.Contains(bound, []byte(id.Label)) {
		t.Fatal("incorrect binding in migrated journal")
	}
	if again, err := InitInstance(filepath.Dir(dir), filepath.Base(dir), ""); err != nil || again != id {
		t.Fatalf("retry: %+v %v", again, err)
	}
	after, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(bound, after) {
		t.Fatal("retry changed the journal")
	}
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(dir, Options{}); !errors.Is(err, ErrUnbound) {
		t.Fatalf("ordinary open adopted legacy file: %v", err)
	}
}

func TestForeignInstanceRefusedBeforeTailRepair(t *testing.T) {
	root := filepath.Join(t.TempDir(), "state")
	id, err := InitInstance(root, "registry", "")
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, "registry")
	path := filepath.Join(dir, FileName)
	other := filepath.Join(t.TempDir(), "other")
	foreign, err := InitInstance(other, "registry", "")
	if err != nil {
		t.Fatal(err)
	}
	for name, binding := range map[string]instanceid.Binding{
		"authority":   {Authority: foreign.Authority, Incarnation: id.Incarnation},
		"incarnation": {Authority: id.Authority, Incarnation: foreign.Incarnation},
		"copied":      foreign.Binding,
	} {
		t.Run(name, func(t *testing.T) {
			header, _, err := encodeLine(genesis, 0, (&fakeClock{}).Now(), kindHeader, leadrole.Role{}, journalHeader(binding))
			if err != nil {
				t.Fatal(err)
			}
			if name == "copied" {
				header, err = os.ReadFile(filepath.Join(other, "registry", FileName))
				if err != nil {
					t.Fatal(err)
				}
			}
			data := append(header, "partial"...)
			if err := os.WriteFile(path, data, 0600); err != nil {
				t.Fatal(err)
			}
			if _, err := Open(dir, Options{}); !errors.Is(err, ErrForeignInstance) {
				t.Fatalf("open: %v", err)
			}
			if _, err := InitInstance(root, "registry", ""); !errors.Is(err, ErrForeignInstance) {
				t.Fatalf("init: %v", err)
			}
			b, err := os.ReadFile(path)
			if err != nil || !bytes.Equal(b, data) {
				t.Fatal("foreign journal changed")
			}
		})
	}
	if err := os.Remove(filepath.Join(root, instanceid.FileName)); err != nil {
		t.Fatal(err)
	}
	if _, err := InitInstance(root, "registry", ""); !errors.Is(err, instanceid.ErrMissing) {
		t.Fatalf("init after key loss: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(root, instanceid.FileName)); !os.IsNotExist(err) {
		t.Fatal("lost key was replaced")
	}
}

func TestMigrationPreservesCorruptOriginal(t *testing.T) {
	data, _ := readV1Base(t)
	data = append(data, "damaged\n"...)
	dir := writeJournal(t, data)
	if err := os.Chmod(filepath.Dir(dir), 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := InitInstance(filepath.Dir(dir), filepath.Base(dir), ""); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("init: %v", err)
	}
	for _, name := range []string{instanceid.FileName, instanceid.IncarnationFile} {
		if _, err := os.Lstat(filepath.Join(filepath.Dir(dir), name)); !os.IsNotExist(err) {
			t.Fatalf("corrupt legacy journal left %s: %v", name, err)
		}
	}
	got, err := os.ReadFile(filepath.Join(dir, FileName))
	if err != nil || !bytes.Equal(data, got) {
		t.Fatal("original journal changed")
	}
}

func TestMigrationWaitsForClosedJournalAndKeepsTornTail(t *testing.T) {
	root := filepath.Join(t.TempDir(), "state")
	dir := filepath.Join(root, "registry")
	r, err := Open(dir, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := InitInstance(root, "registry", ""); !errors.Is(err, ErrLocked) {
		t.Fatalf("init with writer: %v", err)
	}
	if _, err := instanceid.Load(root); !errors.Is(err, instanceid.ErrMissing) {
		t.Fatalf("init changed locked root: %v", err)
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(filepath.Join(dir, FileName), os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString("torn"); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := InitInstance(root, "registry", ""); err != nil {
		t.Fatal(err)
	}
	r = openReg(t, dir)
	if cut := r.Recovery(); cut.Lines != 1 || cut.Bytes != 4 {
		t.Fatalf("lost tail recovery: %+v", cut)
	}
}

func TestMigrationRetriesWithAnExistingBackup(t *testing.T) {
	data, _ := readV1Base(t)
	dir := writeJournal(t, data)
	root := filepath.Dir(dir)
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	backup := filepath.Join(dir, LegacyFileName)
	old := []byte("a different backup")
	if err := os.WriteFile(backup, old, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := InitInstance(root, filepath.Base(dir), ""); err == nil || !strings.Contains(err.Error(), "existing backup differs") {
		t.Fatalf("backup collision: %v", err)
	}
	for path, want := range map[string][]byte{backup: old, filepath.Join(dir, FileName): data} {
		if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, want) {
			t.Fatalf("collision changed %s: %v", path, err)
		}
	}
	if _, err := instanceid.Load(root); !errors.Is(err, instanceid.ErrMissing) {
		t.Fatalf("collision published identity: %v", err)
	}
	// The backup was published before a crash, but the live file is still v1.
	if err := os.WriteFile(backup, data, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := InitInstance(root, filepath.Base(dir), ""); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(backup); err != nil || !bytes.Equal(got, data) {
		t.Fatal("retry changed the backup")
	}
}
