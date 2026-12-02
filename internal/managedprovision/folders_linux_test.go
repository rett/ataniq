//go:build linux

package managedprovision

import (
	"errors"
	"os"
	"reflect"
	"sort"
	"syscall"
	"testing"

	"ataniq/internal/leadsandbox/safefile"
)

// folderArea opens a temporary folder by handle, with the messages recorded.
func folderArea(t *testing.T) (*Area, string, *[]string) {
	t.Helper()
	dir := t.TempDir()
	root, err := safefile.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { root.Close() })
	var log []string
	return &Area{Root: root, Base: dir, Log: func(s string) { log = append(log, s) }}, dir, &log
}

func listing(t *testing.T, dir string) (names []string) {
	t.Helper()
	ents, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range ents {
		names = append(names, e.Name())
	}
	return names
}

func TestManagedFolders(t *testing.T) {
	t.Run("MakesTopDownAndKeeps", func(t *testing.T) {
		a, dir, log := folderArea(t)
		var syncs []string // a seam records the syncs
		old := syncFolder
		syncFolder = func(r *safefile.Root, rel string) error { syncs = append(syncs, rel); return old(r, rel) }
		t.Cleanup(func() { syncFolder = old })
		if err := MakeFolders(a, []string{"a", "a/b", "c"}); err != nil {
			t.Fatal(err)
		}
		for _, rel := range []string{"a", "a/b", "c"} {
			fi, err := os.Lstat(dir + "/" + rel)
			if err != nil || !fi.IsDir() || fi.Mode().Perm() != 0o700 || fi.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) {
				t.Errorf("%s: %v, %v", rel, fi, err)
			}
		}
		if want := []string{"made folder " + dir + "/a", "made folder " + dir + "/a/b", "made folder " + dir + "/c"}; !reflect.DeepEqual(*log, want) {
			t.Errorf("log = %q, want %q", *log, want)
		}
		sort.Strings(syncs) // each made folder and each parent of one, once each
		if want := []string{".", "a", "a/b", "c"}; !reflect.DeepEqual(syncs, want) {
			t.Errorf("synced %q, want %q", syncs, want)
		}
		*log, syncs = nil, nil
		if err := MakeFolders(a, []string{"a", "a/b", "c"}); err != nil {
			t.Fatal(err)
		}
		if want := []string{"kept folder " + dir + "/a", "kept folder " + dir + "/a/b", "kept folder " + dir + "/c"}; !reflect.DeepEqual(*log, want) || len(syncs) != 0 {
			t.Errorf("second run: log = %q, synced %q", *log, syncs)
		}
		if err := MakeFolders(a, []string{"a/d"}); err != nil { // the parent is there already
			t.Errorf("a folder in an existing parent: %v", err)
		}
		for name, rels := range map[string][]string{
			"dot dot": {"ok", "a/../b"}, "leading dot dot": {"ok", "../x"}, "absolute": {"ok", "/abs"}, "unclean": {"ok", "u//v"},
			"dot": {"ok", "."}, "parent missing": {"ok", "p/q"}, "parent after it": {"ok", "m/n", "m"},
		} {
			b, bdir, _ := folderArea(t)
			if err := MakeFolders(b, rels); !errors.Is(err, ErrInvalid) || len(listing(t, bdir)) != 0 {
				t.Errorf("%s: err = %v, made %q", name, err, listing(t, bdir))
			}
		}
	})

	t.Run("WrongEntryRefused", func(t *testing.T) {
		for name, put := range map[string]func(dir string) error{
			"a regular file":       func(dir string) error { return os.WriteFile(dir+"/a", []byte("x"), 0o600) },
			"a folder of mode 755": func(dir string) error { return os.Mkdir(dir+"/a", 0o755) },
			"a link to a folder": func(dir string) error {
				return errors.Join(os.Mkdir(dir+"/good", 0o700), os.Symlink("good", dir+"/a"))
			},
		} {
			a, dir, _ := folderArea(t)
			if err := put(dir); err != nil {
				t.Fatal(err)
			}
			before, _ := os.Lstat(dir + "/a")
			names := listing(t, dir)
			if err := MakeFolders(a, []string{"a", "a/b", "c"}); !errors.Is(err, ErrRule) {
				t.Errorf("%s: err = %v, want ErrRule", name, err)
			}
			after, err := os.Lstat(dir + "/a")
			if err != nil || !os.SameFile(before, after) || before.Mode() != after.Mode() || !reflect.DeepEqual(listing(t, dir), names) {
				t.Errorf("%s: the entry changed, or something after it was made", name)
			}
		}
	})

	t.Run("LinkInAParentRefused", func(t *testing.T) {
		a, dir, _ := folderArea(t)
		if err := errors.Join(os.Mkdir(dir+"/target", 0o700), os.Symlink("target", dir+"/x")); err != nil {
			t.Fatal(err)
		}
		for _, rels := range [][]string{{"x/y"}, {"x", "x/y"}} {
			if err := MakeFolders(a, rels); err == nil || len(listing(t, dir+"/target")) != 0 {
				t.Errorf("%q: err = %v, or the link's target holds something", rels, err)
			}
		}
	})
}
