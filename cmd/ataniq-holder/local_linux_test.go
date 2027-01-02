//go:build linux && amd64 && !ataniq_canary && !ataniq_devlaunch

package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"ataniq/internal/holderctl"
	"ataniq/internal/leadholder/buildid"
	"ataniq/internal/leadholder/eventlog"
	"ataniq/internal/leadholder/fakeagent"
	"ataniq/internal/leadholder/sandboxstart"
	"ataniq/internal/leadholder/session"
	"ataniq/internal/leadholder/wire"
	"ataniq/internal/leadsandbox/assert"
	"ataniq/internal/leadsandbox/plan"
	"ataniq/internal/leadsandbox/profile"
	"ataniq/internal/localagent"
	"ataniq/internal/terminalconsole/sessionpane"
)

const (
	localTestName   = "demo"
	localTestIntent = "0123456789abcdef0123456789abcdef"
	// localBaseEnv makes the test binary a holder for the localWorld whose
	// folder it names.
	localBaseEnv = "ATANIQ_HOLDER_TEST_LOCAL"
	// pdeathEnv makes a fake agent ask to be killed when its parent ends.
	pdeathEnv = "ATANIQ_HOLDER_TEST_PDEATH"
)

// init runs the two programs that the test binary stands in for: the holder,
// and the first program of the plan.
func init() {
	switch {
	case len(os.Args) > 1 && os.Args[1] == plan.PassFDsMode:
		os.Exit(standIn(os.Args))
	case os.Getenv(localBaseEnv) != "":
		os.Exit(run(os.Args[1:], localTestDeps(os.Getenv(localBaseEnv))))
	case os.Getenv(pdeathEnv) != "":
		if err := diesWithParent(); err != nil {
			os.Exit(90)
		}
	}
}

// diesWithParent is what bubblewrap does for --die-with-parent.
func diesWithParent() error {
	return unix.Prctl(unix.PR_SET_PDEATHSIG, uintptr(unix.SIGKILL), 0, 0, 0)
}

// standInOrders is what a test tells the stand-in, in a file beside it.
type standInOrders struct {
	Script string // of the fake agent
	Fail   int    // the number of a check that fails inside
	Say    string // written to the terminal in place of any start
	Hang   bool   // no report comes
}

// standIn stands for the pass-through step, bubblewrap and the probe, which are
// one process in this mode, and then becomes the agent. Like bubblewrap it asks
// to be killed when its parent ends.
func standIn(argv []string) int {
	if err := diesWithParent(); err != nil {
		return 90
	}
	args, err := json.Marshal(argv)
	if err != nil || os.WriteFile(filepath.Join(filepath.Dir(argv[0]), "argv.json"), args, 0o600) != nil {
		return 89
	}
	var o standInOrders
	b, err := os.ReadFile(filepath.Join(filepath.Dir(argv[0]), "orders.json"))
	if err != nil || json.Unmarshal(b, &o) != nil {
		return 91
	}
	if o.Say != "" {
		fmt.Println(o.Say)
		return 1
	}
	sock := argv[slices.Index(argv, plan.PassFDsConnect)+3]
	conn, err := net.Dial("unix", sock)
	if err != nil {
		return 92
	}
	if _, err := io.ReadFull(conn, make([]byte, 1)); err != nil {
		return 93
	}
	if o.Hang {
		// The test kills this process once the file is there, so it appears whole.
		name := filepath.Join(filepath.Dir(argv[0]), "hanging")
		if os.WriteFile(name+".new", []byte(strconv.Itoa(os.Getpid())), 0o600) != nil || os.Rename(name+".new", name) != nil {
			os.Exit(1)
		}
		select {}
	}
	b, err = os.ReadFile(filepath.Join(filepath.Dir(sock), "bound", "spec", profile.SpecFileName))
	if err != nil {
		return 94
	}
	spec, err := assert.DecodeSpecBytes(b)
	if err != nil {
		return 95
	}
	rep := assert.Report{Version: assert.ReportVersion, Digest: spec.Digest}
	for _, a := range assert.Assertions() {
		if a.HasInside() {
			r := assert.Result{Number: a.Number, ID: a.ID, Status: assert.StatusOK, Detail: "sample"}
			if a.Number == o.Fail {
				r.Status = assert.StatusFailed
			}
			rep.Results = append(rep.Results, r)
		}
	}
	line := assert.EncodeLine(rep)
	if _, err := conn.Write(line); err != nil {
		return 96
	}
	got, err := io.ReadAll(conn)
	i := slices.Index(argv, plan.ProbeReleaseExpect)
	bind := strings.Split(argv[i+1], ":")
	epoch, _ := strconv.ParseUint(bind[0], 10, 64)
	want, werr := assert.BoundReleaseFrame(assert.ReleaseBinding{RoleEpoch: epoch, Intent: bind[1], Digest: bind[2]}, line)
	if err != nil || werr != nil || !bytes.Equal(got, want) {
		return 97
	}
	conn.Close()
	agent, env := fakeagent.Command(o.Script)
	syscall.Exec(agent[0], agent, env)
	return 98
}

// localTestDeps are the real deps but for what a test cannot have: a control
// group of its own, and bubblewrap to ask for its version. The agent is the one
// that the real New and Load gave (newagent). legacy_tiocsti is 1, which stops
// every other mode.
func localTestDeps(base string) deps {
	d := realDeps()
	d.procRoot = base + "/proc"
	d.local.cgroupRoot = base + "/cgroup"
	group := "/unit/ataniq-agent-" + localTestName + ".service"
	if b, err := os.ReadFile(base + "/group"); err == nil {
		group = string(b)
	}
	procs := strconv.Itoa(os.Getpid()) + "\n"
	if _, err := os.Stat(base + "/crowd"); err == nil {
		procs += "1\n"
	}
	// Each holder has its own folder in proc: two may run at once.
	d.procRoot += strconv.Itoa(os.Getpid())
	d.local.cgroupRoot += strconv.Itoa(os.Getpid())
	for p, data := range map[string]string{
		d.procRoot + "/self/cgroup":                  "0::" + group + "\n",
		d.procRoot + "/sys/dev/tty/legacy_tiocsti":   "1\n",
		d.local.cgroupRoot + group + "/cgroup.procs": procs,
	} {
		if err := errors.Join(os.MkdirAll(filepath.Dir(p), 0o700), os.WriteFile(p, []byte(data), 0o600)); err != nil {
			panic(err)
		}
	}
	d.tweakSession = func(c *session.Config) { c.PTY.NoCgroup = true }
	d.local.load = func(name string) (localagent.Agent, error) {
		var a localagent.Agent
		b, err := os.ReadFile(base + "/agent.json")
		if err == nil {
			err = json.Unmarshal(b, &a)
		}
		return a, err
	}
	d.local.newSystem = func(c sandboxstart.SystemConfig) (sandboxstart.LocalSystem, error) {
		c.RunVersion = func(context.Context, string) (string, error) {
			return "bubblewrap " + sandboxstart.MinBwrapBindFD, nil
		}
		s, err := sandboxstart.NewLocalSystem(c)
		return localTestSystem{s, group}, err
	}
	return d
}

// localTestSystem is the real system in another control group.
type localTestSystem struct {
	sandboxstart.LocalSystem
	group string
}

func (s localTestSystem) Assert() assert.System {
	return localTestAssert{s.LocalSystem.Assert(), s.group}
}

type localTestAssert struct {
	assert.System
	group string
}

func (a localTestAssert) ReadFile(p string, limit int) ([]byte, error) {
	if p == "/proc/self/cgroup" {
		return []byte("0::" + a.group + "\n"), nil
	}
	return a.System.ReadFile(p, limit)
}

// localBins are the two programs that are linked with the pin of the stand-in
// for the client: newagent and the holder itself.
type localBins struct{ dir string }

const localClientData = "\x7fELF a stand-in for the client\n"

func buildLocalBins(t *testing.T) localBins {
	t.Helper()
	dir := t.TempDir()
	sum := sha256.Sum256([]byte(localClientData))
	const pkg = "ataniq/internal/localagent."
	cmd := exec.Command(guardGoTool(t), "build",
		"-ldflags", "-X "+pkg+"pinVersion=9.9.9 -X "+pkg+"pinSHA256="+hex.EncodeToString(sum[:]),
		"-o", dir+"/", ".", "./testdata/newagent")
	cmd.Env = guardGoEnv()
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	return localBins{dir}
}

// localWorld is a made-up user with the agent localTestName.
type localWorld struct {
	t     *testing.T
	bins  localBins
	base  string
	env   []string
	agent localagent.Agent
	ctl   holderctl.Client
	pid   string // the file that the fake agent writes its process id to
}

func newLocalWorld(t *testing.T, bins localBins) *localWorld {
	t.Helper()
	// Not t.TempDir: its long names leave no room for a socket's path.
	base, err := os.MkdirTemp("", "ho")
	if err != nil {
		t.Fatal(err)
	}
	if base, err = filepath.EvalSymlinks(base); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		filepath.WalkDir(base, func(p string, d fs.DirEntry, err error) error {
			if err == nil && d.IsDir() {
				os.Chmod(p, 0o700)
			}
			return nil
		})
		if err := os.RemoveAll(base); err != nil {
			t.Error(err)
		}
	})
	w := &localWorld{t: t, bins: bins, base: base, pid: base + "/agent.pid"}
	for _, d := range []string{"/h/bin", "/r", "/tools"} {
		if err := os.MkdirAll(base+d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	// localagent picks its client among these.
	for _, rt := range profile.Runtimes() {
		w.write("/h/bin/"+string(rt), localClientData, 0o755)
	}
	w.write("/tools/bwrap", "a stand-in for bubblewrap\n", 0o755)
	probe := base + "/tools/probe"
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Link(exe, probe); err != nil {
		data, err := os.ReadFile(exe)
		if err != nil {
			t.Fatal(err)
		}
		w.write("/tools/probe", string(data), 0o755)
	}
	w.env = []string{"HOME=" + base + "/h", "XDG_RUNTIME_DIR=" + base + "/r", "PATH=" + base + "/h/bin"}
	cmd := exec.Command(bins.dir+"/newagent", localTestName, base+"/tools/bwrap", probe)
	cmd.Env = w.env
	out, err := cmd.Output()
	if err != nil {
		var ee *exec.ExitError
		errors.As(err, &ee)
		t.Fatalf("newagent: %v %+v", err, ee)
	}
	w.write("/agent.json", string(out), 0o600)
	if err := json.Unmarshal(out, &w.agent); err != nil {
		t.Fatal(err)
	}
	w.ctl = holderctl.Client{State: w.agent.State, Runtime: w.agent.Runtime}
	w.orders(standInOrders{})
	return w
}

func (w *localWorld) write(rel, data string, mode fs.FileMode) {
	w.t.Helper()
	if err := os.WriteFile(w.base+rel, []byte(data), mode); err != nil {
		w.t.Fatal(err)
	}
}

// orders sets what the next stand-in does. The agent first writes its process
// id.
func (w *localWorld) orders(o standInOrders) {
	w.t.Helper()
	if o.Script == "" {
		o.Script = "raw; say UP; wait"
	}
	o.Script = "pidfile " + w.pid + "; " + o.Script
	b, err := json.Marshal(o)
	if err != nil {
		w.t.Fatal(err)
	}
	w.write("/tools/orders.json", string(b), 0o600)
}

func localArgs(epoch uint64) []string {
	return []string{"--local", localTestName, "--epoch", strconv.FormatUint(epoch, 10), "--launch-intent", localTestIntent, "--cols", "100", "--rows", "30"}
}

// localHolder is one holder that runs as a process of its own.
type localHolder struct {
	t    *testing.T
	cmd  *exec.Cmd
	errs *syncBuf
	done chan struct{}
}

func (w *localWorld) start(epoch uint64, more ...string) *localHolder {
	w.t.Helper()
	exe, err := os.Executable()
	if err != nil {
		w.t.Fatal(err)
	}
	return w.launch(exec.Command(exe, append(localArgs(epoch), more...)...), localBaseEnv+"="+w.base)
}

func (w *localWorld) launch(cmd *exec.Cmd, env ...string) *localHolder {
	w.t.Helper()
	h := &localHolder{t: w.t, cmd: cmd, errs: &syncBuf{}, done: make(chan struct{})}
	cmd.Env, cmd.Stderr = append(slices.Clone(w.env), env...), h.errs
	if err := cmd.Start(); err != nil {
		w.t.Fatal(err)
	}
	go func() {
		cmd.Wait()
		close(h.done)
	}()
	w.t.Cleanup(func() {
		cmd.Process.Kill()
		<-h.done
	})
	return h
}

func (h *localHolder) signal(s syscall.Signal) {
	h.t.Helper()
	if err := h.cmd.Process.Signal(s); err != nil {
		h.t.Fatal(err)
	}
}

// wait waits for the end and returns the exit status and the last line.
func (h *localHolder) wait() (code int, last string) {
	h.t.Helper()
	select {
	case <-h.done:
	case <-time.After(patience):
		h.t.Fatalf("the holder did not end; stderr: %s", h.errs)
	}
	lines := strings.Split(strings.TrimSpace(h.errs.String()), "\n")
	return h.cmd.ProcessState.ExitCode(), strings.TrimPrefix(lines[len(lines)-1], "ataniq-holder: ")
}

// ready waits until the holder answers as `ataniq open` asks it, and returns the
// agent's process id.
func (w *localWorld) ready(h *localHolder, epoch uint64) (wire.Status, int) {
	w.t.Helper()
	var st wire.Status
	var err error
	poll(w.t, func() string { return fmt.Sprintf("an answer (%v); stderr: %s", err, h.errs) }, func() bool {
		select {
		case <-h.done:
			w.t.Fatalf("the holder ended; stderr: %s", h.errs)
		default:
		}
		st, err = w.ctl.Status(epoch)
		return err == nil
	})
	return st, w.agentPid()
}

func (w *localWorld) agentPid() int {
	w.t.Helper()
	pid := 0
	poll(w.t, func() string { return "the agent's process id" }, func() bool {
		b, err := os.ReadFile(w.pid)
		pid, _ = strconv.Atoi(strings.TrimSpace(string(b)))
		return err == nil && pid > 0
	})
	return pid
}

// gone says that no process pid runs.
func gone(pid int) bool {
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	return err != nil || bytes.Contains(b, []byte(") Z "))
}

func (w *localWorld) state() (stateFile, bool) {
	var st stateFile
	b, err := os.ReadFile(filepath.Join(w.agent.HolderState, StateFileName))
	return st, err == nil && json.Unmarshal(b, &st) == nil
}

func (w *localWorld) final() (session.FinalRecord, bool) {
	var rec session.FinalRecord
	b, err := os.ReadFile(filepath.Join(w.agent.HolderState, session.FinalName))
	return rec, err == nil && json.Unmarshal(b, &rec) == nil
}

// refused checks a start that was refused: its status, its last line, and that
// it left no agent and no file that names its epoch.
func (w *localWorld) refused(h *localHolder, wantCode int, want string) {
	w.t.Helper()
	code, last := h.wait()
	if code != wantCode || !strings.HasPrefix(last, want) {
		w.t.Errorf("exit %d, last line %q, want %d and %q; stderr: %s", code, last, wantCode, want, h.errs)
	}
	if _, err := os.Stat(w.pid); err == nil {
		w.t.Error("the agent was started")
	}
	if st, ok := w.state(); ok {
		w.t.Errorf("holder.json is left: %+v", st)
	}
	if rec, ok := w.final(); ok {
		w.t.Errorf("final.json is left: %+v", rec)
	}
	if _, err := w.ctl.Status(1); err == nil {
		w.t.Error("a holder still answers")
	}
	if left, err := os.ReadDir(w.agent.Runtime); err == nil && len(left) > 0 {
		w.t.Errorf("%v is left in the runtime folder", left)
	}
}

func TestLocal(t *testing.T) {
	if ign, err := ptyhostIgnored(); err != nil || ign != "" {
		t.Skipf("the test process ignores %s, which the holder refuses (%v)", ign, err)
	}
	bins := buildLocalBins(t)
	for name, test := range map[string]func(*testing.T, *localWorld){
		"start and stop":      localStartStop,
		"command lines":       localCommandLines,
		"a job":               localJob,
		"stop signal":         localStopSignal,
		"signal in the start": localSignalInStart,
		"crash":               localCrash,
		"crash in the start":  localCrashInStart,
		"two holders":         localTwoHolders,
		"linked holder":       localLinkedHolder,
	} {
		t.Run(name, func(t *testing.T) { test(t, newLocalWorld(t, bins)) })
	}
	for name, c := range map[string]struct {
		set  func(*localWorld)
		want string
	}{
		"a check inside": {func(w *localWorld) { w.orders(standInOrders{Fail: 6}) },
			"the agent was not started: check 6 (your logins, your keys and your other folders are hidden) failed: sample"},
		"a check outside": {func(w *localWorld) { w.write("/group", "/unit/session-1.scope", 0o600) },
			"the agent was not started: check 9 (the agent runs once, in its own service) failed: "},
		"no sandbox": {func(w *localWorld) { w.orders(standInOrders{Say: "bwrap: no permission"}) },
			"the sandbox was not admitted: the sandbox ended (the sandbox wrote last: bwrap: no permission)"},
		"not alone": {func(w *localWorld) { w.write("/crowd", "", 0o600) },
			"the agent was not started: its service holds another program"},
		"no folder": {func(w *localWorld) { os.Remove(w.agent.Folder) },
			"the folder "},
	} {
		t.Run("refused: "+name, func(t *testing.T) {
			w := newLocalWorld(t, bins)
			c.set(w)
			h := w.start(1)
			w.refused(h, exitLocal, c.want)
			evs, err := eventlog.Read(w.agent.HolderState)
			if err != nil || !slices.ContainsFunc(evs, func(e eventlog.Event) bool { return e.Event == eventlog.EventRefusal }) {
				t.Errorf("no refusal in the event log: %+v %v", evs, err)
			}
		})
	}
}

// ptyhostIgnored names a signal that the test process ignores and the holder
// needs.
func ptyhostIgnored() (string, error) {
	ign, err := realDeps().ignoredSignals()
	for _, s := range ign {
		if slices.Contains(signalsNeeded, s) {
			return signalName(s), err
		}
	}
	return "", err
}

func localStartStop(t *testing.T, w *localWorld) {
	h := w.start(1)
	st, pid := w.ready(h, 1)
	if st.Lead != localTestName+"/lead" || st.Epoch != 1 || st.Start != nil || st.Facts.TUIExited != wire.FactNo {
		t.Errorf("status %+v", st)
	}
	file, _ := w.state()
	if !file.Local || file.Scratch || !file.SandboxStarted || file.Epoch != 1 || file.LaunchIntent != localTestIntent ||
		file.ProfileDigest != w.agent.ProfileDigest || file.Tree != w.agent.Folder ||
		file.Checks != "11 checks passed; 1 not made: nobody outside the project has audited this sandbox" || file.Waiver == "" {
		t.Errorf("holder.json %+v", file)
	}
	if rec, err := buildid.ReadRecord(w.agent.HolderState); err != nil || rec.Epoch != 1 {
		t.Errorf("the state record is %+v %v", rec, err)
	}
	if _, err := w.ctl.Ticket(1, wire.RoleWriter); err != nil {
		t.Errorf("no ticket: %v", err)
	}
	if err := w.ctl.Stop(1); err != nil {
		t.Fatal(err)
	}
	if code, _ := h.wait(); code != exitOK {
		t.Errorf("exit %d; stderr: %s", code, h.errs)
	}
	if rec, ok := w.final(); !ok || rec.Epoch != "1" || rec.Facts.TUIExited != session.Yes || rec.Facts.TreeGone != session.Yes || !strings.Contains(rec.Screen.Text, "UP") {
		t.Errorf("final.json %+v", rec)
	}
	if !gone(pid) {
		t.Error("the agent still runs")
	}
}

// localCommandLines starts the agent in both ways. The sandbox gets the client alone
// or with the word of client.json, whatever the agent has in its folders.
func localCommandLines(t *testing.T, w *localWorld) {
	for i, c := range []struct {
		more []string
		goOn bool
	}{{nil, false}, {[]string{"--continue"}, true}, {nil, false}} {
		os.Remove(w.pid)
		epoch := uint64(i + 1)
		h := w.start(epoch, c.more...)
		w.ready(h, epoch)
		var argv []string
		b, err := os.ReadFile(w.base + "/tools/argv.json")
		if err == nil {
			err = json.Unmarshal(b, &argv)
		}
		if err != nil {
			t.Fatal(err)
		}
		want := append([]string{"--"}, w.agent.CommandLine(c.goOn)...)
		if len(want) != 2+len(c.more) || len(argv) < len(want) || !slices.Equal(argv[len(argv)-len(want):], want) {
			t.Errorf("%q: the sandbox starts %q, want it to end with %q", c.more, argv, want)
		}
		if err := w.ctl.Stop(epoch); err != nil {
			t.Fatal(err)
		}
		h.wait()
	}
}

// localJob runs a job. The sandbox gets the fixed command line, nobody can write to
// it, and its exit status and last line can be read when the holder has ended.
func localJob(t *testing.T, w *localWorld) {
	h := w.start(1, "--job")
	w.refused(h, exitLocal, `the agent "`+localTestName+`" has no job`)
	w.write(strings.TrimPrefix(w.agent.State, w.base)+"/assignment/job.md", "sort the letters", 0o600)
	w.orders(standInOrders{Script: `raw; say UP; wait`})
	h = w.start(2, "--continue", "--job", "--job-cents", "250")
	w.ready(h, 2)
	var argv []string
	b, err := os.ReadFile(w.base + "/tools/argv.json")
	if err == nil {
		err = json.Unmarshal(b, &argv)
	}
	if err != nil {
		t.Fatal(err)
	}
	want := append([]string{"--"}, w.agent.JobCommandLine(true, 250)...)
	if len(want) < 10 || len(argv) < len(want) || !slices.Equal(argv[len(argv)-len(want):], want) {
		t.Errorf("the sandbox starts %q, want it to end with %q", argv, want)
	}
	if strings.Contains(string(b), "sort the letters") {
		t.Error("the job is on the command line")
	}
	if _, err := w.ctl.Ticket(2, wire.RoleWriter); err == nil || !strings.Contains(err.Error(), wire.CodeWriterRefused) {
		t.Errorf("a ticket for writing: %v", err)
	}
	if _, err := w.ctl.Ticket(2, wire.RoleViewer); err != nil {
		t.Errorf("no ticket for watching: %v", err)
	}
	if err := w.ctl.Stop(2); err != nil {
		t.Fatal(err)
	}
	h.wait()
	if got, err := w.agent.JobResult(2); err != nil || got.Answer != nil || got.Exit < 0 {
		t.Errorf("the result is %+v %v", got, err)
	}

	// It is longer than a row of the terminal.
	answer := `{"type":"result","result":"` + strings.Repeat("sorted", 50) + `"}`
	w.orders(standInOrders{Script: "say " + answer + "; exit 3"})
	h = w.start(3, "--job")
	h.wait()
	if got, err := w.agent.JobResult(3); err != nil || got.Exit != 3 || string(got.Answer) != answer {
		t.Errorf("the result is %+v (%s) %v; stderr: %s", got, got.Answer, err, h.errs)
	}
}

// The service manager allows 10 seconds between SIGTERM and SIGKILL, also for an
// agent that does not end by itself.
func localStopSignal(t *testing.T, w *localWorld) {
	w.orders(standInOrders{Script: "ignore TERM,HUP; raw; say UP; wait"})
	h := w.start(1)
	_, pid := w.ready(h, 1)
	began := time.Now()
	h.signal(syscall.SIGTERM)
	if code, _ := h.wait(); code != exitOK {
		t.Errorf("exit %d; stderr: %s", code, h.errs)
	}
	if took := time.Since(began); took > 8*time.Second {
		t.Errorf("the stop took %s", took)
	}
	if rec, ok := w.final(); !ok || rec.Epoch != "1" {
		t.Errorf("final.json %+v", rec)
	}
	if !gone(pid) {
		t.Error("the agent still runs")
	}
}

// hanging starts a holder whose sandbox connects and never reports.
func (w *localWorld) hanging() *localHolder {
	w.t.Helper()
	w.orders(standInOrders{Hang: true})
	h := w.start(1)
	poll(w.t, func() string { return "the launch; stderr: " + h.errs.String() }, func() bool {
		_, err := os.Stat(w.base + "/tools/hanging")
		return err == nil
	})
	return h
}

func localSignalInStart(t *testing.T, w *localWorld) {
	h := w.hanging()
	if _, err := w.ctl.Status(1); err == nil {
		t.Error("the holder answers before the agent was released")
	}
	h.signal(syscall.SIGTERM)
	w.refused(h, exitRefuse, "stopped by SIGTERM during the start of the agent")
}

// localCrash kills the holder. No process of the agent may be left, the files
// must show a crash, and the next epoch must start.
func localCrash(t *testing.T, w *localWorld) {
	h := w.start(1)
	_, pid := w.ready(h, 1)
	h.signal(syscall.SIGKILL)
	h.wait()
	poll(t, func() string { return "the end of the agent" }, func() bool { return gone(pid) })
	if st, ok := w.state(); !ok || st.Epoch != 1 {
		t.Errorf("holder.json %+v", st)
	}
	if rec, ok := w.final(); ok {
		t.Errorf("a killed holder left final.json: %+v", rec)
	}
	os.Remove(w.pid)
	h = w.start(2)
	if st, next := w.ready(h, 2); st.Epoch != 2 || next == pid {
		t.Errorf("the next start: %+v, process %d", st, next)
	}
	h.signal(syscall.SIGTERM)
	h.wait()
	if rec, ok := w.final(); !ok || rec.Epoch != "2" {
		t.Errorf("final.json %+v", rec)
	}
}

// localCrashInStart kills the holder while the sandbox is being checked. What it
// leaves in the runtime folder must not stop the next start.
func localCrashInStart(t *testing.T, w *localWorld) {
	h := w.hanging()
	h.signal(syscall.SIGKILL)
	h.wait()
	b, _ := os.ReadFile(w.base + "/tools/hanging")
	pid, err := strconv.Atoi(string(b))
	if err != nil {
		t.Fatal(err)
	}
	poll(t, func() string { return "the end of the sandbox" }, func() bool { return gone(pid) })
	w.orders(standInOrders{})
	h = w.start(2)
	if st, _ := w.ready(h, 2); st.Epoch != 2 {
		t.Errorf("status %+v", st)
	}
}

func localTwoHolders(t *testing.T, w *localWorld) {
	// Both at once: one runs, whichever it is.
	a, b := w.start(1), w.start(1)
	select {
	case <-a.done:
		a, b = b, a
	case <-b.done:
	case <-time.After(patience):
		t.Fatalf("neither ended; stderr: %s\n%s", a.errs, b.errs)
	}
	locked := func(h *localHolder) {
		t.Helper()
		if code, last := h.wait(); code != exitLocked || last != `refused: the agent "demo" runs already` {
			t.Errorf("exit %d, last line %q", code, last)
		}
	}
	locked(b)
	_, pid := w.ready(a, 1)
	before, _ := w.state()
	locked(w.start(2))
	if after, _ := w.state(); after.Epoch != 1 || after.Pid != before.Pid {
		t.Errorf("the second holder changed holder.json: %+v", after)
	}
	if _, again := w.ready(a, 1); again != pid || gone(pid) {
		t.Error("the first agent does not run any more")
	}
}

// localLinkedHolder runs the holder as it is built for a release, but for the
// pin: with the real localagent and the real control group of the test, which is
// not that of an agent's service.
func localLinkedHolder(t *testing.T, w *localWorld) {
	exe := w.bins.dir + "/ataniq-holder"
	w.refused(w.launch(exec.Command(exe, localArgs(1)...)), exitLocal, "the agent was not started: ")
	args := localArgs(1)
	args[1] = "other"
	w.refused(w.launch(exec.Command(exe, args...)), exitLocal, `there is no agent "other"`)

	client := filepath.Join(w.agent.Inputs.Sources.AgentInstall, "bin", w.agent.Inputs.Runtime)
	if err := errors.Join(os.Chmod(client, 0o600), os.WriteFile(client, []byte(strings.ToUpper(localClientData)), 0o600), os.Chmod(client, 0o555)); err != nil {
		t.Fatal(err)
	}
	w.refused(w.launch(exec.Command(exe, localArgs(1)...)), exitLocal, "Ataniq's copy of the client is not as it was made")
}

// onDyingThread calls f on a thread that ends after it, and returns the thread's
// id.
func onDyingThread(f func()) int {
	thread := make(chan int)
	var try func()
	try = func() {
		runtime.LockOSThread()
		if unix.Gettid() == os.Getpid() {
			// The first thread of a process never ends in Go. It is held here, so
			// the next goroutine gets another one.
			defer runtime.UnlockOSThread()
			again := make(chan struct{})
			go func() { defer close(again); try() }()
			<-again
			return
		}
		// Locked to the end: the thread ends with the goroutine.
		f()
		thread <- unix.Gettid()
	}
	go try()
	return <-thread
}

// The kernel kills a child of the kind that bubblewrap is when the thread that
// made it ends. startOnOwnThread keeps the child from that, whatever thread asks
// for it.
func TestStartOnOwnThread(t *testing.T) {
	for _, c := range []struct {
		name  string
		start func(session.Config) (*session.Session, error)
		lives bool
	}{
		{"on the caller's thread", session.Start, false},
		{"on its own thread", startOnOwnThread, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.Chmod(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			log, err := eventlog.Open(dir, eventlog.Options{Clock: time.Now})
			if err != nil {
				t.Fatal(err)
			}
			defer log.Close()
			lock, err := session.TakeRoleLock(dir + "/role.lock")
			if err != nil {
				t.Fatal(err)
			}
			// The child asks for the signal itself, as bubblewrap does.
			argv, env := fakeagent.Command("raw; say UP; wait")
			cfg := session.Config{
				Role: "demo/lead", Epoch: "1", Argv: argv, Env: append(env, pdeathEnv+"=1"), Dir: "/",
				Cols: 80, Rows: 24, HeldRoleLock: lock, StateDir: dir, Log: log,
			}
			cfg.PTY.NoCgroup = true
			var s *session.Session
			tid := onDyingThread(func() {
				s, err = c.start(cfg)
				if err == nil {
					// The child must have asked before the thread ends.
					for end, n := time.Now().Add(patience), uint64(0); n == 0 && time.Now().Before(end); time.Sleep(2 * time.Millisecond) {
						s.Screen(func(_ *sessionpane.Pane, pos uint64) { n = pos })
					}
				}
			})
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			poll(t, func() string { return "the end of the thread" }, func() bool {
				_, err := os.Stat("/proc/self/task/" + strconv.Itoa(tid))
				return err != nil
			})
			select {
			case <-s.Done():
				if c.lives {
					t.Error("the child ended with the thread of the caller")
				}
			case <-time.After(map[bool]time.Duration{true: time.Second, false: patience}[c.lives]):
				if !c.lives {
					t.Error("the child outlived its thread, so this test shows nothing")
				}
			}
		})
	}
}

func TestLocalCommandLine(t *testing.T) {
	const only = "--local goes with --epoch, --launch-intent, --cols and --rows, and with nothing else"
	good := localArgs(1)
	with := func(i int, v string) []string {
		a := slices.Clone(good)
		a[i] = v
		return a
	}
	for name, c := range map[string]struct {
		args []string
		want string
	}{
		"scratch":          {append([]string{"--scratch"}, good...), only},
		"managed":          {append([]string{"--managed"}, good...), "managed-usage"},
		"a folder":         {append([]string{"--tree", "/tmp"}, good...), only},
		"a profile digest": {append([]string{"--profile-digest", "none"}, good...), only},
		"an environment":   {append([]string{"--env", "A=1"}, good...), only},
		"an unknown flag":  {append([]string{"--policy", "open"}, good...), only},
		"a command":        {append(slices.Clone(good), "--", "/bin/true"), only},
		"a word":           {append(slices.Clone(good), "word"), only},
		"twice":            {append([]string{"--local", "x"}, good...), "--local was given twice"},
		"going on twice":   {append([]string{"--continue", "--continue"}, good...), "--continue was given twice"},
		"going on, or not": {append([]string{"--continue=false"}, good...), only},
		"another word":     {append([]string{"--continue=--other"}, good...), only},
		"a conversation":   {append(slices.Clone(good), "--continue", "one"), only},
		"a bad name":       {with(1, "../x"), "cannot be the name of an agent"},
		"a job twice":      {append([]string{"--job", "--job"}, good...), "--job was given twice"},
		"a job of words":   {append([]string{"--job=sort"}, good...), only},
		"cents alone":      {append([]string{"--job-cents", "5"}, good...), "goes with --job"},
		"no cents":         {append([]string{"--job", "--job-cents", "0"}, good...), "--job-cents must be"},
		"too many cents":   {append([]string{"--job", "--job-cents", "1000001"}, good...), "--job-cents must be"},
		"no name":          {with(1, ""), "cannot be the name of an agent"},
		"epoch 0":          {with(3, "0"), "--epoch"},
		"no epoch":         {good[:2], "--epoch"},
		"a short intent":   {with(5, "abc"), "--launch-intent"},
		"a narrow screen":  {with(7, "3"), "--cols"},
		"a high screen":    {with(9, "999"), "--rows"},
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t)
			if code := r.runNow(c.args); code != exitRefuse {
				t.Errorf("exit %d, want %d", code, exitRefuse)
			}
			if got := r.errbuf.String(); !strings.HasPrefix(got, "ataniq-holder: refused: ") || !strings.Contains(got, c.want) || strings.Count(got, "\n") != 1 {
				t.Errorf("stderr %q does not say %q in one line", got, c.want)
			}
			nothingStarted(t, r)
		})
	}
	if !strings.Contains(helpText(), "--local NAME") {
		t.Error("the help does not name the mode")
	}
}

func TestLocalRefusesRoot(t *testing.T) {
	r := newRig(t)
	d := r.deps()
	d.local.isRoot = func() bool { return true }
	d.local.load = func(string) (localagent.Agent, error) {
		t.Error("an agent was loaded for root")
		return localagent.Agent{}, errors.New("sample")
	}
	if code := run(localArgs(1), d); code != exitRefuse || !strings.Contains(r.errbuf.String(), "never as root") {
		t.Errorf("exit %d, stderr %q", code, r.errbuf.String())
	}
}
