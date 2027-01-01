package localagent

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

var errStop = errors.New("ended here")

// version is one version of Ataniq: it was tested with a client of its own, and
// has its own settings and revision.
func (f *fixture) version(n int) *Store {
	f.t.Helper()
	s := f.open()
	s.revision = n
	data := f.clientOf(n)
	s.tested = []pin{{fmt.Sprintf("9.9.%d", n), sum([]byte(data))}}
	s.client.Settings = bytes.Replace(s.client.Settings, []byte("{"), fmt.Appendf(nil, `{"ofRevision": %d,`, n), 1)
	return s
}

func (f *fixture) clientOf(n int) string { return fmt.Sprintf("\x7fELF the client %d\n", n) }

// install puts the client of a version into the user's PATH, as the provider's
// installer does: a file with the version for its name, and a link to it.
func (f *fixture) install(n int) { f.installAs(fmt.Sprintf("9.9.%d", n), f.clientOf(n)) }

func (f *fixture) installAs(name, data string) {
	f.t.Helper()
	f.exe = f.base + "/opt/versions/" + name
	f.write(f.exe, data, 0o755)
	link := f.home + "/bin/" + theClient().Program
	f.remove(link)
	f.link(f.exe, link)
}

// older is the agent "notes" as the version 1 wrote it, with every file other
// than the later versions write it, that has run and been signed in to. The
// client of version 2 is installed.
func (f *fixture) older() Agent {
	f.t.Helper()
	f.install(1)
	s := f.version(1)
	a, err := s.New("notes", f.home+"/notes", f.tools)
	if err != nil {
		f.t.Fatal(err)
	}
	f.rewrite(func(r *record) {
		filter, err := os.ReadFile(a.State + "/filter.bpf")
		if err != nil {
			f.t.Fatal(err)
		}
		f.change(a.State+"/inputs.json", sum(filter), sum([]byte("old filter")))
		for rel, data := range map[string]string{
			"filter.bpf": "old filter", "instructions.md": "old words\n", "git/config": "[user]\n\tname = old\n",
		} {
			f.write(a.State+"/"+rel, data, 0o600)
		}
		for rel := range r.Files {
			b, err := os.ReadFile(a.State + "/" + rel)
			if err != nil {
				f.t.Fatal(err)
			}
			r.Files[rel] = []string{sum(b)}
		}
		r.ProfileDigest = strings.Repeat("0", 64)
	})
	l := a.Profile.Layout()
	f.write(l.ConfigRoot()+"/"+theClient().Program+"/.credentials.json", `{"login": "\u0000 secret"}`, 0o600)
	f.write(l.Home()+"/.cache/x", "x", 0o644)
	f.write(l.GitMeta()+"/config", "[core]\n", 0o600)
	f.write(a.HolderState+"/state.json", "{}", 0o600)
	f.write(a.State+"/epoch", "7\n", 0o600)
	f.write(a.State+"/open.lock", "", 0o600)
	f.write(a.Folder+"/a.txt", "text", 0o644)
	f.install(2)
	return a
}

func (f *fixture) recordFile() string { return f.state() + "/agents/notes.json" }

// rewrite changes the record and seals it again.
func (f *fixture) rewrite(change func(r *record)) {
	f.t.Helper()
	b, err := os.ReadFile(f.recordFile())
	if err != nil {
		f.t.Fatal(err)
	}
	var r record
	if err := json.Unmarshal(b, &r); err != nil {
		f.t.Fatal(err)
	}
	change(&r)
	f.write(f.recordFile(), string(r.sealed().bytes()), 0o600)
}

// everything below the folders, by its path.
func (f *fixture) everything(dirs ...string) map[string]string {
	f.t.Helper()
	out := map[string]string{}
	for _, dir := range dirs {
		err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			info, err := d.Info()
			if err != nil {
				return err
			}
			out[p] = info.Mode().String()
			if info.Mode().IsRegular() {
				b, err := os.ReadFile(p)
				out[p] += " " + string(b)
				return err
			}
			return nil
		})
		if err != nil {
			f.t.Fatal(err)
		}
	}
	return out
}

func same(t *testing.T, what string, got, want map[string]string) {
	t.Helper()
	if reflect.DeepEqual(got, want) {
		return
	}
	for p := range want {
		if got[p] != want[p] {
			t.Errorf("%s: %s is %q, was %q", what, p, got[p], want[p])
		}
	}
	for p := range got {
		if _, ok := want[p]; !ok {
			t.Errorf("%s: %s is new", what, p)
		}
	}
}

// kept is what a Renew may not touch: the user's folder, the agent's own
// folders with the login, and what the command and the holder note.
func (f *fixture) kept() map[string]string {
	out := f.everything(f.home+"/notes", f.state()+"/leads")
	for p, s := range f.everything(f.state() + "/agents/notes") {
		if n := filepath.Base(p); n == "epoch" || n == "open.lock" {
			out[p] = s
		}
	}
	return out
}

// isOf checks that the agent is whole and what the store's version writes, with
// the client that this version was tested with.
func (f *fixture) isOf(s *Store, got Agent) {
	f.t.Helper()
	f.isWith(s, got, s.tested[0])
}

func (f *fixture) isWith(s *Store, got Agent, client pin) {
	f.t.Helper()
	want, r, files, err := s.compose("notes", f.home+"/notes", false, client, f.tools)
	if err != nil {
		f.t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		f.t.Errorf("the agent is %+v\nwant %+v", got, want)
	}
	files["../notes.json"] = r.bytes()
	for rel, data := range files {
		if b, err := os.ReadFile(want.State + "/" + rel); err != nil || !bytes.Equal(b, data) {
			f.t.Errorf("%s is %q (%v), want %q", rel, b, err, data)
		}
	}
	if _, err := os.Lstat(f.state() + "/agents/" + newFile); !errors.Is(err, fs.ErrNotExist) {
		f.t.Errorf("a file is left over: %v", err)
	}
	if loaded, err := s.Load("notes"); err != nil || !reflect.DeepEqual(loaded, want) {
		f.t.Errorf("loaded %+v (%v)", loaded, err)
	}
}

func TestRenew(t *testing.T) {
	f := newFixture(t)
	old := f.older()
	kept := f.kept()
	s := f.version(2)
	places, err := s.Load("notes")
	refused(t, err, "another version of Ataniq", "brought up to date")
	if !errors.Is(err, ErrOutdated) {
		t.Fatalf("Load says %v", err)
	}
	if places.State != old.State || places.HolderState != old.HolderState || places.Runtime != old.Runtime ||
		places.Egress != old.Egress || places.Folder != old.Folder || places.Name != old.Name {
		t.Errorf("the places are %+v", places)
	}
	tools := Tools{Bwrap: "/bin/other-bwrap", Probe: "/usr/libexec/ataniq/probe"}
	got, err := s.Renew("notes", tools)
	if err != nil {
		t.Fatal(err)
	}
	f.tools = tools
	f.isOf(s, got)
	same(t, "after the renewal", f.kept(), kept)

	// Another call finds nothing to do.
	s.step = func(string) error { return errStop }
	if again, err := s.Renew("notes", Tools{}); err != nil || !reflect.DeepEqual(again, got) {
		t.Errorf("the second renewal gives %+v (%v)", again, err)
	}
}

// The programs of a start are at other places, and nothing else has changed. The
// renewal is ended at each of its steps in turn, and they can move again before
// the next one.
func TestRenewOfMovedPrograms(t *testing.T) {
	first := Tools{Bwrap: "/usr/bin/bwrap", Probe: "/usr/libexec/ataniq/probe"}
	for _, next := range []Tools{first, {Bwrap: "/usr/local/bin/bwrap", Probe: "/opt/probe"}} {
		for stop := 1; ; stop++ {
			f := newFixture(t)
			f.hasRun()
			f.remove(f.exe) // the copy is enough
			kept := f.kept()
			s := f.open()
			if a, err := s.Load("notes"); err != nil || !a.Moved(first) || a.Moved(f.tools) {
				t.Fatalf("the move is not seen (%v)", err)
			}
			n := 0
			s.step = func(string) error {
				if n++; n == stop {
					return errStop
				}
				return nil
			}
			_, err := s.Renew("notes", first)
			if err == nil {
				// The client, and the record twice and the inputs in two steps.
				if stop != 8 {
					t.Errorf("a renewal has %d steps", stop-1)
				}
				break
			}
			if !errors.Is(err, errStop) {
				t.Fatal(err)
			}
			got, err := f.open().Renew("notes", next)
			if err != nil {
				t.Fatalf("after step %d: %v", stop, err)
			}
			f.tools = next
			f.remove(f.state() + "/agents/" + newFile) // when nothing was left to do
			f.isOf(f.open(), got)
			same(t, "after the renewal", f.kept(), kept)
		}
	}
}

// A changed file is not mended on this way either.
func TestRenewOfMovedProgramsHealsNothing(t *testing.T) {
	f := newFixture(t)
	a := f.new("notes", f.home+"/notes")
	f.change(a.State+"/settings.json", "true", "null")
	before := f.everything(f.home)
	_, err := f.open().Renew("notes", Tools{Bwrap: "/bin/bwrap", Probe: "/opt/probe"})
	refused(t, err, "settings.json", "not what Ataniq wrote")
	same(t, "after the refusal", f.everything(f.home), before)
}

// Each of these alone makes an agent outdated, but for the client: with that a
// Renew brings it up to date without being told to.
func TestRenewOfOneDifference(t *testing.T) {
	for name, change := range map[string]func(old *Store){
		"the client":   func(old *Store) { old.tested = []pin{{"9.9.1", sum([]byte("\x7fELF the client 1\n"))}} },
		"the settings": func(old *Store) { old.client.Settings = theClient().Settings },
		"the revision": func(old *Store) { old.revision = 1 },
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			old := f.version(2)
			change(old)
			f.install(2)
			if name == "the client" {
				f.install(1)
			}
			if _, err := old.New("notes", f.home+"/notes", f.tools); err != nil {
				t.Fatal(err)
			}
			f.install(2)
			s := f.version(2)
			if _, err := s.Load("notes"); errors.Is(err, ErrOutdated) != (name != "the client") {
				t.Fatalf("Load says %v", err)
			}
			got, err := s.Renew("notes", f.tools)
			if err != nil {
				t.Fatal(err)
			}
			f.isOf(s, got)
		})
	}
}

// A Renew is ended at each of its steps in turn. The next one goes on from there,
// of the same version or of a later one, and the older Ataniq still has its agent
// or says why not.
func TestInterruptedRenew(t *testing.T) {
	for _, next := range []int{2, 3} {
		for stop := 1; ; stop++ {
			f := newFixture(t)
			f.older()
			kept := f.kept()
			s := f.version(2)
			n := 0
			s.step = func(string) error {
				if n++; n == stop {
					return errStop
				}
				return nil
			}
			_, err := s.Renew("notes", f.tools)
			if err == nil {
				// The client, the record twice and five files, each of the
				// last seven in two steps.
				if stop != 16 {
					t.Errorf("a renewal has %d steps", stop-1)
				}
				break
			}
			if !errors.Is(err, errStop) {
				t.Fatal(err)
			}
			what := fmt.Sprintf("version %d after step %d", next, stop)
			// What a loss of power can leave.
			f.write(f.state()+"/agents/"+newFile, "{", 0o600)
			f.write(f.state()+"/clients/"+theClient().Program+"/new/bin/"+theClient().Program, "\x7fEL", 0o600)

			// The first version's agent, which older has made different.
			first, err := f.version(1).readRecordOf("notes")
			if stop <= 2 && (err != nil || first.Revision != 1) || stop > 2 && !errors.Is(err, ErrNewer) {
				t.Errorf("%s: the older version reads %+v (%v)", what, first, err)
			}
			s = f.version(next)
			if _, err := s.Load("notes"); stop < 15 && !errors.Is(err, ErrOutdated) {
				t.Errorf("%s: Load says %v", what, err)
			}
			f.install(next)
			got, err := s.Renew("notes", f.tools)
			if err != nil {
				t.Fatalf("%s: %v", what, err)
			}
			f.remove(f.state() + "/agents/" + newFile) // when nothing was left to do
			f.isOf(s, got)
			same(t, what, f.kept(), kept)
		}
	}
}

func (s *Store) readRecordOf(name string) (record, error) {
	t, err := s.openState(openTree)
	if err != nil {
		return record{}, err
	}
	defer t.Close()
	return s.readRecord(t, name)
}

// The old state is whole until the first file changes.
func TestOldStateStillLoads(t *testing.T) {
	f := newFixture(t)
	f.install(1)
	old := f.version(1)
	want, err := old.New("notes", f.home+"/notes", f.tools)
	if err != nil {
		t.Fatal(err)
	}
	f.install(2)
	s := f.version(2)
	s.step = func(string) error { return errStop }
	if _, err := s.Renew("notes", f.tools); !errors.Is(err, errStop) {
		t.Fatal(err)
	}
	if got, err := old.Load("notes"); err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("the older version loads %+v (%v)", got, err)
	}
}

// A file that is not what the older version wrote is left as it is, and so is all
// the rest.
func TestRenewHealsNothing(t *testing.T) {
	program := theClient().Program
	copied := "clients/" + program + "/9.9.1"
	exe := copied + "/bin/" + program
	for _, c := range []struct {
		name   string
		change func(f *fixture, at string)
		words  []string
	}{
		{"the settings", func(f *fixture, at string) { f.change(at+"agents/notes/settings.json", "true", "null") }, []string{"settings.json is not what"}},
		{"the filter", func(f *fixture, at string) { f.change(at+"agents/notes/filter.bpf", "old", "odd") }, []string{"filter.bpf is not what"}},
		{"no filter", func(f *fixture, at string) { f.remove(at + "agents/notes/filter.bpf") }, []string{"filter.bpf is gone"}},
		{"the instructions", func(f *fixture, at string) { f.write(at+"agents/notes/instructions.md", "", 0o600) }, []string{"instructions.md is not what"}},
		{"the git identity", func(f *fixture, at string) { f.change(at+"agents/notes/git/config", "old", "odd") }, []string{"git/config is not what"}},
		{"the inputs", func(f *fixture, at string) { f.change(at+"agents/notes/inputs.json", "/skills", "/others") }, []string{"inputs.json is not what"}},
		{"a file for others to read", func(f *fixture, at string) { f.chmod(at+"agents/notes/settings.json", 0o644) }, []string{"settings.json", "permissions"}},
		{"a link for a file", func(f *fixture, at string) {
			f.remove(at + "agents/notes/settings.json")
			f.link(f.exe, at+"agents/notes/settings.json")
		}, []string{"settings.json"}},
		{"a file of the new version", func(f *fixture, at string) {
			f.write(at+"agents/notes/settings.json", string(f.version(2).client.settings("9.9.2")), 0o600)
		}, []string{"settings.json is not what"}},
		{"the folder in the record", func(f *fixture, at string) {
			f.mkdir(f.home + "/other")
			f.change(at+"agents/notes.json", f.home+"/notes", f.home+"/other")
		}, []string{"notes.json is not what"}},
		{"a digest in the record", func(f *fixture, at string) {
			f.change(at+"agents/notes.json", sum([]byte("old filter")), sum([]byte("odd filter")))
		}, []string{"notes.json is not what"}},
		{"a record without digests", func(f *fixture, at string) {
			f.rewrite(func(r *record) { r.Revision, r.Files = 0, nil })
		}, []string{"does not say what Ataniq wrote", "cannot be told"}},
		{"a byte of the client", func(f *fixture, at string) { f.change(at+exe, "client", "Client") }, []string{"SHA-256", exe}},
		{"no client", func(f *fixture, at string) {
			f.chmod(at+copied, 0o755)
			f.chmod(at+copied+"/bin", 0o755)
			f.remove(at + copied)
		}, []string{copied + " is gone"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t)
			f.older()
			c.change(f, f.state()+"/")
			before := f.everything(f.home)
			s := f.version(2)
			_, err := s.Renew("notes", f.tools)
			refused(t, err, append(c.words, `agent "notes"`, "cannot be brought up to date", "make a new agent")...)
			if errors.Is(err, ErrOutdated) || errors.Is(err, ErrNoAgent) {
				t.Errorf("the refusal is another one: %v", err)
			}
			after := f.everything(f.home)
			delete(after, f.state()+"/lock")
			delete(before, f.state()+"/lock")
			same(t, "after the refusal", after, before)
		})
	}
}

// The same holds for a renewal that was ended halfway.
func TestInterruptedRenewHealsNothing(t *testing.T) {
	f := newFixture(t)
	f.older()
	s := f.version(2)
	n := 0
	s.step = func(string) error {
		if n++; n == 7 {
			return errStop
		}
		return nil
	}
	if _, err := s.Renew("notes", f.tools); !errors.Is(err, errStop) {
		t.Fatal(err)
	}
	f.change(f.state()+"/agents/notes/settings.json", "true", "null")
	_, err := f.version(2).Renew("notes", f.tools)
	refused(t, err, "settings.json is not what Ataniq wrote")
}

// A new version of Ataniq comes, and the user's client has not become newer or is
// gone: the agent is brought up to date with the client that it has.
func TestRenewWithoutTheClient(t *testing.T) {
	first := pin{"9.9.1", sum([]byte("\x7fELF the client 1\n"))}
	for name, change := range map[string]func(f *fixture){
		"the same":      func(f *fixture) { f.install(1) },
		"gone":          func(f *fixture) { f.remove(f.exe) },
		"no program":    func(f *fixture) { f.write(f.exe, "text", 0o755) },
		"not a version": func(f *fixture) { f.write(f.exe, "\x7fELF other", 0o755) },
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.older()
			change(f)
			kept := f.kept()
			s := f.version(2)
			got, err := s.Renew("notes", f.tools)
			if err != nil {
				t.Fatal(err)
			}
			f.isWith(s, got, first)
			same(t, "after the renewal", f.kept(), kept)
			f.wantCopies(name, "9.9.1")
		})
	}
}

// A version can write a file that the older one did not have.
func TestRenewAddsAFile(t *testing.T) {
	for stop := 1; stop < 16; stop++ {
		f := newFixture(t)
		a := f.older()
		f.remove(a.State + "/instructions.md")
		f.rewrite(func(r *record) {
			maps.DeleteFunc(r.Files, func(rel string, _ []string) bool { return rel == "instructions.md" })
		})
		s := f.version(2)
		n := 0
		s.step = func(string) error {
			if n++; n == stop {
				return errStop
			}
			return nil
		}
		if _, err := s.Renew("notes", f.tools); !errors.Is(err, errStop) {
			t.Fatal(err)
		}
		s = f.version(2)
		got, err := s.Renew("notes", f.tools)
		if err != nil {
			t.Fatalf("after step %d: %v", stop, err)
		}
		f.isOf(s, got)
	}
}

func TestOlderAtaniq(t *testing.T) {
	f := newFixture(t)
	f.install(2)
	if _, err := f.version(2).New("notes", f.home+"/notes", f.tools); err != nil {
		t.Fatal(err)
	}
	check := func(what string) {
		t.Helper()
		before := f.everything(f.home)
		f.install(1)
		s := f.version(1)
		_, err := s.Load("notes")
		refused(t, err, "newer Ataniq", "install the newer one again")
		if !errors.Is(err, ErrNewer) || errors.Is(err, ErrOutdated) {
			t.Errorf("%s: Load says %v", what, err)
		}
		if _, err := s.Renew("notes", f.tools); !errors.Is(err, ErrNewer) {
			t.Errorf("%s: Renew says %v", what, err)
		}
		all, err := s.List()
		if err != nil || len(all) != 1 || !errors.Is(all[0].Problem, ErrNewer) {
			t.Errorf("%s: the list is %+v (%v)", what, all, err)
		}
		f.install(2)
		same(t, what, f.everything(f.home), before)
	}
	check("a newer agent")
	f.change(f.recordFile(), `"git": false`, `"git": {"in": "another form"}`)
	check("a record of another form")
	f.change(f.recordFile(), `"version": 1,`, `"version": 2,`)
	check("a newer record")
}

func TestRenewOfNoAgent(t *testing.T) {
	f := newFixture(t)
	for _, other := range []string{"one", "two"} {
		if _, err := f.open().Renew("notes", f.tools); !errors.Is(err, ErrNoAgent) || !strings.Contains(err.Error(), `"notes"`) {
			t.Errorf("Renew says %v", err)
		}
		f.new(other, "")
	}
}

// The seal finds what nothing else in a record gives away.
func TestLoadChecksTheSeal(t *testing.T) {
	f := newFixture(t)
	f.new("notes", f.home+"/notes")
	f.mkdir(f.home + "/other")
	f.change(f.recordFile(), f.home+"/notes", f.home+"/other")
	_, err := f.open().Load("notes")
	refused(t, err, "record", "not what Ataniq wrote")
}
