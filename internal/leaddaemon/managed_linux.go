package leaddaemon

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"ataniq/internal/approval/controlcard"
	"ataniq/internal/assignment"
	"ataniq/internal/clientapi"
	"ataniq/internal/deskcontrol"
	"ataniq/internal/homeclient"
	"ataniq/internal/instanceid"
	"ataniq/internal/launcher/client"
	"ataniq/internal/leadholder/wire"
	"ataniq/internal/leadlifecycle"
	"ataniq/internal/leadlock"
	"ataniq/internal/leadregistry"
	"ataniq/internal/leadrole"
	"ataniq/internal/leadunit"
	"ataniq/internal/peercred"
	"ataniq/internal/pidfd"
)

// This file is the managed daemon (N6 4.2 and 4.3): RunManaged composes the
// serve check, the daemon socket, the restart judgement of owed outcomes and
// the start path up to the drive seam, which stays empty in this build, and
// the launch check loop; the other listeners follow. Only the dev launch build of the command calls it (the release
// build refuses run --managed with managed-not-ready before it reads a file).
//
// What it serves. The daemon socket in the runtime folder answers hello and
// status and nothing else: no extension, no owner and no control operation.
// The desk, the root admin socket and the seat gate are not composed yet.
//
// What it leaves empty, so that each refuses. No systemd user manager is built
// (S6) and NewManager and ServeHook must be nil. The home client's unit
// inspector and witness verifier are nil (daemon-witness-verify is their row):
// every caught-up record counts as used and is inhibited, and every view is
// stale, so every start is refused witness-stale. The drive, the planner and
// the per-launch secret are nil (managed_starter_linux.go). Nothing here starts
// a unit: the only launcher calls of this composition are the restart
// judgement's consumed-name queries and the managed reconcile's inspections of
// open entries.

// The bounds of the launch check loop (N6 4.3).
const (
	managedRetryMin     = time.Second
	managedRetryMax     = 60 * time.Second
	managedRefreshEvery = 60 * time.Second
)

// ManagedConfig is what [RunManaged] needs: the daemon's [Config] and the
// managed values the command computed from the managed configuration and the
// build's layout. The ports a test replaces are nil in production.
type ManagedConfig struct {
	Config

	// Instance is the daemon's instance, the state root's.
	Instance instanceid.Identity
	// Pins are the registry's home pins; the composition fills BootID.
	Pins leadregistry.HomePins
	// Home is the home client's configuration minus what the composition
	// fills: Registry, Notices, Consumed and BootID. Units and Witness stay
	// nil. Home.Activation is the daemon's own local reading of the
	// activation record (S4), never a refusal here.
	Home homeclient.Config
	// Launcher is the launcher client's configuration: the dial of the
	// layout's broker socket and the peer reader. Required: Dial.
	Launcher client.Config

	// The ports a test replaces; nil is the production one.
	OpenRegistry func(dir string, opts leadregistry.Options, pins leadregistry.HomePins) (*leadregistry.Registry, error)

	// Starts, when set, is bound to the composed starter and planner, for a
	// service the command made before RunManaged (the dev request).
	Starts *StartPort
	// Drive, Plan and Secret are the seams of managed_starter_linux.go, nil
	// in this build.
	Drive  func(ctx context.Context, g StartGrant, rechecks StartRechecks) error
	Plan   func(project, role string) (StartPlan, error)
	Secret func(launch wire.LaunchID) ([]byte, bool)

	// The test seams: a trace of the composition's steps, the composed
	// daemon and the shutdown's steps.
	trace    func(string)
	composed func(*managedDaemon)
	stopped  func(string)
}

// StartDecision is the decision member a start card's approval rests on
// (controlcard.Decision), named here so that the command's dev adapter of the
// dev request's start port can name it without importing internal/approval,
// which the command's own import guard refuses.
type StartDecision = controlcard.Decision

// StartPort is a service's way to the composed starter and planner when the
// service is made before [RunManaged] (the dev request's adapters). Until
// RunManaged binds it, and after it returns, a start is refused
// start-not-built and a plan is ErrStartPlanNotBuilt.
type StartPort struct {
	mu      sync.Mutex
	starter *ManagedStarter
	planner managedPlanner
}

func (p *StartPort) bind(s *ManagedStarter, planner managedPlanner) {
	p.mu.Lock()
	p.starter, p.planner = s, planner
	p.mu.Unlock()
}

// Begin hands a decided start to the composed starter.
func (p *StartPort) Begin(g StartGrant) error {
	p.mu.Lock()
	s := p.starter
	p.mu.Unlock()
	if s == nil {
		return &startRefusal{code: startNotBuilt}
	}
	return s.Begin(g)
}

// PlanStart asks the composed planner.
func (p *StartPort) PlanStart(project, role string) (StartPlan, error) {
	p.mu.Lock()
	planner := p.planner
	p.mu.Unlock()
	return planner.PlanStart(project, role)
}

// managedDaemon is one run of [RunManaged].
type managedDaemon struct {
	daemon
	cfg ManagedConfig
	// banner is the daemon's own copy of the dev launch banner.
	banner *clientapi.DevLaunch

	reg     *leadregistry.Registry
	home    *homeclient.Client
	launch  *client.Client
	ctl     *leadlifecycle.Controller
	judge   *restartJudge
	notices *managedNotices
	starter *ManagedStarter
	late    *lateConsumed
}

func (m *managedDaemon) trace(s string) {
	if m.cfg.trace != nil {
		m.cfg.trace(s)
	}
}

func (m *managedDaemon) stopped(s string) {
	if m.cfg.stopped != nil {
		m.cfg.stopped(s)
	}
}

// RunManaged is the managed daemon: the steps of N6 4.2 in the order of the
// package documentation's Run, each with its [Step] name, then serving until
// the signal source or ctx ends it, then the shutdown. It returns nil after a
// clean shutdown and a [StartupError] when a step failed. The registry's
// content refuses a start only at [StepRegistry] (a registry of version 1 or
// 2, one that does not replay, or a serve check that fails, exit 14); a
// listener, the activation, the home and the launcher never do.
func RunManaged(ctx context.Context, cfg ManagedConfig) error {
	// The banner is copied once, here, as Run copies it: a caller that
	// changes its value after the start changes nothing served.
	m := &managedDaemon{daemon: daemon{Config: cfg.Config, log: cfg.Log}, cfg: cfg, banner: cfg.DevLaunch.Clone()}
	if m.log == nil {
		m.log = io.Discard
	}
	if m.Clock == nil {
		m.Clock = leadunit.SystemClock{}
	}
	if m.EUID == nil {
		m.EUID = os.Geteuid
	}
	if m.BootID == nil {
		m.BootID = pidfd.BootID
	}
	if m.Version == "" {
		m.Version = DefaultVersion
	}
	if m.ReconcileTimeout <= 0 {
		m.ReconcileTimeout = DefaultReconcileTimeout
	}
	if m.ShutdownGrace <= 0 {
		m.ShutdownGrace = DefaultShutdownGrace
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	if m.Signals != nil {
		go func() {
			select {
			case <-m.Signals:
				cancel()
			case <-ctx.Done():
			}
		}()
	}
	return m.run(ctx)
}

func (m *managedDaemon) checkConfig() error {
	c := m.cfg
	switch {
	case m.EUID() == 0:
		return fail(StepConfig, "refusing to run as root")
	case !cleanAbs(m.StateDir):
		return fail(StepConfig, "the state folder %q is not a clean absolute path", m.StateDir)
	case !cleanAbs(m.RuntimeDir):
		return fail(StepConfig, "the runtime folder %q is not a clean absolute path", m.RuntimeDir)
	case m.NewManager != nil:
		return fail(StepConfig, "a managed daemon builds no systemd user manager (N6 S6): NewManager must be nil")
	case m.ServeHook != nil:
		return fail(StepConfig, "a managed daemon takes no serve hook: its socket answers hello and status only")
	case c.Instance.Authority == "" || c.Instance.Incarnation == "":
		return fail(StepConfig, "no instance")
	case len(c.Pins.Key) == 0 || c.Pins.LedgerID == "" || c.Pins.LaunchLogID == "":
		return fail(StepConfig, "no home pins")
	case c.Launcher.Dial == nil:
		return fail(StepConfig, "no dial of the launcher's broker socket")
	}
	if m.banner != nil {
		if err := m.banner.Validate(); err != nil {
			return fail(StepConfig, "%s", err)
		}
	}
	return nil
}

// run takes the steps. ctx ends the daemon.
func (m *managedDaemon) run(ctx context.Context) error {
	abandoned := false

	m.step(StepConfig)
	if err := m.checkConfig(); err != nil {
		return err
	}
	if ctx.Err() != nil {
		return nil
	}

	m.step(StepState)
	if err := ensureStateDir(m.StateDir); err != nil {
		return &StartupError{Step: StepState, Err: err}
	}
	if ctx.Err() != nil {
		return nil
	}

	m.step(StepLock)
	lock, err := leadlock.Acquire(leadlock.DaemonPath(m.StateDir))
	if err != nil {
		if errors.Is(err, leadlock.ErrHeld{}) {
			return &StartupError{Step: StepLock, Err: fmt.Errorf("%w: %w", errLockHeld, err)}
		}
		return &StartupError{Step: StepLock, Err: err}
	}
	defer func() {
		if !abandoned {
			if err := lock.Release(); err != nil {
				m.logf("release the daemon lock: %v", err)
			}
			m.stopped("lock")
		}
	}()
	startedAt := m.Clock.Now()
	if ctx.Err() != nil {
		return nil
	}

	m.step(StepSocketLock)
	if err := ensureRuntimeDir(m.RuntimeDir); err != nil {
		return &StartupError{Step: StepSocketLock, Err: err}
	}
	sockLock, err := leadlock.Acquire(SocketLockPath(m.RuntimeDir))
	if err != nil {
		if errors.Is(err, leadlock.ErrHeld{}) {
			return &StartupError{Step: StepSocketLock, Err: fmt.Errorf("another daemon serves the runtime folder %s (the pid in the lock is a hint, not proof): %w", m.RuntimeDir, err)}
		}
		return &StartupError{Step: StepSocketLock, Err: err}
	}
	defer func() {
		if !abandoned {
			if err := sockLock.Release(); err != nil {
				m.logf("release the socket lock: %v", err)
			}
			m.stopped("socket-lock")
		}
	}()
	if ctx.Err() != nil {
		return nil
	}

	m.step(StepRegistry)
	boot, err := m.BootID()
	if err != nil {
		return &StartupError{Step: StepRegistry, Err: fmt.Errorf("read the boot identity: %w", err)}
	}
	if err := m.openRegistry(ctx, boot); err != nil {
		return err
	}
	defer func() {
		if !abandoned {
			m.home.Close()
			if err := m.reg.Close(); err != nil {
				m.logf("close the registry: %v", err)
			}
			m.stopped("registry")
		}
	}()
	if ctx.Err() != nil {
		return nil
	}

	m.step(StepManager)
	if err := m.buildManager(); err != nil {
		return err
	}
	if ctx.Err() != nil {
		return nil
	}

	m.step(StepReconcile)
	completed, err := m.reconcile(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return nil
		}
		return err
	}
	info := daemonInfo{pid: os.Getpid(), startedAt: startedAt, bootID: boot, completed: completed, at: m.Clock.Now()}
	if ctx.Err() != nil {
		return nil
	}

	m.step(StepStaleSocket)
	removed, err := clientapi.RemoveStale(m.RuntimeDir)
	if err != nil {
		return &StartupError{Step: StepStaleSocket, Err: err}
	}
	if removed {
		m.logf("removed a stale socket in %s", m.RuntimeDir)
	}
	if ctx.Err() != nil {
		return nil
	}

	m.step(StepSocket)
	l, socket, err := clientapi.Listen(m.RuntimeDir)
	if err != nil {
		return &StartupError{Step: StepSocket, Err: err}
	}
	m.trace("daemon-socket")
	m.logf("listening on %s", socket)

	serveCtx, serveCancel := context.WithCancel(ctx)
	defer serveCancel()
	m.compose(serveCtx)
	if m.cfg.composed != nil {
		m.cfg.composed(m)
	}
	m.trace("ready")
	if m.Ready != nil {
		m.Ready(socket)
	}

	m.step(StepServe)
	done := make(chan error, 1)
	go func() {
		done <- clientapi.Serve(serveCtx, l, &handler{reg: m.reg, version: m.Version, info: info, devLaunch: m.banner.Clone()}, m.Server)
	}()
	loopCtx, loopCancel := context.WithCancel(serveCtx)
	loopDone := make(chan struct{})
	go func() {
		defer close(loopDone)
		m.loop(loopCtx)
	}()

	var serveErr error
	select {
	case <-ctx.Done():
	case err := <-done:
		if ctx.Err() == nil {
			if err == nil {
				err = errors.New("the server returned with no error before it was asked to stop")
			}
			serveErr = &StartupError{Step: StepServe, Err: err}
		}
		done <- err
	}
	m.step(StepShutdown)
	if !m.stopLoop(loopCancel, loopDone) {
		abandoned = true
	}
	serveCancel()
	if !m.awaitServe(done) {
		abandoned = true
		serveErr = &StartupError{Step: StepShutdown, Err: fmt.Errorf(
			"the server did not stop within %s; its goroutine and the connections it holds may still be running, the registry is left open and the daemon lock held, the socket lock too, and all end with this process",
			m.ShutdownGrace)}
	} else {
		m.stopped("socket")
	}
	if abandoned && serveErr == nil {
		serveErr = &StartupError{Step: StepShutdown, Err: fmt.Errorf(
			"the launch check did not stop within %s; the registry is left open and the daemon lock held, the socket lock too, and all end with this process", m.ShutdownGrace)}
	}
	if s := m.cfg.Starts; s != nil {
		s.bind(nil, managedPlanner{})
	}
	return serveErr
}

// openRegistry opens the managed registry, makes the home client over it and
// runs the serve check: every refusal is exit 14.
func (m *managedDaemon) openRegistry(ctx context.Context, boot string) error {
	pins := m.cfg.Pins
	pins.BootID = boot
	open := m.cfg.OpenRegistry
	if open == nil {
		open = leadregistry.OpenManaged
	}
	reg, err := open(filepath.Join(m.StateDir, RegistryDirName), leadregistry.Options{Now: m.Clock.Now}, pins)
	m.trace("registry")
	if err != nil {
		switch {
		case errors.Is(err, leadregistry.ErrCrossMode):
			return &StartupError{Step: StepRegistry, Err: fmt.Errorf("the registry is not a managed one (version 3): %w", err)}
		case errors.Is(err, leadregistry.ErrCorrupt):
			return &StartupError{Step: StepRegistry, Err: fmt.Errorf("the registry is corrupt and nothing was repaired: %w", err)}
		}
		return &StartupError{Step: StepRegistry, Err: err}
	}
	m.reg = reg
	m.notices = &managedNotices{logf: m.logf, now: m.Clock.Now}
	hc := m.cfg.Home
	hc.Registry = newManagedRegistry(reg, m.cfg.Instance.Binding, pins)
	hc.Notices = m.notices
	hc.BootID = boot
	m.late = &lateConsumed{}
	hc.Consumed = m.late
	hc.Units, hc.Witness = nil, nil
	home, err := homeclient.New(hc)
	if err != nil {
		reg.Close()
		return &StartupError{Step: StepRegistry, Err: fmt.Errorf("the home client: %w", err)}
	}
	m.trace("home-client")
	m.home = home
	err = home.ServeCheck(ctx)
	m.trace("serve-check")
	if err != nil {
		home.Close()
		reg.Close()
		if ctx.Err() != nil {
			return nil
		}
		return &StartupError{Step: StepRegistry, Err: fmt.Errorf("the serve check refused the registry: %s", SafeText(err.Error()))}
	}
	return nil
}

// lateConsumed is the home client's consumed-name port, bound to the launcher
// client once it is made (StepManager, before anything asks it).
type lateConsumed struct {
	q atomic.Pointer[consumedQuery]
}

func (l *lateConsumed) Consumed(ctx context.Context, holderUnit string) (bool, error) {
	q := l.q.Load()
	if q == nil {
		return true, errors.New("leaddaemon: the launcher client is not made yet")
	}
	return q.Consumed(ctx, holderUnit)
}

// buildManager makes the launcher client and the controller. No unit manager
// is built and Config.NewManager is never called; an unreachable launcher is
// no refusal.
func (m *managedDaemon) buildManager() error {
	lc := m.cfg.Launcher
	if lc.Peers == nil {
		lc.Peers = peercred.New()
	}
	c, err := client.New(lc)
	if err != nil {
		return &StartupError{Step: StepManager, Err: fmt.Errorf("the launcher client: %w", err)}
	}
	m.trace("launcher-client")
	m.launch = c
	q := consumedQuery{c}
	m.late.q.Store(&q)
	ctl, err := managedController(m.reg, launcherFuncs(c), m.home, refusePreflight{}, m.Clock)
	if err != nil {
		return &StartupError{Step: StepManager, Err: fmt.Errorf("build the lifecycle controller: %w", err)}
	}
	m.ctl = ctl
	m.judge = &restartJudge{reg: m.reg, launcher: q, notices: m.notices, logf: m.logf}
	return nil
}

// launcherFuncs is the controller's launcher seam over the launcher client: a
// handle per signed record (which makes no call) and the consumed query.
func launcherFuncs(c *client.Client) leadlifecycle.LauncherFuncs {
	return leadlifecycle.LauncherFuncs{
		LaunchFunc: func(binding []byte) (leadlifecycle.LaunchUnits, error) {
			l, err := c.Launch(binding)
			if err != nil {
				return nil, err
			}
			return l, nil
		},
		ConsumedFunc: func(ctx context.Context, name string) (bool, bool, string, error) {
			got, err := c.Consumed(ctx, name)
			return got.Consumed, got.Sent, got.Closed, err
		},
	}
}

// managedController is the controller of the managed registry: the launcher
// seam, the home client, the preflight given (the composition's refuses every
// start) and no holder command.
func managedController(reg *leadregistry.Registry, launcher leadlifecycle.Launcher, home leadlifecycle.Home, pre leadlifecycle.Preflight, clock leadunit.Clock) (*leadlifecycle.Controller, error) {
	return leadlifecycle.New(leadlifecycle.Options{
		Registry: reg, Launcher: launcher, Home: home, Clock: clock,
		Preflight: pre, Holder: refuseHolder{},
	})
}

// reconcile is the managed reconcile (report only) and the first restart
// judgement. A registry error is exit 16; a launcher error is not.
func (m *managedDaemon) reconcile(ctx context.Context) (bool, error) {
	rctx, rcancel := context.WithTimeout(ctx, m.ReconcileTimeout)
	defer rcancel()
	rep, err := m.ctl.Reconcile(rctx)
	m.trace("reconcile")
	completed := true
	switch {
	case err != nil && ctx.Err() != nil:
		return false, err
	case err != nil && !errors.Is(err, context.DeadlineExceeded):
		return false, &StartupError{Step: StepReconcile, Err: err}
	case err != nil || rctx.Err() != nil:
		completed = false
		m.logf("the reconcile did not finish within %s; it is shown as not completed", m.ReconcileTimeout)
	}
	for _, r := range rep.Roles {
		if r.Action == leadlifecycle.ActionUnavailable {
			completed = false
			m.logf("the launcher did not answer for %s; the reconcile is shown as not completed", r.Role)
		}
	}
	if rec := m.reg.Recovery(); rec.Cut() {
		completed = false
		m.logf("the registry journal was cut when it was opened (%d line(s), %d byte(s)) and the cut is not acknowledged; the reconcile is shown as not completed", rec.Lines, rec.Bytes)
	}
	err = m.judge.first(ctx)
	m.trace("restart")
	if err != nil {
		if ctx.Err() != nil {
			return false, err
		}
		return false, &StartupError{Step: StepReconcile, Err: err}
	}
	return completed, nil
}

// stopLaunch is the controller's managed stop of an exact launch, the record
// taken from the home client's verified view: no home call, no live read and
// no admission (N1 2.4). No desk operation calls it in this build;
// managed-control-ops does.
func (m *managedDaemon) stopLaunch(ctx context.Context, key assignment.Key, role leadrole.Role, id assignment.LaunchID) (leadregistry.Entry, error) {
	if _, err := m.home.StopRecord(key, role.String(), id); err != nil {
		return leadregistry.Entry{}, err
	}
	return m.ctl.StopLaunch(ctx, role, id)
}

// compose makes the starter and binds it: no desk, admin socket or seat
// gate is composed yet.
func (m *managedDaemon) compose(ctx context.Context) {
	m.starter = &ManagedStarter{desk: noDesk{}, reg: m.reg, drive: m.cfg.Drive, ctx: ctx, logf: m.logf}
	if s := m.cfg.Starts; s != nil {
		s.bind(m.starter, managedPlanner{plan: m.cfg.Plan})
	}
}

// noDesk is the starter's desk while there is none: no principal has a
// window.
type noDesk struct{}

func (noDesk) State(deskcontrol.Principal) deskcontrol.State { return deskcontrol.State{} }

func (noDesk) RecheckStart(deskcontrol.Admission) error {
	return &deskcontrol.RecheckError{Reason: deskcontrol.RecheckWindowClosed}
}

// stopLoop stops the launch check loop and reports whether it ended within
// the grace.
func (m *managedDaemon) stopLoop(cancel context.CancelFunc, done chan struct{}) bool {
	cancel()
	t := time.NewTimer(m.ShutdownGrace)
	defer t.Stop()
	select {
	case <-done:
		m.stopped("loop")
		return true
	case <-t.C:
		return false
	}
}

// loop is the launch check loop (N6 4.3), from Ready until the daemon stops:
// LaunchCheck, and on a failure a wait on the clock from 1 s doubling to
// 60 s before the next; on a success Refresh every 60 s, and back to
// LaunchCheck when a refresh fails (the home connection dropped). Each round
// first judges the owed outcomes still left. A stop never waits for it.
func (m *managedDaemon) loop(ctx context.Context) {
	wait := managedRetryMin
	last := ""
	for ctx.Err() == nil {
		m.judgeRound(ctx)
		m.trace("launch-check")
		if err := m.home.LaunchCheck(ctx); err != nil {
			if ctx.Err() != nil {
				return
			}
			if code := homeCode(err); code != last {
				last = code
				m.logf("home: the launch check failed (%s); it is tried again, from %s apart up to %s", code, managedRetryMin, managedRetryMax)
			}
			if m.Clock.Sleep(ctx, wait) != nil {
				return
			}
			wait = min(wait*2, managedRetryMax)
			continue
		}
		if last != "" || wait == managedRetryMin {
			m.logf("home: the launch check passed")
		}
		last, wait = "", managedRetryMin
		for {
			if m.Clock.Sleep(ctx, managedRefreshEvery) != nil {
				return
			}
			m.judgeRound(ctx)
			if err := m.home.Refresh(ctx); err != nil {
				if ctx.Err() != nil {
					return
				}
				last = homeCode(err)
				m.logf("home: the refresh failed (%s); the launch check runs again", last)
				break
			}
		}
	}
}

// judgeRound judges the owed outcomes still left.
func (m *managedDaemon) judgeRound(ctx context.Context) {
	if !m.judge.left() {
		return
	}
	if err := m.judge.again(ctx); err != nil && ctx.Err() == nil {
		m.logf("%s", SafeText(err.Error()))
	}
}

// homeCode is the home client's refusal word of err, a closed list.
func homeCode(err error) string {
	var e *homeclient.Error
	if errors.As(err, &e) {
		return SafeText(e.Reason)
	}
	return "error"
}
