package localagent

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"ataniq/internal/leadsandbox/profile"
)

const testVersion = "9.9.9"

// fixture is a made-up user: a home, a runtime folder and a client in PATH. The
// client is a few bytes that no kernel would run.
type fixture struct {
	t     *testing.T
	base  string
	home  string
	env   map[string]string
	exe   string // the client's file
	pin   pin
	tools Tools // Bwrap is a stand-in: see answers
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	// Not t.TempDir: its long names leave no room for a socket's path.
	base, err := os.MkdirTemp("", "la")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		filepath.WalkDir(base, func(p string, d fs.DirEntry, err error) error {
			if err == nil && d.IsDir() {
				os.Chmod(p, 0o700)
			}
			return nil
		})
		if err := os.RemoveAll(base); err != nil {
			t.Error(err)
		}
	})
	if base, err = filepath.EvalSymlinks(base); err != nil {
		t.Fatal(err)
	}
	data := "\x7fELF a stand-in for the client\n"
	f := &fixture{
		t: t, base: base, home: base + "/h", exe: base + "/opt/versions/" + testVersion,
		pin:   pin{testVersion, sum([]byte(data))},
		tools: Tools{Bwrap: base + "/tools/bwrap", Probe: "/usr/lib/ataniq/ataniq-probe"},
	}
	f.answers("echo no version was expected here; exit 1")
	f.env = map[string]string{"HOME": f.home, "XDG_RUNTIME_DIR": base + "/r", "PATH": "bin:" + f.home + "/bin:/nonexistent"}
	f.mkdir(f.home, base+"/r", f.home+"/notes")
	f.write(f.exe, data, 0o755)
	f.link(f.exe, f.home+"/bin/"+theClient().Program)
	return f
}

// answers makes the stand-in for bubblewrap. It notes its arguments and variables,
// and the bytes of its descriptors 3 and 4. Then it does what the script says in
// place of the program.
func (f *fixture) answers(script string) {
	f.t.Helper()
	at := f.tools.Bwrap
	f.write(at, "#!/bin/sh\necho run >>"+at+".runs\nprintf '%s\\n' \"$@\" >"+at+".args\n"+
		"cat /proc/self/environ >"+at+".env\ncat <&3 >"+at+".client\ncat <&4 >"+at+".filter\n"+script+"\n", 0o755)
}

// asked is how often the stand-in for bubblewrap has run.
func (f *fixture) asked() int {
	b, _ := os.ReadFile(f.tools.Bwrap + ".runs")
	return strings.Count(string(b), "\n")
}

func (f *fixture) mkdir(dirs ...string) {
	f.t.Helper()
	for _, d := range dirs {
		if err := os.MkdirAll(d, 0o700); err != nil {
			f.t.Fatal(err)
		}
	}
}

func (f *fixture) write(p, data string, mode fs.FileMode) {
	f.t.Helper()
	f.mkdir(filepath.Dir(p))
	if err := os.WriteFile(p, []byte(data), mode); err != nil {
		f.t.Fatal(err)
	}
	f.chmod(p, mode)
}

func (f *fixture) link(to, at string) {
	f.t.Helper()
	f.mkdir(filepath.Dir(at))
	if err := os.Symlink(to, at); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) chmod(p string, mode fs.FileMode) {
	f.t.Helper()
	if err := os.Chmod(p, mode); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) remove(p string) {
	f.t.Helper()
	if err := os.RemoveAll(p); err != nil {
		f.t.Fatal(err)
	}
}

// change writes other bytes of the same length into a file of any mode.
func (f *fixture) change(p, from, to string) {
	f.t.Helper()
	st, err := os.Stat(p)
	if err != nil {
		f.t.Fatal(err)
	}
	b, err := os.ReadFile(p)
	if err != nil {
		f.t.Fatal(err)
	}
	if !strings.Contains(string(b), from) {
		f.t.Fatalf("%s has no %q", p, from)
	}
	f.chmod(p, 0o600)
	f.write(p, strings.Replace(string(b), from, to, 1), st.Mode().Perm())
}

func (f *fixture) open() *Store {
	f.t.Helper()
	s, err := Open(func(name string) string { return f.env[name] })
	if err != nil {
		f.t.Fatal(err)
	}
	s.tested = []pin{f.pin}
	for i, p := range s.client.Places { // none of the machine that runs the test
		if strings.HasPrefix(p, "/") {
			s.client.Places[i] = f.base + p
		}
	}
	return s
}

func (f *fixture) new(name, folder string) Agent {
	f.t.Helper()
	a, err := f.open().New(name, folder, f.tools)
	if err != nil {
		f.t.Fatal(err)
	}
	return a
}

func (f *fixture) state() string { return f.home + "/.local/state/ataniq/local" }

// refused checks that err is a refusal with every one of the words.
func refused(t *testing.T, err error, words ...string) {
	t.Helper()
	var r *Refusal
	if !errors.As(err, &r) {
		t.Fatalf("the error %v is no refusal", err)
	}
	for _, w := range words {
		if !strings.Contains(err.Error(), w) {
			t.Errorf("the refusal %q does not say %q", err, w)
		}
	}
	for _, w := range []string{"profile:", "mountpoints:", "safefile:"} {
		if strings.HasPrefix(err.Error(), w) {
			t.Errorf("the refusal %q is not in the user's words", err)
		}
	}
}

func names(t *testing.T, s *Store) string {
	t.Helper()
	all, err := s.List()
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range all {
		out = append(out, e.Name)
	}
	return strings.Join(out, " ")
}

// rows is a bind table as text, one line for each inside path.
func rows(binds []profile.Bind) map[string]string {
	out := map[string]string{}
	for _, b := range binds {
		out[b.Inside] += string(b.Kind) + " " + b.Source + " " + b.Target + " " + b.SourceRole + "\n"
	}
	return out
}
