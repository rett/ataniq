package launcher

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"golang.org/x/sys/unix"

	"ataniq/internal/launcher/brokerwire"
	holderwire "ataniq/internal/leadholder/wire"
)

// mkChain makes a chain of n folders named d below dir, with a file at each
// depth of files (1 is the first folder of the chain), and returns the
// deepest folder.
func mkChain(t testing.TB, dir string, n int, files ...int) string {
	t.Helper()
	at := map[int]bool{}
	for _, f := range files {
		at[f] = true
	}
	p := dir
	for i := 1; i <= n; i++ {
		p = filepath.Join(p, "d")
		if err := os.Mkdir(p, 0o700); err != nil {
			t.Fatal(err)
		}
		if at[i] {
			mustWrite(t, filepath.Join(p, "f"+strconv.Itoa(i)), "at depth "+strconv.Itoa(i))
		}
	}
	return p
}

// mkWide makes the folder name below dir with n subfolders, each holding a
// file.
func mkWide(t testing.TB, dir, name string, n int) {
	t.Helper()
	w := filepath.Join(dir, name)
	if err := os.Mkdir(w, 0o700); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < n; i++ {
		sub := filepath.Join(w, "s"+strconv.Itoa(i))
		if err := os.Mkdir(sub, 0o700); err != nil {
			t.Fatal(err)
		}
		mustWrite(t, filepath.Join(sub, "x"), "wide")
	}
}

func mustWrite(t testing.TB, p, s string) {
	t.Helper()
	if err := os.WriteFile(p, []byte(s), 0o600); err != nil {
		t.Fatal(err)
	}
}

func mustSymlink(t testing.TB, target, p string) {
	t.Helper()
	if err := os.Symlink(target, p); err != nil {
		t.Fatal(err)
	}
}

// countEntries counts every entry at or below the paths, never following a
// link; a path that is not there counts nothing.
func countEntries(t testing.TB, paths ...string) int {
	t.Helper()
	n := 0
	for _, root := range paths {
		err := filepath.WalkDir(root, func(_ string, _ fs.DirEntry, err error) error {
			if err != nil {
				if errors.Is(err, fs.ErrNotExist) {
					return nil
				}
				return err
			}
			n++
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	return n
}

// listing is every path below root with the bytes of its files and the
// targets of its links, for a test that nothing outside a tree changed.
func listing(t testing.TB, root string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(root, func(p string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		switch {
		case e.Type()&fs.ModeSymlink != 0:
			l, err := os.Readlink(p)
			if err != nil {
				return err
			}
			out[p] = "link " + l
		case e.IsDir():
			out[p] = "dir"
		default:
			b, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			out[p] = "file " + string(b)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func gone(t testing.TB, paths ...string) {
	t.Helper()
	for _, p := range paths {
		if _, err := os.Lstat(p); !os.IsNotExist(err) {
			t.Errorf("%s: %v, want gone", p, err)
		}
	}
}

// parentsKept checks the four parents of a launch's folders: there, folders,
// mode 0755.
func parentsKept(t testing.TB, lf *launchFolders) {
	t.Helper()
	inst := filepath.Dir(filepath.Dir(lf.launch))
	for _, p := range []string{filepath.Dir(inst), inst, filepath.Dir(lf.launch), filepath.Dir(lf.hook)} {
		st, err := os.Lstat(p)
		if err != nil || !st.IsDir() || st.Mode().Perm() != 0o755 {
			t.Errorf("parent %s: %v %v", p, st, err)
		}
	}
}

func lowerBudget(t testing.TB, n int) {
	old := removeBudget
	removeBudget = n
	t.Cleanup(func() { removeBudget = old })
}

func TestLaunchFoldersRetire(t *testing.T) {
	made := func(t *testing.T) (*tree, *launchFolders) {
		t.Helper()
		tr, lf, _ := folderRig(t)
		if err := lf.make([]byte("line\n"), rigDefinition()); err != nil {
			t.Fatal(err)
		}
		return tr, lf
	}

	t.Run("DeepTreeRemoved", func(t *testing.T) {
		_, lf := made(t)
		ctl := filepath.Join(lf.launch, holderwire.ControlFolderName)
		mkChain(t, ctl, removeDepth*16, 1, removeDepth-1, removeDepth, removeDepth+1, 2*removeDepth, removeDepth*16)
		mkChain(t, lf.hook, removeDepth*16, 2, removeDepth, 3*removeDepth+1, removeDepth*16)
		mkWide(t, ctl, "wide", 24)
		other := filepath.Join(lf.hook, "other")
		if err := os.Mkdir(other, 0o700); err != nil {
			t.Fatal(err)
		}
		mkWide(t, mkChain(t, other, removeDepth+2), "wide", 24)
		if err := lf.remove(); err != nil {
			t.Fatal(err)
		}
		gone(t, lf.launch, lf.hook)
		parentsKept(t, lf)
	})

	t.Run("LinksNeverFollowed", func(t *testing.T) {
		tr, lf := made(t)
		outside := filepath.Join(tr.root, "outside")
		if err := os.MkdirAll(filepath.Join(outside, "sub"), 0o755); err != nil {
			t.Fatal(err)
		}
		mustWrite(t, filepath.Join(outside, "keep"), "keep")
		mustWrite(t, filepath.Join(outside, "sub", "keep"), "keep too")
		// A folder beside the stem, in the same parent.
		sibling := filepath.Join(filepath.Dir(lf.launch), "sibling")
		if err := os.Mkdir(sibling, 0o755); err != nil {
			t.Fatal(err)
		}
		mustWrite(t, filepath.Join(sibling, "keep"), "sibling")
		ctl := filepath.Join(lf.launch, holderwire.ControlFolderName)
		mkChain(t, ctl, removeDepth*8)
		mkChain(t, lf.hook, removeDepth*8)
		for _, top := range []string{ctl, lf.hook} {
			for _, depth := range []int{1, removeDepth - 1, removeDepth, removeDepth + 1, removeDepth * 5} {
				p := top
				for i := 0; i < depth; i++ {
					p = filepath.Join(p, "d")
				}
				mustSymlink(t, outside, filepath.Join(p, "to-folder"))
				mustSymlink(t, filepath.Join(outside, "keep"), filepath.Join(p, "to-file"))
				mustSymlink(t, filepath.Dir(lf.launch), filepath.Join(p, "to-parent"))
				mustSymlink(t, "..", filepath.Join(p, "up"))
			}
		}
		beforeOut, beforeSib := listing(t, outside), listing(t, sibling)
		if err := lf.remove(); err != nil {
			t.Fatal(err)
		}
		gone(t, lf.launch, lf.hook)
		if got := listing(t, outside); !mapsEqual(got, beforeOut) {
			t.Errorf("outside changed: %v, was %v", got, beforeOut)
		}
		if got := listing(t, sibling); !mapsEqual(got, beforeSib) {
			t.Errorf("the sibling changed: %v, was %v", got, beforeSib)
		}
		parentsKept(t, lf)
	})

	t.Run("MovedNamesTaken", func(t *testing.T) {
		_, lf := made(t)
		for _, stem := range []string{lf.launch, lf.hook} {
			mustWrite(t, filepath.Join(stem, retirePrefix+"0"), "holder file")
			if err := os.Mkdir(filepath.Join(stem, retirePrefix+"1"), 0o700); err != nil {
				t.Fatal(err)
			}
			mustWrite(t, filepath.Join(stem, retirePrefix+"1", "x"), "holder folder")
			mkChain(t, stem, removeDepth*6, removeDepth*6)
		}
		if err := lf.remove(); err != nil {
			t.Fatal(err)
		}
		gone(t, lf.launch, lf.hook)
		parentsKept(t, lf)

		// The move skips a name that is taken and never replaces it.
		stem := t.TempDir()
		mustWrite(t, filepath.Join(stem, retirePrefix+"0"), "kept bytes")
		if err := os.Mkdir(filepath.Join(stem, retirePrefix+"1"), 0o700); err != nil {
			t.Fatal(err)
		}
		mustWrite(t, filepath.Join(stem, retirePrefix+"1", "x"), "kept too")
		deep := mkChain(t, stem, 2)
		mustWrite(t, filepath.Join(deep, "moved"), "moved bytes")
		sfd, err := openDirAt(unix.AT_FDCWD, stem)
		if err != nil {
			t.Fatal(err)
		}
		defer unix.Close(sfd)
		pfd, err := openDirAt(unix.AT_FDCWD, filepath.Dir(deep))
		if err != nil {
			t.Fatal(err)
		}
		defer unix.Close(pfd)
		budget := 10
		r := &remover{stem: sfd, budget: &budget}
		if err := r.moveUp(pfd, "d"); err != nil {
			t.Fatal(err)
		}
		if got := readFile(t, filepath.Join(stem, retirePrefix+"0")); got != "kept bytes" {
			t.Errorf("%s0 holds %q", retirePrefix, got)
		}
		if got := readFile(t, filepath.Join(stem, retirePrefix+"1", "x")); got != "kept too" {
			t.Errorf("%s1/x holds %q", retirePrefix, got)
		}
		if got := readFile(t, filepath.Join(stem, retirePrefix+"2", "moved")); got != "moved bytes" {
			t.Errorf("the moved folder holds %q", got)
		}
		gone(t, deep)
		if budget != 9 || r.seq != 3 {
			t.Errorf("budget %d, seq %d, want 9 and 3", budget, r.seq)
		}
	})

	t.Run("BudgetKeepsProgress", func(t *testing.T) {
		_, lf := made(t)
		ctl := filepath.Join(lf.launch, holderwire.ControlFolderName)
		mkChain(t, ctl, removeDepth*16, 1, removeDepth, removeDepth*16)
		mkChain(t, lf.hook, removeDepth*16, 3, removeDepth*8)
		const wide = 20
		mkWide(t, ctl, "wide", wide)
		// Larger than the most subfolders any one folder holds.
		lowerBudget(t, wide+10)
		left := countEntries(t, lf.launch, lf.hook)
		refused := 0
		for calls := 1; ; calls++ {
			if calls > 1000 {
				t.Fatal("the folders are not gone after 1000 calls")
			}
			err := lf.remove()
			if err == nil {
				break
			}
			if !errors.Is(err, errRemoveBudget) {
				t.Fatalf("call %d: %v", calls, err)
			}
			refused++
			now := countEntries(t, lf.launch, lf.hook)
			if now >= left {
				t.Fatalf("call %d: %d entries left, were %d", calls, now, left)
			}
			left = now
		}
		if refused == 0 {
			t.Error("no call spent the budget")
		}
		gone(t, lf.launch, lf.hook)
		parentsKept(t, lf)
	})
}

func mapsEqual(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if w, ok := b[k]; !ok || w != v {
			return false
		}
	}
	return true
}

func init() {
	// A holder that nests folders below ctl and the hook folder cannot keep
	// its launch folders: retire removes them at any depth, and a retire that
	// spends its budget answers unavailable, keeps what it removed and the
	// slave, and the next retire goes on.
	addCase("policy", "RetireDeepHolderTree", func(t *testing.T) {
		setup := func(t *testing.T) (*rig, started, string, string) {
			rg := newRig(t)
			l := rg.startLead(1, 'a')
			launch, hook := rg.folders(l.rec)
			mkChain(t, filepath.Join(launch, holderwire.ControlFolderName), 64, 1, 32, 64)
			mkChain(t, hook, 64, 5, 64)
			for _, n := range []string{l.holder, l.workload} {
				ok, ref := rg.fence(l.line, n)
				if n == l.holder {
					rg.fake.Crash(l.holder)
					ok, ref = rg.fence(l.line, n)
				}
				rg.mustOK(ok, ref)
			}
			return rg, l, launch, hook
		}

		rg, l, launch, hook := setup(t)
		rg.mustOK(rg.retire(l.line))
		gone(t, launch, hook)
		if len(rg.srv.slaves) != 0 {
			t.Error("the slave was not given up")
		}
		rg.mustOK(rg.retire(l.line))

		lowerBudget(t, 16)
		rg, l, launch, hook = setup(t)
		ok, ref := rg.retire(l.line)
		rg.mustRefuse(ok, ref, brokerwire.CodeUnavailable)
		if !strings.Contains(ref.Detail, "retire again") {
			t.Errorf("detail %q", ref.Detail)
		}
		if len(rg.srv.slaves) != 1 {
			t.Error("the slave was given up by a retire that did not finish")
		}
		for calls := 2; ; calls++ {
			if calls > 200 {
				t.Fatal("retire did not finish in 200 calls")
			}
			ok, ref = rg.retire(l.line)
			if ref == nil {
				break
			}
			rg.mustRefuse(ok, ref, brokerwire.CodeUnavailable)
			if !strings.Contains(ref.Detail, "retire again") {
				t.Fatalf("call %d: detail %q", calls, ref.Detail)
			}
			if len(rg.srv.slaves) != 1 {
				t.Fatalf("call %d: the slave was given up early", calls)
			}
		}
		gone(t, launch, hook)
		if len(rg.srv.slaves) != 0 {
			t.Error("the slave was not given up")
		}
	})
}
