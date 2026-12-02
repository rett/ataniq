//go:build linux

package sandboxstart

import (
	"context"
	"errors"
	"io"
	"slices"
	"time"

	"ataniq/internal/leadholder/wire"
	"ataniq/internal/leadsandbox/assert"
	"ataniq/internal/leadsandbox/mountpoints"
	"ataniq/internal/leadsandbox/plan"
	"ataniq/internal/leadsandbox/profile"
	"ataniq/internal/leadsandbox/startwire"
	"ataniq/internal/managedprovision"
	"ataniq/internal/unitid"
)

// ErrSandboxInputs is wrapped by a refusal of root's managed inputs, or of the
// sources they name, before any connection (the holder's later code
// sandbox-inputs).
var ErrSandboxInputs = errors.New("sandboxstart: the managed inputs are refused")

// HolderStatus is the holder's start status as its command serves it: Set is
// the server's setter of the start member, and JudgedServed returns once the
// holder wrote, in full, an answer to an authenticated status request that
// carried the phase judged (holder-managed-serve).
type HolderStatus interface {
	Set(st wire.StartStatus) error
	JudgedServed(ctx context.Context) error
}

// HolderConfig is what the holder's command gives RunHolder: the verified
// record's tuple, the inputs path it computed from its layout and the record,
// the workspace of the launcher's projects file, the launch and hook folders,
// the read rule (RootRule in production), the host-only seam, start.sock, the
// status, the unit facts of assertion 9 (WorkspaceLockHeld is filled from
// ready), the qualification records, the release seam and the clock (nil is
// time.After).
type HolderConfig struct {
	Tuple                    unitid.Tuple
	InputsPath, Workspace    string
	LaunchFolder, HookFolder string
	Rule                     managedprovision.Rule
	Host                     HolderHost
	Link                     StartLink
	Status                   HolderStatus
	Unit                     assert.ManagedUnit
	Records                  assert.QualificationRecords
	Release                  Releaser
	After                    func(time.Duration) <-chan time.Time

	build managedPlanFunc // nil is buildManagedPlan
}

// ManagedError is a refused managed start: the reason the holder set, the step
// and the cause. Its text holds no byte a peer sent.
type ManagedError struct {
	Reason wire.StartReason
	Step   string
	Err    error
}

func (e *ManagedError) Error() string {
	return "sandboxstart: managed start refused at " + e.Step + ": " + string(e.Reason) + ": " + e.Err.Error()
}

func (e *ManagedError) Unwrap() error { return e.Err }

// StarterConn is the starter's connection, which the holder owns once the
// start is released and keeps open while it serves.
type StarterConn struct {
	LinkConn
	rd *startwire.Reader
}

// WaitEnd reads the starter's last frame, its end.
func (s *StarterConn) WaitEnd() (startwire.End, error) {
	b, err := s.rd.Next()
	if err != nil {
		return startwire.End{}, err
	}
	return b.(startwire.End), nil
}

// HolderStarted is a released start: the plan, the judged results, the
// holder's own steps (the starter's are in Ready), the executables, the notes,
// the starter's ready without its spec bytes, and the starter's connection.
type HolderStarted struct {
	Plan          *plan.Plan
	ProfileDigest string
	Results       []assert.Result
	Steps         []StepRecord
	Executables   []ExeRecord
	Notes         []string
	Ready         startwire.Ready
	Starter       *StarterConn
}

// The holder's waits (N7 2.8).
const (
	starterLimit = 60 * time.Second
	readyLimit   = 120 * time.Second
	gateLimit    = 30 * time.Second
	servedLimit  = 30 * time.Second
	endLimit     = 10 * time.Second
)

var (
	errTimeout = errors.New("the wait ran out")
	errClosed  = errors.New("start.sock was closed")
)

type holder struct {
	ctx      context.Context
	cfg      HolderConfig
	rec      recorder
	accepted chan LinkConn
	stopAcc  context.CancelFunc
	starter  *StarterConn
	gate     LinkConn
	noise    chan int

	mi          ManagedInputs
	pin         profile.Inputs
	exes        []ExeRecord
	canary      *assert.Canary
	pl          *plan.Plan
	opt         plan.Options
	holderPaths []string
	ids         []assert.FileIdentity
	ready       startwire.Ready
	spec        assert.Spec
	line        []byte
	results     []assert.Result
}

// refusal is a step's refusal: the reason, and the cause in the holder's own
// words.
type refusal struct {
	reason wire.StartReason
	err    error
}

func (r *refusal) Error() string { return string(r.reason) + ": " + r.err.Error() }

func refused(reason wire.StartReason, words string) error {
	return &refusal{reason, errors.New(words)}
}

// RunHolder is the holder's half of a managed start (N7 2.6). Before any
// connection it reads root's file and judges it, checks the sources it can
// see, builds and verifies the plan with the gate, and makes the canary. It
// then takes the starter's connection, sends start, checks ready and sends
// launch; takes the gate connection, writes the admission byte and closes
// start.sock; reads the report line, makes the outside checks and judges; and
// only after the daemon was served the judged phase, start.sock is gone and
// the release seam said so, writes one release frame bound to this attempt and
// shuts its sending side, and calls the start released once the gate ended.
// Every refusal sets the phase refused with its reason, closes both
// connections and start.sock, and returns a *ManagedError. It starts no
// process and asks no tool for its version.
func RunHolder(ctx context.Context, cfg HolderConfig) (HolderStarted, error) {
	if cfg.After == nil {
		cfg.After = time.After
	}
	if cfg.build == nil {
		cfg.build = buildManagedPlan
	}
	h := &holder{ctx: ctx, cfg: cfg, accepted: make(chan LinkConn)}
	starterTimer := cfg.After(starterLimit)
	actx, stop := context.WithCancel(ctx)
	h.stopAcc = stop
	defer stop()
	steps := []struct {
		name string
		fn   func() error
	}{
		{StepValidate, h.validate},
		{StepBuild, h.buildPlan},
		{StepLaunch, func() error {
			go h.acceptLoop(actx, h.accepted)
			return h.converse(starterTimer)
		}},
	}
	for _, s := range steps {
		if err := s.fn(); err != nil {
			return h.fail(s.name, err)
		}
		h.rec.add(s.name, StepOK, nil)
	}
	// The report, the judgement and the release come in the next change:
	// until then a start that reached the gate releases nothing.
	return h.fail(StepReadReport, refused(wire.StartNoRelease, "this build reads no report and releases nothing"))
}

// fail ends a refused start: the phase refused with its reason, both
// connections, start.sock and the canary closed.
func (h *holder) fail(step string, err error) (HolderStarted, error) {
	r := &refusal{reason: wire.StartNotQualified, err: err}
	errors.As(err, &r)
	h.rec.add(step, StepFailed, r.err)
	h.cfg.Status.Set(wire.StartStatus{Phase: wire.StartRefused, Reason: r.reason})
	if h.starter != nil {
		h.starter.Close()
	}
	if h.gate != nil {
		h.gate.Close()
	}
	h.cfg.Link.Close()
	h.stopAcc()
	if h.canary != nil {
		h.canary.Close()
	}
	return HolderStarted{}, &ManagedError{Reason: r.reason, Step: step, Err: r.err}
}

// validate is step 1 before the plan: root's file, its key and workspace, the
// judgement, the sources the holder can see, the profile inputs.
func (h *holder) validate() error {
	inputsErr := func(err error) error {
		return &refusal{wire.StartNotQualified, errors.Join(ErrSandboxInputs, err)}
	}
	m, raw, err := managedprovision.Read(h.cfg.Rule, h.cfg.InputsPath)
	switch {
	case err != nil:
		return inputsErr(err)
	case m.Project+"/"+m.LayoutRole != h.cfg.Tuple.Role:
		return inputsErr(errors.New("the file's key is not the record's role"))
	case m.Workspace != h.cfg.Workspace:
		return inputsErr(errors.New("the file's workspace is not the projects file's"))
	}
	if h.mi, err = JudgeManaged(m, raw, h.cfg.Tuple); err != nil {
		return inputsErr(err)
	}
	if lf, err := LaunchFolderOf(h.cfg.HookFolder); err != nil || lf != h.cfg.LaunchFolder {
		return inputsErr(errors.New("the launch folder is not the hook folder's"))
	}
	if h.exes, err = h.cfg.Host.CheckSources(h.mi.Inputs, h.mi.AgentHostPath, h.mi.AgentSHA256); err != nil {
		return inputsErr(err)
	}
	if h.pin, err = managedPin(h.mi.Inputs); err != nil {
		return inputsErr(err)
	}
	h.holderPaths = managedHolderPaths(h.cfg.LaunchFolder, h.cfg.HookFolder, h.pin)
	return nil
}

// buildPlan is the rest of step 1: the host rows, the canary, the plan with
// the gate on the socket the holder bound, its checks, and the identities of
// the launch and hook folders.
func (h *holder) buildPlan() error {
	sources, present, err := h.cfg.Host.HostRows(h.pin)
	var walks []plan.SourceWalk
	if err == nil {
		walks, err = mountpoints.PlanWalks(h.pin)
	}
	if err == nil {
		h.pl, h.opt, err = h.cfg.build(managedPlanInput{in: h.mi.Inputs, pin: h.pin, hostSources: sources, present: present, walks: walks,
			gate: gateFor(h.cfg.HookFolder, h.cfg.Link.Gate(), h.cfg.Tuple)})
	}
	if err != nil || requireGate(h.pl, h.opt) != nil {
		return &refusal{wire.StartPlanMismatch, errors.Join(err, errors.New("no plan with a gate"))}
	}
	binds, err := h.pin.Binds()
	if err == nil {
		err = verifyManaged(h.pl, h.opt, h.mi.Inputs, h.pin)
	}
	if err == nil && assert.CheckHolderBinds(binds, h.holderPaths).Status != assert.StatusOK {
		err = errors.New("the plan binds a holder path")
	}
	if err != nil {
		return &refusal{wire.StartPlanMismatch, err}
	}
	if h.ids, err = assert.CollectIdentities([]string{h.cfg.LaunchFolder, h.cfg.HookFolder}, h.cfg.Host.Assert().Identity); err != nil {
		return &refusal{wire.StartNotQualified, err}
	}
	if h.canary, err = h.cfg.Host.NewCanary(); err != nil {
		return &refusal{wire.StartNotQualified, err}
	}
	return nil
}

// acceptLoop hands every connection of start.sock to the steps, which admit
// or close it. It ends when start.sock is closed or the start ends.
func (h *holder) acceptLoop(ctx context.Context, out chan<- LinkConn) {
	defer close(out)
	for {
		c, err := h.cfg.Link.Accept(ctx)
		if err != nil {
			return
		}
		select {
		case out <- c:
		case <-ctx.Done():
			c.Close()
			return
		}
	}
}

// admitted waits for the next connection that passes the peer check; a
// refused one is closed with no byte, and the wait goes on within its limit.
func (h *holder) admitted(timer <-chan time.Time) (LinkConn, error) {
	for {
		select {
		case c, ok := <-h.accepted:
			if !ok {
				return nil, errClosed
			}
			if c.Admit() != nil {
				c.Close()
				continue
			}
			return c, nil
		case <-timer:
			return nil, errTimeout
		case <-h.ctx.Done():
			return nil, h.ctx.Err()
		}
	}
}

// waitOn runs fn, which reads conn, within the timer: when the timer fires
// first, conn is closed and errTimeout returned. Every connection accepted
// meanwhile is closed with no byte.
func (h *holder) waitOn(timer <-chan time.Time, conn io.Closer, fn func() error) error {
	done := make(chan error, 1)
	go func() { done <- fn() }()
	for {
		select {
		case err := <-done:
			return err
		case c, ok := <-h.accepted:
			if ok {
				c.Close()
			} else {
				h.accepted = nil
			}
		case <-timer:
			conn.Close()
			<-done
			return errTimeout
		case <-h.ctx.Done():
			conn.Close()
			<-done
			return h.ctx.Err()
		}
	}
}

// frameTimer is the holder's first-byte hook: the rest of a frame comes
// within frameLimit, or the connection is closed.
func (h *holder) frameTimer(conn io.Closer, done *chan struct{}) func() {
	return func() {
		d := make(chan struct{})
		*done = d
		timer := h.cfg.After(frameLimit)
		go func() {
			select {
			case <-timer:
				conn.Close()
			case <-d:
			}
		}()
	}
}

// converse is steps 2 to 4: the starter's connection, hello and start; ready
// and launch; the gate connection and its admission byte.
func (h *holder) converse(starterTimer <-chan time.Time) error {
	c, err := h.admitted(starterTimer)
	if err != nil {
		return refused(wire.StartWorkloadSilent, "no starter connected in time")
	}
	h.starter = &StarterConn{LinkConn: c, rd: startwire.NewHolderReader(c)}
	var frameDone chan struct{}
	h.starter.rd.OnFirstByte(h.frameTimer(c, &frameDone))
	var body startwire.Body
	next := func() error {
		var err error
		body, err = h.starter.rd.Next()
		if frameDone != nil {
			close(frameDone)
			frameDone = nil
		}
		return err
	}
	stem, _ := StemOf(h.cfg.Tuple)
	switch err := h.waitOn(starterTimer, c, next); {
	case errors.Is(err, errTimeout) || errors.Is(err, io.EOF):
		return refused(wire.StartWorkloadSilent, "the starter sent no hello in time")
	case err != nil:
		return refused(wire.StartStarterRefused, "the starter's first frame is refused")
	}
	if hello, ok := body.(startwire.Hello); !ok || hello.Stem != stem {
		return refused(wire.StartStarterRefused, "the starter is not this launch's")
	}
	h.cfg.Status.Set(wire.StartStatus{Phase: wire.StartPreparing})
	l, err := launchWire(h.cfg.Tuple)
	if err != nil {
		return refused(wire.StartStarterRefused, "the launch has no wire form")
	}
	c2 := h.canary
	start := startwire.Start{
		V: startwire.Version, Launch: l, InputsSHA256: h.mi.SHA256, Gate: h.cfg.Link.Gate(),
		HolderFacts: startwire.HolderFacts{Paths: []string{h.cfg.LaunchFolder, h.cfg.HookFolder}, Identities: wireIDs(h.ids),
			Canary: startwire.Canary{TCP: c2.TCP, TCP2: c2.TCP2, Abstract: c2.Abstract}},
		Plan: planRef(h.pl),
	}
	if startwire.Write(c, start) != nil {
		return refused(wire.StartWorkloadSilent, "the starter is gone")
	}
	switch err := h.waitOn(h.cfg.After(readyLimit), c, next); {
	case errors.Is(err, errTimeout) || errors.Is(err, io.EOF):
		return refused(wire.StartWorkloadSilent, "the starter sent no ready in time")
	case err != nil:
		return refused(wire.StartStarterRefused, "the starter's ready is refused")
	}
	rdy, ok := body.(startwire.Ready)
	if !ok {
		return refused(wire.StartStarterRefused, "the starter ended before ready")
	}
	h.ready = rdy
	if err := h.checkReady(); err != nil {
		return err
	}
	if startwire.Write(c, startwire.LaunchOrder{V: startwire.Version, PlanDigest: h.pl.Digest}) != nil {
		return refused(wire.StartWorkloadSilent, "the starter is gone")
	}
	h.cfg.Status.Set(wire.StartStatus{Phase: wire.StartLaunched})
	if h.gate, err = h.admitted(h.cfg.After(gateLimit)); err != nil {
		return refused(wire.StartGateSilent, "no gate connection came in time")
	}
	if _, err := h.gate.Write([]byte{startwire.GateAdmit}); err != nil {
		return refused(wire.StartGateSilent, "the gate connection is gone")
	}
	return h.cfg.Link.Close()
}

// checkReady checks the starter's ready before launch: its plan is the
// holder's; its spec carries the plan's digest, exactly the holder paths, the
// identities and the canary the holder sent, and the runtime and the seccomp
// expectation of the holder's own pin (the outside checks of assertions 5 and
// 10 read them from the spec); both version lines pass the
// bubblewrap rule; it holds the lock; its walk was made and found nothing.
func (h *holder) checkReady() error {
	r := h.ready
	if r.Plan != planRef(h.pl) {
		return refused(wire.StartPlanMismatch, "the starter's plan is not the holder's")
	}
	spec, err := assert.DecodeSpecBytes(r.Spec)
	c := h.canary
	if err != nil || spec.Digest != h.pl.Digest || !slices.Equal(spec.HolderPaths, h.holderPaths) ||
		spec.LoopbackTCP != c.TCP || spec.LoopbackTCP2 != c.TCP2 || spec.AbstractSocket != c.Abstract ||
		spec.Runtime != h.pin.Runtime || spec.SeccompExpected != h.pin.SeccompEnabled() {
		return refused(wire.StartSpecRefused, "the starter's spec is not the one the holder's facts give")
	}
	for _, id := range h.ids {
		if !slices.Contains(spec.ForbiddenIdentities, id) {
			return refused(wire.StartSpecRefused, "the starter's spec lacks an identity the holder sent")
		}
	}
	h.spec = spec
	for _, line := range []string{r.Versions.Pasta, r.Versions.Bwrap} {
		if _, err := checkBwrapBindFD(line); err != nil {
			return refused(wire.StartStarterRefused, "a version line of the starter is refused")
		}
	}
	if !r.LockHeld || !r.Walk.Made || r.Walk.Problems != 0 {
		return refused(wire.StartStarterRefused, "the starter holds no lock, or its walk was not made or found a problem")
	}
	return nil
}
