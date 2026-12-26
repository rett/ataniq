package leaddaemon

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"ataniq/internal/assignment"
	"ataniq/internal/assignment/launchrec"
	"ataniq/internal/homegate"
	"ataniq/internal/launchhandoff/definition"
	"ataniq/internal/leadholder/wire"
	"ataniq/internal/leadlifecycle"
	"ataniq/internal/leadregistry"
	"ataniq/internal/leadrole"
	"ataniq/internal/leadunit"
)

// retireOtherBoot is a boot other than the rig's running one (mrBoot).
const retireOtherBoot = "9f8e7d6c-5b4a-4c3d-8e2f-1a0b9c8d7e6f"

// retireDVLife is the drive's fake lifecycle with the lifecycle's retire: it
// keeps the targets of each call and answers by answer, or retires every
// target when answer is nil.
type retireDVLife struct {
	*dvLife

	mu    sync.Mutex
	asked [][]leadlifecycle.RetireTarget
	// answer is the lifecycle's answer to a retire.
	answer func(ctx context.Context, targets []leadlifecycle.RetireTarget) ([]leadlifecycle.RetireOutcome, error)
	// order, when set, is told "retire" and "bound" as the drive calls them.
	order func(string)
}

func (l *retireDVLife) RetireClosed(ctx context.Context, role leadrole.Role, targets []leadlifecycle.RetireTarget) ([]leadlifecycle.RetireOutcome, error) {
	l.mu.Lock()
	l.asked = append(l.asked, slices.Clone(targets))
	answer, order := l.answer, l.order
	l.mu.Unlock()
	if order != nil {
		order("retire")
	}
	if answer != nil {
		return answer(ctx, targets)
	}
	out := make([]leadlifecycle.RetireOutcome, 0, len(targets))
	for _, t := range targets {
		out = append(out, leadlifecycle.RetireOutcome{Launch: t.Launch, Retired: true})
	}
	return out, nil
}

func (l *retireDVLife) StartBound(ctx context.Context, req leadlifecycle.BoundStart) (leadregistry.Entry, error) {
	if l.order != nil {
		l.order("bound")
	}
	return l.dvLife.StartBound(ctx, req)
}

// calls are the targets of each retire so far.
func (l *retireDVLife) calls() [][]leadlifecycle.RetireTarget {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.asked)
}

// withRetire gives the rig's drive a lifecycle with the retire, on the
// rig's boot.
func withRetire(x *dvRig) *retireDVLife {
	l := &retireDVLife{dvLife: x.life}
	x.d.life = l
	x.d.bootID = func() (string, error) { return mrBoot, nil }
	return l
}

// retireLaunches binds n launches of the rig's project, each with its outcome
// failed, with mods applied to the record of each; oldest first.
func retireLaunches(x *dvRig, n int, mods ...func(i int, r *launchrec.Record)) []assignment.LaunchID {
	x.t.Helper()
	var out []assignment.LaunchID
	for i := 0; i < n; i++ {
		_, in := x.r.launch(dvProject, func(r *launchrec.Record) {
			for _, m := range mods {
				m(i, r)
			}
		})
		x.r.outcome(dvProject, in, leadregistry.OutcomeFailed, "")
		out = append(out, assignment.LaunchID{Epoch: in.Epoch, Intent: in.ID})
	}
	return out
}

// retireIDs are the launches of a call's targets.
func retireIDs(ts []leadlifecycle.RetireTarget) []assignment.LaunchID {
	var out []assignment.LaunchID
	for _, t := range ts {
		out = append(out, t.Launch)
	}
	return out
}

// retireByLaunch answers each target with the outcome code given for its
// launch, "" for retired.
func retireByLaunch(codes map[assignment.LaunchID]string) func(context.Context, []leadlifecycle.RetireTarget) ([]leadlifecycle.RetireOutcome, error) {
	return func(_ context.Context, ts []leadlifecycle.RetireTarget) ([]leadlifecycle.RetireOutcome, error) {
		var out []leadlifecycle.RetireOutcome
		for _, t := range ts {
			c := codes[t.Launch]
			out = append(out, leadlifecycle.RetireOutcome{Launch: t.Launch, Retired: c == "", Code: c})
		}
		return out, nil
	}
}

func TestRetireOlderOrderAndLimit(t *testing.T) {
	x := newDVRig(t)
	l := withRetire(x)
	ids := retireLaunches(x, 3)
	retired, left, err := x.d.retireOlder(context.Background(), x.role, 2, "test")
	if err != nil || retired != 2 || !slices.Equal(left, []string{"over-limit"}) {
		t.Fatalf("retireOlder = %d retired, %q left, %v; want 2, over-limit, nil", retired, left, err)
	}
	calls := l.calls()
	if len(calls) != 1 || !reflect.DeepEqual(retireIDs(calls[0]), []assignment.LaunchID{ids[2], ids[1]}) {
		t.Fatalf("retires %+v, want one of the two newest, newest first (%v, %v)", calls, ids[2], ids[1])
	}
	ls, err := x.r.reg.BoundLaunches()
	if err != nil {
		t.Fatal(err)
	}
	if string(calls[0][0].Line) != string(ls[2].Line) || string(calls[0][1].Line) != string(ls[1].Line) {
		t.Fatal("a target's line is not the registry's line of its launch")
	}
}

func TestRetireOlderSkipsOtherBoot(t *testing.T) {
	x := newDVRig(t)
	l := withRetire(x)
	ids := retireLaunches(x, 3, func(i int, r *launchrec.Record) {
		if i != 1 {
			r.BootID = retireOtherBoot
		}
	})
	l.answer = retireByLaunch(map[assignment.LaunchID]string{ids[1]: "still-open"})
	for try := 1; try <= 2; try++ {
		retired, left, err := x.d.retireOlder(context.Background(), x.role, 8, "test")
		if err != nil || retired != 0 || !slices.Equal(left, []string{"still-open"}) {
			t.Fatalf("try %d: %d retired, %q left, %v; want 0, still-open, nil", try, retired, left, err)
		}
	}
	calls := l.calls()
	if len(calls) != 2 {
		t.Fatalf("%d retires, want 2", len(calls))
	}
	for i, c := range calls {
		if !reflect.DeepEqual(retireIDs(c), []assignment.LaunchID{ids[1]}) {
			t.Fatalf("retire %d asked %v, want only the launch of the running boot %v", i+1, retireIDs(c), ids[1])
		}
	}
}

func TestRetireOlderRemembersFinished(t *testing.T) {
	x := newDVRig(t)
	l := withRetire(x)
	ids := retireLaunches(x, 3)
	// The oldest is retired, the middle one was never consumed, the newest
	// has a name still open.
	l.answer = retireByLaunch(map[assignment.LaunchID]string{ids[2]: "still-open", ids[1]: "not-consumed"})
	retired, left, err := x.d.retireOlder(context.Background(), x.role, 8, "test")
	if err != nil || retired != 1 || !slices.Equal(left, []string{"still-open"}) {
		t.Fatalf("first: %d retired, %q left, %v; want 1, still-open, nil", retired, left, err)
	}
	retired, left, err = x.d.retireOlder(context.Background(), x.role, 8, "test")
	if err != nil || retired != 0 || !slices.Equal(left, []string{"still-open"}) {
		t.Fatalf("second: %d retired, %q left, %v; want 0, still-open, nil", retired, left, err)
	}
	calls := l.calls()
	if len(calls) != 2 || !reflect.DeepEqual(retireIDs(calls[0]), []assignment.LaunchID{ids[2], ids[1], ids[0]}) ||
		!reflect.DeepEqual(retireIDs(calls[1]), []assignment.LaunchID{ids[2]}) {
		t.Fatalf("retires %+v, want all three, then the still-open one only", calls)
	}
}

func TestRetireOlderWithoutTheMethod(t *testing.T) {
	x := newDVRig(t)
	retireLaunches(x, 2)
	asked := false
	x.d.bootID = func() (string, error) { asked = true; return mrBoot, nil }
	retired, left, err := x.d.retireOlder(context.Background(), x.role, 8, "test")
	if retired != 0 || len(left) != 0 || err != nil {
		t.Fatalf("retireOlder = %d, %q, %v; want 0, none, nil", retired, left, err)
	}
	if asked || len(x.life.calls) != 0 || x.log() != "" {
		t.Fatalf("a drive without the retire read the boot (%t), called the lifecycle (%+v) or logged %q", asked, x.life.calls, x.log())
	}
}

func TestRetireOlderLogsCodesOnly(t *testing.T) {
	const secret = "QX-launcher-text-7f3a"
	x := newDVRig(t)
	l := withRetire(x)
	ids := retireLaunches(x, 3)
	who := SafeText(x.role.String())
	line := func(id assignment.LaunchID, what string) string {
		return fmt.Sprintf("managed retire of %s, launch %d/%s (test): %s", who, id.Epoch, SafeText(id.Intent), what)
	}
	l.answer = func(_ context.Context, ts []leadlifecycle.RetireTarget) ([]leadlifecycle.RetireOutcome, error) {
		return []leadlifecycle.RetireOutcome{
			{Launch: ts[0].Launch, Retired: true},
			{Launch: ts[1].Launch, Code: "still-open"},
			{Launch: ts[2].Launch, Code: "unavailable"},
		}, fmt.Errorf("%w: %s", leadunit.ErrUnavailable, secret)
	}
	if _, _, err := x.d.retireOlder(context.Background(), x.role, 8, "test"); !errors.Is(err, leadunit.ErrUnavailable) {
		t.Fatalf("retireOlder: %v, want the lifecycle's error", err)
	}
	want := []string{line(ids[2], "retired"), line(ids[1], "still-open"), line(ids[0], "unavailable")}
	l.answer = func(context.Context, []leadlifecycle.RetireTarget) ([]leadlifecycle.RetireOutcome, error) {
		return nil, fmt.Errorf("%w: %s", leadlifecycle.ErrRoleOpen, secret)
	}
	if _, left, err := x.d.retireOlder(context.Background(), x.role, 8, "test"); !errors.Is(err, leadlifecycle.ErrRoleOpen) || !slices.Equal(left, []string{"unavailable", "unavailable"}) {
		t.Fatalf("retireOlder of an open role: %q left, %v", left, err)
	}
	want = append(want, fmt.Sprintf("managed retire of %s (test): the role holds an open entry", who))
	x.d.bootID = func() (string, error) { return "", errors.New(secret) }
	if _, _, err := x.d.retireOlder(context.Background(), x.role, 8, "test"); err == nil || strings.Contains(err.Error(), secret) {
		t.Fatalf("retireOlder without the boot: %v", err)
	}
	want = append(want, fmt.Sprintf("managed retire of %s (test): the boot cannot be read; nothing is retired", who))
	if got := x.log(); got != strings.Join(want, "\n") {
		t.Fatalf("log:\n%s\nwant:\n%s", got, strings.Join(want, "\n"))
	}
	if strings.Contains(x.log(), secret) {
		t.Fatal("an error's text reached the log")
	}
	if n := len(l.calls()); n != 2 {
		t.Fatalf("%d retires, want 2: none without the boot", n)
	}
}

func TestDriveRetiresBeforeTheBind(t *testing.T) {
	t.Run("AfterThePreflightBeforeTheBind", func(t *testing.T) {
		x, g := dvPrior(t)
		l := withRetire(x)
		var mu sync.Mutex
		var order []string
		note := func(s string) {
			mu.Lock()
			order = append(order, s)
			mu.Unlock()
		}
		floor, snapshot := x.d.ptrace, x.d.snapshot
		x.d.ptrace = func() ([]byte, error) { note("preflight"); return floor() }
		x.d.snapshot = func() *homegate.SnapshotBody { note("snapshot"); return snapshot() }
		l.order = note
		armed, laneFree := -1, false
		l.answer = func(_ context.Context, ts []leadlifecycle.RetireTarget) ([]leadlifecycle.RetireOutcome, error) {
			// Nothing else holds the bind lane in this test: the retire runs
			// outside it only if the lane can be taken here.
			if laneFree = x.d.bindLane.TryLock(); laneFree {
				x.d.bindLane.Unlock()
			}
			x.d.mu.Lock()
			armed = len(x.d.armed)
			x.d.mu.Unlock()
			return []leadlifecycle.RetireOutcome{{Launch: ts[0].Launch, Retired: true}}, nil
		}
		res := x.run(g, pollInterval)
		if res.Launch.Intent == "" || res.Launch.Intent == g.Start.Supersedes.Intent {
			t.Fatalf("result %+v: the start bound no launch of its own", res)
		}
		mu.Lock()
		got := slices.Clone(order)
		mu.Unlock()
		retires := 0
		for _, s := range got {
			if s == "retire" {
				retires++
			}
		}
		if len(got) < 4 || !reflect.DeepEqual(got[:4], []string{"preflight", "retire", "snapshot", "bound"}) || retires != 1 {
			t.Fatalf("calls %v, want the preflight, one retire, then the bind's snapshot and bound start", got)
		}
		calls := l.calls()
		if len(calls) != 1 || len(calls[0]) != 1 || calls[0][0].Launch.Intent != g.Start.Supersedes.Intent {
			t.Fatalf("retires %+v, want one of the previous launch %s", calls, g.Start.Supersedes.Intent)
		}
		if !laneFree {
			t.Fatal("the retire ran inside the bind lane")
		}
		// An observation of this ordinary order, not the guard: no arm exists
		// yet for the role when the retire runs.
		if armed != 0 {
			t.Fatalf("%d arms at the retire, want none", armed)
		}
	})

	t.Run("NoRetireChangesTheResult", func(t *testing.T) {
		start := func(t *testing.T, answer func(context.Context, []leadlifecycle.RetireTarget) ([]leadlifecycle.RetireOutcome, error)) (DriveResult, *retireDVLife) {
			x, g := dvPrior(t)
			var l *retireDVLife
			if answer != nil {
				l = withRetire(x)
				l.answer = answer
			}
			x.holder(x.at(wire.StartWaiting))
			return x.run(g, pollInterval), l
		}
		want, _ := start(t, nil)
		if want.Result == "" || want.Launch.Intent == "" {
			t.Fatalf("the start without a retire: %+v", want)
		}
		cases := []struct {
			name   string
			answer func(context.Context, []leadlifecycle.RetireTarget) ([]leadlifecycle.RetireOutcome, error)
		}{
			{"an error", func(context.Context, []leadlifecycle.RetireTarget) ([]leadlifecycle.RetireOutcome, error) {
				return nil, fmt.Errorf("%w: the fake", leadunit.ErrUnavailable)
			}},
			{"a retire that blocks until its context ends", func(ctx context.Context, ts []leadlifecycle.RetireTarget) ([]leadlifecycle.RetireOutcome, error) {
				if _, ok := ctx.Deadline(); !ok {
					t.Error("the retire's context has no deadline")
				}
				<-ctx.Done()
				return []leadlifecycle.RetireOutcome{{Launch: ts[0].Launch, Code: "unavailable"}}, fmt.Errorf("%w: %w", leadunit.ErrUnavailable, ctx.Err())
			}},
		}
		for _, c := range cases {
			began := time.Now()
			got, l := start(t, c.answer)
			t.Logf("%s: the drive took %s", c.name, time.Since(began).Round(time.Millisecond))
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("%s: result %+v, want %+v as without it", c.name, got, want)
			}
			if n := len(l.calls()); n != 1 {
				t.Fatalf("%s: %d retires, want 1", c.name, n)
			}
		}
	})
}

func TestDriveRetireNeverTakesAnArm(t *testing.T) {
	oldCard := mrHex("0a1b2c3d")
	// rig is a role whose previous launch's line names oldCard, with a
	// lifecycle whose retire binds each target's handle through the drive's
	// launcher seam and asks its retire, as the controller does.
	rig := func(t *testing.T) (*dvRig, *retireDVLife, []byte) {
		x := newDVRig(t)
		l := withRetire(x)
		line, in := x.r.launch(dvProject, func(r *launchrec.Record) {
			r.Decision = &launchrec.Decision{CardID: "cc-old", CardSHA256: oldCard, DecidedAt: "2026-03-04T05:06:07Z", Kind: launchrec.DecisionKindSeatStart}
		})
		x.r.outcome(dvProject, in, leadregistry.OutcomeFailed, "")
		l.answer = func(ctx context.Context, ts []leadlifecycle.RetireTarget) ([]leadlifecycle.RetireOutcome, error) {
			var out []leadlifecycle.RetireOutcome
			for _, tg := range ts {
				o := leadlifecycle.RetireOutcome{Launch: tg.Launch, Code: "retire-failed"}
				h, err := x.funcs.Launch(tg.Line)
				if err == nil {
					o.Code = "retire-not-built"
					if rt, ok := h.(interface{ Retire(context.Context) error }); ok {
						o.Code = "unavailable"
						if rt.Retire(ctx) == nil {
							o.Retired, o.Code = true, ""
						}
					}
				}
				out = append(out, o)
			}
			return out, nil
		}
		return x, l, line
	}
	draws := func(x *dvRig) int {
		d, _, _ := x.secrets.counts()
		return d
	}

	t.Run("OtherRoleArmed", func(t *testing.T) {
		x, l, _ := rig(t)
		other := "other/lead"
		x.d.arm(other, armedStart{cardSHA256: oldCard, definition: []byte("definition")})
		if _, _, err := x.d.retireOlder(context.Background(), x.role, 8, "test"); err != nil {
			t.Fatal(err)
		}
		if n := len(l.calls()); n != 1 {
			t.Fatalf("%d retires, want 1", n)
		}
		if n := draws(x); n != 0 {
			t.Fatalf("the retire's handle drew %d secrets", n)
		}
		x.d.mu.Lock()
		_, kept := x.d.armed[other]
		x.d.mu.Unlock()
		if !kept {
			t.Fatal("the other start's arm was taken")
		}
	})

	t.Run("SameRoleOtherCard", func(t *testing.T) {
		x, l, line := rig(t)
		own := x.role.String()
		card := mrHex("99887766")
		x.d.arm(own, armedStart{cardSHA256: card, definition: []byte("definition")})
		if _, _, err := x.d.retireOlder(context.Background(), x.role, 8, "test"); err != nil {
			t.Fatal(err)
		}
		if n := len(l.calls()); n != 1 {
			t.Fatalf("%d retires, want 1", n)
		}
		if n := draws(x); n != 0 {
			t.Fatalf("the handle of the old line drew %d secrets", n)
		}
		x.d.mu.Lock()
		a, kept := x.d.armed[own]
		x.d.mu.Unlock()
		if !kept || a.cardSHA256 != card {
			t.Fatalf("the role's arm is %+v (%t) after the retire, want it as it was", a, kept)
		}
		if _, drawn := x.d.takeDrawn(own); drawn {
			t.Fatal("the retire's handle noted a draw")
		}
		// The control: the same seam draws for a line whose card is the
		// arm's, so the handles above went through the card's comparison.
		g := x.grant()
		approval, err := definition.Encode(g.Start.Definition.SHA256, g.ApprovedCard)
		if err != nil {
			t.Fatal(err)
		}
		x.d.arm(own, armedStart{cardSHA256: oldCard, definition: approval})
		if _, err := x.funcs.Launch(line); err != nil {
			t.Fatal(err)
		}
		if n := draws(x); n != 1 {
			t.Fatalf("%d draws for a line of the armed card, want 1", n)
		}
	})
}
