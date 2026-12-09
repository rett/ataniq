package tests

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const instructionEntry = "CLAU" + "DE.md"

func agentInstructions(t *testing.T) string {
	t.Helper()
	requireInstructionImport(t, instructionEntry)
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
	for _, name := range []string{"AGENTS.md", instructionEntry} {
		info, err := os.Lstat(filepath.Join(root(t), name))
		if err != nil || !info.Mode().IsRegular() {
			t.Fatalf("%s must be a regular file at the root: %v", name, err)
		}
	}
	requireInstructionImport(t, instructionEntry)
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
			row = strings.TrimSpace(line)
		}
	}
	if row == "" {
		t.Fatalf("missing AGENTS.md row for %s", subject)
	}
	return row
}

// Each script's second cell opens with its complete mode declaration.
// Split the raw row so an escaped pipe within a cell stays part of that cell.
func checkAgentModeDeclaration(row, want string) error {
	cells := strings.SplitN(row, " | ", 3)
	if len(cells) != 3 {
		return fmt.Errorf("missing agent mode column in %s", row)
	}
	got, _, _ := strings.Cut(strings.TrimSuffix(cells[1], "."), ". ")
	if got != want {
		return fmt.Errorf("%s agent mode declaration is %q, want %q", cells[0], got, want)
	}
	return nil
}

func requireAgentModeDeclaration(t *testing.T, row, want string) {
	t.Helper()
	if err := checkAgentModeDeclaration(row, want); err != nil {
		t.Fatal(err)
	}
}

func TestDevLaunchUnitProofRejectsAddedAgentMode(t *testing.T) {
	row := instructionRow(t, "qualification/devlaunch/unitproof.sh")
	const want = "`--dry` or `--self-test` only"
	requireAgentModeDeclaration(t, row, want)
	withRun := strings.Replace(row, "| "+want, "| `--run` or "+want, 1)
	if checkAgentModeDeclaration(withRun, want) == nil {
		t.Fatal("unit proof accepted --run before --dry in the agent column")
	}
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
	const header = "| Script or target | What an agent may run | Who runs every other mode, and where | Targeted check | Guide |"
	_, permissions, found := strings.Cut(agentInstructions(t), "\n## Builds and host permissions\n")
	if !found {
		t.Fatal("missing Builds and host permissions section in AGENTS.md")
	}
	permissions, _, _ = strings.Cut(permissions, "\n## ")
	preface, _, found := strings.Cut(permissions, "\n"+header+"\n| --- | --- | --- | --- | --- |\n")
	if !found {
		t.Fatalf("missing permissions table header %q in AGENTS.md", header)
	}
	requirePhrases(t, preface,
		"\nRun scripts with `sh`, only in the agent modes listed. "+
			"A lead exception applies only to its mode, user and host. "+
			"Dev exceptions are for the scratch machine only, never on the authority host or the AI host.",
		". Ordinary tests never launch services or namespaces. "+
			"The Go test exceptions below apply to `./tests/` only, in the stated fixture, stub and refusal cases.\n",
		"arguments to `sh scripts/go-tool.sh test` after doctor.",
		"In a table command, type each `\\|` as a plain `|` for Go regexp alternation.")
}

func TestDevLaunchSeatKitAgentInstructions(t *testing.T) {
	row := instructionRow(t, "qualification/devlaunch/seat-kit.sh")
	requireAgentModeDeclaration(t, row, "`--dry` or `--self-test` only")
	requirePhrases(t, row, "The kit renders unit files into a new folder outside the checkout",
		"Lead alone runs `--write` unprivileged on the scratch machine only, never on the authority host or the AI host",
		"It runs none of the printed commands, installs no file, starts no unit and runs no executable of the managed path",
		"The lead types the root steps, including those for the daemon and seat units and the front",
		"the lead runs the root admin command and the owner makes the passkey on the phone")
}
