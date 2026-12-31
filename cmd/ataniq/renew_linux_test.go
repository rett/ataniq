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

// update makes this Ataniq one that works with another client, and installs that
// client. The agents of before are then of another version.
func (m *machine) update(t *testing.T) {
	t.Helper()
	version, sha := pinVersion, pinSHA256
	t.Cleanup(func() { pinVersion, pinSHA256 = version, sha })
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
	client, sha := pinVersion, pinSHA256
	m.update(t)
	m.installClient(clientData)
	m.refused([]string{"open", "notes"}, "not version 9.9.10", "Install version 9.9.10")

	m.bwrapErr = errors.New("no")
	m.refused([]string{"open", "notes"}, "bubblewrap", "install")
	m.bwrapErr, m.noProgram = nil, probeProgram
	m.refused([]string{"open", "notes"}, probeProgram, "install the package of Ataniq again")
	m.noProgram = ""

	// The older Ataniq still has its agent.
	version, now := pinVersion, pinSHA256
	pinVersion, pinSHA256 = client, sha
	settings := m.agent("notes").State + "/settings.json"
	pinVersion, pinSHA256 = version, now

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
