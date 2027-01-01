package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"ataniq/internal/agentegress"
	"ataniq/internal/leadholder/buildid"
	"ataniq/internal/localask"
	"ataniq/internal/localjobs"
	"ataniq/internal/phonesetup"
)

// The guide has two pages: one on an agent, and one on an agent that works while the
// user is away.
const (
	guideFile = "../../docs/one-machine.md"
	aloneFile = "../../docs/working-alone.md"
)

// builtInPin is the version of the client in the program itself. TestMain sets
// another one after this.
var builtInPin = pinVersion

// guide is a page of the guide for users in its parts, or both pages.
type guide struct {
	text     string
	commands []string // the lines of the sh blocks
	quotes   []string // the messages, each in a block of lines with "> "
	spans    []string // what is in backticks outside the blocks
}

// bothPages are the pages in the order in which a user reads them.
func bothPages(t *testing.T) guide {
	t.Helper()
	one, two := readGuide(t, guideFile), readGuide(t, aloneFile)
	return guide{
		text:     one.text + two.text,
		commands: slices.Concat(one.commands, two.commands),
		quotes:   slices.Concat(one.quotes, two.quotes),
		spans:    slices.Concat(one.spans, two.spans),
	}
}

func readGuide(t *testing.T, file string) guide {
	t.Helper()
	b, err := os.ReadFile(file)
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
		t.Fatalf("%s has an open block, or no commands, messages or words of the program", file)
	}
	return g
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

func TestGuideIsShort(t *testing.T) {
	for _, file := range []string{guideFile, aloneFile} {
		if n := len(strings.Fields(readGuide(t, file).text)); n >= 1350 {
			t.Errorf("%s has %d words, want fewer than 1350", file, n)
		}
	}
	g := readGuide(t, guideFile)
	if want := "in version " + builtInPin + " or newer."; !strings.Contains(oneLine(g.text), want) {
		t.Errorf("the guide does not say %q", want)
	}
}

// words are those of a command line, where some are in double quotes.
func words(line string) []string {
	var out []string
	for _, w := range regexp.MustCompile(`"[^"]*"|\S+`).FindAllString(line, -1) {
		out = append(out, strings.Trim(w, `"`))
	}
	return out
}

// No command stands twice in the guide, but for the stop that a removal needs.
func TestGuideShowsACommandOnce(t *testing.T) {
	seen := map[string]int{"ataniq stop notes": -1}
	for _, line := range bothPages(t).commands {
		if seen[line]++; seen[line] > 1 {
			t.Errorf("the guide has the command %q too often", line)
		}
	}
}

// follow runs the commands of a page in their order on the machine.
func (m *machine) follow(g guide, p *phone) {
	t := m.t
	t.Helper()
	home := m.base + "/h"
	m.secrets = append(m.secrets, testKey)
	told := ""
	for _, line := range g.commands {
		args := words(line)
		switch {
		case args[0] == "ataniq" && args[1] == "phone":
			told += p.run(args[2:]...).out
		case args[0] == "ataniq":
			for i := range args {
				if rest, ok := strings.CutPrefix(args[i], "~/"); ok {
					args[i] = home + "/" + rest
				}
			}
			m.typed = "notes\n" // to the question of a removal
			if args[1] == "key" {
				m.typed = testKey + "\n"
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
		case strings.HasPrefix(line, "systemctl --user restart "):
			if _, err := os.Stat("../../packaging/systemd/" + args[3] + ".service"); err != nil {
				t.Errorf("%q is for no unit of the package: %v", line, err)
			}
		default:
			t.Errorf("the test does not know the command %q", line)
		}
	}
}

// At the end of the first page one of its agents is deleted.
func TestGuideCommands(t *testing.T) {
	g := readGuide(t, guideFile)
	m := newMachine(t)
	home := m.base + "/h"
	if err := os.MkdirAll(home+"/Documents/thesis", 0o700); err != nil {
		t.Fatal(err)
	}
	m.follow(g, nil)
	if !slices.Contains(g.commands, "ataniq remove notes") {
		t.Fatal("the guide does not delete an agent")
	}
	if got := m.left("notes"); len(got) != 0 {
		t.Errorf("of the deleted agent there is left %q", got)
	}
	list := m.ok("list").out
	if strings.Contains(list, "notes") || !strings.Contains(list, home+"/Documents/thesis") {
		t.Errorf("the list after the end of notes:\n%s", list)
	}
	m.ok("new", "notes")
	has(t, m.ok("open", "notes").out, "The first time, sign in")
}

// The second page begins with the agent of the first one.
func TestGuideCommandsAlone(t *testing.T) {
	m := made(t)
	p := newPhone(m)
	m.follow(readGuide(t, aloneFile), p)
	if len(p.phones) != 1 {
		t.Errorf("the phones are %v", p.phones)
	}
	if got := strings.Count(m.ok("schedule", "notes").out, " 7:00 "); got != 2 || !m.timerOn {
		t.Errorf("the agent has %d jobs, and the timer is on: %v", got, m.timerOn)
	}
	m.keyIs("")
	// What the page says of the end.
	m.typed = "notes\n"
	m.ok("remove", "notes")
	if got := m.left("notes"); len(got) != 0 || m.timerOn {
		t.Errorf("of the deleted agent there is left %q, and the timer is on: %v", got, m.timerOn)
	}
	p.run("off")
	if !slices.Contains(p.ran, "systemctl --user disable --now ataniq-phone.service") {
		t.Errorf("it ran %q", p.ran)
	}
}

// The guide gives these times and this size in words.
func TestGuideTimes(t *testing.T) {
	text := oneLine(readGuide(t, aloneFile).text)
	for says, is := range map[string]bool{
		"The phone shows at most 64 KiB of text":     localask.MaxShown == 64<<10,
		"Twelve hours without an answer count as no": localask.Wait == 12*time.Hour,
		"A job may take two hours":                   localjobs.DefaultLimit == 2*time.Hour,
		"and never more than a day longer":           mostWaiting == 24*time.Hour,
	} {
		if !is || !strings.Contains(text, says) {
			t.Errorf("the guide does not say %q, or that is not so", says)
		}
	}
}

// The network helper refuses a longer question before the phone has it.
func TestGuideLongestQuestion(t *testing.T) {
	const says, most = "A question of more than 256 KiB does not come to the phone at all.", 256 << 10
	if !strings.Contains(oneLine(readGuide(t, aloneFile).text), says) {
		t.Errorf("the guide does not say %q", says)
	}
	m := newMachine(t)
	address := strings.TrimPrefix(serveHelper(t, m.base+"/r", m.base+"/no-phone"), "http://")
	for size, want := range map[int]string{most: "HTTP/1.1 200 ", most + 1: "HTTP/1.1 413 "} {
		c, err := net.Dial("tcp", address)
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		c.SetDeadline(time.Now().Add(20 * time.Second))
		fmt.Fprintf(c, "POST %s HTTP/1.1\r\nHost: x\r\nContent-Type: application/json\r\nContent-Length: %d\r\n\r\n", agentegress.AskPath, size)
		if size == most { // the other one is refused for its length alone
			io.WriteString(c, strings.Repeat("x", size))
		}
		if got, err := bufio.NewReader(c).ReadString('\n'); !strings.HasPrefix(got, want) {
			t.Errorf("a question of %d bytes gets %q (%v), want %q", size, got, err, want)
		}
	}
}

// Other people can have devices in the user's Tailscale network.
func TestGuideSaysWhoReachesThePhone(t *testing.T) {
	text := oneLine(readGuide(t, aloneFile).text)
	if !strings.Contains(text, "an address that only the devices of your Tailscale network reach") || strings.Contains(text, "own devices") {
		t.Error("the guide does not say that the devices of the Tailscale network reach the phone's address")
	}
}

// guideAccess is what a change of the access begins with in the guide.
const guideAccess = "ataniq access notes "

// The guide names each kind of change of the access. They run in the order of the
// guide, so the website is added to an agent with the web on.
func TestGuideAccess(t *testing.T) {
	m := made(t)
	m.ok("access", "notes", "web", "on") // or else the first one, off, would change nothing
	var got []string
	for _, span := range bothPages(t).spans {
		if words, ok := strings.CutPrefix(span, guideAccess); ok {
			m.ok(strings.Fields(span)[1:]...)
			access := m.agent("notes").Access
			got = append(got, strings.TrimSpace(words+": "+access.Web+" "+strings.Join(access.Sites, " ")))
		}
	}
	want := []string{
		"web off:", "web search: search", "web on: on",
		"add example.org: on example.org", "remove example.org: on",
	}
	if !slices.Equal(got, want) {
		t.Errorf("the changes of the guide make\n%q, want\n%q", got, want)
	}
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
		m.installClient(clientData + "other")
		p := m.base + "/bin/" + program(t)
		if err := errors.Join(os.Rename(p, m.base+"/1.0.1"), os.Symlink(m.base+"/1.0.1", p)); err != nil {
			t.Fatal(err)
		}
		return m.refused([]string{"new", "notes"})
	},
	"a client without a version": func(t *testing.T) said {
		m := newMachine(t)
		m.installClient(clientData + "other")
		m.clientSays("hello")
		return m.refused([]string{"new", "notes"})
	},
	"a changed client": func(t *testing.T) said {
		m := newMachine(t)
		m.installClient(clientData + "other")
		return m.refused([]string{"new", "notes"})
	},
	"an updated client": func(t *testing.T) said {
		m := made(t)
		m.installClient(clientData + "other")
		m.clientSays("99.0.1")
		return m.ok("open", "notes")
	},
	"an untested client": func(t *testing.T) said {
		m := newMachine(t)
		m.installClient(clientData + "other")
		m.clientSays("99.0.1")
		return m.ok("new", "notes")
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
	"no address": func(t *testing.T) said {
		m := newMachine(t)
		return m.runAs(context.Background(), func(a *app) {
			a.in = strings.NewReader("")
			a.tool = func(context.Context, ...string) (phonesetup.Result, error) {
				return phonesetup.Result{}, exec.ErrNotFound
			}
		}, "phone", "setup")
	},
	"no phone in time": func(t *testing.T) said {
		p := newPhone(newMachine(t))
		p.late = true
		return p.try("pair")
	},
	"no notices": func(t *testing.T) said {
		p := newPhone(newMachine(t))
		p.silent = true
		return p.try("test")
	},
	"a job at work": func(t *testing.T) said {
		m := made(t)
		id, _ := m.add("every hour", "x")
		m.ok("schedule", "notes", "run", id)
		m.begins()
		s := m.refused([]string{"schedule", "notes", "run", id})
		m.finish(0, `{"type":"result","result":"ok"}`)
		m.ended(id)
		return s
	},
	"a job of an open agent": func(t *testing.T) said {
		m := made(t)
		id, _ := m.add("every hour", "x")
		m.ok("open", "notes")
		return m.refused([]string{"schedule", "notes", "run", id})
	},
	"a job without the timer": func(t *testing.T) said {
		m := made(t)
		m.noTimer = true
		_, s := m.add("every hour", "x")
		return s
	},
	"the timer is off": func(t *testing.T) said {
		m := made(t)
		m.add("every hour", "x")
		m.timerOn = false
		return m.ok("schedule", "notes")
	},
	"a spending limit without a key": func(t *testing.T) said {
		return made(t).refused([]string{"schedule", "notes", "add", "every hour", "x", "--spend", "1"})
	},
	"no key": func(t *testing.T) said {
		return made(t).refused([]string{"key", "notes", "set"})
	},
	"a lost key": func(t *testing.T) said {
		m := made(t)
		m.key(testKey+"\n", "set")
		if err := os.Remove(m.keyFile("notes")); err != nil {
			t.Fatal(err)
		}
		return m.refused([]string{"open", "notes"})
	},
}

// Every quoted message is one that the program says, and "…" stands for any
// words in it. The test makes no message that the guide does not quote.
func TestGuideMessages(t *testing.T) {
	quotes := bothPages(t).quotes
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
		"ataniq", "notes", "bubblewrap", "XDG_STATE_HOME", "ataniq/local",
		"~/ataniq/notes", ".git/config", ".git/hooks", "git status", "git clone --no-local",
		"loginctl disable-linger", "/logout", "/resume", "sudo apt remove ataniq",
		"example.org", "www.example.org", "thesis", "loginctl enable-linger",
		`Ctrl+\`, "q", "?", "PgUp", "Esc", "Shift", // TestEndToEndParts and the console's tests press them
	}
	help := strings.NewReplacer("[", "", "]", "").Replace(usageText + scheduleText + phonesetup.Usage)
	for _, span := range bothPages(t).spans {
		command := (strings.HasPrefix(span, "ataniq ") || strings.HasPrefix(span, "--")) && strings.Contains(help, strings.Replace(span, "notes", "NAME", 1)) ||
			strings.HasPrefix(span, guideAccess) // TestGuideAccess runs them
		if _, err := localjobs.Parse(span); err == nil {
			command = true // a time for a job
		}
		if !command && !slices.Contains(states, span) && !slices.Contains(names, span) {
			t.Errorf("the guide has %q in backticks, which is no command and no state", span)
		}
	}
	// The guide explains what a user does after a failure of this check.
	b, err := os.ReadFile("../../internal/leadholder/sandboxstart/local_release_linux.go")
	if err != nil {
		t.Fatal(err)
	}
	if !regexp.MustCompile(`12: +"the agent reaches its provider's servers `).Match(b) {
		t.Error("check 12 is no longer the one of the way to the provider")
	}
}
