//go:build linux

// Command ataniq-holder is the holder process of one hosted agent (the
// lead-hosting design, section 1): the one process that owns the agent's
// terminal, the emulator that mirrors its screen, the attach and control
// sockets, the event log and the final record. It joins the packages
// internal/leadholder/session, serve and eventlog and adds only what a process
// must do: parse the command line, refuse what it must not run, write its state
// file, start, and end with the agent.
//
// In this version it hosts only a scratch agent: there is no sandbox yet, so it
// refuses to start without --scratch. It is provisional and unqualified, and it
// hosts no real lead. The development launcher ataniq-scratch starts it.
//
// It has a second command line, --managed --launch-dir DIR, the one the root
// launcher builds for a holder unit (managed_linux.go). What a build does with
// it is the build's: the untagged build reads and checks the launch (the host
// layout, the installed activation record, the launch record in DIR and the
// executables of the sandbox) and then refuses it as not ready
// (managed-not-ready), since no release path exists yet, and starts nothing; a
// build with the ataniq_canary tag refuses it before it reads anything
// (managed-tag); the dev launch build (devlaunch_linux.go), for the scratch
// machine only, checks it as the untagged build does and goes on to the
// launcher's handoff, the attach and control service and the managed start,
// which only the dev-local release releases.
//
// A build with the ataniq_canary tag has a second mode, --canary, for the
// canary slice: the agent is started by the start sequence of the lead sandbox
// (canary_linux.go). Every file of that mode carries the tag; without it the
// command knows --scratch only (scratchonly_linux.go), and scratch mode is the
// same in both builds: it waives nothing and gives the service no deliverer.
//
// A build with no tag has a further mode, --local NAME, for an agent of the user
// on the user's own machine (local_linux.go): the start sequence starts the
// agent in its sandbox, after checks that nothing on the command line or the
// machine can turn off.
//
// The state folder. The holder writes holder.json (its pid and start ticks, the
// epoch and launch intent it was given, and its own build identity, read from
// /proc/<pid>/exe and never from argv[0]; see internal/leadholder/buildid)
// before the agent starts, and
// session.Start's final record final.json when the session is over. Before it
// writes holder.json for a new epoch it renames a final.json that an earlier
// epoch left to final.json.previous, replacing an older one, so that final.json
// is never the record of an epoch other than the last one that ended. After a
// start that was refused past that point, that failed or that a stop signal
// ended, final.json is absent and the last record is in final.json.previous. A
// start that fails after holder.json was written leaves it in place, and says
// in its diagnostic that holder.json names a holder that is gone; a reader
// tells that from a running holder by the pid and its start ticks.
//
// The role lock is taken once, early, and held until the holder exits: after
// the session closes its descriptor, a duplicate stays until the service and
// the event log are closed.
//
// The holder keeps exact control of its descriptors, so it turns off the Go
// runtime's cgroup-aware default for GOMAXPROCS (containermaxprocs=0). With
// it on, a runtime in a cgroup that has the cpu controller opens that cgroup's
// cpu.max and keeps it open, close-on-exec, at the lowest free number. A
// GODEBUG setting in the holder's environment overrides the directive.
//
//go:debug containermaxprocs=0
package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strconv"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"ataniq/internal/leadholder/buildid"
	"ataniq/internal/leadholder/eventlog"
	"ataniq/internal/leadholder/ptyhost"
	"ataniq/internal/leadholder/serve"
	"ataniq/internal/leadholder/session"
)

// Exit statuses.
const (
	exitOK     = 0 // the session ended and its final evidence was saved
	exitFail   = 1 // a holder failure after start
	exitRefuse = 2 // wrong usage or a start-up refusal
	exitLocked = 3 // the role is held by another holder
	// exitSandbox is canary mode's alone (a build with the ataniq_canary tag):
	// the start sequence of the sandbox refused or failed, and no agent is left.
	exitSandbox = 4
	// exitLocal is local mode's alone: a check refused the start of the agent or
	// it failed, and no agent is left.
	exitLocal = 5
)

// version is what --version reports. A build that wants the real number sets
// it with -ldflags "-X main.version=N".
var version = "0.0.0-dev"

const usageText = `Usage:
  ataniq-holder --version
  ataniq-holder --scratch --role ROLE --epoch N --launch-intent ID --runtime NAME
                --runtime-version V --profile-digest D --tree DIR --state-dir DIR
                --runtime-dir DIR --role-lock FILE --daemon-lock FILE --cols C --rows R
                [--env KEY=VALUE]... -- ARGV...
  ataniq-holder --managed --launch-dir DIR

ataniq-holder is the holder process of one hosted agent. In this version it can
host only a SCRATCH agent (--scratch): the sandbox is not built. It is
provisional and unqualified, and it hosts no real lead. ataniq-scratch starts it.

`

// usageTail follows the build's paragraph of the managed line in the help.
const usageTail = `
Every flag is required except --env. The agent's environment is exactly the
--env list, in order: nothing of the holder's own environment is passed on.
ARGV[0] is an absolute path. The agent runs in --tree.

Before a new epoch writes holder.json in --state-dir, a final.json that an
earlier epoch left there is renamed to final.json.previous.

SIGTERM, SIGINT, SIGQUIT, SIGUSR1 and SIGUSR2 stop the agent and end the holder
with its final record; SIGHUP and SIGPIPE change nothing.

Exit status: 0 the session ended and its final record and event log were synced,
1 a holder failure after start, 2 wrong usage or a start-up refusal,
3 the role is held.
`

// helpText is the help of this build: the usage, the paragraph of the managed
// command line that the build gives (managedUsage), and the modes' own texts.
func helpText() string {
	return usageText + managedUsage() + usageTail + modeUsageText + localUsageText
}

// deps is what the command needs from outside, so that a test can run it in
// process.
type deps struct {
	stderr io.Writer
	// stdout takes the line of --version; nil is the process's own.
	stdout io.Writer
	// procRoot is where the sysctl dev.tty.legacy_tiocsti is read; empty is
	// /proc.
	procRoot string
	// now is the clock of the state file, the event log and the service.
	now func() time.Time
	// signals subscribes to SIGHUP, SIGPIPE and the signals that stop the
	// holder (see stopSignals); stop gives the subscription up.
	signals func() (<-chan os.Signal, func())
	// ignoredSignals lists the signals the process ignores.
	ignoredSignals func() ([]syscall.Signal, error)
	// tweakSession and tweakServe change the session's and the service's
	// settings (timings, the cgroup switch). They are for tests.
	tweakSession func(*session.Config)
	tweakServe   func(*serve.Config)
	// beforeRoleLock is called just before the role lock is taken, once the
	// start-up checks have passed. It is for tests, which hold two holders
	// there to make them take the lock together.
	beforeRoleLock func()
	// beforeLockRelease is called when the holder has closed its service and
	// its event log and keeps the role lock only through the descriptor that
	// it keeps for the end. It is for tests, which start a second holder
	// there.
	beforeLockRelease func()
	// build reads the holder's own build identity; nil reads it from the
	// executable this process runs, /proc/<pid>/exe (buildid.OfProcess).
	build func() (buildid.Identity, error)
	// canary holds the seams of canary mode. It is empty in a build without
	// the ataniq_canary tag.
	canary canaryDeps
	// managed holds the seams of the managed command line (managed_linux.go).
	// The zero value is the real host.
	managed managedDeps
	// local holds the seams of local mode. It is empty in a build with a tag.
	local localDeps
}

// holderMode is what differs between the holder's modes: scratch mode, in every
// build, canary mode, in a build with the ataniq_canary tag, and local mode, in
// a build with no tag. loadLocal, vetMode and selectMode choose the mode of a
// command line.
type holderMode interface {
	// state marks the state file with the mode, before it is written.
	state(st *stateFile)
	// start starts the agent and returns its session. It owns the role lock
	// from the call on. When it returns no session it has said why on stderr
	// and in the event log, has left no agent, and returns the exit status.
	start(sc startContext) (*session.Session, int)
	// serve completes the configuration of the attach and control service for
	// the started session.
	serve(sess *session.Session, vcfg *serve.Config)
	// listenersReady runs once the service has made its attach and control
	// listeners, before it serves them (the hook port of canary mode).
	listenersReady()
	// finish runs once the session is over, before run returns: it waits, for
	// a bounded time, for what the mode still does with the session (the
	// recorder of canary mode).
	finish()
}

// startContext is what a mode's start is given.
type startContext struct {
	cfg  config
	d    deps
	out  holderOut
	log  *eventlog.Log
	sigc <-chan os.Signal
	// scfg is the session's configuration for the agent of the command line;
	// its HeldRoleLock is the role lock.
	scfg session.Config
	// st is the state file as it was written.
	st stateFile
	// keep is the holder's own descriptor of the role lock, which outlives the
	// session's.
	keep int
}

// scratchMode hosts a scratch agent: the agent of the command line is the
// session's child, with no sandbox. It waives nothing and gives the service no
// deliverer, in every build.
type scratchMode struct{}

func (scratchMode) state(st *stateFile) { st.Scratch = true }

func (scratchMode) start(sc startContext) (*session.Session, int) {
	sess, err := session.Start(sc.scfg)
	if err != nil {
		if errors.Is(err, session.ErrRoleLocked) {
			sc.out.line("refused: the role is already held by another holder (--role-lock is locked)")
			return nil, exitLocked
		}
		_ = sc.log.Append(eventlog.KindHolder, eventlog.EventRefusal, eventlog.Fields{Role: sc.cfg.role, Epoch: strconv.FormatUint(sc.cfg.epoch, 10), Reason: "start-failed"})
		// The error names the agent's path, which the journal has no need of.
		sc.out.line("cannot start the agent: %s (%s)", startReason(err), staleStateNote)
		return nil, exitFail
	}
	return sess, exitOK
}

func (scratchMode) serve(*session.Session, *serve.Config) {}

func (scratchMode) listenersReady() {}

func (scratchMode) finish() {}

func realDeps() deps {
	return deps{
		stderr: os.Stderr,
		now:    time.Now,
		signals: func() (<-chan os.Signal, func()) {
			c := make(chan os.Signal, 8)
			// Notify, not Ignore: an ignored signal is inherited by the agent
			// (see ptyhost), a handled one is reset to its default by exec.
			signal.Notify(c, syscall.SIGHUP, syscall.SIGPIPE)
			signal.Notify(c, stopSignals...)
			return c, func() { signal.Stop(c) }
		},
		ignoredSignals: ptyhost.IgnoredSignals,
	}
}

func main() { os.Exit(entry("/", os.Args[1:], os.Stderr, realDeps)) }

// entry is what main runs: the start check of a dev launch build (devStart;
// none in any other build) and then the command, with the deps mk makes once
// the check passed. main is its only caller, and the dev check is composed
// only here, so every test that calls run runs without it. hostRoot is the
// root of the host's files, "/" for main.
func entry(hostRoot string, args []string, diag io.Writer, mk func() deps) int {
	if err := devStart(hostRoot, args, diag); err != nil {
		return exitRefuse
	}
	return run(args, mk())
}

// stopSignals are the signals that stop the agent and end the holder with its
// final record. Besides SIGTERM and SIGINT they hold SIGQUIT, SIGUSR1 and
// SIGUSR2, which would otherwise end the holder at once (the Go runtime dumps
// its goroutines on SIGQUIT) with no final record: no signal a user can send
// by accident ends the holder without one. SIGKILL cannot be handled.
var stopSignals = []os.Signal{syscall.SIGTERM, syscall.SIGINT, syscall.SIGQUIT, syscall.SIGUSR1, syscall.SIGUSR2}

func isStopSignal(s os.Signal) bool {
	for _, st := range stopSignals {
		if s == st {
			return true
		}
	}
	return false
}

// signalsNeeded are the signals the agent must not inherit as ignored. The
// holder refuses to start if it ignores any of them.
var signalsNeeded = []syscall.Signal{syscall.SIGHUP, syscall.SIGINT, syscall.SIGQUIT, syscall.SIGPIPE, syscall.SIGTERM}

// staleStateNote ends the diagnostic of a start that failed after the state
// file was written: the file stays, and a reader must not take it for a
// running holder. The pid and its start ticks show that it is gone.
const staleStateNote = StateFileName + " names a holder that is gone"

// holderOut writes the holder's own diagnostics to stderr. A failure to write
// is ignored: the holder must not end because its journal is gone.
type holderOut struct{ w io.Writer }

func (o holderOut) line(format string, args ...any) {
	fmt.Fprintf(o.w, "ataniq-holder: "+format+"\n", args...)
}

// run is the command. It returns the exit status.
func run(args []string, d deps) int {
	out := holderOut{d.stderr}
	if d.now == nil {
		d.now = time.Now
	}
	if len(args) == 1 && args[0] == "--version" {
		w := d.stdout
		if w == nil {
			w = os.Stdout
		}
		fmt.Fprintf(w, "ataniq-holder %s%s\n", version, versionSuffix)
		return exitOK
	}
	cfg, err := parse(args)
	switch e := err.(type) {
	case nil:
	case helpRequest:
		fmt.Fprint(d.stderr, helpText())
		return exitOK
	case notScratch:
		out.line("refused: " + notScratchText + localHint)
		return exitRefuse
	case managedRefusal:
		out.line("refused: %s: %s", e.code, e.reason)
		return exitRefuse
	case localRefusal:
		out.line("refused: %s", string(e))
		return exitRefuse
	case usageError:
		fmt.Fprintln(d.stderr, "error: "+string(e))
		fmt.Fprint(d.stderr, helpText())
		return exitRefuse
	default:
		fmt.Fprintln(d.stderr, "error: invalid arguments")
		fmt.Fprint(d.stderr, helpText())
		return exitRefuse
	}
	// The managed command line is not a scratch start: no check below applies to
	// it (it has none of those flags), and runManaged does what the build does
	// with it.
	if cfg.managed != nil {
		return runManaged(*cfg.managed, d, out)
	}
	refuse := func(format string, args ...any) int {
		out.line("refused: "+format, args...)
		return exitRefuse
	}

	// Nothing the holder holds open may reach the agent.
	if err := ptyhost.CloseOnExecFrom(3); err != nil {
		return refuse("cannot mark the inherited descriptors close-on-exec: %v", err)
	}
	// Nor an ignored signal the agent needs.
	ignored, err := d.ignoredSignals()
	if err != nil {
		return refuse("cannot read which signals this process ignores: %v", err)
	}
	for _, s := range ignored {
		for _, need := range signalsNeeded {
			if s == need {
				return refuse("this process ignores %s (%d), which the agent needs: start the holder with the default signal handling", signalName(s), int(s))
			}
		}
	}
	var local holderMode
	if cfg.local != "" {
		var code int
		if local, code = loadLocal(&cfg, d, out); local == nil {
			return code
		}
	} else if err := checkGiven(cfg, d.procRoot); err != nil {
		return refuse("%v", err)
	}
	ticks, err := selfStartTicks()
	if err != nil {
		return refuse("cannot read this process's start time: %v", err)
	}
	// The build of the executable that runs, never of the path argv[0]
	// names: holder.json and the event log's start event record it, and a
	// launcher compares it with the build it expects.
	readBuild := d.build
	if readBuild == nil {
		readBuild = func() (buildid.Identity, error) { return buildid.OfProcess(os.Getpid()) }
	}
	build, err := readBuild()
	if err != nil {
		return refuse("cannot read this holder's own build identity: %v", err)
	}

	// The refusals of the mode that write nothing (canary mode reads its
	// inputs and looks at the roots and paths) come before the role lock is
	// taken, so that a refused command line opens and creates nothing.
	vetted, code := vetMode(cfg, d, out)
	if code != exitOK {
		return code
	}

	// From here on the stop signals end the agent, and SIGHUP changes
	// nothing: the holder outlives its starter's terminal. One that comes
	// before the agent starts is acted on just before it would (below).
	sigc, stopSignals := d.signals()
	defer stopSignals()

	// The role lock is taken once, here, before anything else is opened or
	// written, and kept until the holder ends: a second holder for a held role is
	// refused having changed nothing, and two that start together cannot both
	// write the state file (the lead-hosting design, section 1.6). The lock
	// belongs to session.Start from the call on.
	if d.beforeRoleLock != nil {
		d.beforeRoleLock()
	}
	lock, err := session.TakeRoleLock(cfg.roleLock)
	if errors.Is(err, session.ErrRoleLocked) {
		if cfg.local != "" {
			out.line("refused: the agent %q runs already", cfg.local)
		} else {
			out.line("refused: the role is already held by another holder (--role-lock is locked)")
		}
		return exitLocked
	} else if err != nil {
		// The error names the path; its cause (an errno) does not.
		reason := "it is not a regular file of this user"
		if cause := errors.Unwrap(err); cause != nil {
			reason = cause.Error()
		}
		return refuse("--role-lock cannot be taken as the role lock: %s", reason)
	}
	defer func() {
		if lock != nil {
			lock.Close()
		}
	}()
	// The lock belongs to the open file description, so a duplicate of the
	// descriptor holds it as well: the session closes its own when it is
	// closed, and this one stays until the holder ends, after the service
	// and the event log are closed (a deferred call runs after those below,
	// which are deferred later). A next holder then cannot take the role while
	// this one still has the log open (the lead-hosting design, section 1.6).
	// It is close-on-exec, so that the agent never has it.
	keep, err := unix.FcntlInt(lock.Fd(), unix.F_DUPFD_CLOEXEC, 3)
	if err != nil {
		return refuse("cannot duplicate the role lock descriptor: %v", err)
	}
	defer unix.Close(keep)
	defer func() {
		if d.beforeLockRelease != nil {
			d.beforeLockRelease()
		}
	}()

	// The mode of the command line. Canary mode makes its system here, with
	// the role lock held and before anything else is opened or written.
	mode := local
	if mode == nil {
		if mode, code = selectMode(vetted, cfg, d, out, keep); mode == nil {
			return code
		}
	}

	log, err := eventlog.Open(cfg.stateDir, eventlog.Options{Clock: d.now})
	if err != nil {
		return refuse("cannot open the event log in the state folder: %v", err)
	}
	defer log.Close()

	// A final record of an earlier epoch is moved aside first, so that
	// final.json never says "ended" for the agent that is about to run.
	if err := retireFinalRecord(cfg.stateDir); err != nil {
		return refuse("cannot move the final record of an earlier epoch aside: %v", err)
	}
	// The state file is written before the agent starts (design 1.1).
	st := stateFile{
		Version: stateFileVersion, Role: cfg.role, Epoch: cfg.epoch, LaunchIntent: cfg.launchIntent,
		Runtime: cfg.runtime, RuntimeVersion: cfg.runtimeVersion, ProfileDigest: cfg.profileDigest,
		Tree: cfg.tree, Pid: os.Getpid(), PidStartTicks: ticks, Started: d.now().UTC(),
		Cols: cfg.cols, Rows: cfg.rows, Agent: cfg.argv[0], Build: build,
	}
	mode.state(&st)
	if err := writeStateFile(cfg.stateDir, st); err != nil {
		return refuse("cannot write the state file in the state folder: %v", err)
	}

	scfg := session.Config{
		Role: cfg.role, Epoch: strconv.FormatUint(cfg.epoch, 10), Build: build.Token(),
		Argv: cfg.argv, Env: cfg.env, Dir: cfg.tree, Cols: cfg.cols, Rows: cfg.rows,
		RoleLock: cfg.roleLock, HeldRoleLock: lock, StateDir: cfg.stateDir, Log: log,
	}
	if d.tweakSession != nil {
		d.tweakSession(&scfg)
	}
	// A stop signal that came during start-up ends the holder here,
	// before the agent exists: there is nothing to stop and nothing to record
	// but the refusal, and the state file, which names a holder that is going,
	// is removed. SIGHUP and SIGPIPE change nothing.
	if s := stopSignalPending(sigc); s != nil {
		_ = log.Append(eventlog.KindHolder, eventlog.EventRefusal, eventlog.Fields{Role: cfg.role, Epoch: strconv.FormatUint(cfg.epoch, 10), Reason: "signal-before-start"})
		if err := removeStateFile(cfg.stateDir); err != nil {
			out.line("cannot remove the state file: %v", err)
		}
		out.line("stopped by %s before the agent was started", signalName(*s))
		return exitRefuse
	}
	// The mode's start owns the lock now, whether it succeeds or not.
	lock = nil
	sess, code := mode.start(startContext{cfg: cfg, d: d, out: out, log: log, sigc: sigc, scfg: scfg, st: st, keep: keep})
	if sess == nil {
		return code
	}
	// Deferred first, so that it runs last: once the session is closed, on
	// every path from here.
	defer mode.finish()
	defer sess.Close()

	vcfg := serve.Config{
		Session: sess, Dir: cfg.runtimeDir, Lead: cfg.role, Epoch: cfg.epoch,
		Runtime: cfg.runtime, RuntimeVersion: cfg.runtimeVersion, Log: log, DaemonLock: cfg.daemonLock,
		Now: d.now, PackIdentities: registeredIdentities,
	}
	mode.serve(sess, &vcfg)
	if d.tweakServe != nil {
		d.tweakServe(&vcfg)
	}
	srv, err := serve.New(vcfg)
	if err != nil {
		out.line("cannot start the attach and control service: %v (%s)", err, staleStateNote)
		return exitFail
	}
	defer srv.Close()
	mode.listenersReady()
	served := make(chan error, 1)
	go func() { served <- srv.Serve() }()
	out.line("ready: role %q epoch %d, agent pid %d, sockets in the runtime folder", cfg.role, cfg.epoch, sess.Pid())

	// Run until the session is over, whoever ends it.
	var stopOnce sync.Once
	var serveErr error
wait:
	for {
		select {
		case s := <-sigc:
			if isStopSignal(s) {
				// Stop returns when the tree is gone; the lifetime path then
				// writes the final record and the service sends the Exit.
				stopOnce.Do(func() {
					sg, _ := s.(syscall.Signal)
					out.line("stopping the agent (%s)", signalName(sg))
					go sess.Stop()
				})
			}
			// SIGHUP and SIGPIPE change nothing.
		case serveErr = <-served:
			break wait
		}
	}

	// The service returned: the session is over, or the service failed. Close
	// stops an agent that still runs, waits for the final record and releases
	// the role lock.
	sess.Close()
	_, finalErr := sess.Final()
	return servedOutcome(out, serveErr, finalErr, log.Sync())
}

// checkGiven refuses a terminal and folders of the command line that a scratch
// or canary agent must not run with. Local mode makes neither check here: its
// system call filter refuses TIOCSTI whatever the sysctl says, which each start
// proves from inside, and package localagent judges its folders.
func checkGiven(cfg config, procRoot string) error {
	// The kernel must not let a process push bytes into its own terminal's
	// input (design 1.1).
	if enabled, known := ptyhost.LegacyTIOCSTI(procRoot); enabled {
		if known {
			return errors.New("dev.tty.legacy_tiocsti is 1: a process on a terminal could push input into it; set it to 0")
		}
		return errors.New("dev.tty.legacy_tiocsti cannot be read as 0 or 1, so the TIOCSTI ioctl cannot be shown to be off")
	}
	// A refusal names the flag, never the path it was given: the path is the
	// caller's own, and the journal that takes stderr has no need of it.
	for _, f := range []struct{ flag, path string }{{"--state-dir", cfg.stateDir}, {"--runtime-dir", cfg.runtimeDir}} {
		if err := checkPrivateDir(f.path); err != nil {
			return fmt.Errorf("%s %w (it must be a real directory of this user with mode 0700)", f.flag, err)
		}
	}
	if fi, err := os.Stat(cfg.tree); err != nil || !fi.IsDir() {
		return errors.New("--tree is not a directory")
	}
	return nil
}

// servedOutcome includes the scratch, canary and local holder's last log sync,
// which can fail independently of the session's own sync.
func servedOutcome(out holderOut, serveErr, finalErr, syncErr error) int {
	code := exitOK
	if serveErr != nil {
		out.line("the attach and control service ended with an error")
		code = exitFail
	}
	return evidenceOutcome(out, code, finalErr, syncErr)
}

// A sync can fail after final.json is visible. Neither the error (which
// may name private paths) nor file visibility tells us what survived.
func evidenceOutcome(out holderOut, code int, finalErr, syncErr error) int {
	if finalErr == nil && syncErr == nil {
		return code
	}
	out.line("cannot confirm that the final record and event log are durable")
	if code == exitOK {
		return exitFail
	}
	return code
}

// stopSignalPending takes every signal that is waiting in sigc and returns the
// first one that ends the holder (see stopSignals), or nil.
func stopSignalPending(sigc <-chan os.Signal) *syscall.Signal {
	var stop *syscall.Signal
	for {
		select {
		case s := <-sigc:
			if sg, ok := s.(syscall.Signal); ok && isStopSignal(sg) && stop == nil {
				stop = &sg
			}
		default:
			return stop
		}
	}
}

// startReason is why the session could not start, as far as the operating
// system says: the errno's text (no such file or directory, permission denied)
// and nothing of the paths in the error.
func startReason(err error) string {
	var errno syscall.Errno
	if errors.As(err, &errno) {
		return errno.Error()
	}
	return "the session did not start"
}

func signalName(s syscall.Signal) string {
	switch s {
	case syscall.SIGHUP:
		return "SIGHUP"
	case syscall.SIGINT:
		return "SIGINT"
	case syscall.SIGQUIT:
		return "SIGQUIT"
	case syscall.SIGPIPE:
		return "SIGPIPE"
	case syscall.SIGTERM:
		return "SIGTERM"
	case syscall.SIGUSR1:
		return "SIGUSR1"
	case syscall.SIGUSR2:
		return "SIGUSR2"
	}
	return "signal " + strconv.Itoa(int(s))
}
