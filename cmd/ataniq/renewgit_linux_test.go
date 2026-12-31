package main

import (
	"os"
	"strings"
	"testing"
)

// repository makes a .git in the agent's folder.
func (m *machine) repository(config string) {
	m.t.Helper()
	git := m.base + "/h/notes/.git"
	for _, d := range []string{"/info", "/hooks"} {
		if err := os.MkdirAll(git+d, 0o755); err != nil {
			m.t.Fatal(err)
		}
	}
	m.write(git+"/config", config)
}

func TestOpenWithAGitThatCameOrWent(t *testing.T) {
	m := made(t)
	m.ok("open", "notes")
	m.ok("stop", "notes")
	m.write(m.login(), "a secret")

	const came, went = "There is a new Git repository in the folder.", "The Git repository in the folder is gone"
	line := func(s said, start string) string {
		t.Helper()
		for _, l := range strings.Split(s.out, "\n") {
			if strings.HasPrefix(l, start) {
				return l
			}
		}
		t.Errorf("no line begins with %q:\n%s", start, s.out)
		return ""
	}
	m.repository("[core]\n")
	s := m.ok("open", "notes")
	has(t, line(s, came), "may come from the agent", "a git command that you run in it can then run the agent's commands")
	if !m.agent("notes").Profile.HasGitRows() {
		t.Error("the repository is not protected")
	}
	m.ok("stop", "notes")
	if s := m.ok("open", "notes"); strings.Contains(s.out, "Git") {
		t.Errorf("it is told again:\n%s", s.out)
	}
	m.ok("stop", "notes")

	if err := os.RemoveAll(m.base + "/h/notes/.git"); err != nil {
		t.Fatal(err)
	}
	m.repository("[core]\n\tanew = 1\n")
	line(m.ok("open", "notes"), came)
	m.ok("stop", "notes")

	if err := os.RemoveAll(m.base + "/h/notes/.git"); err != nil {
		t.Fatal(err)
	}
	line(m.ok("open", "notes"), went)
	m.ok("stop", "notes")
	if got := m.units[both[0]]; got != nil {
		t.Error("it still runs")
	}
	if b, err := os.ReadFile(m.login()); err != nil || string(b) != "a secret" {
		t.Errorf("the login is %q (%v)", b, err)
	}

	m.repository("[include]\n\tpath = ../x\n")
	n := len(m.started)
	m.refused([]string{"open", "notes"}, ".git/config has an include section", "Remove that section", "move .git away")
	if len(m.started) != n {
		t.Error("an agent with a refused repository was started")
	}
}

// An update of Ataniq and a new repository can meet in one open.
func TestOpenRenewsBoth(t *testing.T) {
	m := made(t)
	m.update(t)
	m.repository("[core]\n")
	has(t, m.ok("open", "notes").out, "is up to date now", "There is a new Git repository in the folder")
	if ag := m.agent("notes"); ag.ClientVersion != "9.9.10" || !ag.Profile.HasGitRows() {
		t.Errorf("the agent is %+v", ag)
	}
}
