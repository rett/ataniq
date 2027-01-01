package main

import (
	"context"
	"os"
	"path"
	"slices"
	"strings"
	"testing"
)

const goesOnLine = "It goes on with your last conversation."

// spoke leaves a conversation in the agent's config folder, as the client does.
func (m *machine) spoke() {
	m.t.Helper()
	dir := path.Dir(m.login()) + "/projects/-work"
	if err := os.MkdirAll(dir, 0o700); err != nil {
		m.t.Fatal(err)
	}
	m.write(dir+"/one.jsonl", "{}\n")
}

// continued says whether the last start told the holder to go on.
func (m *machine) continued() bool {
	m.t.Helper()
	argv := m.started[len(m.started)-1].Argv
	n := 0
	for _, arg := range argv {
		if strings.Contains(arg, "continue") {
			n++
		}
	}
	if n > 1 || n == 1 && argv[len(argv)-1] != "--continue" {
		m.t.Errorf("the holder gets %q", argv)
	}
	return n == 1
}

func TestOpenGoesOn(t *testing.T) {
	m := made(t)
	lacks(t, m.ok("open", "notes").out, goesOnLine, "--fresh")
	if m.continued() {
		t.Error("the first start goes on with a conversation")
	}
	m.ok("stop", "notes")

	// It was opened, and nobody spoke to it.
	lacks(t, m.ok("open", "notes").out, goesOnLine)
	if m.continued() {
		t.Error("a start goes on with a conversation that is not there")
	}
	m.spoke()
	lacks(t, m.ok("open", "notes").out, goesOnLine) // only shown again
	m.ok("stop", "notes")

	s := m.ok("open", "notes")
	has(t, s.out, `Starting "notes". `+goesOnLine+" Its sandbox is checked first",
		"If its window closes at once, start it with a new conversation: ataniq open notes --fresh\n")
	if !m.continued() {
		t.Error("the holder is not told to go on")
	}
	m.ok("stop", "notes")

	for _, args := range [][]string{{"open", "notes", "--fresh"}, {"open", "--fresh", "notes"}} {
		lacks(t, m.ok(args...).out, goesOnLine, "--fresh")
		if m.continued() {
			t.Errorf("%q goes on with the last conversation", args)
		}
		m.ok("stop", "notes")
	}
	if _, err := os.Stat(path.Dir(m.login()) + "/projects/-work/one.jsonl"); err != nil {
		t.Errorf("the old conversation: %v", err)
	}
	m.ok("open", "notes")
	if !m.continued() {
		t.Error("the start after a fresh one does not go on")
	}
}

func TestFreshOfARunningAgent(t *testing.T) {
	m := made(t)
	m.spoke()
	m.ok("open", "notes")
	m.refused([]string{"open", "notes", "--fresh"}, `"notes" is running`, "ataniq stop notes", "ataniq open notes --fresh")
	if len(m.started) != 2 || len(m.windows) != 1 || !slices.Equal(m.running(), both) {
		t.Errorf("started %v, windows %q, running %v", m.startedNames(), m.windows, m.running())
	}
}

// The client can end at once when it cannot go on, before the holder's answer was
// seen or after it.
func TestGoingOnEndsAtOnce(t *testing.T) {
	const fresh = "ataniq open notes --fresh"
	for holder, words := range map[string]string{
		holderEnds:     "If that ends too, start it with a new conversation: " + fresh,
		holderEndsSoon: "it may not be able to go on with your last conversation. Start it with a new one: " + fresh,
	} {
		m := made(t)
		m.holder = holder
		lacks(t, m.refused([]string{"open", "notes"}).errout, "--fresh")
		m.spoke()
		s := m.refused([]string{"open", "notes"}, words)
		if strings.Count(s.errout, "\n") != 1 {
			t.Errorf("the refusal is not one line:\n%s", s.errout)
		}
	}
	m := made(t)
	m.spoke()
	m.holder = holderEnds
	s := m.refused([]string{"open", "notes", "--fresh"}, "Try again with: "+fresh)
	lacks(t, s.errout, "If that ends too")
	m.holder = holderRefuses // for a reason of its own
	lacks(t, m.refused([]string{"open", "notes"}).errout, "--fresh")
}

func TestOpenOptions(t *testing.T) {
	m := made(t)
	for _, args := range [][]string{
		{"open", "--fresh"}, {"open", "notes", "--fresh", "--fresh"}, {"open", "notes", "--SECRET"},
		{"open", "notes", "--fresh=SECRET"}, {"open", "notes", "SECRET", "--fresh"}, {"open", "notes", "--continue"},
		{"stop", "notes", "--fresh"},
	} {
		s := m.runCtx(context.Background(), args...)
		if s.code != exitUsage || strings.Contains(s.errout, "SECRET") {
			t.Errorf("%q: status %d, %s", args, s.code, s.errout)
		}
	}
	if len(m.started) != 0 {
		t.Errorf("started %v", m.startedNames())
	}
}
