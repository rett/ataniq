package main

import (
	"errors"
	"os"
	"strings"
	"testing"
)

// stateOf is the agent's state in the list.
func (m *machine) stateOf(name string) string {
	m.t.Helper()
	for _, line := range strings.Split(m.ok("list").out, "\n") {
		if rest, ok := strings.CutPrefix(line, name+"  "); ok {
			state, _, _ := strings.Cut(strings.TrimSpace(rest), "   ")
			return strings.TrimSpace(state)
		}
	}
	m.t.Fatalf("%s is not in the list", name)
	return ""
}

// clearRuntime is what a restart does to the user's runtime folder.
func (m *machine) clearRuntime() {
	m.t.Helper()
	if err := os.RemoveAll(m.base + "/r/ataniq"); err != nil {
		m.t.Fatal(err)
	}
}

func TestListOfNothing(t *testing.T) {
	m := newMachine(t)
	has(t, m.ok("list").out, "no agents yet", "ataniq new NAME")
}

func TestListStates(t *testing.T) {
	m := made(t)
	want := func(when, state string) {
		t.Helper()
		if got := m.stateOf("notes"); got != state {
			t.Errorf("%s: the state is %q, want %q", when, got, state)
		}
	}
	want("made", stateNever)

	m.ok("open", "notes")
	want("with a window", stateOpen)
	has(t, m.ok("list").out, checksLine, m.base+"/h/notes")
	m.closeWindows()
	want("without a window", stateRunning)

	m.crash()
	want("after a crash", stateCrashed)
	if s := m.ok("list"); strings.Contains(s.out, "checks passed") {
		t.Error("the list speaks of checks, and nothing runs")
	}

	m.ok("open", "notes")
	m.ok("stop", "notes")
	want("stopped", stateStopped)
	// A restart changes nothing for one that had ended.
	m.clearRuntime()
	want("stopped, and then a restart", stateStopped)

	m.ok("open", "notes")
	m.crash()
	m.clearRuntime()
	want("a restart while it ran", stateGone)

	m.holder = holderEnds
	m.refused([]string{"open", "notes"}, "did not start")
	want("a start that failed", stateRefused)

	m.holder = holderAnswers
	m.ok("open", "notes")
	want("started again", stateOpen)
}

func TestListOfASilentAgent(t *testing.T) {
	m := made(t)
	m.units[both[0]] = &process{m: m, u: unit{Name: both[0]}}
	has(t, m.ok("list").out, stateSilent, "ataniq stop notes")
}

func TestListWithoutSystemd(t *testing.T) {
	m := made(t)
	m.ok("new", "other")
	m.systemdErr = errors.New("no bus")
	s := m.ok("list")
	has(t, s.out, "notes", "other", stateNotKnown, "not through su or sudo")
	if n := strings.Count(s.out, "no bus"); n != 1 {
		t.Errorf("the reason is there %d times", n)
	}
}

func TestListOfADamagedRecord(t *testing.T) {
	m := made(t)
	m.ok("new", "other")
	if err := os.WriteFile(m.base+"/h/.local/state/ataniq/local/agents/notes.json", []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	has(t, m.ok("list").out, stateDamaged, "notes.json")
	if got := m.stateOf("other"); got != stateNever {
		t.Errorf("the other agent is %q", got)
	}
}
