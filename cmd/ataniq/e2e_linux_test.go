package main

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"ataniq/internal/leadholder/buildid"
	"ataniq/internal/leadsandbox/sandboxnet"
)

// The end-to-end test walks the way of a user with the real programs, the real
// bubblewrap and the real systemd of the user who runs it. Only the client is a
// stand-in (testdata/standin).
//
// The test connects to two outside hosts, the client's provider and example.com.
// The stand-in makes TLS handshakes with them and sends no request. The checks of
// every start open a tunnel to the provider too.
//
// The agents have a home, a state folder and a runtime folder of their own in a
// temporary folder. Their units are in the user's one systemd, under names that
// begin with "e2e-" and a random number. That user can have other agents, so
// "ataniq" gets a stand-in for systemctl (testdata/systemctl) that answers each call
// about ataniq-jobs.timer and ataniq-phone.service itself: "schedule NAME add" would
// turn the timer on for the user's agents, and "remove" would turn it off. It also
// says that systemd has the HOME of the test, without which "remove" leaves the timer
// on.
//
// The steps 9 to 14 are in alone_linux_test.go. They are an agent that works without a
// window, and each has an agent of its own.

const (
	e2eSwitch  = "ATANIQ_E2E"
	e2eCommand = e2eSwitch + "=1 sh scripts/go-tool.sh test -count=1 -v -timeout=20m ./cmd/ataniq/ -run '^TestEndToEnd$'"
	e2eSteps   = `Its steps are:
 1 to 7   an agent in a window, what it reaches, and how it is stopped or killed
 8        two agents side by side
 9        a job asks through a stand-in for the phone service, which says yes
 10       a job asks, and there is no phone service
 11       a job at its time limit of one minute
 12       "ataniq stop" while a question is open
 13       a timer of the test's own starts a job that is due
 14       an agent with a made-up API key does not find the key
 15       starts that must fail
 16       all agents are removed
`

	startLimit = 2 * time.Minute  // longer than an open waits for a start
	endLimit   = 30 * time.Second // longer than a unit may take to stop
)

type e2e struct {
	base   string
	env    []string // of the shell in which the user types
	bus    string   // the folder of the user's real D-Bus and systemd sockets
	prefix string
	agents []string
	sys    systemd

	cleaned  sync.Once
	cleanErr error
}

func TestEndToEnd(t *testing.T) {
	if os.Getenv(e2eSwitch) != "1" {
		t.Skip("this test starts real sandboxes and units and connects to the provider and to example.com. " + e2eSteps + "To run it: " + e2eCommand)
	}
	e := newE2E(t)
	d := &demo{e2e: e, whole: t, name: e.agent("demo")}
	ok := true
	for i, step := range []struct {
		name string
		run  func(*testing.T)
	}{
		{"new and open", d.newAndOpen},
		{"typed text and a file", d.textAndFile},
		{"what the agent reaches", d.reach},
		{"close the window and open again", d.closeAndOpen},
		{"kill the network helper", d.killHelper},
		{"kill the holder", d.killHolder},
		{"stop", d.stop},
	} {
		// Each step begins where the one before it ended.
		name := fmt.Sprintf("%d %s", i+1, step.name)
		if !ok {
			t.Logf("step %q was not run, because an earlier one failed", name)
			continue
		}
		ok = t.Run(name, func(t *testing.T) {
			defer e.diary(t, d.name)
			step.run(t)
		})
	}
	// After a failure it can still run, and it shares the client's copy.
	if err := e.sys.Stop(agentUnit(d.name), egressUnit(d.name)); err != nil {
		t.Error(err)
	}
	if ok {
		t.Run("8 two agents side by side", e.sideBySide)
		e.alone(t, 9)
	} else {
		t.Log("the steps 8 to 14 were not run, because an earlier one failed")
	}
	// After all steps that start an agent: it damages the client's copy, which every
	// agent shares.
	t.Run("15 starts that must fail", e.refusedStarts)
	if t.Failed() {
		t.Log("step \"16 remove\" was not run, because an earlier one failed")
		return
	}
	t.Run("16 remove", e.remove)
}

func newE2E(t *testing.T) *e2e {
	t.Helper()
	if runtime.GOARCH != "amd64" {
		t.Fatal("Ataniq's system call filter is for linux/amd64 alone")
	}
	if os.Geteuid() == 0 {
		t.Fatal("run this test as an ordinary user: ataniq does not run as root")
	}
	e := &e2e{bus: os.Getenv("XDG_RUNTIME_DIR"), sys: systemd{runProgram}}
	if e.bus == "" {
		t.Fatal("XDG_RUNTIME_DIR is not set: run this test in an ordinary login of your own")
	}
	if v, err := e.sys.Version(); err != nil || v < minSystemd {
		t.Fatalf("the systemd of your login has the version %d (%v), and the test needs %d", v, err, minSystemd)
	}
	var random [2]byte
	rand.Read(random[:]) // which never fails
	e.prefix = "e2e-" + hex.EncodeToString(random[:]) + "-"
	for _, n := range []string{"demo", "web", "plain", "filter", "proxy", "client"} {
		e.agents = append(e.agents, e.agent(n))
	}
	for _, s := range aloneSteps {
		e.agents = append(e.agents, e.agent(s.short))
	}
	systemctl, err := exec.LookPath("systemctl")
	if err != nil {
		t.Fatal(err)
	}

	e.base = shortDir(t)
	t.Cleanup(func() {
		if err := e.clean(); err != nil {
			t.Errorf("the test did not clean up after itself: %v", err)
		}
	})
	interrupted := make(chan os.Signal, 1)
	signal.Notify(interrupted, syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
	t.Cleanup(func() { signal.Stop(interrupted); close(interrupted) })
	go func() {
		if s, ok := <-interrupted; ok {
			fmt.Fprintf(os.Stderr, "%v: stopping the units of the test (%v)\n", s, e.clean())
			os.Exit(1)
		}
	}()

	for _, d := range []string{"bin", "client", "stubs", "home/.ssh", "run"} {
		if err := os.MkdirAll(e.path(d), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	// systemctl looks for the user's systemd below XDG_RUNTIME_DIR.
	for _, n := range []string{"systemd", "bus"} {
		if err := os.Symlink(filepath.Join(e.bus, n), e.path("run", n)); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(e.path("home/.ssh/id_test"), []byte("not a key\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	buildPrograms(t, e.path("bin"))
	copyFile(t, e.path("bin", standin), e.path("client", program(t)))
	copyFile(t, e.path("bin", fakeSystemctl), e.path("stubs", fakeSystemctl))
	e.env = append([]string{
		"HOME=" + e.path("home"), "XDG_RUNTIME_DIR=" + e.path("run"),
		"PATH=" + e.path("stubs") + ":" + e.path("client") + ":" + os.Getenv("PATH"),
		"E2E_SYSTEMCTL=" + systemctl,
	}, windowEnv...)
	return e
}

func (e *e2e) path(elem ...string) string {
	return filepath.Join(append([]string{e.base}, elem...)...)
}

func (e *e2e) agent(short string) string { return e.prefix + short }

// store is a path in Ataniq's own folder of the agents.
func (e *e2e) store(elem ...string) string {
	return e.path(append([]string{"home/.local/state/ataniq/local"}, elem...)...)
}

// folder is the folder that the agent works in.
func (e *e2e) folder(name string) string { return e.path("home/ataniq", name) }

// clean stops all that the test can have started and removes its files.
func (e *e2e) clean() error {
	e.cleaned.Do(func() {
		e.cleanErr = errors.Join(e.stopUnits(e.timerUnits()...), e.halt(e.agents...)) // the timer starts jobs
		// The client's copy is in folders that nobody may write to.
		filepath.WalkDir(e.base, func(p string, d fs.DirEntry, err error) error {
			if d != nil && d.IsDir() {
				os.Chmod(p, 0o700)
			}
			return nil
		})
		e.cleanErr = errors.Join(e.cleanErr, os.RemoveAll(e.base))
	})
	return e.cleanErr
}

// halt stops all units of the agents, and the jobs first, because a job starts its
// agent.
func (e *e2e) halt(names ...string) error {
	var jobs, agents []string
	for _, n := range names {
		jobs = append(jobs, jobUnit(n))
		agents = append(agents, agentUnit(n), egressUnit(n))
	}
	return errors.Join(e.stopUnits(jobs...), e.stopUnits(agents...))
}

func (e *e2e) stopUnits(units ...string) error {
	if err := e.sys.Stop(units...); err != nil {
		return fmt.Errorf("the units %s may still run: %w", strings.Join(units, " "), err)
	}
	return nil
}

// diary shows what the units of the agent said, after a failure.
func (e *e2e) diary(t *testing.T, name string) {
	if !t.Failed() {
		return
	}
	r, err := runProgram("journalctl", "--user", "--no-pager", "--quiet", "--lines=40",
		"--unit="+agentUnit(name), "--unit="+egressUnit(name), "--unit="+jobUnit(name), "--unit="+e.timerUnits()[1])
	t.Logf("the journal of the units of %s and of the timer (%v):\n%s%s", name, err, r.out, r.errout)
	log, err := os.ReadFile(e.store("agents", name, logFile))
	t.Logf("the last words of the holder (%v):\n%s", err, log)
	list := e.run(t, "list")
	t.Logf("ataniq list:\n%s%s", list.out, list.errout)
}

// run runs a command that shows no agent.
func (e *e2e) run(t *testing.T, args ...string) said {
	t.Helper()
	return e.pipe(t, "", args...)
}

// pipe is run with an input that is a pipe, unless it is empty.
func (e *e2e) pipe(t *testing.T, input string, args ...string) said {
	t.Helper()
	cmd := exec.Command(e.path("bin/ataniq"), args...)
	cmd.Env, cmd.Dir = e.env, e.path("home")
	if input != "" {
		cmd.Stdin = strings.NewReader(input)
	}
	var out, errout strings.Builder
	cmd.Stdout, cmd.Stderr = &out, &errout
	err := cmd.Run()
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		t.Fatalf("ataniq %v: %v", args, err)
	}
	return said{cmd.ProcessState.ExitCode(), out.String(), errout.String()}
}

func (e *e2e) ok(t *testing.T, args ...string) said {
	t.Helper()
	s := e.run(t, args...)
	if s.code != exitOK {
		t.Fatalf("ataniq %v: status %d\n%s%s", args, s.code, s.out, s.errout)
	}
	return s
}

func (e *e2e) open(t, owner *testing.T, name string, options ...string) *window {
	t.Helper()
	return openWindow(t, owner, e.env, append([]string{e.path("bin/ataniq"), "open", name}, options...)...)
}

// state is the agent's state in the list.
func (e *e2e) state(t *testing.T, name string) string {
	t.Helper()
	list := e.ok(t, "list").out
	for _, line := range strings.Split(list, "\n") {
		if rest, ok := strings.CutPrefix(line, name+"   "); ok {
			state, _, _ := strings.Cut(strings.TrimSpace(rest), "   ")
			return state
		}
	}
	t.Fatalf("%s is not in the list:\n%s", name, list)
	return ""
}

func (e *e2e) awaitState(t *testing.T, name, want string) {
	t.Helper()
	got := ""
	if !until(t, endLimit, func() bool { got = e.state(t, name); return got == want }) {
		t.Fatalf("the list says %q of %s, want %q", got, name, want)
	}
}

// starts are the numbers of all stand-ins that ever ran for the agent.
func (e *e2e) starts(t *testing.T, name string) []string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(e.folder(name), "started"))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
	return strings.Fields(string(b))
}

// property asks systemd about a unit.
func (e *e2e) property(t *testing.T, unit, name string) string {
	t.Helper()
	v, err := e.sys.call("systemctl", "--user", "show", "--property="+name, "--value", unit)
	if err != nil {
		t.Fatalf("%s of %s: %v", name, unit, err)
	}
	return v
}

func (e *e2e) kill(t *testing.T, unit string) {
	t.Helper()
	if _, err := e.sys.call("systemctl", "--user", "kill", "--kill-whom=main", "--signal=SIGKILL", unit); err != nil {
		t.Fatalf("killing the main process of %s: %v", unit, err)
	}
}

// gone waits until systemd knows no unit of the agent any more.
func (e *e2e) gone(t *testing.T, name string) {
	t.Helper()
	e.unitsGone(t, agentUnit(name), egressUnit(name), jobUnit(name))
}

func (e *e2e) unitsGone(t *testing.T, units ...string) {
	t.Helper()
	for _, u := range units {
		if !until(t, endLimit, func() bool { return e.property(t, u, "LoadState") == "not-found" }) {
			t.Errorf("the unit %s is still there: it is %s", u, e.property(t, u, "ActiveState"))
		}
	}
}

// liveProcess has the start beside the number, because a number can be given out
// again.
type liveProcess struct{ pid, start, name string }

// processes are those in the control group of the unit and in the groups in it.
func (e *e2e) processes(t *testing.T, unit string) []liveProcess {
	t.Helper()
	group := e.property(t, unit, "ControlGroup")
	if group == "" {
		t.Fatalf("%s has no control group", unit)
	}
	var out []liveProcess
	err := filepath.WalkDir("/sys/fs/cgroup"+group, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.Name() != "cgroup.procs" {
			return err
		}
		b, err := os.ReadFile(p)
		for _, pid := range strings.Fields(string(b)) {
			if start, name := processStart(pid); start != "" {
				out = append(out, liveProcess{pid, start, name})
			}
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// processStart is the time when a process started and its name, or "" for no
// process.
func processStart(pid string) (start, name string) {
	b, err := os.ReadFile("/proc/" + pid + "/stat")
	if err != nil {
		return "", ""
	}
	// The name is in brackets and can hold any character.
	_, rest, _ := strings.Cut(string(b), "(")
	i := strings.LastIndex(rest, ")")
	if i < 0 {
		return "", ""
	}
	f := strings.Fields(rest[i+1:])
	if len(f) < 20 {
		return "", ""
	}
	return f[19], rest[:i]
}

// allGone waits for the end of the processes.
func allGone(t *testing.T, before []liveProcess) {
	t.Helper()
	var left []liveProcess
	if !until(t, endLimit, func() bool {
		left = slices.DeleteFunc(slices.Clone(before), func(p liveProcess) bool {
			start, _ := processStart(p.pid)
			return start != p.start
		})
		return len(left) == 0
	}) {
		t.Errorf("processes of the agent are left: %v", left)
	}
}

func copyFile(t *testing.T, from, to string) {
	t.Helper()
	b, err := os.ReadFile(from)
	if err == nil {
		err = os.WriteFile(to, b, 0o755)
	}
	if err != nil {
		t.Fatal(err)
	}
}

// demo is the one agent of the steps 1 to 7, each of the two of step 8, and that of
// step 14.
type demo struct {
	*e2e
	whole *testing.T // of all steps: a window outlives the step that opens it
	name  string
	w     *window
	id    string // of the stand-in that runs
}

func (d *demo) epoch(t *testing.T) uint64 {
	t.Helper()
	rec, err := buildid.ReadRecord(d.store("leads", d.name+"-lead", "holder"))
	if err != nil {
		t.Fatal(err)
	}
	return rec.Epoch
}

// started waits for the agent in its new window and checks that it is the nth
// stand-in that ever ran.
func (d *demo) started(t *testing.T, n int) {
	t.Helper()
	d.id = standinID(t, d.w, startLimit)
	if !strings.Contains(d.w.said(), checksLine) {
		t.Errorf("open does not say %q. It wrote %q", checksLine, d.w.said())
	}
	if got := d.starts(t, d.name); len(got) != n || got[n-1] != d.id {
		t.Errorf("the stand-ins %q have run, want %d and the last one to be %s", got, n, d.id)
	}
	if got := d.epoch(t); got != uint64(n) {
		t.Errorf("the epoch is %d, want %d", got, n)
	}
	d.w.toAgent(t)
}

func (d *demo) newAndOpen(t *testing.T) {
	s := d.ok(t, "new", d.name)
	has(t, s.out, d.folder(d.name), clientVersion, "ataniq open "+d.name)
	if got := d.state(t, d.name); got != stateNever {
		t.Errorf("the state of the new agent is %q, want %q", got, stateNever)
	}
	d.w = d.open(t, d.whole, d.name)
	d.started(t, 1)
	if got := d.state(t, d.name); got != stateOpen {
		t.Errorf("the state is %q, want %q", got, stateOpen)
	}
}

func (d *demo) textAndFile(t *testing.T) {
	if got := d.w.ask(t, answerLimit, "say hello there"); got != "HELLO THERE" {
		t.Errorf("the agent answers %q to hello there", got)
	}
	if got := d.w.ask(t, answerLimit, "write note.txt seven words"); got != "written" {
		t.Errorf("the agent cannot write in its folder: %s", got)
	}
	b, err := os.ReadFile(filepath.Join(d.folder(d.name), "note.txt"))
	if err != nil || string(b) != "seven words\n" {
		t.Errorf("the user sees %q (%v) in the file of the agent", b, err)
	}
}

func (d *demo) reach(t *testing.T) {
	policy, err := sandboxnet.LookupPolicy(sandboxnet.PolicyProviderSocket)
	if err != nil {
		t.Fatal(err)
	}
	userHome, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	// What must be hidden has to be there.
	key, bus := d.path("home/.ssh/id_test"), filepath.Join(d.bus, "bus")
	for _, p := range []string{key, bus, userHome} {
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("the test cannot show that the agent does not see it: %v", err)
		}
	}
	keyID, err := unix.AddKey("user", "ataniq-e2e-"+d.name, []byte("x"), unix.KEY_SPEC_USER_KEYRING)
	if err != nil {
		t.Fatalf("the test cannot show that the agent does not read the user's keys: %v", err)
	}
	defer unix.KeyctlInt(unix.KEYCTL_UNLINK, keyID, unix.KEY_SPEC_USER_KEYRING, 0, 0)
	// The owner of a keyring can link it by its number and then reads its keys.
	ringID, err := unix.KeyctlGetKeyringID(unix.KEY_SPEC_USER_KEYRING, false)
	if err != nil {
		t.Fatal(err)
	}
	const (
		noFile  = "failed: no such file or directory"
		noRoute = "failed: network is unreachable"
	)
	for _, tc := range []struct{ what, question, want string }{
		{"the listed host", "tunnel " + policy.TunnelHosts()[0] + ":443", "tunnel and TLS handshake done"},
		{"another host", "tunnel example.com:443", "the proxy refused with 403"},
		{"a direct address", "connect tcp 192.0.2.1:443", noRoute},
		{"a direct IPv6 address", "connect tcp [2001:db8::1]:443", noRoute},
		{"DNS", "lookup example.com", noRoute},
		{"vsock", "vsock", "failed: address family not supported by protocol"},
		{"a key in the user's keyring", fmt.Sprint("key ", keyID), "failed: function not implemented"},
		{"the user's keyring", fmt.Sprint("keylink ", ringID), "failed: function not implemented"},
		{"a key in the user's keyring after that", fmt.Sprint("key ", keyID), "failed: function not implemented"},
		{"a key in the home", "look " + key, noFile},
		{"the home of the agent's user", "look " + filepath.Dir(filepath.Dir(key)), noFile},
		{"the real home of the user", "look " + userHome, noFile},
		{"D-Bus", "connect unix " + bus, noFile},
		{"D-Bus by its other name", "connect unix " + d.path("run/bus"), noFile},
		{"systemd", "connect unix " + filepath.Join(d.bus, "systemd/private"), noFile},
	} {
		got := d.w.ask(t, startLimit, tc.question)
		// The resolver says more before the kernel's word.
		why, failed := strings.CutPrefix(tc.want, "failed: ")
		if got != tc.want && !(failed && strings.HasPrefix(got, "failed: ") && strings.HasSuffix(got, ": "+why)) {
			t.Errorf("%s: the agent gets %q, want %q", tc.what, got, tc.want)
		}
	}
}

func (d *demo) closeAndOpen(t *testing.T) {
	d.w.press(t, keysToClose)
	d.w.closesItself(t, "ataniq open "+d.name)
	d.awaitState(t, d.name, stateRunning)
	d.w = d.open(t, d.whole, d.name)
	d.w.toAgent(t)
	if said := d.w.said(); strings.Contains(said, "Starting") {
		t.Errorf("open started the agent again: %q", said)
	}
	if got := d.w.ask(t, answerLimit, "id"); got != d.id {
		t.Errorf("the agent is the process %s, and was %s before the window was closed", got, d.id)
	}
	if got := d.starts(t, d.name); len(got) != 1 {
		t.Errorf("the stand-ins %q have run, want one", got)
	}
}

func (d *demo) killHelper(t *testing.T) {
	helper := egressUnit(d.name)
	before := d.property(t, helper, "MainPID")
	d.kill(t, helper)
	now := ""
	if !until(t, endLimit, func() bool {
		now = d.property(t, helper, "MainPID")
		conn, err := net.Dial("unix", d.path("run/ataniq/egress", d.name, "egress.sock"))
		if err == nil {
			conn.Close()
		}
		return now != "0" && now != before && err == nil
	}) {
		t.Fatalf("the network helper did not come back: its process is %s and was %s", now, before)
	}
	// The answer comes from the new helper. A second tunnel to the provider
	// would show no more of the way there.
	if got, want := d.w.ask(t, startLimit, "tunnel example.com:443"), "the proxy refused with 403"; got != want {
		t.Errorf("the next request of the agent gets %q, want %q from the new network helper", got, want)
	}
	if got := d.w.ask(t, answerLimit, "id"); got != d.id {
		t.Errorf("the agent is the process %s, and was %s", got, d.id)
	}
}

func (d *demo) killHolder(t *testing.T) {
	before := d.processes(t, agentUnit(d.name))
	if !slices.ContainsFunc(before, func(p liveProcess) bool { return p.name == program(t) }) {
		t.Errorf("the agent is not among the processes of its unit: %v", before)
	}
	d.kill(t, agentUnit(d.name))
	allGone(t, before)
	d.gone(t, d.name)
	if got := d.state(t, d.name); got != stateCrashed {
		t.Errorf("the state is %q, want %q", got, stateCrashed)
	}
	d.w.close(t)
	old := d.id
	d.w = d.open(t, d.whole, d.name)
	d.started(t, 2)
	if d.id == old {
		t.Errorf("the agent is still the process %s", old)
	}
}

func (d *demo) stop(t *testing.T) {
	before := d.processes(t, agentUnit(d.name))
	s := d.ok(t, "stop", d.name)
	has(t, s.out, strconv.Quote(d.name)+" is stopped", d.folder(d.name))
	allGone(t, before)
	d.gone(t, d.name)
	if got := d.state(t, d.name); got != stateStopped {
		t.Errorf("the state is %q, want %q", got, stateStopped)
	}
	d.w.closesItself(t, strconv.Quote(d.name)+" was stopped.")
}

// refusedStarts are starts with one wall broken. Each must end before the agent
// runs, and say why.
func (e *e2e) refusedStarts(t *testing.T) {
	flip := func(t *testing.T, file string) {
		t.Helper()
		b, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		b[len(b)-1] ^= 1
		if err := os.WriteFile(file, b, 0o600); err != nil { // the mode stays
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		short, what string
		spoil       func(t *testing.T, name string)
		words       []string
	}{
		{"filter", "another system call filter",
			func(t *testing.T, name string) { flip(t, e.store("agents", name, "filter.bpf")) },
			[]string{"filter.bpf", "it is not what Ataniq wrote"}},
		{"proxy", "a proxy that refuses every host",
			func(t *testing.T, _ string) {
				// A new file each time: the old program can still run.
				real, helper := e.path("bin/real-helper"), e.path("bin", egressProgram)
				if err := os.Rename(helper, real); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { os.Rename(real, helper) })
				copyFile(t, e.path("bin", deadProxy), helper)
			},
			[]string{"did not start, because", "check 12 (", "nothing of it is left running"}},
		// The last, because all agents share the copy.
		{"client", "a changed client",
			func(t *testing.T, _ string) {
				file := e.store("clients", program(t), clientVersion, "bin", program(t))
				if err := os.Chmod(file, 0o755); err != nil {
					t.Fatal(err)
				}
				flip(t, file)
				if err := os.Chmod(file, 0o555); err != nil {
					t.Fatal(err)
				}
			},
			[]string{"copy of the client is not as it was made", "the SHA-256 of"}},
	} {
		t.Run(tc.what, func(t *testing.T) {
			name := e.agent(tc.short)
			defer e.diary(t, name)
			e.ok(t, "new", name)
			tc.spoil(t, name)
			w := e.open(t, t, name)
			until(t, startLimit, func() bool { return w.hasEnded() || standinReady.MatchString(w.text()) })
			if !w.hasEnded() {
				t.Fatalf("the open was not refused. %s", w.seen())
			}
			if code := w.cmd.ProcessState.ExitCode(); code != exitFail {
				t.Errorf("open ended with status %d, want %d", code, exitFail)
			}
			has(t, w.said(), tc.words...)
			if got := e.starts(t, name); len(got) != 0 {
				t.Errorf("the agent ran: %q", got)
			}
			e.gone(t, name)
		})
	}
}

// remove removes every agent of the test, the damaged ones too, as a user does.
func (e *e2e) remove(t *testing.T) {
	for _, name := range e.agents {
		w := openWindow(t, t, e.env, e.path("bin/ataniq"), "remove", name)
		w.waitText(t, answerLimit, "type its name:")
		w.press(t, name+keyEnter)
		w.closesItself(t, strconv.Quote(name)+" is removed.")
		if _, err := os.Stat(e.folder(name)); err != nil {
			t.Errorf("the folder of the agent: %v", err)
		}
	}
	has(t, e.ok(t, "list").out, "no agents yet")
	e.timerTurned(t)
	for _, root := range []string{e.store(), e.path("run/ataniq")} {
		err := filepath.WalkDir(root, func(p string, _ fs.DirEntry, err error) error {
			if n := filepath.Base(p); strings.HasPrefix(n, e.prefix) || n == clientVersion {
				t.Errorf("%s is left", p)
			}
			return err
		})
		if err != nil {
			t.Error(err)
		}
	}
}
