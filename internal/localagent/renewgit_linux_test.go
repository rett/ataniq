package localagent

import (
	"errors"
	"io/fs"
	"os"
	"reflect"
	"strings"
	"testing"

	"ataniq/internal/leadsandbox/mountpoints"
)

// repository makes a .git as "git init" does, with a line of its own.
func (f *fixture) repository(line string) {
	f.t.Helper()
	git := f.home + "/notes/.git"
	f.write(git+"/config", "[core]\n\t"+line+"\n", 0o644)
	f.write(git+"/HEAD", "ref: refs/heads/main\n", 0o644)
	f.write(git+"/info/exclude", "# none\n", 0o644)
	f.write(git+"/hooks/pre-commit.sample", "#!/bin/sh\n", 0o755)
}

// hasRun is the agent "notes" after its first start, signed in.
func (f *fixture) hasRun() Agent {
	f.t.Helper()
	a := f.new("notes", f.home+"/notes")
	if err := mountpoints.Prepare(a.Profile, mountpoints.PrepareOptions{NoLeadHasRun: true}); err != nil {
		f.t.Fatal(err)
	}
	f.write(f.login(), "a secret", 0o600)
	f.write(a.State+"/epoch", "7\n", 0o600)
	return a
}

func (f *fixture) login() string {
	return f.state() + "/leads/notes-lead/config/" + theClient().Program + "/.credentials.json"
}

func (f *fixture) gitMeta() string { return f.state() + "/leads/notes-lead/gitmeta" }

// fits checks that a later start accepts the agent as it is, with the copy of the
// repository's settings or, with an empty line, without a repository.
func (f *fixture) fits(what, line string) {
	f.t.Helper()
	a, err := f.open().Load("notes")
	if err != nil {
		f.t.Fatalf("%s: %v", what, err)
	}
	if a.GitChanged() || a.Profile.HasGitRows() != (line != "") {
		f.t.Errorf("%s: the record does not fit the folder", what)
	}
	if err := a.CheckFolder(); err != nil {
		f.t.Errorf("%s: %v", what, err)
	}
	if rep, err := mountpoints.Check(a.Profile); err != nil || !rep.OK() {
		f.t.Errorf("%s: %v, %v", what, err, rep.Err())
	}
	if line != "" {
		if b, err := os.ReadFile(f.gitMeta() + "/config"); err != nil || !strings.Contains(string(b), line) {
			f.t.Errorf("%s: the copy is %q (%v), want one with %q", what, b, err, line)
		}
	}
	if b, err := os.ReadFile(f.login()); err != nil || string(b) != "a secret" {
		f.t.Errorf("%s: the login is %q (%v)", what, b, err)
	}
	if b, err := os.ReadFile(a.State + "/epoch"); err != nil || string(b) != "7\n" {
		f.t.Errorf("%s: the epoch is %q (%v)", what, b, err)
	}
}

func TestGitComesAndGoes(t *testing.T) {
	f := newFixture(t)
	f.hasRun()
	renew := func(line string) {
		t.Helper()
		folder := f.everything(f.home + "/notes")
		if a, err := f.open().Load("notes"); err != nil || !a.GitChanged() {
			t.Fatalf("the change is not seen (%v)", err)
		}
		got, err := f.open().RenewGit("notes")
		if err != nil {
			t.Fatal(err)
		}
		same(t, "the user's folder", f.everything(f.home+"/notes"), folder)
		f.fits(line, line)
		if a, err := f.open().Load("notes"); err != nil || !reflect.DeepEqual(a, got) {
			t.Errorf("loaded %+v (%v), want %+v", a, err, got)
		}
		s := f.open()
		s.step = func(string) error { return errStop }
		if _, err := s.RenewGit("notes"); err != nil {
			t.Errorf("a second call does something: %v", err)
		}
	}
	f.repository("one = 1")
	renew("one = 1")
	f.remove(f.home + "/notes/.git")
	renew("")
	if _, err := os.Lstat(f.gitMeta()); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the copy is still in its place: %v", err)
	}
	if b, err := os.ReadFile(f.gitMeta() + ".old-1/config"); err != nil || !strings.Contains(string(b), "one = 1") {
		t.Errorf("the copy was not set aside: %q (%v)", b, err)
	}
	f.repository("two = 2")
	renew("two = 2")
}

func TestGitWithoutHooks(t *testing.T) {
	f := newFixture(t)
	f.hasRun()
	f.repository("one = 1")
	f.remove(f.home + "/notes/.git/hooks")
	want := f.everything(f.home + "/notes")
	if _, err := f.open().RenewGit("notes"); err != nil {
		t.Fatal(err)
	}
	f.fits("no hooks", "one = 1")
	if err := os.Remove(f.home + "/notes/.git/hooks"); err != nil {
		t.Errorf("no empty .git/hooks was made: %v", err)
	}
	same(t, "the user's folder", f.everything(f.home+"/notes"), want)
}

// What the rules refuse stays refused, and changes nothing.
func TestRenewGitRefusals(t *testing.T) {
	for _, c := range []struct {
		name   string
		had    bool // a .git when the agent was made
		change func(f *fixture, dir string)
		words  []string
	}{
		{"a .git file", false, func(f *fixture, dir string) { f.write(dir+"/.git", "gitdir: x\n", 0o644) },
			[]string{"worktree or a submodule", "move .git away"}},
		{"a .git link", false, func(f *fixture, dir string) { f.link(f.base, dir+"/.git") },
			[]string{"/notes/.git is a symbolic link", "move .git away"}},
		{"an include", false, func(f *fixture, dir string) { f.repository("a = 1\n[include]\n\tpath = ../x") },
			[]string{"/.git/config has an include section", "Remove that section", "move .git away"}},
		{"a config link", false, func(f *fixture, dir string) {
			f.repository("a = 1")
			f.remove(dir + "/.git/config")
			f.link(f.base+"/x", dir+"/.git/config")
		}, []string{"/.git/config is a symbolic link", "move .git away"}},
		{"a commondir", false, func(f *fixture, dir string) {
			f.repository("a = 1")
			f.write(dir+"/.git/commondir", "../x\n", 0o644)
		}, []string{"/.git/commondir sends git to another folder", "move .git away"}},
		{"half a repository", false, func(f *fixture, dir string) { f.mkdir(dir + "/.git") },
			[]string{"/.git was not there when", "/.git/config does not exist", "Move .git away"}},
		{"too much", false, func(f *fixture, dir string) {
			f.repository(strings.Repeat("#", 1<<20))
		}, []string{"/.git/config cannot be used", "move .git away"}},
		{"the whole folder is gone", true, func(f *fixture, dir string) { f.remove(dir) },
			[]string{"does not exist", "make it first"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t)
			if c.had {
				f.repository("a = 1")
			}
			f.hasRun()
			c.change(f, f.home+"/notes")
			before := f.everything(f.home)
			_, err := f.open().RenewGit("notes")
			refused(t, err, c.words...)
			same(t, "after the refusal", f.everything(f.home), before)
		})
	}
}

// What a first start would refuse, New refuses with the same words, and it makes
// nothing.
func TestNewRefusesTheGit(t *testing.T) {
	for _, c := range []struct {
		name   string
		change func(f *fixture, git string)
		words  []string
	}{
		{"a file", func(f *fixture, git string) { f.remove(git); f.write(git, "gitdir: x\n", 0o644) },
			[]string{"/.git is a file", "worktree or a submodule"}},
		{"a link", func(f *fixture, git string) { f.remove(git); f.link(f.base, git) },
			[]string{"/.git is a symbolic link", "move .git away"}},
		{"an include", func(f *fixture, git string) { f.write(git+"/config", "[include]\n\tpath = ../x\n", 0o644) },
			[]string{"/.git/config has an include section", "Remove that section"}},
		{"a hooks link", func(f *fixture, git string) { f.remove(git + "/hooks"); f.link(f.base, git+"/hooks") },
			[]string{"/.git/hooks is a symbolic link"}},
		{"a commondir", func(f *fixture, git string) { f.write(git+"/commondir", "../x\n", 0o644) },
			[]string{"/.git/commondir sends git to another folder"}},
		{"half a repository", func(f *fixture, git string) { f.remove(git + "/info") },
			[]string{"/.git is not a whole repository", "/.git/info does not exist", "Move .git away"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t)
			f.repository("a = 1")
			c.change(f, f.home+"/notes/.git")
			before := f.everything(f.base)
			_, err := f.open().New("notes", f.home+"/notes", f.tools)
			refused(t, err, c.words...)
			same(t, "after the refusal", f.everything(f.base), before)
		})
	}
}

// A RenewGit is ended at each of its steps in turn, and the folder can change
// again before the next one. A copy of a repository that is gone is not used.
func TestInterruptedRenewGit(t *testing.T) {
	for _, c := range []struct {
		name      string
		had, last string // the repository before, and at the next open
		steps     int
	}{
		{"came", "", "one = 1", 3},
		{"came, and is another one", "", "two = 2", 3},
		{"came and went", "", "", 3},
		{"went", "one = 1", "", 2},
	} {
		t.Run(c.name, func(t *testing.T) {
			for stop := 1; ; stop++ {
				f := newFixture(t)
				if c.had != "" {
					f.repository(c.had)
				}
				f.hasRun()
				if c.had == "" {
					f.repository("one = 1")
				} else {
					f.remove(f.home + "/notes/.git")
				}
				s := f.open()
				n := 0
				s.step = func(string) error {
					if n++; n == stop {
						return errStop
					}
					return nil
				}
				if _, err := s.RenewGit("notes"); err == nil {
					if stop != c.steps+1 {
						t.Errorf("it has %d steps", stop-1)
					}
					return
				} else if !errors.Is(err, errStop) {
					t.Fatal(err)
				}
				f.write(f.state()+"/agents/"+newFile, "{", 0o600)
				f.write(f.gitMeta()+".tmp/config", "[co", 0o600)

				recorded, err := f.open().Load("notes")
				if err != nil {
					t.Fatalf("step %d: %v", stop, err)
				}
				f.remove(f.home + "/notes/.git")
				if c.last != "" {
					f.repository(c.last)
				}
				if c.last == "two = 2" && recorded.Profile.HasGitRows() {
					continue // the record already knew the first one, and all was done
				}
				if _, err := f.open().RenewGit("notes"); err != nil {
					t.Fatalf("step %d: %v", stop, err)
				}
				f.fits(c.name, c.last)
			}
		})
	}
}

func TestGitIsMadeAnew(t *testing.T) {
	f := newFixture(t)
	git, away := f.home+"/notes/.git", f.home+"/notes/away"
	move := func(from, to string) {
		t.Helper()
		if err := os.Rename(from, to); err != nil {
			t.Fatal(err)
		}
	}
	f.repository("one = 1")
	f.hasRun()

	// The same one, moved away and back or worked with, is no new one.
	move(git, away)
	move(away, git)
	f.write(git+"/index", "x", 0o644)
	f.write(git+"/config", "[core]\n\tlater = 1\n", 0o644)
	f.fits("the same one", "one = 1")

	move(git, away)
	f.repository("two = 2")
	a, err := f.open().Load("notes")
	if err != nil || !a.GitChanged() {
		t.Fatalf("the new one is not seen (%v)", err)
	}
	refused(t, a.CheckFolder(), "not the one that Ataniq made its protected copy of", "open the agent")
	if _, err := f.open().RenewGit("notes"); err != nil {
		t.Fatal(err)
	}
	f.fits("made anew", "two = 2")
	if b, err := os.ReadFile(f.gitMeta() + ".old-1/config"); err != nil || !strings.Contains(string(b), "one = 1") {
		t.Errorf("the old copy was not set aside: %q (%v)", b, err)
	}

	// A refused one changes nothing.
	f.remove(git)
	f.repository("a = 1\n[include]\n\tpath = ../x")
	before := f.everything(f.home)
	_, err = f.open().RenewGit("notes")
	refused(t, err, "/.git/config has an include section")
	same(t, "after the refusal", f.everything(f.home), before)
}

// The call is ended at each step, and then the user puts the first one back.
func TestInterruptedRenewOfAGitMadeAnew(t *testing.T) {
	for stop := 1; ; stop++ {
		f := newFixture(t)
		git, away := f.home+"/notes/.git", f.home+"/notes/away"
		f.repository("one = 1")
		f.hasRun()
		if err := os.Rename(git, away); err != nil {
			t.Fatal(err)
		}
		f.repository("two = 2")
		s := f.open()
		n := 0
		s.step = func(string) error {
			if n++; n == stop {
				return errStop
			}
			return nil
		}
		if _, err := s.RenewGit("notes"); err == nil {
			if stop != 6 {
				t.Errorf("it has %d steps", stop-1)
			}
			return
		} else if !errors.Is(err, errStop) {
			t.Fatal(err)
		}
		f.remove(git)
		if err := os.Rename(away, git); err != nil {
			t.Fatal(err)
		}
		if _, err := f.open().RenewGit("notes"); err != nil {
			t.Fatalf("step %d: %v", stop, err)
		}
		f.fits("the first one again", "one = 1")
	}
}

// An update does not take a .git made anew for the one it has a copy of.
func TestUpdateAndGitMadeAnew(t *testing.T) {
	f := newFixture(t)
	f.repository("one = 1")
	f.install(1)
	if _, err := f.version(1).New("notes", f.home+"/notes", f.tools); err != nil {
		t.Fatal(err)
	}
	f.remove(f.home + "/notes/.git")
	f.repository("two = 2")
	f.install(2)
	if a, err := f.version(2).Renew("notes", f.tools); err != nil || !a.GitChanged() {
		t.Errorf("the new .git is not seen after the renewal (%v)", err)
	}
}

// The copy that an ended call left is not used for a later repository.
func TestCopyThatWasNotSetAside(t *testing.T) {
	f := newFixture(t)
	f.repository("one = 1")
	f.hasRun()
	f.remove(f.home + "/notes/.git")
	s := f.open()
	n := 0
	s.step = func(string) error {
		if n++; n == 2 {
			return errStop
		}
		return nil
	}
	if _, err := s.RenewGit("notes"); !errors.Is(err, errStop) {
		t.Fatal(err)
	}
	f.fits("the copy is still there", "")
	if _, err := os.Lstat(f.gitMeta()); err != nil {
		t.Fatalf("the test wants the old copy in its place: %v", err)
	}
	f.repository("two = 2")
	if _, err := f.open().RenewGit("notes"); err != nil {
		t.Fatal(err)
	}
	f.fits("another repository", "two = 2")
}

// Both can happen between two starts.
func TestUpdateAndGit(t *testing.T) {
	f := newFixture(t)
	f.older()
	f.repository("one = 1")
	s := f.version(2)
	if _, err := s.RenewGit("notes"); !errors.Is(err, ErrOutdated) {
		t.Errorf("RenewGit says %v", err)
	}
	a, err := s.Renew("notes", f.tools)
	if err != nil || !a.GitChanged() {
		t.Fatalf("the .git is not seen after the renewal (%v)", err)
	}
	if a, err = s.RenewGit("notes"); err != nil {
		t.Fatal(err)
	}
	if got, err := s.Load("notes"); err != nil || !reflect.DeepEqual(got, a) || !got.Profile.HasGitRows() {
		t.Errorf("loaded %+v (%v)", got, err)
	}
}
