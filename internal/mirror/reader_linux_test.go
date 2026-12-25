package mirror

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"testing"
	"time"

	"ataniq/internal/exchange/gitenv"
)

// These tests are about the accounts that may read a mirror. They have one
// account only, the one that runs them, and need no root: what they cannot show
// is said where it matters.

// setUmask sets the umask of the test process until the test ends. git
// inherits it. No test of this package runs in parallel.
func setUmask(t *testing.T, mask int) {
	t.Helper()
	old := syscall.Umask(mask)
	t.Cleanup(func() { syscall.Umask(old) })
}

// gidOf returns the owning group of the file at path.
func gidOf(t *testing.T, path string) int {
	t.Helper()
	fi, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	return int(fi.Sys().(*syscall.Stat_t).Gid)
}

// readersPath makes the folder of the mirrors in a fresh state folder, as root
// prepares it for a mirror that a group reads, and returns the path of the
// mirror of the project "proj" in it. The folder gets another group of the
// caller when there is one and the system allows the change. With the caller's
// own group a mirror that lost the group of its parent looks right, so the
// test log says when that was all there was.
func readersPath(t *testing.T) string {
	t.Helper()
	path, err := Path(t.TempDir(), "proj")
	if err != nil {
		t.Fatal(err)
	}
	parent := filepath.Dir(path)
	if err := os.Mkdir(parent, 0o700); err != nil {
		t.Fatal(err)
	}
	own := gidOf(t, parent)
	groups, err := os.Getgroups()
	if err != nil {
		t.Fatal(err)
	}
	changed := false
	for _, gid := range groups {
		if gid != own && os.Chown(parent, -1, gid) == nil {
			changed = true
			break
		}
	}
	if !changed {
		t.Log("the parent folder has the caller's own group: this run does not show that a mirror gets the group of its parent")
	}
	if err := os.Chmod(parent, os.ModeSetgid|0o750); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Lstat(parent); err != nil || fi.Mode() != os.ModeDir|os.ModeSetgid|0o750 {
		t.Fatalf("the parent folder has the mode %v (%v): this system does not keep the setgid bit, and the test needs it", fi.Mode(), err)
	}
	return path
}

// newReadersMirror creates a mirror that a group may read.
func newReadersMirror(t *testing.T) (gitenv.Git, *Mirror) {
	t.Helper()
	g := needGit(t)
	m, err := Create(context.Background(), g, readersPath(t), ForReaders())
	if err != nil {
		t.Fatalf("Create for readers: %v", err)
	}
	return g, m
}

// checkReadable fails the test for every entry of the mirror that its readers
// could not read, or could write, or that others could open, or that is not of
// the parent's group. It returns the paths of the files, below the mirror.
func checkReadable(t *testing.T, when string, m *Mirror) []string {
	t.Helper()
	gid := gidOf(t, filepath.Dir(m.Path()))
	var files []string
	err := filepath.WalkDir(m.Path(), func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		fi, err := d.Info()
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(m.Path(), p)
		if got := gidOf(t, p); got != gid {
			t.Errorf("%s: %s has the group %d, want %d", when, rel, got, gid)
		}
		if d.IsDir() {
			if fi.Mode() != os.ModeDir|os.ModeSetgid|0o750 {
				t.Errorf("%s: the folder %s has the mode %v, want 02750", when, rel, fi.Mode())
			}
			return nil
		}
		files = append(files, rel)
		if mode := fi.Mode(); !mode.IsRegular() || mode.Perm()&0o040 == 0 || mode.Perm()&0o027 != 0 {
			t.Errorf("%s: the file %s has the mode %v, want group read, no group write and nothing for others", when, rel, mode)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("%s: %v", when, err)
	}
	return files
}

// configIsUnset reports whether the mirror's config has no value for key.
func configIsUnset(t *testing.T, m *Mirror, key string) bool {
	t.Helper()
	_, err := runGit(context.Background(), m.Git(), gitenv.Cmd{
		GitDir: m.Path(), Args: []string{"config", "--get", key},
	}, nil, time.Minute, 1024)
	var ge *gitExit
	if err != nil && !errors.As(err, &ge) {
		t.Fatal(err)
	}
	return err != nil
}

// TestCreateForReadersModes holds that the whole mirror is readable by the
// group and nobody else, when it is new and after git wrote into it, under a
// umask that takes everything from the group and under one that takes nothing.
func TestCreateForReadersModes(t *testing.T) {
	for _, mask := range []int{0o077, 0} {
		t.Run(fmt.Sprintf("umask %03o", mask), func(t *testing.T) {
			setUmask(t, mask)
			ctx := context.Background()
			g, m := newReadersMirror(t)
			checkReadable(t, "after Create", m)
			if got := mirrorGit(t, g, m.Path(), nil, "config", "--get", "core.sharedRepository"); got != "0640" {
				t.Errorf("core.sharedRepository = %q, want 0640", got)
			}
			for _, kv := range settings {
				if got := mirrorGit(t, g, m.Path(), nil, "config", "--get", kv[0]); got != kv[1] {
					t.Errorf("config %s = %q, want %q", kv[0], got, kv[1])
				}
			}
			for _, key := range []string{"receive.denyDeletes", "receive.denyNonFastForwards"} {
				if !configIsUnset(t, m, key) {
					t.Errorf("%s is set", key)
				}
			}

			// A fetch of two branches. The second has more objects than git
			// unpacks (fetch.unpackLimit is 100), so a pack arrives as well.
			state := stateOf(m)
			lead := newLeadClone(t, g, state, "coder")
			planner := newPlanner(t)
			req := FetchRequest{StateRoot: state, Role: "coder", Project: "proj", Planner: planner}
			if _, err := m.Fetch(ctx, req); err != nil {
				t.Fatalf("Fetch: %v", err)
			}
			lead.git(t, "checkout", "--quiet", "-b", "feature/x")
			for i := 0; i < 120; i++ {
				if err := os.WriteFile(filepath.Join(lead.tree, fmt.Sprintf("many%d.txt", i)), []byte(fmt.Sprintln(i)), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			lead.git(t, "add", ".")
			lead.git(t, "commit", "--quiet", "--no-gpg-sign", "-m", "many")
			if _, err := m.Fetch(ctx, req); err != nil {
				t.Fatalf("second Fetch: %v", err)
			}
			checkReadable(t, "after the fetches", m)

			// The owner pushes an upstream branch with plain git. Its second
			// commit is new to the mirror and arrives as a loose object.
			src := newSource(t, g)
			fixtureGit(t, g, src.dir, "commit", "--quiet", "--no-gpg-sign", "--allow-empty", "-m", "upstream")
			pushed := fixtureGit(t, g, src.dir, "rev-parse", "HEAD")
			fixtureGit(t, g, src.dir, "push", "--quiet", m.Path(), "main:refs/heads/main")
			files := strings.Join(checkReadable(t, "after the push", m), "\n") + "\n"
			for _, want := range []string{
				"objects/" + pushed[:2] + "/" + pushed[2:] + "\n",
				"refs/heads/main\n", "refs/leads/coder/heads/feature/x\n", "logs/refs/heads/main\n", ".pack\n", ".idx\n",
			} {
				if !strings.Contains(files, want) {
					t.Errorf("the mirror has no file %q, so its mode was not looked at", want)
				}
			}
			if _, err := Open(ctx, g, m.Path()); err != nil {
				t.Errorf("Open without an option: %v", err)
			}
		})
	}
}

// TestCreateForReadersIsClosedUntilItIsDone holds that the group cannot enter
// the folder while git makes the repository. Under a umask that lets the group
// write, it could otherwise plant a file, or keep one open for writing.
func TestCreateForReadersIsClosedUntilItIsDone(t *testing.T) {
	setUmask(t, 0)
	real := needGit(t)
	path := readersPath(t)
	seen := filepath.Join(t.TempDir(), "seen")
	g := fakeGit(t, "stat -c %a '"+path+"' >> '"+seen+"'; '"+real.Path+"' \"$@\"; s=$?; stat -c %a '"+path+"' >> '"+seen+"'; exit $s")
	m, err := Create(context.Background(), g, path, ForReaders())
	if err != nil {
		t.Fatal(err)
	}
	checkReadable(t, "after Create", m)
	data, err := os.ReadFile(seen)
	if err != nil {
		t.Fatal(err)
	}
	// Two lines for each run: git init, the settings, and the two of Open.
	got := strings.Fields(string(data))
	making := 2 * (1 + len(settings) + len(readerSettings))
	if len(got) != making+4 {
		t.Fatalf("the modes seen are %v, want %d", got, making+4)
	}
	for i, mode := range got {
		want := "2700"
		if i >= making {
			want = "2750"
		}
		if mode != want {
			t.Errorf("mode %d of the folder is %s, want %s", i, mode, want)
		}
	}
}

func TestCreateForReadersNeedsAGroupFolder(t *testing.T) {
	g := needGit(t)
	for _, tc := range []struct {
		name   string
		mode   os.FileMode
		reason string
	}{
		{"no setgid bit", 0o750, "no setgid bit"},
		{"others may read", os.ModeSetgid | 0o755, "open to others"},
		{"others may enter", os.ModeSetgid | 0o751, "open to others"},
		{"the group may write", os.ModeSetgid | 0o770, "writable by its group"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := readersPath(t)
			if err := os.Chmod(filepath.Dir(path), tc.mode); err != nil {
				t.Fatal(err)
			}
			if _, err := Create(context.Background(), g, path, ForReaders()); err == nil || !strings.Contains(err.Error(), tc.reason) {
				t.Errorf("Create = %v, want a refusal that says %q", err, tc.reason)
			}
			if entries, err := os.ReadDir(filepath.Dir(path)); err != nil || len(entries) != 0 {
				t.Errorf("a refused Create left %v (%v)", entries, err)
			}
		})
	}
}

// TestShareTreeRefusals holds the checks of the fresh tree. A caller outside
// the group of the parent folder cannot be shown without root; its mark, a
// group that is not the parent's, is shown with the number of another group.
func TestShareTreeRefusals(t *testing.T) {
	_, m := newReadersMirror(t)
	gid := uint32(gidOf(t, filepath.Dir(m.Path())))
	if err := shareTree(m.Path(), gid); err != nil {
		t.Errorf("the group of the parent: %v", err)
	}
	if err := shareTree(m.Path(), gid+1); err == nil || !strings.Contains(err.Error(), "must belong to that group") {
		t.Errorf("another group: %v", err)
	}

	// An entry that is not a folder or a regular file. Create leaves nothing.
	real := needGit(t)
	path := readersPath(t)
	g := fakeGit(t, "ln -sf /nonexistent '"+path+"/planted'; exec '"+real.Path+"' \"$@\"")
	if _, err := Create(context.Background(), g, path, ForReaders()); err == nil || !strings.Contains(err.Error(), "not a folder or a regular file") {
		t.Errorf("a symlink in the new repository: %v", err)
	}
	if _, err := os.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a failed Create left its folder: %v", err)
	}
}

// TestCreateWithoutReadersIsAsBefore holds that a mirror without the option is
// for its own account, also in a parent folder that is made for readers.
func TestCreateWithoutReadersIsAsBefore(t *testing.T) {
	setUmask(t, 0o077)
	g := needGit(t)
	m, err := Create(context.Background(), g, readersPath(t))
	if err != nil {
		t.Fatal(err)
	}
	for rel, want := range map[string]os.FileMode{
		".": os.ModeDir | 0o700, "hooks": os.ModeDir | 0o700, "ataniq-mirror": 0o600, "config": 0o600, "HEAD": 0o600,
	} {
		if fi, err := os.Lstat(filepath.Join(m.Path(), rel)); err != nil || fi.Mode() != want {
			t.Errorf("%s has the mode %v (%v), want %v", rel, fi.Mode(), err, want)
		}
	}
	if !configIsUnset(t, m, "core.sharedRepository") {
		t.Error("core.sharedRepository is set")
	}
}

// TestOptionsOfTheOtherCall holds that an option given to the wrong one of
// Create and Open is an error before the path is looked at.
func TestOptionsOfTheOtherCall(t *testing.T) {
	g := needGit(t)
	ctx := context.Background()
	absent := readersPath(t)
	if _, err := Open(ctx, g, absent, ForReaders()); err == nil || errors.Is(err, ErrNotMirror) || !strings.Contains(err.Error(), "an option of Create") {
		t.Errorf("Open for readers = %v", err)
	}
	// Also where the parent folder is missing, which Create would report.
	for _, path := range []string{absent, filepath.Join(filepath.Dir(absent), "missing", "proj.git")} {
		if _, err := Create(ctx, g, path, OwnedBy(uint32(os.Geteuid()))); err == nil || !strings.Contains(err.Error(), "an option of Open") {
			t.Errorf("Create of a mirror of a named account = %v", err)
		}
	}
	if entries, err := os.ReadDir(filepath.Dir(absent)); err != nil || len(entries) != 0 {
		t.Errorf("a refused call left %v (%v)", entries, err)
	}
}

// TestOpenOwnedBy holds what Open accepts for a named account. The mirror
// belongs to the caller in every case; the number of another account is the
// case of a wrong owner, which needs no root this way.
func TestOpenOwnedBy(t *testing.T) {
	self := uint32(os.Geteuid())
	for _, tc := range []struct {
		name   string
		plant  plant
		uid    uint32
		reason string // a part of the refusal's text, or "" when it opens
	}{
		{"the mirror of the named account", nil, self, ""},
		{"closed to the group", chmod(0o700), self, ""},
		{"another account", nil, self + 1, "does not belong to the named account"},
		{"group writable", chmod(os.ModeSetgid | 0o770), self, "writable by its group or open to others"},
		{"others may read", chmod(os.ModeSetgid | 0o754), self, "writable by its group or open to others"},
		{"others may enter", chmod(os.ModeSetgid | 0o751), self, "writable by its group or open to others"},
		{"planted hook", writeFile("hooks/pre-receive", "#!/bin/sh\nexit 0\n"), self, "hooks folder is not empty"},
		{"planted setting", appendConfig("[core]\n\thooksPath = /x\n"), self, "core.hookspath"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g, m := newReadersMirror(t)
			if tc.plant != nil {
				tc.plant(t, g, m.Path())
			}
			_, err := Open(context.Background(), g, m.Path(), OwnedBy(tc.uid))
			if tc.reason == "" {
				if err != nil {
					t.Errorf("Open: %v", err)
				}
				return
			}
			if !errors.Is(err, ErrNotMirror) || !strings.Contains(err.Error(), tc.reason) {
				t.Errorf("Open = %v, want ErrNotMirror that says %q", err, tc.reason)
			}
		})
	}
}

// TestReadOnlyMirrorWritesNothing holds that a mirror opened with OwnedBy
// refuses to write before it does anything, although the test's account could
// write the folder, and that it can be read.
func TestReadOnlyMirrorWritesNothing(t *testing.T) {
	ctx := context.Background()
	g, m := newReadersMirror(t)
	state := stateOf(m)
	lead := newLeadClone(t, g, state, "coder")
	tip := lead.git(t, "rev-parse", "HEAD")
	req := FetchRequest{StateRoot: state, Role: "coder", Project: "proj", Planner: newPlanner(t)}
	if _, err := m.Fetch(ctx, req); err != nil {
		t.Fatal(err)
	}
	// A new commit, so that a fetch would have something to write. The lock
	// file of the first fetch goes, so that a new one would show.
	lead.commit(t, "more.txt", "more\n", "more")
	if err := os.Remove(m.lockPath()); err != nil {
		t.Fatal(err)
	}
	was := mirrorRefs(t, m)

	ro, err := Open(ctx, g, m.Path(), OwnedBy(uint32(os.Geteuid())))
	if err != nil {
		t.Fatal(err)
	}
	limited, err := ro.WithLimits(Limits{Timeout: time.Minute, MaxRefs: 10})
	if err != nil {
		t.Fatal(err)
	}
	for name, r := range map[string]*Mirror{"as opened": ro, "after WithLimits": limited} {
		if _, err := r.Fetch(ctx, req); !errors.Is(err, ErrReadOnly) {
			t.Errorf("%s: Fetch = %v, want ErrReadOnly", name, err)
		}
		// The two steps of a fetch that write the mirror refuse by themselves.
		if err := r.updateRefs(ctx, ""); !errors.Is(err, ErrReadOnly) {
			t.Errorf("%s: updateRefs = %v, want ErrReadOnly", name, err)
		}
		if err := r.fetchObjects(ctx, nil, nil); !errors.Is(err, ErrReadOnly) {
			t.Errorf("%s: fetchObjects = %v, want ErrReadOnly", name, err)
		}
		// No lock file and no staging folder.
		entries, err := os.ReadDir(filepath.Dir(m.Path()))
		if err != nil || len(entries) != 1 {
			t.Errorf("%s: the folder of the mirrors holds %v (%v), want the mirror alone", name, entries, err)
		}
		if got := mirrorRefs(t, m); !reflect.DeepEqual(got, was) {
			t.Errorf("%s: the refs are %v, want %v", name, got, was)
		}

		const branch = "refs/leads/coder/heads/main"
		if ref, err := r.Resolve(ctx, branch); err != nil || ref.ID != tip {
			t.Errorf("%s: Resolve = %+v, %v", name, ref, err)
		}
		if refs, err := r.LeadBranches(ctx, "coder"); err != nil || !reflect.DeepEqual(names(refs), []string{branch}) {
			t.Errorf("%s: LeadBranches = %v, %v", name, refs, err)
		}
		if roles, err := r.Roles(ctx); err != nil || !reflect.DeepEqual(roles, []string{"coder"}) {
			t.Errorf("%s: Roles = %v, %v", name, roles, err)
		}
		if up, err := r.Upstream(ctx); err != nil || len(up) != 0 {
			t.Errorf("%s: Upstream = %v, %v", name, up, err)
		}
	}
	// The control: the same request on the mirror as its owner opens it.
	if _, err := m.Fetch(ctx, req); err != nil {
		t.Errorf("the owner's fetch: %v", err)
	}
	if got := mirrorRefs(t, m); reflect.DeepEqual(got, was) {
		t.Error("the owner's fetch changed no ref, so the refusals above prove nothing")
	}
}

// TestGitReadsAnotherAccountsMirrorByGitDir holds that git reads a mirror of
// another account without a safe.directory setting, as this repository runs it.
//
// git refuses a repository of another account ("detected dubious ownership")
// only when it discovers the repository. One that --git-dir or GIT_DIR names is
// taken without that check, and gitenv always names it. git's own test variable
// GIT_TEST_ASSUME_DIFFERENT_OWNER makes it take every repository for one of
// another account. The control shows that the variable works in the git under
// test. git's manual promises none of this, so the test asks the installed git;
// it was written with git 2.56.1.
//
// The fetch of the verification script (package internal/intake/verify) goes
// from the mirror's path and starts git-upload-pack in the mirror. That passes
// here too. Some versions of git refuse it there; the check then gets no
// commit and gives no pass. The script discovers its own scratch repository,
// which the variable makes git doubt as well: without GIT_DIR the fetch fails,
// and the message names the scratch repository and not the mirror. In a real run
// the scratch repository belongs to the account that runs the check.
//
// What this does not show: two real accounts. That needs root and belongs to
// the proof on the dev server.
func TestGitReadsAnotherAccountsMirrorByGitDir(t *testing.T) {
	const other = "GIT_TEST_ASSUME_DIFFERENT_OWNER=1"
	f := newFixture(t)
	mirror := f.m.Path()
	run := func(dir string, env, argv []string) (int, string, string) {
		t.Helper()
		cmd := exec.Command(argv[0], argv[1:]...)
		cmd.Dir, cmd.Env = dir, env
		var out, errb strings.Builder
		cmd.Stdout, cmd.Stderr = &out, &errb
		if err := cmd.Run(); err != nil && cmd.ProcessState == nil {
			t.Fatal(err)
		}
		return cmd.ProcessState.ExitCode(), strings.TrimSpace(out.String()), errb.String()
	}
	t.Logf("git: %s", fixtureGit(t, f.g, t.TempDir(), "version"))

	// The control: git discovers the mirror.
	discover := []string{f.g.Path, "-C", mirror, "-c", "safe.bareRepository=all", "rev-parse", "--is-bare-repository"}
	if code, out, msg := run("", fixtureEnv(t), discover); code != 0 || out != "true" {
		t.Fatalf("the control without the variable: status %d, %q, %s", code, out, msg)
	}
	if code, _, msg := run("", append(fixtureEnv(t), other), discover); code != 128 || !strings.Contains(msg, "dubious ownership") {
		t.Fatalf("GIT_TEST_ASSUME_DIFFERENT_OWNER has no effect in this git, so this test proves nothing: status %d, %s", code, msg)
	}

	// The commands that read, as gitenv builds them.
	for _, tc := range []struct {
		args []string
		want string // a part of the output
	}{
		{[]string{"rev-parse", "--verify", "--end-of-options", "refs/heads/main"}, f.first},
		{[]string{"for-each-ref", listFormat, "--end-of-options", "refs/leads/"}, "refs/leads/coder/heads/feature/x"},
		{[]string{"rev-list", "--end-of-options", f.second}, f.first},
		{[]string{"cat-file", "commit", f.second}, "parent " + f.first},
		{[]string{"diff-tree", "-r", "--name-only", f.first, f.second}, "file.txt"},
	} {
		c := gitenv.Cmd{GitDir: mirror, Args: tc.args}
		argv, err := f.g.Argv(c)
		if err != nil {
			t.Fatal(err)
		}
		code, out, msg := run("", append(f.g.Env(c), other), argv)
		if code != 0 || !strings.Contains(out, tc.want) {
			t.Errorf("git %s: status %d, output %q without %q: %s", tc.args[0], code, out, tc.want, msg)
		}
	}

	// The fetch of the verification script, in its words.
	fresh, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	fixtureGit(t, f.g, fresh, "init", "--quiet", "--template=")
	fetch := []string{f.g.Path, "fetch", "--quiet", "--no-tags", "--", mirror, "+refs/leads/coder/heads/develop:refs/verify/tip"}
	env := append(fixtureEnv(t), other)
	code, _, msg := run(fresh, env, fetch)
	if code != 128 || !strings.Contains(msg, "dubious ownership") || !strings.Contains(msg, fresh) || strings.Contains(msg, mirror) {
		t.Errorf("the fetch into a repository that git discovers: status %d, want 128 and a message about %s alone: %s", code, fresh, msg)
	}
	if code, _, msg := run(fresh, append(env, "GIT_DIR="+filepath.Join(fresh, ".git")), fetch); code != 0 {
		t.Errorf("the fetch from the mirror: status %d: %s", code, msg)
	}
	if got := fixtureGit(t, f.g, fresh, "rev-parse", "refs/verify/tip"); got != f.second {
		t.Errorf("the fetched tip is %s, want %s", got, f.second)
	}
}
