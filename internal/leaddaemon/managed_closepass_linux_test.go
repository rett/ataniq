package leaddaemon

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"ataniq/internal/assignment"
	"ataniq/internal/hostlayout"
	"ataniq/internal/launcher/brokerwire"
	"ataniq/internal/leadlifecycle"
	"ataniq/internal/leadregistry"
	"ataniq/internal/leadrole"
	"ataniq/internal/leadunit"
	"ataniq/internal/unitid"
)

// rpLife is the restart pass's fake lifecycle: it records every close and
// answers from a list of errors, then dvClosed.
type rpLife struct {
	mu    sync.Mutex
	calls []rpCall
	errs  []error
}

type rpCall struct {
	role   leadrole.Role
	launch assignment.LaunchID
	rule   leadlifecycle.RetireRule
}

func (l *rpLife) CloseLaunch(_ context.Context, role leadrole.Role, launch assignment.LaunchID, opt leadlifecycle.CloseOptions) (leadlifecycle.CloseResult, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.calls = append(l.calls, rpCall{role: role, launch: launch, rule: opt.Retire})
	if len(l.errs) > 0 {
		err := l.errs[0]
		l.errs = l.errs[1:]
		return leadlifecycle.CloseResult{Uncertain: true}, err
	}
	return dvClosed, nil
}

func (l *rpLife) closed() []rpCall {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]rpCall(nil), l.calls...)
}

func TestDriveKeepsRetryLoopCloseProof(t *testing.T) {
	ctx := context.Background()
	role := mrRole(t, "alpha")
	life := &rpLife{}
	c := newLaunchCloser(life, leadunit.NewFakeClock(dtT0), t.Logf)
	old := assignment.LaunchID{Epoch: 1, Intent: "first"}
	p := c.pend(role, old, leadlifecycle.RetireWhenClosed, "failed-start")
	// The retry loop gets the first turn after pend wakes it.
	if res, err := c.try(ctx, role); err != nil || res != dvClosed || c.holds(role) {
		t.Fatalf("retry close = %+v, %v, held %t", res, err, c.holds(role))
	}
	life.errs = []error{leadunit.ErrUnavailable}
	next := assignment.LaunchID{Epoch: 2, Intent: "next"}
	c.pend(role, next, leadlifecycle.RetireWhenClosed, "failed-start")
	if res, err := c.tryPending(ctx, role, p); err != nil || res != dvClosed {
		t.Fatalf("drive lost the first launch's close proof: %+v, %v", res, err)
	}
	if _, err := c.try(ctx, role); !errors.Is(err, leadunit.ErrUnavailable) || !c.holds(role) {
		t.Fatalf("next launch close = %v, held %t", err, c.holds(role))
	}
	if calls := life.closed(); len(calls) != 2 || calls[0].launch != old || calls[1].launch != next {
		t.Fatalf("want one close per launch, got %+v", calls)
	}
}

// rpRig is a registry with launches in every state the pass reads, and a
// closer over the fake lifecycle.
type rpRig struct {
	t      *testing.T
	r      *mrRig
	life   *rpLife
	clock  *leadunit.FakeClock
	closer *launchCloser
	mu     sync.Mutex
	logs   []string
}

func newRPRig(t *testing.T) *rpRig {
	x := &rpRig{t: t, r: newMRRig(t), life: &rpLife{}, clock: leadunit.NewFakeClock(dtT0)}
	x.closer = newLaunchCloser(x.life, x.clock, func(format string, a ...any) {
		x.mu.Lock()
		x.logs = append(x.logs, fmt.Sprintf(format, a...))
		x.mu.Unlock()
	})
	return x
}

func (x *rpRig) log() string {
	x.mu.Lock()
	defer x.mu.Unlock()
	return strings.Join(x.logs, "\n")
}

// launch binds the next launch of the project's lead and moves its holder's
// and its workload's entries through the stages given ("" leaves one bound),
// then writes the outcome, unless it is "".
func (x *rpRig) launch(project string, holder, workload []leadregistry.DispatchStage, outcome leadregistry.Outcome) assignment.LaunchID {
	x.t.Helper()
	role := x.r.define2(project)
	_, in := x.r.launch(project)
	id := assignment.LaunchID{Epoch: in.Epoch, Intent: in.ID}
	for i, stages := range [][]leadregistry.DispatchStage{holder, workload} {
		p := []unitid.Purpose{unitid.Holder, unitid.Workload}[i]
		for _, st := range stages {
			ch := leadregistry.DispatchChange{Stage: st}
			if st == leadregistry.StageObserved || st == leadregistry.StageGone {
				ch.InvocationID = "inv-" + string(p)
			}
			if st == leadregistry.StageObserved {
				ch.ControlGroupPath = "/test.slice/" + string(p) + ".service"
			}
			if _, err := x.r.reg.RecordDispatch(role, id, p, ch); err != nil {
				x.t.Fatalf("%s %s: %v", p, st, err)
			}
		}
	}
	if outcome != "" {
		ev := leadregistry.UnitEvidence{}
		if outcome == leadregistry.OutcomeLaunched {
			ev = leadregistry.UnitEvidence{InvocationID: "inv-" + string(unitid.Holder), ControlGroupPath: "/test.slice/holder.service"}
		}
		if _, err := x.r.reg.RecordOutcomeWith(role, in.ID, in.Epoch, outcome, ev, leadregistry.OutcomeOptions{}); err != nil {
			x.t.Fatal(err)
		}
	}
	return id
}

// define2 defines the project's lead once.
func (r *mrRig) define2(project string) leadrole.Role {
	role := mrRole(r.t, project)
	if _, err := r.reg.Get(role); err != nil {
		r.define(project)
	}
	return role
}

var (
	rpReq = leadregistry.StageRequested
	rpObs = leadregistry.StageObserved
	rpGon = leadregistry.StageGone
)

// pass runs the restart pass and then the closer's loop until the set is
// empty, the fake clock moved whenever the loop waits.
func (x *rpRig) pass() {
	x.t.Helper()
	if err := restartPass(x.r.reg, x.closer, func(format string, a ...any) {
		x.mu.Lock()
		x.logs = append(x.logs, fmt.Sprintf(format, a...))
		x.mu.Unlock()
	}); err != nil {
		x.t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); x.closer.run(ctx) }()
	deadline := time.Now().Add(30 * time.Second)
	for x.closer.left() > 0 {
		bctx, bcancel := context.WithTimeout(context.Background(), 2*time.Millisecond)
		if x.clock.BlockUntil(bctx, 1) == nil {
			x.clock.Advance(closeRetry)
		}
		bcancel()
		if time.Now().After(deadline) {
			x.t.Fatal("the pass did not end")
		}
	}
	cancel()
	<-done
}

// wantCloses checks the closes of the pass: one per launch named, in the
// restart pass's rule.
func (x *rpRig) wantCloses(want ...assignment.LaunchID) {
	x.t.Helper()
	got := map[assignment.LaunchID]int{}
	for _, c := range x.life.closed() {
		if c.rule != leadlifecycle.RetireIfNeverSent {
			x.t.Fatalf("a close of the pass with rule %d", c.rule)
		}
		got[c.launch]++
	}
	if len(got) != len(want) {
		x.t.Fatalf("closes %v, want %v", got, want)
	}
	for _, w := range want {
		if got[w] == 0 {
			x.t.Fatalf("closes %v, want %v", got, want)
		}
	}
}

// restartCases are the restart pass's cases of TestManagedStartDrive.
func restartCases(t *testing.T) {
	t.Run("RestartClosesEveryOpenLaunch", func(t *testing.T) {
		x := newRPRig(t)
		a := x.launch("alpha", []leadregistry.DispatchStage{rpReq}, nil, "")
		b := x.launch("beta", []leadregistry.DispatchStage{rpReq, rpObs}, nil, leadregistry.OutcomeLaunched)
		c := x.launch("gamma", []leadregistry.DispatchStage{rpReq, rpObs}, []leadregistry.DispatchStage{rpReq}, leadregistry.OutcomeLaunched)
		x.pass()
		x.wantCloses(a, b, c)
		if n := strings.Count(x.log(), "("+codeDaemonRestart+"): closed"); n != 3 {
			t.Fatalf("%d closes logged with %s:\n%s", n, codeDaemonRestart, x.log())
		}
	})

	t.Run("RestartClosesAnOpenWorkloadUnderAClosedHolder", func(t *testing.T) {
		x := newRPRig(t)
		a := x.launch("alpha", []leadregistry.DispatchStage{rpReq, rpObs, rpGon}, []leadregistry.DispatchStage{rpReq, rpObs}, leadregistry.OutcomeLaunched)
		x.pass()
		x.wantCloses(a)
	})

	t.Run("RestartFinishesAnInterruptedClose", func(t *testing.T) {
		x := newRPRig(t)
		// Both entries closed, or the holder's closed and the workload's
		// still bound: only the launcher's half of the close is left.
		a := x.launch("alpha", []leadregistry.DispatchStage{rpReq, rpObs, rpGon}, nil, leadregistry.OutcomeLaunched)
		b := x.launch("beta", []leadregistry.DispatchStage{rpReq, rpObs, rpGon}, []leadregistry.DispatchStage{rpReq, rpObs, rpGon}, leadregistry.OutcomeLaunched)
		// An older launch of a role with a newer one is never closed here.
		x.launch("gamma", []leadregistry.DispatchStage{rpReq, leadregistry.StageNeverSent}, nil, leadregistry.OutcomeAbandoned)
		c := x.launch("gamma", []leadregistry.DispatchStage{rpReq, rpObs, rpGon}, nil, leadregistry.OutcomeLaunched)
		x.pass()
		x.wantCloses(a, b, c)
	})

	t.Run("RestartRetriesUntilTheLauncherAnswers", func(t *testing.T) {
		x := newRPRig(t)
		a := x.launch("alpha", []leadregistry.DispatchStage{rpReq, rpObs}, nil, leadregistry.OutcomeLaunched)
		down := fmt.Errorf("down: %w", leadunit.ErrUnavailable)
		x.life.errs = []error{down, down, down}
		x.pass()
		if n := len(x.life.closed()); n != 4 {
			t.Fatalf("%d tries, want 4", n)
		}
		x.wantCloses(a)
		if n := strings.Count(x.log(), "launcher-unavailable"); n != 1 {
			t.Fatalf("the code is logged %d times, want once:\n%s", n, x.log())
		}
		if got := x.clock.Now().Sub(dtT0); got != 3*closeRetry {
			t.Fatalf("the tries took %s, want %s", got, 3*closeRetry)
		}
	})

	t.Run("RestartBlocksAStartOfAnUnclosedRole", func(t *testing.T) {
		x := newRPRig(t)
		x.launch("alpha", []leadregistry.DispatchStage{rpReq, rpObs}, nil, leadregistry.OutcomeLaunched)
		beta := x.r.define2("beta")
		if err := restartPass(x.r.reg, x.closer, func(string, ...any) {}); err != nil {
			t.Fatal(err)
		}
		d := newManagedDrive(&managedDrive{closer: x.closer, ptrace: func() ([]byte, error) { return []byte("2"), nil }, vsock: vsockLocal})
		if err := d.Preflight(mrRole(t, "alpha")); err == nil || err.(*DriveRefusal).Code != codeRestartClosing {
			t.Fatalf("alpha: %v", err)
		}
		if err := d.Preflight(beta); err != nil {
			t.Fatalf("beta: %v", err)
		}
		if _, err := x.closer.try(context.Background(), mrRole(t, "alpha")); err != nil {
			t.Fatal(err)
		}
		if err := d.Preflight(mrRole(t, "alpha")); err != nil {
			t.Fatalf("alpha after its close: %v", err)
		}
	})

	t.Run("RestartStopsAReleasedLaunch", func(t *testing.T) {
		x := newRPRig(t)
		// Released before the restart: both units observed, outcome
		// launched. The pass does not ask; it closes, and does not retire a
		// launch that ran.
		a := x.launch("alpha", []leadregistry.DispatchStage{rpReq, rpObs}, []leadregistry.DispatchStage{rpReq, rpObs}, leadregistry.OutcomeLaunched)
		x.pass()
		x.wantCloses(a)
	})

	t.Run("RestartReadsNoSecret", func(t *testing.T) {
		// The pass and its close run through the real lifecycle and the
		// drive's own launcher seam over a table that holds the launch's
		// secret: the close makes the launch's handle through the seam, and
		// the seam draws for a handle of an armed start only.
		x := newRPRig(t)
		a := x.launch("alpha", []leadregistry.DispatchStage{rpReq, rpObs, rpGon}, nil, leadregistry.OutcomeLaunched)
		role := mrRole(t, "alpha")
		holder := ""
		entries, err := x.r.reg.Dispatches(role)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range entries {
			if e.Launch == a && e.Purpose == unitid.Holder {
				holder = e.Name
			}
		}
		table := newLaunchSecrets(nil)
		if _, err := table.draw(holder); err != nil {
			t.Fatal(err)
		}
		held, ok := table.secret(holder)
		if !ok {
			t.Fatal("the table holds no secret for the holder")
		}
		want := append([]byte(nil), held...)
		clear(held)
		counted := &dvSecrets{t: table}
		broker := newMRBroker()
		d := &managedDrive{reg: x.r.reg, secrets: counted, clock: x.clock, logf: func(string, ...any) {}}
		f := d.launcherFuncs(broker.client(t))
		var handles atomic.Int32
		handle := f.LaunchFunc
		f.LaunchFunc = func(line []byte) (leadlifecycle.LaunchUnits, error) {
			handles.Add(1)
			return handle(line)
		}
		ctl, err := managedController(x.r.reg, f, nil, refusePreflight{}, x.clock)
		if err != nil {
			t.Fatal(err)
		}
		d.life = ctl
		newManagedDrive(d)
		if err := restartPass(x.r.reg, d.closer, func(string, ...any) {}); err != nil {
			t.Fatal(err)
		}
		if !d.closer.holds(role) {
			t.Fatal("the pass did not put the role in the closing set")
		}
		res, err := d.closer.try(context.Background(), role)
		if err != nil || !res.Closed() || res.StillOpen || res.Uncertain || d.closer.holds(role) {
			t.Fatalf("close %+v, %v, held %t: want a done close", res, err, d.closer.holds(role))
		}
		kinds, asked := broker.counts()
		if handles.Load() == 0 || len(asked) != 2 || kinds[brokerwire.KindConsumed] != 2 || len(kinds) != 1 {
			t.Fatalf("%d handles, the launcher saw %v asking %v: want the close's two questions through the seam and no start", handles.Load(), kinds, asked)
		}
		if dr, rd, fg := counted.counts(); dr+rd+fg != 0 {
			t.Fatalf("the pass drew %d, read %d and forgot %d secrets", dr, rd, fg)
		}
		got, ok := table.secret(holder)
		if !ok || !bytes.Equal(got, want) {
			t.Fatal("the pass changed the secret the table holds")
		}
	})

	t.Run("CloseHoldsTheRoleUnlessTheLaunchMoved", func(t *testing.T) {
		// Through the lifecycle: only a launch that is no longer the role's
		// leaves the set; a registry that cannot be read keeps the role held.
		x := newRPRig(t)
		a := x.launch("alpha", []leadregistry.DispatchStage{rpReq, rpObs}, nil, leadregistry.OutcomeLaunched)
		role := mrRole(t, "alpha")
		ctl, err := managedController(x.r.reg, leadlifecycle.LauncherFuncs{}, nil, refusePreflight{}, x.clock)
		if err != nil {
			t.Fatal(err)
		}
		c := newLaunchCloser(ctl, x.clock, func(string, ...any) {})
		c.pend(role, assignment.LaunchID{Epoch: a.Epoch, Intent: "launch-other"}, leadlifecycle.RetireIfNeverSent, codeDaemonRestart)
		if _, err := c.try(context.Background(), role); !errors.Is(err, leadlifecycle.ErrLaunchMismatch) || c.holds(role) {
			t.Fatalf("another launch: %v, held %t", err, c.holds(role))
		}
		c.pend(role, a, leadlifecycle.RetireIfNeverSent, codeDaemonRestart)
		x.r.reg.Close()
		if _, err := c.try(context.Background(), role); err == nil || !c.holds(role) {
			t.Fatalf("a registry fault: %v, held %t", err, c.holds(role))
		}
	})

	t.Run("RestartLeavesAnOwedLaunchToTheJudgement", func(t *testing.T) {
		x := newRPRig(t)
		x.launch("alpha", nil, nil, "")
		b := x.launch("beta", []leadregistry.DispatchStage{rpReq}, nil, "")
		x.pass()
		x.wantCloses(b)
	})

	t.Run("UnnamedCloseFindsTheLaunch", func(t *testing.T) {
		// A bound start whose launch the drive could not name is closed with
		// the launch the registry names, unless that is the launch the role
		// had before the bind; a registry that cannot be read, or a closer
		// with no reading of it, keeps the role held.
		x := newRPRig(t)
		x.closer.current = registryLaunch(x.r.reg)
		a := x.launch("alpha", []leadregistry.DispatchStage{rpReq, rpObs}, nil, leadregistry.OutcomeLaunched)
		b := x.launch("beta", []leadregistry.DispatchStage{rpReq, rpObs}, nil, leadregistry.OutcomeLaunched)
		alpha, beta := mrRole(t, "alpha"), mrRole(t, "beta")
		x.closer.pendUnnamed(alpha, nil, codeDriveLaunchUncertain)
		if !x.closer.holds(alpha) {
			t.Fatal("an unnamed close does not hold its role")
		}
		if _, err := x.closer.try(context.Background(), alpha); err != nil || x.closer.holds(alpha) {
			t.Fatalf("the close of the launch the registry names: %v, held %t", err, x.closer.holds(alpha))
		}
		if cl := x.life.closed(); len(cl) != 1 || cl[0].role != alpha || cl[0].launch != a || cl[0].rule != leadlifecycle.RetireWhenClosed {
			t.Fatalf("closes %+v, want one of alpha's launch that retires when closed", cl)
		}
		x.closer.pendUnnamed(beta, &b, codeDriveLaunchUncertain)
		if _, err := x.closer.try(context.Background(), beta); err != nil || x.closer.holds(beta) {
			t.Fatalf("the role's launch from before the bind: %v, held %t", err, x.closer.holds(beta))
		}
		if len(x.life.closed()) != 1 || !strings.Contains(x.log(), "no launch of the start is in the registry; nothing to close") {
			t.Fatalf("a launch from before the bind was closed, or the log is silent:\n%s", x.log())
		}

		// The registry cannot be read: held over three tries, one line.
		y := newRPRig(t)
		y.closer.current = registryLaunch(y.r.reg)
		y.launch("alpha", []leadregistry.DispatchStage{rpReq, rpObs}, nil, leadregistry.OutcomeLaunched)
		y.r.reg.Close()
		y.closer.pendUnnamed(alpha, nil, codeDriveLaunchUncertain)
		for i := 0; i < 3; i++ {
			if _, err := y.closer.try(context.Background(), alpha); err != nil || !y.closer.holds(alpha) {
				t.Fatalf("try %d: %v, held %t", i, err, y.closer.holds(alpha))
			}
		}
		if n := strings.Count(y.log(), "launch-unnamed"); n != 1 || len(y.life.closed()) != 0 {
			t.Fatalf("%d launch-unnamed lines, %d closes:\n%s", n, len(y.life.closed()), y.log())
		}

		// A closer with no reading of the registry names nothing.
		z := newRPRig(t)
		z.launch("alpha", []leadregistry.DispatchStage{rpReq, rpObs}, nil, leadregistry.OutcomeLaunched)
		z.closer.pendUnnamed(alpha, nil, codeDriveLaunchUncertain)
		if _, err := z.closer.try(context.Background(), alpha); err != nil || !z.closer.holds(alpha) || len(z.life.closed()) != 0 {
			t.Fatalf("a closer with no current: %v, held %t", err, z.closer.holds(alpha))
		}
	})
}

// The restart pass says what becomes of the launches that it found open. Only in
// the dev launch build can one of them be taken back.
func TestRestartPassLine(t *testing.T) {
	x := newRPRig(t)
	x.launch("alpha", []leadregistry.DispatchStage{rpReq, rpObs}, []leadregistry.DispatchStage{rpReq, rpObs}, leadregistry.OutcomeLaunched)
	x.pass()
	want := "restart: 1 managed launch(es) may still hold a unit or an open name; each is closed (daemon-restart), and its role refuses a start until then"
	if hostlayout.Mode == "devlaunch" {
		want = "restart: 1 managed launch(es) may still hold a unit or an open name; each is closed (daemon-restart) unless it is taken back before the daemon is ready, and its role refuses a start until then"
	}
	if got, _, _ := strings.Cut(x.log(), "\n"); got != want {
		t.Errorf("the pass logged\n%s\nwant\n%s", got, want)
	}
}

func TestCloserTakeOut(t *testing.T) {
	alpha, beta := mrRole(t, "alpha"), mrRole(t, "beta")
	launch := assignment.LaunchID{Epoch: 3, Intent: "third"}
	// closer has alpha's launch in its set, as the restart pass leaves it.
	closer := func(t *testing.T) (*launchCloser, *rpLife) {
		life := &rpLife{}
		c := newLaunchCloser(life, leadunit.NewFakeClock(dtT0), t.Logf)
		c.pend(alpha, launch, leadlifecycle.RetireIfNeverSent, codeDaemonRestart)
		return c, life
	}
	kept := func(t *testing.T, c *launchCloser, role leadrole.Role, l assignment.LaunchID) {
		t.Helper()
		held := c.holds(alpha)
		if c.takeOut(role, l) || c.holds(alpha) != held {
			t.Fatalf("%s, launch %v was taken out of the set", role, l)
		}
	}

	t.Run("OnlyTheExactLaunch", func(t *testing.T) {
		c, life := closer(t)
		c.pend(beta, launch, leadlifecycle.RetireIfNeverSent, codeDaemonRestart)
		kept(t, c, alpha, assignment.LaunchID{})
		kept(t, c, alpha, assignment.LaunchID{Epoch: 2, Intent: launch.Intent})
		kept(t, c, alpha, assignment.LaunchID{Epoch: launch.Epoch, Intent: "other"})
		kept(t, c, mrRole(t, "gamma"), launch)
		if !c.takeOut(alpha, launch) || c.holds(alpha) || !c.holds(beta) || c.left() != 1 {
			t.Fatalf("alpha held %t, beta held %t, want only alpha taken out", c.holds(alpha), c.holds(beta))
		}
		kept(t, c, alpha, launch)
		if n := len(life.closed()); n != 0 {
			t.Fatalf("%d closes, want none", n)
		}
	})

	t.Run("NotAnUnnamedClose", func(t *testing.T) {
		c, _ := closer(t)
		c.pendUnnamed(alpha, nil, "failed-start")
		kept(t, c, alpha, assignment.LaunchID{})
		kept(t, c, alpha, launch)
	})

	t.Run("NotWhileACloseIsTried", func(t *testing.T) {
		c, _ := closer(t)
		p := c.pending[alpha]
		p.attempt.Lock()
		kept(t, c, alpha, launch)
		p.attempt.Unlock()
		if !c.takeOut(alpha, launch) {
			t.Fatal("not taken out once the try had ended")
		}
	})

	t.Run("OnlyBeforeTheLoopRuns", func(t *testing.T) {
		c, life := closer(t)
		// The launcher is away, so the loop keeps the role and waits.
		life.errs = []error{leadunit.ErrUnavailable}
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() { defer close(done); c.run(ctx) }()
		wait, stop := context.WithTimeout(context.Background(), 30*time.Second)
		defer stop()
		if err := c.clock.(*leadunit.FakeClock).BlockUntil(wait, 1); err != nil {
			t.Fatal(err)
		}
		kept(t, c, alpha, launch)
		cancel()
		<-done
		kept(t, c, alpha, launch)
	})

	t.Run("TheLoopLeavesItAlone", func(t *testing.T) {
		x := newRPRig(t)
		a := x.launch("alpha", []leadregistry.DispatchStage{rpReq, rpObs}, []leadregistry.DispatchStage{rpReq, rpObs}, leadregistry.OutcomeLaunched)
		b := x.launch("beta", []leadregistry.DispatchStage{rpReq, rpObs}, nil, leadregistry.OutcomeLaunched)
		if err := restartPass(x.r.reg, x.closer, func(string, ...any) {}); err != nil {
			t.Fatal(err)
		}
		if !x.closer.takeOut(alpha, a) {
			t.Fatal("the restart pass's close was not taken out")
		}
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() { defer close(done); x.closer.run(ctx) }()
		for end := time.Now().Add(30 * time.Second); x.closer.left() > 0; time.Sleep(time.Millisecond) {
			if time.Now().After(end) {
				t.Fatal("the loop did not close beta")
			}
		}
		cancel()
		<-done
		x.wantCloses(b)
	})
}
