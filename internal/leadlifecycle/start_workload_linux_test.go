package leadlifecycle

import (
	"context"
	"errors"
	"testing"

	"ataniq/internal/assignment"
	"ataniq/internal/leadregistry"
	"ataniq/internal/leadrole"
	"ataniq/internal/leadunit"
	"ataniq/internal/unitid"
)

// wRefusal is the test launcher's refusal of a call: a code of the launcher's
// list, as the composer's handle reports it.
type wRefusal struct{ code string }

func (e *wRefusal) Error() string        { return "launcher refused: " + e.code }
func (e *wRefusal) LauncherCode() string { return e.code }

// wLauncher is the test launcher of the managed rig with the two calls the
// bound start never makes: the workload's start and the launch's retire. Its
// handles have a Retire unless noRetire is set.
type wLauncher struct {
	*fakeLauncher
	m *mRig
	// workload answers the workload's start in place of the launcher's
	// default (mark sent, place the go-file, start the unit).
	workload func(name string) (leadunit.State, error)
	// beforeWorkload runs at the workload's start, after it was logged.
	beforeWorkload func(name string)
	// retire answers each retire; nil answers ok.
	retire   func(n int) error
	noRetire bool
}

// withWorkload rebuilds the rig's controller over a wLauncher.
func withWorkload(m *mRig) *wLauncher {
	m.t.Helper()
	w := &wLauncher{fakeLauncher: m.fl, m: m}
	ctl, err := New(Options{Registry: m.reg, Launcher: w, Clock: m.clock, Preflight: m.pre, Holder: m.hold, Home: m.home})
	noErr(m.t, err)
	m.ctl = ctl
	return w
}

func (w *wLauncher) Launch(binding []byte) (LaunchUnits, error) {
	h, err := w.fakeLauncher.Launch(binding)
	if err != nil {
		return nil, err
	}
	base := &wHandle{fakeHandle: h.(*fakeHandle), w: w}
	if w.noRetire {
		return base, nil
	}
	return &wRetireHandle{base}, nil
}

type wHandle struct {
	*fakeHandle
	w *wLauncher
}

type wRetireHandle struct{ *wHandle }

func (h *wRetireHandle) Retire(context.Context) error {
	if err := h.f.log(lcall{op: "retire", name: h.holder}); err != nil {
		return err
	}
	if h.w.retire == nil {
		return nil
	}
	return h.w.retire(len(h.f.callsOf("retire")))
}

func (h *wHandle) Start(ctx context.Context, spec leadunit.Spec) (leadunit.State, error) {
	if spec.Unit != h.workload {
		return h.fakeHandle.Start(ctx, spec)
	}
	if err := h.enter(lcall{op: "start", name: spec.Unit}); err != nil {
		return leadunit.State{}, err
	}
	if h.w.beforeWorkload != nil {
		h.w.beforeWorkload(spec.Unit)
	}
	if h.w.workload != nil {
		return h.w.workload(spec.Unit)
	}
	return h.w.sendWorkload(ctx, spec.Unit)
}

// sendWorkload is the launcher's start-workload: the name consumed at the
// holder's start is sent, its go-file placed and the unit started.
func (w *wLauncher) sendWorkload(ctx context.Context, name string) (leadunit.State, error) {
	n := w.name(name)
	if n == nil {
		return leadunit.State{}, &wRefusal{code: "not-consumed"}
	}
	w.markSent(name)
	if err := w.m.fake.PlaceGoFile(n.spec.GoFile); err != nil {
		return leadunit.State{}, err
	}
	return w.m.fake.Start(ctx, n.spec)
}

// workloadStart runs StartWorkload with the fake clock driven.
func (m *mRig) workloadStart(role leadrole.Role, launch assignment.LaunchID) (leadregistry.Entry, error) {
	m.t.Helper()
	var e leadregistry.Entry
	var err error
	m.drive(func() { e, err = m.ctl.StartWorkload(context.Background(), role, launch) })
	return e, err
}

func TestStartWorkload(t *testing.T) {
	launched := func(t *testing.T) (*mRig, *wLauncher, *dLaunch) {
		m := newMRig(t)
		role := dRole(t, "alpha", "")
		m.define(role)
		w := withWorkload(m)
		l, _ := m.mustLaunch(role)
		return m, w, l
	}

	t.Run("RequestedBeforeSend", func(t *testing.T) {
		m, w, l := launched(t)
		name := l.name(unitid.Workload)
		seen := 0
		w.beforeWorkload = func(n string) {
			seen++
			if got := m.entry(l, unitid.Workload).Stage; got != leadregistry.StageRequested {
				t.Errorf("at the start the workload is %s, want requested", got)
			}
			if k := len(m.journalLines(`"kind":"dispatch"`, `"stage":"requested"`, `"unit":"`+name+`"`)); k != 1 {
				t.Errorf("the journal on disk holds %d requested lines of the workload, want 1", k)
			}
		}
		e, err := m.workloadStart(l.role, l.id)
		noErr(t, err)
		if seen != 1 {
			t.Fatalf("the workload's start ran %d times, want 1", seen)
		}
		ent := m.wantStage(l, unitid.Workload, leadregistry.StageObserved)
		if ent.InvocationID == "" || (ent.ControlGroupPath == "" && ent.ControlGroupID == "") {
			t.Fatalf("the observed workload has no identity: %+v", ent)
		}
		m.wantStage(l, unitid.Holder, leadregistry.StageObserved)
		if in := e.Intent; in == nil || in.Outcome != leadregistry.OutcomeLaunched {
			t.Fatalf("the outcome changed: %+v", in)
		}
	})

	t.Run("SentOnce", func(t *testing.T) {
		m, _, l := launched(t)
		_, err := m.workloadStart(l.role, l.id)
		noErr(t, err)
		rev, calls := m.revision(), m.fl.count()
		_, err = m.workloadStart(l.role, l.id)
		isErr(t, err, ErrWorkloadNotBound)
		if m.revision() != rev {
			t.Fatal("a second call wrote to the registry")
		}
		m.wantNoLauncher(calls)
		if got := m.startCalls()[l.name(unitid.Workload)]; got != 1 {
			t.Fatalf("%d starts of the workload, want 1", got)
		}
	})

	t.Run("RefusedClosesTheEntry", func(t *testing.T) {
		for _, c := range []struct {
			name     string
			consumed bool
			want     leadregistry.DispatchStage
		}{
			{"never-consumed", false, leadregistry.StageRefused},
			{"consumed-never-sent", true, leadregistry.StageNeverSent},
		} {
			t.Run(c.name, func(t *testing.T) {
				m, w, l := launched(t)
				refusal := &wRefusal{code: "pty-lost"}
				w.workload = func(string) (leadunit.State, error) { return leadunit.State{}, refusal }
				if !c.consumed {
					m.fl.consumedAs = func(string) (bool, bool, string) { return false, false, "" }
				}
				e, err := m.workloadStart(l.role, l.id)
				isErr(t, err, ErrStartFailed)
				var got *wRefusal
				if !errors.As(err, &got) || got.code != "pty-lost" {
					t.Fatalf("the launcher's error is not reachable: %v", err)
				}
				m.wantStage(l, unitid.Workload, c.want)
				if in := e.Intent; in == nil || in.Outcome != leadregistry.OutcomeLaunched {
					t.Fatalf("an outcome was written: %+v", in)
				}
				if m.fake.Loaded(l.name(unitid.Workload)) {
					t.Fatal("the workload is loaded")
				}
			})
		}
	})

	t.Run("LostReplyIsUnknown", func(t *testing.T) {
		m, w, l := launched(t)
		w.workload = func(string) (leadunit.State, error) {
			return leadunit.State{}, leadunit.ErrReplyLost
		}
		e, err := m.workloadStart(l.role, l.id)
		isErr(t, err, ErrLaunchUncertain)
		m.wantStage(l, unitid.Workload, leadregistry.StageRequested)
		if e.Shown.State != leadregistry.StateUnknown {
			t.Fatalf("shown %s, want unknown", e.Shown.State)
		}
		if got := m.startCalls()[l.name(unitid.Workload)]; got != 1 {
			t.Fatalf("%d starts of the workload, want 1", got)
		}
		if c := m.fl.callsNaming(l.name(unitid.Workload)); len(c) != 1 {
			t.Fatalf("the launcher was asked again about the workload: %+v", c)
		}
	})

	t.Run("WrongLaunchRefused", func(t *testing.T) {
		m, _, l := launched(t)
		rev, calls := m.revision(), m.fl.count()
		for _, id := range []assignment.LaunchID{
			{Epoch: l.id.Epoch, Intent: dIntent(l.role, 99)},
			{Epoch: l.id.Epoch + 1, Intent: l.id.Intent},
			{},
		} {
			_, err := m.workloadStart(l.role, id)
			isErr(t, err, ErrLaunchMismatch)
		}
		if m.revision() != rev {
			t.Fatal("a refused call wrote to the registry")
		}
		m.wantNoLauncher(calls)
		m.wantStage(l, unitid.Workload, leadregistry.StageBound)
	})

	t.Run("HolderNotObservedRefused", func(t *testing.T) {
		m := newMRig(t)
		role := dRole(t, "alpha", "")
		m.define(role)
		withWorkload(m)
		l := m.bind(role)
		rev, calls := m.revision(), m.fl.count()
		_, err := m.workloadStart(role, l.id)
		isErr(t, err, ErrNotLaunched)
		if m.revision() != rev {
			t.Fatal("a refused call wrote to the registry")
		}
		m.wantNoLauncher(calls)
	})
}
