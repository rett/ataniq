package tests

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func agentInstructions(t *testing.T) string {
	t.Helper()
	return readFile(t, filepath.Join(root(t), "AGENTS.md"))
}

func TestAgentInstructionSize(t *testing.T) {
	const limit = 24000
	if n := len(agentInstructions(t)); n > limit {
		t.Errorf("AGENTS.md is %d bytes, limit %d", n, limit)
	}
}

// Keep both runtime entry points regular files. The import gives both
// runtimes every permission guard below, with no second copy to drift.
func TestAiHostInstructionFiles(t *testing.T) {
	const entry = "CLAU" + "DE.md"
	for _, name := range []string{"AGENTS.md", entry} {
		info, err := os.Lstat(filepath.Join(root(t), name))
		if err != nil || !info.Mode().IsRegular() {
			t.Fatalf("%s must be a regular file at the root: %v", name, err)
		}
	}
	requireInstructionImport(t, entry)
}

// Also check the runtime entry when running an individual kit's targeted gate.
func requireInstructionImport(t *testing.T, entry string) {
	t.Helper()
	if got := readFile(t, filepath.Join(root(t), entry)); got != "@AGENTS.md\n" {
		t.Errorf("%s must import AGENTS.md on its own line", entry)
	}
}

// Match the first cell so a neighboring kit cannot supply a missing clause.
// GFM table cells escape pipes even inside code spans.
func instructionRow(t *testing.T, subject string) string {
	t.Helper()
	prefix := "| `" + subject + "` | "
	var row string
	for line := range strings.Lines(agentInstructions(t)) {
		if strings.HasSuffix(subject, ".sh") && strings.Contains(line, subject) && !strings.HasPrefix(line, prefix) {
			t.Fatalf("%s appears outside its own AGENTS.md row: %s", subject, line)
		}
		if strings.HasPrefix(line, prefix) {
			if row != "" {
				t.Fatalf("duplicate AGENTS.md row for %s", subject)
			}
			if strings.HasSuffix(subject, ".sh") && !strings.HasPrefix(strings.TrimPrefix(line, prefix), "`--") {
				t.Fatalf("the agent modes must follow %s in the second column", subject)
			}
			row = strings.ReplaceAll(strings.TrimSpace(line), `\|`, "|")
		}
	}
	if row == "" {
		t.Fatalf("missing AGENTS.md row for %s", subject)
	}
	return row
}

func requirePhrases(t *testing.T, body string, phrases ...string) {
	t.Helper()
	for _, phrase := range phrases {
		if !strings.Contains(body, phrase) {
			t.Errorf("missing %q in %s", phrase, body)
		}
	}
}

func forbidPhrases(t *testing.T, body string, phrases ...string) {
	t.Helper()
	for _, phrase := range phrases {
		if strings.Contains(body, phrase) {
			t.Errorf("unexpected %q in %s", phrase, body)
		}
	}
}

// A rule can also name a script by its short name outside the table.
// Keep those mentions separate from scripts with different permissions.
func separateInstructionLines(t *testing.T, name string, others ...string) {
	t.Helper()
	for line := range strings.Lines(agentInstructions(t)) {
		if strings.Contains(line, name) {
			forbidPhrases(t, line, others...)
		}
	}
}

func TestAgentInstructionCheckCommand(t *testing.T) {
	requirePhrases(t, agentInstructions(t), "arguments to `sh scripts/go-tool.sh test` after doctor",
		"The Go test exceptions below apply to `./tests/` only, in the stated fixture, stub and refusal cases")
}

func TestDevLaunchSeatKitAgentInstructions(t *testing.T) {
	row := instructionRow(t, "qualification/devlaunch/seat-kit.sh")
	requirePhrases(t, row, "`--dry` or `--self-test` only",
		"Lead alone runs `--write` unprivileged on the scratch machine only, never on the authority host or the AI host",
		"The lead types the root steps for the daemon and seat units and the front",
		"the lead runs the root admin command and the owner makes the passkey on the phone")
}
