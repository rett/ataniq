package leaddaemon

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"ataniq/internal/activation"
	"ataniq/internal/assignment"
	"ataniq/internal/assignment/launchrec"
	"ataniq/internal/controljournal"
	"ataniq/internal/homegate"
	"ataniq/internal/homegate/frame"
	"ataniq/internal/launcher/brokerwire"
	"ataniq/internal/launcher/client"
	"ataniq/internal/leadholder/sandboxstart"
	"ataniq/internal/leadholder/wire"
	"ataniq/internal/leadlifecycle"
	"ataniq/internal/leadregistry"
	"ataniq/internal/leadrole"
	"ataniq/internal/leadunit"
	"ataniq/internal/unitid"
)

// The drive's tests run the drive over a fake lifecycle that writes what the
// bound start and the workload's start would write into the rig's real
// registry, a fake holder made of wire's holder halves (the PK-4 client's
// rig) behind net.Pipe, the real secrets' table and a fake clock. The
// lifecycle's own calls are proven in internal/leadlifecycle.

const dvProject = "project" // the PK-4 rig's trial is for project/lead

// dvCall is one call of the fake lifecycle.
type dvCall struct {
	op     string
	launch assignment.LaunchID
	rule   leadlifecycle.RetireRule
}

// dvLife is the fake lifecycle.
type dvLife struct {
	x *dvRig

	mu    sync.Mutex
	calls []dvCall
	// boundErr ends the bound start before the bind; boundAfter after it.
	boundErr, boundAfter error
	workErr              error
	closeRes             leadlifecycle.CloseResult
	closeErr             error
	// afterWorkload is the registry's revision once the workload was
	// observed.
	afterWorkload uint64
	// held is the launch's secret as the table held it at the close.
	held *heldSecret
}

func (l *dvLife) log(c dvCall) {
	l.mu.Lock()
	l.calls = append(l.calls, c)
	l.mu.Unlock()
}

func (l *dvLife) count(op string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	n := 0
	for _, c := range l.calls {
		if c.op == op {
			n++
		}
	}
	return n
}

func (l *dvLife) closes() []dvCall {
	l.mu.Lock()
	defer l.mu.Unlock()
	var out []dvCall
	for _, c := range l.calls {
		if c.op == "close" {
			out = append(out, c)
		}
	}
	return out
}

// StartBound records the launch, the holder requested, makes its handle
// through the drive's launcher seam (which draws the secret of an armed
// start), then the holder observed and the outcome launched.
func (l *dvLife) StartBound(ctx context.Context, req leadlifecycle.BoundStart) (leadregistry.Entry, error) {
	l.log(dvCall{op: "bound"})
	x := l.x
	if l.boundErr != nil {
		return leadregistry.Entry{}, l.boundErr
	}
	if req.BeforeBind != nil {
		if err := req.BeforeBind(ctx); err != nil {
			return leadregistry.Entry{}, fmt.Errorf("%w: %w", leadlifecycle.ErrRecheck, err)
		}
	}
	line, in := x.r.launch(dvProject)
	x.line = line
	b, err := bindingOf(line)
	if err != nil {
		x.t.Error(err)
	}
	x.mu.Lock()
	x.binding = b
	x.mu.Unlock()
	id := assignment.LaunchID{Epoch: in.Epoch, Intent: in.ID}
	if _, err := x.r.reg.RecordDispatch(x.role, id, unitid.Holder, leadregistry.DispatchChange{Stage: leadregistry.StageRequested}); err != nil {
		return leadregistry.Entry{}, err
	}
	if _, err := x.funcs.Launch(line); err != nil {
		return leadregistry.Entry{}, fmt.Errorf("%w: the handle: %w", leadlifecycle.ErrStartFailed, err)
	}
	if l.boundAfter != nil {
		e, _ := x.r.reg.Get(x.role)
		return e, l.boundAfter
	}
	if _, err := x.r.reg.RecordDispatch(x.role, id, unitid.Holder, leadregistry.DispatchChange{
		Stage: leadregistry.StageObserved, InvocationID: "inv-holder", ControlGroupPath: dtCgroup}); err != nil {
		return leadregistry.Entry{}, err
	}
	return x.r.reg.RecordOutcomeWith(x.role, in.ID, in.Epoch, leadregistry.OutcomeLaunched,
		leadregistry.UnitEvidence{InvocationID: "inv-holder", ControlGroupPath: dtCgroup}, leadregistry.OutcomeOptions{})
}

func (l *dvLife) StartWorkload(ctx context.Context, role leadrole.Role, launch assignment.LaunchID) (leadregistry.Entry, error) {
	l.log(dvCall{op: "workload", launch: launch})
	x := l.x
	if _, err := x.r.reg.RecordDispatch(role, launch, unitid.Workload, leadregistry.DispatchChange{Stage: leadregistry.StageRequested}); err != nil {
		return leadregistry.Entry{}, err
	}
	if l.workErr != nil {
		x.r.reg.RecordDispatch(role, launch, unitid.Workload, leadregistry.DispatchChange{Stage: leadregistry.StageRefused})
		e, _ := x.r.reg.Get(role)
		return e, fmt.Errorf("%w: the workload: %w", leadlifecycle.ErrStartFailed, l.workErr)
	}
	if _, err := x.r.reg.RecordDispatch(role, launch, unitid.Workload, leadregistry.DispatchChange{
		Stage: leadregistry.StageObserved, InvocationID: "inv-workload", ControlGroupPath: "/test.slice/workload-fixture.service"}); err != nil {
		return leadregistry.Entry{}, err
	}
	l.mu.Lock()
	l.afterWorkload, _ = x.r.reg.Revision()
	l.mu.Unlock()
	return x.r.reg.Get(role)
}

func (l *dvLife) CloseLaunch(ctx context.Context, role leadrole.Role, launch assignment.LaunchID, opt leadlifecycle.CloseOptions) (leadlifecycle.CloseResult, error) {
	l.log(dvCall{op: "close", launch: launch, rule: opt.Retire})
	if rec, err := launchrec.Decode(l.x.line); err == nil {
		l.x.secrets.t.mu.Lock()
		h := l.x.secrets.t.entries[rec.Unit.Name]
		l.x.secrets.t.mu.Unlock()
		l.mu.Lock()
		l.held = h
		l.mu.Unlock()
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.closeRes, l.closeErr
}

// dvClosed is a close that closed both names and retired.
var dvClosed = leadlifecycle.CloseResult{
	Holder:   leadlifecycle.NameState{Consumed: true, Sent: true, Closed: "gone"},
	Workload: leadlifecycle.NameState{Consumed: true, Closed: "fenced"},
	Stopped:  true, Retired: true,
}

// dvSecrets is the real table, counted.
type dvSecrets struct {
	t                     *launchSecrets
	mu                    sync.Mutex
	draws, reads, forgets int
}

func (s *dvSecrets) draw(h string) ([]byte, error) {
	s.mu.Lock()
	s.draws++
	s.mu.Unlock()
	return s.t.draw(h)
}

func (s *dvSecrets) secret(h string) ([]byte, bool) {
	s.mu.Lock()
	s.reads++
	s.mu.Unlock()
	return s.t.secret(h)
}

func (s *dvSecrets) forget(h string) {
	s.mu.Lock()
	s.forgets++
	s.mu.Unlock()
	s.t.forget(h)
}

func (s *dvSecrets) counts() (int, int, int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.draws, s.reads, s.forgets
}

// dvRig is one drive over the fakes.
type dvRig struct {
	t       *testing.T
	r       *mrRig
	role    leadrole.Role
	life    *dvLife
	d       *managedDrive
	clock   *leadunit.FakeClock
	secrets *dvSecrets
	broker  *mrBroker
	funcs   leadlifecycle.LauncherFuncs
	net     *pk4Net
	trial   *pk4Trial
	floor   []byte

	mu      sync.Mutex
	logs    []string
	line    []byte
	binding wire.LaunchBinding
	act     activation.State
	reads   int
}

func newDVRig(t *testing.T) *dvRig {
	t.Helper()
	r := newMRRig(t)
	x := &dvRig{t: t, r: r, role: r.define(dvProject), clock: leadunit.NewFakeClock(dtT0), broker: newMRBroker(), floor: []byte("2\n"),
		act: activation.State{Status: activation.Valid, Verified: &activation.Verified{Digest: mrHex("44556677")}}}
	x.life = &dvLife{x: x, closeRes: dvClosed}
	x.secrets = &dvSecrets{t: newLaunchSecrets(bytes.NewReader(bytes.Repeat(pk4Secret[:1], 64*wire.LaunchAuthSecretSize)))}
	x.d = newManagedDrive(&managedDrive{
		life: x.life, reg: r.reg, snapshot: x.snapshot, secrets: x.secrets, clock: x.clock,
		logf: func(format string, a ...any) {
			x.mu.Lock()
			x.logs = append(x.logs, fmt.Sprintf(format, a...))
			x.mu.Unlock()
		},
		ptrace: func() ([]byte, error) { x.mu.Lock(); defer x.mu.Unlock(); x.reads++; return x.floor, nil },
		readActivation: func() activation.State {
			x.mu.Lock()
			defer x.mu.Unlock()
			return x.act
		},
		openDial: func(context.Context, string, string) (holderDialer, error) { return dvDialer{x.net}, nil },
		timeout:  5 * time.Second,
	})
	x.funcs = x.d.launcherFuncs(x.broker.client(t))
	return x
}

type dvDialer struct{ n *pk4Net }

func (d dvDialer) Dial(ctx context.Context) (net.Conn, error) { return d.n.dial(ctx) }
func (d dvDialer) Close() error                               { return nil }

// snapshot is the home's snapshot with the project's row and its holder.
func (x *dvRig) snapshot() *homegate.SnapshotBody {
	return &homegate.SnapshotBody{Rows: []homegate.SnapshotRow{mrRow(x.t, x.r, dvProject)}}
}

// grant is the root desk's approved grant of the project's lead.
func (x *dvRig) grant() StartGrant {
	return x.r.rootGrant(dvProject)
}

// rechecks are the starter's rechecks of the grant.
func (x *dvRig) rechecks() StartRechecks {
	s := &ManagedStarter{desk: noDesk{}, reg: x.r.reg}
	return s.startRechecks(x.grant())
}

// fake is a holder of the bound launch.
func (x *dvRig) fake() *pk4Fake {
	f := pk4NewFake(x.t)
	x.mu.Lock()
	f.binding = x.binding
	x.mu.Unlock()
	f.status.Epoch, f.status.Lead = f.binding.Epoch, f.binding.Role
	return f
}

// at is a holder end that answers its status with the phase.
func (x *dvRig) at(phase wire.StartPhase, reason ...wire.StartReason) pk4Peer {
	return func(conn net.Conn, r *wire.Reader, s *pk4Seen) {
		f := x.fake()
		st := wire.StartStatus{Phase: phase}
		if len(reason) > 0 {
			st.Reason = reason[0]
		}
		f.status.Start = &st
		f.peer(conn, r, s)
	}
}

// agree is a holder end that agrees to the trial's spec.
func (x *dvRig) agree() pk4Peer {
	return func(conn net.Conn, r *wire.Reader, s *pk4Seen) {
		f := x.trial.fake(x.t)
		x.mu.Lock()
		f.binding = x.binding
		x.mu.Unlock()
		f.peer(conn, r, s)
	}
}

// withSpec gives the drive a test spec producer: the PK-4 rig's trial, for
// the bound launch.
func (x *dvRig) withSpec() {
	x.trial = pk4NewTrial(x.t)
	x.d.spec = func(_ context.Context, b wire.LaunchBinding) (pk4LaunchInput, error) {
		x.trial.spec.Epoch, x.trial.spec.IntentID = b.Epoch, b.Intent
		x.trial.encode(x.t)
		return x.trial.in, nil
	}
}

// holder sets the holder's ends, connection by connection.
func (x *dvRig) holder(peers ...pk4Peer) { x.net = pk4NewNet(peers...) }

// run drives the grant with the fake clock moved step at a time whenever the
// drive waits on it.
func (x *dvRig) run(g StartGrant, step time.Duration) DriveResult {
	x.t.Helper()
	if x.net == nil {
		x.holder(pk4Silent)
	}
	done := make(chan DriveResult, 1)
	go func() { done <- x.d.Drive(context.Background(), g, x.rechecks()) }()
	deadline := time.Now().Add(60 * time.Second)
	for {
		select {
		case res := <-done:
			return res
		default:
		}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Millisecond)
		if x.clock.BlockUntil(ctx, 1) == nil {
			x.clock.Advance(step)
		}
		cancel()
		if time.Now().After(deadline) {
			x.t.Fatal("the drive did not end in 60 s of real time")
		}
	}
}

func (x *dvRig) drive() DriveResult { return x.run(x.grant(), pollInterval) }

func (x *dvRig) log() string {
	x.mu.Lock()
	defer x.mu.Unlock()
	return strings.Join(x.logs, "\n")
}

func (x *dvRig) holderName() string {
	rec, err := launchrec.Decode(x.line)
	if err != nil {
		x.t.Fatal(err)
	}
	return rec.Unit.Name
}

func wantResult(t *testing.T, got DriveResult, result, reason string) {
	t.Helper()
	if got.Result != result || got.Reason != reason {
		t.Fatalf("result %s %s, want %s %s", got.Result, got.Reason, result, reason)
	}
}

// wantClosed checks that the launch was closed once at once after a failure,
// its secret forgotten.
func (x *dvRig) wantClosed(res DriveResult) {
	x.t.Helper()
	cl := x.life.closes()
	if len(cl) != 1 || cl[0].rule != leadlifecycle.RetireWhenClosed || cl[0].launch.Intent != res.Launch.Intent || res.Launch.Intent == "" {
		x.t.Fatalf("closes %+v of launch %v, want one that retires when closed", cl, res.Launch)
	}
	if _, ok := x.secrets.t.secret(x.holderName()); ok {
		x.t.Fatal("the launch's secret is still held")
	}
	if x.d.closer.holds(x.role) {
		x.t.Fatal("a closed role is still held")
	}
}

func TestManagedStartDrive(t *testing.T) {
	t.Run("PtraceScopeCheckedAgainBeforeBind", func(t *testing.T) {
		for _, floor := range [][]byte{[]byte("1\n"), []byte("0"), nil, []byte("2x"), []byte("-3")} {
			x := newDVRig(t)
			x.floor = floor
			res := x.drive()
			wantResult(t, res, resultNotDone, codePtraceScope)
			if x.life.count("bound") != 0 || x.broker.starts() != 0 {
				t.Fatal("a refused preflight bound a launch")
			}
		}
		x := newDVRig(t)
		x.d.ptrace = func() ([]byte, error) { return nil, errors.New("unreadable") }
		wantResult(t, x.drive(), resultNotDone, codePtraceScope)
		for _, ok := range []string{"2", "2\n", "3\n", "10"} {
			if !ptraceFloorOK([]byte(ok)) {
				t.Fatalf("%q is refused", ok)
			}
		}
	})

	t.Run("NoDecisionStartsNothing", func(t *testing.T) {
		x := newDVRig(t)
		for name, mod := range map[string]func(*StartGrant){
			"deny":         func(g *StartGrant) { g.Approve = false },
			"another kind": func(g *StartGrant) { g.Decision.Kind = "window" },
		} {
			g := x.grant()
			mod(&g)
			res := x.run(g, pollInterval)
			if res.Result != resultNotDone || res.Reason != startNotApproval {
				t.Fatalf("%s: %+v", name, res)
			}
		}
		if len(x.life.calls) != 0 || x.reads != 0 {
			t.Fatal("a grant that is no approval was acted on")
		}
	})

	t.Run("DeskGrantNotDrivenYet", func(t *testing.T) {
		x := newDVRig(t)
		g := x.grant()
		g.Root = false
		wantResult(t, x.run(g, pollInterval), resultNotDone, startNotBuilt)
		if len(x.life.calls) != 0 || x.reads != 0 {
			t.Fatal("a desk principal's grant was acted on")
		}
	})

	t.Run("NoSpecProducerStartsNoWorkload", func(t *testing.T) {
		x := newDVRig(t)
		x.holder(x.at(wire.StartWaiting))
		res := x.drive()
		wantResult(t, res, resultNotDone, codeSpecMissing)
		if x.life.count("workload") != 0 {
			t.Fatal("a workload was asked without a spec")
		}
		if x.net.calls.Load() != 0 {
			t.Fatal("the holder was dialled without a spec in an untagged build")
		}
		x.wantClosed(res)
	})

	t.Run("RefusalBeforeWorkloadFencesItsNameThenRetires", func(t *testing.T) {
		x := newDVRig(t)
		x.withSpec()
		x.holder(func(conn net.Conn, r *wire.Reader, s *pk4Seen) {
			f := x.trial.fake(x.t)
			x.mu.Lock()
			f.binding = x.binding
			x.mu.Unlock()
			f.specAnswer = &wire.Response{Code: string(wire.RefusePack)}
			f.peer(conn, r, s)
		})
		res := x.drive()
		wantResult(t, res, resultNotDone, "holder-"+string(wire.RefusePack))
		if x.life.count("workload") != 0 {
			t.Fatal("a workload was asked after a refused agreement")
		}
		x.wantClosed(res)
	})

	t.Run("PtyLostClosesTheLaunch", func(t *testing.T) {
		x := newDVRig(t)
		x.withSpec()
		x.holder(x.agree())
		x.life.workErr = &client.Refusal{Code: brokerwire.CodePtyLost}
		res := x.drive()
		wantResult(t, res, resultNotDone, codePtyLost)
		if x.life.count("workload") != 1 {
			t.Fatal("the workload was not asked once")
		}
		x.wantClosed(res)
		e, err := x.r.reg.Dispatches(x.role)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range e {
			if d.Purpose == unitid.Workload && d.Stage != leadregistry.StageRefused {
				t.Fatalf("workload %s", d.Stage)
			}
		}
	})

	t.Run("WaitsForJudgedThenReleased", func(t *testing.T) {
		x := newDVRig(t)
		x.withSpec()
		phases := []wire.StartPhase{wire.StartPreparing, wire.StartLaunched, wire.StartReported, wire.StartJudged, wire.StartJudged, wire.StartReleased}
		peers := []pk4Peer{x.agree()}
		for _, p := range phases {
			peers = append(peers, x.at(p))
		}
		x.holder(peers...)
		res := x.drive()
		wantResult(t, res, resultDone, codeDevLocalRelease)
		if res.LastPhase != wire.StartReleased || res.Launch.Intent == "" {
			t.Fatalf("%+v", res)
		}
		if n := x.net.calls.Load(); int(n) != 1+len(phases) {
			t.Fatalf("%d connections, want the agreement and one per poll (%d)", n, 1+len(phases))
		}
		log := x.log()
		for _, p := range []wire.StartPhase{wire.StartPreparing, wire.StartLaunched, wire.StartReported, wire.StartJudged, wire.StartReleased} {
			if n := phaseLines(log, p); n != 1 {
				t.Fatalf("the log holds phase %s %d times:\n%s", p, n, log)
			}
		}
		if len(x.life.closes()) != 0 {
			t.Fatal("a released launch was closed")
		}
		if _, ok := x.secrets.t.secret(x.holderName()); !ok {
			t.Fatal("a released launch's secret is gone")
		}
	})

	t.Run("LostStatusAnswerIsUncertain", func(t *testing.T) {
		x := newDVRig(t)
		x.withSpec()
		lost := func(conn net.Conn, r *wire.Reader, s *pk4Seen) {
			f := x.fake()
			f.answer = func(wire.LaunchAuthOffer, wire.LaunchAuthProof) []byte { return []byte(`{"ok":"not a boolean"}`) }
			f.peer(conn, r, s)
		}
		x.holder(x.agree(), x.at(wire.StartPreparing), lost)
		res := x.drive()
		wantResult(t, res, resultUncertain, codeStatusLost)
		x.wantClosed(res)
	})

	t.Run("FailureAfterJudgedIsUncertain", func(t *testing.T) {
		for _, reason := range []wire.StartReason{wire.StartGateNoise, wire.StartGateUnclosed, wire.StartDaemonSilent} {
			x := newDVRig(t)
			x.withSpec()
			x.holder(x.agree(), x.at(wire.StartJudged), x.at(wire.StartRefused, reason))
			res := x.drive()
			wantResult(t, res, resultUncertain, "holder-"+string(reason))
			x.wantClosed(res)
		}
	})

	t.Run("RefusedBeforeJudgedIsNotDone", func(t *testing.T) {
		x := newDVRig(t)
		x.withSpec()
		x.holder(x.agree(), x.at(wire.StartPreparing), x.at(wire.StartRefused, wire.StartWorkloadSilent))
		res := x.drive()
		wantResult(t, res, resultNotDone, codeWorkloadSilent)
		if res.LastPhase != wire.StartRefused {
			t.Fatalf("%+v", res)
		}
		x.wantClosed(res)
	})

	t.Run("DeadlineCoversTheLongestLimit", func(t *testing.T) {
		want := (60 + 120 + 30 + sandboxstart.MaxTimeLimitSeconds + 10 + 30) * time.Second
		if startDeadline != want {
			t.Fatalf("startDeadline %s, want %s", startDeadline, want)
		}
	})

	t.Run("SecretDrawnOnlyForTheDrivensStart", func(t *testing.T) {
		x := newDVRig(t)
		line := x.r.record(dvProject)
		for i := 0; i < 3; i++ {
			if _, err := x.funcs.Launch(line); err != nil {
				t.Fatal(err)
			}
		}
		if d, _, _ := x.secrets.counts(); d != 0 {
			t.Fatalf("%d draws for handles of no armed start", d)
		}
		x.d.arm(x.role.String())
		for i := 0; i < 3; i++ {
			if _, err := x.funcs.Launch(line); err != nil {
				t.Fatal(err)
			}
		}
		if d, _, _ := x.secrets.counts(); d != 1 {
			t.Fatalf("%d draws, want one for the armed start", d)
		}
		x.d.arm("other/lead")
		x.d.disarm("other/lead")
		x.funcs.Launch(line)
		if d, _, _ := x.secrets.counts(); d != 1 {
			t.Fatal("a disarmed role drew")
		}
		// A drive draws once, at the bound start's handle.
		y := newDVRig(t)
		y.withSpec()
		y.holder(y.agree(), y.at(wire.StartJudged), y.at(wire.StartReleased))
		wantResult(t, y.drive(), resultDone, codeDevLocalRelease)
		if d, _, _ := y.secrets.counts(); d != 1 {
			t.Fatalf("%d draws in a drive", d)
		}
	})

	t.Run("LostStepsAreTheSentOnes", func(t *testing.T) {
		for _, c := range []struct {
			err    error
			writes int64
			lost   bool
		}{
			{&pk4ProtocolError{Step: "dial", Err: errors.New("x")}, 0, false},
			{&pk4ProtocolError{Step: "offer", Err: errors.New("x")}, 1, false},
			{&pk4ProtocolError{Step: "hello", Err: errors.New("x")}, 1, false},
			{&pk4HelloError{Err: wire.RefuseAuthFailed}, 1, false},
			{&pk4ProtocolError{Step: "proof", Err: errors.New("x")}, 2, false},
			{pk4ErrNonce, 0, false},
			{&pk4RefusalError{Code: wire.CodeBusy}, 1, false},
			{wire.RefuseBindingMismatch, 1, false},
			{&pk4ProtocolError{Step: "request", Err: errors.New("x")}, 2, true},
			{&pk4ProtocolError{Step: "request", Err: errors.New("x")}, 3, true},
			{&pk4ProtocolError{Step: "response", Err: errors.New("x")}, 3, true},
			{&pk4ProtocolError{Step: "response", Err: context.DeadlineExceeded}, 3, true},
			{&pk4RefusalError{Code: wire.CodeBusy}, 3, true},
			{wire.RefuseAuthFailed, 3, true},
		} {
			if got := statusLost(c.err, c.writes); got != c.lost {
				t.Errorf("%v after %d writes: lost %t, want %t", c.err, c.writes, got, c.lost)
			}
		}
	})

	t.Run("ResultWordsAreTheJournals", func(t *testing.T) {
		for got, want := range map[string]string{
			resultDone: string(controljournal.ResultDone), resultNotDone: string(controljournal.ResultNotDone), resultUncertain: string(controljournal.ResultUncertain),
			codePtraceScope: brokerwire.CodePtraceScope, codePtyLost: brokerwire.CodePtyLost, codeHolderNotLive: brokerwire.CodeHolderNotLive,
			codeNotNewest: brokerwire.CodeNotNewest, codeWorkloadSent: brokerwire.CodeWorkloadSent,
		} {
			if got != want {
				t.Errorf("%q is not %q", got, want)
			}
		}
		for _, code := range []string{codePtraceScope, codePtyLost, codeHolderNotLive, codeNotNewest, codeWorkloadSent} {
			if c, ok := launchCodeOf(fmt.Errorf("x: %w", &client.Refusal{Code: code})); !ok || c != code {
				t.Errorf("%s is not passed on", code)
			}
		}
		if _, ok := launchCodeOf(&client.Refusal{Code: brokerwire.CodeUnavailable}); ok {
			t.Error("another launcher code is passed on")
		}
	})

	t.Run("RequestIDFromTheCard", func(t *testing.T) {
		if got := requestIDOf(strings.Repeat("d5", 32)); got != "6409b5f15be9dda3817d37ae4040a1b1" {
			t.Fatalf("request ID %s", got)
		}
		if requestIDOf(strings.Repeat("d5", 32)) == requestIDOf(strings.Repeat("d6", 32)) {
			t.Fatal("two cards give one request ID")
		}
	})

	t.Run("BindingFromTheRecord", func(t *testing.T) {
		r := newMRRig(t)
		r.define("alpha")
		line := r.record("alpha")
		rec, err := launchrec.Decode(line)
		if err != nil {
			t.Fatal(err)
		}
		b, err := bindingOf(line)
		if err != nil {
			t.Fatal(err)
		}
		want := wire.LaunchBinding{Role: "alpha/lead", Home: r.id.Authority, BindingID: "bind-alpha",
			Holder: wire.LaunchHolder{Authority: r.id.Authority, Store: launchrec.DaemonStore, Incarnation: r.id.Incarnation},
			Epoch:  1, Intent: rec.LaunchIntent}
		if b != want {
			t.Fatalf("binding %+v, want %+v", b, want)
		}
		if err := b.Validate(); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("HolderCodeMapping", func(t *testing.T) {
		for _, c := range []struct{ in, want string }{
			{"gate-silent", "holder-gate-silent"}, {"workload-silent", "workload-silent"},
		} {
			st := wire.StartStatus{Phase: wire.StartRefused, Reason: wire.StartReason(c.in)}
			if got := holderCode(&st, nil); got != c.want {
				t.Errorf("%s: %s, want %s", c.in, got, c.want)
			}
		}
		if got := holderCode(nil, wire.RefuseBuild); got != "holder-build-mismatch" {
			t.Errorf("holder-build-mismatch: %s", got)
		}
		for _, r := range wire.StartReasons() {
			st := wire.StartStatus{Phase: wire.StartRefused, Reason: r}
			want := "holder-" + string(r)
			if r == wire.StartWorkloadSilent {
				want = codeWorkloadSilent
			}
			if got := holderCode(&st, nil); got != want {
				t.Errorf("%s: %s", r, got)
			}
		}
		for r := range pk4KnownRefusals {
			want := "holder-" + string(r)
			if strings.HasPrefix(string(r), "holder-") {
				want = string(r)
			}
			if got := holderCode(nil, r); got != want {
				t.Errorf("%s: %s", r, got)
			}
		}
		for _, code := range []string{wire.CodeDisabled, wire.CodeWrongEpoch, wire.CodeBusy, wire.CodeBadRequest, wire.CodeWriterRefused, wire.CodeWrongLaunch, wire.CodeFenced} {
			if got := holderCode(nil, pk4Refusal(code, false)); got != "holder-"+code {
				t.Errorf("%s: %s", code, got)
			}
		}
		for _, c := range []struct {
			err  error
			want string
		}{
			{pk4Refusal("whatever", false), codeHolderRefused},
			{&pk4RefusalError{Code: pk4UnknownRefusal}, codeHolderRefused},
			{&pk4UnauthenticatedError{Code: wire.CodeBadRequest}, codeHolderRefused},
			{&pk4HelloError{Err: wire.RefuseAuthFailed}, codeHolderPeer},
			{&pk4ProtocolError{Step: "dial", Err: peerRefused("x")}, codeHolderPeer},
			{&pk4ProtocolError{Step: "dial", Err: errors.New("x")}, codeDriveHolderUnreachable},
		} {
			if got := holderCode(nil, c.err); got != c.want {
				t.Errorf("%v: %s, want %s", c.err, got, c.want)
			}
		}
		if got := holderCode(&wire.StartStatus{Phase: wire.StartRefused, Reason: "not-a-reason"}, nil); got != codeHolderRefused {
			t.Errorf("an unknown reason: %s", got)
		}
	})

}

// mrRow is the ledger row of the project's lead with the daemon's holder.
func mrRow(t *testing.T, r *mrRig, project string) homegate.SnapshotRow {
	t.Helper()
	head, err := frame.Marshal(r.head(project), homeDirectoryMaxField)
	if err != nil {
		t.Fatal(err)
	}
	holder, err := frame.Marshal(assignment.Binding{Kind: "managed", Store: launchrec.DaemonStore, ID: "bind-" + project,
		Authority: r.id.Authority, Incarnation: r.id.Incarnation, Conversation: "conv-0001"}, homeDirectoryMaxField)
	if err != nil {
		t.Fatal(err)
	}
	return homegate.SnapshotRow{Head: head, Holder: holder, PublicDigest: mrHex("1d2c3b4a")}
}

// phaseLines counts the log's lines that end with the phase's name.
func phaseLines(log string, p wire.StartPhase) int {
	n := 0
	for _, line := range strings.Split(log, "\n") {
		if strings.HasSuffix(line, ": "+string(p)) {
			n++
		}
	}
	return n
}
