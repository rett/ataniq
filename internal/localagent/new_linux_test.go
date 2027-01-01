package localagent

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"

	"ataniq/internal/leadholder/sandboxstart"
	"ataniq/internal/leadrole"
	"ataniq/internal/leadsandbox/mountpoints"
)

func TestCheckName(t *testing.T) {
	for _, name := range []string{"a", "notes", "a1", "a-b", "a--1", "x" + strings.Repeat("9", 30)} {
		if err := CheckName(name); err != nil {
			t.Errorf("refused %q: %v", name, err)
		}
		if !leadrole.ValidProject(name) {
			t.Errorf("%q cannot be the project of a role", name)
		}
	}
	for _, name := range []string{
		"", "1a", "-a", "a-", "A", "Notes", "a_b", "a.b", "a b", "a/b", "..", "a\n", "a\x00", "é", "aé",
		"x" + strings.Repeat("9", 31),
	} {
		refused(t, CheckName(name), "cannot be the name")
		f := newFixture(t)
		if _, err := f.open().New(name, "", f.tools); err == nil {
			t.Errorf("made an agent %q", name)
		}
		if _, err := os.Lstat(f.home + "/.local"); err == nil {
			t.Errorf("the refused name %q left folders", name)
		}
	}
}

func TestNewMakesTheAgent(t *testing.T) {
	f := newFixture(t)
	a := f.new("notes", "")
	if want := f.home + "/ataniq/notes"; a.Folder != want {
		t.Errorf("the folder is %s, want %s", a.Folder, want)
	}
	err := filepath.WalkDir(f.home+"/.local/state/ataniq", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		want := fs.FileMode(0o600)
		if d.IsDir() {
			want = fs.ModeDir | 0o700
		}
		if strings.HasPrefix(p, f.state()+"/clients/"+theClient().Program+"/") {
			want = want&fs.ModeDir | 0o555
		}
		if info.Mode() != want {
			t.Errorf("%s has mode %v, want %v", p, info.Mode(), want)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{a.Profile.Layout().Home(), a.HolderState} {
		if _, err := os.Stat(d); err != nil {
			t.Error(err)
		}
	}
	got, err := f.open().Load("notes")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, a) {
		t.Errorf("loaded %+v\nwant %+v", got, a)
	}
	// The start reads the same file.
	in, err := sandboxstart.ReadInputs(a.State + "/inputs.json")
	if err != nil || !reflect.DeepEqual(in, a.Inputs) {
		t.Errorf("the start reads %+v (%v)", in, err)
	}
	all, err := f.open().List()
	if want := []Entry{{Name: "notes", Folder: a.Folder, ClientVersion: testVersion}}; err != nil || !reflect.DeepEqual(all, want) {
		t.Errorf("the list is %+v (%v), want %+v", all, err, want)
	}
	_, err = f.open().New("notes", f.home+"/notes", f.tools)
	refused(t, err, `already an agent "notes"`)
	if !errors.Is(err, ErrExists) {
		t.Error("the refusal is not ErrExists")
	}
}

// What New made is what the steps of a first start accept.
func TestNewIsReadyForTheFirstStart(t *testing.T) {
	for _, git := range []bool{false, true} {
		f := newFixture(t)
		if git {
			f.write(f.home+"/notes/.git/config", "[core]\n", 0o644)
			f.mkdir(f.home + "/notes/.git/info")
		}
		a := f.new("notes", f.home+"/notes")
		if err := a.CheckFolder(); err != nil {
			t.Fatal(err)
		}
		if err := mountpoints.Prepare(a.Profile, mountpoints.PrepareOptions{NoLeadHasRun: true}); err != nil {
			t.Fatal(err)
		}
		if err := a.CheckFolder(); err != nil {
			t.Error(err)
		}
		rep, err := mountpoints.Check(a.Profile)
		if err != nil || !rep.OK() {
			t.Errorf("git %v: %v, %v", git, err, rep.Err())
		}
		if a, err = f.open().Load("notes"); err != nil {
			t.Fatalf("after the first start: %v", err)
		}
		if a.Profile.HasGitRows() != git {
			t.Errorf("git %v: the profile says %v", git, a.Profile.HasGitRows())
		}
	}
}

func TestFolders(t *testing.T) {
	for _, c := range []struct {
		name   string
		folder func(f *fixture) string
		words  []string // none: the folder is accepted
	}{
		{"a folder in the home", func(f *fixture) string { return f.home + "/notes" }, nil},
		{"with a slash at its end", func(f *fixture) string { return f.home + "/notes/" }, nil},
		{"not empty, with a dot folder in it", func(f *fixture) string {
			f.write(f.home+"/notes/.hidden/a.txt", "text", 0o644)
			return f.home + "/notes"
		}, nil},
		{"open to others", func(f *fixture) string { f.chmod(f.home+"/notes", 0o755); return f.home + "/notes" }, nil},
		{"a repository", func(f *fixture) string { f.repository("a = 1"); return f.home + "/notes" }, nil},
		{"by a home that is a link", func(f *fixture) string {
			f.link(f.home, f.base+"/linked")
			f.env["HOME"] = f.base + "/linked"
			return f.base + "/linked/notes"
		}, nil},
		{"the default folder, there and empty", func(f *fixture) string { f.mkdir(f.home + "/ataniq/new"); return "" }, nil},

		{"the default folder, with a file", func(f *fixture) string {
			f.write(f.home+"/ataniq/new/a.txt", "text", 0o644)
			return ""
		}, []string{"/ataniq/new is there and is not empty"}},
		{"the default folder, a link", func(f *fixture) string {
			f.mkdir(f.home + "/ataniq")
			f.link(f.home+"/notes", f.home+"/ataniq/new")
			return ""
		}, []string{"symbolic link"}},
		{"the folder above the default one, a link", func(f *fixture) string {
			f.link(f.home+"/notes", f.home+"/ataniq")
			return ""
		}, []string{"symbolic link"}},
		{"by half its path", func(f *fixture) string { return "notes" }, []string{"whole path"}},
		{"not text", func(f *fixture) string { f.mkdir(f.home + "/a\xff"); return f.home + "/a\xff" }, []string{"UTF-8"}},
		{"with a new line", func(f *fixture) string { f.mkdir(f.home + "/a\nb"); return f.home + "/a\nb" }, []string{"control character"}},
		{"the home", func(f *fixture) string { return f.home }, []string{"is the home folder itself"}},
		{"above the home", func(f *fixture) string { return f.base }, []string{"above the home folder"}},
		{"hidden", func(f *fixture) string { f.mkdir(f.home + "/.ssh"); return f.home + "/.ssh" }, []string{`".ssh"`}},
		{"in a hidden folder", func(f *fixture) string { f.mkdir(f.home + "/.a/b"); return f.home + "/.a/b" }, []string{`".a"`}},
		{"hidden, above Ataniq's state", func(f *fixture) string { return f.home + "/.local" },
			[]string{`/h/.local is hidden or lies in a hidden one`, `".local" begins with a dot`, "choose another folder"}},
		{"above a hidden home", func(f *fixture) string {
			f.mkdir(f.base + "/.x/home")
			f.env["HOME"] = f.base + "/.x/home"
			return f.base + "/.x"
		}, []string{"above the home folder"}},
		{"a system folder", func(f *fixture) string { return "/etc" }, []string{"system folder"}},
		{"the root", func(f *fixture) string { return "/" }, []string{"root"}},
		{"Ataniq's state", func(f *fixture) string {
			f.env["XDG_STATE_HOME"] = f.home + "/state"
			return f.home + "/state/ataniq/local"
		}, []string{"state root"}},
		{"the state of another mode", func(f *fixture) string {
			f.env["XDG_STATE_HOME"] = f.home + "/state"
			return f.home + "/state/ataniq/scratch"
		}, []string{"state root"}},
		{"above Ataniq's state", func(f *fixture) string {
			f.env["XDG_STATE_HOME"] = f.home + "/state"
			return f.home + "/state"
		}, []string{"state root"}},
		{"Ataniq's settings", func(f *fixture) string {
			f.env["XDG_CONFIG_HOME"] = f.home + "/settings"
			return f.home + "/settings/ataniq"
		}, []string{"settings folder"}},
		{"a link", func(f *fixture) string { f.link(f.home+"/notes", f.home+"/link"); return f.home + "/link" },
			[]string{"symbolic link", "/h/notes"}},
		{"behind a link", func(f *fixture) string {
			f.mkdir(f.home + "/notes/a")
			f.link(f.home+"/notes", f.home+"/link")
			return f.home + "/link/a"
		}, []string{"symbolic link", "/h/notes/a"}},
		{"not there", func(f *fixture) string { return f.home + "/none" }, []string{"/none does not exist", "make it first"}},
		{"a file", func(f *fixture) string { f.write(f.home+"/file", "", 0o644); return f.home + "/file" }, []string{"/file is not a folder"}},
		{"a worktree", func(f *fixture) string { f.write(f.home+"/notes/.git", "gitdir: x\n", 0o644); return f.home + "/notes" },
			[]string{"worktree or a submodule"}},
		{"another agent's", func(f *fixture) string { f.new("one", f.home+"/notes"); return f.home + "/notes" }, []string{`agent "one" already`}},
		{"in another agent's", func(f *fixture) string {
			f.mkdir(f.home + "/notes/a")
			f.new("one", f.home+"/notes")
			return f.home + "/notes/a"
		}, []string{`agent "one"`, "one in the other"}},
		{"above another agent's", func(f *fixture) string {
			f.new("one", "")
			return f.home + "/ataniq"
		}, []string{`agent "one"`, "one in the other"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t)
			folder := c.folder(f)
			s := f.open()
			before := names(t, s)
			a, err := s.New("new", folder, f.tools)
			if c.words != nil {
				refused(t, err, c.words...)
				if after := names(t, s); after != before {
					t.Errorf("the agents are %q, were %q", after, before)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if !strings.HasPrefix(a.Folder, f.home+"/") {
				t.Errorf("the folder is %s", a.Folder)
			}
			if _, err := f.open().Load("new"); err != nil {
				t.Error(err)
			}
		})
	}
}

// The folder can change after the agent was made.
func TestCheckFolderLater(t *testing.T) {
	for _, c := range []struct {
		name   string
		git    bool
		change func(f *fixture, dir string)
		words  string
	}{
		{"removed", false, func(f *fixture, dir string) { f.remove(dir) }, "does not exist"},
		{"a link now", false, func(f *fixture, dir string) { f.remove(dir); f.link(f.home, dir) }, "symbolic link"},
		{"a repository now", false, func(f *fixture, dir string) { f.mkdir(dir + "/.git") }, "was not there when"},
		{"no repository now", true, func(f *fixture, dir string) { f.remove(dir + "/.git") }, "is gone"},
		{"the login is open to others", false, func(f *fixture, dir string) { f.chmod(f.state()+"/leads/notes-lead/home", 0o755) }, "open to you alone"},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t)
			dir := f.home + "/notes"
			if c.git {
				f.repository("a = 1")
			}
			a := f.new("notes", dir)
			c.change(f, dir)
			refused(t, a.CheckFolder(), c.words)
		})
	}
}

// A New is ended after each of its steps in turn. There is never half an agent,
// and the next New makes a whole one.
func TestInterruptedNew(t *testing.T) {
	errStop := errors.New("ended here")
	for stop := 1; ; stop++ {
		f := newFixture(t)
		s := f.open()
		n := 0
		s.step = func(string) error {
			if n++; n == stop {
				return errStop
			}
			return nil
		}
		_, err := s.New("notes", "", f.tools)
		if err == nil {
			if stop < 8 {
				t.Errorf("a New has only %d steps", stop-1)
			}
			return
		}
		if !errors.Is(err, errStop) {
			t.Fatal(err)
		}
		if got := names(t, f.open()); got != "" {
			t.Errorf("step %d left the agents %q", stop, got)
		}
		if _, err := f.open().Load("notes"); !errors.Is(err, ErrNoAgent) {
			t.Errorf("step %d: Load says %v", stop, err)
		}
		// A file that was cut short.
		f.write(f.state()+"/agents/notes/inputs.json", "{", 0o600)
		f.write(f.state()+"/agents/record.new", "{", 0o600)
		want := f.new("notes", "")
		if got, err := f.open().Load("notes"); err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("step %d: loaded %+v (%v)", stop, got, err)
		}
	}
}

// A copy of the client that was cut short is made again.
func TestInterruptedCopy(t *testing.T) {
	name := theClient().Program
	for _, c := range []struct {
		what string
		make func(f *fixture, dir string)
	}{
		{"a folder", func(f *fixture, dir string) { f.mkdir(dir) }},
		{"half a file", func(f *fixture, dir string) { f.write(dir+"/bin/"+name, "\x7fEL", 0o600) }},
		{"all but the name", func(f *fixture, dir string) {
			f.write(dir+"/bin/"+name, "\x7fELF", 0o555)
			f.chmod(dir+"/bin", 0o555)
			f.chmod(dir, 0o555)
		}},
	} {
		t.Run(c.what, func(t *testing.T) {
			f := newFixture(t)
			c.make(f, f.state()+"/clients/"+name+"/new")
			f.new("notes", "")
			if _, err := f.open().Load("notes"); err != nil {
				t.Error(err)
			}
			if _, err := os.Lstat(f.state() + "/clients/" + name + "/new"); !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("the unfinished copy is still there: %v", err)
			}
		})
	}
}

// Nothing that Ataniq did not write is overwritten, and no link is followed.
func TestForeignFiles(t *testing.T) {
	program := theClient().Program
	for _, c := range []struct {
		name string
		path string // below the state root
		link bool
		word string
	}{
		{"a login without a record", "leads/notes-lead/config/" + program + "/login", false, "record is lost"},
		{"a file in the home", "leads/notes-lead/home/a.txt", false, "record is lost"},
		{"a git copy", "leads/notes-lead/gitmeta/config", false, "record is lost"},
		{"an epoch", "agents/notes/epoch", false, "record is lost"},
		{"a second git file", "agents/notes/git/other", false, "record is lost"},
		{"a link for a file", "agents/notes/inputs.json", true, "not a regular file"},
		{"a link for the agent", "agents/notes", true, "symbolic link"},
		{"a link for all agents", "leads", true, "symbolic link"},
		{"a link for the clients", "clients", true, "symbolic link"},
		{"a link for the state root", "", true, "symbolic link"},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t)
			p := filepath.Join(f.state(), c.path)
			target := f.base + "/target"
			f.mkdir(target)
			if c.link {
				f.link(target, p)
			} else {
				f.write(p, "mine", 0o600)
			}
			_, err := f.open().New("notes", "", f.tools)
			refused(t, err, c.word)
			if c.link {
				if got, err := os.Readlink(p); err != nil || got != target {
					t.Errorf("the link is %q (%v)", got, err)
				}
			} else if b, err := os.ReadFile(p); err != nil || string(b) != "mine" {
				t.Errorf("the file holds %q (%v)", b, err)
			}
			if left, err := os.ReadDir(target); err != nil || len(left) > 0 {
				t.Errorf("behind the link there is now %v (%v)", left, err)
			}
		})
	}
}

func TestTwoAtOnce(t *testing.T) {
	f := newFixture(t)
	const n = 6
	errs := make([]error, 2*n)
	var wg sync.WaitGroup
	for i := range errs {
		// Half of them want the same name, the others one of their own. Each has
		// its own store, as each command has.
		name := "same"
		if i >= n {
			name = "own-" + string(rune('a'+i))
		}
		s := f.open()
		wg.Go(func() { _, errs[i] = s.New(name, "", f.tools) })
	}
	wg.Wait()
	made := 0
	for i, err := range errs {
		switch {
		case err == nil && i < n:
			made++
		case err != nil && (i >= n || !errors.Is(err, ErrExists)):
			t.Errorf("call %d: %v", i, err)
		}
	}
	if made != 1 {
		t.Errorf("%d calls made the same agent", made)
	}
	all, err := f.open().List()
	if err != nil || len(all) != n+1 {
		t.Fatalf("the agents are %+v (%v)", all, err)
	}
	for _, e := range all {
		if _, err := f.open().Load(e.Name); err != nil {
			t.Error(err)
		}
	}
}

func TestLongRuntimeFolder(t *testing.T) {
	f := newFixture(t)
	f.env["XDG_RUNTIME_DIR"] = f.base + "/" + strings.Repeat("r", 80)
	f.mkdir(f.env["XDG_RUNTIME_DIR"])
	_, err := f.open().New("notes", "", f.tools)
	refused(t, err, "too long for a socket")
}
