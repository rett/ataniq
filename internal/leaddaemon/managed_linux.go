package leaddaemon

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"ataniq/internal/approval/controlcard"
	"ataniq/internal/approval/ownerwire"
	"ataniq/internal/approval/seatauth"
	"ataniq/internal/approval/seatkeys"
	"ataniq/internal/assignment"
	"ataniq/internal/clientapi"
	"ataniq/internal/deskcontrol"
	"ataniq/internal/homeclient"
	"ataniq/internal/homegate"
	"ataniq/internal/instanceid"
	"ataniq/internal/launcher/client"
	"ataniq/internal/leadlifecycle"
	"ataniq/internal/leadlock"
	"ataniq/internal/leadregistry"
	"ataniq/internal/leadrole"
	"ataniq/internal/leadunit"
	"ataniq/internal/managedprovision"
	"ataniq/internal/peercred"
	"ataniq/internal/pidfd"
	"ataniq/internal/seatgate"

	"golang.org/x/sys/unix"
)

// This file is the managed daemon (N6 4.2 and 4.3): RunManaged composes the
// serve check, the listeners, the launch check loop, the restart judgement of
// owed outcomes and the start path with its drive. Only the dev launch build of the command calls it (the release
// build refuses run --managed with managed-not-ready before it reads a file).
//
// What it serves. The daemon socket in the runtime folder answers hello and
// status and nothing else: no extension, no owner and no control operation.
// The inherited desk socket serves the directory, view relay and lead controls.
// The root admin socket (inherited, never made) serves the admin service.
// The seat gate serves the gate's pairing and
// login and the control cards. A listener that cannot be taken is off, logged,
// and the daemon serves without it.
//
// What it composes of the home client: the command's witness verifier of the
// config's witness pin (nil in a test that sets none: every view is then
// stale), and the launcher client's unit inspector, bound at the manager step,
// which adds the launcher's inspect calls to the launch check: a caught-up
// record whose units are absent and whose name was never consumed is settled
// abandoned, never-sent (N1 C6).
//
// What it leaves empty, so that each refuses. No systemd user manager is built
// (S6) and NewManager and ServeHook must be nil. The view's per-launch
// secret is nil (managed_starter_linux.go), so every view ends no-launch; the
// planner is made from the layout's inputs folder and refuses, before it
// reads, in every build but the dev launch build (managed_plan_linux.go). With
// the layout's instance run folder the drive of a granted start is composed
// (managed_start_linux.go), with its secret draw in the launcher seam and the
// closing set. The dev launch build's lifecycle preflight checks a start
// (devlaunch_preflight_linux.go). Every other build's refuses every start.
// No roster replica exists: with the roster anchor present the gate is off.
// Nothing here starts a unit but the drive, under a seat's approved grant.

// The bounds of the launch check loop (N6 4.3).
const (
	managedRetryMin     = time.Second
	managedRetryMax     = 60 * time.Second
	managedRefreshEvery = 60 * time.Second
)

// deskViewWrite is how long a desk may leave one line of a view unread. A desk
// reads nothing while its renderer starts, for which it allows 15 seconds, so
// the general write limit of 5 seconds would lose a view that starts slowly.
//
// The relay reads nothing from the holder while a line waits, and the holder
// removes a viewer that takes nothing of a 16 KiB chunk for 30 seconds. One line
// stays within that. A holder frame can be many lines (a snapshot is up to
// 19 MiB, a line carries at most 512 KiB), so a desk that is slow on several
// lines in a row can still lose its view to the holder. So can one whose lead
// writes much meanwhile: the holder removes a viewer whose queue of 1 MiB
// overflows a second time within 10 seconds. The longer limit helps with a lead
// that writes little.
const deskViewWrite = 20 * time.Second

// managedKeysFile is the seat's key list in the gate's folder (seatkeys keeps
// its head beside it).
const managedKeysFile = "keys.log"

// ManagedConfig is what [RunManaged] needs: the daemon's [Config] and the
// managed values the command computed from the managed configuration and the
// build's layout. The ports a test replaces are nil in production.
type ManagedConfig struct {
	Config
	devExpiryConfig
	devHandoverConfig

	// Instance is the daemon's instance, the state root's.
	Instance instanceid.Identity
	// Pins are the registry's home pins; the composition fills BootID.
	Pins leadregistry.HomePins
	// Home is the home client's configuration minus what the composition
	// fills: Registry, Notices, Consumed, Units (the launcher client's unit
	// inspector, bound at the manager step) and BootID. Home.Witness is the
	// command's verifier of the config's witness pin, nil in a test that sets
	// none (every view is then stale). Home.Activation is the daemon's own
	// local reading of the activation record (S4), never a refusal here.
	Home homeclient.Config
	// Launcher is the launcher client's configuration: the dial of the
	// layout's broker socket and the peer reader. Required: Dial.
	Launcher client.Config
	// Desk is the desk listener's options: the desk map, the inherited
	// socket's path and groups and the service accounts. DeskOff is a fixed
	// reason the command found to leave the desk listener off (the service
	// accounts could not all be read); empty serves it.
	Desk    clientapi.DeskOptions
	DeskOff string
	// AdminSocket is the root admin socket's path; "" leaves it off.
	AdminSocket string
	// Seat is the seat gate's address and origin from the configuration; nil
	// leaves the gate and the control off.
	Seat *ManagedSeat
	// SeatPins is the root seat pin file and RosterAnchor the roster
	// anchor, the layout's. One trust source (N6 S8): with the anchor
	// present the gate is off and neither the origin, the pin file nor the
	// key list is read.
	SeatPins     string
	RosterAnchor string
	// GateDir is the gate's folder in the state folder (its identity and the
	// seat's key list) and ControlDir the control journal's. Only a fresh
	// installation may create these stores.
	GateDir    string
	ControlDir string
	// HomeName is the home's display name, which every card shows.
	HomeName string
	// Rand is the random source of the desk, the cards and the journal; nil
	// is crypto/rand.
	Rand io.Reader

	// The ports a test replaces; nil is the production one.
	OpenRegistry func(dir string, opts leadregistry.Options, pins leadregistry.HomePins) (*leadregistry.Registry, error)
	TakeDesk     func(h clientapi.ManagedHandler, mopts clientapi.ManagedOptions, opts clientapi.DeskOptions) (DeskServer, error)
	TakeAdmin    func(path string) (net.Listener, error)
	ReadSeatPins func(path string) ([]string, error)
	ServeGate    func(l *SeatGateListener, h seatgate.Handler, caps []string, serves string) (stop func(), err error)
	// AdminPeer reads the admin socket's peers and AdminGreet writes its
	// hello: nil is peercred.New and peercred.SendCredentials.
	AdminPeer  peercred.Reader
	AdminGreet func(net.Conn, []byte) error

	// Cards is the dev build's hook: it gets the desk and the host's desks,
	// and returns the desk and the desks the control cards are made with
	// (the root desk of the dev request added), and a function that attaches
	// its service once the cards and the admin service exist, before
	// anything serves. Nil in every release path.
	Cards func(desk ControlDesk, desks []ControlDeskName) (ControlDesk, []ControlDeskName, func(*ControlCards, *Admin) error)
	// Starts, when set, is bound to the composed starter and planner, for a
	// service the command made before RunManaged (the dev request).
	Starts *StartPort
	// SandboxInputs is the layout's root-owned folder of the managed inputs
	// files. When it is set and Plan is nil, the composition makes the start
	// planner over the registry, the home client, the directory and root's
	// files in this folder (managed_plan_linux.go); empty, a test wants none.
	SandboxInputs string
	// inputsRule replaces root ownership only in tests over a private tree.
	inputsRule *managedprovision.Rule
	// Drive and Plan replace the composed drive and the SandboxInputs planner
	// in tests. Only the composed drive provides launch secrets for views.
	Drive func(ctx context.Context, g StartGrant, rechecks StartRechecks) error
	Plan  func(project, role string) (StartPlan, error)
	// InstanceRun is the layout's run folder of the instances and DaemonGID
	// the daemon's group, which the dial of a holder's control socket needs.
	// The drive, its secret draw and the restart pass are composed only with
	// an InstanceRun; without one every approval ends start-not-built.
	InstanceRun string
	DaemonGID   int
	// KeyCheck is the dev build's check of keys, by their OpenSSH
	// fingerprints, against the production pins file: nil in every release
	// path. The command runs it on the home's, the witness's and the
	// instance's keys at start; seatTrust on the gate's key and the seat pins.
	KeyCheck func(keyIDs []string) error
	// RootRecheck is the dev request's recheck of the root desk's grant, run
	// at recheck (a) and (b): the dev build's, nil in the release path, where
	// the root desk's recheck fails.
	RootRecheck func(ctx context.Context, g StartGrant) error
	// DeskRecheck verifies the current dev host, waiver, phase and scope.
	DeskRecheck func(context.Context, StartGrant) error

	// The test seams: a trace of the composition's steps, the composed
	// daemon and the shutdown's steps.
	trace    func(string)
	composed func(*managedDaemon)
	stopped  func(string)
	// driveSeams changes the composed drive before it is completed.
	driveSeams func(*managedDrive)
	// sendPermit, when set, stands in for the dev launch build's waiver
	// check of lead.send (sendPermit of the build), and sendHolders, when
	// set, for the holders a send reaches.
	sendPermit  func() error
	sendHolders sendHolders
	// interruptPermit and interruptHolders are the same two for
	// lead.interrupt.
	interruptPermit  func() error
	interruptHolders interruptHolders
}

// ManagedSeat is the seat gate's address and the seat origin of the managed
// configuration.
type ManagedSeat struct {
	Addr   netip.AddrPort
	Origin string
}

// DeskServer is what the composition needs of the desk listener;
// *clientapi.DeskListener is one.
type DeskServer interface {
	Map() clientapi.DeskMap
	Serve(ctx context.Context) error
	Close() error
	// End ends one live connection, a control connection with its view
	// streams or a view stream, and reports whether it was live.
	End(id clientapi.ConnID) bool
}

var _ DeskServer = (*clientapi.DeskListener)(nil)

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

	reg          *leadregistry.Registry
	home         *homeclient.Client
	launch       *client.Client
	ctl          *leadlifecycle.Controller
	judge        *restartJudge
	notices      *managedNotices
	starter      *ManagedStarter
	startWorkers sync.WaitGroup
	late         *lateConsumed
	// drive is the managed start's drive, nil without an InstanceRun.
	drive         *managedDrive
	holderSockets dialConfig
	viewRelay     *ViewRelay
	// removed is the projects root's mark names as removed.
	removed *removedMarks

	dir                              *DirectoryHandler
	desk                             *deskcontrol.Desk
	deskSrv                          DeskServer
	journal                          *managedJournal
	keys                             *seatkeys.KeyFile
	cards                            atomic.Pointer[ControlCards]
	admin                            *Admin
	adminL                           net.Listener
	gateStop                         func()
	deskEnded, adminEnded, gateEnded atomic.Bool
	// sendBuilt says that the desk was composed with send among its
	// operations: only the dev launch build with a waiver that permits it.
	sendBuilt bool
	// interruptBuilt says the same of interrupt.
	interruptBuilt bool
	// kept are the leads of an earlier daemon that this one took back. It is
	// written before the daemon is ready and only read afterwards.
	kept keptLeads
	// handoverTaken says that the start got as far as takeHandover, whatever
	// that found.
	handoverTaken bool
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
	if m.cfg.Rand == nil {
		m.cfg.Rand = rand.Reader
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
	err := m.run(ctx)
	if err == nil && !m.handoverTaken {
		// The start was ended before it took the handover. After an error the
		// caller removes the file, but this start counts as a run that ended.
		m.dropHandover()
	}
	return err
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
	case len(m.Server.Extra) != 0:
		return fail(StepConfig, "the managed daemon socket accepts no extensions")
	case c.Instance.Authority == "" || c.Instance.Incarnation == "":
		return fail(StepConfig, "no instance")
	case len(c.Pins.Key) == 0 || c.Pins.LedgerID == "" || c.Pins.LaunchLogID == "":
		return fail(StepConfig, "no home pins")
	case c.Launcher.Dial == nil:
		return fail(StepConfig, "no dial of the launcher's broker socket")
	case c.HomeName == "":
		return fail(StepConfig, "no home name")
	case !cleanAbs(c.GateDir) || !cleanAbs(c.ControlDir):
		return fail(StepConfig, "the gate's and the control journal's folders must be clean absolute paths")
	case c.Seat != nil && (!cleanAbs(c.SeatPins) || !cleanAbs(c.RosterAnchor)):
		return fail(StepConfig, "a seat gate needs the seat pin file's and the roster anchor's paths")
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
	// A handover that the daemon before may have left is taken now, as soon as
	// both locks are held, so that nobody else takes it. A start that is refused
	// or ended before this line removes the file unused (RemoveHandover). So the
	// file stays for a later start only if this one is killed before, or cannot
	// remove it. The leads are taken back after the composition (reattach).
	m.handoverTaken = true
	handed := m.takeHandover()
	defer handed.wipe()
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
	// Every launch that the restart pass found open is in the closing set. The
	// leads that are proven to run on leave it here, before the daemon answers
	// a desk and before the closer begins.
	m.reattach(serveCtx, handed)
	m.trace("ready")
	if m.Ready != nil {
		m.Ready(socket)
	}

	m.step(StepServe)
	done := make(chan error, 1)
	go func() {
		done <- clientapi.Serve(serveCtx, l, &handler{reg: m.reg, version: m.Version, info: info, devLaunch: m.banner.Clone(), controls: m.controls}, m.Server)
	}()
	listeners := m.serveListeners(serveCtx)
	m.logf("%s", controlLine(m.controls()))
	m.logHandoverLine()
	loopCtx, loopCancel := context.WithCancel(serveCtx)
	loopDone := make(chan struct{})
	go func() {
		defer close(loopDone)
		closed := make(chan struct{})
		go func() {
			defer close(closed)
			if m.drive != nil {
				m.drive.closer.run(loopCtx)
			}
		}()
		m.loop(loopCtx)
		<-closed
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
	if !m.shutdownListeners(listeners, loopCancel, loopDone) {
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
			"a listener or the launch check did not stop within %s; the registry is left open and the daemon lock held, the socket lock too, and all end with this process", m.ShutdownGrace)}
	}
	if !abandoned {
		// Nothing runs any more and both locks are still held. Only a stop
		// that was asked for hands its leads over, not a server that failed.
		if pin, sealed := m.closeStoresSealed(); serveErr == nil {
			m.handOver(pin, sealed)
		}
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
	port := newManagedRegistry(reg, m.cfg.Instance.Binding, pins)
	// A launch the home client records at a launch check reaches the desks too.
	port.launched = m.registryLaunched
	hc.Registry = port
	hc.Notices = m.notices
	hc.BootID = boot
	m.late = &lateConsumed{}
	hc.Consumed, hc.Units = m.late, m.late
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

// lateConsumed is the home client's ports to the launcher: the launcher's
// consumed-name query and unit inspector, bound to the launcher client once it
// is made (StepManager, before anything asks them; the serve check asks
// neither). While unbound each answers used, with an error.
type lateConsumed struct {
	q atomic.Pointer[consumedQuery]
	c atomic.Pointer[client.Client]
}

func (l *lateConsumed) Consumed(ctx context.Context, holderUnit string) (bool, error) {
	q := l.q.Load()
	if q == nil {
		return true, errors.New("leaddaemon: the launcher client is not made yet")
	}
	return q.Consumed(ctx, holderUnit)
}

// Present is the unit inspector: the launcher client's inspect of a unit of
// the launch the record line binds.
func (l *lateConsumed) Present(ctx context.Context, line []byte, unit string) (bool, error) {
	c := l.c.Load()
	if c == nil {
		return true, errors.New("leaddaemon: the launcher client is not made yet")
	}
	return c.Present(ctx, line, unit)
}

// buildManager makes the launcher client and the controller. No unit manager
// is built and Config.NewManager is never called; an unreachable launcher is
// no refusal.
func (m *managedDaemon) buildManager() error {
	lc := m.cfg.Launcher
	m.configureDevExpiry(&lc)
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
	m.late.c.Store(c)
	funcs := launcherFuncs(c)
	var drive *managedDrive
	if m.cfg.InstanceRun != "" && m.cfg.Drive == nil {
		m.holderSockets = m.holderDialConfig()
		drive = m.newDrive()
		funcs = drive.launcherFuncs(c)
	}
	ctl, err := managedController(m.reg, funcs, m.home, m.lifecyclePreflight(drive), m.Clock)
	if err != nil {
		return &StartupError{Step: StepManager, Err: fmt.Errorf("build the lifecycle controller: %w", err)}
	}
	m.ctl = ctl
	if drive != nil {
		drive.life = ctl
		if m.cfg.driveSeams != nil {
			m.cfg.driveSeams(drive)
		}
		m.drive = newManagedDrive(drive)
	}
	m.judge = &restartJudge{reg: m.reg, launcher: q, notices: m.notices, logf: m.logf}
	return nil
}

// holderDialConfig supplies the same folder and peer checks for both holder sockets.
func (m *managedDaemon) holderDialConfig() dialConfig {
	dcfg := dialConfig{Root: "/", InstanceRun: m.cfg.InstanceRun, RootUID: 0, DaemonUID: uint32(m.EUID()),
		DaemonGID: uint32(m.cfg.DaemonGID), Peers: peercred.New(), Fstat: unix.Fstat, Clock: m.Clock,
		DialTimeout: managedDialTimeout, Retry: managedDialRetry}
	if a := m.cfg.Instance.Authority; len(a) >= 16 {
		dcfg.Inst16 = a[:16]
	}
	return dcfg
}

// newDrive is the drive of the managed start before its controller: the
// secrets' table, the home client's snapshot for the holder binding, and the
// dial of the layout's instance run folder with the daemon's own user and
// group, peercred and the clock.
func (m *managedDaemon) newDrive() *managedDrive {
	return &managedDrive{
		reg: m.reg, snapshot: func() *homegate.SnapshotBody { return m.home.View().Snapshot },
		secrets: newLaunchSecrets(nil), clock: m.Clock, logf: m.logf,
		openDial: func(ctx context.Context, holder, cgroup string) (holderDialer, error) {
			h, err := openHolderDial(ctx, m.holderSockets, holder, cgroup)
			if err != nil {
				return nil, err
			}
			return h, nil
		},
	}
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
// seam, the home client, the given preflight and no holder command. In the
// composition the dev launch build's lifecycle preflight checks a start
// (devlaunch_preflight_linux.go). Every other build's refuses every start.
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
	if err == nil && m.drive != nil {
		err = restartPass(m.reg, m.drive.closer, m.logf)
	}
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
// no admission (N1 2.4).
func (m *managedDaemon) stopLaunch(ctx context.Context, key assignment.Key, role leadrole.Role, id assignment.LaunchID) (leadregistry.Entry, bool, error) {
	v, err := m.home.StopRecord(key, role.String(), id)
	if err != nil {
		return leadregistry.Entry{}, false, err
	}
	e, changed, err := m.ctl.StopLaunchEffect(ctx, role, id)
	if m.drive != nil && m.launchClosed(role, id) {
		// A stopped launch keeps no secret (N7 5.1).
		m.drive.secrets.forget(v.HolderUnit)
	}
	return e, changed, err
}

// launchClosed says whether both dispatch entries of the launch are closed.
func (m *managedDaemon) launchClosed(role leadrole.Role, id assignment.LaunchID) bool {
	entries, err := m.reg.Dispatches(role)
	if err != nil {
		return false
	}
	n := 0
	for _, e := range entries {
		if e.Launch == id {
			if e.Open() {
				return false
			}
			n++
		}
	}
	return n == 2
}

// compose makes the desk, the control cards, the admin service and the seat
// gate, takes their listeners and binds the starter, in this order. None of
// them serves before Ready: the gate's server starts when it is taken, and
// sees no seat before its address is reachable.
func (m *managedDaemon) compose(ctx context.Context) {
	m.dir = NewDirectoryHandler(m.reg, HomeDirectorySnapshots{View: m.home.View}, m.cfg.Instance, m.scope)
	m.removed = newRemovedMarks(m.cfg.projectRemoved, m.logf)
	var closing func(leadrole.Role) bool
	if m.drive != nil {
		closing = m.drive.closer.holds
	}
	m.dir.setRemovedPorts(m.removed.has, closing)
	m.loadRemoved()
	dir := managedDeskDirectory{m}
	// The relay's MaxRelays is its default, one limit shared by every
	// principal: there is one desk on the scratch machine.
	holders := managedViewHolders{launches: dir}
	if m.drive != nil {
		holders = managedViewHolders{
			launches: dir, reg: m.reg, secrets: m.drive.secrets, timeout: managedControlTimeout,
			dial: func(ctx context.Context, holder, cgroup, socket string) (holderDialer, error) {
				return openHolderSocket(ctx, m.holderSockets, holder, cgroup, socket)
			},
		}
	}
	relay, err := NewViewRelay(ViewRelayConfig{Holders: holders})
	m.viewRelay = relay
	if err != nil {
		m.logf("view relay: off: %s", SafeText(err.Error()))
	}
	m.starter = &ManagedStarter{devExpiryConfig: m.cfg.devExpiryConfig, desk: noDesk{}, reg: m.reg, drive: m.cfg.Drive, home: m.cfg.Instance.Authority,
		rootRecheck: m.cfg.RootRecheck, ctx: ctx, logf: m.logf}
	planner := managedPlanner{plan: m.cfg.Plan}
	if planner.plan == nil && m.cfg.SandboxInputs != "" {
		source := newManagedPlanner(m.reg, m.home.StartAllowed, m.dir, m.removed.clearing(m.cfg.readInputs), m.cfg.Instance.Authority, m.logf)
		planner.plan, planner.boundFacts = source.plan, source.boundFacts
	}
	if d := m.drive; d != nil {
		m.starter.drive = m.starterDrive(d.Drive)
		planner.plan = m.preflightFirst(planner.plan)
	}
	defer func() {
		if s := m.cfg.Starts; s != nil {
			s.bind(m.starter, planner)
		}
	}()

	// Send is among the desk's operations only when the build's waiver check
	// passes now; the handler checks it again at each send.
	sendPermit := m.sendPermit()
	if m.cfg.sendPermit != nil {
		sendPermit = m.cfg.sendPermit
	}
	m.sendBuilt = sendPermit != nil && sendPermit() == nil
	// Interrupt likewise, by its own check, whether or not send is there.
	interruptPermit := m.interruptPermit()
	if m.cfg.interruptPermit != nil {
		interruptPermit = m.cfg.interruptPermit
	}
	m.interruptBuilt = interruptPermit != nil && interruptPermit() == nil

	journal, desk, err := m.openJournal()
	if err != nil {
		m.logf("desk: off: the control journal cannot be opened: %s", SafeText(err.Error()))
		m.trace("desk")
		m.trace("admin")
		m.trace("gate")
		return
	}
	m.journal = journal
	m.desk = desk
	m.starter.desk = desk
	var sends *managedSends
	if m.sendBuilt {
		var sh sendHolders = managedSendHolders{views: holders}
		if m.cfg.sendHolders != nil {
			sh = m.cfg.sendHolders
		}
		if sends, err = newManagedSends(sendPermit, sh, m.Clock.Now, journal); err != nil {
			m.logf("send: off: the sends of the control journal cannot be read: %s", SafeText(err.Error()))
		} else {
			m.logf("send: on: a control window may allow send to a lead whose holder takes messages")
		}
	}
	var interrupts *managedInterrupts
	if m.interruptBuilt {
		interrupts = &managedInterrupts{permit: interruptPermit, holders: managedSendHolders{views: holders}}
		if m.cfg.interruptHolders != nil {
			interrupts.holders = m.cfg.interruptHolders
		}
		m.logf("interrupt: on: a control window may allow interrupt to a lead whose holder takes it")
	}

	var desks []ControlDeskName
	if m.cfg.DeskOff != "" {
		m.logf("desk: off: %s", SafeText(m.cfg.DeskOff))
	} else if relay != nil {
		take := m.cfg.TakeDesk
		if take == nil {
			take = func(h clientapi.ManagedHandler, mo clientapi.ManagedOptions, o clientapi.DeskOptions) (DeskServer, error) {
				return clientapi.ListenDesk(h, mo, o)
			}
		}
		ops := &deskOperations{ManagedHandler: ViewOpen{Tokens: desk}.Wrap(m.dir), m: m, starts: m.deskStarts(planner),
			sends: sends, interrupts: interrupts, replyTime: replyClock(m.Clock.Now),
		}
		srv, err := take(ops,
			clientapi.ManagedOptions{Gate: desk, ServeView: relay.Serve, OnClose: desk.OnClose, ViewWriteTimeout: deskViewWrite}, m.cfg.Desk)
		if err != nil {
			m.logf("desk: off: the desk socket was not taken: %s", SafeText(err.Error()))
		} else {
			m.deskSrv = srv
			for _, e := range srv.Map().Entries() {
				desks = append(desks, ControlDeskName{Principal: clientapi.Principal{Issuer: m.cfg.Instance.Authority, ClientID: e.ClientID()}, Account: e.Account})
			}
			m.logf("desk: serving %d desk(s)", len(desks))
		}
	}
	m.trace("desk")

	trust := m.seatTrust()
	var cards *ControlCards
	if trust != nil {
		cardDesk, cardDesks := ControlDesk(desk), desks
		var attach func(*ControlCards, *Admin) error
		if m.cfg.Cards != nil {
			cardDesk, cardDesks, attach = m.cfg.Cards(desk, slicesClone(desks))
		}
		cards, err = NewControlCards(ControlCardsConfig{
			Journal: journal.Event, NewestAt: journal.NewestAt,
			Desk: cardDesk, Auth: trust.auth, Keys: trust.keys, Gate: trust.gate, Pinned: trust.pinned,
			HomeName: m.cfg.HomeName, Desks: cardDesks, Leads: managedLeads{m}, Now: m.Clock.Now, Rand: m.cfg.Rand,
			Log: m.logf, Sink: m.cardEvent,
		})
		if err != nil {
			m.logf("control: off: %s", SafeText(err.Error()))
			cards = nil
		} else {
			cards.keyAddSweepErr = cards.sweepKeyAdds(journal.OpenKeyAdds())
			m.cards.Store(cards)
			if len(desks) > 0 {
				if err := m.notices.attach(cards, desks[0].Principal); err != nil {
					m.logf("home: owner notices are not queued for the seat: %s", SafeText(err.Error()))
				}
				m.admin, err = NewAdmin(AdminConfig{
					devAdminConfig: m.devAdminConfig(), authority: &cards.authority, pmu: &cards.pmu, keyAdds: cards,
					Desk: desk, Desks: desks, Targets: m.targetsOf, Pairing: trust.auth, Keys: trust.keys,
					Journal: journal.Event, SeatUp: cards.Reachable, Notice: cards.QueueNotice,
					Peer: m.cfg.AdminPeer, Greet: m.cfg.AdminGreet, Now: m.Clock.Now, Log: m.logf,
				})
				if err != nil {
					m.logf("admin: off: %s", SafeText(err.Error()))
					m.admin = nil
				}
			}
			if attach != nil {
				if err := attach(cards, m.admin); err != nil {
					m.logf("control: the dev request is not attached: %s", SafeText(err.Error()))
				}
			}
		}
	}

	// The admin socket's off conditions, wider than N6 S8's, are written
	// down in doc.go ("The root admin socket is off").
	switch {
	case m.admin == nil:
		m.logf("admin: off: no admin service (it needs a desk and the seat's trust source)")
	case m.cfg.AdminSocket == "":
		m.logf("admin: off: no admin socket is named")
	default:
		take := m.cfg.TakeAdmin
		if take == nil {
			take = clientapi.ListenAdminSocket
		}
		l, err := take(m.cfg.AdminSocket)
		if err != nil {
			m.logf("admin: off: the admin socket was not taken: %s", SafeText(err.Error()))
		} else {
			m.adminL = l
			m.logf("admin: serving the root admin socket")
		}
	}
	m.trace("admin")

	switch {
	case cards == nil:
		m.logf("seat gate: off: no control cards")
	case len(trust.pins) == 0:
		m.logf("seat gate: off: no seat key is pinned")
	default:
		h, err := cards.Handler()
		if err != nil {
			m.logf("seat gate: off: %s", SafeText(err.Error()))
			break
		}
		l := &SeatGateListener{Addr: m.cfg.Seat.Addr, Identity: trust.id, Pins: trust.pins, Log: m.logf, Presence: cards.PeerUp}
		l.onStop = func() { m.listenerEnded(&m.gateEnded, "seat_gate") }
		serve := m.cfg.ServeGate
		if serve == nil {
			serve = (*SeatGateListener).Serve
		}
		stop, err := serve(l, h, h.Caps(), " serving pairing, login and the control cards")
		if err != nil {
			m.logf("seat gate: off: %s", SafeText(err.Error()))
			break
		}
		m.gateStop = stop
	}
	m.trace("gate")
}

func (m *managedDaemon) newDesk(journal *managedJournal) (*deskcontrol.Desk, error) {
	ops := []deskcontrol.Op{deskcontrol.OpStop, deskcontrol.OpStart}
	if m.sendBuilt {
		ops = append(ops, deskcontrol.OpSend)
	}
	if m.interruptBuilt {
		ops = append(ops, deskcontrol.OpInterrupt)
	}
	return deskcontrol.New(deskcontrol.Config{
		Ops:     ops,
		Recover: journal.recoverDesk, StartSpent: journal.startSpent,
		Now: m.Clock.Now, Rand: m.cfg.Rand, Directory: managedDeskDirectory{m}, Home: managedHomeView{m.home}, LaunchSupersedes: launchSupersedes,
		Admissions: journal, EndConn: m.endConn,
		AppendEvent: func(e deskcontrol.Event) error {
			err := journal.appendDeskEvent(e)
			if err != nil {
				m.logf("control journal: broken, every later admission is refused: %s", SafeText(err.Error()))
			}
			return err
		},
		Sink: func(e deskcontrol.Event) {
			if c := m.cards.Load(); c != nil {
				c.Observe(e)
			}
		},
	})
}

func slicesClone(d []ControlDeskName) []ControlDeskName { return append([]ControlDeskName(nil), d...) }

// preflightFirst is the planner seam with the drive's preflight before it. The
// desk calls the planner for the card, when it sends the approved start and in
// the last recheck before the bind, and the preflight runs at all three. A
// refused preflight asks nothing of the home or the launcher; at the first call
// it also raises no card. Its line is the planner's own refusal line, which is
// true at each call. The dev request answers it as any planner error.
func (m *managedDaemon) preflightFirst(plan func(project, role string) (StartPlan, error)) func(project, role string) (StartPlan, error) {
	return func(project, role string) (StartPlan, error) {
		if r, err := leadrole.Parse(project + "/" + role); err == nil {
			if err := m.drive.Preflight(r); err != nil {
				var dr *DriveRefusal
				errors.As(err, &dr)
				m.logf("start plan of %s: refused %s", r, dr.Code)
				return StartPlan{}, err
			}
		}
		return managedPlanner{plan: plan}.PlanStart(project, role)
	}
}

// endConn is the desk's EndConn: a lock ends every connection of the
// principal (N4 2.3). The listener lets each view relay send its end line
// before the desk ends the control connection.
func (m *managedDaemon) endConn(p deskcontrol.Principal, id deskcontrol.ConnID) {
	if m.deskSrv == nil {
		return
	}
	if m.deskSrv.End(id) {
		m.logf("desk: %s's connection %s ended (desk locked)", SafeText(p.ClientID), id.Short())
	} else {
		m.logf("desk: %s's connection %s was not live", SafeText(p.ClientID), id.Short())
	}
}

// cardEvent logs a card that was raised or ended.
func (m *managedDaemon) cardEvent(e CardEvent) {
	m.logf("control: card %s (%s) of %s %s", SafeText(e.Card), SafeText(e.CardKind), SafeText(e.Principal), e.Kind)
}

// seatTrustSource is what the gate and the control cards are made with: the
// one trust source of the seat (N6 S8, rev. 1 M5).
type seatTrustSource struct {
	auth   *seatauth.Auth
	keys   *seatkeys.KeyFile
	gate   ownerwire.Gate
	id     seatgate.Identity
	pins   []string
	pinned func(fingerprint string) bool
}

// seatTrust reads the seat's trust source, or returns nil, logged, when there
// is none: no seat_gate in the configuration; a roster anchor on the host
// (no roster replica exists yet, so the gate is off and neither the origin,
// the root pin file nor the key list is read); an origin that is not
// canonical; an identity that is damaged or partial (never replaced); a key
// list that does not open; or, with a KeyCheck (the dev build), a gate key or
// seat pin that it refuses or that does not map. The gate's identity is made
// once, the first time, and its fingerprint logged so the seat can pin it.
// Pins that cannot be read leave the gate off and the control on (with a
// KeyCheck, only the gate key is then checked).
func (m *managedDaemon) seatTrust() *seatTrustSource {
	c := m.cfg
	if c.Seat == nil {
		m.logf("seat gate: off: the configuration has no seat_gate")
		return nil
	}
	switch _, err := os.Lstat(c.RosterAnchor); {
	case err == nil:
		m.logf("seat gate: off: the host has a roster anchor and no roster replica is built; the pin file, the origin and the key list are not read")
		return nil
	case !errors.Is(err, fs.ErrNotExist):
		m.logf("seat gate: off: the roster anchor cannot be checked")
		return nil
	}
	origin, rpID, err := CanonicalSeatOrigin(c.Seat.Origin)
	if err != nil {
		m.logf("seat gate: off: %s", SafeText(err.Error()))
		return nil
	}
	id, made, err := managedGateIdentity(c.GateDir)
	if err != nil {
		m.logf("seat gate: off: the gate's identity is damaged or partial and is not replaced: %s", SafeText(err.Error()))
		return nil
	}
	if made {
		m.logf("seat gate: made the gate's identity, key fingerprint %s; pin it on the seat", id.Fingerprint())
	}
	keys, err := seatkeys.OpenGateKeys(filepath.Join(c.GateDir, managedKeysFile))
	if err != nil {
		m.logf("seat gate: off: the seat's key list does not open: %s", SafeText(err.Error()))
		return nil
	}
	auth, err := seatauth.New(seatauth.Config{Keys: keys,
		Now:     func() (time.Time, time.Time) { n := m.Clock.Now(); return n, n },
		SeatLog: func(line string) { m.logf("seat: %s", SafeText(line)) },
		Notice:  func(line string) { m.logf("seat: %s", SafeText(line)) },
	})
	if err != nil {
		keys.Close()
		m.logf("seat gate: off: %s", SafeText(err.Error()))
		return nil
	}
	m.keys = keys
	read := c.ReadSeatPins
	if read == nil {
		read = ReadRootSeatPins
	}
	pins, err := read(c.SeatPins)
	if err != nil {
		m.logf("seat gate: off: %s", SafeText(err.Error()))
		pins = nil
	}
	if c.KeyCheck != nil {
		// The dev build refuses a production gate key or seat pin (dev 4.2):
		// the seat's trust source is then absent.
		if err := seatKeysCheck(c.KeyCheck, append([]string{id.Fingerprint()}, pins...)); err != nil {
			keys.Close()
			m.keys = nil
			m.logf("seat gate: off: %s", SafeText(err.Error()))
			return nil
		}
	}
	raw := make([][]byte, len(pins))
	for i, p := range pins {
		raw[i] = []byte(p)
	}
	return &seatTrustSource{auth: auth, keys: keys, id: id, pins: pins, pinned: pinnedIn(raw),
		gate: ownerwire.Gate{Instance: id.Fingerprint(), Origin: origin, RPID: rpID}}
}

// seatPinKeyID is the production pins file's form of a seat pin or a gate
// key's fingerprint: the same 32 SHA-256 bytes, written "SHA256:" and
// unpadded standard base64. A pin that is not 64 lower-case hex is an error,
// which names no value.
func seatPinKeyID(pin string) (string, error) {
	if !seatgate.ValidFingerprint(pin) {
		return "", errors.New("a seat pin is not 64 lower-case hex digits")
	}
	b, err := hex.DecodeString(pin)
	if err != nil {
		return "", errors.New("a seat pin is not 64 lower-case hex digits")
	}
	return "SHA256:" + base64.RawStdEncoding.EncodeToString(b), nil
}

// seatKeysCheck asks check about the fingerprints, each in the production
// pins file's form; a fingerprint that does not map refuses.
func seatKeysCheck(check func(keyIDs []string) error, fingerprints []string) error {
	ids := make([]string, 0, len(fingerprints))
	for _, fp := range fingerprints {
		k, err := seatPinKeyID(fp)
		if err != nil {
			return err
		}
		ids = append(ids, k)
	}
	return check(ids)
}

// managedGateIdentity loads the gate's identity from dir, or makes it there
// when neither of its files exists. A folder that holds one of the two files,
// or files that do not load, is an error: a damaged or partial identity is
// never replaced. made says the identity was made now.
func managedGateIdentity(dir string) (id seatgate.Identity, made bool, err error) {
	_, kerr := os.Lstat(filepath.Join(dir, seatgate.KeyFile))
	_, cerr := os.Lstat(filepath.Join(dir, seatgate.CertFile))
	if errors.Is(kerr, fs.ErrNotExist) && errors.Is(cerr, fs.ErrNotExist) {
		id, err := seatgate.WriteIdentityFiles(dir, SeatGateIdentityName)
		return id, err == nil, err
	}
	id, err = seatgate.LoadIdentity(dir)
	return id, false, err
}

// noDesk is the starter's desk while there is none: no principal has a
// window.
type noDesk struct{}

func (noDesk) State(deskcontrol.Principal) deskcontrol.State { return deskcontrol.State{} }

func (noDesk) RecheckStart(deskcontrol.Admission) error {
	return &deskcontrol.RecheckError{Reason: deskcontrol.RecheckWindowClosed}
}

// scope is the directory's policy: every lead project of the registry, for a
// principal of this instance (the desk listener admits only the desks of the
// map); nil for any other.
func (m *managedDaemon) scope(p clientapi.Principal) DirectoryScope {
	if p.Issuer != m.cfg.Instance.Authority {
		return nil
	}
	entries, err := m.reg.List()
	if err != nil {
		return nil
	}
	s := DirectoryScope{}
	for _, e := range entries {
		if e.Role.Kind() == leadrole.KindLead {
			s[e.Role.Project()] = ""
		}
	}
	return s
}

// rowsOf is the directory's rows a principal sees.
func (m *managedDaemon) rowsOf(p clientapi.Principal) []clientapi.DirectoryRow {
	scope := m.scope(p)
	if scope == nil {
		return nil
	}
	rows, err := m.dir.rows(scope)
	if err != nil {
		return nil
	}
	return rows
}

// targetsOf is the admin service's list of a principal's rows.
func (m *managedDaemon) targetsOf(p deskcontrol.Principal) []deskcontrol.TargetRef {
	var out []deskcontrol.TargetRef
	for _, r := range m.rowsOf(p) {
		out = append(out, deskcontrol.TargetRef{Target: deskcontrol.Target(r.Target), Launch: rowLaunch(r)})
	}
	return out
}

func rowLaunchKnown(r clientapi.DirectoryRow) bool { return r.Launch != nil || !r.Stale }

func rowLaunch(r clientapi.DirectoryRow) deskcontrol.LaunchID {
	if r.Launch == nil {
		return ""
	}
	return deskLaunchOf(r.Launch.Epoch, r.Launch.Intent)
}

// starterDrive is the starter's drive over the managed drive's: the drive,
// then the notice of the launch the registry bound to every desk's window, so
// a root or seat start closes the windows that held the target at the launch
// before it.
func (m *managedDaemon) starterDrive(drive func(context.Context, StartGrant, StartRechecks) DriveResult) func(context.Context, StartGrant, StartRechecks) error {
	return func(ctx context.Context, g StartGrant, rechecks StartRechecks) error {
		res := drive(ctx, g, rechecks)
		m.grantLaunchChanged(g, res.Launch)
		m.logf("%s", formatResult(g, res))
		return nil
	}
}

// managedDeskDirectory is the desk's [deskcontrol.Directory]: the target's
// current launch in the principal's directory rows.
type managedDeskDirectory struct{ m *managedDaemon }

// Launch needs a fresh home row to confirm a lead has never launched. A
// recorded launch stays addressable for the brake while the home is down.
func (d managedDeskDirectory) Launch(p deskcontrol.Principal, t deskcontrol.Target) (deskcontrol.LaunchID, bool) {
	for _, r := range d.m.rowsOf(p) {
		if r.Target == string(t) {
			return rowLaunch(r), rowLaunchKnown(r)
		}
	}
	return "", false
}

// managedLeads names a card's targets and launches: a target as its directory
// row names it, with its define's key role, and a launch as the desk's form
// of a full launch ID.
type managedLeads struct{ m *managedDaemon }

func (l managedLeads) Lead(t deskcontrol.Target) (controlcard.Lead, bool) {
	p := clientapi.Principal{Issuer: l.m.cfg.Instance.Authority, ClientID: "desk:any"}
	for _, r := range l.m.rowsOf(p) {
		if r.Target != string(t) {
			continue
		}
		role, err := leadrole.Parse(r.LeadRole)
		if err != nil {
			return controlcard.Lead{}, false
		}
		e, err := l.m.reg.Get(role)
		if err != nil || e.Assignment == nil {
			return controlcard.Lead{}, false
		}
		return controlcard.Lead{Authority: r.Authority, Project: r.ProjectID, Role: e.Assignment.Head.Key.Role,
			Generation: strconv.FormatUint(r.Generation, 10), BindingID: r.BindingID}, true
	}
	return controlcard.Lead{}, false
}

func (l managedLeads) Launch(id deskcontrol.LaunchID) (controlcard.Launch, bool) {
	w, ok := parseDeskLaunch(id)
	if !ok {
		return controlcard.Launch{}, false
	}
	return controlcard.Launch{RoleEpoch: strconv.FormatUint(w.Epoch, 10), Intent: w.Intent}, true
}

// managedHomeView is the desk's [deskcontrol.Home]: the home client's session
// and the freshness of its view, from its cached state; it never calls the
// home.
type managedHomeView struct{ c *homeclient.Client }

func (h managedHomeView) Current() deskcontrol.HomeView {
	var v deskcontrol.HomeView
	if s, ok := h.c.Session(); ok {
		v.Session = deskcontrol.Session(homeclient.SessionText(s))
	}
	v.ViewFresh = !h.c.View().Stale
	return v
}

// controls reads only local composition and observed failures. Never wait
// behind journal I/O or inspect the on-disk seal during a live run.
func (m *managedDaemon) controls() clientapi.ManagedControls {
	journal := clientapi.ControlDegraded
	if j := m.journal; j != nil {
		if j.mu.TryLock() {
			if j.active && j.log.Available() {
				journal = clientapi.ControlReady
			}
			j.mu.Unlock()
		} else {
			journal = clientapi.ControlUnknown
		}
	}
	listener := func(configured, taken bool, ended *atomic.Bool) string {
		switch {
		case !configured:
			return clientapi.ControlDisabled
		case !taken || ended.Load():
			return clientapi.ControlDegraded
		default:
			return journal
		}
	}
	return clientapi.ManagedControls{
		Journal:  journal,
		Desk:     listener(true, m.deskSrv != nil && m.deskSrv.Map().Len() > 0, &m.deskEnded),
		Admin:    listener(m.cfg.AdminSocket != "", m.adminL != nil, &m.adminEnded),
		SeatGate: listener(m.cfg.Seat != nil, m.gateStop != nil, &m.gateEnded),
	}
}

func (m *managedDaemon) listenerEnded(ended *atomic.Bool, name string) {
	ended.Store(true)
	m.logf("managed-controls stopped=%s", name)
}

// managedListeners are the desk's and the admin's serving goroutines.
type managedListeners struct {
	deskCancel, adminCancel context.CancelFunc
	deskDone, adminDone     chan struct{}
}

// serveListeners starts the desk's and the admin's servers.
func (m *managedDaemon) serveListeners(ctx context.Context) *managedListeners {
	ls := &managedListeners{deskDone: make(chan struct{}), adminDone: make(chan struct{})}
	dctx, dcancel := context.WithCancel(ctx)
	ls.deskCancel = dcancel
	if m.deskSrv != nil {
		go func() {
			defer close(ls.deskDone)
			err := m.deskSrv.Serve(dctx)
			m.listenerEnded(&m.deskEnded, "desk")
			if err != nil {
				m.logf("desk: stopped: %s", SafeText(err.Error()))
			}
		}()
	} else {
		close(ls.deskDone)
	}
	actx, acancel := context.WithCancel(ctx)
	ls.adminCancel = acancel
	if m.adminL != nil {
		go func() {
			defer close(ls.adminDone)
			err := m.admin.Serve(actx, m.adminL)
			m.listenerEnded(&m.adminEnded, "admin")
			if err != nil {
				m.logf("admin: stopped: %s", SafeText(err.Error()))
			}
		}()
	} else {
		close(ls.adminDone)
	}
	return ls
}

// shutdownListeners stops the gate, the admin listener, the desk listener and
// the launch check loop, in that order, each joined within the grace. It
// reports whether every one ended.
func (m *managedDaemon) shutdownListeners(ls *managedListeners, loopCancel context.CancelFunc, loopDone chan struct{}) bool {
	joined := func(done <-chan struct{}) bool {
		t := time.NewTimer(m.ShutdownGrace)
		defer t.Stop()
		select {
		case <-done:
			return true
		case <-t.C:
			return false
		}
	}
	ok := true
	if m.gateStop != nil {
		m.gateStop()
	}
	m.stopped("gate")
	ls.adminCancel()
	if m.adminL != nil {
		m.adminL.Close()
	}
	ok = joined(ls.adminDone) && ok
	m.stopped("admin")
	ls.deskCancel()
	if m.deskSrv != nil {
		m.deskSrv.Close()
	}
	ok = joined(ls.deskDone) && ok
	m.stopped("desk")
	loopCancel()
	ok = joined(loopDone) && ok
	m.stopped("loop")
	return ok
}

// closeStoresSealed closes the seat's key list and the control
// journal. It passes on whether the journal was sealed and the digest of
// the sealed pin (closeSealed); without a journal nothing was sealed.
func (m *managedDaemon) closeStoresSealed() (digest string, sealed bool) {
	m.startWorkers.Wait()
	if m.keys != nil {
		m.keys.Close()
	}
	if m.journal != nil {
		var err error
		if digest, sealed, err = m.journal.closeSealed(); err != nil {
			m.logf("control journal shutdown: %s", SafeText(err.Error()))
		}
	}
	return digest, sealed
}

// loop is the launch check loop (N6 4.3), from Ready until the daemon stops:
// LaunchCheck, and on a failure a wait on the clock from 1 s doubling to
// 60 s before the next; on a success Refresh every 60 s, and back to
// LaunchCheck when a refresh fails (the home connection dropped). Each round
// first judges the owed outcomes still left. A stop never waits for it.
func (m *managedDaemon) loop(ctx context.Context) {
	defer m.watchDevExpiry(ctx)()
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

// CheckLegacyRollback checks the stopped daemon's gate before replacing it with
// a binary that trusts an empty key list for first pairing. The caller keeps
// the service stopped until the replacement. Never open or repair the store.
func CheckLegacyRollback(state string) error {
	path := leadlock.DaemonPath(state)
	lock, err := os.OpenFile(path, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_NOCTTY, 0)
	if err != nil {
		return fmt.Errorf("legacy rollback requires the existing daemon lock: %w", err)
	}
	defer lock.Close()
	var st unix.Stat_t
	fd := int(lock.Fd())
	if err := unix.Fstat(fd, &st); err != nil {
		return err
	}
	if st.Mode&unix.S_IFMT != unix.S_IFREG || st.Uid != uint32(os.Geteuid()) || st.Mode&07777&^0600 != 0 {
		return fmt.Errorf("%w: %s", leadlock.ErrUnsafeFile, path)
	}
	if err := unix.Flock(fd, unix.LOCK_EX|unix.LOCK_NB); err != nil {
		return fmt.Errorf("legacy rollback cannot lock %s: %w", path, err)
	}
	var now unix.Stat_t
	if err := unix.Lstat(path, &now); err != nil || now.Dev != st.Dev || now.Ino != st.Ino {
		return fmt.Errorf("%w: %s", leadlock.ErrReplaced, path)
	}
	dir := filepath.Join(state, SeatGateDirName)
	list, err := seatkeys.VerifyKeys(filepath.Join(dir, managedKeysFile))
	if err != nil {
		return fmt.Errorf("cannot verify the key list for legacy rollback: %w", err)
	}
	if list.Records != 0 {
		return errors.New("legacy rollback refused: the gate has key history; use an enrollment-aware daemon")
	}
	_, err = os.Lstat(filepath.Join(dir, seatkeys.EnrollmentMarker))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	return errors.New("owner-recovery-needed: enrollment marker with an empty key list; keep the enrollment-aware daemon for owner recovery")
}
