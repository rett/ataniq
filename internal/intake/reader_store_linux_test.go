//go:build linux

package intake

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

// dirWithMode makes a folder with exactly this mode, setgid bit included.
func dirWithMode(t *testing.T, mode uint32) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "records")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	setMode(t, dir, mode)
	return dir
}

// setMode sets the mode and requires that the system kept all of it.
func setMode(t *testing.T, path string, mode uint32) {
	t.Helper()
	if err := unix.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
	if st := statOf(t, path); st.Mode&0o7777 != mode {
		t.Fatalf("%s has mode %04o, want %04o", path, st.Mode&0o7777, mode)
	}
}

func statOf(t *testing.T, path string) unix.Stat_t {
	t.Helper()
	var st unix.Stat_t
	if err := unix.Lstat(path, &st); err != nil {
		t.Fatal(err)
	}
	return st
}

// otherGroup gives the folder a group of this process that is not the one a
// new file gets by itself, so that a test can tell the two apart. Without such
// a group the folder keeps its own.
func otherGroup(t *testing.T, dir string) {
	t.Helper()
	groups, err := os.Getgroups()
	if err != nil {
		t.Fatal(err)
	}
	for _, g := range groups {
		if g != os.Getegid() && os.Chown(dir, -1, g) == nil {
			return
		}
	}
	t.Log("no second group: the group of a record is the one of the process")
}

// newReadersStore makes a folder in the readers' form and opens it for writing.
func newReadersStore(t *testing.T) (*Store, string) {
	t.Helper()
	dir := dirWithMode(t, readersFolderMode)
	s, err := OpenStoreForReaders(dir)
	if err != nil {
		t.Fatalf("OpenStoreForReaders: %v", err)
	}
	t.Cleanup(func() { s.Close() })
	return s, dir
}

// openReadOnly opens the folder of this account as a reader does.
func openReadOnly(t *testing.T, dir string) *Store {
	t.Helper()
	s, err := OpenStoreReadOnly(dir, uint32(os.Geteuid()))
	if err != nil {
		t.Fatalf("OpenStoreReadOnly: %v", err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

// sampleIntake is a well-formed intake record that holds ver.
func sampleIntake(ver VerificationRecord) IntakeRecord {
	return IntakeRecord{Version: recordVersion, Time: testNow, Project: testProject,
		TargetRef: upstreamRef, TipRef: leadRef, Base: idOf('c'), Tip: ver.Tip,
		ReviewDigest: strings.Repeat("d", 64), Verification: ver}
}

// TestOpenStoreReadersFolder: in the readers' form a record can be read by the
// folder's group and the raw output cannot, whatever the umask. The two forms
// of a folder are not taken for each other, and the owner's form keeps its
// modes.
func TestOpenStoreReadersFolder(t *testing.T) {
	// fill writes one record of each kind and requires these modes and the
	// folder's group.
	fill := func(t *testing.T, s *Store, dir string, record uint32) {
		t.Helper()
		ver, err := s.PutVerification(testProject, passResult(idOf('a')), testGates)
		if err != nil {
			t.Fatal(err)
		}
		if err := s.putIntake(sampleIntake(ver)); err != nil {
			t.Fatal(err)
		}
		names := mustReadDir(t, dir)
		if len(names) != 3 {
			t.Fatalf("files %q, want two records and an output", names)
		}
		group := statOf(t, dir).Gid
		for _, n := range names {
			want := record
			if strings.HasSuffix(n, ".out") {
				want = 0o600
			}
			if st := statOf(t, filepath.Join(dir, n)); st.Mode&0o7777 != want || st.Gid != group {
				t.Errorf("%s has mode %04o and group %d, want %04o and %d", n, st.Mode&0o7777, st.Gid, want, group)
			}
		}
	}
	for _, umask := range []int{0, 0o022, 0o077, 0o777} {
		t.Run(fmt.Sprintf("umask %04o", umask), func(t *testing.T) {
			dir := dirWithMode(t, 0o700)
			otherGroup(t, dir)
			setMode(t, dir, 0o2750)
			owner := dirWithMode(t, 0o700)
			s, err := OpenStoreForReaders(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			own := openTestStore(t, owner)
			old := unix.Umask(umask)
			defer unix.Umask(old)
			fill(t, s, dir, 0o640)
			fill(t, own, owner, 0o600)
			for name, st := range map[string]*Store{"the writer": s, "a reader": openReadOnly(t, dir)} {
				vers, err := st.Verifications(idOf('a'))
				if err != nil || len(vers) != 1 || !vers[0].passing() {
					t.Errorf("%s: %v, verification records %+v", name, err, vers)
				}
				if ins, err := st.Intakes(); err != nil || len(ins) != 1 || ins[0].Tip != idOf('a') {
					t.Errorf("%s: %v, intake records %+v", name, err, ins)
				}
			}
		})
	}

	if s, err := OpenStore(dirWithMode(t, 0o2750)); !errors.Is(err, ErrStore) || !strings.Contains(err.Error(), "mode 2750, not 0700") {
		t.Errorf("OpenStore of a readers' folder: %v, %v", s, err)
	}
	for _, mode := range []uint32{0o700, 0o750, 0o2700, 0o2770, 0o2755, 0o3750} {
		s, err := OpenStoreForReaders(dirWithMode(t, mode))
		if !errors.Is(err, ErrStore) || !strings.Contains(err.Error(), fmt.Sprintf("mode %04o, not 2750", mode)) {
			t.Errorf("OpenStoreForReaders of mode %04o: %v, %v", mode, s, err)
		}
	}
}

// TestOpenStoreReadOnlyRefusals: another owner, another mode, a symlink and a
// path that is not absolute.
func TestOpenStoreReadOnlyRefusals(t *testing.T) {
	me := uint32(os.Geteuid())
	good := dirWithMode(t, 0o2750)
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(good, link); err != nil {
		t.Fatal(err)
	}
	type refusal struct {
		dir   string
		owner uint32
		word  string
	}
	cases := map[string]refusal{
		"another owner": {good, me + 1, fmt.Sprintf("owned by the user id %d, not %d", me, me+1)},
		"a symlink":     {link, me, "beneath"},
		"relative":      {"records", me, "absolute"},
		"not clean":     {good + "/.", me, "clean"},
		"missing":       {good + "-missing", me, "no such file"},
	}
	for _, mode := range []uint32{0o700, 0o750, 0o2770, 0o2755} {
		name := fmt.Sprintf("mode %04o", mode)
		cases[name] = refusal{dirWithMode(t, mode), me, name + ", not 2750"}
	}
	for name, c := range cases {
		if s, err := OpenStoreReadOnly(c.dir, c.owner); !errors.Is(err, ErrStore) || !strings.Contains(err.Error(), c.word) {
			t.Errorf("%s: %v, %v, want an ErrStore that says %q", name, s, err, c.word)
		}
	}
	openReadOnly(t, good)
}

// TestReadOnlyStoreWritesNothing: a read-only Store refuses both writes, also
// for the owner of the folder, and does not wait for the lock to say so. It
// reads while another Store holds the lock.
func TestReadOnlyStoreWritesNothing(t *testing.T) {
	w, dir := newReadersStore(t)
	ver, err := w.PutVerification(testProject, passResult(idOf('a')), testGates)
	if err != nil {
		t.Fatal(err)
	}
	ro := openReadOnly(t, dir)
	before := mustReadDir(t, dir)
	refused := func(when string) {
		t.Helper()
		_, err := ro.PutVerification(testProject, passResult(idOf('b')), testGates)
		for what, err := range map[string]error{"PutVerification": err, "putIntake": ro.putIntake(sampleIntake(ver))} {
			if !errors.Is(err, ErrStore) || !strings.Contains(err.Error(), "read-only") {
				t.Errorf("%s, %s: %v, want an ErrStore that says read-only", when, what, err)
			}
		}
		if after := mustReadDir(t, dir); !slices.Equal(after, before) {
			t.Errorf("%s: files %q, want %q", when, after, before)
		}
	}
	refused("the lock is free")
	unlock, err := w.lock()
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	within(t, "a read-only Store while the lock is held", func() {
		refused("the lock is held")
		if vers, err := ro.Verifications(idOf('a')); err != nil || len(vers) != 1 {
			t.Errorf("reading while the lock is held: %v, %+v", err, vers)
		}
	})
}
