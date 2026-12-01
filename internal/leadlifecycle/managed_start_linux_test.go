package leadlifecycle

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"ataniq/internal/assignment"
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

	t.Run("ExpiredUnsentNoUnit", func(t *testing.T) {
		m, role := lead(t)
		m.home.valid = homeErr(homeclient.ReasonExpired)
		calls := m.fl.count()
		e, err := m.start(m.req(role))
		isErr(t, err, homeclient.ErrExpired)
		isErr(t, err, ErrStartFailed)
		first := m.launchOf(m.home.last())
		m.wantUnsent(e, first, leadregistry.OutcomeExpiredUnsent, "")
		if n := len(m.journalLines(`"kind":"launch-begin"`, first.id.Intent)); n != 1 {
			t.Fatalf("%d launch-begin lines of the launch, want 1", n)
		}
		m.wantNoLauncher(calls)

		m.home.valid = nil
		_, err = m.start(m.req(role))
		noErr(t, err)
		next := m.home.last()
		want := launchrec.Supersedes{RoleEpoch: first.id.Epoch, LaunchIntent: first.id.Intent, Outcome: string(leadregistry.OutcomeExpiredUnsent)}
		if next.Supersedes == nil || *next.Supersedes != want {
			t.Fatalf("the next record supersedes %+v, want %+v", next.Supersedes, want)
		}
		m.wantOutcome(role, leadregistry.OutcomeLaunched, "")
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

	t.Run("ReplacedSessionRebinds", func(t *testing.T) {
		m, role := lead(t)
		m.home.valid = homeErr(homeclient.ReasonSessionReplaced)
		calls := m.fl.count()
		e, err := m.start(m.req(role))
		isErr(t, err, homeclient.ErrSessionReplaced)
		isErr(t, err, ErrStartFailed)
		first := m.launchOf(m.home.last())
		m.wantUnsent(e, first, leadregistry.OutcomeAbandoned, "")
		m.wantNoLauncher(calls)

		// The new session: the next start binds under it with no owner step.
		sess := dSession(8, 9)
		m.home.valid, m.home.session = nil, sess
		m.src.session = sessionText(sess)
		_, err = m.start(m.req(role))
		noErr(t, err)
		next := m.home.last()
		want := launchrec.Supersedes{RoleEpoch: first.id.Epoch, LaunchIntent: first.id.Intent, Outcome: string(leadregistry.OutcomeAbandoned)}
		if next.Supersedes == nil || *next.Supersedes != want || next.Session != sess {
			t.Fatalf("the next record supersedes %+v under session %+v, want %+v under %+v", next.Supersedes, next.Session, want, sess)
		}
		m.wantOutcome(role, leadregistry.OutcomeLaunched, "")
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

	t.Run("BindRequestFromRegistry", func(t *testing.T) {
		m, role := lead(t)
		req := m.req(role)
		_, err := m.start(req)
		noErr(t, err)
		if len(m.home.binds) != 1 {
			t.Fatalf("%d binds", len(m.home.binds))
		}
		got := m.home.binds[0]
		e := m.get(role)
		a := e.Assignment
		if got.Key != a.Head.Key || got.Head != a.Head || got.PublicDigest != a.PublicDigest || got.Role != role.String() ||
			got.Parent != nil || got.ProfileDigest != e.Requested.Digest() || got.RequestID != req.RequestID ||
			!bytes.Equal(got.Decision, req.Decision) {
			t.Fatalf("bind request %+v, want the define's key, head and digest, the role, no parent, the profile digest and the caller's ID and decision", got)
		}
	})

	t.Run("CoordinatorUnderLead", func(t *testing.T) {
		m, role := lead(t)
		coord := dRole(t, "alpha", "feat")
		m.define(coord)
		ll, _ := m.mustLaunch(role)
		e, err := m.start(m.req(coord))
		noErr(t, err)
		got := m.home.binds[len(m.home.binds)-1]
		if got.Parent == nil || *got.Parent != ll.id || got.Role != coord.String() || got.Decision != nil {
			t.Fatalf("the coordinator's bind names parent %v role %s decision %s, want %v", got.Parent, got.Role, got.Decision, ll.id)
		}
		if e.Intent == nil || e.Intent.Outcome != leadregistry.OutcomeLaunched || e.Intent.ParentEpoch != ll.id.Epoch {
			t.Fatalf("the coordinator's intent %+v", e.Intent)
		}

		t.Run("lead not live", func(t *testing.T) {
			for _, c := range []struct {
				name  string
				setup func(m *mRig, lead leadrole.Role)
			}{
				{"never launched", func(*mRig, leadrole.Role) {}},
				{"launch pending", func(m *mRig, lead leadrole.Role) { m.bind(lead) }},
				{"reply lost", func(m *mRig, lead leadrole.Role) {
					m.setHow(sendLostReply)
					_, err := m.start(m.req(lead))
					isErr(t, err, ErrLaunchUncertain)
					m.setHow("")
				}},
			} {
				t.Run(c.name, func(t *testing.T) {
					m, role := lead(t)
					coord := dRole(t, "alpha", "feat")
					m.define(coord)
					c.setup(m, role)
					rev, binds := m.revision(), m.home.counts()[0]
					_, err := m.start(m.req(coord))
					isErr(t, err, ErrParentNotLive)
					if m.revision() != rev || m.home.counts()[0] != binds {
						t.Fatal("a refused coordinator start wrote or asked the home")
					}
				})
			}
		})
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

	t.Run("PreChecksBeforeBind", func(t *testing.T) {
		cases := []struct {
			name  string
			setup func(t *testing.T, m *mRig, role leadrole.Role) BoundStart
			want  error
		}{
			{"not defined", func(t *testing.T, m *mRig, _ leadrole.Role) BoundStart {
				return m.req(dRole(t, "gamma", ""))
			}, leadregistry.ErrNoRole},
			{"not run by ataniq", func(t *testing.T, m *mRig, role leadrole.Role) BoundStart {
				_, err := m.reg.DefineBound(role, leadregistry.ManagerTmux, profile(), *m.get(role).Assignment)
				noErr(t, err)
				return m.req(role)
			}, ErrNotManaged},
			{"launch pending", func(t *testing.T, m *mRig, role leadrole.Role) BoundStart {
				m.bind(role)
				return m.req(role)
			}, leadregistry.ErrLaunchPending},
			{"shown starting", func(t *testing.T, m *mRig, role leadrole.Role) BoundStart {
				m.mustLaunch(role)
				return m.req(role)
			}, leadregistry.ErrLaunchState},
			{"open dispatch entry", func(t *testing.T, m *mRig, role leadrole.Role) BoundStart {
				l := m.bind(role)
				m.request(l, unitid.Holder)
				_, err := m.reg.RecordOutcomeWith(role, l.id.Intent, l.id.Epoch, leadregistry.OutcomeAbandoned, leadregistry.UnitEvidence{}, leadregistry.OutcomeOptions{})
				noErr(t, err)
				_, err = m.ctl.setProven(m.get(role), leadregistry.StateStopped, "test", "made up", "made up by the test")
				noErr(t, err)
				return m.req(role)
			}, ErrPredecessorOpen},
			{"coordinator under a lead launch that is pending", func(t *testing.T, m *mRig, role leadrole.Role) BoundStart {
				coord := dRole(t, "alpha", "feat")
				m.define(coord)
				m.bind(role)
				return m.req(coord)
			}, ErrParentNotLive},
			{"lead with a coordinator holding an open entry", func(t *testing.T, m *mRig, role leadrole.Role) BoundStart {
				coord := dRole(t, "alpha", "feat")
				m.define(coord)
				l := m.bind(role)
				_, err := m.reg.RecordOutcomeWith(role, l.id.Intent, l.id.Epoch, leadregistry.OutcomeLaunched, leadregistry.UnitEvidence{}, leadregistry.OutcomeOptions{})
				noErr(t, err)
				cl := m.bind(coord)
				m.request(cl, unitid.Holder)
				_, err = m.reg.RecordOutcomeWith(coord, cl.id.Intent, cl.id.Epoch, leadregistry.OutcomeAbandoned, leadregistry.UnitEvidence{}, leadregistry.OutcomeOptions{})
				noErr(t, err)
				_, err = m.ctl.setProven(m.get(coord), leadregistry.StateStopped, "test", "made up", "made up by the test")
				noErr(t, err)
				_, err = m.ctl.setProven(m.get(role), leadregistry.StateStopped, "test", "made up", "made up by the test")
				noErr(t, err)
				return m.req(role)
			}, ErrCoordinatorNotStopped},
			{"holder not managed", func(t *testing.T, m *mRig, role leadrole.Role) BoundStart {
				r := m.req(role)
				r.Holder.Kind = "legacy"
				return r
			}, ErrHolderMismatch},
			{"preflight", func(t *testing.T, m *mRig, role leadrole.Role) BoundStart {
				m.pre.err = errors.New("no login")
				return m.req(role)
			}, ErrPreflight},
		}
		for _, c := range cases {
			t.Run(c.name, func(t *testing.T) {
				m, role := lead(t)
				req := c.setup(t, m, role)
				rev, binds, calls := m.revision(), m.home.counts()[0], m.fl.count()
				_, err := m.start(req)
				isErr(t, err, c.want)
				if m.revision() != rev {
					t.Fatalf("the registry changed: revision %d, was %d", m.revision(), rev)
				}
				if m.home.counts()[0] != binds {
					t.Fatal("the home was asked to bind")
				}
				m.wantNoLauncher(calls)
			})
		}
		t.Run("request", func(t *testing.T) {
			m, role := lead(t)
			rev, pre := m.revision(), m.pre.calls
			for _, req := range []BoundStart{
				{Role: role, RequestID: "0123"},
				{Role: role, RequestID: strings.Repeat("A", 32)},
				{RequestID: strings.Repeat("a", 32)},
			} {
				if _, err := m.start(req); err == nil {
					t.Fatalf("the start %+v was not refused", req)
				}
			}
			if m.revision() != rev || m.home.counts()[0] != 0 || m.pre.calls != pre {
				t.Fatal("a refused request read or wrote")
			}
		})
	})

	t.Run("HolderMismatchRefused", func(t *testing.T) {
		before := []struct {
			name string
			edit func(*assignment.Binding)
		}{
			{"legacy kind", func(b *assignment.Binding) { b.Kind = "legacy" }},
			{"another store", func(b *assignment.Binding) { b.Store = "home" }},
			{"another binding ID", func(b *assignment.Binding) { b.ID = "bind-other" }},
			{"launch members", func(b *assignment.Binding) { b.RoleEpoch, b.LaunchIntent = 1, strings.Repeat("ab", 16) }},
			{"no conversation", func(b *assignment.Binding) { b.Conversation = "" }},
			{"no authority", func(b *assignment.Binding) { b.Authority = "" }},
			{"no incarnation", func(b *assignment.Binding) { b.Incarnation = "" }},
		}
		for _, c := range before {
			t.Run("before the bind/"+c.name, func(t *testing.T) {
				m, role := lead(t)
				req := m.req(role)
				c.edit(&req.Holder)
				rev := m.revision()
				_, err := m.start(req)
				isErr(t, err, ErrHolderMismatch)
				if m.revision() != rev || m.home.counts()[0] != 0 {
					t.Fatal("a holder refused before the bind wrote or asked the home")
				}
				m.wantNoLauncher(0)
			})
		}
		for _, c := range []struct {
			name string
			edit func(*assignment.Binding)
		}{
			{"another authority", func(b *assignment.Binding) { b.Authority = strings.Repeat("0f", 32) }},
			{"another incarnation", func(b *assignment.Binding) { b.Incarnation = strings.Repeat("1e", 16) }},
		} {
			t.Run("after the bind/"+c.name, func(t *testing.T) {
				m, role := lead(t)
				req := m.req(role)
				c.edit(&req.Holder)
				e, err := m.start(req)
				isErr(t, err, ErrHolderMismatch)
				isErr(t, err, ErrStartFailed)
				m.wantUnsent(e, m.launchOf(m.home.last()), leadregistry.OutcomeAbandoned, "")
				m.wantNoLauncher(0)
			})
		}
	})

	t.Run("AdmissionRefusedNothingRequested", func(t *testing.T) {
		for _, c := range []struct {
			name string
			set  func(m *mRig)
		}{
			{"the live source refuses", func(m *mRig) { m.src.err = homeErr(homeclient.ReasonSnapshotBehind) }},
			{"a moved head", func(m *mRig) {
				m.src.head = func(h assignment.Head) assignment.Head { h.Revision++; return h }
			}},
			{"another session", func(m *mRig) { m.src.session = sessionText(dSession(9, 9)) }},
			{"another holder", func(m *mRig) { m.src.holder.Conversation = "conv-other" }},
		} {
			t.Run(c.name, func(t *testing.T) {
				m, role := lead(t)
				c.set(m)
				e, err := m.start(m.req(role))
				isErr(t, err, ErrAdmission)
				isErr(t, err, ErrStartFailed)
				l := m.launchOf(m.home.last())
				m.wantUnsent(e, l, leadregistry.OutcomeAbandoned, "")
				if !strings.Contains(e.Shown.Reason.Detail, "admission refused") {
					t.Fatalf("the reason %q does not carry the denial", e.Shown.Reason.Detail)
				}
				m.wantNoLauncher(0)
			})
		}
	})

	t.Run("AdmitSeesRecordedLaunch", func(t *testing.T) {
		m, role := lead(t)
		_, err := m.start(m.req(role))
		noErr(t, err)
		first := m.home.last()
		if len(m.src.seen) != 1 || m.src.seen[0] != first.LaunchID {
			t.Fatalf("the live source saw %v, want the record's launch %v: the launch-begin came first", m.src.seen, first.LaunchID)
		}
		if _, err := m.stop(role); err != nil {
			t.Fatal(err)
		}
		// A source that answers with the previous launch is refused by Admit:
		// the request carries the record's launch.
		m.src.launch = func(assignment.LaunchID) assignment.LaunchID { return first.LaunchID }
		e, err := m.start(m.req(role))
		isErr(t, err, ErrAdmission)
		m.wantUnsent(e, m.launchOf(m.home.last()), leadregistry.OutcomeAbandoned, "")
		if n := m.startCalls()[first.HolderUnit]; n != 1 || len(m.startCalls()) != 1 {
			t.Fatalf("start calls %v, want only the first launch's", m.startCalls())
		}
	})

	t.Run("ReplyLostStaysPending", func(t *testing.T) {
		m, role := lead(t)
		m.setHow(sendLostReply)
		e, err := m.start(m.req(role))
		isErr(t, err, ErrLaunchUncertain)
		l := m.launchOf(m.home.last())
		m.wantStage(l, unitid.Holder, leadregistry.StageRequested)
		m.wantStage(l, unitid.Workload, leadregistry.StageBound)
		m.wantOutcome(role, leadregistry.OutcomePending, "")
		wantUnknown(t, e, "launch-reply-lost")
		if got := m.startCalls(); len(got) != 1 || got[l.name(unitid.Holder)] != 1 {
			t.Fatalf("start calls %v", got)
		}
		calls := m.fl.calls
		if last := calls[len(calls)-1]; last.op != "start" {
			t.Fatalf("the launcher was called after the lost reply: %+v", last)
		}
	})

	t.Run("ObserveFailsStaysPending", func(t *testing.T) {
		for _, c := range []struct {
			name string
			set  func(m *mRig)
		}{
			{"refused", func(m *mRig) { m.fl.setFailure("observe", errors.New("launcher refused: busy")) }},
			{"unavailable to the bound", func(m *mRig) { m.fl.setUnavailable("observe", -1) }},
		} {
			t.Run(c.name, func(t *testing.T) {
				m, role := lead(t)
				c.set(m)
				e, err := m.start(m.req(role))
				isErr(t, err, ErrLaunchUncertain)
				l := m.launchOf(m.home.last())
				m.wantStage(l, unitid.Holder, leadregistry.StageRequested)
				m.wantOutcome(role, leadregistry.OutcomePending, "")
				wantUnknown(t, e, "launch-observe-failed")
				if got := m.startCalls(); len(got) != 1 || got[l.name(unitid.Holder)] != 1 {
					t.Fatalf("start calls %v", got)
				}
			})
		}
	})

	t.Run("LauncherRefusedClosed", func(t *testing.T) {
		t.Run("refused before consumption", func(t *testing.T) {
			m, role := lead(t)
			m.fl.setFailure("start", errors.New("launcher refused: predecessor-open"))
			e, err := m.start(m.req(role))
			isErr(t, err, ErrStartFailed)
			l := m.launchOf(m.home.last())
			m.wantStage(l, unitid.Holder, leadregistry.StageRefused)
			m.wantStage(l, unitid.Workload, leadregistry.StageBound)
			m.wantOutcome(role, leadregistry.OutcomeFailed, "")
			wantStopped(t, e, "started no unit")
		})
		t.Run("consumed and never sent", func(t *testing.T) {
			m, role := lead(t)
			m.setHow(sendNotSent)
			e, err := m.start(m.req(role))
			isErr(t, err, ErrStartFailed)
			l := m.launchOf(m.home.last())
			m.wantStage(l, unitid.Holder, leadregistry.StageNeverSent)
			m.wantOutcome(role, leadregistry.OutcomeFailed, "")
			wantStopped(t, e, "started no unit")
		})
		t.Run("a contradictory record leaves the launch uncertain", func(t *testing.T) {
			// A name closed never-sent was not sent: the launcher's own
			// ledger refuses the record, so the reply proves nothing.
			for _, c := range []struct {
				name           string
				consumed, sent bool
				closed         string
			}{
				{"sent and closed never-sent", true, true, "never-sent"},
				{"sent and not closed", true, true, ""},
			} {
				t.Run(c.name, func(t *testing.T) {
					m, role := lead(t)
					m.fl.setFailure("start", errors.New("launcher refused"))
					m.fl.consumedAs = func(string) (bool, bool, string) { return c.consumed, c.sent, c.closed }
					e, err := m.start(m.req(role))
					isErr(t, err, ErrLaunchUncertain)
					l := m.launchOf(m.home.last())
					m.wantStage(l, unitid.Holder, leadregistry.StageRequested)
					m.wantOutcome(role, leadregistry.OutcomePending, "")
					wantUnknown(t, e, "launch-unproven")
				})
			}
		})
		t.Run("consumed and sent with an error", func(t *testing.T) {
			m, role := lead(t)
			m.setHow(sendSentFails)
			e, err := m.start(m.req(role))
			isErr(t, err, ErrLaunchUncertain)
			l := m.launchOf(m.home.last())
			m.wantStage(l, unitid.Holder, leadregistry.StageRequested)
			m.wantOutcome(role, leadregistry.OutcomePending, "")
			wantUnknown(t, e, "launch-unproven")
		})
	})

	t.Run("RestartZeroSecondStarts", func(t *testing.T) {
		type crash struct{}
		for _, c := range []struct {
			name string
			set  func(m *mRig)
		}{
			{"lost reply", func(m *mRig) { m.setHow(sendLostReply) }},
			{"dropped start", func(m *mRig) { m.setHow(sendDropped) }},
			{"crash between requested and the send", func(m *mRig) {
				m.beforeStart = func(string) { panic(crash{}) }
			}},
		} {
			t.Run(c.name, func(t *testing.T) {
				m, role := lead(t)
				c.set(m)
				m.drive(func() {
					defer func() {
						if r := recover(); r != nil {
							if _, ok := r.(crash); !ok {
								panic(r)
							}
						}
					}()
					m.ctl.StartBound(ctx, m.req(role)) //nolint:errcheck // the first start's error is not the point
				})
				m.beforeStart = nil
				m.setHow("")
				m.restart()
				l := m.launchOf(m.home.last())
				m.wantStage(l, unitid.Holder, leadregistry.StageRequested)
				binds := m.home.counts()[0]
				for i := 0; i < 2; i++ {
					_, err := m.start(m.req(role))
					isErr(t, err, leadregistry.ErrLaunchPending)
				}
				if m.home.counts()[0] != binds {
					t.Fatal("a start after the restart asked the home")
				}
				for name, n := range m.startCalls() {
					if n > 1 || name != l.name(unitid.Holder) {
						t.Fatalf("start calls %v, want at most one of the holder", m.startCalls())
					}
				}
			})
		}
	})

	t.Run("CancelledAfterBindStillRecorded", func(t *testing.T) {
		for _, c := range []struct {
			name   string
			result func(ctx context.Context) error
			want   error
		}{
			{"the recheck passes", func(context.Context) error { return nil }, ErrAdmission},
			{"the recheck returns the context's error", func(ctx context.Context) error { return ctx.Err() }, ErrRecheck},
		} {
			t.Run(c.name, func(t *testing.T) {
				m, role := lead(t)
				cctx, cancel := context.WithCancel(ctx)
				defer cancel()
				req := m.req(role)
				req.AfterBind = func(ctx context.Context) error {
					cancel()
					return c.result(ctx)
				}
				e, err := m.startCtx(cctx, req)
				isErr(t, err, c.want)
				m.wantUnsent(e, m.launchOf(m.home.last()), leadregistry.OutcomeAbandoned, "")
				m.wantNoLauncher(0)
			})
		}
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
