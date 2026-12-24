package leaddaemon

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"ataniq/internal/activation"
	"ataniq/internal/approval/controlcard"
	"ataniq/internal/assignment"
	"ataniq/internal/assignment/launchrec"
	"ataniq/internal/controljournal"
	"ataniq/internal/homeclient"
	"ataniq/internal/homegate"
	"ataniq/internal/homegate/frame"
	"ataniq/internal/launcher/brokerwire"
	"ataniq/internal/launcher/client"
	"ataniq/internal/launchhandoff/definition"
	"ataniq/internal/leadholder/sandboxstart"
	"ataniq/internal/leadholder/wire"
	"ataniq/internal/leadlifecycle"
	"ataniq/internal/leadregistry"
	"ataniq/internal/leadrole"
	"ataniq/internal/leadunit"
	"ataniq/internal/peercred"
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
	// When set, CloseLaunch signals entry and waits for cancellation.
	closeStarted chan struct{}
	// afterWorkload is the registry's revision once the workload was
	// observed.
	afterWorkload uint64
	// held is the launch's secret as the table held it at the close.
	held *heldSecret
	// lostReg closes the registry once the holder's handle was made and ends
	// the bound start with this error, with the role's entry as it was read
	// before (keepEntry) or none.
	lostReg   error
	keepEntry bool
	// lostBeforeHandle begins the launch and writes the holder's entry
	// requested, then closes the registry and ends the bound start with this
	// error and no entry, before the holder's handle is made: nothing is drawn.
	lostBeforeHandle error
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
	var decision launchrec.Decision
	if err := json.Unmarshal(req.Decision, &decision); err != nil {
		x.t.Fatal(err)
	}
	line, in := x.r.launch(dvProject, func(r *launchrec.Record) { r.Decision = &decision })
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
	if l.lostBeforeHandle != nil {
		x.r.reg.Close()
		return leadregistry.Entry{}, l.lostBeforeHandle
	}
	h, err := x.funcs.Launch(line)
	if err != nil {
		return leadregistry.Entry{}, fmt.Errorf("%w: the handle: %w", leadlifecycle.ErrStartFailed, err)
	}
	if x.broker.holderRefusal != "" {
		rec, err := launchrec.Decode(line)
		if err != nil {
			x.t.Fatal(err)
		}
		_, err = h.Start(ctx, leadunit.Spec{Unit: rec.Unit.Name})
		if !errors.Is(err, leadlifecycle.ErrHolderPreflight) {
			x.t.Fatalf("holder refusal reached the lifecycle as %v", err)
		}
		e, _ := x.r.reg.Get(x.role)
		return e, errors.Join(leadlifecycle.ErrLaunchUncertain, err) // awaiting a proven close
	}
	if l.lostReg != nil {
		var e leadregistry.Entry
		if l.keepEntry {
			e, _ = x.r.reg.Get(x.role)
		}
		x.r.reg.Close()
		return e, l.lostReg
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
	if l.closeStarted != nil {
		l.closeStarted <- struct{}{}
		<-ctx.Done()
		return leadlifecycle.CloseResult{}, ctx.Err()
	}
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

func (s *dvSecrets) markReleased(h string) bool { return s.t.markReleased(h) }

func (s *dvSecrets) releasedSecret(h string) ([]byte, bool) { return s.t.releasedSecret(h) }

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
	t        *testing.T
	r        *mrRig
	role     leadrole.Role
	life     *dvLife
	d        *managedDrive
	clock    *leadunit.FakeClock
	secrets  *dvSecrets
	broker   *mrBroker
	funcs    leadlifecycle.LauncherFuncs
	net      *pk4Net
	specPeer *pk4Fake
	floor    []byte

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
		vsock:  vsockLocal,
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

// rechecks are the starter's rechecks of the grant with a root recheck that
// passes.
func (x *dvRig) rechecks(g StartGrant) StartRechecks {
	s := &ManagedStarter{desk: noDesk{}, reg: x.r.reg, rootRecheck: func(context.Context, StartGrant) error { return nil }}
	return s.startRechecks(g)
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
		x.specPeer.peer(conn, r, s)
	}
}

// withSpec uses the managed producer with synthetic approvals and files.
// Take the fixture's binding from the fake lifecycle's launch record.
func (x *dvRig) withSpec() {
	x.d.spec = func(ctx context.Context, b wire.LaunchBinding) (pk4LaunchInput, error) {
		x.mu.Lock()
		bound := x.binding
		x.mu.Unlock()
		p, d := pk4ProducerTrialFor(x.t, true, bound)
		x.specPeer = d.peer
		return p.produce(ctx, b)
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
	go func() { done <- x.d.Drive(context.Background(), g, x.rechecks(g)) }()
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

func TestManagedHolderPreflightRefusal(t *testing.T) {
	for _, tc := range []struct {
		name, detail, result, reason string
		change                       func(*leadlifecycle.CloseResult)
	}{
		{"known", "skills-digest", resultNotDone, "holder-preflight-refused-skills-digest", nil},
		{"unknown", "unrecognized detail", resultNotDone, wire.PreflightRefused, nil},
		{"no report", "", resultUncertain, codeDriveLaunchUncertain, nil},
		{"uncertain close", "skills-digest", resultUncertain, codeDriveLaunchUncertain, func(r *leadlifecycle.CloseResult) { r.Uncertain = true }},
		{"holder open", "skills-digest", resultUncertain, codeDriveLaunchUncertain, func(r *leadlifecycle.CloseResult) { r.Holder.Closed = "" }},
		// Change one fact at a time. In particular, Closed treats an
		// unconsumed name as settled, even if other fields claim a send.
		{"holder unconsumed", "skills-digest", resultUncertain, codeDriveLaunchUncertain, func(r *leadlifecycle.CloseResult) { r.Holder.Consumed = false }},
		{"holder unsent", "skills-digest", resultUncertain, codeDriveLaunchUncertain, func(r *leadlifecycle.CloseResult) { r.Holder.Sent = false }},
		{"workload unconsumed", "skills-digest", resultUncertain, codeDriveLaunchUncertain, func(r *leadlifecycle.CloseResult) { r.Workload.Consumed = false }},
		{"workload sent", "skills-digest", resultUncertain, codeDriveLaunchUncertain, func(r *leadlifecycle.CloseResult) { r.Workload.Sent = true }},
		{"stop unproven", "skills-digest", resultUncertain, codeDriveLaunchUncertain, func(r *leadlifecycle.CloseResult) { r.Stopped = false }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			x := newDVRig(t)
			x.broker.holderRefusal = tc.detail
			x.life.boundAfter = leadlifecycle.ErrLaunchUncertain
			if tc.change != nil {
				tc.change(&x.life.closeRes)
			}
			got := x.drive()
			wantResult(t, got, tc.result, tc.reason)
			if x.life.count("close") != 1 || x.life.count("workload") != 0 {
				t.Fatal("refused holder should close without a workload start")
			}
		})
	}
}

func TestDriveRetriesSettledNamesUntilStopProven(t *testing.T) {
	for _, tc := range []struct {
		name               string
		stopped, uncertain bool
	}{
		{"unproven stop", false, true},
		{"missing stop proof", false, false},
		{"uncertain close", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			x := newDVRig(t)
			x.life.closeRes.Stopped, x.life.closeRes.Uncertain = tc.stopped, tc.uncertain
			res := x.drive()
			wantResult(t, res, resultUncertain, codeSpecMissing)
			if !x.d.closer.holds(x.role) {
				t.Fatal("settled names released the role without stop proof")
			}
			x.life.closeRes = dvClosed
			got, err := x.d.closer.try(t.Context(), x.role)
			if err != nil || got != dvClosed || x.d.closer.holds(x.role) {
				t.Fatalf("retry returned %+v, %v, held %t", got, err, x.d.closer.holds(x.role))
			}
			launch := assignment.LaunchID(res.Launch)
			if calls := x.life.closes(); len(calls) != 2 || calls[0].launch != launch || calls[1].launch != launch {
				t.Fatalf("want two closes of launch %+v, got %+v", res.Launch, calls)
			}
		})
	}
}

func TestShutdownDuringDriveClose(t *testing.T) {
	x := newDVRig(t)
	x.broker.holderRefusal = "skills-digest"
	x.life.closeStarted = make(chan struct{}, 1)
	caller, cancelCaller := context.WithCancel(t.Context())
	defer cancelCaller()
	g := x.grant()
	result := make(chan DriveResult, 1)
	go func() { result <- x.d.Drive(caller, g, x.rechecks(g)) }()
	select {
	case <-x.life.closeStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("the drive did not reach CloseLaunch")
	}

	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	stopped := make(chan struct{})
	go func() { defer close(stopped); x.d.closer.run(ctx) }()
	wait, cancelWait := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancelWait()
	if err := x.clock.BlockUntil(wait, 1); err != nil {
		t.Fatal("the retry pass did not finish while the drive held the close")
	}
	stop()
	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("daemon stop did not cancel and join the closing drive")
	}
	wantResult(t, <-result, resultUncertain, codeDriveLaunchUncertain)
	e, err := x.r.reg.Get(x.role)
	if err != nil || e.Intent == nil || e.Intent.Outcome != leadregistry.OutcomePending {
		t.Fatalf("unfinished close changed the launch outcome: %+v, %v", e.Intent, err)
	}
	if !x.d.closer.holds(x.role) || x.life.count("close") != 1 {
		t.Fatal("the unfinished close must remain pending after its single attempt")
	}
}

func TestManagedStartDrive(t *testing.T) {
	bg := context.Background()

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

	t.Run("HolderPeerWrongCgroupRefused", func(t *testing.T) {
		// The real peer check over the fake holder's connection: a sibling
		// holder has the owner of ctl/ and not the recorded control group.
		x := newDVRig(t)
		x.withSpec()
		x.holder(x.agree())
		x.d.openDial = func(_ context.Context, _ string, cgroup string) (holderDialer, error) {
			h := &holderDial{cfg: dialConfig{RootUID: 0, DaemonUID: dtDaemon,
				Peers: &peercred.Fake{Cred: peercred.Cred{UID: dtOwner, Cgroup: "/test.slice/holder-sibling.service"}}},
				cgroup: cgroup, owner: dtOwner}
			return pipeDial{h: h, n: x.net}, nil
		}
		res := x.drive()
		wantResult(t, res, resultNotDone, codeHolderPeer)
		if x.net.calls.Load() != 1 || x.life.count("workload") != 0 {
			t.Fatal("the holder was asked more, or a workload started")
		}
		for _, s := range x.net.wait(t) {
			if len(s.frames) != 0 {
				t.Fatal("a byte reached a peer outside the recorded control group")
			}
		}
		x.wantClosed(res)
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

	t.Run("GenericSpecWithoutManagedEvidence", func(t *testing.T) {
		x := newDVRig(t)
		trial := pk4NewTrial(t)
		// The generic client would accept these bytes for this launch.
		x.d.spec = func(_ context.Context, b wire.LaunchBinding) (pk4LaunchInput, error) {
			trial.spec.Epoch, trial.spec.IntentID = b.Epoch, b.Intent
			trial.encode(t)
			return trial.in, nil
		}
		x.holder(x.at(wire.StartWaiting))
		res := x.drive()
		pk4NoDial(t, x.net)
		wantResult(t, res, resultNotDone, codeSpecMissing)
		if x.life.count("workload") != 0 {
			t.Fatal("a workload was asked without managed evidence")
		}
		x.wantClosed(res)
	})

	t.Run("RefusalBeforeWorkloadFencesItsNameThenRetires", func(t *testing.T) {
		x := newDVRig(t)
		x.withSpec()
		x.holder(func(conn net.Conn, r *wire.Reader, s *pk4Seen) {
			f := x.specPeer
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

	t.Run("HolderGoneClosesTheLaunch", func(t *testing.T) {
		x := newDVRig(t)
		tree := newDTTree(t, "r")
		tree.cfg.Clock = x.clock
		x.d.openDial = func(ctx context.Context, _, cgroup string) (holderDialer, error) {
			// The tree's launch folder, with no control socket.
			h, err := openHolderDial(ctx, tree.cfg, dtHolder, cgroup)
			if err != nil {
				return nil, err
			}
			return h, nil
		}
		res := x.run(x.grant(), managedDialRetry)
		wantResult(t, res, resultNotDone, codeDriveHolderUnreachable)
		if got := x.clock.Now().Sub(dtT0); got < managedDialTimeout {
			t.Fatalf("gave up after %s", got)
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

	t.Run("NoReleaseWithoutHolderPhase", func(t *testing.T) {
		for name, tail := range map[string][]pk4Peer{
			"holder gone after judged": {func(conn net.Conn, _ *wire.Reader, _ *pk4Seen) { conn.Close() }},
			"released before judged":   nil,
		} {
			t.Run(name, func(t *testing.T) {
				x := newDVRig(t)
				x.withSpec()
				peers := []pk4Peer{x.agree(), x.at(wire.StartReported)}
				if tail == nil {
					peers = append(peers, x.at(wire.StartReleased))
				} else {
					peers = append(peers, x.at(wire.StartJudged))
					peers = append(peers, tail...)
				}
				x.holder(peers...)
				res := x.drive()
				if res.Result == resultDone || res.Result != resultUncertain {
					t.Fatalf("%+v", res)
				}
				x.wantClosed(res)
			})
		}
		x := newDVRig(t)
		x.withSpec()
		x.holder(x.agree(), x.at(wire.StartJudged))
		res := x.run(x.grant(), 100*time.Second)
		wantResult(t, res, resultUncertain, codeStartTimeout)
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

	t.Run("NoStatusRequestAfterALostAnswer", func(t *testing.T) {
		x := newDVRig(t)
		x.withSpec()
		cut := func(conn net.Conn, r *wire.Reader, s *pk4Seen) {
			f := x.fake()
			f.answer = func(wire.LaunchAuthOffer, wire.LaunchAuthProof) []byte { conn.Close(); return []byte("{}") }
			f.peer(conn, r, s)
		}
		x.holder(x.agree(), x.at(wire.StartJudged), cut, x.at(wire.StartReleased))
		res := x.drive()
		wantResult(t, res, resultUncertain, codeStatusLost)
		if n := x.net.calls.Load(); n != 3 {
			t.Fatalf("%d connections, want none after the lost answer", n)
		}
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

	t.Run("PhaseOrderIsChecked", func(t *testing.T) {
		for _, c := range []struct {
			phases         []wire.StartPhase
			result, reason string
		}{
			{[]wire.StartPhase{wire.StartLaunched, wire.StartPreparing}, resultNotDone, codeHolderRefused},
			{[]wire.StartPhase{wire.StartJudged, wire.StartReported}, resultUncertain, codeHolderRefused},
			{[]wire.StartPhase{wire.StartPreparing, wire.StartReported, wire.StartJudged, wire.StartReleased}, resultDone, codeDevLocalRelease},
			{[]wire.StartPhase{wire.StartWaiting, wire.StartWaiting, wire.StartJudged, wire.StartReleased}, resultDone, codeDevLocalRelease},
		} {
			x := newDVRig(t)
			x.withSpec()
			peers := []pk4Peer{x.agree()}
			for _, p := range c.phases {
				peers = append(peers, x.at(p))
			}
			x.holder(peers...)
			wantResult(t, x.drive(), c.result, c.reason)
		}
	})

	t.Run("StatusWithoutAStartIsOutOfOrder", func(t *testing.T) {
		// An answer read in full that has no start member did not say judged:
		// a holder out of order, not a lost answer. It is not-done before the
		// judged phase was read and uncertain after, and the launch is closed.
		for _, c := range []struct{ name, result string }{
			{"before judged", resultNotDone},
			{"after judged", resultUncertain},
		} {
			t.Run(c.name, func(t *testing.T) {
				x := newDVRig(t)
				x.withSpec()
				phase := wire.StartPreparing
				if c.result == resultUncertain {
					phase = wire.StartJudged
				}
				bare := func(conn net.Conn, r *wire.Reader, s *pk4Seen) {
					f := x.fake()
					f.status.Start = nil
					f.peer(conn, r, s)
				}
				x.holder(x.agree(), x.at(phase), bare, x.at(wire.StartReleased))
				res := x.drive()
				wantResult(t, res, c.result, codeHolderRefused)
				x.wantClosed(res)
				if n := x.net.calls.Load(); n != 3 {
					t.Fatalf("%d connections, want none after the answer without a start", n)
				}
			})
		}
	})

	t.Run("MalformedStartIsALostAnswer", func(t *testing.T) {
		// A malformed start member never reaches the drive's check: the wire's
		// decoder refuses the answer, so it is a lost answer.
		valid := `"start":{"phase":"preparing"}`
		for _, member := range []string{
			`"start":{"phase":"running"}`,
			`"start":null`,
			`"start":{"phase":"refused","reason":"because"}`,
			`"start":{"phase":"judged","reason":"gate-silent"}`,
		} {
			t.Run(member, func(t *testing.T) {
				x := newDVRig(t)
				x.withSpec()
				malformed := func(conn net.Conn, r *wire.Reader, s *pk4Seen) {
					f := x.fake()
					f.status.Start = &wire.StartStatus{Phase: wire.StartPreparing}
					f.answer = func(wire.LaunchAuthOffer, wire.LaunchAuthProof) []byte {
						p, err := wire.EncodeResponse(wire.Response{OK: true, Status: &f.status})
						if err != nil {
							t.Error(err)
						}
						if bytes.Count(p, []byte(valid)) != 1 {
							t.Errorf("the valid answer holds no %s member: %s", valid, p)
						}
						return bytes.Replace(p, []byte(valid), []byte(member), 1)
					}
					f.peer(conn, r, s)
				}
				x.holder(x.agree(), x.at(wire.StartPreparing), malformed, x.at(wire.StartReleased))
				res := x.drive()
				wantResult(t, res, resultUncertain, codeStatusLost)
				x.wantClosed(res)
				if n := x.net.calls.Load(); n != 3 {
					t.Fatalf("%d connections, want none after the lost answer", n)
				}
			})
		}
	})

	t.Run("ReleaseWritesNoRegistryState", func(t *testing.T) {
		x := newDVRig(t)
		x.withSpec()
		x.holder(x.agree(), x.at(wire.StartJudged), x.at(wire.StartReleased))
		res := x.drive()
		wantResult(t, res, resultDone, codeDevLocalRelease)
		rev, err := x.r.reg.Revision()
		if err != nil {
			t.Fatal(err)
		}
		if rev != x.life.afterWorkload || x.life.afterWorkload == 0 {
			t.Fatalf("revision %d, %d at the end of D4", rev, x.life.afterWorkload)
		}
	})

	t.Run("DeadlineCoversTheLongestLimit", func(t *testing.T) {
		want := (60 + 120 + 30 + sandboxstart.MaxTimeLimitSeconds + 10 + 30) * time.Second
		if startDeadline != want {
			t.Fatalf("startDeadline %s, want %s", startDeadline, want)
		}
	})

	t.Run("WritesNoJournalRecord", func(t *testing.T) {
		ty := reflect.TypeOf(managedDrive{})
		for i := 0; i < ty.NumField(); i++ {
			if ty.Field(i).Type == reflect.TypeOf((*controljournal.Journal)(nil)) {
				t.Fatalf("the drive holds a journal: %s", ty.Field(i).Name)
			}
		}
		// Then three drives, each in a composed daemon whose control journal
		// is open and whose drive runs over the dv rig's seams: each ends
		// done, uncertain or not-done, and the journal's folder holds the bytes
		// it held before.
		for _, c := range []struct {
			name           string
			peers          func(x *dvRig) []pk4Peer
			result, reason string
		}{
			{"released", func(x *dvRig) []pk4Peer {
				return []pk4Peer{x.agree(), x.at(wire.StartJudged), x.at(wire.StartReleased)}
			},
				resultDone, codeDevLocalRelease},
			{"refused after judged", func(x *dvRig) []pk4Peer {
				return []pk4Peer{x.agree(), x.at(wire.StartJudged), x.at(wire.StartRefused, wire.StartGateNoise)}
			}, resultUncertain, "holder-" + string(wire.StartGateNoise)},
			{"refused before judged", func(x *dvRig) []pk4Peer {
				return []pk4Peer{x.agree(), x.at(wire.StartPreparing), x.at(wire.StartRefused, wire.StartStarterRefused)}
			}, resultNotDone, "holder-" + string(wire.StartStarterRefused)},
		} {
			t.Run(c.name, func(t *testing.T) {
				x, m := newDVComposed(t)
				if m.journal == nil {
					t.Fatal("the composed daemon's control journal is not open")
				}
				before := journalBytes(t, m)
				x.holder(c.peers(x)...)
				wantResult(t, x.drive(), c.result, c.reason)
				if after := journalBytes(t, m); after != before || before == 0 {
					t.Fatalf("the journal holds %d bytes, %d before the drive", after, before)
				}
			})
		}
	})

	t.Run("NoPeerTextIsWritten", func(t *testing.T) {
		const marker = "zzmarker"
		check := func(x *dvRig, res DriveResult) {
			t.Helper()
			journal := dvJournal(x)
			kinds, asked := x.broker.counts()
			for where, s := range map[string]string{
				"log": x.log(), "result": fmt.Sprintf("%+v %s", res, formatResult(x.grant(), res)),
				"registry": journal, "launcher": fmt.Sprint(kinds, asked),
			} {
				if strings.Contains(s, marker) {
					t.Fatalf("the %s holds the holder's text", where)
				}
			}
		}
		// The status's free text, then a refusal's text.
		x := newDVRig(t)
		x.withSpec()
		titled := func(phase wire.StartPhase) pk4Peer {
			return func(conn net.Conn, r *wire.Reader, s *pk4Seen) {
				f := x.fake()
				f.status.Title, f.status.Runtime = marker, marker
				f.status.Start = &wire.StartStatus{Phase: phase}
				f.peer(conn, r, s)
			}
		}
		x.holder(x.agree(), titled(wire.StartJudged), titled(wire.StartReleased))
		check(x, x.drive())
		x = newDVRig(t)
		x.withSpec()
		refusing := func(conn net.Conn, r *wire.Reader, s *pk4Seen) {
			f := x.fake()
			f.answer = func(wire.LaunchAuthOffer, wire.LaunchAuthProof) []byte {
				p, _ := wire.EncodeResponse(wire.Response{Code: marker, Text: marker})
				return p
			}
			f.peer(conn, r, s)
		}
		x.holder(x.agree(), refusing)
		check(x, x.drive())
		// The hello's build and packs.
		x = newDVRig(t)
		x.withSpec()
		x.holder(func(conn net.Conn, r *wire.Reader, s *pk4Seen) {
			f := x.specPeer
			f.hello.Build.Version = marker
			f.hello.Packs = append(f.hello.Packs, wire.PackIdentity{Name: marker + "@1.0+r1", DeclarationDigest: strings.Repeat("d", 64)})
			f.peer(conn, r, s)
		})
		res := x.drive()
		if res.Result != resultNotDone {
			t.Fatalf("%+v", res)
		}
		check(x, res)
	})

	t.Run("FailureRetiresAndZeroesTheSecret", func(t *testing.T) {
		x := newDVRig(t)
		res := x.drive()
		wantResult(t, res, resultNotDone, codeSpecMissing)
		x.wantClosed(res)
		_, _, forgets := x.secrets.counts()
		if forgets != 1 {
			t.Fatalf("%d forgets", forgets)
		}
		held := x.life.held
		if held == nil || held.b != ([wire.LaunchAuthSecretSize]byte{}) {
			t.Fatal("the secret's bytes were not zeroed")
		}
		// A close the launcher does not answer leaves the role closing and
		// the result uncertain; the secret is zeroed all the same.
		y := newDVRig(t)
		y.life.closeErr = fmt.Errorf("down: %w", leadunit.ErrUnavailable)
		y.life.closeRes = leadlifecycle.CloseResult{Uncertain: true}
		res = y.drive()
		wantResult(t, res, resultUncertain, codeSpecMissing)
		if !y.d.closer.holds(y.role) {
			t.Fatal("an unclosed launch's role is not held")
		}
		if _, ok := y.secrets.t.secret(y.holderName()); ok {
			t.Fatal("the secret is held after a close that failed")
		}
		if err := y.d.Preflight(y.role); err == nil || err.(*DriveRefusal).Code != codeRestartClosing {
			t.Fatalf("Preflight: %v", err)
		}
	})

	t.Run("BoundWithoutTheRegistryStillCloses", func(t *testing.T) {
		// The registry cannot be read after the bind: with no intent the
		// launch is the one whose line the drive's secret was drawn for; with
		// the intent but no readable holder entry, the holder is that line's.
		// Either way the launch is closed and the secret zeroed.
		x := newDVRig(t)
		x.life.lostReg = fmt.Errorf("%w: the reply", leadlifecycle.ErrLaunchUncertain)
		res := x.drive()
		wantResult(t, res, resultUncertain, codeDriveLaunchUncertain)
		x.wantClosed(res)
		y := newDVRig(t)
		y.life.lostReg, y.life.keepEntry = fmt.Errorf("%w: the holder", leadlifecycle.ErrStartFailed), true
		res = y.drive()
		wantResult(t, res, resultNotDone, codeDriveStartFailed)
		y.wantClosed(res)
		if _, _, forgets := y.secrets.counts(); forgets != 1 {
			t.Fatalf("%d forgets", forgets)
		}
	})

	t.Run("SupersedesIsTheOneTheBindSends", func(t *testing.T) {
		prior := dvPrior
		refused := func(t *testing.T, x *dvRig, g StartGrant) {
			t.Helper()
			wantResult(t, x.run(g, pollInterval), resultNotDone, startTargetMoved)
			if x.line != nil || x.broker.starts() != 0 || len(x.life.closes()) != 0 {
				t.Fatal("a start whose card's supersedes is not the bind's was bound")
			}
			if d, _, _ := x.secrets.counts(); d != 0 {
				t.Fatal("a refused start drew a secret")
			}
		}
		x, g := prior(t)
		g.Start.Supersedes.Outcome = string(leadregistry.OutcomeAbandoned)
		refused(t, x, g)
		x, g = prior(t)
		g.Start.Supersedes = nil
		refused(t, x, g)
		x = newDVRig(t)
		g = x.grant()
		g.Start.Supersedes = &controlcard.Supersedes{RoleEpoch: "1", Intent: "launch-1", Outcome: string(leadregistry.OutcomeFailed)}
		refused(t, x, g)
		x, g = prior(t)
		if res := x.run(g, pollInterval); res.Reason == startTargetMoved || x.line == nil {
			t.Fatalf("the card's own supersedes was refused: %+v\n%s", res, x.log())
		}
	})

	t.Run("BoundStartThatBeganNoLaunchClosesNothing", func(t *testing.T) {
		// The role's last launch failed; the bound start ends before it
		// begins one. The registry shows only the intent from before the
		// bind, which is not this start's: it is not closed, the role is not
		// held and nothing was drawn.
		x, g := dvPrior(t)
		x.life.boundErr = fmt.Errorf("%w: before any launch", leadlifecycle.ErrStartFailed)
		res := x.run(g, pollInterval)
		wantResult(t, res, resultNotDone, codeDriveStartFailed)
		if cl := x.life.closes(); len(cl) != 0 {
			t.Fatalf("closes %+v: the role's older launch was closed", cl)
		}
		if x.d.closer.holds(x.role) || x.d.Preflight(x.role) != nil {
			t.Fatal("a start that began no launch holds its role")
		}
		if d, _, f := x.secrets.counts(); d != 0 || f != 0 {
			t.Fatalf("%d draws, %d forgets", d, f)
		}
	})

	t.Run("UnnamedBoundLaunchHoldsTheRole", func(t *testing.T) {
		// The registry cannot name the launch and nothing was drawn: the role
		// is held, and refused a start, until a try reads the registry.
		x := newDVRig(t)
		x.life.lostBeforeHandle = fmt.Errorf("%w: the reply", leadlifecycle.ErrLaunchUncertain)
		res := x.drive()
		wantResult(t, res, resultUncertain, codeDriveLaunchUncertain)
		if res.Launch != (wire.LaunchID{}) || len(x.life.closes()) != 0 {
			t.Fatalf("result %+v, closes %+v: a launch was named", res, x.life.closes())
		}
		if d, _, _ := x.secrets.counts(); d != 0 {
			t.Fatalf("%d draws", d)
		}
		if !x.d.closer.holds(x.role) {
			t.Fatal("the role is not held")
		}
		if err := x.d.Preflight(x.role); err == nil || err.(*DriveRefusal).Code != codeRestartClosing {
			t.Fatalf("Preflight: %v", err)
		}
		if n := strings.Count(x.log(), "launch-unnamed"); n != 1 {
			t.Fatalf("%d launch-unnamed lines:\n%s", n, x.log())
		}
		if _, err := x.d.closer.try(bg, x.role); err != nil || !x.d.closer.holds(x.role) {
			t.Fatalf("a second try: %v, held %t", err, x.d.closer.holds(x.role))
		}
		if n := strings.Count(x.log(), "launch-unnamed"); n != 1 || len(x.life.closes()) != 0 {
			t.Fatalf("a second try logged again or closed:\n%s", x.log())
		}
	})

	t.Run("ShutdownJoinsTheDrives", func(t *testing.T) {
		// A drive that waits on the clock, and the closer's loop ending: when
		// the loop has returned the drive was cut off, had made its close and
		// zeroed its secret.
		x := newDVRig(t)
		x.withSpec()
		x.holder(x.agree(), x.at(wire.StartLaunched))
		g := x.grant()
		done := make(chan DriveResult, 1)
		go func() { done <- x.d.Drive(bg, g, x.rechecks(g)) }()
		wait, stopWait := context.WithTimeout(bg, 30*time.Second)
		defer stopWait()
		if err := x.clock.BlockUntil(wait, 1); err != nil {
			t.Fatal("the drive did not wait on the clock in 30 s of real time")
		}
		ctx, cancel := context.WithCancel(bg)
		ran := make(chan struct{})
		go func() { defer close(ran); x.d.closer.run(ctx) }()
		cancel()
		select {
		case <-ran:
		case <-time.After(30 * time.Second):
			t.Fatal("the closer's loop did not return in 30 s of real time")
		}
		if n := len(x.life.closes()); n != 1 {
			t.Fatalf("%d closes when the loop returned: the drive was not joined", n)
		}
		if _, ok := x.secrets.t.secret(x.holderName()); ok {
			t.Fatal("the launch's secret is still held")
		}
		select {
		case res := <-done:
			wantResult(t, res, resultNotDone, codeDriveLaunchUncertain)
		case <-time.After(30 * time.Second):
			t.Fatal("the drive did not return")
		}
	})

	t.Run("DriveAfterShutdownStartsNothing", func(t *testing.T) {
		x := newDVRig(t)
		x.holder(pk4Silent)
		ctx, cancel := context.WithCancel(bg)
		cancel()
		x.d.closer.run(ctx)
		g := x.grant()
		done := make(chan DriveResult, 1)
		go func() { done <- x.d.Drive(bg, g, x.rechecks(g)) }()
		select {
		case res := <-done:
			wantResult(t, res, resultNotDone, codeDriveLaunchRefused)
		case <-time.After(30 * time.Second):
			t.Fatal("the drive did not return in 30 s of real time")
		}
		x.mu.Lock()
		reads := x.reads
		x.mu.Unlock()
		if x.life.count("bound") != 0 || reads != 0 || x.net.calls.Load() != 0 || x.broker.starts() != 0 {
			t.Fatalf("a drive after the stop acted: %d bound, %d floor reads, %d connections", x.life.count("bound"), reads, x.net.calls.Load())
		}
		if d, _, _ := x.secrets.counts(); d != 0 {
			t.Fatalf("%d draws", d)
		}
		if !strings.Contains(x.log(), "the daemon is stopping") {
			t.Fatalf("log:\n%s", x.log())
		}
	})

	t.Run("SecretDrawnOnlyForTheDrivensStart", func(t *testing.T) {
		x := newDVRig(t)
		g := x.grant()
		stale := x.r.record(dvProject, func(r *launchrec.Record) {
			r.Decision = &launchrec.Decision{CardID: "cc-card-8", CardSHA256: mrHex("12345678"),
				Kind: g.Decision.Kind, DecidedAt: "2026-03-04T05:06:06Z"}
		})
		line := x.r.record(dvProject, func(r *launchrec.Record) {
			r.Decision = &launchrec.Decision{CardID: g.Decision.CardID, CardSHA256: g.Decision.CardSHA256, Kind: g.Decision.Kind, DecidedAt: g.Decision.DecidedAt}
		})
		approval, err := definition.Encode(g.Start.Definition.SHA256, g.ApprovedCard)
		if err != nil {
			t.Fatal(err)
		}
		arm := armedStart{cardSHA256: g.Decision.CardSHA256, definition: approval}
		for i := 0; i < 3; i++ {
			if _, err := x.funcs.Launch(line); err != nil {
				t.Fatal(err)
			}
		}
		if d, _, _ := x.secrets.counts(); d != 0 {
			t.Fatalf("%d draws for handles of no armed start", d)
		}
		x.d.arm(x.role.String(), arm)
		// The same role's earlier approved card cannot consume this approval.
		if _, err := x.funcs.Launch(stale); err != nil {
			t.Fatal(err)
		}
		if draws, _, _ := x.secrets.counts(); draws != 0 {
			t.Fatal("stale record consumed the arm")
		}
		for i := 0; i < 3; i++ {
			if _, err := x.funcs.Launch(line); err != nil {
				t.Fatal(err)
			}
		}
		if d, _, _ := x.secrets.counts(); d != 1 {
			t.Fatalf("%d draws, want one for the armed start", d)
		}
		x.d.arm("other/lead", arm)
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

	t.Run("PtraceScopeBelowTwoAsksNoCard", func(t *testing.T) {
		r := newMRRig(t)
		r.define("alpha")
		x := newMRRun(t, r)
		var mu sync.Mutex
		var floor []byte
		var floorErr error
		withDrive(x, func() ([]byte, error) { mu.Lock(); defer mu.Unlock(); return floor, floorErr })
		port := &StartPort{}
		x.cfg.Starts = port
		planned := 0
		x.cfg.Plan = func(project, role string) (StartPlan, error) {
			planned++
			return StartPlan{Project: project, Role: role, Target: r.target(project)}, nil
		}
		x.start()
		x.firstSleep()
		dials := x.home.dials()
		kinds, _ := x.broker.counts()
		for _, c := range []struct {
			b   []byte
			err error
		}{{[]byte("1\n"), nil}, {[]byte{}, nil}, {nil, errors.New("unreadable")}} {
			mu.Lock()
			floor, floorErr = c.b, c.err
			mu.Unlock()
			_, err := port.PlanStart("alpha", "lead")
			var dr *DriveRefusal
			if !errors.As(err, &dr) || dr.Code != codePtraceScope {
				t.Fatalf("PlanStart: %v", err)
			}
		}
		if planned != 0 || x.home.dials() != dials {
			t.Fatal("a refused floor planned, or called the home")
		}
		if now, _ := x.broker.counts(); !reflect.DeepEqual(now, kinds) {
			t.Fatalf("the launcher saw %v, %v before", now, kinds)
		}
		if !strings.Contains(x.log.String(), "start plan of alpha/lead: refused "+codePtraceScope) ||
			strings.Contains(x.log.String(), "no card is asked for") {
			t.Fatalf("log:\n%s", x.log)
		}
		mu.Lock()
		floor, floorErr = []byte("2\n"), nil
		mu.Unlock()
		if plan, err := port.PlanStart("alpha", "lead"); err != nil || planned != 1 || plan.Project != "alpha" {
			t.Fatalf("a floor of 2: %+v %v", plan, err)
		}
	})

	t.Run("ActivationOffStartsNothing", func(t *testing.T) {
		r := newMRRig(t)
		r.define("alpha")
		x := newMRRun(t, r)
		withDrive(x, func() ([]byte, error) { return []byte("2"), nil })
		x.cfg.Home.Activation = homeclient.LocalActivation{}
		x.home.rows = []homegate.SnapshotRow{mrRow(t, r, "alpha")}
		m := x.start()
		x.firstSleep()
		kinds, _ := x.broker.counts()
		spy := &homeSpy{Client: m.home}
		ctl, err := managedController(m.reg, m.drive.launcherFuncs(m.launch), spy, passPreflight{}, m.Clock)
		if err != nil {
			t.Fatal(err)
		}
		m.drive.life = ctl
		g := r.rootGrant("alpha")
		res := m.drive.Drive(bg, g, m.starter.startRechecks(g))
		wantResult(t, res, resultNotDone, codeDriveLaunchRefused)
		if !errors.Is(spy.err, homeclient.ErrActivationOff) {
			t.Fatalf("the home's bind answered %v, want activation-off", spy.err)
		}
		if now, _ := x.broker.counts(); !reflect.DeepEqual(now, kinds) {
			t.Fatalf("the launcher saw %v, %v before", now, kinds)
		}
		if e, err := m.reg.Get(mrRole(t, "alpha")); err != nil || e.Intent != nil {
			t.Fatalf("a launch was recorded: %+v %v", e.Intent, err)
		}
	})

	t.Run("ComposedStopForgetsTheSecret", func(t *testing.T) {
		r := newMRRig(t)
		role := r.define("alpha")
		line, in := r.requested("alpha")
		holder, _ := mrUnits(t, line)
		x := newMRRun(t, r)
		withDrive(x, func() ([]byte, error) { return []byte("2"), nil })
		x.home.setDown(true)
		m := x.start()
		x.firstSleep()
		if _, err := m.drive.secrets.draw(holder); err != nil {
			t.Fatal(err)
		}
		if _, _, err := m.stopLaunch(bg, r.key("alpha"), role, assignment.LaunchID{Epoch: in.Epoch, Intent: in.ID}); err != nil {
			t.Fatalf("stopLaunch: %v", err)
		}
		if _, ok := m.drive.secrets.secret(holder); ok {
			t.Fatal("the stopped launch's secret is held")
		}
	})

	restartCases(t)
}

// vsockReader is a vsock mode that a test changes.
type vsockReader struct {
	mu  sync.Mutex
	b   []byte
	err error
}

func (v *vsockReader) read() ([]byte, error) { v.mu.Lock(); defer v.mu.Unlock(); return v.b, v.err }

func (v *vsockReader) set(b string, err error) {
	v.mu.Lock()
	v.b, v.err = []byte(b), err
	v.mu.Unlock()
}

// wantDriveRefusal checks a preflight's refusal by its code.
func wantDriveRefusal(t *testing.T, err error, code string) {
	t.Helper()
	var dr *DriveRefusal
	if !errors.As(err, &dr) || dr.Code != code {
		t.Fatalf("%v, want a refusal %s", err, code)
	}
}

// TestVsockModeBeforeCard holds the daemon's own check of the host's vsock
// mode: no card is asked for and nothing is bound without local.
func TestVsockModeBeforeCard(t *testing.T) {
	unread := errors.New("planted reader error")
	// The launcher's table (vsockRefusals of internal/launcher's
	// vsock_linux_test.go): both accept and refuse the same values.
	refused := []struct {
		name, b string
		err     error
	}{
		{"global", "global\n", nil},
		{"empty", "", nil},
		{"a line feed alone", "\n", nil},
		{"a blank after", "local ", nil},
		{"a blank before", " local\n", nil},
		{"upper case", "LOCAL\n", nil},
		{"two line feeds", "local\n\n", nil},
		{"a longer word", "localx", nil},
		{"over 16 bytes", "local\nplanted-text\n", nil},
		{"a reader error", "local\n", unread},
	}

	t.Run("TheLaunchersValues", func(t *testing.T) {
		x, v := newDVRig(t), &vsockReader{}
		x.d.vsock = v.read
		for _, ok := range []string{"local", "local\n"} {
			v.set(ok, nil)
			if err := x.d.Preflight(x.role); err != nil {
				t.Errorf("%q: %v", ok, err)
			}
		}
		for _, c := range refused {
			t.Run(c.name, func(t *testing.T) {
				v.set(c.b, c.err)
				wantDriveRefusal(t, x.d.Preflight(x.role), codeVsockMode)
			})
		}
	})

	t.Run("TheReader", func(t *testing.T) {
		if vsockModeFile != "/proc/sys/net/vsock/child_ns_mode" ||
			reflect.ValueOf(newManagedDrive(&managedDrive{}).vsock).Pointer() != reflect.ValueOf(readVsockMode).Pointer() {
			t.Fatal("the production drive does not read the launcher's file")
		}
		dir := t.TempDir()
		file, link := filepath.Join(dir, "planted-file"), filepath.Join(dir, "planted-link")
		if err := os.WriteFile(file, []byte("local\nplanted-text\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(file, link); err != nil {
			t.Fatal(err)
		}
		if b, err := readKernelValue(file, "the vsock mode"); err != nil || string(b) != "local\nplanted-te" {
			t.Fatalf("%q %v, want the first 16 bytes", b, err)
		}
		for path, want := range map[string]string{
			link:                       "leaddaemon: the vsock mode cannot be opened",
			filepath.Join(dir, "none"): "leaddaemon: the vsock mode cannot be opened",
			dir:                        "leaddaemon: the vsock mode cannot be read",
		} {
			if b, err := readKernelValue(path, "the vsock mode"); err == nil || err.Error() != want || len(b) != 0 {
				t.Errorf("%q %v, want %s", b, err, want)
			}
		}
	})

	// A composed daemon: its planner, its starter's drive and its log.
	t.Run("WrongModeAsksNoCard", func(t *testing.T) {
		r := newMRRig(t)
		r.define("alpha")
		x, v, port := newMRRun(t, r), &vsockReader{}, &StartPort{}
		withDrive(x, func() ([]byte, error) { return []byte("2"), nil })
		x.cfg.driveSeams = func(d *managedDrive) {
			d.ptrace, d.vsock = func() ([]byte, error) { return []byte("2"), nil }, v.read
		}
		x.cfg.Starts = port
		planned := 0
		x.cfg.Plan = func(project, role string) (StartPlan, error) {
			planned++
			return StartPlan{Project: project, Role: role, Target: r.target(project)}, nil
		}
		m := x.start()
		x.firstSleep()
		dials := x.home.dials()
		kinds, _ := x.broker.counts()
		untouched := func() {
			t.Helper()
			if x.home.dials() != dials {
				t.Fatal("a wrong mode called the home")
			}
			if now, _ := x.broker.counts(); !reflect.DeepEqual(now, kinds) {
				t.Fatalf("the launcher saw %v, %v before", now, kinds)
			}
		}
		const line = "start plan of alpha/lead: refused " + codeVsockMode
		bad := []struct {
			b   string
			err error
		}{{"local\nplanted-text\n", nil}, {"", nil}, {"", unread}}
		for i, c := range bad {
			v.set(c.b, c.err)
			_, err := port.PlanStart("alpha", "lead")
			wantDriveRefusal(t, err, codeVsockMode)
			if err.Error() != "managed start: refused: "+codeVsockMode {
				t.Fatalf("the refusal says more than its code: %v", err)
			}
			if n := strings.Count(x.log.String(), line); n != i+1 {
				t.Fatalf("%d log lines after %d refusals:\n%s", n, i+1, x.log)
			}
		}
		if planned != 0 {
			t.Fatal("a wrong mode planned")
		}
		untouched()
		v.set("local\n", nil)
		if plan, err := port.PlanStart("alpha", "lead"); err != nil || planned != 1 || plan.Project != "alpha" {
			t.Fatalf("local: %+v %v, planned %d times", plan, err, planned)
		}

		// The mode turns wrong after the card: the grant's own check refuses,
		// and the result and its log line hold the code only.
		g := r.rootGrant("alpha")
		for _, c := range bad {
			v.set(c.b, c.err)
			res := m.drive.Drive(context.Background(), g, m.starter.startRechecks(g))
			if res != (DriveResult{Result: resultNotDone, Reason: codeVsockMode}) {
				t.Fatalf("result %+v", res)
			}
			if err := m.starter.drive(context.Background(), g, m.starter.startRechecks(g)); err != nil {
				t.Fatal(err)
			}
		}
		untouched()
		if e, err := m.reg.Get(mrRole(t, "alpha")); err != nil || e.Intent != nil {
			t.Fatalf("a launch was recorded: %+v %v", e.Intent, err)
		}
		log := x.log.String()
		if !strings.Contains(log, ": "+resultNotDone+", "+codeVsockMode+", ") {
			t.Fatalf("no result line:\n%s", log)
		}
		if strings.Contains(log, "planted") {
			t.Fatalf("the value read or the reader's error is in the log:\n%s", log)
		}
	})

	t.Run("CheckedAgainBeforeBind", func(t *testing.T) {
		for _, c := range refused {
			x, v := newDVRig(t), &vsockReader{}
			x.d.vsock = v.read
			v.set("local\n", nil)
			if err := x.d.Preflight(x.role); err != nil {
				t.Fatalf("before the card: %v", err)
			}
			v.set(c.b, c.err)
			wantResult(t, x.drive(), resultNotDone, codeVsockMode)
			if x.life.count("bound") != 0 || x.broker.starts() != 0 {
				t.Fatalf("%s: a refused preflight bound a launch", c.name)
			}
			if strings.Contains(x.log(), "planted") {
				t.Fatalf("%s: log:\n%s", c.name, x.log())
			}
		}
	})

	t.Run("AfterThePtraceFloorAndBeforeTheCloser", func(t *testing.T) {
		x, v := newDVRig(t), &vsockReader{}
		x.d.vsock = v.read
		x.d.closer.pend(x.role, assignment.LaunchID{}, leadlifecycle.RetireWhenClosed, "test")
		v.set("global\n", nil)
		x.floor = []byte("1\n")
		wantDriveRefusal(t, x.d.Preflight(x.role), codePtraceScope)
		x.floor = []byte("2\n")
		wantDriveRefusal(t, x.d.Preflight(x.role), codeVsockMode)
		v.set("local\n", nil)
		wantDriveRefusal(t, x.d.Preflight(x.role), codeRestartClosing)
	})
}

// dvPrior is a role whose last launch failed, and a grant whose card names it
// with the registry's word.
func dvPrior(t *testing.T) (*dvRig, StartGrant) {
	x := newDVRig(t)
	_, in := x.r.launch(dvProject)
	x.r.outcome(dvProject, in, leadregistry.OutcomeFailed, "")
	g := x.grant()
	g.Launch = deskLaunchOf(in.Epoch, in.ID)
	g.Start.Supersedes = &controlcard.Supersedes{RoleEpoch: strconv.FormatUint(in.Epoch, 10), Intent: in.ID, Outcome: string(leadregistry.OutcomeFailed)}
	return x, g
}

// newDVComposed is a composed daemon (its control journal open) whose drive
// runs over the dv rig's seams: the fake lifecycle, the counted secrets, the
// fake clock, the snapshot, the ptrace floor, the vsock mode, the activation,
// the dial and the timeout. The rig's registry handle is the daemon's once it started (the
// daemon opens the registry itself), the rig's launcher seam is the drive's,
// and the drive has the rig's spec producer.
func newDVComposed(t *testing.T) (*dvRig, *managedDaemon) {
	t.Helper()
	x := newDVRig(t)
	run := newMRRun(t, x.r)
	withDrive(run, x.d.ptrace)
	run.cfg.driveSeams = func(d *managedDrive) {
		d.life, d.secrets, d.clock, d.snapshot = x.life, x.secrets, x.clock, x.snapshot
		d.ptrace, d.vsock, d.readActivation, d.openDial, d.timeout = x.d.ptrace, x.d.vsock, x.d.readActivation, x.d.openDial, x.d.timeout
	}
	m := run.start()
	run.firstSleep()
	x.r.reg = m.reg
	x.d = m.drive
	x.funcs = m.drive.launcherFuncs(x.broker.client(t))
	x.withSpec()
	return x, m
}

// withDrive gives the composed daemon its drive: an instance run folder, the
// daemon's group, a root recheck that passes, the ptrace floor's reader and a
// vsock mode of local.
func withDrive(x *mrRun, floor func() ([]byte, error)) {
	x.cfg.InstanceRun, x.cfg.DaemonGID = "/r", mrDaemonUID
	x.cfg.RootRecheck = func(context.Context, StartGrant) error { return nil }
	x.cfg.driveSeams = func(d *managedDrive) { d.ptrace, d.vsock = floor, vsockLocal }
}

// vsockLocal is a host whose vsock mode is right. Every drive of a test needs a
// reader of its own: the production one reads the test machine's value.
func vsockLocal() ([]byte, error) { return []byte("local\n"), nil }

// mrRow is the ledger row of the project's lead with the daemon's holder.
func mrRow(t *testing.T, r *mrRig, project string) homegate.SnapshotRow {
	t.Helper()
	head, err := frame.Marshal(r.head(project), homeDirectoryMaxField)
	if err != nil {
		t.Fatal(err)
	}
	holder, err := frame.Marshal(assignment.Binding{Kind: "managed", Store: launchrec.DaemonStore, ID: "bind-" + project,
		Authority: r.id.Authority, Incarnation: r.id.Incarnation, Conversation: "managed/" + project}, homeDirectoryMaxField)
	if err != nil {
		t.Fatal(err)
	}
	return homegate.SnapshotRow{Head: head, Holder: holder, PublicDigest: mrHex("1d2c3b4a")}
}

// homeSpy is the home client with the bind's answer kept.
type homeSpy struct {
	*homeclient.Client
	err error
}

func (h *homeSpy) Bind(ctx context.Context, req homeclient.BindRequest) (launchrec.Verified, error) {
	v, err := h.Client.Bind(ctx, req)
	h.err = err
	return v, err
}

// passPreflight is a lifecycle preflight that passes.
type passPreflight struct{}

func (passPreflight) Check(context.Context, leadrole.Role, leadregistry.Entry) error { return nil }

// pipeDial is a dial of the fake holder's ends with the real peer check of a
// holderDial before the first byte.
type pipeDial struct {
	h *holderDial
	n *pk4Net
}

func (p pipeDial) Dial(ctx context.Context) (net.Conn, error) {
	c, err := p.n.dial(ctx)
	if err != nil {
		return nil, err
	}
	if err := p.h.checkPeer(c); err != nil {
		c.Close()
		return nil, err
	}
	return c, nil
}

func (p pipeDial) Close() error { return nil }

// dvJournal is the registry's journal on disk.
func dvJournal(x *dvRig) string {
	b, err := os.ReadFile(filepath.Join(x.r.regDir(), leadregistry.FileName))
	if err != nil {
		x.t.Fatal(err)
	}
	return string(b)
}

// journalBytes is the size of the control journal's folder.
func journalBytes(t *testing.T, m *managedDaemon) int64 {
	t.Helper()
	entries, err := os.ReadDir(m.cfg.ControlDir)
	if err != nil {
		t.Fatal(err)
	}
	var n int64
	for _, e := range entries {
		info, err := e.Info()
		if err != nil {
			t.Fatal(err)
		}
		n += info.Size()
	}
	return n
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
