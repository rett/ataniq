//go:build linux

package sandboxstart

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"ataniq/internal/leadholder/wire"
	"ataniq/internal/leadsandbox/assert"
	"ataniq/internal/leadsandbox/mountpoints"
	"ataniq/internal/leadsandbox/plan"
	"ataniq/internal/leadsandbox/profile"
	"ataniq/internal/leadsandbox/sandboxnet"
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
// record's tuple, the exact inputs bytes it checked before installing the filter,
// the workspace of the launcher's projects file, the launch and hook folders,
// the host-only seam, start.sock, the
// status, the unit facts of assertion 9 (WorkspaceLockHeld is filled from
// ready), the qualification records, the release seam and the clock (nil is
// time.After).
type HolderConfig struct {
	Binding                  wire.LaunchBinding // from the verified launch record
	InputsSHA256             string             // checked against the approved definition
	Intent                   LaunchIntent
	Evidence                 LaunchEvidence
	Tuple                    unitid.Tuple
	InputsRaw                []byte
	Workspace                string
	LaunchFolder, HookFolder string
	Host                     HolderHost
	Link                     StartLink
	Status                   HolderStatus
	Unit                     assert.ManagedUnit
	Records                  assert.QualificationRecords
	Release                  Releaser
	After                    func(time.Duration) <-chan time.Time
	// ApprovedWrapperSHA256 is the independent approval for the complete
	// v4 definition. InputsSHA256 still covers InputsRaw, its v3 projection.
	ApprovedWrapperSHA256 string
	// RenderGateDir is the host layout's folder of the render broker's gate
	// socket (hostlayout RenderSocketDir), which the holder's command gives:
	// this package cannot import the layout, because the probe imports it. A
	// file that names sources.render_gate_dir is refused unless it names
	// exactly this folder; with it empty, every file that names one is
	// refused. A file that names none binds no render gate, whatever this is.
	RenderGateDir string
	// RecordingsDir is the host layout's folder of the leads' recordings
	// (hostlayout RecordingsDir), the root above every project's folder, which
	// the holder's command gives: this package cannot import the layout,
	// because the probe imports it. Set, it must be an absolute, clean path
	// other than "/", or the start is refused, and it is a holder path that no
	// bind of the plan may reach, and the identities of it and its ancestors
	// are ones the spec must forbid (identityFolders); a folder that does not
	// exist yet gives none. The starter's command gives it to the starter
	// (WorkloadConfig.RecordingsDir), and the holder refuses a spec whose
	// holder paths are not its own, so the two halves must name the same
	// folder or both none. Empty, the holder paths and the identities are the
	// ones without it. The path is compared as written, never resolved: the
	// caller must give a folder whose real path is itself. The managed holder
	// (cmd/ataniq-holder, checkRecordingsFolder) refuses the start before it
	// calls RunHolder when the folder, or its deepest existing ancestor, is a
	// symbolic link, resolves elsewhere or cannot be looked up.
	RecordingsDir string

	build managedPlanFunc // nil is buildManagedPlan
	seams holderSeams     // every member nil outside the package's tests
}

// holderSeams are the hooks the package's tests use to wait on the readers
// at an instant no outside step shows. Every member is nil in every build, no
// non-test file sets one.
type holderSeams struct {
	// policyAndDelivery lets the fake starter exercise the steps after
	// revalidation. There is no production implementation.
	policyAndDelivery func(wire.LaunchSpec) bool
	delivery          DeliveryVerifier
	strictDelivery    DeliveryBinder // mutually exclusive with delivery
	// supervision is what a strict delivery is released under. Without it
	// a strict delivery is measured and never released.
	supervision releaseSupervision
	// starterWatched is called once, on the sequence's goroutine, right
	// after the starter's reader started, with its done channel.
	starterWatched func(done <-chan struct{})
	// beforeWrite is called once by release, on the sequence's goroutine,
	// after the peer checks and before the final canary drain, with the
	// gate reader's done channel.
	beforeWrite func(gateDone <-chan struct{})
	// drain wraps the final canary check in tests; afterChecks marks the
	// remaining instant between the peer checks and the release write.
	drain       func(func() assert.Result) assert.Result
	afterChecks func(gateDone <-chan struct{})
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

	// done is closed by the one reader RunHolder starts at launch, once it
	// saved the end it read or its error; nil when no reader was started.
	done chan struct{}
	end  startwire.End
	err  error
}

// WaitEnd gives the starter's last frame, its end. On the connection of a
// start RunHolder released it waits for the reader the start began at launch
// and returns that reader's result, the end it read or its error, the same on
// every call, reading nothing more. On a connection with no reader started it
// reads the frame itself. The caller must not read the connection itself.
func (s *StarterConn) WaitEnd() (startwire.End, error) {
	if s.done == nil {
		b, err := s.rd.Next()
		if err != nil {
			return startwire.End{}, err
		}
		return b.(startwire.End), nil
	}
	<-s.done
	return s.end, s.err
}

// watch starts the one reader of the starter's connection after launch: it
// reads the starter's next frame or the end of the connection, stops the frame
// timer as converse's reads do, so that the timer of a completed frame never
// closes the connection, saves the end or the error, and closes done.
func (s *StarterConn) watch(frameDone *chan struct{}) {
	s.done = make(chan struct{})
	go func() {
		defer close(s.done)
		b, err := s.rd.Next()
		if *frameDone != nil {
			close(*frameDone)
			*frameDone = nil
		}
		end, ok := b.(startwire.End)
		switch {
		case err != nil:
			s.err = err
		case !ok:
			s.err = errors.New("the starter's frame after launch is not its end")
		default:
			s.end = end
		}
	}()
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
	errTimeout      = errors.New("the wait ran out")
	errClosed       = errors.New("start.sock was closed")
	errStarterEnded = errors.New("the starter's reader ended")
)

type holder struct {
	ctx      context.Context
	cfg      HolderConfig
	rec      recorder
	accepted chan LinkConn
	stopAcc  context.CancelFunc
	starter  *StarterConn
	gate     LinkConn

	// starterEnd is the starter's reader's done from launch on (nil before
	// it): every wait from launch to the release write also ends on it.
	starterEnd <-chan struct{}

	// The gate reader, started after the report line, reads at most one
	// byte once; it saves its count and error and whether the release mark
	// was set when its read completed, then closes gateDone.
	gateDone  chan struct{}
	gateN     int
	gateErr   error
	gateAfter bool
	// releasing is set by release right before the release write.
	releasing atomic.Bool

	mi          ManagedInputs
	pin         profile.Inputs
	exes        []ExeRecord
	canary      *assert.Canary
	pl          *plan.Plan
	opt         plan.Options
	holderPaths []string
	// machineID is the lead's machine id as the holder works it out itself, ""
	// for an identity that shows none.
	machineID string
	ids       []assert.FileIdentity
	ready     startwire.Ready
	spec      assert.Spec
	line      []byte
	results   []assert.Result
	// waiver is the text of the waiver the judgement applied (managedJudge,
	// in devlaunch_linux.go and devlaunch_off_linux.go), "" when none.
	waiver string
	// supervision is the claimed authority of a strict delivery, nil
	// without one.
	supervision *supervised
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

// starterEnded is the refusal of a starter whose reader completed before the
// release frame was written: its end of file is workload-silent (the starter
// is gone, and its workspace lock with it), an end frame, a refused frame or
// another error starter-refused. The words hold no byte of the frame.
func (h *holder) starterEnded() error {
	if errors.Is(h.starter.err, io.EOF) {
		return refused(wire.StartWorkloadSilent, "the starter is gone before the release")
	}
	return refused(wire.StartStarterRefused, "the starter ended before the release")
}

// starterCheck looks at the starter's reader without waiting: nil unless it
// completed (and always nil before launch).
func (h *holder) starterCheck() error {
	select {
	case <-h.starterEnd:
		return h.starterEnded()
	default:
		return nil
	}
}

// RunHolder is the holder's half of a managed start (N7 2.6). Before any
// connection it reads root's file and judges it, checks the sources it can
// see, builds and verifies the plan with the gate, and makes the canary. It
// then takes the starter's connection, sends start, checks ready and sends
// launch; takes the gate connection, writes the admission byte and closes
// start.sock; reads the report line, verifies delivery for a spec launch,
// makes the outside checks and judges; and
// only after the daemon was served the judged phase, start.sock is gone and
// the release seam said so, writes one release frame bound to this attempt and
// shuts its sending side, and calls the start released only once a gate read
// that completed after that write read end of file. Anything the gate gives
// before the release (a byte, its end or a read error) refuses with gate-noise
// and writes no release; after it, a byte is gate-noise and any end but end of file, or
// none in time, is gate-unclosed. From launch to the release write the
// starter's connection is watched: the starter gone is workload-silent, an
// end or another frame from it starter-refused.
// A strict delivery, which only tests can install, is released only while a
// separate supervision holds (releaseSupervision).
// Every refusal sets the phase refused with its reason, closes both
// connections and start.sock, and returns a *ManagedError. It starts no
// process and asks no tool for its version.
func RunHolder(ctx context.Context, cfg HolderConfig) (HolderStarted, error) {
	if attempt := cfg.seams.delivery; attempt != nil {
		defer attempt.Close()
	}
	if pending := cfg.seams.strictDelivery; pending != nil {
		defer pending.Close()
	}
	if guard := cfg.seams.supervision; guard != nil {
		defer guard.Close()
	}
	if cfg.After == nil {
		cfg.After = time.After
	}
	if cfg.build == nil {
		cfg.build = buildManagedPlan
	}
	h := &holder{ctx: ctx, cfg: cfg, stopAcc: func() {}}
	starterTimer := cfg.After(starterLimit)
	defer func() { h.stopAcc() }()
	defer func() {
		if h.supervision != nil {
			h.supervision.end()
		}
	}()
	steps := []struct {
		name string
		fn   func() error
	}{
		{StepValidate, h.validate},
		{StepBuild, h.buildPlan},
		{StepLaunch, func() error {
			h.startAccept()
			return h.converse(starterTimer)
		}},
		{StepReadReport, h.readReport},
		{StepOutside, h.outside},
		{StepRelease, h.release},
	}
	for _, s := range steps {
		if err := s.fn(); err != nil {
			return h.fail(s.name, err)
		}
		h.rec.add(s.name, StepOK, nil)
	}
	h.canary.Close()
	r := h.ready
	r.Spec = nil
	return HolderStarted{
		Plan: h.pl, ProfileDigest: h.pl.Digest, Results: h.results, Steps: h.rec.list(),
		Executables: h.exes, Notes: r.Notes, Ready: r, Starter: h.starter,
	}, nil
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
// judgement, the sources the holder can see, the profile inputs and the lead's
// machine id.
func (h *holder) validate() error {
	inputsErr := func(err error) error {
		return &refusal{wire.StartNotQualified, errors.Join(ErrSandboxInputs, err)}
	}
	if err := checkRecordingsDir(h.cfg.RecordingsDir); err != nil {
		return &refusal{wire.StartNotQualified, err}
	}
	raw := h.cfg.InputsRaw
	m, err := managedprovision.Decode(raw)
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
	if err := h.checkLaunch(); err != nil {
		return err
	}
	// The render gate is root's to name and the layout's to place: the
	// starter reads the same bytes (start.inputs_sha256), so a folder the
	// holder refuses here is bound by neither half.
	if d := h.mi.Inputs.Sources.RenderGateDir; d != "" && d != h.cfg.RenderGateDir {
		return inputsErr(errors.New("sources.render_gate_dir is not the host layout's render gate folder"))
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
	if h.machineID, err = h.mi.Inputs.leadMachineID(h.cfg.Workspace, h.cfg.Host.Assert()); err != nil {
		return &refusal{wire.StartNotQualified, err}
	}
	h.holderPaths = managedHolderPaths(h.cfg.LaunchFolder, h.cfg.HookFolder, h.cfg.RecordingsDir, h.pin)
	return nil
}

// identityFolders are the folders whose identities, and their ancestors', the
// holder collects, sends to the starter and requires of the spec's forbidden
// identities (checkReady): the launch and hook folders, then the recordings
// folder when the command gave one. A folder or an ancestor that does not
// exist gives no identity and no refusal (assert.CollectIdentities skips it),
// as in the starter's own collection, which reads the same holder paths by the
// same function (specBytes, assert.IdentityPaths). With no recordings folder
// the list is the two folders alone.
func (h *holder) identityFolders() []string {
	out := []string{h.cfg.LaunchFolder, h.cfg.HookFolder}
	if h.cfg.RecordingsDir != "" {
		out = append(out, h.cfg.RecordingsDir)
	}
	return out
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
	if err == nil {
		err = checkHolderPaths(binds, h.pl, h.holderPaths)
	}
	if err != nil {
		return &refusal{wire.StartPlanMismatch, err}
	}
	if h.ids, err = assert.CollectIdentities(h.identityFolders(), h.cfg.Host.Assert().Identity); err != nil {
		return &refusal{wire.StartNotQualified, err}
	}
	if h.canary, err = h.cfg.Host.NewCanary(); err != nil {
		return &refusal{wire.StartNotQualified, err}
	}
	return nil
}

// startAccept starts an accept loop of start.sock, which hands every
// connection to the steps through h.accepted.
func (h *holder) startAccept() {
	ctx, stop := context.WithCancel(h.ctx)
	out := make(chan LinkConn)
	h.accepted, h.stopAcc = out, stop
	go h.acceptLoop(ctx, out)
}

// closeAccepted ends the accept loop and closes, with no byte, every
// connection it accepted that no step took. The holder calls it before it
// writes launch and starts a new loop after: a connection accepted before
// launch was written can never become the gate.
func (h *holder) closeAccepted() {
	h.stopAcc()
	if h.accepted == nil {
		return // the loop ended and waitOn saw it
	}
	for c := range h.accepted {
		c.Close()
	}
}

// acceptLoop hands every connection of start.sock to the steps, which admit
// or close it. It ends when start.sock is closed or the start ends; a
// connection it holds when ctx ends is closed with no byte.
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
// After launch the wait also ends when the starter's reader completed.
func (h *holder) admitted(timer <-chan time.Time) (LinkConn, error) {
	for {
		select {
		case <-h.starterEnd:
			return nil, errStarterEnded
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
// first, conn is closed and errTimeout returned; after launch, when the
// starter's reader completes first, conn is closed and errStarterEnded
// returned. Every connection accepted meanwhile is closed with no byte.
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
		case <-h.starterEnd:
			conn.Close()
			<-done
			return errStarterEnded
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
	h.closeAccepted()
	if startwire.Write(c, startwire.LaunchOrder{V: startwire.Version, PlanDigest: h.pl.Digest}) != nil {
		return refused(wire.StartWorkloadSilent, "the starter is gone")
	}
	// From launch to the release write one reader watches the starter.
	h.starter.watch(&frameDone)
	h.starterEnd = h.starter.done
	if h.cfg.seams.starterWatched != nil {
		h.cfg.seams.starterWatched(h.starterEnd)
	}
	h.startAccept()
	h.cfg.Status.Set(wire.StartStatus{Phase: wire.StartLaunched})
	if h.gate, err = h.admitted(h.cfg.After(gateLimit)); err != nil {
		if errors.Is(err, errStarterEnded) {
			return h.starterEnded()
		}
		return refused(wire.StartGateSilent, "no gate connection came in time")
	}
	if _, err := h.gate.Write([]byte{startwire.GateAdmit}); err != nil {
		return refused(wire.StartGateSilent, "the gate connection is gone")
	}
	if h.cfg.Link.Close() != nil {
		return refused(wire.StartNoRelease, "start.sock could not be closed")
	}
	return nil
}

// checkReady checks the starter's ready before launch: its plan is the
// holder's; its spec carries the plan's digest, exactly the holder paths, the
// identities and the canary the holder sent, and the runtime, the identity mode
// that assertion 2 checks and the seccomp expectation of the holder's own pin (the outside checks of assertions 5 and
// 10 read them from the spec), and the lead's machine id as the holder worked it
// out itself, and the place of the Qargi records that the pin has; its spec names
// the pin's network policy, which must be the one of managed starts, with exactly
// that policy's sentinels in their order, and marks no assertion optional (assertion 12 is only as good as
// the addresses the probe was given); both version lines pass the bubblewrap
// rule; it holds the lock; its walk was made and found nothing.
func (h *holder) checkReady() error {
	r := h.ready
	if r.Plan != planRef(h.pl) {
		return refused(wire.StartPlanMismatch, "the starter's plan is not the holder's")
	}
	spec, err := assert.DecodeSpecBytes(r.Spec)
	c := h.canary
	if err != nil || spec.Digest != h.pl.Digest || !slices.Equal(spec.HolderPaths, h.holderPaths) ||
		spec.LoopbackTCP != c.TCP || spec.LoopbackTCP2 != c.TCP2 || spec.AbstractSocket != c.Abstract ||
		spec.Runtime != h.pin.Runtime || spec.Identity != assert.SpecIdentity(h.pin) || spec.MachineID != h.machineID ||
		spec.QargiRecords != assert.SpecRecords(h.pin) || spec.SeccompExpected != h.pin.SeccompEnabled() {
		return refused(wire.StartSpecRefused, "the starter's spec is not the one the holder's facts give")
	}
	for _, id := range h.ids {
		if !slices.Contains(spec.ForbiddenIdentities, id) {
			return refused(wire.StartSpecRefused, "the starter's spec lacks an identity the holder sent")
		}
	}
	if err := h.checkNetwork(spec); err != nil {
		return err
	}
	if len(spec.Optional) != 0 {
		return refused(wire.StartSpecRefused, "the starter's spec marks an assertion optional")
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

// networkLock is the lock of checkNetwork by content: a policy that no check
// from inside can prove ([sandboxnet.Policy.Provable]), whatever its name,
// would agree with a spec that asks the probe to check nothing.
func networkLock(policy sandboxnet.Policy) error {
	if !policy.Provable() {
		return refused(wire.StartSpecRefused, "the holder's own network policy has nothing to check")
	}
	return nil
}

// checkNetwork compares the network policy and the sentinels of the starter's
// spec with the holder's own, made from its pin. managedPin already refuses a
// pin with another policy than managedPolicy; this is the second lock, without
// which a pin and a spec that are both open would agree, and the start would
// pass with no limit checked.
func (h *holder) checkNetwork(spec assert.Spec) error {
	policy, err := h.pin.NetworkPolicy()
	if err != nil || policy.Name() != managedPolicy {
		return refused(wire.StartSpecRefused, "the holder's own network policy is not the one of managed starts")
	}
	if err := networkLock(policy); err != nil {
		return err
	}
	denied, allowed := assert.NetworkSentinels(policy)
	if spec.NetworkPolicy != policy.Name() || !slices.Equal(spec.NetworkDenied, denied) || spec.NetworkAllowed != allowed {
		return refused(wire.StartSpecRefused, "the starter's spec does not hold the network policy's sentinels")
	}
	return nil
}

// readReport is step 5: the one report line, one byte at a time up to the
// first LF and never a byte past it. It then starts the gate reader, whose
// result, whatever it is, refuses the start before the release, and only end
// of file lets it be released after.
func (h *holder) readReport() error {
	line := make([]byte, 0, 512)
	read := func() error {
		var b [1]byte
		for len(line) < assert.MaxReportLineBytes {
			if _, err := io.ReadFull(h.gate, b[:]); err != nil {
				return err
			}
			if line = append(line, b[0]); b[0] == '\n' {
				return nil
			}
		}
		return errors.New("the report line is too long")
	}
	switch err := h.waitOn(h.cfg.After(time.Duration(h.mi.Inputs.TimeLimitSeconds)*time.Second), h.gate, read); {
	case errors.Is(err, errStarterEnded):
		return h.starterEnded()
	case errors.Is(err, errTimeout):
		return refused(wire.StartReportTimeout, "no report line came in time")
	case err != nil:
		return refused(wire.StartInsideFailed, "the gate ended without a report line")
	}
	rep, err := assert.ParseProbeLine(line)
	switch {
	case err != nil:
		return refused(wire.StartInsideFailed, "the report line is refused")
	case rep.Digest != h.spec.Digest:
		return refused(wire.StartSpecRefused, "the report is for another spec")
	}
	h.line, h.results = line, rep.Results
	h.cfg.Status.Set(wire.StartStatus{Phase: wire.StartReported})
	h.gateDone = make(chan struct{})
	go func() {
		var b [1]byte
		n, err := h.gate.Read(b[:])
		h.gateN, h.gateErr, h.gateAfter = n, err, h.releasing.Load()
		close(h.gateDone)
	}()
	// checkLaunch already restricted proofOnly to an explicit dev waiver.
	if h.cfg.Evidence.proofOnly {
		return nil
	}
	return h.verifyDelivery(rep)
}

// gateBeforeRelease is the refusal of a gate read that completed before the
// release was written: a byte, the end or an error, all gate-noise (N7 2.3:
// after the report line the gate may give only end of file, and only after
// the release).
func (h *holder) gateBeforeRelease() error {
	if h.gateN > 0 {
		return refused(wire.StartGateNoise, "a byte came on the gate before the release")
	}
	return refused(wire.StartGateNoise, "the gate ended before the release")
}

// outside is step 6: the outside checks with the managed form of assertion 9,
// and the judgement.
func (h *holder) outside() error {
	binds, err := h.pin.Binds()
	if err != nil {
		return refused(wire.StartOutsideFailed, "the bind table cannot be read")
	}
	unit := h.cfg.Unit
	unit.WorkspaceLockHeld = h.ready.LockHeld
	in := h.mi.Inputs
	outs := assert.RunOutside(assert.OutsideInput{
		Spec: h.spec, Role: in.LayoutRole, Version: in.RuntimeVersion, Now: h.cfg.Host.Now(),
		Binds: binds, HolderPaths: h.holderPaths, Canary: h.canary,
		Walk: walkFromWire(h.ready.Walk, true, "the starter's walk; the previous instance is proven by the launcher's record and the workspace lock"),
		Sys:  h.cfg.Host.Assert(), Managed: &unit, Records: h.cfg.Records,
	})
	inside := len(h.results)
	full := assert.Report{Version: assert.ReportVersion, Digest: h.spec.Digest, Results: h.results}.With(outs...)
	h.results = full.Results
	waiver, problems := managedJudge(full, h.spec)
	if len(problems) == 0 {
		// The lock of assertion 9 is the starter's: a starter gone since
		// ready is never judged.
		if err := h.beforeJudgement(); err != nil {
			return err
		}
		h.waiver = waiver
		h.cfg.Status.Set(wire.StartStatus{Phase: wire.StartJudged})
		return nil
	}
	reason, words := refusalReason(full, inside, h.spec, problems)
	return refused(reason, words+problemText(problems))
}

// refusalReason chooses the reason, and its words, of a start that managedJudge
// refused: problems is what it gave for the whole report full, whose first
// inside results are the probe's. It is called only when there are problems and
// gives a refusal in every case, so it cannot allow a start.
//
// not-qualified means that assertion 10 is itself a problem: a result of it is
// not ok, and managedJudge gives fewer problems for a copy of the report in
// which every result of assertion 10 is ok and nothing else is changed. A
// result of it that the build excuses adds no problem, so the reason is then
// that of the check that refused the start.
func refusalReason(full assert.Report, inside int, spec assert.Spec, problems []string) (reason wire.StartReason, words string) {
	passed, open := full, false
	passed.Results = slices.Clone(full.Results)
	for i := range passed.Results {
		if r := &passed.Results[i]; r.Number == 10 && r.Status != assert.StatusOK {
			r.Status, open = assert.StatusOK, true
		}
	}
	if open {
		if _, rest := managedJudge(passed, spec); len(rest) < len(problems) {
			return wire.StartNotQualified, "assertion 10 is not ok"
		}
	}
	for _, r := range full.Results[:inside] {
		if r.Status == assert.StatusFailed {
			return wire.StartInsideFailed, "an inside check failed"
		}
	}
	return wire.StartOutsideFailed, "the outside checks do not allow the start"
}

// maxProblemText bounds the text of the judgement's problems that a refusal
// carries.
const maxProblemText = 480

// problemText is the judgement's problems as the tail of a refusal's text:
// "; " then the problems joined by "; ", cut to maxProblemText. It is text of
// the error only; the holder's words and the wire carry the reason alone.
func problemText(problems []string) string {
	if len(problems) == 0 {
		return ""
	}
	s := "; " + strings.Join(problems, "; ")
	if len(s) > maxProblemText {
		s = s[:maxProblemText]
	}
	return s
}

// release is steps 7 and 8: the judged answer served, start.sock gone, the
// seam asked once; then one bound frame in one write, the sending side shut,
// and the end of the gate within its limit. Only end of file read after the
// release write counts as the gate's end: anything the gate reader gave before
// it refuses the start with no release written, a result that comes while the
// seam decides included (decide ends the decision then). From launch to the
// release write the starter is watched too: its end or its frame refuses
// (starterEnded), in every wait and at the checks before judged and before
// the write.
//
// One instant remains: a holder cannot check a socket and write it in one
// step. A byte or an end that the gate reader saw complete before the release
// was marked is refused in the wait after the write, gate-noise after a
// release (the daemon's receipt is then uncertain); a byte that arrives while
// the decision is pending writes no frame. Only a read that completes
// after the mark and before the write itself is taken for one after the release.
//
// A strict delivery also needs its claimed supervision in every wait and check,
// and the authority's confirmation before released (releaseSupervision).
func (h *holder) release() error {
	base, lapsed := h.ctx, (<-chan struct{})(nil) // nil is never ready
	if s := h.supervision; s != nil {
		base, lapsed = s.ctx, s.ctx.Done()
	} else if h.cfg.seams.strictDelivery != nil {
		return refused(wire.StartNoRelease, "a strict delivery has no release supervision")
	}
	unsupervised := func() error {
		return refused(wire.StartNoRelease, "the release supervision ended before the release")
	}
	sctx, cancel := context.WithCancel(base)
	defer cancel()
	served := make(chan error, 1)
	go func() { served <- h.cfg.Status.JudgedServed(sctx) }()
	timer := h.cfg.After(servedLimit)
	select {
	case err := <-served:
		if err != nil && h.supervisionHolds() {
			return refused(wire.StartDaemonSilent, "the judged answer was not served")
		}
	case <-h.gateDone:
		return h.gateBeforeRelease()
	case <-h.starterEnd:
		return h.starterEnded()
	case <-timer:
		return refused(wire.StartDaemonSilent, "no judged answer was served in time")
	case <-lapsed:
	}
	cancel()
	if !h.supervisionHolds() {
		return unsupervised()
	}
	if gone, err := h.cfg.Link.Gone(); err != nil || !gone {
		return refused(wire.StartNoRelease, "start.sock is not gone")
	}
	select {
	case <-h.gateDone:
		return h.gateBeforeRelease()
	default:
	}
	if err := h.starterCheck(); err != nil {
		return err
	}
	sum := sha256.Sum256(h.line)
	req := ReleaseRequest{ProfileDigest: h.pl.Digest, SpecDigest: h.pl.Digest, ReportSHA256: hex.EncodeToString(sum[:]), Waiver: h.waiver, Results: h.results}
	// A loss since the last look, inside Gone included, asks nothing: the
	// watcher that cancels base may not have run yet.
	if !h.supervisionHolds() {
		return unsupervised()
	}
	askErr := h.decide(base, req)
	var frame []byte
	frameErr := askErr
	if askErr == nil {
		frame, frameErr = assert.BoundReleaseFrame(assert.ReleaseBinding{RoleEpoch: h.cfg.Tuple.Launch.Epoch, Intent: h.cfg.Tuple.Launch.Intent, Digest: h.pl.Digest}, h.line)
	}
	// Check the peers before handling the decision and draining the canary.
	// From the write on the starter is not watched: its end is the lead's
	// end, which WaitEnd reports.
	select {
	case <-h.gateDone:
		return h.gateBeforeRelease()
	default:
	}
	if err := h.starterCheck(); err != nil {
		return err
	}
	switch {
	case !h.supervisionHolds():
		return unsupervised()
	case askErr != nil:
		return refused(wire.StartNoRelease, "the release seam gave no release")
	case frameErr != nil:
		return refused(wire.StartNoRelease, "no release frame can be made")
	}
	if h.cfg.seams.beforeWrite != nil {
		h.cfg.seams.beforeWrite(h.gateDone)
	}
	// The probe reported before outside, but the release decision can wait.
	// Check the same listeners once more at the write boundary.
	check := func() assert.Result { return assert.CheckCanary(h.canary) }
	var r assert.Result
	if h.cfg.seams.drain != nil {
		r = h.cfg.seams.drain(check)
	} else {
		r = check()
	}
	if r.Status != assert.StatusOK {
		return refused(wire.StartOutsideFailed, "assertion 3 ("+r.ID+") before release: "+r.Detail)
	}
	select {
	case <-h.gateDone:
		return h.gateBeforeRelease()
	default:
	}
	if err := h.starterCheck(); err != nil {
		return err
	}
	if h.cfg.seams.afterChecks != nil {
		h.cfg.seams.afterChecks(h.gateDone)
	}
	// The last look before a strict release: the peers, the caller's
	// cancellation and the authority.
	if h.supervision != nil {
		if err := h.beforeJudgement(); err != nil {
			return err
		}
	}
	h.releasing.Store(true)
	if h.supervision != nil {
		if err := h.writeSupervised(frame); err != nil {
			return err
		}
	} else {
		if _, err := h.gate.Write(frame); err != nil {
			return refused(wire.StartGateUnclosed, "the release frame could not be written")
		}
		if h.gate.CloseWrite() != nil {
			return refused(wire.StartGateUnclosed, "the gate's sending side could not be shut")
		}
	}
	select {
	case <-h.gateDone:
	case <-h.cfg.After(endLimit):
		return refused(wire.StartGateUnclosed, "the gate did not end after the release")
	case <-lapsed:
	}
	if !h.supervisionHolds() {
		return refused(wire.StartGateUnclosed, "the release supervision ended after the write, so the release is uncertain")
	}
	switch {
	case !h.gateAfter:
		// The read completed before the mark: it is not the gate's end.
		return h.gateBeforeRelease()
	case h.gateN > 0:
		return refused(wire.StartGateNoise, "a byte came on the gate after the release")
	case !errors.Is(h.gateErr, io.EOF):
		// Only end of file proves the inside probe closed its end.
		return refused(wire.StartGateUnclosed, "the gate did not end after the release")
	}
	if err := h.confirmRelease(); err != nil {
		return err
	}
	// Under supervision a phase that was not taken is not a confirmed release.
	if err := h.cfg.Status.Set(wire.StartStatus{Phase: wire.StartReleased}); err != nil && h.supervision != nil {
		return refused(wire.StartGateUnclosed, "the released phase was not set, so the release is uncertain")
	}
	h.gate.Close()
	return nil
}

// decide asks the release seam once, on the sequence's goroutine, under a
// context of its own: while the seam decides, one watcher cancels that
// context when the gate reader or the starter's reader is done, and the seam
// must then return
// (Releaser). Once the ask returned, the watcher is stopped and has exited
// before decide returns, so that from then on the sequence's goroutine alone
// looks at the readers and writes the gate.
func (h *holder) decide(ctx context.Context, req ReleaseRequest) error {
	return h.withPeers(ctx, func(ctx context.Context) error {
		return (&releaseAsk{r: h.cfg.Release}).ask(ctx, req)
	})
}

// withPeers cancels a synchronous operation when either reader ends.
// The caller checks both readers again after the watcher exits.
func (h *holder) withPeers(ctx context.Context, fn func(context.Context) error) error {
	actx, cancel := context.WithCancel(ctx)
	defer cancel()
	returned, stopped := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(stopped)
		select {
		case <-h.gateDone:
			cancel()
		case <-h.starterEnd:
			cancel()
		case <-returned:
		}
	}()
	err := fn(actx)
	close(returned)
	<-stopped
	return err
}
