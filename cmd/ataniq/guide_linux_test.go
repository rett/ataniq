package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"ataniq/internal/leadholder/buildid"
)

const guideFile = "../../docs/one-machine.md"

// builtInPin is the version of the client in the program itself. TestMain sets
// another one after this.
var builtInPin = pinVersion

// guide is the guide for users in its parts.
type guide struct {
	text     string
	commands []string // the lines of the sh blocks
	quotes   []string // the messages, each in a block of lines with "> "
	spans    []string // what is in backticks outside the blocks
}

func readGuide(t *testing.T) guide {
	t.Helper()
	b, err := os.ReadFile(guideFile)
	if err != nil {
		t.Fatal(err)
	}
	g := guide{text: string(b)}
	var prose, quote strings.Builder
	fence := false
	for _, line := range strings.Split(g.text, "\n") {
		words, quoted := strings.CutPrefix(line, "> ")
		if !quoted && quote.Len() > 0 {
			g.quotes = append(g.quotes, oneLine(quote.String()))
			quote.Reset()
		}
		switch {
		case fence && line == "```":
			fence = false
		case fence:
			g.commands = append(g.commands, line)
		case line == "```sh":
			fence = true
		case strings.HasPrefix(line, "```"):
			t.Fatalf("the test knows no block %q", line)
		case quoted:
			quote.WriteString(words + "\n")
		default:
			prose.WriteString(line + "\n")
		}
	}
	for _, m := range regexp.MustCompile("`([^`]+)`").FindAllStringSubmatch(prose.String(), -1) {
		g.spans = append(g.spans, m[1])
	}
	if fence || len(g.commands) == 0 || len(g.quotes) == 0 || len(g.spans) == 0 {
		t.Fatal("the guide has an open block, or no commands, messages or words of the program")
	}
	return g
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

func TestGuideIsShort(t *testing.T) {
	g := readGuide(t)
	if n := len(strings.Fields(g.text)); n >= 1200 {
		t.Errorf("the guide has %d words, want fewer than 1200", n)
	}
	if want := "in version " + builtInPin + "."; !strings.Contains(oneLine(g.text), want) {
		t.Errorf("the guide does not say %q", want)
	}
}

// The commands of the guide run in their order on one machine. At the end one of
// its two agents is deleted.
func TestGuideCommands(t *testing.T) {
	g := readGuide(t)
	m := newMachine(t)
	home := m.base + "/h"
	if err := os.MkdirAll(home+"/Documents/thesis", 0o700); err != nil {
		t.Fatal(err)
	}
	told, removed := "", false
	for _, line := range g.commands {
		args := strings.Fields(line)
		switch {
		case args[0] == "ataniq":
			for i := range args {
				if rest, ok := strings.CutPrefix(args[i], "~/"); ok {
					args[i] = home + "/" + rest
				}
			}
			s := m.ok(args[1:]...)
			told += s.out
			if args[1] == "open" {
				m.write(m.login(), "a login")
			}
		case args[0] == "loginctl":
			if !strings.Contains(told, line) {
				t.Errorf("the program does not tell the user to run %q", line)
			}
		case args[0] == "cd":
			// The one line that this test gives to a shell. It must not leave
			// the made-up home.
			names, ok := strings.CutPrefix(line, "cd ~/.local/state/ataniq/local && rm -r ")
			if !ok || !regexp.MustCompile(`^[a-z][a-z./ -]*$`).MatchString(names) || strings.Contains(names, "..") || strings.Contains(names, " /") {
				t.Fatalf("the test does not run this: %s", line)
			}
			cmd := exec.Command("/bin/sh", "-c", line)
			cmd.Dir, cmd.Env = home, []string{"HOME=" + home, "PATH=/usr/bin:/bin"}
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("%s: %v\n%s", line, err, out)
			}
			removed = true
		default:
			t.Errorf("the test does not know the command %q", line)
		}
	}
	if !removed {
		t.Fatal("the guide does not delete an agent")
	}

	filepath.WalkDir(home+"/.local/state/ataniq/local", func(p string, _ os.DirEntry, err error) error {
		if err != nil {
			t.Error(err)
		} else if strings.Contains(filepath.Base(p), "notes") {
			t.Errorf("%s is left of the deleted agent", p)
		}
		return nil
	})
	list := m.ok("list").out
	if strings.Contains(list, "notes") || !strings.Contains(list, home+"/Documents/thesis") {
		t.Errorf("the list after the end of notes:\n%s", list)
	}
	m.ok("new", "notes")
	has(t, m.ok("open", "notes").out, "The first time, sign in")
}

// guideMessages makes the program say every message that the guide quotes, each
// on a machine of its own.
var guideMessages = map[string]func(t *testing.T) said{
	"not ready": func(t *testing.T) said {
		m := newMachine(t)
		m.bwrapErr = errors.New("no")
		return m.refused([]string{"new", "notes"})
	},
	"no client": func(t *testing.T) said {
		m := newMachine(t)
		if err := os.Remove(m.base + "/bin/" + program(t)); err != nil {
			t.Fatal(err)
		}
		return m.refused([]string{"new", "notes"})
	},
	"another client": func(t *testing.T) said {
		m := newMachine(t)
		m.installClient(clientData + "later")
		p := m.base + "/bin/" + program(t)
		if err := errors.Join(os.Rename(p, m.base+"/99.0.1"), os.Symlink(m.base+"/99.0.1", p)); err != nil {
			t.Fatal(err)
		}
		return m.refused([]string{"new", "notes"})
	},
	"the home": func(t *testing.T) said {
		m := newMachine(t)
		return m.refused([]string{"new", "notes", m.base + "/h"})
	},
	"a worktree": func(t *testing.T) said {
		m := newMachine(t)
		m.write(m.base+"/h/notes/.git", "gitdir: ../other\n")
		return m.refused([]string{"new", "notes", m.base + "/h/notes"})
	},
	"a new repository": func(t *testing.T) said {
		m := made(t)
		m.repository("[core]\n")
		return m.ok("open", "notes")
	},
	"a failed start": func(t *testing.T) said {
		m := made(t)
		m.holder = holderRefuses
		return m.refused([]string{"open", "notes"})
	},
	"a second window": func(t *testing.T) said {
		m := made(t)
		m.ok("open", "notes")
		return m.ok("open", "notes")
	},
	"no systemd": func(t *testing.T) said {
		m := made(t)
		m.systemdErr = errors.New("no bus")
		return m.refused([]string{"open", "notes"})
	},
	"a changed file": func(t *testing.T) said {
		m := made(t)
		m.write(m.agent("notes").State+"/settings.json", "{}")
		return m.refused([]string{"open", "notes"})
	},
	"renewed": func(t *testing.T) said {
		m := made(t)
		m.update(t)
		return m.ok("open", "notes")
	},
	"still the old one": func(t *testing.T) said {
		m := made(t)
		m.ok("open", "notes")
		m.closeWindows()
		m.write(m.agent("notes").HolderState+"/"+buildid.RecordFileName,
			`{"epoch":1,"build":{"module":"ataniq","version":"v0.0.0","revision":"`+strings.Repeat("1", 40)+`"}}`)
		return m.refused([]string{"open", "notes"})
	},
}

// Every quoted message is one that the program says, and "…" stands for any
// words in it. The test makes no message that the guide does not quote.
func TestGuideMessages(t *testing.T) {
	quotes := readGuide(t).quotes
	quoted := map[string]bool{}
	for what, provoke := range guideMessages {
		t.Run(what, func(t *testing.T) {
			s := provoke(t)
			// The program of this test takes another version of the client.
			text := strings.ReplaceAll(oneLine(s.out+s.errout), clientVersion, builtInPin)
			found := false
			for _, q := range quotes {
				words := strings.Split(q, "…")
				for i := range words {
					words[i] = regexp.QuoteMeta(words[i])
				}
				if regexp.MustCompile(strings.Join(words, ".+")).MatchString(text) {
					found, quoted[q] = true, true
				}
			}
			if !found {
				t.Errorf("the guide does not quote this:\n%s", text)
			}
		})
	}
	for _, q := range quotes {
		if !quoted[q] {
			t.Errorf("the program never said %q", q)
		}
	}
}

// The other words in backticks are states of the list, or names of the few
// kinds below.
func TestGuideWords(t *testing.T) {
	states := []string{
		stateRunning, stateOpen, stateBusy, stateSilent, stateNever, stateStopped,
		stateCrashed, stateGone, stateRefused, stateDamaged, stateNotKnown,
	}
	names := []string{
		"ataniq", "notes", "bubblewrap", "su", "sudo", "PATH", "XDG_STATE_HOME", "ataniq/local",
		"~/ataniq/notes", ".git/config", ".git/hooks",
		`Ctrl+\`, "q", "?", "PgUp", "Esc", "Shift", // TestEndToEndParts and the console's tests press them
	}
	for _, span := range readGuide(t).spans {
		command := strings.HasPrefix(span, "ataniq ") && strings.Contains(usageText, strings.Replace(span, "notes", "NAME", 1))
		if !command && !slices.Contains(states, span) && !slices.Contains(names, span) {
			t.Errorf("the guide has %q in backticks, which is no command and no state", span)
		}
	}
	// The guide explains what a user does after a failure of this check.
	b, err := os.ReadFile("../../internal/leadholder/sandboxstart/local_release_linux.go")
	if err != nil {
		t.Fatal(err)
	}
	if !regexp.MustCompile(`12: +"the agent reaches its provider `).Match(b) {
		t.Error("check 12 is no longer the one of the way to the provider")
	}
}
