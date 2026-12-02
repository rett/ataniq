package leadlifecycle

import (
	"context"
	"strings"
	"testing"

	"ataniq/internal/assignment"
	"ataniq/internal/homeclient"
	"ataniq/internal/leadregistry"
	"ataniq/internal/leadrole"
	"ataniq/internal/unitid"
)

// stopLaunch runs StopLaunch with the fake clock driven.
func (m *mRig) stopLaunch(role leadrole.Role, launch assignment.LaunchID) (leadregistry.Entry, error) {
	m.t.Helper()
	var e leadregistry.Entry
	var err error
	m.drive(func() { e, err = m.ctl.StopLaunch(context.Background(), role, launch) })
	return e, err
}

// homeDown makes the home's Bind and StillValid and the live source fail every
// call.
func (m *mRig) homeDown() {
	down := homeErr(homeclient.ReasonUnreachable)
	m.home.mu.Lock()
	m.home.bindErr, m.home.valid = down, down
	m.home.mu.Unlock()
	m.src.mu.Lock()
	m.src.err = down
	m.src.mu.Unlock()
}

func TestManagedStop(t *testing.T) {
	lead := func(t *testing.T) (*mRig, leadrole.Role) {
		m := newMRig(t)
		role := dRole(t, "alpha", "")
		m.define(role)
		return m, role
	}

	t.Run("NoSnapshotNeeded", func(t *testing.T) {
		m, role := lead(t)
		l, _ := m.mustLaunch(role)
		m.homeDown()
		before := m.home.counts()
		e, err := m.stopLaunch(role, l.id)
		noErr(t, err)
		h := m.wantStage(l, unitid.Holder, leadregistry.StageGone)
		m.wantStage(l, unitid.Workload, leadregistry.StageBound)
		wantStopped(t, e, l.name(unitid.Holder), h.InvocationID)
		if got := m.home.counts(); got != before {
			t.Fatalf("the stop asked the home or the live source: %v, was %v", got, before)
		}
		if m.fake.Loaded(l.name(unitid.Holder)) {
			t.Fatal("the holder is still loaded")
		}
	})

	t.Run("FullLaunchIDMismatchRefused", func(t *testing.T) {
		cases := []struct {
			name   string
			launch func(t *testing.T, m *mRig, role leadrole.Role) assignment.LaunchID
		}{
			{"a zero launch", func(t *testing.T, m *mRig, role leadrole.Role) assignment.LaunchID {
				m.mustLaunch(role)
				return assignment.LaunchID{}
			}},
			{"another intent at the same epoch", func(t *testing.T, m *mRig, role leadrole.Role) assignment.LaunchID {
				l, _ := m.mustLaunch(role)
				return assignment.LaunchID{Epoch: l.id.Epoch, Intent: strings.Repeat("cd", 16)}
			}},
			{"another epoch with the same intent", func(t *testing.T, m *mRig, role leadrole.Role) assignment.LaunchID {
				l, _ := m.mustLaunch(role)
				return assignment.LaunchID{Epoch: l.id.Epoch + 1, Intent: l.id.Intent}
			}},
			{"an older launch of the role", func(t *testing.T, m *mRig, role leadrole.Role) assignment.LaunchID {
				old, _ := m.mustLaunch(role)
				if _, err := m.stopLaunch(role, old.id); err != nil {
					t.Fatal(err)
				}
				m.mustLaunch(role)
				return old.id
			}},
			{"a role never launched", func(t *testing.T, m *mRig, role leadrole.Role) assignment.LaunchID {
				return assignment.LaunchID{Epoch: 1, Intent: dIntent(role, 1)}
			}},
			{"a role not defined", func(t *testing.T, m *mRig, role leadrole.Role) assignment.LaunchID {
				return assignment.LaunchID{Epoch: 1, Intent: dIntent(dRole(t, "gamma", ""), 1)}
			}},
		}
		for _, c := range cases {
			t.Run(c.name, func(t *testing.T) {
				m, role := lead(t)
				launch := c.launch(t, m, role)
				target := role
				if c.name == "a role not defined" {
					target = dRole(t, "gamma", "")
				}
				rev, calls := m.revision(), m.fl.count()
				_, err := m.stopLaunch(target, launch)
				isErr(t, err, ErrLaunchMismatch)
				if m.revision() != rev {
					t.Fatalf("the registry changed: revision %d, was %d", m.revision(), rev)
				}
				m.wantNoLauncher(calls)
			})
		}
	})

	t.Run("StopsCoordinators", func(t *testing.T) {
		m, role := lead(t)
		coord := dRole(t, "alpha", "feat")
		m.define(coord)
		ll, _ := m.mustLaunch(role)
		cl, _ := m.mustLaunch(coord)
		e, err := m.stopLaunch(role, ll.id)
		noErr(t, err)
		sig := m.fl.callsOf("signal")
		if len(sig) == 0 || sig[0].name != cl.name(unitid.Holder) {
			t.Fatalf("signals %+v, want the coordinator's holder first", sig)
		}
		leadAt, coordLast := -1, -1
		for i, c := range sig {
			switch c.name {
			case ll.name(unitid.Holder):
				if leadAt < 0 {
					leadAt = i
				}
			case cl.name(unitid.Holder):
				coordLast = i
			}
		}
		if leadAt < 0 || coordLast > leadAt {
			t.Fatalf("signals %+v: the lead's holder was signalled before the coordinator's were done", sig)
		}
		wantStopped(t, e)
		wantStopped(t, m.get(coord))
		m.wantStage(ll, unitid.Holder, leadregistry.StageGone)
		m.wantStage(cl, unitid.Holder, leadregistry.StageGone)
	})

	t.Run("PendingLaunchStops", func(t *testing.T) {
		m, role := lead(t)
		m.setHow(sendLostReply)
		_, err := m.start(m.req(role))
		isErr(t, err, ErrLaunchUncertain)
		l := m.launchOf(m.home.last())
		m.wantStage(l, unitid.Holder, leadregistry.StageRequested)
		e, err := m.stopLaunch(role, l.id)
		noErr(t, err)
		m.wantStage(l, unitid.Holder, leadregistry.StageGone)
		m.wantOutcome(role, leadregistry.OutcomeAdopted, "")
		wantStopped(t, e, l.name(unitid.Holder))
		if len(m.fl.callsOf("consumed")) == 0 || len(m.fl.callsOf("fence")) == 0 {
			t.Fatal("the pending launch was not closed through the dispatch index")
		}
	})

	t.Run("ScratchRefused", func(t *testing.T) {
		r := newRig(t)
		role := r.define("alpha")
		rev := r.revision()
		_, err := r.ctl.StopLaunch(context.Background(), role, assignment.LaunchID{Epoch: 1, Intent: strings.Repeat("ab", 16)})
		isErr(t, err, ErrCrossMode)
		if r.revision() != rev || len(r.fake.Calls()) != 0 {
			t.Fatal("a refused stop read or wrote")
		}
	})
}
