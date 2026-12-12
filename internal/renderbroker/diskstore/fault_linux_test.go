package diskstore

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

var errInjected = errors.New("injected disk failure")

// crashed ends a simulated process at a step of a save.
type crashed struct{ point string }

// faultPair is a committed domain and the next one a save writes over it,
// changing one envelope and adding an output.
func faultPair(t *testing.T) (old, next []byte) {
	old = domainBytes(t, map[string]string{
		"renv-a": entry(1, map[string]string{"out": b64("first output")}),
		"renv-b": entry(1, map[string]string{"out": b64("kept output")}),
	})
	next = domainBytes(t, map[string]string{
		"renv-a": entry(2, map[string]string{"out": b64("first output"), "more": b64("second output")}),
		"renv-b": entry(1, map[string]string{"out": b64("kept output")}),
		"renv-c": entry(1, nil),
	})
	return old, next
}

// savePoints lists the steps a save of next over old passes, in order.
func savePoints(t *testing.T) []string {
	t.Helper()
	old, next := faultPair(t)
	s := openStore(t, stateDir(t))
	if err := s.SaveStore(old); err != nil {
		t.Fatal(err)
	}
	var points []string
	s.d.step = func(p string) error { points = append(points, p); return nil }
	if err := s.SaveStore(next); err != nil {
		t.Fatal(err)
	}
	return points
}

// After a failed fsync the store refuses every later save and load until it
// is opened again; the next process reads the old domain whole.
func TestDiskFailedFsync(t *testing.T) {
	for _, point := range []string{"fsync output", "fsync envelope", "fsync root", "fsync-dir envelopes", "fsync-dir ."} {
		t.Run(point, func(t *testing.T) {
			dir := stateDir(t)
			old, next := faultPair(t)
			s := openStore(t, dir)
			if err := s.SaveStore(old); err != nil {
				t.Fatal(err)
			}
			s.d.step = func(p string) error {
				if p == point {
					return errInjected
				}
				return nil
			}
			err := s.SaveStore(next)
			if !errors.Is(err, ErrBroken) || !errors.Is(err, errInjected) {
				t.Fatalf("save: %v", err)
			}
			checkLatched(t, s, old)
			s.Close()
			s = openStore(t, dir)
			got := mustLoad(t, s)
			// The root's rename already happened when the folder's sync
			// failed: either domain is whole, nothing in between.
			want := old
			if point == "fsync-dir ." {
				want = next
			}
			if !bytes.Equal(got, want) {
				t.Fatalf("reopened after %s: %s", point, got)
			}
		})
	}
}

// checkLatched checks a write after the latch: every save and load is
// refused, also a save of the domain the disk holds.
func checkLatched(t *testing.T, s *Store, old []byte) {
	t.Helper()
	s.d.step = nil
	if err := s.SaveStore(old); !errors.Is(err, ErrBroken) {
		t.Fatalf("save after the latch: %v", err)
	}
	if _, err := s.LoadStore(); !errors.Is(err, ErrBroken) {
		t.Fatalf("load after the latch: %v", err)
	}
	if err := s.SaveStore([]byte("{")); !errors.Is(err, ErrBroken) {
		t.Fatalf("refused input after the latch: %v", err)
	}
}

func TestDiskWriteAfterLatch(t *testing.T) {
	dir := stateDir(t)
	old, next := faultPair(t)
	s := openStore(t, dir)
	if err := s.SaveStore(old); err != nil {
		t.Fatal(err)
	}
	s.d.step = func(p string) error {
		if p == "write envelope" {
			return errInjected
		}
		return nil
	}
	if err := s.SaveStore(next); !errors.Is(err, ErrBroken) {
		t.Fatalf("save: %v", err)
	}
	checkLatched(t, s, old)
	// The latch holds across any number of calls, and ends only with a new
	// open.
	for range 3 {
		if err := s.SaveStore(next); !errors.Is(err, ErrBroken) {
			t.Fatalf("save: %v", err)
		}
	}
	s.Close()
	s = openStore(t, dir)
	if err := s.SaveStore(next); err != nil {
		t.Fatalf("save after reopening: %v", err)
	}
	if !bytes.Equal(mustLoad(t, s), next) {
		t.Fatal("load after reopening")
	}
}

// A rename that does not happen leaves new envelope and output files beside
// the old root: the old domain still reads whole, the next open removes the
// temporary files and the next save the files no root names.
func TestDiskTornRename(t *testing.T) {
	for _, point := range []string{"rename output", "rename envelope", "rename root"} {
		t.Run(point, func(t *testing.T) {
			dir := stateDir(t)
			domain := filepath.Join(dir, "store")
			old, next := faultPair(t)
			s := openStore(t, dir)
			if err := s.SaveStore(old); err != nil {
				t.Fatal(err)
			}
			s.d.step = func(p string) error {
				if p == point {
					return errInjected
				}
				return nil
			}
			if err := s.SaveStore(next); !errors.Is(err, ErrBroken) {
				t.Fatalf("save: %v", err)
			}
			checkLatched(t, s, old)
			s.Close()
			s = openStore(t, dir)
			if !bytes.Equal(mustLoad(t, s), old) {
				t.Fatal("the old domain does not read whole")
			}
			for _, sub := range []string{".", "envelopes", "outputs"} {
				for _, name := range list(t, filepath.Join(domain, sub)) {
					if strings.HasPrefix(name, tmpPrefix) {
						t.Fatalf("temporary file %s/%s survived an open", sub, name)
					}
				}
			}
			if err := s.SaveStore(old); err != nil {
				t.Fatal(err)
			}
			if n := len(list(t, filepath.Join(domain, "envelopes"))); n != 2 {
				t.Fatalf("%d envelope files, want 2", n)
			}
			if n := len(list(t, filepath.Join(domain, "outputs"))); n != 2 {
				t.Fatalf("%d output files, want 2", n)
			}
		})
	}
}

// Every step of a save, failed or ended by a crash there: the store breaks,
// and the next process reads the old domain or the new one, whole, and can
// write again.
func TestDiskFaultSweep(t *testing.T) {
	points := savePoints(t)
	if len(points) < 15 {
		t.Fatalf("a save passes only %d steps: %v", len(points), points)
	}
	commit := -1
	for i, p := range points {
		if p == "rename root" {
			commit = i
		}
	}
	for _, crash := range []bool{false, true} {
		for k, point := range points {
			t.Run(fmt.Sprintf("crash=%v/%02d-%s", crash, k, point), func(t *testing.T) {
				dir := stateDir(t)
				old, next := faultPair(t)
				s := openStore(t, dir)
				if err := s.SaveStore(old); err != nil {
					t.Fatal(err)
				}
				n := 0
				s.d.step = func(p string) error {
					defer func() { n++ }()
					if n != k {
						return nil
					}
					if crash {
						panic(crashed{p})
					}
					return errInjected
				}
				err := func() (err error) {
					defer func() {
						if r := recover(); r != nil {
							if _, ok := r.(crashed); !ok {
								panic(r)
							}
							err = errInjected
						}
					}()
					return s.SaveStore(next)
				}()
				cleanup := strings.HasPrefix(point, "unlink ")
				switch {
				case cleanup && !crash && err != nil:
					t.Fatalf("a failed removal after the commit failed the save: %v", err)
				case !cleanup && err == nil:
					t.Fatal("the save did not fail")
				case !cleanup && !crash && !errors.Is(err, ErrBroken):
					t.Fatalf("save: %v, want ErrBroken", err)
				}
				// The process ends; the next one opens the folder.
				s.d.close()
				s = openStore(t, dir)
				got := mustLoad(t, s)
				want := old
				if k > commit {
					want = next
				}
				if !bytes.Equal(got, want) {
					t.Fatalf("after step %d (%s) the domain reads\n%s", k, point, got)
				}
				if err := s.SaveStore(next); err != nil {
					t.Fatal(err)
				}
				if !bytes.Equal(mustLoad(t, s), next) {
					t.Fatal("the next save")
				}
			})
		}
	}
}

// openPoints lists the folder syncs an open of kind passes in the state
// folder dir: the parent of each folder it makes, made now or before, so a
// folder made by an open that failed its sync is made durable by the next.
func openPoints(dir, kind string) []string {
	points := []string{"fsync-parent " + dir + "/" + kind, "fsync-parent envelopes"}
	if kind == kindStore {
		points = append(points, "fsync-parent outputs")
	}
	return points
}

// TestDiskOpenSyncsParents: an open syncs the parent of each folder it
// makes, so a new store or witness folder and its subfolders are durable
// before the open returns; the second open of the same folders syncs them
// again.
func TestDiskOpenSyncsParents(t *testing.T) {
	for _, kind := range []string{kindStore, kindWitness} {
		t.Run(kind, func(t *testing.T) {
			dir := stateDir(t)
			for _, round := range []string{"new", "existing"} {
				var points []string
				d, err := openDomain(dir, kind, nil, func(p string) error { points = append(points, p); return nil })
				if err != nil {
					t.Fatalf("%s: %v", round, err)
				}
				d.close()
				if want := openPoints(dir, kind); !slices.Equal(points, want) {
					t.Fatalf("%s folders: steps %q, want %q", round, points, want)
				}
			}
		})
	}
}

// TestDiskOpenFailedParentSync: a failed sync of a parent folder refuses
// the open and holds no lock; the next open makes the folder durable and
// opens it.
func TestDiskOpenFailedParentSync(t *testing.T) {
	for _, kind := range []string{kindStore, kindWitness} {
		for _, point := range openPoints("STATE", kind) {
			t.Run(kind+"/"+point, func(t *testing.T) {
				dir := stateDir(t)
				point = strings.Replace(point, "STATE", dir, 1)
				d, err := openDomain(dir, kind, nil, func(p string) error {
					if p == point {
						return errInjected
					}
					return nil
				})
				if !errors.Is(err, errInjected) || d != nil {
					t.Fatalf("open: %v", err)
				}
				var synced []string
				d, err = openDomain(dir, kind, nil, func(p string) error { synced = append(synced, p); return nil })
				if err != nil {
					t.Fatalf("open after the failed sync: %v", err)
				}
				defer d.close()
				if !slices.Contains(synced, point) {
					t.Fatalf("the next open did not sync %s: %q", point, synced)
				}
				if fi, err := os.Lstat(filepath.Join(dir, kind)); err != nil || fi.Mode() != os.ModeDir|0o700 {
					t.Fatalf("domain folder: %v", err)
				}
			})
		}
	}
}
