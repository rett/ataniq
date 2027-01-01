//go:build linux

package mountpoints

import (
	"errors"
	"os"
	"path"
	"strings"
	"testing"

	"golang.org/x/sys/unix"

	"ataniq/internal/leadsandbox/profile"
)

// newPlainFixture is a fixture whose workspace is a folder in a made-up home of
// the user, with a .git folder or without one. The layout's own tree is removed,
// so that nothing passes by looking at it.
func newPlainFixture(t *testing.T, git bool) *fixture {
	t.Helper()
	f := newFixture(t, profile.Runtimes()[0])
	f.remove(f.tree)
	home := f.base + "/user"
	f.tree = home + "/projects/notes"
	f.mkdir(f.tree, 0o755)
	f.write(f.tree+"/a.txt", "text")
	f.in.Workspace = profile.WorkspacePlain
	f.in.Folder = profile.PlainFolder{Dir: f.tree, Home: home, RuntimeDir: f.base + "/run/ataniq", SettingsDir: home + "/.config/ataniq"}
	f.in.ExtraPlaceholders = nil
	f.in.GitMeta = ""
	if git {
		f.in.GitMeta = f.layout().GitMeta()
		f.fakeClone(true)
	}
	if err := f.in.Validate(); err != nil {
		t.Fatalf("fixture inputs: %v", err)
	}
	return f
}

func (f *fixture) plainFolder(uid uint32) Report {
	f.t.Helper()
	rep, err := CheckPlainFolder(f.in, uid)
	if err != nil {
		f.t.Fatalf("CheckPlainFolder: %v", err)
	}
	return rep
}

// sources resolves and walks the bind sources, as before a start.
func (f *fixture) sources() error {
	f.t.Helper()
	res, err := ResolveSources(f.in, RealResolver)
	if err != nil {
		f.t.Fatalf("ResolveSources: %v", err)
	}
	if err := res.Err(); err != nil {
		return err
	}
	return CheckBindSources(res.Sources).Err()
}

func TestPlainFolderWithoutGit(t *testing.T) {
	f := newPlainFixture(t, false)
	before := listing(t, f.tree)
	for _, p := range f.list() {
		if p.Root == RootTree {
			t.Errorf("a mount point in the folder: %s", p.HostPath)
		}
	}
	if rep := f.plainFolder(uint32(os.Getuid())); !rep.OK() {
		t.Fatal(rep.Err())
	}
	f.prepare()
	f.prepare()
	if rep := f.check(); !rep.OK() {
		t.Fatal(rep.Err())
	}
	if err := f.sources(); err != nil {
		t.Fatal(err)
	}
	sameListing(t, before, listing(t, f.tree))
	if _, err := os.Lstat(f.gitMeta); !os.IsNotExist(err) {
		t.Errorf("a git metadata folder was made: %v", err)
	}
}

func TestPlainFolderWithGit(t *testing.T) {
	f := newPlainFixture(t, true)
	f.write(f.tree+"/.git/hooks/pre-commit", "#!/bin/sh\n")
	f.symlink(f.out, f.tree+"/.git/info/planted")
	before := listing(t, f.tree)
	if rep := f.plainFolder(uint32(os.Getuid())); !rep.OK() {
		t.Fatal(rep.Err())
	}
	f.prepare()
	sameListing(t, before, listing(t, f.tree))

	want := map[string]string{"config": "[core]\n\trepositoryformatversion = 0\n", "info/exclude": "# comment\n"}
	for name, data := range want {
		if b, err := os.ReadFile(f.gitMeta + "/" + name); err != nil || string(b) != data {
			t.Errorf("the copy of %s is %q (%v), want %q", name, b, err, data)
		}
	}
	for dir, n := range map[string]int{"hooks": 0, "info": 1} {
		if entries, err := os.ReadDir(f.gitMeta + "/" + dir); err != nil || len(entries) != n {
			t.Errorf("the copy has %d entries in %s (%v), want %d", len(entries), dir, err, n)
		}
	}
	// What the folder holds later does not change what is bound.
	f.write(f.tree+"/.git/config", "[core]\n\thooksPath = /elsewhere\n")
	f.prepare()
	if b, _ := os.ReadFile(f.gitMeta + "/config"); string(b) != want["config"] {
		t.Errorf("the copy changed to %q", b)
	}
	if rep := f.check(); !rep.OK() {
		t.Fatal(rep.Err())
	}
	if err := f.sources(); err != nil {
		t.Fatal(err)
	}
}

// The one thing Prepare makes in the user's folder is an empty .git/hooks.
func TestPlainFolderWithoutHooks(t *testing.T) {
	f := newPlainFixture(t, true)
	f.fakeClone(false)
	before := listing(t, f.tree)
	f.prepare()
	f.remove(f.tree + "/.git/hooks")
	sameListing(t, before, listing(t, f.tree))
}

// A first start that was interrupted while the copy was made goes on by itself,
// and nothing of the unfinished copy is used.
func TestPlainFolderPrepareAfterAnInterruption(t *testing.T) {
	f := newPlainFixture(t, true)
	setMoveHook(t, func() error { return errors.New("interrupted") })
	wantKind(t, Prepare(f.in, PrepareOptions{NoLeadHasRun: true}), ErrUnreadable)
	setMoveHook(t, func() error { return nil })
	tmp := f.gitMeta + ".tmp"
	f.write(tmp+"/config", "[co")
	f.write(tmp+"/info/planted", "x")
	f.write(f.tree+"/.git/config", "[core]\n\ta = 2\n")
	f.prepare()
	if got := f.read(f.gitMeta + "/config"); got != "[core]\n\ta = 2\n" {
		t.Errorf("the copy is %q", got)
	}
	if _, err := os.Lstat(f.gitMeta + "/info/planted"); !os.IsNotExist(err) {
		t.Errorf("a file of the unfinished copy is in the new one: %v", err)
	}
	f.ready()

	// A link in its place is moved and not followed.
	f.remove(f.gitMeta)
	f.symlink(f.out, tmp)
	outside := listing(t, f.out)
	f.prepare()
	f.ready()
	sameListing(t, outside, listing(t, f.out))
	if _, err := os.Lstat(tmp); !os.IsNotExist(err) {
		t.Errorf("the leftover is still there: %v", err)
	}

	// Beside a finished copy it is no obstacle, and the copy stays.
	f.mkdir(tmp, 0o700)
	before := listing(t, f.gitMeta)
	f.prepare()
	f.ready()
	sameListing(t, before, listing(t, f.gitMeta))
}

// Each case is refused by the check of the folder, by the check of every start
// and by Prepare, which then writes nothing.
func TestPlainFolderRefusals(t *testing.T) {
	git := func(f *fixture) string { return f.tree + "/.git" }
	dir := func(f *fixture) string { return f.tree }
	for _, c := range []struct {
		name  string
		git   bool
		setup func(f *fixture)
		kind  error
		at    func(f *fixture) string
	}{
		{"a .git that is not claimed", false, func(f *fixture) { f.fakeClone(true) }, ErrPlainFolder, git},
		{"a claimed .git that is not there", true, func(f *fixture) { f.remove(git(f)) }, ErrPlainFolder, git},
		{"a .git file", false, func(f *fixture) { f.write(git(f), "gitdir: /elsewhere\n") }, ErrPlainFolder, git},
		{"a claimed .git file", true, func(f *fixture) {
			f.remove(git(f))
			f.write(git(f), "gitdir: /elsewhere\n")
		}, ErrPlainFolder, git},
		{"a .git link", false, func(f *fixture) { f.symlink(f.out, git(f)) }, ErrSymlink, git},
		{"a claimed .git link", true, func(f *fixture) {
			mustRename(f.t, git(f), f.out+"/real.git")
			f.symlink(f.out+"/real.git", git(f))
		}, ErrSymlink, git},
		{"a dangling .git link", false, func(f *fixture) { f.symlink("/nowhere", git(f)) }, ErrSymlink, git},
		{"a .git FIFO", false, func(f *fixture) {
			if err := unix.Mkfifo(git(f), 0o600); err != nil {
				f.t.Fatal(err)
			}
		}, ErrWrongType, git},
		{"a commondir", true, func(f *fixture) { f.write(git(f)+"/commondir", "../x\n") }, ErrPlainFolder, func(f *fixture) string { return git(f) + "/commondir" }},
		{"the folder is a link", false, func(f *fixture) {
			mustRename(f.t, f.tree, f.out+"/notes")
			f.symlink(f.out+"/notes", f.tree)
		}, ErrSymlink, dir},
		{"a link on the way", false, func(f *fixture) {
			mustRename(f.t, path.Dir(f.tree), f.out+"/projects")
			f.symlink(f.out+"/projects", path.Dir(f.tree))
		}, ErrSymlink, dir},
		{"the folder is a file", false, func(f *fixture) {
			f.remove(f.tree)
			f.write(f.tree, "x")
		}, ErrWrongType, dir},
		{"no folder", false, func(f *fixture) { f.remove(f.tree) }, ErrMissing, dir},
		{"the real settings folder", false, func(f *fixture) {
			f.symlink(f.tree, f.base+"/settings")
			f.in.Folder.SettingsDir = f.base + "/settings"
		}, ErrPlainFolder, dir},
		{"above the real runtime folder", false, func(f *fixture) {
			f.symlink(f.tree+"/later", f.base+"/runtime")
			f.in.Folder.RuntimeDir = f.base + "/runtime"
		}, ErrPlainFolder, dir},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newPlainFixture(t, c.git)
			c.setup(f)
			before := listing(t, f.base)
			wantProblem(t, f.plainFolder(uint32(os.Getuid())), c.kind, c.at(f))
			wantProblem(t, f.check(), c.kind, c.at(f))
			wantKind(t, Prepare(f.in, PrepareOptions{NoLeadHasRun: true}), c.kind)
			sameListing(t, before, listing(t, f.base))
		})
	}
}

// A home named by a link does not hide that the folder lies in one of its dot
// folders. The place is looked at by itself: a temporary folder can lie in a
// system folder, and the inputs are then refused before real paths matter.
func TestPlainFolderRealHome(t *testing.T) {
	f := newPlainFixture(t, false)
	f.symlink(f.in.Folder.Home, f.base+"/link")
	f.in.Folder.Dir = f.in.Folder.Home + "/.secret/notes"
	f.in.Folder.Home = f.base + "/link"
	f.mkdir(f.in.Folder.Dir, 0o755)
	prob := realPlace(f.in)
	if prob == nil || prob.Kind != ErrPlainFolder || !strings.Contains(prob.Detail, `".secret"`) {
		t.Fatalf("got %v", prob)
	}
}

// A repository the user made without config or info is not completed.
func TestPlainFolderGitIsNotInvented(t *testing.T) {
	for _, name := range []string{"config", "info"} {
		f := newPlainFixture(t, true)
		f.remove(f.tree + "/.git/" + name)
		before := listing(t, f.base)
		wantKind(t, Prepare(f.in, PrepareOptions{NoLeadHasRun: true}), ErrMissing)
		sameListing(t, before, listing(t, f.base))
	}
}

func TestPlainFolderOwnerAndStateFolders(t *testing.T) {
	uid := uint32(os.Getuid())
	f := newPlainFixture(t, false)
	rep := f.plainFolder(uid + 1)
	for _, p := range []string{f.tree, f.home, f.cfg, f.layout().QargiRecords(), f.layout().Requests(), f.layout().Mail()} {
		wantProblem(t, rep, ErrOwner, p)
	}
	if err := os.Chmod(f.home, 0o755); err != nil {
		t.Fatal(err)
	}
	wantProblem(t, f.plainFolder(uid), ErrMode, f.home)
}

// /proc is a mount point on every host the package runs on. The rules about the
// place refuse it before, so the open is called by itself.
func TestPlainFolderMountRoot(t *testing.T) {
	r, prob := openPlain("/proc")
	if prob == nil {
		r.Close()
		t.Fatal("the root of a mounted file system is opened")
	}
	if prob.Kind != ErrPlainFolder || !strings.Contains(prob.Detail, "mounted file system") {
		t.Fatalf("got %v", prob)
	}
}

// Links the agent leaves in the folder refuse nothing and are not followed.
func TestPlainFolderLinksInside(t *testing.T) {
	f := newPlainFixture(t, true)
	f.prepare()
	f.symlink("/", f.tree+"/root")
	f.symlink(f.in.Folder.Home+"/.ssh", f.tree+"/keys")
	f.symlink("/nowhere", f.tree+"/dangling")
	outside := listing(t, f.out)
	if rep := f.plainFolder(uint32(os.Getuid())); !rep.OK() {
		t.Fatal(rep.Err())
	}
	if rep := f.check(); !rep.OK() {
		t.Fatal(rep.Err())
	}
	if err := f.sources(); err != nil {
		t.Fatal(err)
	}
	// At a mount point a link refuses the start.
	f.remove(f.tree + "/.git/hooks")
	f.symlink(f.out, f.tree+"/.git/hooks")
	wantProblem(t, f.check(), ErrSymlink, f.tree+"/.git/hooks")
	sameListing(t, outside, listing(t, f.out))
}

// Each check takes its own kind only, and a clone that lost its .git is refused
// as a clone.
func TestPlainFolderKindsStayApart(t *testing.T) {
	plain := newPlainFixture(t, false)
	_, err := CheckOwnClone(plain.in, uint32(os.Getuid()))
	wantKind(t, err, ErrInvalid)

	clone := newFixture(t, profile.Runtimes()[0])
	_, err = CheckPlainFolder(clone.in, uint32(os.Getuid()))
	wantKind(t, err, ErrInvalid)
	clone.remove(clone.tree + "/.git")
	wantProblem(t, clone.ownClone(uint32(os.Getuid())), ErrNotOwnClone, clone.tree+"/.git")
	wantKind(t, Prepare(clone.in, PrepareOptions{NoLeadHasRun: true}), ErrMissing)
}
