//go:build linux

package main

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// These tests know one account only, the one that runs them. That a second
// account reads through the group needs root and a host, and is not shown
// here.

// setMode sets the mode of a file or folder and checks that it was kept.
func setMode(t *testing.T, p string, mode fs.FileMode) {
	t.Helper()
	if err := os.Chmod(p, mode); err != nil {
		t.Fatal(err)
	}
	if got := modeOf(t, p); got != mode {
		t.Fatalf("%s has the mode %v after a chmod to %v: the test needs it", p, got, mode)
	}
}

// modeOf returns the permission bits and the setgid bit of a file or folder.
func modeOf(t *testing.T, p string) fs.FileMode {
	t.Helper()
	fi, err := os.Lstat(p)
	if err != nil {
		t.Fatal(err)
	}
	return fi.Mode() &^ fs.ModeType
}

// isEmpty fails the test when the folder holds anything.
func isEmpty(t *testing.T, what, dir string) {
	t.Helper()
	es, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(es) != 0 {
		t.Errorf("%s: %s holds %v", what, dir, es)
	}
}

// newReadersWorld is a world whose state root is prepared for readers, as root
// prepares it.
func newReadersWorld(t *testing.T) *world {
	t.Helper()
	w := newWorld(t)
	setMode(t, w.state, readersMode)
	return w
}

// TestInitReaders: init --readers makes the mirrors folder and the mirror
// readable by the group, and refuses a state root that root did not prepare
// for it before anything is made. Without the flag the modes are as before.
func TestInitReaders(t *testing.T) {
	t.Run("the modes", func(t *testing.T) {
		w := newReadersWorld(t)
		out := w.mustOK(w.sub("init", "--readers"))
		if !strings.Contains(out, "\nReaders: ") {
			t.Errorf("the output does not name the readers:\n%s", out)
		}
		for _, p := range []string{filepath.Dir(w.mirrorPath()), w.mirrorPath(), filepath.Join(w.mirrorPath(), "objects")} {
			if got := modeOf(t, p); got != readersMode {
				t.Errorf("%s has the mode %v, want %v", p, got, readersMode)
			}
		}
		// A second project goes into the folder that is there.
		w.mustOK(w.run("init", "--state", w.state, "--project", "second", "--readers"))
	})
	t.Run("without the flag", func(t *testing.T) {
		for _, mode := range []fs.FileMode{0o700, readersMode} {
			w := newWorld(t)
			setMode(t, w.state, mode)
			out := w.mustOK(w.sub("init"))
			if strings.Contains(out, "\nReaders: ") {
				t.Errorf("the output names readers:\n%s", out)
			}
			if got := modeOf(t, filepath.Dir(w.mirrorPath())); got != 0o700 {
				t.Errorf("state root %v: the mirrors folder has the mode %v, want 0700", mode, got)
			}
			if got := modeOf(t, w.mirrorPath()); got.Perm() != 0o700 {
				t.Errorf("state root %v: the mirror has the mode %v, want 0700", mode, got)
			}
		}
	})
	t.Run("a state root that is not prepared", func(t *testing.T) {
		for _, tc := range []struct {
			mode   fs.FileMode
			reason string
			found  string
		}{
			{0o700, "setgid", "0700"},
			{0o750, "setgid", "0750"},
			{os.ModeSetgid | 0o755, "others", "02755"},
			{os.ModeSetgid | 0o751, "others", "02751"},
			{os.ModeSetgid | 0o770, "writable", "02770"},
			{os.ModeSetgid | 0o700, "must have the mode 02750", "02700"},
			{os.ModeSetgid | 0o710, "must have the mode 02750", "02710"},
			{os.ModeSetgid | os.ModeSticky | 0o750, "must have the mode 02750", "03750"},
		} {
			w := newWorld(t)
			setMode(t, w.state, tc.mode)
			code, out, errb := w.sub("init", "--readers")
			if code != exitUsage || out != "" || !strings.Contains(errb, tc.reason) || !strings.Contains(errb, "it has "+tc.found) {
				t.Errorf("mode %v: exit %d, want %d, %q and %q\n%s\n%s", tc.mode, code, exitUsage, tc.reason, tc.found, out, errb)
			}
			isEmpty(t, tc.mode.String(), w.state)
		}
	})
	// refusedMirrors runs init --readers on an existing mirrors folder and
	// wants a refusal that says why and leaves the folder as it is.
	refusedMirrors := func(t *testing.T, w *world, reason string) {
		t.Helper()
		mirrors := filepath.Dir(w.mirrorPath())
		before, err := os.Lstat(mirrors)
		if err != nil {
			t.Fatal(err)
		}
		code, out, errb := w.sub("init", "--readers")
		if code != exitRefused || out != "" || !strings.Contains(errb, reason) {
			t.Errorf("exit %d, want %d and %q\n%s\n%s", code, exitRefused, reason, out, errb)
		}
		after, err := os.Lstat(mirrors)
		if err != nil || !os.SameFile(before, after) || after.Mode() != before.Mode() {
			t.Errorf("init changed the mirrors folder: %v, %v", after, err)
		}
		isEmpty(t, "a refused mirrors folder", mirrors)
	}
	mkMirrors := func(t *testing.T, mode fs.FileMode) *world {
		t.Helper()
		w := newReadersWorld(t)
		mirrors := filepath.Dir(w.mirrorPath())
		if err := os.Mkdir(mirrors, 0o700); err != nil {
			t.Fatal(err)
		}
		setMode(t, mirrors, mode)
		return w
	}
	t.Run("a mirrors folder of another mode", func(t *testing.T) {
		// 02700 is what a run leaves that was stopped before its chmod.
		for mode, found := range map[fs.FileMode]string{
			0o700: "0700", 0o750: "0750",
			os.ModeSetgid | 0o700: "02700", os.ModeSetgid | 0o710: "02710", os.ModeSetgid | 0o740: "02740",
			os.ModeSetgid | 0o755: "02755",
		} {
			refusedMirrors(t, mkMirrors(t, mode), "has the mode "+found+";")
		}
	})
	t.Run("a mirrors folder of another group", func(t *testing.T) {
		w := mkMirrors(t, readersMode)
		mirrors := filepath.Dir(w.mirrorPath())
		groups, err := os.Getgroups()
		if err != nil {
			t.Fatal(err)
		}
		fi, err := os.Lstat(mirrors)
		if err != nil {
			t.Fatal(err)
		}
		own, _ := ownerGID(fi)
		for _, gid := range groups {
			if uint32(gid) != own && os.Chown(mirrors, -1, gid) == nil {
				setMode(t, mirrors, readersMode)
				refusedMirrors(t, w, "has the group "+strconv.Itoa(gid)+";")
				return
			}
		}
		t.Log("this account has no second group: only TestReadersFolderComparison shows the refusal of another group")
	})
	t.Run("a link in the place of the mirrors folder", func(t *testing.T) {
		w := newReadersWorld(t)
		target := filepath.Join(w.other, "target")
		if err := os.Mkdir(target, 0o700); err != nil {
			t.Fatal(err)
		}
		setMode(t, target, readersMode)
		if err := os.Symlink(target, filepath.Dir(w.mirrorPath())); err != nil {
			t.Fatal(err)
		}
		refusedMirrors(t, w, "symlink")
	})
	t.Run("a chmod that fails or loses the setgid bit", func(t *testing.T) {
		w := newReadersWorld(t)
		w.chmod = func(string, os.FileMode) error { return errors.New("sample chmod failure") }
		if code, out, errb := w.sub("init", "--readers"); code != exitFailed || out != "" || !strings.Contains(errb, "sample chmod failure") {
			t.Errorf("a failed chmod: exit %d\n%s\n%s", code, out, errb)
		}
		isEmpty(t, "after a failed chmod", w.state)
		// The kernel does this for a caller outside the folder's group.
		w.chmod = func(p string, mode os.FileMode) error { return os.Chmod(p, mode&^os.ModeSetgid) }
		if code, out, errb := w.sub("init", "--readers"); code != exitRefused || out != "" || !strings.Contains(errb, "must be a member of the state root's group") {
			t.Errorf("a lost setgid bit: exit %d\n%s\n%s", code, out, errb)
		}
		isEmpty(t, "after a lost setgid bit", w.state)
		// Nothing is in the way of the next init.
		w.chmod = nil
		w.mustOK(w.sub("init", "--readers"))
	})
	t.Run("a mirror that was not made leaves no folder", func(t *testing.T) {
		w := newReadersWorld(t)
		w.git.Path = "/bin/false"
		if code, _, errb := w.sub("init", "--readers"); code == exitOK {
			t.Fatalf("init passed without a git: %s", errb)
		}
		isEmpty(t, "after a failed init", w.state)
	})
}

// folderFacts is a folder with a mode, an owner and a group that the test
// chooses.
type folderFacts struct {
	fs.FileInfo
	mode     fs.FileMode
	Uid, Gid uint32
}

func (f folderFacts) Mode() fs.FileMode { return f.mode }
func (f folderFacts) Sys() any          { return f }

// TestReadersFolderComparison holds the comparison of the mirrors folder with
// the state root, for owners and groups that the test account cannot give.
func TestReadersFolderComparison(t *testing.T) {
	me := uint32(os.Geteuid())
	state := folderFacts{mode: fs.ModeDir | readersMode, Uid: me, Gid: 7}
	for _, tc := range []struct {
		name    string
		mirrors folderFacts
		reason  string
	}{
		{"as init makes it", folderFacts{mode: fs.ModeDir | readersMode, Uid: me, Gid: 7}, ""},
		{"another group", folderFacts{mode: fs.ModeDir | readersMode, Uid: me, Gid: 8}, "has the group 8; for --readers it must have the group of the state root, 7"},
		{"another owner", folderFacts{mode: fs.ModeDir | readersMode, Uid: me + 1, Gid: 7}, "must belong to the calling user"},
		{"another mode", folderFacts{mode: fs.ModeDir | fs.ModeSetgid | 0o700, Uid: me, Gid: 7}, "has the mode 02700"},
	} {
		err := checkReadersFolder(tc.mirrors, state)
		if tc.reason == "" {
			if err != nil {
				t.Errorf("%s: %v", tc.name, err)
			}
			continue
		}
		if err == nil || classify(err) != exitRefused || !strings.Contains(err.Error(), tc.reason) {
			t.Errorf("%s: %v, want a refusal with %q", tc.name, err, tc.reason)
		}
	}
}

// own is the number of the account that runs the test, as a flag's value.
func own() string { return strconv.Itoa(os.Geteuid()) }

// readerCommands are complete arguments of the subcommands that take
// --state-owner, for the lead's branch feature.
func (w *world) readerCommands() map[string][]string {
	return map[string][]string{
		"branches": nil,
		"review":   {"--role", testRole, "--branch", "feature", "--target", "main", "--diff", "--records", w.records},
		"verify":   w.verifyArgs(testRole, "feature", "test -f feature.txt"),
	}
}

// collected is a world for readers whose mirror holds a lead's branch
// "feature", one commit ahead of main, fetched by the owner of the state. It
// returns the tip too.
func collected(t *testing.T) (*world, string) {
	t.Helper()
	w := newReadersWorld(t)
	w.mustOK(w.sub("init", "--readers"))
	w.lead(testRole)
	w.branch(testRole, "feature")
	w.write(testRole, map[string]string{"feature.txt": "feature\n", "Makefile": "all:\n"})
	tip := w.commit(testRole, "add a feature")
	w.fetch(testRole)
	return w, tip
}

// durationLine is the one line of verify that differs between two runs.
var durationLine = regexp.MustCompile(`(?m)^Duration: .*$`)

// TestReadersOfTheState: branches, review and verify with --state-owner give
// the output and the status that they give without it, and need no write
// permission in the state root.
func TestReadersOfTheState(t *testing.T) {
	w, tip := collected(t)

	// The owner of a file can take its own write permission away, so this one
	// account stands for a reader, who has none. (It proves nothing for root.)
	folders := map[string]fs.FileMode{}
	err := filepath.WalkDir(w.state, func(p string, d fs.DirEntry, err error) error {
		if err == nil && d.IsDir() {
			folders[p] = modeOf(t, p)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		for p, mode := range folders {
			_ = os.Chmod(p, mode)
		}
	})
	for p, mode := range folders {
		setMode(t, p, mode&^0o222)
	}

	type call struct {
		name string
		args []string
		code int
		want string
	}
	verified := w.readerCommands()
	for _, c := range []call{
		{"branches", verified["branches"], exitOK, "  lead  feature  " + tip},
		{"verify", verified["verify"], exitOK, "\nOutcome: pass\n"},
		{"verify", w.verifyArgs(testRole, "feature", "echo sample; exit 3"), exitRefused, "\nOutcome: fail\n"},
		{"review", verified["review"], exitOK, "\nTip: " + tip + "\n"},
	} {
		code, out, errb := w.sub(c.name, c.args...)
		if code != c.code || !strings.Contains(out, c.want) || errb != "" {
			t.Fatalf("%s without the flag: exit %d, want %d and %q\n%s\n%s", c.name, code, c.code, c.want, out, errb)
		}
		rcode, rout, rerrb := w.sub(c.name, append([]string{"--state-owner", own()}, c.args...)...)
		if rcode != code || rerrb != errb {
			t.Errorf("%s with --state-owner: exit %d, want %d\n%s", c.name, rcode, code, rerrb)
		}
		if got, want := durationLine.ReplaceAllString(rout, ""), durationLine.ReplaceAllString(out, ""); got != want {
			t.Errorf("%s with --state-owner printed\n%s\nwant\n%s", c.name, got, want)
		}
	}
}

// TestStateOwnerWrongAccount: a state root of another account than the named
// one is refused, and nothing is started. The control is the same call with
// the right number.
func TestStateOwnerWrongAccount(t *testing.T) {
	w, _ := collected(t)
	fr := &fakeRunner{}
	w.runner = fr
	w.loads = nil
	wrong := strconv.Itoa(os.Geteuid() + 1)
	for name, args := range w.readerCommands() {
		code, out, errb := w.sub(name, append([]string{"--state-owner", wrong}, args...)...)
		if code != exitUsage || out != "" || !strings.Contains(errb, "must belong to the account that --state-owner names") {
			t.Errorf("%s: exit %d\n%s\n%s", name, code, out, errb)
		}
	}
	if fr.calls != 0 || len(w.loads) != 0 || len(w.planner.VerifyRequests()) != 0 {
		t.Errorf("a refused state root: %d runs, templates %v", fr.calls, w.loads)
	}
	isEmpty(t, "records", w.records)
	isEmpty(t, "work", w.work)

	w.sub("verify", append([]string{"--state-owner", own()}, w.readerCommands()["verify"]...)...)
	if fr.calls != 1 {
		t.Errorf("the control made %d runs, want 1", fr.calls)
	}
}

// TestStateOwnerWantsClosedFolders: with --state-owner the state root and the
// mirror must give others nothing and their group no write, and a mirror that
// is missing or refused does not send the reader to init. The mirror's case
// also shows that the flag reaches the opening of the mirror: without it a
// mirror that others can read is accepted.
func TestStateOwnerWantsClosedFolders(t *testing.T) {
	w, _ := collected(t)
	branches := func(args ...string) (int, string, string) { return w.sub("branches", args...) }

	for _, mode := range []fs.FileMode{0o755, 0o751, 0o770} {
		setMode(t, w.state, os.ModeSetgid|mode)
		if code, out, errb := branches("--state-owner", own()); code != exitUsage || out != "" || !strings.Contains(errb, "--state: ") {
			t.Errorf("a state root of mode %v: exit %d\n%s\n%s", mode, code, out, errb)
		}
	}
	setMode(t, w.state, readersMode)

	refused := func(what string) {
		t.Helper()
		code, out, errb := branches("--state-owner", own())
		if code != exitRefused || out != "" || !strings.Contains(errb, "only the account that --state-owner names") || strings.Contains(errb, "init' first") {
			t.Errorf("%s: exit %d\n%s\n%s", what, code, out, errb)
		}
	}
	setMode(t, w.mirrorPath(), os.ModeSetgid|0o755)
	w.mustOK(branches())
	refused("a mirror that others can read")
	setMode(t, w.mirrorPath(), readersMode)
	w.mustOK(branches("--state-owner", own()))
	if err := os.Rename(w.mirrorPath(), filepath.Join(w.other, "gone")); err != nil {
		t.Fatal(err)
	}
	refused("a missing mirror")
}

// TestStateOwnerIsNotForWriters: the subcommands that write into the state do
// not know --state-owner, also with the caller's own number, and change
// nothing.
func TestStateOwnerIsNotForWriters(t *testing.T) {
	w, tip := collected(t)
	w.loads = nil
	before := w.refs()
	for name, args := range map[string][]string{
		"init":  {"--readers"},
		"fetch": {"--role", testRole, "--sandbox", w.template()},
		"integrate": w.integrateArgs(testRole, "feature", "main",
			reviewOut{tip: tip, digest: strings.Repeat("a", 64)}),
	} {
		code, out, errb := w.sub(name, append([]string{"--state-owner", own()}, args...)...)
		if code != exitUsage || out != "" || !strings.Contains(errb, "not defined: -state-owner") {
			t.Errorf("%s: exit %d\n%s\n%s", name, code, out, errb)
		}
	}
	if len(w.loads) != 0 || w.refs() != before {
		t.Error("a refused writer loaded a template or moved a ref")
	}
}

// TestAccountNumber: an account is a number in one form only. Any other value
// is a usage error, an empty one too: it does not fall back to the caller's
// own account, whose state root this is.
func TestAccountNumber(t *testing.T) {
	w, _ := collected(t)
	for _, v := range []string{"", "-1", "+1", "01", "00", "4294967295", "4294967296", "99999999999999999999",
		" 1", "1 ", "1_0", "0x1", "1.0", "\u0661", "owner", "0" + own()} {
		if n, err := parseAccount(v); err == nil {
			t.Errorf("parseAccount(%q) = %d", v, n)
		}
		for name, args := range w.readerCommands() {
			for _, flag := range [][]string{{"--state-owner", v}, {"--state-owner=" + v}} {
				code, out, errb := w.sub(name, append(flag, args...)...)
				if code != exitUsage || out != "" || !strings.Contains(errb, "not the number of an account") {
					t.Errorf("%s %q: exit %d\n%s\n%s", name, flag, code, out, errb)
				}
			}
		}
	}
	for v, want := range map[string]uint32{"0": 0, "1": 1, "1000": 1000, "4294967294": 4294967294} {
		if n, err := parseAccount(v); err != nil || n != want {
			t.Errorf("parseAccount(%q) = %d, %v", v, n, err)
		}
	}
	w.mustOK(w.sub("branches", "--state-owner", own()))
}
