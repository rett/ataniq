package main

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"ataniq/internal/terminalconsole"
)

func TestAgentFlag(t *testing.T) {
	attach := []string{"--attach", "/run/x", "--ticket-file", "/run/t"}
	var errout bytes.Buffer
	cfg, _, ok := parse(append(attach, "--agent", "notes", "--viewer"), &errout)
	if !ok || cfg.options.Agent != "notes" || cfg.attach == nil || !cfg.attach.viewer {
		t.Fatalf("%+v: %s", cfg, errout.String())
	}
	if cfg, _, ok = parse(attach, &errout); !ok || cfg.options.Agent != "" {
		t.Fatalf("%+v: %s", cfg, errout.String())
	}
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"--agent", "notes"}, "--agent needs --attach"},
		{[]string{"--demo", "--agent", "notes"}, "--agent needs --attach"},
		{[]string{"--daemon", "/run/x", "--agent", "notes"}, "--agent needs --attach"},
		{append(attach, "--agent", ""), "--agent: a name has"},
		{append(attach, "--agent", "Bad\x1b]52;c;payload\a"), "--agent: a name has"},
	} {
		var out, errout bytes.Buffer
		if code := run(tc.args, &out, &errout); code != 2 || !strings.Contains(errout.String(), tc.want) || strings.Contains(errout.String(), "payload") {
			t.Errorf("%q: %d %s", tc.args, code, errout.String())
		}
	}
}

func TestSayAgentEnd(t *testing.T) {
	ended := func(n int) terminalconsole.AgentResult {
		return terminalconsole.AgentResult{Outcome: terminalconsole.AgentEnded, Status: n, StatusKnown: true}
	}
	for _, tc := range []struct {
		r    terminalconsole.AgentResult
		err  error
		code int
		what string
	}{
		{ended(0), nil, 0, "has ended."},
		{ended(130), nil, 0, "has ended."},
		{ended(143), nil, 0, "was stopped."},
		{ended(137), nil, 1, "ended by force"},
		{ended(1), nil, 1, "ended with an error (status 1)."},
		{terminalconsole.AgentResult{Outcome: terminalconsole.AgentEnded}, nil, 1, "nothing says why"},
		{terminalconsole.AgentResult{Outcome: terminalconsole.AgentLost}, nil, 1, "was lost"},
		{terminalconsole.AgentResult{Outcome: terminalconsole.AgentNotShown}, nil, 1, "did not answer"},
		{terminalconsole.AgentResult{}, nil, 0, "goes on running."},
		{terminalconsole.AgentResult{}, errors.New("no terminal"), 1, "after an error (no terminal)"},
	} {
		var out, errout bytes.Buffer
		code := sayAgentEnd("notes", tc.r, tc.err, &out, &errout)
		said, other := out.String(), errout.String()
		if tc.code != 0 {
			said, other = other, said
		}
		if code != tc.code || other != "" || !strings.Contains(said, tc.what) || !strings.Contains(said, `"notes"`) ||
			!strings.HasSuffix(said, " with: ataniq open notes\n") || strings.Count(said, "\n") != 2 {
			t.Errorf("%+v, %v: status %d\n%s%s", tc.r, tc.err, code, said, other)
		}
	}
}
