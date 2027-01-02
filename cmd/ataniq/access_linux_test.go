package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"ataniq/internal/leadholder/buildid"
	"ataniq/internal/localagent"
)

const (
	warning   = "Web pages can mislead an agent, and it can send out what is in its folder.\n"
	nextStart = "This counts from its next start."
	hasItNow  = "It is running, and has this already.\n"
	restartIt = ":\n  ataniq stop notes\n  ataniq open notes\n"
	differs   = "It is running, and what it reaches now is different until you restart it" + restartIt
	canDiffer = "It is running, and what it reaches now can be different until you restart it" + restartIt
	onlyOwn   = `"notes" reaches its provider and nothing else. It cannot search the web or open a website.` + "\n"
	mayAll    = `"notes" may search the web and open every public website.` + "\n"
)

// plain refuses words that a user of the command need not know.
func plain(t *testing.T, s said) said {
	t.Helper()
	if w := regexp.MustCompile(`(?i)profile|digest|proxy`).FindString(s.out + s.errout); w != "" {
		t.Errorf("the output speaks of a %s:\n%s%s", w, s.out, s.errout)
	}
	return s
}

// access runs the command with the words after "access notes".
func (m *machine) access(words ...string) string {
	m.t.Helper()
	return plain(m.t, m.ok(append([]string{"access", "notes"}, words...)...)).out
}

func (m *machine) record() string { return m.base + "/h/.local/state/ataniq/local/agents/notes.json" }

func TestAccessChanges(t *testing.T) {
	m := made(t)
	has(t, m.access(), onlyOwn, "To change it:  ataniq access notes web off|search|on   or   ataniq access notes add SITE\n")
	for _, c := range []struct {
		words string
		want  localagent.Access
		says  string // in front of when it counts
	}{
		{"web off", localagent.Access{}, "That was so already.\n" + onlyOwn},
		{"web search", localagent.Access{Web: localagent.WebSearch},
			`"notes" may search the web: its provider does the search. It cannot open a website itself.` + "\n" + warning},
		{"add example.org", localagent.Access{Web: localagent.WebSearch, Sites: []string{"example.org"}},
			`"notes" may search the web: its provider does the search. It may open these websites, by exactly these names: example.org.` + "\n" + warning},
		{"web on", localagent.Access{Web: localagent.WebOn, Sites: []string{"example.org"}},
			`"notes" may search the web and open every public website. With the web off it may still open: example.org.` + "\n" + warning},
		{"web off", localagent.Access{Sites: []string{"example.org"}},
			`"notes" may open these websites, by exactly these names: example.org. It cannot search the web.` + "\n"},
		{"add B.Example.COM.", localagent.Access{Sites: []string{"b.example.com", "example.org"}},
			`"notes" may open these websites, by exactly these names: b.example.com, example.org. It cannot search the web.` + "\n" + warning},
		{"add Example.org", localagent.Access{Sites: []string{"b.example.com", "example.org"}},
			"example.org was among its websites already.\n" +
				`"notes" may open these websites, by exactly these names: b.example.com, example.org. It cannot search the web.` + "\n" + warning},
		{"remove EXAMPLE.org.", localagent.Access{Sites: []string{"b.example.com"}},
			`"notes" may open these websites, by exactly these names: b.example.com. It cannot search the web.` + "\n"},
		{"remove b.example.com", localagent.Access{}, onlyOwn},
		{"web on", localagent.Access{Web: localagent.WebOn}, mayAll + warning},
		{"web off", localagent.Access{}, onlyOwn},
	} {
		if got := m.access(strings.Fields(c.words)...); got != c.says+nextStart+"\n" {
			t.Errorf("%s says\n%s", c.words, got)
		}
		if got := m.agent("notes").Access; !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: the access is %+v, want %+v", c.words, got, c.want)
		}
		_, after, _ := strings.Cut(c.says, `"notes" `)
		after, _, _ = strings.Cut(after, "\n")
		has(t, m.access(), after)
	}
	if got := m.startedNames(); len(got) != 0 {
		t.Errorf("started %v", got)
	}
}

func TestAccessRefusals(t *testing.T) {
	m := made(t)
	m.access("add", "example.org")
	before, err := os.ReadFile(m.record())
	if err != nil {
		t.Fatal(err)
	}
	for site, words := range map[string]string{
		"https://example.org":  "without https://, a port or a page",
		"Example.org/page":     "give the name alone",
		"example.org:443":      "give the name alone",
		"*.example.org":        "without *",
		"example.org..":        "must not end with a dot",
		"example":              "has no dot",
		"LOCALHOST.":           "this computer itself",
		"192.0.2.1":            "it is an address",
		"printer.local":        "not for websites",
		"":                     "it is empty",
		"b\u00fccher.example":  "begins with xn--",
		"\u212aiwi.example":    "lower case", // a sign that looks like a K
		"a.example\nb.example": `a.example\nb.example`,
	} {
		for _, what := range []string{"add", "remove"} {
			s := plain(t, m.refused([]string{"access", "notes", what, site}, "cannot be a website of an agent", words))
			if strings.Count(s.errout, "\n") != 1 || s.out != "" {
				t.Errorf("%s %q says\n%s%s", what, site, s.out, s.errout)
			}
		}
	}
	plain(t, m.refused([]string{"access", "notes", "remove", "www.example.org"},
		`www.example.org is not among the websites that you have given "notes", so nothing was changed`, "ataniq access notes"))
	m.refused([]string{"access", "other"}, `no agent "other"`, "ataniq list", "ataniq new other")
	m.refused([]string{"access", "other", "web", "on"}, `no agent "other"`, "ataniq list", "ataniq new other")
	m.refused([]string{"access", "../x"}, "cannot be the name")
	m.refused([]string{"access", "../x", "web", "on"}, "cannot be the name")
	if after, err := os.ReadFile(m.record()); err != nil || !bytes.Equal(after, before) {
		t.Errorf("a refusal changed the record to %s (%v)", after, err)
	}
}

func TestTooManyWebsites(t *testing.T) {
	m := made(t)
	var sites []string
	for _, c := range "abcdefghijklmnopqrstuvwxyzABCDEF" {
		sites = append(sites, strings.ToLower(string(c))+map[bool]string{true: "2"}[c < 'a']+".example")
	}
	slices.Sort(sites)
	m.setAccess("notes", localagent.Access{Sites: sites})
	plain(t, m.refused([]string{"access", "notes", "add", "example.org"}, "at most 32 websites"))
	has(t, m.access("add", sites[0]), "already")
	has(t, m.ok("list").out, "\nnotes may open a.example, a2.example, b.example and 29 more.\n")
}

func TestAccessUsage(t *testing.T) {
	m := made(t)
	for _, args := range [][]string{
		{"access"}, {"access", "notes", "SECRET"}, {"access", "notes", "web"}, {"access", "notes", "web", "SECRET"},
		{"access", "notes", "web", "on", "SECRET"}, {"access", "notes", "web", ""}, {"access", "notes", "add"},
		{"access", "notes", "add", "a.example", "SECRET"}, {"access", "notes", "remove"}, {"access", "notes", ""},
		{"new", "--web", "on"}, {"new", "a", "--web"}, {"new", "a", "--web", "SECRET"}, {"new", "a", "--web="},
		{"new", "a", "--web", "on", "--web", "on"}, {"new", "a", "--SECRET"}, {"new", "a", "-SECRET"},
		{"new", "a", "b", "--web", "on", "SECRET"},
	} {
		s := m.runCtx(context.Background(), args...)
		if s.code != exitUsage || !strings.Contains(s.errout, "ataniq access NAME") || s.out != "" {
			t.Errorf("%q: status %d, %q", args, s.code, s.errout)
		}
		lacks(t, s.errout, "SECRET")
	}
	if got := m.left("a."); len(got) != 0 {
		t.Errorf("made %q", got)
	}
	m.uid = 0
	m.refused([]string{"access", "notes"}, "does not run as root")
}

// A running agent keeps its access and is not stopped.
func TestAccessOfARunningAgent(t *testing.T) {
	m := made(t)
	m.ok("open", "notes")
	m.closeWindows()
	lacks(t, m.access(), "running")
	const inList = "notes runs with what it was allowed to reach before you changed that. To restart it: ataniq stop notes, and then ataniq open notes."
	lacks(t, m.ok("list").out, "runs with", "may")

	has(t, m.access("web", "on"), mayAll+warning+nextStart+" "+differs)
	has(t, m.access(), mayAll+differs)
	has(t, m.ok("list").out, "\nnotes may search the web and open every public website.\n", inList)
	has(t, m.ok("open", "notes").out, mayAll+differs)
	if got := m.stateOf("notes"); got != stateOpen {
		t.Errorf("the state is %q", got)
	}
	m.closeWindows()

	// Back to what it was started with.
	has(t, m.access("web", "off"), onlyOwn+hasItNow)
	lacks(t, m.access(), "running")
	lacks(t, m.ok("list").out, inList)
	if s := m.ok("open", "notes"); s.out != "" {
		t.Errorf("open says\n%s", s.out)
	}
	m.closeWindows()
	if got := m.running(); !slices.Equal(got, both) || len(m.started) != 2 || len(m.stopped) != 0 {
		t.Fatalf("%v run, started %v, stopped %v", got, m.startedNames(), m.stopped)
	}

	// More than it has is taken away.
	m.access("web", "on")
	m.ok("stop", "notes")
	m.ok("open", "notes")
	m.closeWindows()
	has(t, m.ok("open", "notes").out, `"notes" may search the web and open every public website.`+"\n")
	m.closeWindows()
	m.access("web", "off")
	has(t, m.access(), onlyOwn+differs)
	has(t, m.ok("list").out, inList)
	has(t, m.ok("open", "notes").out, onlyOwn+differs)
}

// What a running agent was started with is not always known. It is then not said to
// be the same.
func TestAccessThatIsNotKnown(t *testing.T) {
	m := made(t)
	m.ok("open", "notes")
	m.closeWindows()
	file := m.agent("notes").HolderState + "/" + buildid.RecordFileName
	good, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	m.write(file, strings.Replace(string(good), `"epoch":1`, `"epoch":7`, 1))
	has(t, m.access(), onlyOwn+canDiffer)
	for name, data := range map[string]string{
		"no file":       "",
		"no text":       "{",
		"another start": strings.Replace(string(good), `"epoch":1`, `"epoch":7`, 1),
		"an older one":  `{"epoch":1}`,
	} {
		if err := os.Remove(file); err != nil {
			t.Fatal(err)
		}
		if data != "" {
			m.write(file, data)
		}
		m.setAccess("notes", localagent.Access{}) // the case before changed it
		says := m.access("web", "search")
		has(t, says, nextStart+" "+canDiffer)
		lacks(t, says, "already")
		if got := m.access(); !strings.Contains(got, canDiffer) {
			t.Errorf("%s: it says\n%s", name, got)
		}
		m.write(file, string(good))
	}

	// The holder of another build can differ for another reason.
	m.write(file, strings.Replace(string(good), strings.Repeat("2", 40), strings.Repeat("1", 40), 1))
	has(t, m.access(), canDiffer)
	m.write(file, string(good))
	has(t, m.access(), differs)

	m.systemdErr = errors.New("no bus")
	has(t, m.access(), "If it is running now, that can be different until you restart it"+restartIt)
	has(t, m.access("web", "on"), mayAll, nextStart+" If it is running now, restart it"+restartIt)
}

// An agent of another version of Ataniq gets the access, and is up to date with it.
func TestAccessAfterAnUpdate(t *testing.T) {
	m := made(t)
	m.ok("open", "notes")
	m.closeWindows()
	rev := revision
	t.Cleanup(func() { revision = rev })
	revision++
	has(t, m.access(), onlyOwn+canDiffer)
	has(t, m.access("web", "on"), mayAll, nextStart)
	if got := m.agent("notes").Access; got.Web != localagent.WebOn {
		t.Errorf("the access is %+v", got)
	}
}

// Nothing says "off" of an agent whose record cannot be used.
func TestAccessOfADamagedAgent(t *testing.T) {
	for name, damage := range map[string]func(good string) string{
		"no record of an agent": func(string) string { return "{}" },
		"another access":        func(good string) string { return strings.Replace(good, `"web": "on"`, `"web": "search"`, 1) },
		"no access": func(good string) string {
			return regexp.MustCompile(`(?s)  "access": \{.*?\},\n`).ReplaceAllString(good, "")
		},
		"a newer one": func(good string) string { return strings.Replace(good, `"revision": `, `"revision": 9`, 1) },
	} {
		t.Run(name, func(t *testing.T) {
			m := made(t)
			m.ok("new", "other")
			m.access("web", "on")
			good, err := os.ReadFile(m.record())
			if err != nil {
				t.Fatal(err)
			}
			bad := damage(string(good))
			if bad == string(good) {
				t.Fatal("nothing is damaged")
			}
			m.write(m.record(), bad)
			for _, words := range [][]string{nil, {"web", "off"}, {"add", "example.org"}} {
				s := plain(t, m.refused(append([]string{"access", "notes"}, words...), `what the agent "notes" may reach cannot be read: `))
				if s.out != "" {
					t.Errorf("it says %s", s.out)
				}
			}
			if after, err := os.ReadFile(m.record()); err != nil || string(after) != bad {
				t.Errorf("the record was changed to %s (%v)", after, err)
			}
			list := m.ok("list").out
			has(t, list, "\nWhat notes may reach cannot be read.\n")
			lacks(t, list, "notes may search", "other may")
		})
	}
}

// A file of the agent that is not as it was lets no change through.
func TestAccessHealsNothing(t *testing.T) {
	m := made(t)
	m.write(m.agent("notes").State+"/settings.json", "{}")
	m.refused([]string{"access", "notes", "web", "on"}, "settings.json", "not what Ataniq wrote")
	has(t, m.access(), onlyOwn)
}

func TestAccessWaitsForAStart(t *testing.T) {
	m := made(t)
	lock, err := m.app(nil, nil).lock(context.Background(), m.agent("notes"))
	if err != nil {
		t.Fatal(err)
	}
	m.lim.lock = 20 * time.Millisecond
	plain(t, m.refused([]string{"access", "notes", "web", "on"}, "Waiting for it", "try again when it is done"))
	if got := m.agent("notes").Access; got.Web != localagent.WebOff {
		t.Errorf("the access is %+v", got)
	}
	m.access() // only looks, and does not wait

	m.lim.lock = 20 * time.Second
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	m.isRefusal(m.runCtx(ctx, "access", "notes", "web", "on"), "you interrupted it")
	if err := lock.Close(); err != nil {
		t.Fatal(err)
	}
	m.access("web", "on")
}

// The command has the lock of the agent for as long as the store changes it. The
// test has the lock of the store, so that this takes a while.
func TestAccessHoldsTheLockOfAStart(t *testing.T) {
	m := made(t)
	state := m.agent("notes").State
	f, err := os.OpenFile(m.base+"/h/.local/state/ataniq/local/lock", os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := unix.Flock(int(f.Fd()), unix.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	done := make(chan said)
	go func() { done <- m.runCtx(context.Background(), "access", "notes", "web", "on") }()
	for end := time.Now().Add(20 * time.Second); !locked(state + "/" + lockFile); time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("the lock of the agent is free")
		}
	}
	select {
	case s := <-done:
		t.Fatalf("the change did not wait for the store: %+v", s)
	case <-time.After(50 * time.Millisecond):
	}
	if !locked(state + "/" + lockFile) {
		t.Error("the lock of the agent is free while the store changes it")
	}
	if got := m.agent("notes").Access; got.Web != localagent.WebOff {
		t.Errorf("the access is %+v before the change", got)
	}
	f.Close()
	if s := <-done; s.code != exitOK {
		t.Errorf("status %d: %s", s.code, s.errout)
	}
	if locked(state + "/" + lockFile) {
		t.Error("the lock of the agent is still taken")
	}
}

func TestOpenAndListSayTheAccess(t *testing.T) {
	m := made(t)
	m.ok("new", "other")
	table, _, _ := strings.Cut(m.ok("list").out, "\n\n")
	lacks(t, table, "may", "web")
	has(t, m.ok("open", "notes").out, `Starting "notes". Its sandbox is checked first`)
	m.ok("stop", "notes")
	for _, c := range []struct {
		access localagent.Access
		says   string
	}{
		{localagent.Access{Web: localagent.WebSearch}, "may search the web"},
		{localagent.Access{Web: localagent.WebOn, Sites: []string{"example.org"}}, "may search the web and open every public website"},
		{localagent.Access{Sites: []string{"a.example", "example.org"}}, "may open a.example, example.org"},
		{localagent.Access{Web: localagent.WebSearch, Sites: []string{"example.org"}}, "may search the web and open example.org"},
	} {
		m.setAccess("notes", c.access)
		list := m.ok("list").out
		has(t, list, "\n\nnotes "+c.says+".\n")
		lacks(t, list, "other may")
		header, _, _ := strings.Cut(table, "\n")
		if got, _, _ := strings.Cut(list, "\n"); got != header {
			t.Errorf("the head of the table is %q", got)
		}
		has(t, plain(t, m.ok("open", "notes")).out, `Starting "notes", which `+c.says+". Its sandbox is checked first")
		m.ok("stop", "notes")
	}
}

func TestNewWithTheWeb(t *testing.T) {
	for _, c := range []struct {
		words string
		web   string
	}{
		{"new notes --web on", localagent.WebOn},
		{"new --web search notes", localagent.WebSearch},
		{"new notes --web=search H/notes", localagent.WebSearch},
		{"new notes H/notes --web on", localagent.WebOn},
		{"new notes --web off", localagent.WebOff},
	} {
		m := newMachine(t)
		args := strings.Fields(strings.ReplaceAll(c.words, "H/", m.base+"/h/"))
		s := plain(t, m.ok(args...))
		has(t, s.out, `The agent "notes" is made.`, "\nStart it with:  ataniq open notes\n")
		ag := m.agent("notes")
		if ag.Access.Web != c.web {
			t.Errorf("%s: the access is %+v", c.words, ag.Access)
		}
		if strings.Contains(c.words, "H/") != (ag.Folder == m.base+"/h/notes") {
			t.Errorf("%s: the folder is %s", c.words, ag.Folder)
		}
		switch c.web {
		case localagent.WebOn:
			has(t, s.out, "\n\n"+mayAll+warning+"\nStart it")
		case localagent.WebSearch:
			has(t, s.out, "It cannot open a website itself.\n"+warning)
		default:
			lacks(t, s.out, "may search")
		}
		lacks(t, s.out, nextStart)
	}
}

// hook calls do once, when the text comes by.
type hook struct {
	io.Writer
	text string
	do   func()
}

func (h *hook) Write(b []byte) (int, error) {
	if h.do != nil && strings.Contains(string(b), h.text) {
		h.do()
		h.do = nil
	}
	return h.Writer.Write(b)
}

// Something goes wrong between the new agent and its access to the web.
func TestNewWhoseWebFails(t *testing.T) {
	const again = "ataniq access notes web on"
	for name, c := range map[string]struct {
		fault, mend func(m *machine, state string)
		words       []string
		web         string // in the record after the failure
	}{
		"before the change": {
			func(m *machine, state string) { os.Mkdir(state+"/"+lockFile, 0o700) },
			func(m *machine, state string) { os.Remove(state + "/" + lockFile) },
			[]string{`the agent "notes" is made, with the web off, because the change for the web failed: `, "To try that again: " + again + ". ", "ataniq open notes"},
			localagent.WebOff,
		},
		"in the change": {
			func(m *machine, state string) { m.write(state+"/"+lockFile, ""); os.Chmod(state, 0o500) },
			func(m *machine, state string) { os.Chmod(state, 0o700) },
			[]string{`the agent "notes" is made, but the change for the web did not come to its end: `, "To end it: " + again},
			localagent.WebOn,
		},
	} {
		t.Run(name, func(t *testing.T) {
			m := newMachine(t)
			state := m.base + "/h/.local/state/ataniq/local/agents/notes"
			var out, errout bytes.Buffer
			a := m.app(nil, &errout)
			a.out = &hook{&out, `The agent "notes" is made.`, func() { c.fault(m, state) }}
			s := said{a.run(context.Background(), []string{"new", "notes", "--web", "on"}), out.String(), errout.String()}
			m.isRefusal(plain(t, s), c.words...)
			has(t, s.out, m.base+"/h/ataniq/notes")
			lacks(t, s.out, "Start it with", "may search")
			if strings.Count(s.errout, "\n") != 1 {
				t.Errorf("the refusal is not one line:\n%s", s.errout)
			}
			store, err := localagent.Open(a.getenv)
			if err != nil {
				t.Fatal(err)
			}
			if got, err := store.Access("notes"); err != nil || got.Web != c.web {
				t.Errorf("the record says %+v (%v)", got, err)
			}
			if name == "in the change" {
				m.refused(strings.Fields(again)[1:], "the change did not come to its end", "run the same command again")
			}
			c.mend(m, state)
			m.ok(strings.Fields(again)[1:]...)
			if got := m.agent("notes").Access; got.Web != localagent.WebOn {
				t.Errorf("the access is %+v", got)
			}
			m.ok("open", "notes")
		})
	}
}
