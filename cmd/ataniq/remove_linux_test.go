package main

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// left are the paths that Ataniq keeps with the name in them.
func (m *machine) left(name string) []string {
	m.t.Helper()
	var out []string
	for _, root := range []string{m.base + "/h/.local/state/ataniq/local", m.base + "/r"} {
		filepath.WalkDir(root, func(p string, _ os.DirEntry, err error) error {
			if err == nil && strings.Contains(filepath.Base(p), name) {
				out = append(out, p)
			}
			return nil
		})
	}
	return out
}

func TestRemove(t *testing.T) {
	m := made(t)
	m.ok("new", "other")
	m.ok("open", "notes")
	m.write(m.login(), "a secret")
	m.write(m.base+"/h/notes/a.txt", "text")

	m.typed = "notes\n"
	s := m.refused([]string{"remove", "notes"}, `"notes" is running`, "ataniq stop notes")
	if s.out != "" || len(m.running()) != 2 {
		t.Errorf("it asked %q, and now %v runs", s.out, m.running())
	}
	m.ok("stop", "notes")

	s = m.ok("remove", "notes")
	question, end, _ := strings.Cut(s.out, "type its name: ")
	has(t, question, `"notes"`, "sign-in", "Nothing brings them back", "Did you sign out on the client's own screen?", "ataniq open notes", m.base+"/h/notes\n")
	has(t, end, `"notes" is removed`, "is as it was:\n  "+m.base+"/h/notes\n")
	if got := m.left("notes"); len(got) != 0 {
		t.Errorf("left are %q", got)
	}
	if b, err := os.ReadFile(m.base + "/h/notes/a.txt"); err != nil || string(b) != "text" {
		t.Errorf("the user's file is %q (%v)", b, err)
	}
	if got := m.stateOf("other"); got != stateNever {
		t.Errorf("the other agent is %q", got)
	}
	m.refused([]string{"remove", "notes"}, `no agent "notes"`, "ataniq list")
}

func TestRemoveWantsTheName(t *testing.T) {
	m := made(t)
	for _, typed := range []string{"", "\n", "yes\n", "note\n", "notes other\n", "Notes\n"} {
		m.typed = typed
		m.refused([]string{"remove", "notes"}, "not the name of the agent", "nothing was removed")
	}
	m.noTerminal, m.typed = true, "notes\n"
	if s := m.refused([]string{"remove", "notes"}, "no terminal", "without a pipe"); s.out != "" {
		t.Errorf("it asked %q", s.out)
	}
	m.noTerminal, m.systemdErr = false, errors.New("no bus")
	m.refused([]string{"remove", "notes"}, "systemd of your login does not answer")
	m.systemdErr = nil
	m.refused([]string{"remove", "Notes"}, "a-z, 0-9 and -")
	if got := m.stateOf("notes"); got != stateNever {
		t.Errorf("the state is %q", got)
	}

	// Ctrl-C while the question waits.
	m.in, _ = io.Pipe()
	ctx, stop := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer stop()
	m.isRefusal(m.runCtx(ctx, "remove", "notes"), "you interrupted it, and nothing was removed")
	m.in = nil
	m.agent("notes")
}

// reader is a user who does something before the answer.
type reader func() string

func (r reader) Read(b []byte) (int, error) { return copy(b, r()), nil }

// The agent is opened in another window while the question waits.
func TestRemoveOfAnAgentThatWasStarted(t *testing.T) {
	m := made(t)
	m.in = reader(func() string { m.ok("open", "notes"); return "notes\n" })
	m.refused([]string{"remove", "notes"}, `"notes" is running`, "ataniq stop notes")
	if got := m.stateOf("notes"); got != stateOpen {
		t.Errorf("the state is %q", got)
	}
}

func TestRemoveOfADamagedAgent(t *testing.T) {
	const state = "/h/.local/state/ataniq/local/agents/notes"
	for name, damage := range map[string]func(m *machine){
		"the record":   func(m *machine) { m.write(m.base+state+".json", "{}") },
		"the settings": func(m *machine) { m.write(m.base+state+"/settings.json", "{}") },
		"the lock":     func(m *machine) { os.Remove(m.base + state + "/open.lock"); os.Mkdir(m.base+state+"/open.lock", 0o700) },
		"the state":    func(m *machine) { os.RemoveAll(m.base + state); os.Symlink(m.base+"/h/notes", m.base+state) },
	} {
		t.Run(name, func(t *testing.T) {
			m := made(t)
			damage(m)
			m.typed = "notes\n"
			s := m.ok("remove", "notes")
			if name == "the record" {
				has(t, s.out, "worked in is as it was.\n")
			}
			if got := m.left("notes"); len(got) != 0 {
				t.Errorf("left are %q", got)
			}
			if left, err := os.ReadDir(m.base + "/h/notes"); err != nil || len(left) != 0 {
				t.Errorf("in the user's folder there is %v (%v)", left, err)
			}
		})
	}
}
