package leadlifecycle

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"ataniq/internal/assignment/launchrec"
	"ataniq/internal/homeclient"
	"ataniq/internal/leadregistry"
	"ataniq/internal/leadrole"
	"ataniq/internal/unitid"
)

// wantNoLauncher fails the test when the launcher was called since calls.
func (m *mRig) wantNoLauncher(calls int) {
	m.t.Helper()
	if got := m.fl.count(); got != calls {
		m.t.Fatalf("the launcher was called %d times, want %d: %+v", got, calls, m.fl.calls)
	}
}

// wantUnsent checks a launch that ended before its holder was requested: its
// outcome and reason, both entries bound, and the role stopped with a proof.
func (m *mRig) wantUnsent(e leadregistry.Entry, l *dLaunch, outcome leadregistry.Outcome, reason leadregistry.OutcomeReason) {
	m.t.Helper()
	in := m.wantOutcome(l.role, outcome, reason)
	if in.Epoch != l.id.Epoch || in.ID != l.id.Intent {
		m.t.Fatalf("the role's launch is %d/%s, want the record's %d/%s", in.Epoch, in.ID, l.id.Epoch, l.id.Intent)
	}
	m.wantStage(l, unitid.Holder, leadregistry.StageBound)
	m.wantStage(l, unitid.Workload, leadregistry.StageBound)
	wantStopped(m.t, e, "requested no unit")
	wantStopped(m.t, m.get(l.role), "requested no unit")
}

// journalLines returns the lines of the registry's journal on disk that hold
// every one of the parts.
func (d *dRig) journalLines(parts ...string) []string {
	d.t.Helper()
	b, err := os.ReadFile(filepath.Join(d.dir, leadregistry.FileName))
	noErr(d.t, err)
	var out []string
	for _, line := range strings.Split(string(b), "\n") {
		ok := line != ""
		for _, p := range parts {
			ok = ok && strings.Contains(line, p)
		}
		if ok {
			out = append(out, line)
		}
	}
	return out
}

func TestManagedStart(t *testing.T) {
	ctx := context.Background()
	lead := func(t *testing.T) (*mRig, leadrole.Role) {
		m := newMRig(t)
		role := dRole(t, "alpha", "")
		m.define(role)
		return m, role
	}

	t.Run("BindingRecordedBeforeUnit", func(t *testing.T) {
		m, role := lead(t)
		hooked := 0
		m.beforeStart = func(name string) {
			hooked++
			v := m.home.last()
			e, err := m.reg.Get(role)
			if err != nil {
				t.Errorf("Get: %v", err)
				return
			}
			if in := e.Intent; in == nil || in.Outcome != leadregistry.OutcomePending || in.Epoch != v.LaunchID.Epoch || in.ID != v.LaunchID.Intent {
				t.Errorf("at the start the intent is %+v, want the record's launch %v pending", e.Intent, v.LaunchID)
			}
			all, err := m.reg.Dispatches(role)
			if err != nil {
				t.Errorf("Dispatches: %v", err)
				return
			}
			stages := map[unitid.Purpose]leadregistry.DispatchStage{}
			for _, d := range all {
				if d.Launch == v.LaunchID {
					stages[d.Purpose] = d.Stage
				}
			}
			if stages[unitid.Holder] != leadregistry.StageRequested || stages[unitid.Workload] != leadregistry.StageBound {
				t.Errorf("at the start the entries are %v, want the holder requested and the workload bound", stages)
			}
			if name != v.HolderUnit {
				t.Errorf("the start names %s, want the holder %s", name, v.HolderUnit)
			}
			if n := len(m.journalLines(`"kind":"launch-begin"`, v.LaunchIntent)); n != 1 {
				t.Errorf("the journal on disk holds %d launch-begin lines of the launch, want 1", n)
			}
			if n := len(m.journalLines(`"kind":"dispatch"`, `"stage":"requested"`, `"unit":"`+name+`"`)); n != 1 {
				t.Errorf("the journal on disk holds %d requested lines of the holder, want 1", n)
			}
		}
		e, err := m.start(m.req(role))
		noErr(t, err)
		if hooked != 1 {
			t.Fatalf("the start-holder ran %d times, want 1", hooked)
		}
		l := m.launchOf(m.home.last())
		if got := m.startCalls(); len(got) != 1 || got[l.name(unitid.Holder)] != 1 {
			t.Fatalf("start calls %v, want one of the holder", got)
		}
		m.wantStage(l, unitid.Holder, leadregistry.StageObserved)
		m.wantStage(l, unitid.Workload, leadregistry.StageBound)
		m.wantOutcome(role, leadregistry.OutcomeLaunched, "")
		if e.Shown.State != leadregistry.StateStarting {
			t.Fatalf("shown %s, want starting", e.Shown.State)
		}
	})

	t.Run("RecordRefusedNoUnit", func(t *testing.T) {
		for _, c := range []struct {
			name string
			err  error
		}{
			{"refused", &homeclient.Error{Reason: homeclient.ReasonRefused, Code: "issue-refused"}},
			{"predecessor-open", homeErr(homeclient.ReasonPredecessorOpen)},
			{"witness-stale", homeErr(homeclient.ReasonWitnessStale)},
			{"home-unreachable", homeErr(homeclient.ReasonUnreachable)},
		} {
			t.Run(c.name, func(t *testing.T) {
				m, role := lead(t)
				m.home.bindErr = c.err
				rev, calls := m.revision(), m.fl.count()
				_, err := m.start(m.req(role))
				isErr(t, err, c.err)
				if got := m.revision(); got != rev {
					t.Fatalf("the registry changed: revision %d, was %d", got, rev)
				}
				m.wantNoLauncher(calls)
			})
		}
		for _, c := range []struct {
			name string
			edit func(*launchrec.Record)
		}{
			{"a binding of another role", func(r *launchrec.Record) {
				r.Role = "beta/lead"
				r.Key.Project, r.Head.Key.Project = "beta", "beta"
			}},
			{"another log", func(r *launchrec.Record) { r.LogID = strings.Repeat("0badc0de", 4) }},
		} {
			t.Run(c.name, func(t *testing.T) {
				m, role := lead(t)
				m.home.edit = c.edit
				calls := m.fl.count()
				e, err := m.start(m.req(role))
				isErr(t, err, leadregistry.ErrBindingRefused)
				if e.Desired != leadregistry.DesiredStopped || m.get(role).Desired != leadregistry.DesiredStopped {
					t.Fatalf("the desired state was not put back: %s", m.get(role).Desired)
				}
				if m.get(role).Intent != nil {
					t.Fatal("the refused record was recorded")
				}
				m.wantNoLauncher(calls)
			})
		}
	})

	t.Run("ExpiredAtBindNoSecondWrite", func(t *testing.T) {
		m, role := lead(t)
		m.home.expireAtBind = true
		rev, calls := m.revision(), m.fl.count()
		e, err := m.start(m.req(role))
		isErr(t, err, homeclient.ErrExpiredUnsent)
		in := m.wantOutcome(role, leadregistry.OutcomeExpiredUnsent, "")
		if n := len(m.journalLines(`"kind":"launch-outcome"`)); n != 1 {
			t.Fatalf("%d outcome lines, want only the home client's", n)
		}
		if n := len(m.journalLines(`"kind":"launch-begin"`, in.ID)); n != 1 {
			t.Fatalf("%d launch-begin lines, want only the home client's", n)
		}
		// The home client's two lines and the state that shows it stopped.
		if got := m.revision(); got != rev+3 {
			t.Fatalf("revision %d, want %d", got, rev+3)
		}
		wantStopped(t, e, "requested no unit")
		m.wantNoLauncher(calls)
	})

	t.Run("Launched", func(t *testing.T) {
		m, role := lead(t)
		before := m.home.counts()
		e, err := m.start(m.req(role))
		noErr(t, err)
		l := m.launchOf(m.home.last())
		h := m.wantStage(l, unitid.Holder, leadregistry.StageObserved)
		m.wantStage(l, unitid.Workload, leadregistry.StageBound)
		in := m.wantOutcome(role, leadregistry.OutcomeLaunched, "")
		if in.Epoch != l.id.Epoch || in.ID != l.id.Intent || e.Unit.InvocationID == "" || e.Unit.InvocationID != h.InvocationID {
			t.Fatalf("launched %d/%s with evidence %+v, want the record's launch and the observed %s", in.Epoch, in.ID, e.Unit, h.InvocationID)
		}
		if e.Shown.State != leadregistry.StateStarting || e.Desired != leadregistry.DesiredRunning {
			t.Fatalf("shown %s desired %s, want starting and running", e.Shown.State, e.Desired)
		}
		if !m.fake.Loaded(l.name(unitid.Holder)) || m.fake.Loaded(l.name(unitid.Workload)) {
			t.Fatal("the holder is not loaded, or the workload is")
		}
		if got := m.home.counts(); got != [4]int{before[0] + 1, before[1] + 1, before[2], before[3] + 1} {
			t.Fatalf("home calls %v, were %v: want one Bind, one StillValid and one live read", got, before)
		}
		if got := m.startCalls(); len(got) != 1 {
			t.Fatalf("start calls %v", got)
		}
	})

	t.Run("BeforeBindFailsNoRecord", func(t *testing.T) {
		m, role := lead(t)
		cause := errors.New("the window closed before the bind")
		req := m.req(role)
		req.BeforeBind = func(context.Context) error { return cause }
		rev, before := m.revision(), m.home.counts()
		_, err := m.start(req)
		isErr(t, err, ErrRecheck)
		isErr(t, err, cause)
		if m.revision() != rev || m.home.counts() != before {
			t.Fatal("a failed recheck (a) wrote or asked the home")
		}
		m.wantNoLauncher(0)
	})

	t.Run("NoHomeRefused", func(t *testing.T) {
		d := newDRig(t)
		role := dRole(t, "alpha", "")
		d.define(role)
		rev := d.revision()
		_, err := d.ctl.StartBound(ctx, BoundStart{Role: role, RequestID: strings.Repeat("ab", 16)})
		isErr(t, err, ErrManagedNotBuilt)
		if d.revision() != rev || d.fl.count() != 0 || d.pre.calls != 0 {
			t.Fatal("a refused start read or wrote")
		}
	})

	t.Run("ScratchRefusesHome", func(t *testing.T) {
		r := newRig(t)
		_, err := New(Options{Registry: r.reg, Manager: r.fake, Preflight: &fakePreflight{}, Holder: &fakeHolder{}, Home: &fakeHome{}})
		isErr(t, err, ErrCrossMode)
		isErr(t, err, leadregistry.ErrCrossMode)
		role := r.define("alpha")
		rev := r.revision()
		_, err = r.ctl.StartBound(ctx, BoundStart{Role: role, RequestID: strings.Repeat("ab", 16)})
		isErr(t, err, ErrCrossMode)
		if r.revision() != rev || len(r.fake.Calls()) != 0 {
			t.Fatal("a refused start read or wrote")
		}
	})
}
