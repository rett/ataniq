package main

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"

	"ataniq/internal/localagent"
)

// update makes this Ataniq a later one, which was tested with another client, and
// installs that client. The agents of before are then of another version.
func (m *machine) update(t *testing.T) {
	t.Helper()
	version, sha, rev := pinVersion, pinSHA256, revision
	t.Cleanup(func() { pinVersion, pinSHA256, revision = version, sha, rev })
	revision++
	const data = "\x7fELF a later client\n"
	sum := sha256.Sum256([]byte(data))
	pinVersion, pinSHA256 = "9.9.10", hex.EncodeToString(sum[:])
	m.installClient(data)
}

func (m *machine) login() string {
	return m.base + "/h/.local/state/ataniq/local/leads/notes-lead/config/" + program(m.t) + "/.credentials.json"
}

func (m *machine) write(p, data string) {
	m.t.Helper()
	if err := os.WriteFile(p, []byte(data), 0o600); err != nil {
		m.t.Fatal(err)
	}
}

func TestOpenRenewsAfterAnUpdate(t *testing.T) {
	m := made(t)
	m.ok("open", "notes")
	m.ok("stop", "notes")
	m.write(m.login(), "a secret")
	m.update(t)

	has(t, m.ok("list").out, "notes was made with another version of Ataniq", "brings it up to date")
	if got := m.stateOf("notes"); got != stateStopped {
		t.Errorf("the state is %q", got)
	}
	has(t, m.ok("stop", "notes").out, `"notes" is not running`)

	s := m.ok("open", "notes")
	if n := strings.Count(s.out, "is up to date now. Its folder and its sign-in are as they were.\n"); n != 1 {
		t.Errorf("the renewal is told %d times:\n%s", n, s.out)
	}
	const line = "\"notes\" uses version 9.9.10 of the client now, as you do. Before, it was 9.9.9.\n"
	if strings.Count(s.out, line) != 1 || strings.Contains(s.out, notTested) {
		t.Errorf("the new client is not told once:\n%s", s.out)
	}
	if ag := m.agent("notes"); ag.ClientVersion != "9.9.10" || ag.Folder != m.base+"/h/notes" {
		t.Errorf("the agent is %+v", ag)
	}
	if got := m.units[both[0]].epoch; got != 2 {
		t.Errorf("the epoch is %d, want 2", got)
	}
	if b, err := os.ReadFile(m.login()); err != nil || string(b) != "a secret" {
		t.Errorf("the login is %q (%v)", b, err)
	}
	m.ok("stop", "notes")
	if s := m.ok("open", "notes"); strings.Contains(s.out, "up to date") {
		t.Errorf("a second renewal:\n%s", s.out)
	}
	if s := m.ok("list"); strings.Contains(s.out, "another version") {
		t.Errorf("the list still speaks of an update:\n%s", s.out)
	}
}

// The user's client updates itself, and Ataniq is the same.
func TestOpenAfterAnUpdateOfTheClient(t *testing.T) {
	m := made(t)
	m.ok("open", "notes")
	m.write(m.login(), "a secret")
	m.closeWindows()
	m.installClient("\x7fELF a later client\n")
	m.clientSays("9.9.10")
	const line = "\"notes\" uses version 9.9.10 of the client now, as you do. Before, it was 9.9.9.\n" +
		notTested + "9.9.10 of the client. Its sandbox is checked at every start, as always, so you can go on.\n"
	if s := m.ok("open", "notes"); strings.Contains(s.out, "client now") || m.agent("notes").ClientVersion != clientVersion {
		t.Errorf("an agent that runs was changed:\n%s", s.out)
	}
	m.ok("stop", "notes")
	if s := m.ok("list"); strings.Contains(s.out, "another version") {
		t.Errorf("the list speaks of another Ataniq:\n%s", s.out)
	}
	if s := m.ok("open", "notes"); strings.Count(s.out, line) != 1 || strings.Contains(s.out, "up to date") || strings.Contains(s.out, "moved") {
		t.Errorf("the update is not told once:\n%s", s.out)
	}
	if b, err := os.ReadFile(m.login()); err != nil || string(b) != "a secret" {
		t.Errorf("the login is %q (%v)", b, err)
	}
	m.ok("stop", "notes")

	// It goes back, breaks or goes away, and the agent stays as it is.
	for _, c := range []struct {
		what   string
		change func()
		word   string // "": nothing is said
	}{
		{"an older one", func() { m.installClient(clientData) }, ""},
		{"no version", func() { m.installClient("\x7fELF x"); m.clientSays("hello") }, "does not say which version"},
		{"the same again", func() {}, ""},
		{"gone", func() {
			if err := os.Remove(m.base + "/bin/" + program(t)); err != nil {
				t.Fatal(err)
			}
		}, ""},
	} {
		c.change()
		s := m.ok("open", "notes")
		const keeps = "\"notes\" keeps version 9.9.10 of its client: "
		if strings.Contains(s.out, "client now") || strings.Contains(s.out, notTested) || strings.Contains(s.out, keeps) != (c.word != "") || !strings.Contains(s.out, c.word) {
			t.Errorf("%s: open says\n%s", c.what, s.out)
		}
		if got := m.agent("notes").ClientVersion; got != "9.9.10" {
			t.Errorf("%s: the agent has version %s", c.what, got)
		}
		m.ok("stop", "notes")
	}
}

// The user's client was changed after the agent got its copy, or the copy was.
func TestOpenRefusesAChangedCopy(t *testing.T) {
	m := newMachine(t)
	m.installClient("\x7fELF a later client\n")
	m.clientSays("9.9.10")
	m.ok("new", "notes")
	exe := m.agent("notes").Inputs.Sources.AgentInstall + "/bin/" + program(t)
	if err := errors.Join(os.Chmod(exe, 0o700), os.WriteFile(exe, []byte("\x7fELF a later Client\n"), 0o700), os.Chmod(exe, 0o555)); err != nil {
		t.Fatal(err)
	}
	m.refused([]string{"open", "notes"}, "copy of the client is not as it was made", "SHA-256", "if your own client is version 9.9.10 then")
	if got := m.startedNames(); len(got) != 0 {
		t.Errorf("started %v", got)
	}
}

// A trial copy is replaced by the package.
func TestOpenAfterTheProgramsMoved(t *testing.T) {
	m := made(t)
	m.ok("open", "notes")
	m.write(m.login(), "a secret")
	m.programs = "/usr/libexec/ataniq-local"
	const line = "The programs of Ataniq or bubblewrap have moved, and \"notes\" uses them from their new place now. Its folder and its sign-in are as they were.\n"
	m.closeWindows()
	if s := m.ok("open", "notes"); strings.Contains(s.out, line) || m.agent("notes").Inputs.Executables.Probe != "/usr/lib/ataniq/ataniq-probe" {
		t.Errorf("an agent that runs was renewed:\n%s", s.out)
	}
	m.ok("stop", "notes")
	if s := m.ok("open", "notes"); strings.Count(s.out, line) != 1 || strings.Contains(s.out, "another version") {
		t.Errorf("the move is not told once:\n%s", s.out)
	}
	if got := m.agent("notes").Inputs.Executables.Probe; got != "/usr/libexec/ataniq-local/ataniq-probe" {
		t.Errorf("the probe is %s", got)
	}
	if b, err := os.ReadFile(m.login()); err != nil || string(b) != "a secret" {
		t.Errorf("the login is %q (%v)", b, err)
	}
	m.ok("stop", "notes")
	if s := m.ok("open", "notes"); strings.Contains(s.out, "moved") {
		t.Errorf("it is told again:\n%s", s.out)
	}
}

// An agent that runs is shown or refused, and nothing of it is written.
func TestUpdateWhileTheAgentRuns(t *testing.T) {
	m := made(t)
	m.ok("open", "notes")
	m.closeWindows()
	record := m.base + "/h/.local/state/ataniq/local/agents/notes.json"
	before, err := os.ReadFile(record)
	if err != nil {
		t.Fatal(err)
	}
	m.update(t)
	if err := os.Mkdir(m.base+"/h/notes/.git", 0o700); err != nil {
		t.Fatal(err)
	}
	if got := m.stateOf("notes"); got != stateRunning {
		t.Errorf("the state is %q", got)
	}
	m.ok("open", "notes")
	after, err := os.ReadFile(record)
	if err != nil || string(after) != string(before) {
		t.Errorf("the record of a running agent is now %s (%v)", after, err)
	}
	if len(m.started) != 2 {
		t.Errorf("started %v", m.startedNames())
	}
	has(t, m.ok("stop", "notes").out, `"notes" is stopped`, "ataniq open notes")
}

func TestRenewRefusals(t *testing.T) {
	m := made(t)
	client, sha, rev := pinVersion, pinSHA256, revision
	m.update(t)
	m.bwrapErr = errors.New("no")
	m.refused([]string{"open", "notes"}, "bubblewrap", "install")
	m.bwrapErr, m.noProgram = nil, probeProgram
	m.refused([]string{"open", "notes"}, probeProgram, "install the package of Ataniq again")
	m.noProgram = ""

	// The older Ataniq still has its agent.
	version, now, later := pinVersion, pinSHA256, revision
	pinVersion, pinSHA256, revision = client, sha, rev
	settings := m.agent("notes").State + "/settings.json"
	pinVersion, pinSHA256, revision = version, now, later

	m.write(settings, "{}")
	s := m.refused([]string{"open", "notes"}, "settings.json is not what Ataniq wrote", "make a new agent")
	if strings.Contains(s.out, "up to date now") {
		t.Errorf("a changed file was mended:\n%s", s.out)
	}
	if got := m.startedNames(); len(got) != 0 {
		t.Errorf("started %v", got)
	}
}

func TestOpenWithAnOlderAtaniq(t *testing.T) {
	m := made(t)
	record := m.base + "/h/.local/state/ataniq/local/agents/notes.json"
	b, err := os.ReadFile(record)
	if err != nil {
		t.Fatal(err)
	}
	m.write(record, strings.Replace(string(b), `"revision": `, `"revision": 9`, 1))
	m.refused([]string{"open", "notes"}, "newer Ataniq", "install the newer one again")
	has(t, m.ok("list").out, stateDamaged, "newer Ataniq")
	if _, err := load(func(n string) string { return m.env[n] }, "notes"); !errors.Is(err, localagent.ErrNewer) {
		t.Errorf("Load says %v", err)
	}
	if slices.Contains(m.startedNames(), both[0]) {
		t.Error("it was started")
	}
}
