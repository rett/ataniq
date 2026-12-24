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
	rules := agentInstructions(t)
	table, err := permissionTable(rules)
	if err != nil {
		t.Fatal(err)
	}
	prefix := "| `" + subject + "` | "
	if strings.HasSuffix(subject, ".sh") {
		if err := checkSingleInstructionMention(rules, subject); err != nil {
			t.Fatal(err)
		}
	} else if strings.Count("\n"+rules, "\n"+prefix) > 1 {
		t.Fatalf("duplicate AGENTS.md row for %s", subject)
	}
	for line := range strings.Lines(table) {
		if strings.HasPrefix(line, prefix) {
			if strings.HasSuffix(subject, ".sh") && !strings.HasPrefix(strings.TrimPrefix(line, prefix), "`--") {
				t.Fatalf("the agent modes must follow %s in the second column", subject)
			}
			return strings.TrimSpace(line)
		}
	}
	t.Fatalf("missing permissions table row for %s", subject)
	return ""
}

func checkSingleInstructionMention(rules, path string) error {
	if n := strings.Count(rules, path); n != 1 {
		return fmt.Errorf("AGENTS.md mentions %s %d times, want once in its permission row", path, n)
	}
	return nil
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

// A kit's row inherits its actors and test exceptions from this table alone.
func permissionTable(rules string) (string, error) {
	const header = "| Script or target | What an agent may run | Who runs every other mode, and where | Targeted check | Guide |"
	_, permissions, found := strings.Cut(rules, "\n## Builds and host permissions\n")
	if !found {
		return "", fmt.Errorf("missing Builds and host permissions section in AGENTS.md")
	}
	permissions, _, _ = strings.Cut(permissions, "\n## ")
	preface, body, found := strings.Cut(permissions, "\n"+header+"\n| --- | --- | --- | --- | --- |\n")
	if !found {
		return "", fmt.Errorf("missing permissions table header %q in AGENTS.md", header)
	}
	for _, phrase := range []string{
		"\nRun scripts with `sh`, only in the agent modes listed. " +
			"A lead exception applies only to its mode, user and host. " +
			"Dev exceptions are for the scratch machine only, never on the authority host or the AI host.",
		". Ordinary tests never launch services or namespaces. " +
			"Ordinary tests never launch the real pasta, bubblewrap or systemd executables. " +
			"The Go test exceptions below apply to `./tests/` only, in the stated fixture, stub and refusal cases.\n",
		"arguments to `sh scripts/go-tool.sh test` after doctor.",
		"In a table command, type each `\\|` as a plain `|` for Go regexp alternation.",
	} {
		if !strings.Contains(preface, phrase) {
			return "", fmt.Errorf("missing %q in permissions table preface", phrase)
		}
	}
	end := 0
	for line := range strings.Lines(body) {
		if !strings.HasPrefix(line, "| ") {
			break
		}
		end += len(line)
	}
	if end == 0 {
		return "", fmt.Errorf("permissions table has no rows after its separator")
	}
	return body[:end], nil
}

func TestAgentInstructionCheckCommand(t *testing.T) {
	if _, err := permissionTable(agentInstructions(t)); err != nil {
		t.Fatal(err)
	}
}

func TestDeskKitRejectsInvalidPermissionTable(t *testing.T) {
	rules := agentInstructions(t)
	for _, tc := range []struct{ name, old, replacement string }{
		{"widened test exception", "apply to `./tests/` only", "apply to every Go package"},
		{"blank line after separator", "| --- | --- | --- | --- | --- |\n", "| --- | --- | --- | --- | --- |\n\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			changed := strings.Replace(rules, tc.old, tc.replacement, 1)
			if _, err := permissionTable(changed); err == nil {
				t.Fatal("accepted invalid permissions table")
			}
		})
	}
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

// Hold the recording rule and the sign-in folder sentence, so that a later
// shortening of AGENTS.md cannot drop either rule.
func TestAgentInstructionRecordings(t *testing.T) {
	rules := agentInstructions(t)
	const rule = "An agent never opens, copies or plays a recording of a lead's screen"
	if n := strings.Count(rules, rule); n != 1 {
		t.Errorf("AGENTS.md has %d copies of %q, want 1", n, rule)
	}
	const line = "\n- " + rule + ", except a capture the owner exported from a disposable project. " +
		"Only the owner names a project disposable.\n"
	_, list, found := strings.Cut(rules, "\n## Builds and host permissions\n")
	if !found {
		t.Fatal("missing Builds and host permissions section in AGENTS.md")
	}
	list, _, found = strings.Cut(list, "\n| Script or target |")
	if !found {
		t.Fatal("missing permissions table header in AGENTS.md")
	}
	if !strings.Contains(list, line) {
		t.Errorf("the list before the permissions table lacks the line %q", line)
	}
	requirePhrases(t, instructionRow(t, "qualification/devlaunch/agent-kit.sh"),
		"None reads anything in `WORKSPACE/sign-in`.")
}
