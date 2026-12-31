package localagent

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

// used is the agent "notes" beside another one, after a start, with all that an
// agent can leave in its home. The user's folder has a repository.
func (f *fixture) used() Agent {
	f.t.Helper()
	f.repository("a = 1")
	a := f.hasRun()
	f.new("other", "")
	if err := a.MakeRuntimeFolders(); err != nil {
		f.t.Fatal(err)
	}
	f.write(a.Runtime+"/ticket-writer", "x", 0o600)
	home := a.Profile.Layout().Home()
	f.write(home+"/mod/a/x.go", "x", 0o444)
	f.write(home+"/.1/.2/.3/x", "x", 0o600) // names that flatten gives too
	f.link(f.home+"/notes", home+"/mod/a/folder")
	f.link(f.base+"/opt", home+"/opt")
	f.link("/nowhere", home+"/mod/nowhere")
	if err := unix.Mkfifo(home+"/fifo", 0o600); err != nil {
		f.t.Fatal(err)
	}
	f.chmod(home+"/mod/a", 0o555)
	f.chmod(home+"/mod", 0)
	f.write(f.gitMeta()+".old-1/config", "x", 0o600)
	return a
}

// gone checks that nothing of "notes" is left and that all else is as it was.
func (f *fixture) gone(what string, before map[string]string) {
	f.t.Helper()
	for _, root := range []string{f.state(), f.base + "/r"} {
		filepath.WalkDir(root, func(p string, _ fs.DirEntry, err error) error {
			if err != nil {
				f.t.Error(err)
			} else if strings.Contains(filepath.Base(p), "notes") {
				f.t.Errorf("%s: %s is left", what, p)
			}
			return nil
		})
	}
	same(f.t, what, f.others(), before)
	if got := names(f.t, f.open()); got != "other" {
		f.t.Errorf("%s: the agents are %q", what, got)
	}
	if _, err := f.open().Load("other"); err != nil {
		f.t.Errorf("%s: %v", what, err)
	}
}

// others is all that a removal of "notes" may not touch.
func (f *fixture) others() map[string]string {
	f.t.Helper()
	return f.everything(f.home+"/notes", f.home+"/ataniq", f.base+"/opt",
		f.state()+"/agents/other", f.state()+"/agents/other.json", f.state()+"/leads/other-lead")
}

func TestRemove(t *testing.T) {
	f := newFixture(t)
	f.used()
	before := f.others()
	if err := f.open().Remove("notes"); err != nil {
		t.Fatal(err)
	}
	f.gone("removed", before)
	if err := f.open().Remove("notes"); !errors.Is(err, ErrNoAgent) {
		t.Errorf("a second Remove says %v", err)
	}
	f.new("notes", f.home+"/notes")
}

// A Remove is ended after each of its steps in turn. The agent stays in the list
// and cannot be loaded, and the next Remove does the rest.
func TestInterruptedRemove(t *testing.T) {
	for stop := 1; ; stop++ {
		f := newFixture(t)
		a := f.used()
		before := f.others()
		s := f.open()
		n := 0
		s.step = func(string) error {
			if n++; n == stop {
				return errStop
			}
			return nil
		}
		err := s.Remove("notes")
		if err == nil {
			if stop != 9 {
				t.Errorf("a Remove has %d steps", stop-1)
			}
			return
		}
		if !errors.Is(err, errStop) {
			t.Fatal(err)
		}
		err = f.open().Remove("notes")
		if stop == 8 && errors.Is(err, ErrNoAgent) {
			err = nil // the record was gone, and with it all
		}
		if err != nil {
			t.Fatalf("after step %d: %v", stop, err)
		}
		f.gone("after an interruption", before)
		// From the third step on, the agent's own folders are gone.
		if stop >= 3 && a.CheckFolder() == nil {
			t.Errorf("after step %d the agent could be started", stop)
		}
	}
}

func TestRemoveOfADamagedAgent(t *testing.T) {
	for _, c := range []struct {
		name   string
		known  bool // the folder that it works in
		change func(f *fixture, at string)
	}{
		{"half a record", false, func(f *fixture, at string) { f.write(at+"agents/notes.json", "{", 0o600) }},
		{"another folder in the record", false, func(f *fixture, at string) {
			f.change(at+"agents/notes.json", f.home+"/notes", f.home+"/ataniq")
		}},
		{"a record of a newer Ataniq", false, func(f *fixture, at string) {
			f.change(at+"agents/notes.json", `"version": 1,`, `"version": 9,`)
		}},
		{"a link for the record", false, func(f *fixture, at string) {
			f.remove(at + "agents/notes.json")
			f.link(f.exe, at+"agents/notes.json")
		}},
		{"a folder for the record", false, func(f *fixture, at string) {
			f.remove(at + "agents/notes.json")
			f.write(at+"agents/notes.json/x", "x", 0o600)
		}},
		{"changed settings", true, func(f *fixture, at string) { f.write(at+"agents/notes/settings.json", "{}", 0o600) }},
		{"no state", true, func(f *fixture, at string) { f.remove(at + "agents/notes") }},
		{"a link for the state", true, func(f *fixture, at string) {
			f.remove(at + "agents/notes")
			f.link(f.base+"/opt", at+"agents/notes")
		}},
		{"a link for its own folders", true, func(f *fixture, at string) {
			f.chmod(at+"leads/notes-lead/home/mod", 0o700)
			f.chmod(at+"leads/notes-lead/home/mod/a", 0o700)
			f.remove(at + "leads/notes-lead")
			f.link(f.home+"/notes", at+"leads/notes-lead")
		}},
		{"no folder for the mirrors", true, func(f *fixture, at string) { f.remove(at + "mirrors") }},
		{"no user's folder", true, func(f *fixture, at string) { f.remove(f.home + "/notes"); f.mkdir(f.home + "/notes") }},
		{"no runtime folder", true, func(f *fixture, at string) { f.remove(f.base + "/r/ataniq") }},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t)
			a := f.used()
			c.change(f, f.state()+"/")
			before := f.others()
			got, err := f.open().Places("notes")
			if err != nil {
				t.Fatal(err)
			}
			if want := map[bool]string{true: a.Folder}[c.known]; got.Folder != want || got.State != a.State {
				t.Errorf("the places are %+v", got)
			}
			if err := f.open().Remove("notes"); err != nil {
				t.Fatal(err)
			}
			f.gone(c.name, before)
		})
	}
}

// Ataniq's own folders are not behind links.
func TestRemoveFollowsNoLink(t *testing.T) {
	for _, dir := range []string{"leads", "mirrors", "mailbox", "pub", "agents"} {
		f := newFixture(t)
		f.used()
		away := f.base + "/away"
		if err := os.Rename(f.state()+"/"+dir, away); err != nil {
			t.Fatal(err)
		}
		f.link(away, f.state()+"/"+dir)
		var before []string
		entries, _ := os.ReadDir(away)
		for _, e := range entries {
			before = append(before, e.Name())
		}
		err := f.open().Remove("notes")
		refused(t, err, "/"+dir, "symbolic link")
		entries, _ = os.ReadDir(away)
		if len(entries) != len(before) {
			t.Errorf("%s: there was %q, and now %v", dir, before, entries)
		}
	}
}

func TestRemoveOfNoAgent(t *testing.T) {
	f := newFixture(t)
	for _, other := range []string{"one", "two"} {
		if err := f.open().Remove("notes"); !errors.Is(err, ErrNoAgent) {
			t.Errorf("Remove says %v", err)
		}
		if _, err := f.open().Places("notes"); !errors.Is(err, ErrNoAgent) {
			t.Errorf("Places says %v", err)
		}
		f.new(other, "")
	}
	refused(t, f.open().Remove("../notes"), "cannot be the name")
}

// An agent can make folders in folders deeper than a path can name.
func TestRemoveOfDeepFolders(t *testing.T) {
	f := newFixture(t)
	a := f.new("notes", "")
	dir, err := unix.Open(a.Profile.Layout().Home(), unix.O_PATH|unix.O_DIRECTORY, 0)
	if err != nil {
		t.Fatal(err)
	}
	for range 5000 {
		if err := unix.Mkdirat(dir, "d", 0o700); err != nil {
			t.Fatal(err)
		}
		next, err := unix.Openat(dir, "d", unix.O_PATH|unix.O_DIRECTORY, 0)
		if err != nil {
			t.Fatal(err)
		}
		unix.Close(dir)
		dir = next
	}
	unix.Close(dir)
	if err := f.open().Remove("notes"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(f.state() + "/leads/notes-lead"); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the agent's folders are still there: %v", err)
	}
}

// copies are the versions of the client that Ataniq keeps.
func (f *fixture) copies() string {
	f.t.Helper()
	entries, err := os.ReadDir(f.state() + "/clients/" + theClient().Program)
	if err != nil {
		f.t.Fatal(err)
	}
	var out []string
	for _, e := range entries {
		out = append(out, e.Name())
	}
	return strings.Join(out, " ")
}

// twoVersions are the agents "one" and "two" of the version 1, with the client
// of the version 2 installed, and what an interrupted copy left.
func (f *fixture) twoVersions() *Store {
	f.t.Helper()
	f.install(1)
	for _, name := range []string{"one", "two"} {
		if _, err := f.version(1).New(name, "", f.tools); err != nil {
			f.t.Fatal(err)
		}
	}
	f.install(2)
	f.write(f.state()+"/clients/"+theClient().Program+"/new/bin/half", "x", 0o600)
	return f.version(2)
}

func (f *fixture) wantCopies(what, want string) {
	f.t.Helper()
	if got := f.copies(); got != want {
		f.t.Errorf("%s: the copies are %q, want %q", what, got, want)
	}
}

func TestCopiesThatNoAgentNeeds(t *testing.T) {
	f := newFixture(t)
	s := f.twoVersions()
	renew := func(name string) {
		t.Helper()
		if _, err := s.Renew(name, f.tools); err != nil {
			t.Fatal(err)
		}
	}
	renew("one")
	f.wantCopies("one renewed", "9.9.1 9.9.2")
	renew("two")
	f.wantCopies("both renewed", "9.9.2")
	if err := s.Remove("one"); err != nil {
		t.Fatal(err)
	}
	f.wantCopies("one removed", "9.9.2")
	if _, err := s.Load("two"); err != nil {
		t.Error(err)
	}
	if err := s.Remove("two"); err != nil {
		t.Fatal(err)
	}
	f.wantCopies("both removed", "")
}

// One agent goes, and it is not known for sure what the other one needs.
func TestCopiesThatStay(t *testing.T) {
	for _, c := range []struct {
		name   string
		change func(f *fixture, s *Store)
		want   string
	}{
		{"an agent that cannot be loaded", func(f *fixture, s *Store) {
			f.remove(f.state() + "/agents/two/settings.json")
		}, "9.9.1"},
		{"a record that cannot be read", func(f *fixture, s *Store) {
			f.write(f.state()+"/agents/two.json", "{", 0o600)
		}, "9.9.1 9.9.2 new"},
		{"a record of a newer Ataniq", func(f *fixture, s *Store) {
			f.change(f.state()+"/agents/two.json", `"version": 1,`, `"version": 9,`)
		}, "9.9.1 9.9.2 new"},
		{"a link for a record", func(f *fixture, s *Store) {
			f.remove(f.state() + "/agents/two.json")
			f.link(f.exe, f.state()+"/agents/two.json")
		}, "9.9.1 9.9.2 new"},
		{"a renewal that was interrupted", func(f *fixture, s *Store) {
			n := 0
			s.step = func(string) error {
				if n++; n == 4 {
					return errStop
				}
				return nil
			}
			if _, err := s.Renew("two", f.tools); !errors.Is(err, errStop) {
				f.t.Fatal(err)
			}
		}, "9.9.1 9.9.2 new"},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t)
			s := f.twoVersions()
			if _, err := s.Renew("one", f.tools); err != nil {
				t.Fatal(err)
			}
			f.write(f.state()+"/clients/"+theClient().Program+"/new/bin/half", "x", 0o600)
			c.change(f, s)
			if err := f.version(2).Remove("one"); err != nil {
				t.Fatal(err)
			}
			f.wantCopies(c.name, c.want)
		})
	}
}

// A copy that was changed, and other names beside the copies.
func TestCopiesOfAnyForm(t *testing.T) {
	f := newFixture(t)
	a := f.new("notes", "")
	copied := a.Inputs.Sources.AgentInstall
	f.chmod(copied, 0o755)
	f.write(copied+"/more/x", "x", 0o444)
	f.link(f.home+"/notes", copied+"/folder")
	f.chmod(copied, 0o555)
	clients := filepath.Dir(copied)
	f.link(f.base+"/opt", clients+"/1.2.3")
	f.write(clients+"/mine", "x", 0o600)
	before := f.everything(f.home+"/notes", f.base+"/opt")
	if err := f.open().Remove("notes"); err != nil {
		t.Fatal(err)
	}
	f.wantCopies("removed", "mine")
	same(t, "what is behind the links", f.everything(f.home+"/notes", f.base+"/opt"), before)
}
