//go:build linux

package main

import (
	"crypto/sha256"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"ataniq/internal/hostlayout"
	"ataniq/internal/leadholder/buildid"
	"ataniq/internal/leadholder/serve"
	"ataniq/internal/leadholder/session"
)

// The made-up values of the managed tests. Every one is obvious test bytes.
const (
	testInst16 = "0123456789abcdef"
	testHex32  = "00112233445566778899aabbccddeeff"
	testStem   = "ataniq-m2-" + testHex32
)

// mhost is the temporary root of one managed test and the deps that run the
// holder against it. Every seam the managed mode must never reach fails the
// test when it is called.
type mhost struct {
	t      *testing.T
	root   string
	errbuf *syncBuf
}

func newMHost(t *testing.T) *mhost {
	t.Helper()
	root := filepath.Join(t.TempDir(), "host")
	if err := os.Mkdir(root, 0o755); err != nil {
		t.Fatal(err)
	}
	return &mhost{t: t, root: root, errbuf: &syncBuf{}}
}

// launchDir is the launch folder of an instance and a stem, as the launcher
// names it, below the test root.
func (h *mhost) launchDir(inst16, stem string) string {
	return hostJoin(h.root, hostlayout.Current().InstanceRun, inst16, holderFolder, stem)
}

// deps are the deps of a run: the managed root is the test root, and every
// seam of the scratch start fails the test when called.
func (h *mhost) deps() deps {
	never := func(what string) {
		h.t.Helper()
		h.t.Errorf("the managed mode called %s", what)
	}
	return deps{
		stderr:   h.errbuf,
		procRoot: filepath.Join(h.root, "proc"),
		now:      time.Now,
		signals: func() (<-chan os.Signal, func()) {
			never("d.signals")
			return make(chan os.Signal), func() {}
		},
		ignoredSignals: func() ([]syscall.Signal, error) {
			never("d.ignoredSignals")
			return nil, nil
		},
		tweakSession:   func(*session.Config) { never("d.tweakSession") },
		tweakServe:     func(*serve.Config) { never("d.tweakServe") },
		beforeRoleLock: func() { never("d.beforeRoleLock") },
		build: func() (buildid.Identity, error) {
			never("d.build")
			return buildid.Identity{}, nil
		},
		managed: managedDeps{root: h.root},
	}
}

// run runs the holder with args and returns its exit status. The stderr of the
// run is h.errbuf.
func (h *mhost) run(args ...string) int {
	h.t.Helper()
	h.errbuf.mu.Lock()
	h.errbuf.b.Reset()
	h.errbuf.mu.Unlock()
	return run(args, h.deps())
}

// stderr is what the last run wrote.
func (h *mhost) stderr() string { return h.errbuf.String() }

// refusedWith runs args and requires exit 2 and exactly one line, the refusal
// "ataniq-holder: refused: CODE: ..." that names the code, with the tree under
// the test root and the process's descriptors unchanged. It returns the line.
func (h *mhost) refusedWith(code string, args ...string) string {
	h.t.Helper()
	before, fdsBefore := treeSnapshot(h.t, h.root), openFDs(h.t)
	got := h.run(args...)
	if got != exitRefuse {
		h.t.Errorf("exit %d, want %d; stderr: %q", got, exitRefuse, h.stderr())
	}
	line := h.stderr()
	if want := "ataniq-holder: refused: " + code + ": "; !strings.HasPrefix(line, want) || strings.Count(line, "\n") != 1 || !strings.HasSuffix(line, "\n") {
		h.t.Errorf("stderr %q is not exactly one line that starts %q", line, want)
	}
	if diff := diffSnapshots(before, treeSnapshot(h.t, h.root)); diff != "" {
		h.t.Errorf("a refusal changed the tree: %s", diff)
	}
	if after := openFDs(h.t); after != fdsBefore {
		h.t.Errorf("the process had %d descriptors open before the run and %d after", fdsBefore, after)
	}
	return line
}

// tagRefusal is the line of a build with the ataniq_canary tag.
const tagRefusal = "ataniq-holder: refused: managed-tag: a build with the tag ataniq_canary never runs managed; nothing was read\n"

// underTag is what an untagged test file does in the build with the
// ataniq_canary tag, which refuses --managed before it reads anything: it runs
// args, requires exactly the tag refusal and returns true, and the case ends.
// In a build without the tag it does nothing and returns false.
func (h *mhost) underTag(args ...string) bool {
	h.t.Helper()
	if managedBuild {
		return false
	}
	h.refusedWith(codeManagedTag, args...)
	if h.stderr() != tagRefusal {
		h.t.Errorf("stderr %q, want %q", h.stderr(), tagRefusal)
	}
	return true
}

// treeSnapshot lists every entry below dir: its type, mode, size, link count
// and, for a regular file, its content's hash.
func treeSnapshot(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(dir, func(p string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		fi, err := os.Lstat(p)
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, p)
		desc := fmt.Sprintf("%v %o size=%d", fi.Mode().Type(), fi.Mode().Perm(), fi.Size())
		if st, ok := fi.Sys().(*syscall.Stat_t); ok {
			desc += fmt.Sprintf(" nlink=%d uid=%d gid=%d", st.Nlink, st.Uid, st.Gid)
		}
		if fi.Mode().IsRegular() {
			b, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			desc += fmt.Sprintf(" sha=%x", sha256.Sum256(b))
		}
		out[rel] = desc
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// diffSnapshots describes the first difference of two snapshots, or "".
func diffSnapshots(before, after map[string]string) string {
	for p, d := range before {
		if a, ok := after[p]; !ok {
			return "removed " + p
		} else if a != d {
			return "changed " + p
		}
	}
	for p := range after {
		if _, ok := before[p]; !ok {
			return "added " + p
		}
	}
	return ""
}

// openFDs counts the descriptors this process has open.
func openFDs(t *testing.T) int {
	t.Helper()
	ents, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		t.Fatal(err)
	}
	return len(ents)
}
