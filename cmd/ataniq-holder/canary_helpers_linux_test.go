//go:build linux && ataniq_canary

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"ataniq/internal/leadholder/canaryroot"
	"ataniq/internal/leadholder/fakeagent"
	"ataniq/internal/leadholder/hookport"
	"ataniq/internal/leadholder/sandboxstart"
	"ataniq/internal/leadholder/serve"
	"ataniq/internal/leadholder/session"
	"ataniq/internal/leadholder/wire"
	"ataniq/internal/leadsandbox/assert"
	"ataniq/internal/leadsandbox/mountpoints"
	"ataniq/internal/leadsandbox/profile"
	"ataniq/internal/leadsandbox/sandboxnet"
)

// The project and the names of the canary under test. The project carries the
// reserved prefix.
const (
	canaryProject    = "throwaway-one"
	canaryLayoutRole = "throwaway-one-lead"
	canaryRoleText   = "throwaway-one/lead"
)

// canaryRig is a holder in canary mode over a fake host: real state and
// runtime roots under a temporary folder with the layout's folders and the
// marker, an inputs file, a fake System and a launcher seam that starts the
// fake agent in place of the plan. Nothing here starts a tool, a namespace or a
// unit.
type canaryRig struct {
	*rig
	base, stateRoot, runRoot string
	inputsPath               string
	in                       sandboxstart.Inputs
	sys                      *fakeSystem

	// script is the fake agent's script.
	script string
	// startErr makes the launcher seam fail.
	startErr error
	// getenv is the environment of the holder's root check; nil is the real one.
	getenv func(string) string
	// cgroupRoot is the fake cgroup mount, when the test made one.
	cgroupRoot string
	// interval is the copy interval of the counters.
	interval time.Duration
	// The hook port's seams (canaryDeps), given to every holder of the rig.
	hookBuild       *hookBuild
	hookPeers       hookport.PeerReader
	hookServe       func(context.Context, *hookport.Attempt) error
	hookInvalidated func(error)

	mu sync.Mutex
	// launched are the session configurations the launcher seam was given, as
	// they were before the fake agent replaced the plan.
	launched []session.Config
	pids     []int
	// agents are the pidfds of the agents the launcher seam started and the
	// rig's cleanup has not yet looked at (see endLeftAgents).
	agents  []rigAgent
	systems int
	// holders are the holders start started, in their order (see awaitHolders).
	holders []rigHolder
}

// rigAgent is an agent the launcher seam started: its pid, for the report, and
// a pidfd opened where the pid was recorded, the only handle the rig ever
// signals through.
type rigAgent struct{ pid, fd int }

// rigHolder is a holder that start started: its stderr, for the report, and
// returned, which is closed once run has returned. It is a signal of its own
// beside the rig's done, which holds the exit status for one reader, the test.
type rigHolder struct {
	stderr   *syncBuf
	returned chan struct{}
}

// holderEndBound is how long the rig's cleanup waits for its holders to return
// once their agents have ended. It is the sum of the limits the holder sets
// itself from there on, which it meets one after the other: the session's wait
// for the stream and for the tree, the service's flush to its clients (with
// the second finishSession adds), the session's Close when the tree was not
// seen gone (the stop rule's grace and ptyhost's killWait), and what canary
// mode does at the end (hookport's invalidateWait, hookWait and recordWait).
// The writes to the state folder have no limit of their own. A holder whose
// agent is gone normally meets none of these limits and returns in
// milliseconds, so what is left of the sum is room for those writes.
const holderEndBound = session.DefaultStreamWait + session.DefaultTreeWait +
	serve.DefaultFlushWait + time.Second +
	assert.StopTermWait + 3*time.Second +
	1500*time.Millisecond + hookWait + recordWait

func newCanaryRig(t *testing.T) *canaryRig {
	t.Helper()
	r := newRig(t)
	root, err := filepath.EvalSymlinks(r.root)
	if err != nil {
		t.Fatal(err)
	}
	c := &canaryRig{rig: r, base: filepath.Join(root, "c"), script: "wait", interval: 10 * time.Millisecond}
	// Registered after newRig's cleanups, so it runs before them (last in,
	// first out): the agent is gone, and every holder that start started has
	// returned and writes no more, before the temporary folder is removed. A
	// cleanup of the test itself, registered later, runs before this one.
	t.Cleanup(func() {
		for _, pid := range c.endLeftAgents() {
			t.Logf("the rig ended the agent %d that the test left running", pid)
		}
		for _, h := range c.awaitHolders(holderEndBound) {
			t.Errorf("still running %s after the end of the test: %s", holderEndBound, h)
		}
	})
	c.stateRoot, c.runRoot = filepath.Join(c.base, "state"), filepath.Join(c.base, "run")
	lead := filepath.Join(c.stateRoot, "leads", canaryLayoutRole)
	r.state, r.tree = filepath.Join(lead, "holder"), filepath.Join(lead, "tree")
	r.runtime = filepath.Join(c.runRoot, "leads", canaryLayoutRole)
	r.roleLock = filepath.Join(c.stateRoot, "roles", canaryProject, "lead.lock")
	// Every folder here is made by hand, which is what hid the folder of the role
	// lock from the tests until the first attended run: no production code made
	// it. A folder that the holder expects is also checked against what
	// provisioning really makes, in canary_provisioned_linux_test.go, which
	// makes none by hand.
	for _, d := range []string{c.stateRoot, c.runRoot, r.state, r.tree, r.runtime, filepath.Dir(r.roleLock)} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv(sandboxstart.AuthorityTagEnv, "0123456789abcdef")
	if err := canaryroot.WriteMarker(c.stateRoot, canaryProject); err != nil {
		t.Fatal(err)
	}
	c.in = sampleInputs(c.base)
	c.inputsPath = filepath.Join(c.base, "inputs.json")
	c.writeInputs()
	c.sys = newFakeSystem()
	return c
}

// sampleInputs are valid inputs in canary mode for a host under base. The
// sources are names only: the fake system never looks at them.
func sampleInputs(base string) sandboxstart.Inputs {
	rt := profile.Runtimes()[0]
	return sandboxstart.Inputs{
		Version: sandboxstart.InputsVersion, Canary: true,
		Project: canaryProject, LayoutRole: canaryLayoutRole,
		StateRoot: base + "/state", RuntimeRoot: base + "/run",
		Runtime: string(rt), RuntimeVersion: "2.1.0",
		Executables: sandboxstart.Executables{Pasta: base + "/bin/pasta", Bwrap: base + "/bin/bwrap", Probe: base + "/bin/probe"},
		Sources: sandboxstart.Sources{
			AgentInstall:    base + "/owned/agent",
			ManagedSettings: base + "/owned/managed/settings.json", ManagedSettingsSHA256: strings.Repeat("ab", 32),
			ManagedMarker: "sample-guard",
			LeadSkills:    base + "/owned/skills", InstructionFile: base + "/owned/instructions/" + rt.InstructionFileName(),
			GitIdentityDir: base + "/owned/git", QargiInstall: base + "/owned/qargi",
			QargiRecordsInside: "/ataniq/records",
			AssignmentDir:      base + "/owned/assignment", ProjectionDir: base + "/owned/projection",
		},
		NeverMounted:     []string{base + "/owner/work", base + "/owner/.ssh"},
		ProviderHost:     "provider.example.test",
		Terminal:         sandboxstart.Terminal{Term: "xterm-256color", Lang: "C.UTF-8"},
		TimeLimitSeconds: 5,
	}
}

// writeInputs writes c.in as the inputs file (0600).
func (c *canaryRig) writeInputs() {
	c.t.Helper()
	b, err := json.Marshal(c.in)
	if err != nil {
		c.t.Fatal(err)
	}
	os.Remove(c.inputsPath)
	if err := os.WriteFile(c.inputsPath, b, 0o600); err != nil {
		c.t.Fatal(err)
	}
}

// spec is the canary holder's command line, as the daemon builds it. The agent
// on the line is a name only: the launcher seam starts the fake agent. Without
// a digest the line pins sixty-four zeros.
func (c *canaryRig) spec(digest string, bools ...string) *argSpec {
	if digest == "" {
		digest = strings.Repeat("0", 64)
	}
	a := &argSpec{agent: []string{"/ataniq/agent/bin/stand-in", "--sample"}, env: []string{"SAMPLE_FLAG=on"}}
	for _, f := range [][2]string{
		{"role", canaryRoleText}, {"epoch", strconv.Itoa(testEpoch)}, {"launch-intent", "intent-0123456789abcdef"},
		{"runtime", c.in.Runtime}, {"runtime-version", c.in.RuntimeVersion}, {"profile-digest", digest},
		{"tree", c.tree}, {"state-dir", c.state}, {"runtime-dir", c.runtime},
		{"role-lock", c.roleLock}, {"daemon-lock", c.daemonLock}, {"cols", "100"}, {"rows", "30"},
		{"sandbox-inputs", c.inputsPath}, {"expected-mode", "sample mode on"},
	} {
		a.flags = append(a.flags, f)
	}
	a.extraBefore = append([]string{"--canary"}, bools...)
	return a
}

func (c *canaryRig) deps() deps {
	d := c.rig.deps()
	d.canary = canaryDeps{
		getenv:          c.getenv,
		cgroupRoot:      c.cgroupRoot,
		counterInterval: c.interval,
		hookBuild:       c.hookBuild,
		hookPeers:       c.hookPeers,
		hookServe:       c.hookServe,
		hookInvalidated: c.hookInvalidated,
		newSystem: func(cfg sandboxstart.SystemConfig) (sandboxstart.System, error) {
			c.mu.Lock()
			c.systems++
			c.mu.Unlock()
			c.sys.setLock(cfg.RoleLock)
			return c.sys, nil
		},
		startSession: func(cfg session.Config) (*session.Session, error) {
			c.mu.Lock()
			c.launched = append(c.launched, cfg)
			err := c.startErr
			script := c.script
			c.mu.Unlock()
			if err != nil {
				if cfg.HeldRoleLock != nil {
					cfg.HeldRoleLock.Close()
				}
				return nil, err
			}
			cfg.Argv, cfg.Env = fakeagent.Command(script)
			if c.stopGrace > 0 {
				cfg.StopGrace = c.stopGrace
			}
			s, err := session.Start(cfg)
			if err == nil {
				c.mu.Lock()
				c.pids = append(c.pids, s.Pid())
				c.mu.Unlock()
				c.watchAgent(s.Pid())
			}
			return s, err
		},
	}
	return d
}

func (c *canaryRig) start(args []string) {
	c.t.Helper()
	c.startWith(args, c.deps())
}

// startWith is start with deps that the test changed.
func (c *canaryRig) startWith(args []string, d deps) {
	h := rigHolder{stderr: c.errbuf, returned: make(chan struct{})}
	c.mu.Lock()
	c.holders = append(c.holders, h)
	c.mu.Unlock()
	go func() {
		code := run(args, d)
		close(h.returned)
		c.done <- code
	}()
}

// running names the holders start started that have not returned, by their
// number in the order of the starts and what they said on stderr.
func (c *canaryRig) running() (names []string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for i, h := range c.holders {
		select {
		case <-h.returned:
		default:
			names = append(names, fmt.Sprintf("holder %d of %d; stderr: %s", i+1, len(c.holders), h.stderr.String()))
		}
	}
	return names
}

// awaitHolders waits, for at most bound in all, until every holder that start
// started has returned, and names those that have not. It takes no exit status
// from done. For each holder that still runs it first sends SIGTERM on the
// rig's own channel: one whose agent has ended is returning anyway, but one
// that a test left inside its start has no agent yet that endLeftAgents could
// end, and would start one that nothing ends, or wait out the start's time
// limit.
func (c *canaryRig) awaitHolders(bound time.Duration) []string {
	for range c.running() {
		select {
		case c.sigc <- syscall.SIGTERM:
		default: // full of signals no holder has taken
		}
	}
	c.mu.Lock()
	holders := append([]rigHolder(nil), c.holders...)
	c.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), bound)
	defer cancel()
	for _, h := range holders {
		select {
		case <-h.returned:
		case <-ctx.Done():
		}
	}
	return c.running()
}

func (c *canaryRig) runNow(args []string) int { return run(args, c.deps()) }

func (c *canaryRig) launches() []session.Config {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]session.Config(nil), c.launched...)
}

func (c *canaryRig) systemsMade() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.systems
}

var pinnedDigest = regexp.MustCompile(`the profile digest of this plan is ([0-9a-f]{64}), not the pinned`)

// digest finds the profile digest of the plan for this rig's command line: a
// start pinned to sixty-four zeros is refused at the step verify-plan, before
// anything is launched, and the refusal names the real digest. What that start
// left in the state folder is removed; it left no mark, which is checked.
func (c *canaryRig) digest() string {
	c.t.Helper()
	if code := c.runNow(c.spec("").build()); code != exitSandbox {
		c.t.Fatalf("the probing start exited %d; stderr: %s", code, c.errbuf.String())
	}
	m := pinnedDigest.FindStringSubmatch(c.errbuf.String())
	if m == nil {
		c.t.Fatalf("the probing start does not name the digest: %s", c.errbuf.String())
	}
	if n := len(c.launches()); n != 0 {
		c.t.Fatalf("the probing start launched %d times", n)
	}
	if _, err := os.Lstat(filepath.Join(c.state, leadHasRunMark)); err == nil {
		c.t.Fatal("the probing start, which never launched, left the mark")
	}
	ents, err := os.ReadDir(c.state)
	if err != nil {
		c.t.Fatal(err)
	}
	for _, e := range ents {
		os.RemoveAll(filepath.Join(c.state, e.Name()))
	}
	c.errbuf = &syncBuf{}
	c.sys.reset()
	return m[1]
}

// fakeCgroup makes a fake proc and cgroup tree in which the holder is alone in
// its group, or not.
func (c *canaryRig) fakeCgroup(alone bool) {
	c.t.Helper()
	if err := os.MkdirAll(filepath.Join(c.fakeProc, "self"), 0o755); err != nil {
		c.t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(c.fakeProc, "self", "cgroup"), []byte("0::/sample.slice/lead.service\n"), 0o644); err != nil {
		c.t.Fatal(err)
	}
	c.cgroupRoot = filepath.Join(c.root, "cgroup")
	dir := filepath.Join(c.cgroupRoot, "sample.slice", "lead.service")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		c.t.Fatal(err)
	}
	procs := strconv.Itoa(os.Getpid()) + "\n"
	if !alone {
		procs += "1\n"
	}
	if err := os.WriteFile(filepath.Join(dir, "cgroup.procs"), []byte(procs), 0o644); err != nil {
		c.t.Fatal(err)
	}
}

// lockFree says the role lock can be taken: no holder and no session holds it.
func (c *canaryRig) lockFree() bool {
	f, err := session.TakeRoleLock(c.roleLock)
	if err != nil {
		return false
	}
	f.Close()
	return true
}

// noAgentNoClaim checks what a failed start must leave: no state file, no
// socket, a free role lock, and every process the launcher started gone.
func (c *canaryRig) noAgentNoClaim() {
	c.t.Helper()
	for _, p := range []string{
		filepath.Join(c.state, StateFileName),
		filepath.Join(c.runtime, "attach.sock"), filepath.Join(c.runtime, "control.sock"),
	} {
		if _, err := os.Lstat(p); err == nil {
			c.t.Errorf("a failed start left %s", p)
		}
	}
	if !c.lockFree() {
		c.t.Error("a failed start left the role lock held")
	}
	c.mu.Lock()
	pids := append([]int(nil), c.pids...)
	c.mu.Unlock()
	for _, pid := range pids {
		c.t.Helper()
		if state, gone := waitProcessGone(pid, zombieReapBound); !gone {
			c.t.Errorf("the launched process %d is still there after a failed start (state %s)", pid, state)
		}
	}
}

// zombieReapBound is how long a process that is leaving, a zombie (state Z)
// not yet reaped or a dead process (state X) not yet removed from /proc, is
// polled before it counts as still there.
const zombieReapBound = 2 * time.Second

// watchAgent opens a pidfd for the agent the launcher seam just started, where
// its pid is recorded. When that fails because the process is gone, there is
// nothing to end.
func (c *canaryRig) watchAgent(pid int) {
	fd, err := unix.PidfdOpen(pid, 0)
	if err != nil {
		if !errors.Is(err, unix.ESRCH) {
			c.t.Errorf("pidfd_open of the agent %d: %v", pid, err)
		}
		return
	}
	c.mu.Lock()
	c.agents = append(c.agents, rigAgent{pid: pid, fd: fd})
	c.mu.Unlock()
}

// endLeftAgents ends the agents the launcher seam started that are still
// there, and returns their pids; it is the rig's cleanup and runs once for
// each agent. Each is asked through its pidfd with waitid (WNOHANG and WNOWAIT,
// so the session's own wait still takes the exit): ECHILD says the process is
// no child of the test's or was reaped, and it is left alone. Otherwise the
// agent gets SIGKILL through the pidfd, which can never reach a pid that was
// given to another process; the rig signals by no name and by no bare pid. The
// agent is then waited for until the session's own wait reaped it, for the
// bound of a zombie. The pidfd is closed in every case.
func (c *canaryRig) endLeftAgents() (ended []int) {
	c.mu.Lock()
	agents := c.agents
	c.agents = nil
	c.mu.Unlock()
	for _, a := range agents {
		asked := func() error {
			for {
				err := unix.Waitid(unix.P_PIDFD, a.fd, nil, unix.WEXITED|unix.WNOHANG|unix.WNOWAIT, nil)
				if !errors.Is(err, unix.EINTR) {
					return err
				}
			}
		}
		switch err := asked(); {
		case errors.Is(err, unix.ECHILD):
		case err != nil:
			c.t.Errorf("waitid of the agent %d: %v", a.pid, err)
		default:
			if err := unix.PidfdSendSignal(a.fd, unix.SIGKILL, nil, 0); err != nil && !errors.Is(err, unix.ESRCH) {
				c.t.Errorf("signalling the agent %d: %v", a.pid, err)
				break
			}
			ended = append(ended, a.pid)
			deadline := time.Now().Add(zombieReapBound)
			for !errors.Is(asked(), unix.ECHILD) {
				if time.Now().After(deadline) {
					c.t.Errorf("the agent %d is still there after SIGKILL", a.pid)
					break
				}
				time.Sleep(10 * time.Millisecond)
			}
		}
		unix.Close(a.fd)
	}
	return ended
}

// waitProcessGone reports whether the process is gone. A process that is
// still present is read from /proc/<pid>/stat. Two states are a process that
// is leaving, and each is polled until the process is gone or the bound
// passes: a zombie (state Z), which has ended and is not yet reaped, and a dead
// process (state X), which has been reaped and is not yet removed from /proc.
// Any other state is not gone at once. It returns the last state read.
func waitProcessGone(pid int, bound time.Duration) (state string, gone bool) {
	deadline := time.Now().Add(bound)
	for {
		if err := syscall.Kill(pid, 0); errors.Is(err, syscall.ESRCH) {
			return "", true
		}
		state = procState(pid)
		if state == "" {
			// The file went with the process between the two calls.
			if err := syscall.Kill(pid, 0); errors.Is(err, syscall.ESRCH) {
				return "", true
			}
			state = "unreadable"
		}
		if state != "Z" && state != "X" || time.Now().After(deadline) {
			return state, false
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// procState is the state letter in /proc/<pid>/stat, or "" when the file
// cannot be read or has no state. The command name is in parentheses and may
// hold spaces and parentheses, so the state is read after the last one.
func procState(pid int) string {
	data, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return ""
	}
	i := strings.LastIndexByte(string(data), ')')
	if i < 0 {
		return ""
	}
	fields := strings.Fields(string(data)[i+1:])
	if len(fields) == 0 {
		return ""
	}
	return fields[0]
}

// ---- the fake system ----

// fakeSystem is a sandboxstart.System that touches nothing but the canary of
// assertion 3 (two private sockets): it answers from its fields, keeps a list
// of its calls, and fails a call when told to.
type fakeSystem struct {
	mu    sync.Mutex
	calls []string
	fail  map[string]error
	env   map[string]string

	lock   assert.RoleLock
	linger bool
	// probeStatus is the status the probe's line gives an inside result, by
	// assertion number; ok when absent.
	probeStatus map[int]assert.Status
	// block makes ReadLine wait for the end of its context.
	block bool
	// seen are the inputs CheckHost was given: the fields the holder filled.
	seen []sandboxstart.Inputs
	// asked is the role the lock was asked about.
	asked  []string
	digest string
	// hook runs, outside the lock, when a call of that name is made.
	hook map[string]func()
}

func newFakeSystem() *fakeSystem {
	return &fakeSystem{fail: map[string]error{}, linger: true, probeStatus: map[int]assert.Status{}}
}

func (s *fakeSystem) reset() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls, s.seen, s.asked = nil, nil, nil
}

func (s *fakeSystem) setLock(l assert.RoleLock) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lock = l
}

func (s *fakeSystem) hit(name string) error {
	s.mu.Lock()
	s.calls = append(s.calls, name)
	err, h := s.fail[name], s.hook[name]
	s.mu.Unlock()
	if h != nil {
		h()
	}
	return err
}

func (s *fakeSystem) callList() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.calls...)
}

func (s *fakeSystem) called(name string) int {
	n := 0
	for _, c := range s.callList() {
		if c == name {
			n++
		}
	}
	return n
}

func (s *fakeSystem) inputs() []sandboxstart.Inputs {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]sandboxstart.Inputs(nil), s.seen...)
}

func (s *fakeSystem) Getenv(name string) string { return s.env[name] }
func (s *fakeSystem) Now() time.Time            { return time.Unix(1_700_000_000, 0) }
func (s *fakeSystem) IDs() (uint32, uint32)     { return uint32(unix.Geteuid()), uint32(unix.Getegid()) }
func (s *fakeSystem) Username() (string, error) { return "someone", nil }

func (s *fakeSystem) CheckHost(in sandboxstart.Inputs) ([]sandboxstart.ExeRecord, error) {
	s.mu.Lock()
	s.seen = append(s.seen, in)
	s.mu.Unlock()
	if err := s.hit("CheckHost"); err != nil {
		return nil, err
	}
	return []sandboxstart.ExeRecord{{Name: "pasta", Path: in.Executables.Pasta, SHA256: strings.Repeat("0", 64), Size: 1}}, nil
}

func (s *fakeSystem) ToolVersions(context.Context, sandboxstart.ToolPaths) sandboxstart.ToolVersions {
	s.hit("ToolVersions")
	return sandboxstart.ToolVersions{Kernel: "6.0-fake", Bwrap: "bubblewrap " + sandboxstart.MinBwrapBindFD, Pasta: "pasta fake"}
}

func (s *fakeSystem) CheckOwnClone(profile.Inputs, uint32) (mountpoints.Report, error) {
	return mountpoints.Report{}, s.hit("CheckOwnClone")
}

func (s *fakeSystem) PrepareMountPoints(profile.Inputs) error { return s.hit("PrepareMountPoints") }

func (s *fakeSystem) CheckMountPoints(profile.Inputs) (mountpoints.Report, error) {
	return mountpoints.Report{}, s.hit("CheckMountPoints")
}

func (s *fakeSystem) DeriveResolv() (sandboxnet.Result, error) {
	if err := s.hit("DeriveResolv"); err != nil {
		return sandboxnet.Result{}, err
	}
	return sandboxnet.Result{Content: []byte("nameserver 192.0.2.53\n")}, nil
}

func (s *fakeSystem) MakeBound(string, string) (sandboxstart.Bound, error) {
	if err := s.hit("MakeBound"); err != nil {
		return nil, err
	}
	return &fakeBound{s: s}, nil
}

func (s *fakeSystem) ResolveSources(in profile.Inputs) (mountpoints.Resolution, error) {
	if err := s.hit("ResolveSources"); err != nil {
		return mountpoints.Resolution{}, err
	}
	return mountpoints.ResolveSourcesWith(in,
		func(p string) (string, error) { return p, nil },
		func(string) (string, error) { return "", syscall.EINVAL })
}

func (s *fakeSystem) HostHas(string) bool { return true }

func (s *fakeSystem) OpenReport(string, string) (sandboxstart.ReportChannel, error) {
	if err := s.hit("OpenReport"); err != nil {
		return nil, err
	}
	return &fakeChannel{s: s}, nil
}

func (s *fakeSystem) NewCanary() (*assert.Canary, error) {
	if err := s.hit("NewCanary"); err != nil {
		return nil, err
	}
	return assert.NewCanary()
}

func (s *fakeSystem) CheckBindSources([]mountpoints.ResolvedSource) mountpoints.Report {
	if err := s.hit("CheckBindSources"); err != nil {
		return mountpoints.Report{Problems: []*mountpoints.Problem{{Kind: mountpoints.ErrUnreadable, Detail: err.Error(), Err: err}}}
	}
	return mountpoints.Report{}
}

func (s *fakeSystem) Assert() assert.System { return fakeAssertSystem{} }

func (s *fakeSystem) RoleLock() assert.RoleLock { return fakeLockProxy{s} }

func (s *fakeSystem) Lingering() assert.Lingering { return fakeLinger{s} }

// fakeLockProxy asks the holder's own answer, and notes the role asked about.
type fakeLockProxy struct{ s *fakeSystem }

func (l fakeLockProxy) Held(role string) (bool, error) {
	l.s.mu.Lock()
	l.s.asked = append(l.s.asked, role)
	lock := l.s.lock
	l.s.mu.Unlock()
	if lock == nil {
		return false, errors.New("the holder gave no role lock")
	}
	return lock.Held(role)
}

type fakeLinger struct{ s *fakeSystem }

func (l fakeLinger) Enabled(string) (bool, error) {
	l.s.mu.Lock()
	defer l.s.mu.Unlock()
	return l.s.linger, nil
}

// fakeAssertSystem answers the reads of the spec and of the outside checks: no
// path has an identity, and the sysctl reads 0.
type fakeAssertSystem struct{}

func (fakeAssertSystem) Lstat(string) (assert.FileInfo, error) {
	return assert.FileInfo{}, fs.ErrNotExist
}
func (fakeAssertSystem) ReadFile(p string, limit int) ([]byte, error) {
	if p == "/proc/sys/dev/tty/legacy_tiocsti" {
		return []byte("0\n"), nil
	}
	return nil, fs.ErrNotExist
}
func (fakeAssertSystem) Mounts() ([]assert.Mount, error) { return nil, errors.New("not a sandbox") }
func (fakeAssertSystem) Environ() []string               { return nil }
func (fakeAssertSystem) Dial(string, string, time.Duration) error {
	return errors.New("no network in a test")
}
func (fakeAssertSystem) SendDatagram(netip.AddrPort) error {
	return errors.New("no network in a test")
}
func (fakeAssertSystem) VsockConnect(uint32, uint32) error {
	return errors.New("no network in a test")
}
func (fakeAssertSystem) LookupHost(string, time.Duration) ([]string, error) {
	return nil, errors.New("no network in a test")
}
func (fakeAssertSystem) MountID(string) (int, error) { return 0, assert.ErrNoMountID }
func (fakeAssertSystem) Identity(string) (assert.FileIdentity, error) {
	return assert.FileIdentity{}, fs.ErrNotExist
}
func (fakeAssertSystem) DirEmpty(string) (bool, error)          { return false, fs.ErrNotExist }
func (fakeAssertSystem) DirNames(string, int) ([]string, error) { return nil, fs.ErrNotExist }
func (fakeAssertSystem) Writable(string) (bool, error)          { return false, nil }

type fakeBound struct{ s *fakeSystem }

func (b *fakeBound) WriteResolv([]byte) error { return b.s.hit("WriteResolv") }

func (b *fakeBound) WriteUserFiles(_, _ []byte) error { return b.s.hit("WriteUserFiles") }

func (b *fakeBound) MakeEmptyCovers() error { return b.s.hit("MakeEmptyCovers") }

func (b *fakeBound) MakeUserPlaces([]byte) error { return b.s.hit("MakeUserPlaces") }

func (b *fakeBound) WriteSpec(c []byte) error {
	if err := b.s.hit("WriteSpec"); err != nil {
		return err
	}
	if spec, err := assert.DecodeSpecBytes(c); err == nil {
		b.s.mu.Lock()
		b.s.digest = spec.Digest
		b.s.mu.Unlock()
	}
	return nil
}

func (b *fakeBound) Close() error { return b.s.hit("Bound.Close") }

// fakeChannel plays the probe's report line: every inside result, ok unless the
// system says otherwise.
type fakeChannel struct{ s *fakeSystem }

func (c *fakeChannel) ReadLine(ctx context.Context, exited <-chan struct{}) (assert.Report, error) {
	if err := c.s.hit("ReadLine"); err != nil {
		return assert.Report{}, err
	}
	c.s.mu.Lock()
	block, digest := c.s.block, c.s.digest
	status := map[int]assert.Status{}
	for k, v := range c.s.probeStatus {
		status[k] = v
	}
	c.s.mu.Unlock()
	if block {
		<-ctx.Done()
		return assert.Report{}, ctx.Err()
	}
	rep := assert.Report{Version: assert.ReportVersion, Digest: digest}
	for _, a := range assert.Assertions() {
		if !a.HasInside() {
			continue
		}
		st := assert.StatusOK
		if v, ok := status[a.Number]; ok {
			st = v
		}
		rep.Results = append(rep.Results, assert.Result{Number: a.Number, ID: a.ID, Status: st, Detail: "sample"})
	}
	return rep, nil
}

func (c *fakeChannel) Trailing() error { return c.s.hit("Trailing") }
func (c *fakeChannel) Close() error    { return c.s.hit("Channel.Close") }

var _ sandboxstart.System = (*fakeSystem)(nil)

// stopAndWait stops the serving holder through the control socket and waits
// for it to end cleanly.
func (c *canaryRig) stopAndWait() {
	c.t.Helper()
	if resp := c.mustControl(wire.Request{Op: wire.OpStop, Epoch: testEpoch}); !resp.OK {
		c.t.Fatalf("stop: %+v", resp)
	}
	if code := c.wait(); code != exitOK {
		c.t.Fatalf("exit %d; stderr: %s", code, c.errbuf.String())
	}
}

// TestCanaryRigEndsItsAgents: the rig's cleanup ends an agent that a test left
// running, so no agent outlives the test that started it: the first subtest
// starts a holder whose agent waits and returns without stopping either, and
// afterwards the process is gone within the zombie bound. An agent that ended
// by itself and was reaped is left alone: the cleanup asks the process's
// pidfd, finds no child, signals nothing and ends no pid.
//
// When the cleanup is over, every holder has returned too, whether the rig
// ended its agent, the test had it stopped or the holder had none yet. The
// holders here take lateEnd longer than they need, so a cleanup that does not
// wait for them is over well before they are.
func TestCanaryRigEndsItsAgents(t *testing.T) {
	const lateEnd = 200 * time.Millisecond
	startLate := func(c *canaryRig) {
		args := c.spec(c.digest()).build()
		d := c.deps()
		d.beforeLockRelease = func() { time.Sleep(lateEnd) }
		c.startWith(args, d)
	}
	// rig is the rig of the subtest that ran last, its cleanup over.
	var rig *canaryRig
	allReturned := func() {
		t.Helper()
		if rig == nil {
			t.Fatal("the subtest started no holder")
		}
		for _, h := range rig.running() {
			t.Errorf("not returned when the rig's cleanup was over: %s", h)
		}
	}

	left := 0
	t.Run("an agent left running", func(t *testing.T) {
		c := newCanaryRig(t)
		startLate(c)
		rig = c
		c.waitReady()
		c.mu.Lock()
		pids := append([]int(nil), c.pids...)
		c.mu.Unlock()
		if len(pids) != 1 {
			t.Fatalf("%d agents", len(pids))
		}
		if err := syscall.Kill(pids[0], 0); err != nil {
			t.Fatalf("the agent is not running: %v", err)
		}
		left = pids[0]
	})
	allReturned()
	if left == 0 {
		t.Fatal("the first subtest started no agent")
	}
	if state, gone := waitProcessGone(left, zombieReapBound); !gone {
		t.Errorf("the agent %d is still there after the test that started it (state %s)", left, state)
	}

	t.Run("an agent that ended by itself and was reaped", func(t *testing.T) {
		c := newCanaryRig(t)
		c.script = "sleep 300ms"
		c.start(c.spec(c.digest()).build())
		c.waitReady()
		c.wait()
		c.mu.Lock()
		watched, pids := len(c.agents), append([]int(nil), c.pids...)
		c.mu.Unlock()
		if watched != 1 || len(pids) != 1 {
			t.Fatalf("%d agents are watched and %d recorded, want 1 of each", watched, len(pids))
		}
		// Ended by itself and reaped: wait until the session has reaped it.
		if state, gone := waitProcessGone(pids[0], zombieReapBound); !gone {
			t.Fatalf("the agent %d that ended by itself was not reaped (state %s)", pids[0], state)
		}
		if ended := c.endLeftAgents(); len(ended) != 0 {
			t.Errorf("the cleanup ended the agents %v, which had ended by themselves", ended)
		}
		if ended := c.endLeftAgents(); len(ended) != 0 {
			t.Errorf("a second cleanup ended the agents %v", ended)
		}
	})

	// Nothing for the cleanup to end, and a holder that still has to return.
	// The exit status stays in done, for a wait that comes after the cleanup.
	rig = nil
	t.Run("a holder that was stopped and not waited for", func(t *testing.T) {
		c := newCanaryRig(t)
		startLate(c)
		rig = c
		c.waitReady()
		if resp := c.mustControl(wire.Request{Op: wire.OpStop, Epoch: testEpoch}); !resp.OK {
			t.Fatalf("stop: %+v", resp)
		}
		c.mu.Lock()
		pid := c.pids[0]
		c.mu.Unlock()
		poll(t, func() string { return "the agent to end" }, func() bool { return errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) })
	})
	allReturned()
	select {
	case code := <-rig.done:
		if code != exitOK {
			t.Errorf("exit %d; stderr: %s", code, rig.errbuf.String())
		}
	case <-time.After(patience):
		t.Error("the cleanup took the exit status from done")
	}

	// The test ends while the holder is inside its start, before the launch.
	rig = nil
	t.Run("a holder left before its agent", func(t *testing.T) {
		c := newCanaryRig(t)
		digest := c.digest()
		inStart := make(chan struct{})
		c.sys.hook = map[string]func(){"CheckOwnClone": func() { close(inStart); time.Sleep(lateEnd) }}
		c.start(c.spec(digest).build())
		rig = c
		<-inStart
	})
	allReturned()

	t.Run("a holder that does not return is named", func(t *testing.T) {
		c := newCanaryRig(t)
		args := c.spec(c.digest()).build()
		d := c.deps()
		release := make(chan struct{})
		d.beforeLockRelease = func() { <-release }
		c.startWith(args, d)
		c.waitReady()
		still := c.awaitHolders(20 * time.Millisecond)
		close(release)
		if len(still) != 1 || !strings.Contains(still[0], "holder 1 of 1") || !strings.Contains(still[0], "ready:") {
			t.Errorf("the holders named are %q, want the one that was held", still)
		}
	})
}
