//go:build linux

package ptyhost

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/unix"

	"ataniq/internal/leadholder/fakeagent"
)

// cf01Aliases holds the second files a test makes on a descriptor another
// file owns. They are never closed and never collected: a collected *os.File
// closes its descriptor a second time.
var cf01Aliases []*os.File

// report starts the fake agent with cfg's changes, waits for it to exit and
// returns what it reported of its own descriptors.
func cf01Report(t *testing.T, mod func(*Config)) map[int]string {
	t.Helper()
	rep := filepath.Join(t.TempDir(), "report")
	h, _ := start(t, "report "+rep+"; exit 0", opts{mod: mod})
	if e := waitExit(t, h); e.How != "exit" || e.Code != 0 {
		t.Fatalf("exit %v", e)
	}
	r, err := fakeagent.ReadReport(rep)
	if err != nil {
		t.Fatal(err)
	}
	return r.Fds
}

// cf01OnlyRuntime fails for every descriptor above the declared ones that
// names anything but what the child's own Go runtime opens (the poller and the
// pipes of the standard library).
func cf01OnlyRuntime(t *testing.T, fds map[int]string, declared int) {
	t.Helper()
	for n, target := range fds {
		if n <= 2+declared {
			continue
		}
		if !strings.HasPrefix(target, "anon_inode:") && !strings.HasPrefix(target, "pipe:") {
			t.Errorf("descriptor %d is %q: the child inherited it", n, target)
		}
	}
}

func cf01Slave(t *testing.T, fds map[int]string) {
	t.Helper()
	for n := 0; n <= 2; n++ {
		if !strings.HasPrefix(fds[n], "/dev/pts/") {
			t.Errorf("descriptor %d is %q, want the terminal slave", n, fds[n])
		}
	}
}

func TestCF01(t *testing.T) {
	t.Run("ChildFDAllowlist", func(t *testing.T) {
		leak := leakedFd(t)
		declared, err := os.Create(filepath.Join(t.TempDir(), "declared"))
		if err != nil {
			t.Fatal(err)
		}
		defer declared.Close()
		want, err := filepath.EvalSymlinks(declared.Name())
		if err != nil {
			t.Fatal(err)
		}
		fds := cf01Report(t, func(c *Config) { c.Inherit = []*os.File{declared} })
		cf01Slave(t, fds)
		if fds[3] != want {
			t.Errorf("descriptor 3 is %q, want the declared file %q", fds[3], want)
		}
		for n, target := range fds {
			if target == "/dev/null" {
				t.Errorf("descriptor %d is /dev/null: the leaked descriptor %d reached the child", n, leak)
			}
		}
		cf01OnlyRuntime(t, fds, 1)
		// The caller's file is still its own.
		if _, err := declared.WriteString("x"); err != nil {
			t.Errorf("the declared file was closed or changed by Start: %v", err)
		}
		if !closeOnExec(t, leak) {
			t.Error("Start left the leaked descriptor open to the next child")
		}
	})

	t.Run("ChildFDsWithoutDeclared", func(t *testing.T) {
		leak := leakedFd(t)
		fds := cf01Report(t, nil)
		cf01Slave(t, fds)
		cf01OnlyRuntime(t, fds, 0)
		for n, target := range fds {
			if target == "/dev/null" {
				t.Errorf("descriptor %d is /dev/null, the leaked %d", n, leak)
			}
		}
	})

	t.Run("DeclaredFDsRefused", func(t *testing.T) {
		open := func() *os.File {
			f, err := os.Open("/dev/null")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { f.Close() })
			return f
		}
		closed := open()
		closed.Close()
		a, b := open(), open()
		// A second *os.File on the same descriptor; b owns it. Keep the alias
		// reachable for the life of the process: when the garbage collector
		// takes an *os.File it closes the descriptor, and by then the number
		// may belong to another test. runtime.SetFinalizer(alias, nil) does
		// not prevent that, because package os sets the finalizer on the
		// file's inner value, not on the *os.File itself.
		alias := os.NewFile(b.Fd(), "alias")
		cf01Aliases = append(cf01Aliases, alias)
		var nine []*os.File
		for range MaxInherit + 1 {
			nine = append(nine, open())
		}
		for _, c := range []struct {
			name  string
			files []*os.File
		}{
			{"nil", []*os.File{nil}},
			{"nil after a good one", []*os.File{a, nil}},
			{"closed", []*os.File{closed}},
			{"closed after a good one", []*os.File{a, closed}},
			{"the same file twice", []*os.File{a, a}},
			{"two files on one descriptor", []*os.File{b, alias}},
			{"over the limit", nine},
		} {
			marker := filepath.Join(t.TempDir(), "started")
			argv, env := fakeagent.Command("report " + marker + "; exit 0")
			before := countFDs(t)
			h, err := Start(Config{Argv: argv, Env: env, Cols: 80, Rows: 24, NoCgroup: true, Inherit: c.files})
			if err == nil {
				h.Stop(0)
				h.Close()
				t.Errorf("%s: Start accepted the list", c.name)
				continue
			}
			if after := countFDs(t); after != before {
				t.Errorf("%s: %d descriptors before, %d after the refusal", c.name, before, after)
			}
			if _, serr := os.Stat(marker); !errors.Is(serr, os.ErrNotExist) {
				t.Errorf("%s: the child ran (%v)", c.name, serr)
			}
		}
		// Eight is allowed.
		eight := nine[:MaxInherit]
		argv, env := fakeagent.Command("exit 0")
		if h, err := Start(Config{Argv: argv, Env: env, Cols: 80, Rows: 24, NoCgroup: true, Inherit: eight}); err != nil {
			t.Errorf("%d declared files refused: %v", MaxInherit, err)
		} else {
			h.Stop(0)
			h.Close()
		}
	})

	t.Run("MarkFailureStartsNothing", func(t *testing.T) {
		var asked []int
		old := closeOnExecFrom
		closeOnExecFrom = func(fd int) error { asked = append(asked, fd); return errors.New("refused by the test") }
		t.Cleanup(func() { closeOnExecFrom = old })
		declared, err := os.Open("/dev/null")
		if err != nil {
			t.Fatal(err)
		}
		defer declared.Close()
		marker := filepath.Join(t.TempDir(), "started")
		argv, env := fakeagent.Command("report " + marker + "; exit 0")
		before := countFDs(t)
		h, err := Start(Config{Argv: argv, Env: env, Cols: 80, Rows: 24, NoCgroup: true, Inherit: []*os.File{declared}})
		if err == nil {
			h.Stop(0)
			h.Close()
			t.Fatal("Start went on after the sweep failed")
		}
		if !strings.Contains(err.Error(), "refused by the test") {
			t.Errorf("the error does not carry the cause: %v", err)
		}
		if len(asked) != 1 || asked[0] != 3 {
			t.Errorf("the sweep was asked for %v, want [3]", asked)
		}
		if after := countFDs(t); after != before {
			t.Errorf("%d descriptors before, %d after the refusal", before, after)
		}
		if _, serr := os.Stat(marker); !errors.Is(serr, os.ErrNotExist) {
			t.Errorf("the child ran (%v)", serr)
		}
		if _, err := unix.FcntlInt(declared.Fd(), unix.F_GETFD, 0); err != nil {
			t.Errorf("the declared file was closed: %v", err)
		}
	})
}
