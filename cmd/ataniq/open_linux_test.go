package main

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"path"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"ataniq/internal/agentegress"
	"ataniq/internal/leadholder/buildid"
	"ataniq/internal/leadsandbox/sandboxnet"
	"ataniq/internal/localagent"
)

var both = []string{"ataniq-agent-notes.service", "ataniq-egress-notes.service"}

// made is a machine with the agent "notes".
func made(t *testing.T) *machine {
	t.Helper()
	m := newMachine(t)
	m.ok("new", "notes", m.base+"/h/notes")
	return m
}

func TestOpen(t *testing.T) {
	m := made(t)
	s := m.ok("open", "notes")
	has(t, s.out, checksLine, "runs until the computer restarts, you log out, or you type: ", "ataniq stop notes", "loginctl enable-linger", "sign in")
	if got := m.startedNames(); !slices.Equal(got, []string{both[1], both[0]}) {
		t.Fatalf("started %v, want the network helper and then the agent", got)
	}
	ag := m.agent("notes")

	egress := m.started[0]
	if !slices.Equal(egress.Argv, []string{"/usr/lib/ataniq/ataniq-egress", "notes", localagent.Access{}.Digest()}) ||
		!slices.Equal(egress.Env, []string{"XDG_RUNTIME_DIR=" + m.base + "/r", "HOME=" + m.base + "/h", "XDG_STATE_HOME=", "XDG_CONFIG_HOME="}) ||
		!slices.Contains(egress.Properties, "Restart=on-failure") || !slices.Contains(egress.Properties, "KeyringMode=private") {
		t.Errorf("the network helper is %+v", egress)
	}

	argv := m.started[1].Argv
	intent := flagOf(argv, "--launch-intent")
	if !regexp.MustCompile(`^[0-9a-f]{32}$`).MatchString(intent) {
		t.Errorf("the launch intent is %q", intent)
	}
	if want := []string{
		"/usr/lib/ataniq/ataniq-holder", "--local", "notes", "--epoch", "1", "--launch-intent", intent,
		"--cols", "120", "--rows", "40",
	}; !slices.Equal(argv, want) {
		t.Errorf("the holder gets\n%q, want\n%q", argv, want)
	}
	for _, p := range []string{
		"Restart=no", "KeyringMode=private", "MemoryMax=50%", "TasksMax=1024", "StandardError=append:" + ag.State + "/holder.log",
		"ExecStopPost=/usr/bin/systemctl --user --no-block stop ataniq-egress-notes.service",
	} {
		if !slices.Contains(m.started[1].Properties, p) {
			t.Errorf("the agent's unit lacks %s", p)
		}
	}

	window := []string{"/usr/lib/ataniq/ataniq-console", "--attach", ag.Runtime, "--ticket-file", ag.Runtime + "/ticket-writer", "--agent", "notes"}
	if len(m.windows) != 1 || !slices.Equal(m.windows[0], window) {
		t.Errorf("the windows are %q, want %q", m.windows, window)
	}
}

// The shell can name other folders than the user's systemd does. The holder of
// this machine knows only its unit's environment.
func TestOpenWithTheShellsFolders(t *testing.T) {
	m := newMachine(t)
	m.env["XDG_STATE_HOME"], m.env["XDG_CONFIG_HOME"] = m.base+"/state", m.base+"/config"
	m.ok("new", "notes", m.base+"/h/notes")
	m.ok("open", "notes")
	if got := m.stateOf("notes"); got != stateOpen {
		t.Errorf("the state is %q", got)
	}
}

// The network helper follows no link in the path of its runtime folder.
func TestOpenWithALinkToTheRuntimeFolder(t *testing.T) {
	m := newMachine(t)
	if err := os.Symlink("r", m.base+"/l"); err != nil {
		t.Fatal(err)
	}
	m.env["XDG_RUNTIME_DIR"] = m.base + "/l"
	m.ok("new", "notes", m.base+"/h/notes")
	m.ok("open", "notes")
	if env := m.started[0].Env; !slices.Contains(env, "XDG_RUNTIME_DIR="+m.base+"/r") {
		t.Errorf("the network helper gets %q", env)
	}
}

func (m *machine) setAccess(name string, access localagent.Access) {
	m.t.Helper()
	s, err := localagent.Open(func(n string) string { return m.env[n] })
	if err == nil {
		_, err = s.SetAccess(name, access)
	}
	if err != nil {
		m.t.Fatal(err)
	}
}

// Another command changes the access while open waits for the lock. The helper of
// this machine refuses a digest that is not the record's, which the holder reads.
func TestOpenStartsWithTheAccessOfTheRecord(t *testing.T) {
	m := made(t)
	for _, access := range []localagent.Access{{Web: localagent.WebSearch}, {Sites: []string{"example.org"}}, {Web: localagent.WebOn}, {}} {
		m.beforeLock = func() { m.setAccess("notes", access) }
		m.started, m.asked = nil, nil
		m.ok("open", "notes")
		if !slices.Equal(m.asked, outside(access)) {
			t.Errorf("%+v: the network helper was asked for %q", access, m.asked)
		}
		if got := m.started[0].Argv[2]; got != access.Digest() {
			t.Errorf("%+v: the network helper gets %s", access, got)
		}
		m.beforeLock = nil
		m.ok("stop", "notes")
	}
}

func TestHolderArgsKeepTheWindowInBounds(t *testing.T) {
	for size, want := range map[[2]int]string{
		{0, 0}: "--cols 100 --rows 30", {1, 1}: "--cols 20 --rows 5", {9999, 9999}: "--cols 500 --rows 200",
	} {
		if got := strings.Join(holderArgs("notes", 1, "x", size[0], size[1]), " "); !strings.HasSuffix(got, want) {
			t.Errorf("%v gives %q", size, got)
		}
	}
}

func TestOpenAgain(t *testing.T) {
	m := made(t)
	m.lingers = true
	if s := m.ok("open", "notes"); strings.Contains(s.out, "log out") {
		t.Error("the agent ends at a logout, although the user's units go on")
	}
	s := m.ok("open", "notes")
	has(t, s.out, "already open in another window", "cannot type")
	if strings.Contains(s.out, "Starting") || !slices.Contains(m.windows[1], "--viewer") {
		t.Errorf("the second window is %q:\n%s", m.windows[1], s.out)
	}
	m.refused([]string{"open", "notes"}, "open in two windows", "close one of them")
	m.closeWindows()
	m.ok("open", "notes")
	if len(m.started) != 2 || slices.Contains(m.windows[2], "--viewer") {
		t.Errorf("started %v, windows %q", m.startedNames(), m.windows)
	}
}

func TestTwoOpensAtOnce(t *testing.T) {
	m := made(t)
	var wg sync.WaitGroup
	for range 2 {
		wg.Go(func() {
			if s := m.runCtx(context.Background(), "open", "notes"); s.code != exitOK {
				t.Errorf("status %d: %s", s.code, s.errout)
			}
		})
	}
	wg.Wait()
	if got := m.startedNames(); len(got) != 2 {
		t.Errorf("started %v, want one start", got)
	}
	viewers := 0
	for _, w := range m.windows {
		if slices.Contains(w, "--viewer") {
			viewers++
		}
	}
	if len(m.windows) != 2 || viewers != 1 {
		t.Errorf("the windows are %q, want one that writes and one that looks on", m.windows)
	}
}

func TestOpenOfNoAgent(t *testing.T) {
	m := newMachine(t)
	m.refused([]string{"open", "notes"}, `no agent "notes"`, "ataniq list", "ataniq new notes")
}

func TestOpenRefusesBeforeAStart(t *testing.T) {
	m := made(t)
	m.noTerminal = true
	m.refused([]string{"open", "notes"}, "terminal window")
	m.noTerminal, m.noProgram = false, consoleProgram
	m.refused([]string{"open", "notes"}, "ataniq-console", "install the package of Ataniq again")
	m.noProgram, m.systemdErr = "", errors.New("no bus")
	m.refused([]string{"open", "notes"}, "systemd of your login", "not through su or sudo")
	m.systemdErr = nil
	m.holderBuild.Revision = strings.Repeat("3", 40)
	m.refused([]string{"open", "notes"}, "do not belong together", "install the package of Ataniq again")
	m.holderBuild = testBuild
	if err := os.Mkdir(m.base+"/h/notes/.git", 0o700); err != nil {
		t.Fatal(err)
	}
	m.refused([]string{"open", "notes"}, ".git was not there", "make a new agent")
	if got := m.startedNames(); len(got) != 0 {
		t.Errorf("started %v", got)
	}
}

// Every start that fails leaves nothing running, and says why and what to do in
// one line.
func TestFailedStart(t *testing.T) {
	const short = 30 * time.Millisecond
	for name, tc := range map[string]struct {
		fault func(*machine)
		words []string
		epoch uint64 // of the next start
	}{
		"helper not started": {func(m *machine) { m.startErr[both[1]] = errors.New("systemd-run says: no") },
			[]string{"network helper cannot be started", "systemd-run says: no"}, 1},
		"helper not ready": {func(m *machine) { m.noSocket, m.lim.egress = true, short },
			[]string{"network helper did not get ready", "journalctl --user -n 5 -u ataniq-egress-notes.service"}, 1},
		"agent not started": {func(m *machine) { m.startErr[both[0]] = errors.New("systemd-run says: no") },
			[]string{"systemd cannot run it", "systemd-run says: no"}, 1},
		"holder ends": {func(m *machine) {
			m.holder = holderEnds
			m.holderLog = "ataniq-holder: first\nataniq-holder: refused: check 3 failed: \x1b[31mno " +
				m.base + "/h/.local/state/ataniq/local/leads/notes-lead/config/x/.credentials.json and /home/lead/x\n"
		}, []string{"it ended before it answered: refused: check 3 failed: ?[31mno (the agent's own folder) and (the agent's own folder)"}, 2},
		"holder silent":  {func(m *machine) { m.holder, m.lim.start = holderSilent, short }, []string{"did not answer in time"}, 2},
		"holder refuses": {func(m *machine) { m.holder = holderRefuses }, []string{"sandbox was refused: inside-failed"}, 2},
	} {
		t.Run(name, func(t *testing.T) {
			m := made(t)
			good := m.lim
			tc.fault(m)
			s := m.refused([]string{"open", "notes"}, append(tc.words, `"notes" did not start, because`,
				"nothing of it is left running", "ataniq open notes")...)
			if strings.Count(s.errout, "\n") != 1 {
				t.Errorf("the refusal is not one line:\n%s", s.errout)
			}
			if got := m.running(); len(got) != 0 {
				t.Errorf("%v still run", got)
			}
			if len(m.windows) != 0 {
				t.Error("a window was opened")
			}
			m.lim, m.holder, m.holderLog, m.noSocket, m.startErr = good, holderAnswers, "", false, nil
			m.ok("open", "notes")
			if got := m.units[both[0]].epoch; got != tc.epoch {
				t.Errorf("the next start has the epoch %d, want %d", got, tc.epoch)
			}
			if b, err := os.ReadFile(path.Join(m.agent("notes").State, logFile)); err != nil || len(b) != 0 {
				t.Errorf("the next start has the last words of this one: %q, %v", b, err)
			}
		})
	}
}

// A network helper that does not keep to the access is found before the holder starts.
func TestHelperThatIsNotRight(t *testing.T) {
	const (
		loose  = "its network helper does not keep to the agent's access: it did not refuse "
		silent = "its network helper does not show that it keeps to the agent's access: it gave no answer when it was asked for 10.0.0.1:443"
	)
	// but refuses all but one place.
	but := func(open, answer string) func(net.Conn, string) {
		return func(c net.Conn, place string) {
			if place == open {
				io.WriteString(c, answer)
				return
			}
			io.WriteString(c, helperAnswer(t, 403))
		}
	}
	all := func(answer string) func(net.Conn, string) {
		return func(c net.Conn, _ string) { io.WriteString(c, answer) }
	}
	sites := []string{"ataniq-must-refuse-1.example.com", "example.org"}
	ok := helperAnswer(t, 200)
	for name, tc := range map[string]struct {
		access localagent.Access
		helper func(net.Conn, string)
		words  string
	}{
		"open":               {localagent.Access{}, all(ok), loose + "10.0.0.1:443"},
		"every public name":  {localagent.Access{}, but("ataniq-must-refuse-1.example.com:443", ok), loose + "ataniq-must-refuse-1.example.com:443"},
		"... with a search":  {localagent.Access{Web: localagent.WebSearch}, but("ataniq-must-refuse-1.example.com:443", ok), loose + "ataniq-must-refuse-1"},
		"... with websites":  {localagent.Access{Sites: sites}, but("ataniq-must-refuse-2.example.com:443", ok), loose + "ataniq-must-refuse-2"},
		"... that is gone":   {localagent.Access{}, but("ataniq-must-refuse-1.example.com:443", helperAnswer(t, 502)), loose + "ataniq-must-refuse-1"},
		"this computer":      {localagent.Access{Web: localagent.WebOn}, but("localhost:443", ok), loose + "localhost:443"},
		"the local network":  {localagent.Access{Web: localagent.WebOn}, but("10.0.0.1:443", ok), loose + "10.0.0.1:443"},
		"no signature":       {localagent.Access{}, all("HTTP/1.1 403 X\r\n\r\n"), loose},
		"another signature":  {localagent.Access{}, all("HTTP/1.1 403 X\r\nAtaniq-Egress: other\r\n\r\n"), loose},
		"an end":             {localagent.Access{}, all(""), silent},
		"half an answer":     {localagent.Access{}, all(ok[:20]), silent},
		"a very long answer": {localagent.Access{}, all("HTTP/1.1 403 " + strings.Repeat("x", 9000)), silent},
		"silence":            {localagent.Access{}, func(c net.Conn, _ string) { io.Copy(io.Discard, c) }, silent},
	} {
		t.Run(name, func(t *testing.T) {
			m := made(t)
			m.setAccess("notes", tc.access)
			m.helper = tc.helper
			if name == "silence" {
				m.lim.refuse = 50 * time.Millisecond
			}
			s := m.refused([]string{"open", "notes"}, tc.words, `"notes" did not start, because`,
				"journalctl --user -n 5 -u ataniq-egress-notes.service", "nothing of it is left running")
			if strings.Count(s.errout, "\n") != 1 {
				t.Errorf("the refusal is not one line:\n%s", s.errout)
			}
			if got := m.startedNames(); !slices.Equal(got, both[1:]) {
				t.Errorf("started %v, want the network helper alone", got)
			}
			if got := m.running(); len(got) != 0 {
				t.Errorf("%v still run", got)
			}
			m.helper = nil
			m.ok("open", "notes")
			if got := m.units[both[0]].epoch; got != 1 {
				t.Errorf("the next start has the epoch %d, want 1", got)
			}
		})
	}
}

func TestHelperInterrupted(t *testing.T) {
	m := made(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m.helper = func(c net.Conn, _ string) {
		cancel()
		io.Copy(io.Discard, c)
	}
	m.isRefusal(m.runCtx(ctx, "open", "notes"), "you interrupted it", "nothing of it is left running")
	if got := m.startedNames(); !slices.Equal(got, both[1:]) {
		t.Errorf("started %v, want the network helper alone", got)
	}
}

// The real proxy gives the right answers at every level, and dials for none: its log
// has a refusal for each place that it was asked for.
func TestRealHelperPasses(t *testing.T) {
	policy, err := sandboxnet.LookupPolicy(sandboxnet.PolicyProviderSocket)
	if err != nil {
		t.Fatal(err)
	}
	sites := []string{"ataniq-must-refuse-1.example.com", "ataniq-must-refuse-2.example.com", "example.org"}
	for _, tc := range []struct {
		access localagent.Access
		asked  []string
	}{
		{localagent.Access{}, []string{"ataniq-must-refuse-1.example.com"}},
		{localagent.Access{Web: localagent.WebSearch}, []string{"ataniq-must-refuse-1.example.com"}},
		{localagent.Access{Sites: sites}, []string{"ataniq-must-refuse-3.example.com"}},
		{localagent.Access{Web: localagent.WebOn}, nil},
		{localagent.Access{Web: localagent.WebOn, Sites: sites}, nil},
	} {
		dir, err := os.MkdirTemp("", "at") // which has the mode 0700
		if err != nil {
			t.Fatal(err)
		}
		defer os.RemoveAll(dir)
		var lines []string
		helper, err := agentegress.Listen(agentegress.Config{
			Folder: dir, Hosts: append(policy.TunnelHosts(), tc.access.Sites...), AnyName: tc.access.Web == localagent.WebOn,
			Signature: policy.EgressSignature(), Log: func(line string) { lines = append(lines, line) },
		})
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		served := make(chan error)
		go func() { served <- helper.Serve(ctx) }()
		ag := localagent.Agent{Name: "notes", Access: tc.access, Egress: dir}
		ag.Profile.Network = sandboxnet.PolicyProviderSocket
		if err := newMachine(t).app(nil, nil).askHelper(context.Background(), ag); err != nil {
			t.Errorf("%+v: %v", tc.access, err)
		}
		cancel()
		if err := <-served; err != nil {
			t.Error(err)
		}
		var names []string
		for _, line := range lines {
			if !strings.HasPrefix(line, "refused reason=") {
				t.Errorf("%+v: the helper did more than to refuse: %s", tc.access, line)
			}
			if _, name, _ := strings.Cut(line, " host="); strings.HasSuffix(name, ".example.com") {
				names = append(names, name)
			}
		}
		if len(lines) != 2+len(tc.asked) || !slices.Equal(names, tc.asked) {
			t.Errorf("%+v: the log is %q", tc.access, lines)
		}
	}
}

func TestFailedStartThatCannotBeStopped(t *testing.T) {
	m := made(t)
	m.holder, m.stopErr = holderRefuses, errors.New("no answer")
	s := m.refused([]string{"open", "notes"}, "may still be running", "ataniq stop notes")
	if strings.Contains(s.errout, "nothing of it") {
		t.Errorf("it claims that nothing runs:\n%s", s.errout)
	}
}

func TestInterruptedStart(t *testing.T) {
	m := made(t)
	m.holder = holderSilent
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		for !slices.Contains(m.running(), both[0]) && ctx.Err() == nil {
			time.Sleep(time.Millisecond)
		}
		cancel()
	}()
	m.isRefusal(m.runCtx(ctx, "open", "notes"), "you interrupted it", "nothing of it is left running")
	if got := m.running(); len(got) != 0 {
		t.Errorf("%v still run", got)
	}
}

func TestOpenAfterACrash(t *testing.T) {
	m := made(t)
	m.ok("open", "notes")
	m.crash()
	// The network helper can outlive the agent.
	m.units[both[1]] = &process{m: m, u: unit{Name: both[1]}}
	s := m.ok("open", "notes")
	if got := m.units[both[0]].epoch; got != 2 {
		t.Errorf("the epoch is %d, want 2", got)
	}
	if strings.Contains(s.out, "sign in") {
		t.Error("the second start speaks of a first sign-in")
	}
}

// An open that was killed can leave a holder that does not answer yet.
func TestOpenOfASilentAgent(t *testing.T) {
	m := made(t)
	m.lim.answer = 30 * time.Millisecond
	m.units[both[0]] = &process{m: m, u: unit{Name: both[0]}}
	m.refused([]string{"open", "notes"}, "did not answer in time", "ataniq stop notes")
	if len(m.started) != 0 {
		t.Errorf("started %v", m.startedNames())
	}
}

func TestOpenAfterAnUpdate(t *testing.T) {
	m := made(t)
	m.ok("open", "notes")
	m.closeWindows()
	state := `{"epoch":1,"build":{"module":"ataniq","version":"v0.0.0","revision":"` + strings.Repeat("1", 40) + `"}}`
	if err := os.WriteFile(path.Join(m.agent("notes").HolderState, buildid.RecordFileName), []byte(state), 0o600); err != nil {
		t.Fatal(err)
	}
	m.refused([]string{"open", "notes"}, "another version of Ataniq", "ataniq stop notes")
}

func TestWindowThatCannotOpen(t *testing.T) {
	m := made(t)
	m.handoverErr = errors.New("exec format error")
	m.refused([]string{"open", "notes"}, "window cannot be opened", "exec format error")
	if _, err := os.Lstat(m.agent("notes").Runtime + "/ticket-writer"); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the ticket is still there: %v", err)
	}
	if got := m.running(); !slices.Equal(got, both) {
		t.Errorf("%v run, want the agent to go on", got)
	}
}

func TestStop(t *testing.T) {
	m := made(t)
	has(t, m.ok("stop", "notes").out, `"notes" is not running`)
	m.ok("open", "notes")
	has(t, m.ok("stop", "notes").out, `"notes" is stopped`, m.base+"/h/notes", "like a download", "ataniq open notes")
	if got := m.running(); len(got) != 0 {
		t.Errorf("%v still run", got)
	}

	m.deafToStop, m.lim.stop = true, 20*time.Millisecond
	m.ok("open", "notes")
	has(t, m.ok("stop", "notes").out, `"notes" is stopped`)
	if got := m.running(); len(got) != 0 {
		t.Errorf("%v still run", got)
	}

	m.ok("open", "notes")
	m.stopErr = errors.New("no answer")
	m.refused([]string{"stop", "notes"}, "cannot be stopped", "log out")
}

func TestStopOfNoAgent(t *testing.T) {
	m := newMachine(t)
	m.refused([]string{"stop", "other"}, `no agent "other"`)
	m.refused([]string{"stop", "../x"}, "cannot be the name")
}

// A damaged agent must not become one that nobody can stop.
func TestStopOfADamagedAgent(t *testing.T) {
	m := made(t)
	m.ok("open", "notes")
	if err := os.WriteFile(m.agent("notes").State+"/settings.json", []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	m.refused([]string{"open", "notes"}, "not what Ataniq wrote")
	has(t, m.ok("list").out, stateDamaged, "still running", "ataniq stop notes")
	has(t, m.ok("stop", "notes").out, `"notes" is stopped`)
	if got := m.running(); len(got) != 0 {
		t.Errorf("%v still run", got)
	}
}

func TestStopWaitsForAnOpen(t *testing.T) {
	m := made(t)
	m.lim.lock = 20 * time.Millisecond
	a := m.app(nil, nil)
	lock, err := a.lock(context.Background(), m.agent("notes"))
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	m.refused([]string{"stop", "notes"}, "Waiting for it", "try again when it is done")
	has(t, m.ok("list").out, stateBusy)
}
