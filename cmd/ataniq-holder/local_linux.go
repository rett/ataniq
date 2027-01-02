//go:build linux && !ataniq_canary && !ataniq_devlaunch

package main

// Local mode: one agent of the user on the user's own machine, in a sandbox
// that the start sequence RunLocal of package sandboxstart checks at every
// start. The command line gives the agent's name, the epoch, the launch intent,
// the size of the terminal, whether the client goes on with its last conversation,
// and whether it does a job without a user. All else follows from the name, through
// package localagent.
//
// The control socket is made only when the agent was released, so a holder that
// answers has an agent that runs. A start that is refused ends the holder with
// exitLocal, and the last line on stderr is the reason in words for the user. It
// leaves no holder.json and no final.json, so that neither names its epoch.

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"

	"ataniq/internal/leadholder/eventlog"
	"ataniq/internal/leadholder/sandboxstart"
	"ataniq/internal/leadholder/serve"
	"ataniq/internal/leadholder/session"
	"ataniq/internal/leadsandbox/assert"
	"ataniq/internal/localagent"
)

const localUsageText = `
  ataniq-holder --local NAME --epoch N --launch-intent ID --cols C --rows R [--continue]
      [--job [--job-cents N]]

--local starts the agent NAME of this user in its sandbox. The agent's folders,
its sandbox and its command follow from NAME, and no other flag is accepted. ID
is 32 lower-case hex digits. With --continue the client goes on with its last
conversation. The command ataniq builds this line.

With --job the client has no user: it does the job that Ataniq keeps for the agent
and ends. It may spend N cents of a US dollar. Such an agent can only be watched.

Exit status 5: the agent was not started or was stopped again, and none is left.
The last line on stderr is the reason.
`

// localHint ends the refusal of a command line that names no mode.
const localHint = "; an agent of this user starts with --local NAME"

// maxJobCents bounds the spending limit of a job: 10,000 US dollars.
const maxJobCents = 1_000_000

// localFlags are the flags of local mode that take a value. Each is required.
var localFlags = []string{"local", "epoch", "launch-intent", "cols", "rows"}

// localDeps are the seams of local mode, for tests. The zero value is the real
// thing.
type localDeps struct {
	// isRoot says whether the holder runs as root; nil asks the kernel.
	isRoot func() bool
	// load finds the agent; nil is localagent's.
	load func(name string) (localagent.Agent, error)
	// newSystem makes the system of the start sequence; nil is
	// sandboxstart.NewLocalSystem.
	newSystem func(sandboxstart.SystemConfig) (sandboxstart.LocalSystem, error)
	// cgroupRoot is the cgroup v2 mount; empty is /sys/fs/cgroup. The file
	// self/cgroup is read under deps.procRoot.
	cgroupRoot string
}

// bare is a flag that says all by being there. The flag package sets it to "true",
// and no other value is taken.
type bare struct {
	p    *flagParser
	name string
	set  bool
}

func (b *bare) String() string   { return "" }
func (b *bare) IsBoolFlag() bool { return true }

func (b *bare) Set(s string) error {
	if b.set {
		b.p.dup = b.name
		return errors.New("given twice")
	}
	if s != "true" {
		return errors.New("takes no value")
	}
	b.set = true
	return nil
}

// parseLocal reads a command line that carries --local.
func parseLocal(before []string, dash bool) (config, error) {
	p := newParser()
	name := &value{p: p, name: "local"}
	p.vals["local"] = name
	p.fs.Var(name, "local", "")
	continues := &bare{p: p, name: "continue"}
	p.fs.Var(continues, continues.name, "")
	job := &bare{p: p, name: "job"}
	p.fs.Var(job, job.name, "")
	cents := &value{p: p, name: "job-cents"}
	p.fs.Var(cents, cents.name, "")
	err := p.fs.Parse(before)
	if p.dup != "" {
		return config{}, localRefusal("--" + p.dup + " was given twice")
	}
	only := err == nil && !dash && p.fs.NArg() == 0 && !p.scratch && len(p.env) == 0
	for n, v := range p.vals {
		only = only && (!v.set || slices.Contains(localFlags, n))
	}
	if !only {
		return config{}, localRefusal("--local goes with --epoch, --launch-intent, --cols and --rows, and with nothing else but --continue, --job and --job-cents")
	}
	if err := localagent.CheckName(name.s); err != nil {
		return config{}, localRefusal(err.Error())
	}
	cfg := config{local: name.s, continues: continues.set, launchIntent: p.vals["launch-intent"].s, job: job.set}
	var ok bool
	if cents.set {
		if cfg.jobCents, ok = epochNumber(cents.s); !ok || !job.set || cfg.jobCents > maxJobCents {
			return config{}, localRefusal("--job-cents must be a number from 1 to " + strconv.Itoa(maxJobCents) + " and goes with --job")
		}
	}
	if cfg.epoch, ok = epochNumber(p.vals["epoch"].s); !ok {
		return config{}, localRefusal(epochText)
	}
	if !lowerHexN(cfg.launchIntent, 32) {
		return config{}, localRefusal("--launch-intent must be 32 lower-case hex digits")
	}
	if cfg.cols, ok = colsNumber(p.vals["cols"].s); !ok {
		return config{}, localRefusal(colsText)
	}
	if cfg.rows, ok = rowsNumber(p.vals["rows"].s); !ok {
		return config{}, localRefusal(rowsText)
	}
	return cfg, nil
}

// loadLocal loads the agent that cfg names and fills in the rest of cfg from
// it. It writes nothing. With no mode, the refusal has been said and the exit
// status is returned.
func loadLocal(cfg *config, d deps, out holderOut) (holderMode, int) {
	isRoot := d.local.isRoot
	if isRoot == nil {
		isRoot = func() bool { return os.Getuid() == 0 || os.Geteuid() == 0 }
	}
	if isRoot() {
		out.line("refused: an agent runs as an ordinary user and never as root")
		return nil, exitRefuse
	}
	load := d.local.load
	if load == nil {
		load = func(name string) (localagent.Agent, error) {
			s, err := localagent.Open(os.Getenv)
			if err != nil {
				return localagent.Agent{}, err
			}
			return s.Load(name)
		}
	}
	a, err := load(cfg.local)
	if err != nil {
		out.line("%s", diagnostic(err.Error()))
		return nil, exitLocal
	}
	if err := checkPrivateDir(a.HolderState); err != nil {
		out.line("the folder %s of the agent %q cannot be used: it %v", a.HolderState, a.Name, err)
		return nil, exitLocal
	}
	line := a.CommandLine(cfg.continues)
	if cfg.job {
		if err := a.CheckJob(); err != nil {
			out.line("%s", diagnostic(err.Error()))
			return nil, exitLocal
		}
		line = a.JobCommandLine(cfg.continues, cfg.jobCents)
	}
	cfg.role = a.Name + "/lead"
	cfg.runtime, cfg.runtimeVersion = a.Inputs.Runtime, a.Inputs.RuntimeVersion
	cfg.profileDigest, cfg.argv = a.ProfileDigest, line
	cfg.tree, cfg.stateDir, cfg.runtimeDir = a.Folder, a.HolderState, a.Runtime
	cfg.roleLock = filepath.Join(a.State, "role.lock")
	cfg.daemonLock = filepath.Join(a.State, "daemon.lock")
	return &localMode{agent: a, job: cfg.job}, exitOK
}

// localMode is local mode for one agent.
type localMode struct {
	agent localagent.Agent
	job   bool
}

func (*localMode) state(st *stateFile) { st.Local = true }

func (m *localMode) start(sc startContext) (*session.Session, int) {
	cfg, a, out := sc.cfg, m.agent, sc.out
	epoch := strconv.FormatUint(cfg.epoch, 10)

	scfg := sc.scfg
	// As in canary mode: the plan sets the environment inside, the first
	// process starts in / and takes the terminal itself, and the grace is the
	// stop rule's.
	scfg.Argv, scfg.Env, scfg.Dir = nil, nil, "/"
	scfg.StopGrace = assert.StopTermWait
	scfg.PTY.NoControllingTerminal = true
	launch := &sessionLauncher{base: scfg, start: startOnOwnThread}

	// refuse ends a start that did not succeed. The reason is the last line, for
	// a caller that shows only that one.
	refuse := func(code int, event, reason string) (*session.Session, int) {
		if !launch.called {
			sc.scfg.HeldRoleLock.Close()
		} else {
			if launch.sess != nil {
				_ = launch.sess.Close()
				if rec, err := launch.sess.Final(); err == nil {
					if last := lastRow(rec.Screen.Text); last != "" {
						reason += " (the sandbox wrote last: " + last + ")"
					}
				}
			}
			// The session's record is of the sandbox's first process. It would
			// say that an agent ran in this epoch.
			if err := removeStateEntry(cfg.stateDir, session.FinalName); err != nil {
				out.line("cannot remove the final record: %v", err)
			}
		}
		_ = sc.log.Append(eventlog.KindHolder, eventlog.EventRefusal, eventlog.Fields{Role: cfg.role, Epoch: epoch, Reason: event})
		if err := removeStateFile(cfg.stateDir); err != nil {
			out.line("cannot remove the state file: %v", err)
		}
		out.line("%s", diagnostic(reason))
		return nil, code
	}

	if !aloneInControlGroup(sc.d.procRoot, sc.d.local.cgroupRoot, os.Getpid()) {
		return refuse(exitLocal, "not-alone", "the agent was not started: its service holds another program, which may be left from an earlier run, or cannot be shown to hold none")
	}
	if err := a.CheckFolder(); err != nil {
		return refuse(exitLocal, "folder-refused", err.Error())
	}
	if err := a.MakeRuntimeFolders(); err != nil {
		return refuse(exitLocal, "runtime-folders-failed", err.Error())
	}
	newSystem := sc.d.local.newSystem
	if newSystem == nil {
		newSystem = sandboxstart.NewLocalSystem
	}
	sys, err := newSystem(sandboxstart.SystemConfig{RoleLock: heldRoleLock{fd: sc.keep, path: cfg.roleLock, layoutRole: a.Inputs.LayoutRole}})
	if err != nil {
		return refuse(exitLocal, "no-system", err.Error())
	}
	in := a.Inputs
	in.HolderPaths = []string{
		filepath.Join(cfg.runtimeDir, serve.AttachSocket),
		filepath.Join(cfg.runtimeDir, serve.ControlSocket),
	}
	in.PreviousInstanceStopped = true // shown above
	if in.NoLeadHasRun, launch.mark, err = leadMark(cfg.stateDir); err != nil {
		return refuse(exitLocal, "lead-has-run-mark-failed", "the mark "+leadHasRunMark+" of an earlier start cannot be read: "+err.Error())
	}

	goOn := ""
	var job []string
	switch {
	case cfg.job:
		job = cfg.argv[len(a.Argv):]
	case cfg.continues:
		goOn = a.Continue
	}
	st, stop, err := awaitStart(sc.sigc, func(ctx context.Context) (sandboxstart.LocalStarted, error) {
		return sandboxstart.RunLocal(ctx, sandboxstart.LocalConfig{
			Name: a.Name, Inputs: in, Profile: a.Profile, Argv: a.Argv, Env: a.Env, Continue: goOn, Job: job,
			ProfileDigest: a.ProfileDigest, ClientSHA256: a.ClientSHA256,
			Epoch: cfg.epoch, Intent: cfg.launchIntent,
		}, sys, localLauncher{launch})
	})
	if stop != nil {
		return refuse(exitRefuse, "signal-during-start", "stopped by "+signalName(*stop)+" during the start of the agent")
	}
	if err != nil {
		var se *sandboxstart.StepError
		if errors.As(err, &se) {
			out.line("the start ended at the step %s", se.Step)
			err = se.Err
		}
		return refuse(exitLocal, "sandbox-start-failed", err.Error())
	}
	file := startedState(sc.st, st.Started)
	file.Checks = st.Checks
	if err := writeStateFile(cfg.stateDir, file); err != nil {
		return refuse(exitLocal, "state-file-failed", "the agent was stopped, because its state file cannot be written: "+err.Error())
	}
	_ = sc.log.Append(eventlog.KindHolder, eventlog.EventState, eventlog.Fields{Role: cfg.role, Epoch: epoch, State: "sandbox-started", Reason: "not-audited"})
	out.line("%s", st.Checks)
	for _, n := range st.Notes {
		out.line("note of the start: %s", diagnostic(n))
	}
	return launch.sess, exitOK
}

func (m *localMode) serve(_ *session.Session, c *serve.Config) { c.ViewOnly = m.job }

func (*localMode) listenersReady() {}

func (*localMode) finish() {}

// lastRow is the last row of a screen that is not blank. Before the release only
// bubblewrap and the probe write there, and bubblewrap says why it could not
// make the sandbox.
func lastRow(screen string) string {
	rows := strings.Split(strings.TrimSpace(screen), "\n")
	return strings.TrimSpace(rows[len(rows)-1])
}

// localLauncher gives the start sequence a child with its process id.
type localLauncher struct{ *sessionLauncher }

func (l localLauncher) Launch(argv []string) (sandboxstart.LocalChild, error) {
	if _, err := l.sessionLauncher.Launch(argv); err != nil {
		return nil, err
	}
	return sessionChild{l.sess}, nil
}

// startOnOwnThread is session.Start on a thread that lives as long as the
// child. Bubblewrap has the kernel kill it when its parent ends
// (--die-with-parent), and to the kernel the parent is the thread that made the
// child, not the process. The Go runtime ends a thread when a goroutine that is
// locked to it returns.
func startOnOwnThread(cfg session.Config) (*session.Session, error) {
	type result struct {
		s   *session.Session
		err error
	}
	started := make(chan result, 1)
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		s, err := session.Start(cfg)
		started <- result{s, err}
		if err == nil {
			<-s.Done()
		}
	}()
	r := <-started
	return r.s, r.err
}
