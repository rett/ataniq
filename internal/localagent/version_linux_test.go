package localagent

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestCompareVersions(t *testing.T) {
	sorted := []string{"", "0.0.0", "0.0.10", "2.0.999", "2.1.9", "2.1.10", "2.1.351", "2.1.1000", "2.2.0", "2.10.0", "10.0.0", "999999999.0.0"}
	for i, a := range sorted {
		for j, b := range sorted {
			want := 0
			if i < j {
				want = -1
			} else if i > j {
				want = 1
			}
			if got := compareVersions(a, b); got != want {
				t.Errorf("%q and %q: %d, want %d", a, b, got, want)
			}
		}
	}
	// A second name of a version would pass by the table.
	for _, v := range []string{"2.1", "2.1.0351", "02.1.351", "2.1.351.0", "v2.1.351", "2.1.351 ", "2.1.351\n", "2.1.351-beta", "2..1", "2.1.x", "9999999999.0.0"} {
		if versionName.MatchString(v) || compareVersions(v, "0.0.0") >= 0 {
			t.Errorf("%q is taken for a version", v)
		}
	}
}

func TestTestedClients(t *testing.T) {
	seen := map[string]bool{}
	for _, k := range testedClients() {
		if !versionName.MatchString(k.version) || compareVersions(k.version, oldestVersion) < 0 {
			t.Errorf("the version %q cannot be in the table", k.version)
		}
		if !regexp.MustCompile(`^[0-9a-f]{64}$`).MatchString(k.sha256) {
			t.Errorf("%q is no SHA-256", k.sha256)
		}
		if seen[k.version] || seen[k.sha256] {
			t.Errorf("%v is there twice", k)
		}
		seen[k.version], seen[k.sha256] = true, true
	}
}

const (
	otherClient = "\x7fELF another client\n"
	noVersion   = "client" // a file name as a system package has it
)

// clientData is what the fixture's tested client holds.
func (f *fixture) clientData() string {
	f.t.Helper()
	b, err := os.ReadFile(f.base + "/opt/versions/" + testVersion)
	if err != nil {
		f.t.Fatal(err)
	}
	return string(b)
}

func TestVersionOfTheClient(t *testing.T) {
	for _, c := range []struct {
		name   string
		file   string
		data   string // "" is the tested client
		answer string
		want   string
		asked  int
	}{
		{"the oldest by its name", "2.1.351", otherClient, "", "2.1.351", 0},
		{"a newer one by its name", "2.1.1000", otherClient, "", "2.1.1000", 0},
		{"a newer one by its answer", noVersion, otherClient, "echo '2.1.358 (The Client)'", "2.1.358", 1},
		{"an answer of the version alone", noVersion, otherClient, "printf 2.1.358", "2.1.358", 1},
		{"a second line in the answer", noVersion, otherClient, "echo 2.1.358; echo more", "2.1.358", 1},
		{"a name that is no version", "2.1.0358", otherClient, "echo 2.1.359", "2.1.359", 1},
		{"the tested one by its SHA-256", noVersion, "", "", testVersion, 0},
		{"the tested one under the name of a newer one", "9.9.10", "", "", testVersion, 0},
		{"the tested one under the name of an older one", "1.0.0", "", "", testVersion, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t)
			if c.data == "" {
				c.data = f.clientData()
			}
			f.installAs(c.file, c.data)
			if c.answer != "" {
				f.answers(c.answer)
			}
			s := f.open()
			a, err := s.New("notes", "", f.tools)
			if err != nil {
				t.Fatal(err)
			}
			if a.ClientVersion != c.want || a.ClientSHA256 != sum([]byte(c.data)) || a.Inputs.RuntimeVersion != c.want {
				t.Errorf("the client is %s with %s, want %s", a.ClientVersion, a.ClientSHA256, c.want)
			}
			if got := s.Tested(a); got != (c.want == testVersion) {
				t.Errorf("tested is %v", got)
			}
			if got := f.asked(); got != c.asked {
				t.Errorf("the program was asked %d times, want %d", got, c.asked)
			}
			settings, err := os.ReadFile(a.State + "/settings.json")
			for _, key := range []string{"requiredMinimumVersion", "requiredMaximumVersion"} {
				if want := `"` + key + `": "` + c.want + `"`; !strings.Contains(string(settings), want) {
					t.Errorf("the settings do not say %s (%v)", want, err)
				}
			}
			copied, err := os.ReadFile(a.Inputs.Sources.AgentInstall + "/bin/" + theClient().Program)
			if err != nil || string(copied) != c.data {
				t.Errorf("the copy holds %q (%v)", copied, err)
			}
			if _, err := f.open().Load("notes"); err != nil {
				t.Error(err)
			}
		})
	}
}

func TestRefusedClients(t *testing.T) {
	for _, c := range []struct {
		name   string
		file   string
		data   string
		answer string
		words  []string
		asked  int
	}{
		{"older by its name", "2.1.350", otherClient, "", []string{"is version 2.1.350", "needs version 2.1.351 or newer"}, 0},
		{"older by its answer", noVersion, otherClient, "echo 2.1.99", []string{"is version 2.1.99", "needs version 2.1.351 or newer"}, 1},
		{"changed, by its name", testVersion, otherClient, "", []string{"is not version " + testVersion, "changed file", sum([]byte(otherClient))}, 0},
		{"changed, by its answer", noVersion, otherClient, "echo " + testVersion, []string{"is not version " + testVersion, "changed file", sum([]byte(otherClient))}, 1},
		{"no answer", noVersion, otherClient, "exit 0", []string{"does not say which version", `answered ""`}, 1},
		{"a failure", noVersion, otherClient, "echo 2.1.358; echo why >&2; exit 3", []string{"does not say which version", "exit status 3", `"why"`}, 1},
		{"killed", noVersion, otherClient, "echo 2.1.358; kill -9 $$", []string{"does not say which version", "killed"}, 1},
		{"words before the version", noVersion, otherClient, "echo tool 2.1.358", []string{`answered "tool 2.1.358"`, "may be another program"}, 1},
		{"a letter before it", noVersion, otherClient, "echo v2.1.358", []string{`answered "v2.1.358"`}, 1},
		{"more after it", noVersion, otherClient, "echo 2.1.358-beta", []string{`answered "2.1.358-beta"`}, 1},
		{"two numbers", noVersion, otherClient, "echo 2.1", []string{`answered "2.1"`}, 1},
		{"a second name of the tested one", noVersion, otherClient, "echo 9.9.09", []string{`answered "9.9.09"`}, 1},
		{"an empty line first", noVersion, otherClient, "echo; echo 2.1.358", []string{`answered ""`}, 1},
		{"a control sequence", noVersion, otherClient, `printf '\033[31m2.1.358'`, []string{`answered "\x1b[31m2.1.358"`}, 1},
		{"a flood", noVersion, otherClient, "head -c 3000000 /dev/zero | tr '\\0' 9", []string{`answered "999`, "does not begin with a version"}, 1},
		{"no end", noVersion, otherClient, "echo 2.1.358; exec sleep 60", []string{"did not answer within"}, 1},
		{"a script", noVersion, "#!/bin/sh\necho 2.1.358\n", "echo 2.1.358", []string{"is a script"}, 0},
		{"a script with a version for its name", "2.1.358", "#!/bin/sh\necho 2.1.358\n", "echo 2.1.358", []string{"is a script"}, 0},
		{"a text", noVersion, "2.1.358\n", "echo 2.1.358", []string{"not a program for Linux"}, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t)
			f.installAs(c.file, c.data)
			if c.answer != "" {
				f.answers(c.answer)
			}
			s := f.open()
			if c.name == "no end" {
				s.askLimit = 300 * time.Millisecond
			}
			_, err := s.New("notes", "", f.tools)
			refused(t, err, append(c.words, "2.1.351 or newer")...)
			if len(err.Error()) > 1500 {
				t.Errorf("the refusal has %d bytes", len(err.Error()))
			}
			if got := f.asked(); got != c.asked {
				t.Errorf("the program was asked %d times, want %d", got, c.asked)
			}
			if got := names(t, f.open()); got != "" {
				t.Errorf("there are the agents %q", got)
			}
		})
	}
}

// What bubblewrap gets: the walls around the program, the open file and not a
// path, and nothing of the user's environment.
func TestAskIsLockedIn(t *testing.T) {
	f := newFixture(t)
	t.Setenv("ATANIQ_TEST_SECRET", "a secret")
	f.installAs(noVersion, otherClient)
	f.answers("echo 2.1.358")
	f.write(f.usualPlaces()[0], "x", 0o644)
	f.new("notes", "")
	read := func(what string) string {
		t.Helper()
		b, err := os.ReadFile(f.tools.Bwrap + what)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	args := strings.Split(strings.TrimSuffix(read(".args"), "\n"), "\n")
	has := func(want ...string) int {
		t.Helper()
		for i := range args {
			if i+len(want) <= len(args) && slices.Equal(args[i:i+len(want)], want) {
				return i
			}
		}
		t.Errorf("bubblewrap does not get %q:\n%q", want, args)
		return -1
	}
	for _, flag := range []string{"--unshare-all", "--die-with-parent", "--new-session", "--clearenv"} {
		has(flag)
	}
	has("--cap-drop", "ALL")
	root := has("--ro-bind", "/usr", "/usr")
	exe := "/ask/client/" + theClient().Program
	bound := has("--ro-bind-fd", "3", exe)
	has("--seccomp", "4")
	has("--setenv", "HOME", "/ask/home")
	if bound < root {
		t.Error("the program comes before the system")
	}
	// Nothing else of the computer: a socket there would work.
	for i, a := range args {
		if strings.HasPrefix(a, "--ro-bind") && i != root && i != bound || strings.Contains(a, f.base) {
			t.Errorf("bubblewrap gets %q too:\n%q", a, args)
		}
	}
	if want := []string{"--", exe, "--version"}; !slices.Equal(args[len(args)-3:], want) {
		t.Errorf("the command is %q, want %q", args[len(args)-3:], want)
	}
	for _, a := range args {
		if a == "--bind" || a == "--share-net" || a == "--dev-bind" || strings.Contains(a, "/opt/versions") {
			t.Errorf("bubblewrap gets %q", a)
		}
	}
	if got := read(".client"); got != otherClient {
		t.Errorf("the descriptor 3 holds %q", got)
	}
	filter, err := filterBytes()
	if err != nil || read(".filter") != string(filter) {
		t.Errorf("the descriptor 4 does not hold the filter (%v)", err)
	}
	if got := read(".env"); strings.Contains(got, "SECRET") || strings.Contains(got, "XDG_") {
		t.Errorf("bubblewrap has the variables %q", got)
	}
}

// The client's usual place in the system is empty for the program.
func TestAskHidesTheUsualPlaces(t *testing.T) {
	s := newFixture(t).open()
	s.client.Places = []string{"/usr/lib/x", "/usr/nothing-there/x", "/etc/x", "~/x"}
	args := strings.Join(s.askArgs(), " ")
	real, err := filepath.EvalSymlinks("/usr/lib")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(args, "--tmpfs") != 1 || !strings.Contains(args, "--tmpfs "+real+" ") {
		t.Errorf("bubblewrap gets %q", args)
	}
}

// Without bubblewrap nothing is run, and CheckClient does not blame the client.
func TestCheckClientRunsNothing(t *testing.T) {
	f := newFixture(t)
	if err := f.open().CheckClient(); err != nil {
		t.Error(err)
	}
	f.installAs(noVersion, otherClient)
	if err := f.open().CheckClient(); err != nil {
		t.Error(err)
	}
	_, err := f.open().New("notes", "", Tools{Probe: f.tools.Probe})
	if err == nil {
		t.Error("an agent was made with no bubblewrap")
	}
	f.installAs("2.1.350", otherClient)
	refused(t, f.open().CheckClient(), "is version 2.1.350")
	if got := f.asked(); got != 0 {
		t.Errorf("the program was asked %d times", got)
	}
}

func TestUsualPlacesGiveTheNewest(t *testing.T) {
	f := newFixture(t)
	f.env["PATH"] = "/nonexistent"
	dir := filepath.Dir(f.usualPlaces()[1])
	for _, v := range []string{"2.1.360", "2.1.1000", "2.1.99", "10.0.0-beta"} {
		f.write(dir+"/"+v, "\x7fELF "+v, 0o755)
	}
	f.write(dir+"/3.0.0", "#!/bin/sh\n", 0o755)
	if a := f.new("notes", ""); a.ClientVersion != "2.1.1000" {
		t.Errorf("the client is %s", a.ClientVersion)
	}
}

// update is an open of a stopped agent: it says whether the agent got the user's
// client, and why not.
func (f *fixture) update(name string) (got Agent, updated bool, why error) {
	f.t.Helper()
	s := f.open()
	a, err := s.Load(name)
	if err != nil {
		f.t.Fatal(err)
	}
	got = a
	if s.HasNewerClient(a, f.tools) {
		if got, err = s.Renew(name, f.tools); err != nil {
			f.t.Fatal(err)
		}
	}
	if loaded, err := f.open().Load(name); err != nil || loaded.client() != got.client() {
		f.t.Errorf("after the update the agent has %v (%v), want %v", loaded.client(), err, got.client())
	}
	return got, got.client() != a.client(), s.ClientProblem()
}

func TestUpdateOfTheClient(t *testing.T) {
	f := newFixture(t)
	f.hasRun()
	kept := f.kept()
	if _, updated, why := f.update("notes"); updated || why != nil {
		t.Errorf("the same client: updated %v (%v)", updated, why)
	}
	f.installAs("9.9.10", otherClient)
	got, updated, why := f.update("notes")
	if !updated || why != nil || got.client() != (pin{"9.9.10", sum([]byte(otherClient))}) {
		t.Fatalf("the agent has %v (%v)", got.client(), why)
	}
	f.isWith(f.open(), got, got.client())
	same(t, "after the update", f.kept(), kept)
	f.wantCopies("updated", "9.9.10")

	// Never back.
	f.installAs("9.9.9", f.clientData())
	if got, updated, why := f.update("notes"); updated || why != nil {
		t.Errorf("an older client: the agent has %v (%v)", got.client(), why)
	}
	if a, err := f.open().Renew("notes", f.tools); err != nil || a.ClientVersion != "9.9.10" {
		t.Errorf("Renew gives %v (%v)", a.client(), err)
	}
	f.remove(f.exe)
	if _, updated, why := f.update("notes"); updated || why != nil {
		t.Errorf("no client: updated %v (%v)", updated, why)
	}
	f.wantCopies("the end", "9.9.10")
}

// Two agents may have two versions, and each start checks its own copy.
func TestTwoVersionsSideBySide(t *testing.T) {
	f := newFixture(t)
	one := f.new("one", "")
	f.installAs("9.9.10", otherClient)
	two := f.new("two", "")
	f.wantCopies("two agents", "9.9.10 9.9.9")
	load := f.open().Loader()
	for name, want := range map[string]pin{"one": one.client(), "two": two.client()} {
		if a, err := load(name); err != nil || a.client() != want {
			t.Errorf("%s has %v (%v), want %v", name, a.client(), err, want)
		}
	}
	f.change(two.Inputs.Sources.AgentInstall+"/bin/"+theClient().Program, "another", "Another")
	_, err := f.open().Load("two")
	refused(t, err, "copy of the client", "SHA-256", two.ClientSHA256)
	if _, err := f.open().Load("one"); err != nil {
		t.Error(err)
	}
	if err := f.open().Remove("two"); err != nil {
		t.Fatal(err)
	}
	f.wantCopies("one is left", "9.9.9")
}

// remembered changes what Ataniq remembers of the user's client.
func (f *fixture) remembered(from, to string) {
	f.t.Helper()
	f.change(f.state()+"/clients/"+theClient().Program+".json", from, to)
}

// An open reads the user's client only when it is another file than before. The
// memory says something wrong here, which shows whether it was used.
func TestTheClientIsReadOnce(t *testing.T) {
	f := newFixture(t)
	f.installAs(noVersion, otherClient)
	f.answers("echo 9.9.10")
	a := f.new("notes", "")
	for range 3 {
		if _, updated, why := f.update("notes"); updated || why != nil {
			t.Errorf("updated %v (%v)", updated, why)
		}
	}
	if got := f.asked(); got != 1 {
		t.Errorf("the program was asked %d times", got)
	}
	f.remembered("9.9.10", "9.9.11")
	if !f.open().HasNewerClient(a, f.tools) {
		t.Error("the client was read again")
	}
	f.chmod(f.exe, 0o700) // a change of the inode, with the old time of the content
	if f.open().HasNewerClient(a, f.tools) {
		t.Error("a changed file was not read again")
	}
	if got := f.asked(); got != 2 {
		t.Errorf("the program was asked %d times", got)
	}
	// New always reads it.
	f.remembered("9.9.10", "9.9.11")
	if b := f.new("other", ""); b.ClientVersion != "9.9.10" || f.asked() != 3 {
		t.Errorf("the other agent has %s, and the program was asked %d times", b.ClientVersion, f.asked())
	}
}

// The memory cannot bring in a program that has another SHA-256, and one that is
// not in order is not used.
func TestWrongMemory(t *testing.T) {
	f := newFixture(t)
	f.new("notes", "")
	f.installAs("9.9.10", otherClient)
	if !f.open().HasNewerClient(Agent{Name: "notes", ClientVersion: testVersion}, f.tools) {
		t.Fatal("the newer client is not seen")
	}
	f.remembered(sum([]byte(otherClient)), strings.Repeat("0", 64))
	if got, updated, why := f.update("notes"); updated || why == nil || !strings.Contains(why.Error(), "changed while") {
		t.Errorf("the agent has %v (%v)", got.client(), why)
	}
	f.wantCopies("after the refusal", "9.9.9")
	// The wrong memory is gone.
	if got, updated, why := f.update("notes"); !updated || why != nil {
		t.Errorf("the agent has %v (%v)", got.client(), why)
	}
	for _, wrong := range []string{"9.9", "../../../x", ""} {
		f := newFixture(t)
		f.new("notes", "")
		f.remembered(testVersion+`","sha256":"`+f.pin.sha256, wrong+`","sha256":"`+strings.Repeat("0", 64))
		if got, updated, _ := f.update("notes"); updated {
			t.Errorf("the version %q in the memory gives the agent %v", wrong, got.client())
		}
	}
	file := f.state() + "/clients/" + theClient().Program + ".json"
	for _, data := range []string{"{", `{"a": 1}`, "[1]", ""} {
		f.write(file, data, 0o600)
		if _, updated, why := f.update("notes"); updated || why != nil {
			t.Errorf("with the memory %q: updated %v (%v)", data, updated, why)
		}
		if b, err := os.ReadFile(file); err != nil || !strings.Contains(string(b), "9.9.10") {
			t.Errorf("the memory %q became %q (%v)", data, b, err)
		}
	}
}

// A stopped agent goes on with its good copy when the user's client is no use. The
// reason is told once for each file.
func TestTheClientCannotBeUsed(t *testing.T) {
	for _, c := range []struct {
		name  string
		file  string
		data  string
		words []string // none: nothing is told
	}{
		{"a changed file", testVersion, otherClient, []string{"is not version " + testVersion}},
		{"another answer", noVersion, otherClient, []string{"does not say which version"}},
		{"too old", "2.1.350", otherClient, []string{"needs version 2.1.351"}},
		{"a script", noVersion, "#!/bin/sh\n", nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t)
			f.new("notes", "")
			f.installAs(c.file, c.data)
			f.answers("echo hello")
			_, updated, why := f.update("notes")
			if updated {
				t.Error("the agent has another client")
			}
			if c.words == nil && why != nil {
				t.Errorf("it is told that %v", why)
			} else if c.words != nil {
				refused(t, why, c.words...)
			}
			if _, _, why := f.update("notes"); why != nil {
				t.Errorf("it is told again: %v", why)
			}
			if f.asked() > 1 {
				t.Errorf("the program was asked %d times", f.asked())
			}
			f.wantCopies(c.name, "9.9.9")
		})
	}
}

// A question that failed is asked again, because bubblewrap can have failed and not
// the program.
func TestFailedQuestionIsAskedAgain(t *testing.T) {
	f := newFixture(t)
	f.new("notes", "")
	f.installAs(noVersion, otherClient)
	f.answers("echo setting up uid map: Permission denied >&2; exit 1")
	for range 2 {
		_, updated, why := f.update("notes")
		if updated {
			t.Error("the agent has another client")
		}
		refused(t, why, "bubblewrap", "Permission denied")
	}
	f.answers("echo 9.9.10")
	if got, updated, why := f.update("notes"); !updated || why != nil {
		t.Errorf("the agent has %v (%v)", got.client(), why)
	}
}

// Two programs of one version are one too many, whichever is the right one.
func TestTwoProgramsOfOneVersion(t *testing.T) {
	f := newFixture(t)
	f.new("one", "")
	f.installAs("9.9.10", otherClient)
	f.new("two", "")
	f.installAs("9.9.10", "\x7fELF a third client\n")
	_, err := f.open().New("three", "", f.tools)
	words := []string{"version 9.9.10", `agent "two"`, "two different programs", sum([]byte(otherClient)), "Install a newer version"}
	refused(t, err, words...)
	if got := names(t, f.open()); got != "one two" {
		t.Errorf("the agents are %q", got)
	}
	for range 2 { // as long as it is so
		_, updated, why := f.update("one")
		if updated {
			t.Error("the agent has the third client")
		}
		refused(t, why, words...)
	}
	if _, updated, why := f.update("two"); updated || why != nil {
		t.Errorf("the other agent: updated %v (%v)", updated, why)
	}
	f.wantCopies("after the refusals", "9.9.10 9.9.9")
	f.installAs("9.9.11", "\x7fELF a third client\n")
	if got, updated, why := f.update("one"); !updated || why != nil {
		t.Errorf("the remedy: the agent has %v (%v)", got.client(), why)
	}
}

// An agent can write into its folder, and what it puts there never becomes the
// client of an agent.
func TestClientInAnAgentsFolder(t *testing.T) {
	program := theClient().Program
	for name, plant := range map[string]func(f *fixture, dir string){
		"the program": func(f *fixture, dir string) { f.write(dir+"/bin/"+program, otherClient, 0o755) },
		"a link":      func(f *fixture, dir string) { f.link(f.exe, dir+"/bin/"+program) },
		"behind a link": func(f *fixture, dir string) {
			f.write(dir+"/9.9.10", otherClient, 0o755)
			f.link(dir+"/9.9.10", f.base+"/x/"+program)
			f.env["PATH"] = f.base + "/x"
		},
		"by a link to its folder": func(f *fixture, dir string) {
			f.write(dir+"/bin/"+program, otherClient, 0o755)
			f.link(dir+"/bin", f.base+"/x")
			f.env["PATH"] = f.base + "/x"
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.new("notes", f.home+"/notes")
			f.installAs("9.9.10", otherClient)
			f.answers("echo 9.9.10")
			f.env["PATH"] = f.home + "/notes/bin"
			plant(f, f.home+"/notes")
			_, updated, why := f.update("notes")
			if updated {
				t.Error("the agent has changed the client")
			}
			refused(t, why, `lies in the folder of the agent "notes"`)
			_, err := f.open().New("other", "", f.tools)
			refused(t, err, `lies in the folder of the agent "notes"`)
			if got := f.asked(); got != 0 {
				t.Errorf("the program was run %d times", got)
			}
		})
	}
}

// An agent's home is among Ataniq's own files, and a link in the agent's folder can
// lead there.
func TestClientInAnAgentsHome(t *testing.T) {
	program := theClient().Program
	for name, file := range map[string]string{"a version for its name": "9.9.10", "another name": program} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.new("notes", f.home+"/notes")
			f.new("two", "")
			home := layout(f.state(), "notes").Home()
			f.write(home+"/bin/"+file, otherClient, 0o755)
			if file != program {
				f.link(file, home+"/bin/"+program)
			}
			f.answers("echo 9.9.10")
			f.link(home+"/bin", f.base+"/x")
			f.env["PATH"] = f.base + "/x"
			_, updated, why := f.update("two")
			if updated {
				t.Error("an agent has changed the client of another")
			}
			refused(t, why, "lies among Ataniq's own files")
			_, err := f.open().New("other", "", f.tools)
			refused(t, err, "lies among Ataniq's own files")
			if got := f.asked(); got != 0 {
				t.Errorf("the program was run %d times", got)
			}
		})
	}
}

// Of an agent with a broken record nobody knows the folder.
func TestNoNewClientBesideABrokenRecord(t *testing.T) {
	f := newFixture(t)
	f.new("notes", f.home+"/notes")
	f.new("two", "")
	f.write(f.home+"/notes/bin/9.9.10", otherClient, 0o755)
	f.link("9.9.10", f.home+"/notes/bin/"+theClient().Program)
	f.env["PATH"] = f.home + "/notes/bin"
	record := f.state() + "/agents/notes.json"
	b, err := os.ReadFile(record)
	if err != nil {
		t.Fatal(err)
	}
	f.write(record, string(b)+" ", 0o600)
	for range 2 { // as long as it is so
		_, updated, why := f.update("two")
		if updated {
			t.Error("the agent has the client of another agent's folder")
		}
		refused(t, why, `which folder the agent "notes" works in`)
	}
}

// A later Ataniq can know more of a version than the one that made the copy.
func TestCopyThatTheTableRefuses(t *testing.T) {
	f := newFixture(t)
	f.installAs("9.9.10", otherClient)
	f.new("notes", "")
	later := func() *Store {
		s := f.open()
		s.tested = append(s.tested, pin{"9.9.10", strings.Repeat("1", 64)})
		return s
	}
	a, err := later().Load("notes")
	refused(t, err, "can no longer use its copy", strings.Repeat("1", 64), sum([]byte(otherClient)))
	if !errors.Is(err, ErrOutdated) || a.State == "" {
		t.Errorf("Load gives %+v (%v)", a, err)
	}
	before := f.everything(f.state() + "/agents")
	_, err = later().Renew("notes", f.tools)
	refused(t, err, "can no longer use its copy", "your own client", "Install version 2.1.351 or newer")
	same(t, "after the refusal", f.everything(f.state()+"/agents"), before)

	f.installAs("9.9.11", "\x7fELF a third client\n")
	if got, err := later().Renew("notes", f.tools); err != nil || got.ClientVersion != "9.9.11" {
		t.Errorf("the agent has %v (%v)", got.client(), err)
	}
	if _, err := later().Load("notes"); err != nil {
		t.Error(err)
	}
}

// An update is ended at each of its steps in turn. The next one goes on, also when
// the user's client is gone by then.
func TestInterruptedUpdateOfTheClient(t *testing.T) {
	for _, gone := range []bool{false, true} {
		for stop := 1; ; stop++ {
			f := newFixture(t)
			f.hasRun()
			kept := f.kept()
			f.installAs("9.9.10", otherClient)
			s := f.open()
			n := 0
			s.step = func(string) error {
				if n++; n == stop {
					return errStop
				}
				return nil
			}
			_, err := s.Renew("notes", f.tools)
			if err == nil {
				// The client, and the record twice, the inputs and the settings in
				// two steps each.
				if stop != 10 {
					t.Errorf("an update has %d steps", stop-1)
				}
				break
			}
			if !errors.Is(err, errStop) {
				t.Fatal(err)
			}
			if gone {
				f.remove(f.exe)
			}
			got, err := f.open().Renew("notes", f.tools)
			if err != nil {
				t.Fatalf("after step %d: %v", stop, err)
			}
			if want := map[bool]string{false: "9.9.10", true: testVersion}[gone && stop < 9]; got.ClientVersion != want {
				t.Errorf("after step %d the client is %s, want %s", stop, got.ClientVersion, want)
			}
			f.remove(f.state() + "/agents/" + newFile) // when nothing was left to do
			f.isWith(f.open(), got, got.client())
			same(t, "after the update", f.kept(), kept)
		}
	}
}

// An agent that the code before the range of versions made has the revision 1.
func TestAgentOfTheFirstRevision(t *testing.T) {
	f := newFixture(t)
	f.new("notes", f.home+"/notes")
	f.rewrite(func(r *record) { r.Revision = 1 })
	f.remove(f.state() + "/clients/" + theClient().Program + ".json")
	s := f.open()
	if _, err := s.Load("notes"); !errors.Is(err, ErrOutdated) {
		t.Fatalf("Load says %v", err)
	}
	got, err := s.Renew("notes", f.tools)
	if err != nil {
		t.Fatal(err)
	}
	f.isOf(s, got)
	b, err := os.ReadFile(f.recordFile())
	if err != nil || !bytes.Contains(b, []byte(`"revision": 2,`)) {
		t.Errorf("the record is %s (%v)", b, err)
	}
}
