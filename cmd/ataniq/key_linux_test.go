package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"ataniq/internal/agentegress"
	"ataniq/internal/localagent"
)

// These only have the form of a key.
const (
	testKey  = "made-up-key-number-one-0123456789"
	otherKey = "made-up-key-number-two-9876543210"
)

const (
	hasSubscription = `"notes" signs in with your subscription, on the client's own screen.` + "\n"
	hasKey          = `"notes" uses an API key.` + "\n"
	keySaved        = `The API key of "notes" is saved. The agent can use it and cannot read it.
Requests with it are paid by use, and not by your subscription.
Best is a key made for this agent alone, with a spending limit at the provider.
`
	keyDeleted    = `The API key of "notes" is deleted here. At the provider it stays valid until you delete it there.` + "\n"
	restartsNotes = "restart it:\n  ataniq stop notes\n  ataniq open notes\n"
)

// key runs the command with the words after "key notes" and the input typed. Nothing
// that it says holds a part of a key.
func (m *machine) key(typed string, words ...string) string {
	m.t.Helper()
	m.secrets = append(m.secrets, testKey[:12], otherKey[len(otherKey)-8:])
	m.typed = typed
	s := plain(m.t, m.ok(append([]string{"key", "notes"}, words...)...))
	if m.hidden {
		m.t.Error("the terminal goes on hiding what is typed")
	}
	return s.out
}

func (m *machine) keyFile(name string) string {
	return m.base + "/h/.local/state/ataniq/local/keys/" + name
}

// keyIs checks the file of the key. "" is no file.
func (m *machine) keyIs(want string) {
	m.t.Helper()
	b, err := os.ReadFile(m.keyFile("notes"))
	if string(b) != want || want == "" && !errors.Is(err, os.ErrNotExist) {
		m.t.Errorf("the file of the key has %q (%v), want %q", b, err, want)
	}
	if info, err := os.Lstat(m.keyFile("notes")); err == nil && info.Mode() != 0o600 {
		m.t.Errorf("the file of the key has the mode %v", info.Mode())
	}
}

func TestKey(t *testing.T) {
	m := made(t)
	says := func(got, want string) {
		t.Helper()
		if got != want {
			t.Errorf("it says\n%s\nwant\n%s", got, want)
		}
	}
	const next = "This counts from its next start.\n"
	says(m.key(""), hasSubscription)
	says(m.key(testKey+"\n", "set"), keySaved+next)
	m.keyIs(testKey)
	says(m.key(""), hasKey)
	says(m.key("  "+otherKey+" \r\nmore\n", "set"), keySaved+next)
	m.keyIs(otherKey)
	if ag := m.agent("notes"); ag.SignIn != localagent.APIKey {
		t.Errorf("the agent signs in with %q", ag.SignIn)
	}

	if err := os.Remove(m.keyFile("notes")); err != nil {
		t.Fatal(err)
	}
	says(m.key(""), `"notes" uses an API key, but that is gone. Give it one with: ataniq key notes set`+"\n")
	m.refused([]string{"open", "notes"}, "its key is gone", "ataniq key notes set", "ataniq key notes remove")
	has(t, m.ok("list").out, "its key is gone", "ataniq key notes set")
	says(m.key(otherKey, "set"), keySaved+next) // without a line end

	const back = "From its next start on it signs in with your subscription, on the client's own screen.\n"
	says(m.key("", "remove"), keyDeleted+back)
	m.keyIs("")
	says(m.key("", "remove"), `"notes" has no API key.`+"\n"+back)
	says(m.key(""), hasSubscription)
	if got := m.startedNames(); len(got) != 0 {
		t.Errorf("started %v", got)
	}
}

// The prompt is for a terminal only, and not in the output.
func TestKeyPrompt(t *testing.T) {
	m := made(t)
	m.typed = testKey + "\n"
	s := m.ok("key", "notes", "set")
	if s.errout != `The API key for "notes", which is not shown as you type or paste it: ` || s.out != keySaved+"This counts from its next start.\n" {
		t.Errorf("it says %q and %q", s.errout, s.out)
	}
	m.noTerminal, m.typed = true, otherKey+"\n"
	if s := m.ok("key", "notes", "set"); s.errout != "" {
		t.Errorf("without a terminal it asks %q", s.errout)
	}
	m.keyIs(otherKey)
}

func TestKeyRefusals(t *testing.T) {
	m := made(t)
	before, err := os.ReadFile(m.record())
	if err != nil {
		t.Fatal(err)
	}
	m.secrets = append(m.secrets, "SECRET")
	for typed, words := range map[string]string{
		"":                                      "no key was given, and nothing was changed",
		"\n" + testKey + "\n":                   "no key was given, and nothing was changed",
		"SECRET\n":                              "cannot be an API key: it has 6 characters",
		"SECRET SECRET SECRET SECRET\n":         "cannot be an API key: it has a blank",
		"SECRET\x1a" + testKey + "\n":           "cannot be an API key: it has a blank",
		strings.Repeat("SECRET", 100) + "\n":    "cannot be an API key: it has 600 characters",
		strings.Repeat("SECRET", 100_000) + "x": "cannot be an API key",
	} {
		m.typed = typed
		if s := plain(t, m.refused([]string{"key", "notes", "set"}, words)); s.out != "" {
			t.Errorf("it says %q", s.out)
		}
	}
	for _, words := range [][]string{{"set"}, {"remove"}, {}} {
		m.in = reader(func() string { t.Error("asked for the key of no agent"); return "\n" })
		m.refused(append([]string{"key", "other"}, words...), `no agent "other"`, "ataniq list", "ataniq new other")
		// A key in the place of the name.
		m.refused(append([]string{"key", "SECRET_not-a-name"}, words...), "cannot be the name of an agent", "ataniq list")
	}
	m.in = nil
	m.hideErr = errors.New("no")
	m.typed = testKey + "\n"
	m.refused([]string{"key", "notes", "set"}, "cannot be kept from showing the key", "nothing was changed")
	m.keyIs("")
	if after, err := os.ReadFile(m.record()); err != nil || !bytes.Equal(after, before) {
		t.Errorf("a refusal changed the record to %s (%v)", after, err)
	}
	m.uid = 0
	m.refused([]string{"key", "notes"}, "does not run as root")
}

func TestKeyUsage(t *testing.T) {
	m := made(t)
	for _, args := range [][]string{
		{"key"}, {"key", "notes", "SECRET"}, {"key", "notes", ""}, {"key", "notes", "set", "SECRET"}, {"key", "notes", "remove", "SECRET"},
		{"key", "notes", "set", ""}, {"key", "notes", "--SECRET"}, {"key", "notes", "set", "a", "SECRET"}, {"key", "notes", "set=SECRET"},
	} {
		s := m.runCtx(context.Background(), args...)
		if s.code != exitUsage || !strings.Contains(s.errout, "ataniq key NAME") || s.out != "" {
			t.Errorf("%q: status %d, %q", args, s.code, s.errout)
		}
		lacks(t, s.errout, "SECRET")
	}
	m.keyIs("")
}

// What is true for an agent that runs, in every order of its start and the change.
func TestKeyOfARunningAgent(t *testing.T) {
	m := made(t)
	m.ok("open", "notes")
	m.closeWindows()
	if got := m.started[0].Argv[2]; got != (localagent.Access{}).Digest() {
		t.Errorf("the helper gets %s", got)
	}
	const (
		stays     = "It is running with your subscription until you " + restartsNotes
		goesOn    = "It is running with your subscription, and goes on.\n"
		uses      = "It is running, and uses this key from its next request on.\n"
		cut       = "It is running without a key now, and its requests to the provider fail. To let it sign in with your subscription, " + restartsNotes
		canDo     = "If it is running with an API key, it uses this one from its next request on. If it is running with your subscription, " + restartsNotes
		canFail   = "If it was started with an API key and is running, its requests to the provider fail now. To let it sign in with your subscription, " + restartsNotes
		different = `"notes" reaches its provider and nothing else. It cannot search the web or open a website.` + "\n" +
			"It is running, and what it reaches now or how it signs in is different until you " + restartsNotes
	)
	ends := func(got, want string) {
		t.Helper()
		if !strings.HasSuffix(got, want) || strings.Count(got, "running") != strings.Count(want, "running") {
			t.Errorf("it says\n%s\nwant at the end\n%s", got, want)
		}
	}
	ends(m.key(testKey, "set"), stays)
	ends(m.ok("open", "notes").out, different)
	m.closeWindows()
	has(t, m.access(), different)
	has(t, m.ok("list").out, "notes runs with what it was allowed to reach, or the sign-in that it had, before you changed that.")
	ends(m.key(otherKey, "set"), canDo) // the record said key already, and it has none
	ends(m.key("", "remove"), goesOn)

	m.key(testKey, "set")
	m.ok("stop", "notes")
	m.started = nil
	if s := m.ok("open", "notes"); strings.Contains(s.out, "sign in on") {
		t.Errorf("open speaks of a sign-in:\n%s", s.out)
	}
	m.closeWindows()
	ag := m.agent("notes")
	if got := m.started[0].Argv; got[2] != ag.HelperDigest() || got[2] == ag.Access.Digest() {
		t.Errorf("the helper gets %q", got)
	}
	ends(m.key(otherKey, "set"), uses)
	m.keyIs(otherKey)
	ends(m.key("", "remove"), cut)
	m.keyIs("")
	ends(m.key("", "remove"), canFail)
	ends(m.key(testKey, "set"), uses)

	m.access("web", "on") // now it differs by its access alone
	ends(m.key(otherKey, "set"), canDo)
	m.systemdErr = errors.New("no bus")
	ends(m.key("", "remove"), canFail)
	ends(m.key(testKey, "set"), canDo)
	m.systemdErr = nil
	if got := m.running(); !reflect.DeepEqual(got, both) || len(m.stopped) != 2 {
		t.Errorf("%v run, and %v were stopped", got, m.stopped)
	}
}

func TestFirstOpenWithAKey(t *testing.T) {
	m := made(t)
	m.key(testKey, "set")
	s := m.ok("open", "notes")
	has(t, s.out, "It uses its API key, so there is no sign-in on the client's own screen.\n")
	lacks(t, s.out, "The first time")
}

// The change waits for a start, and a start for the change. The input comes first, so
// that nobody waits for a user who types.
func TestKeyHoldsTheLockOfAStart(t *testing.T) {
	m := made(t)
	lock, err := m.app(nil, nil).lock(context.Background(), m.agent("notes"))
	if err != nil {
		t.Fatal(err)
	}
	m.lim.lock = 20 * time.Millisecond
	m.typed = testKey + "\n"
	for _, what := range []string{"set", "remove"} {
		m.refused([]string{"key", "notes", what}, "Waiting for it", "try again when it is done")
	}
	m.keyIs("")
	m.key("") // only looks
	if err := lock.Close(); err != nil {
		t.Fatal(err)
	}

	state := m.agent("notes").State
	m.in = reader(func() string {
		if locked(state + "/" + lockFile) {
			t.Error("the lock is taken while the user types")
		}
		return testKey + "\n"
	})
	m.ok("key", "notes", "set")
	m.in = nil

	f, err := os.OpenFile(m.base+"/h/.local/state/ataniq/local/lock", os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := unix.Flock(int(f.Fd()), unix.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	done := make(chan said)
	go func() { done <- m.runCtx(context.Background(), "key", "notes", "remove") }()
	if !until(t, 20*time.Second, func() bool { return locked(state + "/" + lockFile) }) {
		t.Error("the lock of the agent is free while the store changes it")
	}
	f.Close()
	if s := <-done; s.code != exitOK {
		t.Errorf("status %d: %s", s.code, s.errout)
	}
	m.keyIs("")
}

func TestKeyInterrupted(t *testing.T) {
	m := made(t)
	m.in, _ = io.Pipe()
	ctx, stop := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer stop()
	m.isRefusal(m.runCtx(ctx, "key", "notes", "set"), "you interrupted it, and nothing was changed")
	// The user types the whole key and then ends the command.
	ctx, stop = context.WithCancel(context.Background())
	defer stop()
	m.in = reader(func() string { stop(); return testKey + "\n" })
	m.isRefusal(m.runCtx(ctx, "key", "notes", "set"), "you interrupted it, and nothing was changed")
	if m.hidden {
		t.Error("the terminal goes on hiding what is typed")
	}
	m.keyIs("")
}

// A damaged agent keeps no key that the user removes, and gets none.
func TestKeyOfADamagedAgent(t *testing.T) {
	m := made(t)
	m.key(testKey, "set")
	settings := m.agent("notes").State + "/settings.json"
	m.write(settings, "{}")
	m.typed = otherKey
	m.refused([]string{"key", "notes", "set"}, "not what Ataniq wrote")
	m.keyIs(testKey)
	m.refused([]string{"key", "notes", "remove"}, `"notes" has no API key any more, but the change to your subscription did not come to its end`, "not what Ataniq wrote")
	m.keyIs("")
}

// The change ends between the key and the record.
func TestKeyThatIsSavedByHalf(t *testing.T) {
	m := made(t)
	m.secrets = append(m.secrets, testKey[:12])
	records := filepath.Dir(m.record())
	// The lock is there already, so that only the writing fails.
	lock, err := m.app(nil, nil).lock(context.Background(), m.agent("notes"))
	if err != nil {
		t.Fatal(err)
	}
	lock.Close()
	if err := os.Chmod(records, 0o500); err != nil {
		t.Fatal(err)
	}
	m.typed = testKey
	m.refused([]string{"key", "notes", "set"}, "the key is in its file", "run the same command again", "ataniq key notes remove")
	m.keyIs(testKey)
	if err := os.Chmod(records, 0o700); err != nil {
		t.Fatal(err)
	}
	has(t, m.key("", "remove"), keyDeleted)
	m.keyIs("")
}

func TestRemoveOfAnAgentWithAKey(t *testing.T) {
	m := made(t)
	m.key(testKey, "set")
	helper := agentegress.HelperFolder(m.base+"/r", "notes")
	if err := os.MkdirAll(helper, 0o700); err != nil {
		t.Fatal(err)
	}
	m.write(helper+"/waited", "{}")
	m.typed = "notes\n"
	s := m.ok("remove", "notes")
	has(t, s.out, "its API key, its\n", "The API key stays valid at the provider", "ataniq key notes remove")
	lacks(t, s.out, "Did you sign out")
	if got := m.left("notes"); len(got) != 0 {
		t.Errorf("left are %q", got)
	}
}

// Whoever opens the socket of the phone's service can ask in the name of any agent. So
// nothing that a sandbox has leads to its folder, nor to the helper's own one or to the
// keys.
func TestNoMountLeadsToThePhone(t *testing.T) {
	m := made(t)
	run := m.base + "/r"
	secret := []string{
		agentegress.PhoneFolder(run), filepath.Dir(agentegress.HelperFolder(run, "notes")), filepath.Dir(m.keyFile("notes")),
	}
	for _, dir := range secret {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	m.repository("[core]\n")
	check := func(what string) {
		t.Helper()
		m.ok("open", "notes")
		m.ok("stop", "notes")
		binds, err := m.agent("notes").Profile.Binds()
		if err != nil {
			t.Fatal(err)
		}
		egress := false
		for _, b := range binds {
			if b.Source == "" {
				continue
			}
			source, err := filepath.EvalSymlinks(b.Source)
			if err != nil {
				source = b.Source // a place that not every system has
			}
			egress = egress || source == run+"/ataniq/egress/notes"
			for _, dir := range secret {
				if within(source, dir) || within(dir, source) {
					t.Errorf("%s: %s is in the sandbox as %s, and %s lies on its way", what, source, b.Inside, dir)
				}
			}
		}
		if !egress {
			t.Errorf("%s: the socket of the helper is not among %d mounts", what, len(binds))
		}
	}
	check("a subscription")
	m.key(testKey, "set")
	check("an API key")
	m.access("web", "on")
	check("the web on")

	// Nor can the user give an agent such a folder to work in.
	for _, folder := range append(secret, run, run+"/ataniq", run+"/ataniq/phone", filepath.Dir(run)) {
		m.refused([]string{"new", "other", folder}, "folder")
	}
	if err := os.Symlink(secret[0], m.base+"/h/link"); err != nil {
		t.Fatal(err)
	}
	m.refused([]string{"new", "other", m.base + "/h/link"}, "folder")
}

// within says that p is dir or lies below it.
func within(p, dir string) bool {
	return p == dir || strings.HasPrefix(p, strings.TrimSuffix(dir, "/")+"/")
}

// ---- with a real terminal ----

// terminal runs the command itself in a window.
func (m *machine) terminal(words ...string) *window {
	m.t.Helper()
	fd, err := unix.Open("/dev/ptmx", unix.O_RDWR|unix.O_NOCTTY|unix.O_CLOEXEC, 0)
	if err != nil {
		m.t.Skipf("no pseudo terminal: %v", err)
	}
	unix.Close(fd)
	// The PATH has no systemd, so the command finds nothing out about units.
	env := append([]string{asCommand + "=1"}, windowEnv...)
	for name, value := range m.env {
		env = append(env, name+"="+value)
	}
	return openWindow(m.t, m.t, env, append([]string{os.Args[0]}, words...)...)
}

func (w *window) modes(t *testing.T) unix.Termios {
	t.Helper()
	var modes *unix.Termios
	raw, err := w.pty.SyscallConn()
	if err == nil {
		err = errors.Join(raw.Control(func(fd uintptr) { modes, err = unix.IoctlGetTermios(int(fd), unix.TCGETS) }), err)
	}
	if err != nil {
		t.Fatal(err)
	}
	return *modes
}

// keep holds the window's other side open, so that its modes can be read after the
// command has ended.
func (w *window) keep(t *testing.T) *os.File {
	t.Helper()
	var n int
	raw, err := w.pty.SyscallConn()
	if err == nil {
		err = errors.Join(raw.Control(func(fd uintptr) { n, err = unix.IoctlGetInt(int(fd), unix.TIOCGPTN) }), err)
	}
	if err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile("/dev/pts/"+strconv.Itoa(n), os.O_RDWR|unix.O_NOCTTY|unix.O_NONBLOCK, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	return f
}

const prompt = "which is not shown as you type or paste it:"

// A key that is typed is never on the screen, and the terminal is afterwards as it was,
// however the command ends. What was typed and not read does not get to the shell.
func TestKeyOnATerminal(t *testing.T) {
	m := made(t)
	for name, c := range map[string]struct {
		do   func(w *window)
		code int
		says string
		key  string
	}{
		"typed":     {func(w *window) { w.press(t, testKey+keyEnter) }, exitOK, "is saved", testKey},
		"two lines": {func(w *window) { w.press(t, testKey+keyEnter+otherKey) }, exitOK, "is saved", testKey},
		"Ctrl-C":    {func(w *window) { w.press(t, testKey+"\x03") }, exitFail, "you interrupted it, and nothing was changed", ""},
		"a signal": {func(w *window) {
			w.press(t, testKey)
			time.Sleep(50 * time.Millisecond) // until the terminal has it
			w.cmd.Process.Signal(syscall.SIGTERM)
		}, exitFail, "you interrupted it, and nothing was changed", ""},
		"Ctrl-D":  {func(w *window) { w.press(t, "\x04") }, exitFail, "no key was given", ""},
		"no key":  {func(w *window) { w.press(t, testKey[:10]+keyEnter) }, exitFail, "cannot be an API key", ""},
		"Ctrl-Z":  {func(w *window) { w.press(t, "\x1a"+testKey+keyEnter) }, exitFail, "cannot be an API key", ""},
		"Ctrl+\\": {func(w *window) { w.press(t, "\x1c"+testKey+keyEnter) }, exitOK, "is saved", testKey},
	} {
		t.Run(name, func(t *testing.T) {
			m.ok("key", "notes", "remove")
			w := m.terminal("key", "notes", "set")
			other := w.keep(t)
			w.waitText(t, answerLimit, prompt)
			if modes := w.modes(t); modes.Lflag&unix.ECHO != 0 {
				t.Error("the terminal shows what is typed")
			}
			c.do(w)
			if !until(t, answerLimit, func() bool { return ended(w.cmd) }) {
				t.Fatalf("the command goes on. %s", w.seen())
			}
			if modes := w.modes(t); modes.Lflag&unix.ECHO == 0 || modes.Cc[unix.VSUSP] != 0x1a {
				t.Errorf("the terminal is not as it was: %+v", modes)
			}
			w.press(t, keyEnter) // without a line end nobody gets what is left
			if got := readLine(t, other); got != "\n" {
				t.Errorf("the shell gets %q", got)
			}
			other.Close()
			<-w.ended
			if code := w.cmd.ProcessState.ExitCode(); code != c.code || !strings.Contains(w.said(), c.says) {
				t.Errorf("status %d, want %d and %q. %s", code, c.code, c.says, w.seen())
			}
			lacks(t, w.said(), testKey[:10], testKey[10:], otherKey)
			m.keyIs(c.key)
		})
	}
}

// readLine is what the next program would get from the terminal.
func readLine(t *testing.T, terminal *os.File) string {
	t.Helper()
	got := ""
	until(t, answerLimit, func() bool {
		buf := make([]byte, 100)
		if n, _ := unix.Read(int(terminal.Fd()), buf); n > 0 {
			got += string(buf[:n])
		}
		return strings.HasSuffix(got, "\n")
	})
	return got
}

// ended says that the process is there no more, or that only its parent has not asked.
func ended(c *exec.Cmd) bool {
	b, err := os.ReadFile("/proc/" + strconv.Itoa(c.Process.Pid) + "/stat")
	_, state, _ := strings.Cut(string(b), ") ")
	return err != nil || strings.HasPrefix(state, "Z")
}

// What is typed before the question was shown on the screen, so it is not the key.
func TestHideTypingDropsEarlierInput(t *testing.T) {
	m := made(t)
	w := m.terminal("version")
	other := w.keep(t)
	until(t, answerLimit, func() bool { return ended(w.cmd) })
	was := w.modes(t)
	w.press(t, "early"+keyEnter)
	until(t, answerLimit, func() bool { return strings.Contains(w.said(), "early") })
	restore, terminal, err := hideTyping(int(other.Fd()))
	if err != nil || !terminal {
		t.Fatal(terminal, err)
	}
	w.press(t, "late")
	time.Sleep(50 * time.Millisecond)
	if err := restore(); err != nil {
		t.Error(err)
	}
	if got := w.modes(t); got != was {
		t.Errorf("the modes are %+v, and were %+v", got, was)
	}
	w.press(t, "after"+keyEnter)
	if got := readLine(t, other); got != "after\n" {
		t.Errorf("the next program gets %q", got)
	}
	lacks(t, w.said(), "late")
}

func TestHideTypingWithoutATerminal(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()
	restore, terminal, err := hideTyping(int(r.Fd()))
	if err != nil || terminal || restore() != nil {
		t.Errorf("a pipe: %t, %v", terminal, err)
	}
	if _, _, err := hideTyping(-1); err == nil {
		t.Error("no input at all is taken for one")
	}
}
