package leadlifecycle

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"ataniq/internal/assignment"
	"ataniq/internal/leadregistry"
	"ataniq/internal/leadrole"
	"ataniq/internal/unitid"
)

// closeLaunch runs CloseLaunch with the fake clock driven.
func (m *mRig) closeLaunch(role leadrole.Role, launch assignment.LaunchID, rule RetireRule) (CloseResult, error) {
	m.t.Helper()
	var r CloseResult
	var err error
	m.drive(func() { r, err = m.ctl.CloseLaunch(context.Background(), role, launch, CloseOptions{Retire: rule}) })
	return r, err
}

func TestCloseLaunch(t *testing.T) {
	// launched is a launch whose holder runs and whose workload is bound;
	// running is one whose workload was started too.
	launched := func(t *testing.T) (*mRig, *wLauncher, *dLaunch) {
		m := newMRig(t)
		role := dRole(t, "alpha", "")
		m.define(role)
		w := withWorkload(m)
		l, _ := m.mustLaunch(role)
		return m, w, l
	}
	running := func(t *testing.T) (*mRig, *wLauncher, *dLaunch) {
		m, w, l := launched(t)
		_, err := m.workloadStart(l.role, l.id)
		noErr(t, err)
		return m, w, l
	}
	retires := func(m *mRig) int { return len(m.fl.callsOf("retire")) }

	t.Run("UnsentWorkloadNameIsFenced", func(t *testing.T) {
		m, _, l := launched(t)
		wl := l.name(unitid.Workload)
		r, err := m.closeLaunch(l.role, l.id, RetireWhenClosed)
		noErr(t, err)
		if c := m.fl.callsOf("fence"); len(c) != 1 || c[0].name != wl {
			t.Fatalf("fences %+v, want one of the workload", c)
		}
		if n := m.fl.name(wl); n == nil || n.closed != "fenced" || n.sent {
			t.Fatalf("the launcher holds the workload as %+v, want consumed, never sent and fenced", n)
		}
		if r.Workload != (NameState{Consumed: true, Closed: "fenced"}) || r.Holder.Closed == "" {
			t.Fatalf("result %+v", r)
		}
		if !r.Stopped || r.StillOpen || r.Uncertain || !r.Retired || !r.Closed() {
			t.Fatalf("result %+v, want stopped, closed and retired", r)
		}
		m.wantStage(l, unitid.Holder, leadregistry.StageGone)
		wantStopped(t, m.get(l.role))
		if m.fake.Loaded(l.name(unitid.Holder)) {
			t.Fatal("the holder is still loaded")
		}
	})

	t.Run("UnobservedHolderClosedPermitsFreshStart", func(t *testing.T) {
		m := newMRig(t)
		role := dRole(t, "alpha", "")
		m.define(role)
		withWorkload(m)
		m.setHow("holder-preflight-refused")
		e, err := m.start(m.req(role))
		isErr(t, err, ErrLaunchUncertain)
		isErr(t, err, ErrHolderPreflight)
		wantUnknown(t, e, "holder-preflight-refused")
		first := m.launchOf(m.home.last())
		res, err := m.closeLaunch(role, first.id, RetireWhenClosed)
		noErr(t, err)
		if !res.Stopped || !res.Closed() || res.Uncertain || res.Workload.Sent {
			t.Fatalf("close %+v", res)
		}
		wantStopped(t, m.get(role))
		m.setHow("")
		req := m.req(role)
		nextCard := *first.rec.Decision
		nextCard.CardID, nextCard.CardSHA256 = "cc-0002", hex64("abcdef01")
		req.Decision, err = json.Marshal(nextCard)
		noErr(t, err)
		second, err := m.start(req)
		noErr(t, err)
		if second.Intent == nil || second.Intent.Outcome != leadregistry.OutcomeLaunched || second.Intent.Epoch <= first.id.Epoch {
			t.Fatalf("start with a new card: %+v", second.Intent)
		}
	})

	t.Run("BoundEntryStaysBound", func(t *testing.T) {
		m, _, l := launched(t)
		_, err := m.closeLaunch(l.role, l.id, RetireWhenClosed)
		noErr(t, err)
		m.wantStage(l, unitid.Workload, leadregistry.StageBound)
		if c := m.fl.callsOf("start"); len(c) != 1 || c[0].name != l.name(unitid.Holder) {
			t.Fatalf("starts %+v, want only the holder's of the bound start", c)
		}
	})

	t.Run("SentNameStillOpenIsNotRetired", func(t *testing.T) {
		m, _, l := running(t)
		wl := l.name(unitid.Workload)
		m.fl.refuseUnbound("inspect", wl)
		r, err := m.closeLaunch(l.role, l.id, RetireWhenClosed)
		noErr(t, err)
		if !r.StillOpen || !r.Uncertain || r.Stopped || r.Retired || r.Closed() {
			t.Fatalf("result %+v, want still open and uncertain, not retired", r)
		}
		if retires(m) != 0 {
			t.Fatal("a launch with an open name was retired")
		}
		if c := m.fl.callsOf("fence"); len(c) != 0 {
			t.Fatalf("a sent name was fenced: %+v", c)
		}
		m.wantStage(l, unitid.Workload, leadregistry.StageObserved)
	})

	t.Run("BothNamesClosedThenRetire", func(t *testing.T) {
		m, _, l := running(t)
		r, err := m.closeLaunch(l.role, l.id, RetireWhenClosed)
		noErr(t, err)
		m.wantStage(l, unitid.Workload, leadregistry.StageGone)
		m.wantStage(l, unitid.Holder, leadregistry.StageGone)
		if !r.Stopped || !r.Retired || retires(m) != 1 || !r.Workload.Sent {
			t.Fatalf("result %+v, %d retires, want both stopped and one retire", r, retires(m))
		}
		// The retire came after the last answer that closed a name.
		calls := m.fl.calls
		if last := calls[len(calls)-1]; last.op != "retire" {
			t.Fatalf("the last call is %s, want the retire", last.op)
		}
	})

	t.Run("WrongLaunchRefused", func(t *testing.T) {
		m, _, l := launched(t)
		rev, calls := m.revision(), m.fl.count()
		for _, id := range []assignment.LaunchID{
			{Epoch: l.id.Epoch, Intent: dIntent(l.role, 99)},
			{Epoch: l.id.Epoch - 1, Intent: l.id.Intent},
			{},
		} {
			_, err := m.closeLaunch(l.role, id, RetireWhenClosed)
			isErr(t, err, ErrLaunchMismatch)
		}
		if m.revision() != rev {
			t.Fatal("a refused close wrote to the registry")
		}
		m.wantNoLauncher(calls)
	})

	t.Run("OnlyTheIntentIsAMismatch", func(t *testing.T) {
		// A registry that cannot be read is not a mismatch: the caller that
		// holds the launch to close keeps it and tries again.
		m, _, l := launched(t)
		calls := m.fl.count()
		m.reg.Close()
		_, err := m.closeLaunch(l.role, l.id, RetireWhenClosed)
		if err == nil || errors.Is(err, ErrLaunchMismatch) || !errors.Is(err, leadregistry.ErrClosed) {
			t.Fatalf("error %v, want the registry's, not a mismatch", err)
		}
		m.wantNoLauncher(calls)
	})

	t.Run("IndexWithoutBothEntriesIsNotAMismatch", func(t *testing.T) {
		// The role's current launch, whose dispatch index (as this read
		// shows it) lacks one of its two entries: the close is an error that
		// is not a mismatch, so the caller that holds the launch keeps it.
		for _, lacking := range []unitid.Purpose{unitid.Holder, unitid.Workload} {
			t.Run(string(lacking), func(t *testing.T) {
				m, _, l := launched(t)
				real := readDispatches
				t.Cleanup(func() { readDispatches = real })
				readDispatches = func(reg *leadregistry.Registry, role leadrole.Role) ([]leadregistry.DispatchEntry, error) {
					all, err := real(reg, role)
					var kept []leadregistry.DispatchEntry
					for _, d := range all {
						if d.Launch == l.id && d.Purpose == lacking {
							continue
						}
						kept = append(kept, d)
					}
					return kept, err
				}
				rev, calls, entry := m.revision(), m.fl.count(), m.get(l.role)
				_, err := m.closeLaunch(l.role, l.id, RetireWhenClosed)
				if err == nil || errors.Is(err, ErrLaunchMismatch) || !strings.Contains(err.Error(), "does not hold both entries") {
					t.Fatalf("error %v, want one that says the index does not hold both entries and is not a mismatch", err)
				}
				m.wantNoLauncher(calls)
				if m.revision() != rev || !reflect.DeepEqual(m.get(l.role), entry) {
					t.Fatal("a refused close wrote to the registry")
				}
				// The read is the only change: restored, the same close passes.
				readDispatches = real
				r, err := m.closeLaunch(l.role, l.id, RetireWhenClosed)
				noErr(t, err)
				if !r.Closed() {
					t.Fatalf("result %+v, want the launch closed", r)
				}
			})
		}
	})

	t.Run("RetireIfNeverSentKeepsALaunchThatRan", func(t *testing.T) {
		m, _, l := running(t)
		r, err := m.closeLaunch(l.role, l.id, RetireIfNeverSent)
		noErr(t, err)
		if !r.Stopped || r.Retired || r.RetireCode != retireNotDue || !r.Closed() {
			t.Fatalf("result %+v, want stopped and closed with no retire", r)
		}
		if retires(m) != 0 {
			t.Fatal("a launch that ran was retired")
		}

		m2, _, l2 := launched(t)
		r, err = m2.closeLaunch(l2.role, l2.id, RetireIfNeverSent)
		noErr(t, err)
		if !r.Retired || retires(m2) != 1 {
			t.Fatalf("result %+v: a launch whose workload was never sent is retired", r)
		}
	})

	t.Run("RepeatIsSafe", func(t *testing.T) {
		m, w, l := launched(t)
		w.retire = func(n int) error {
			if n > 1 {
				return &wRefusal{code: "not-consumed"}
			}
			return nil
		}
		first, err := m.closeLaunch(l.role, l.id, RetireWhenClosed)
		noErr(t, err)
		rev := m.revision()
		again, err := m.closeLaunch(l.role, l.id, RetireWhenClosed)
		noErr(t, err)
		if m.revision() != rev {
			t.Fatal("a repeated close wrote to the registry")
		}
		if again.Holder != first.Holder || again.Workload != first.Workload || !again.Closed() {
			t.Fatalf("the repeat found %+v, the first %+v", again, first)
		}
		if again.Retired || again.RetireCode != "not-consumed" {
			t.Fatalf("the second retire is %+v, want recorded by its code", again)
		}
		if c := m.fl.callsOf("fence"); len(c) != 1 {
			t.Fatalf("%d fences, want the first close's only", len(c))
		}
	})

	t.Run("NoRetirerNoRetire", func(t *testing.T) {
		m, w, l := launched(t)
		w.noRetire = true
		r, err := m.closeLaunch(l.role, l.id, RetireWhenClosed)
		noErr(t, err)
		if r.Retired || r.RetireCode != retireNotBuilt || !r.Closed() {
			t.Fatalf("result %+v, want closed and retire-not-built", r)
		}
		if retires(m) != 0 {
			t.Fatal("a retire was asked of a handle without one")
		}
	})

	t.Run("UnavailableLauncherIsAnError", func(t *testing.T) {
		m, _, l := launched(t)
		_, err := m.closeLaunch(l.role, l.id, RetireWhenClosed)
		noErr(t, err)
		m.fl.setUnavailable("consumed", -1)
		r, err := m.closeLaunch(l.role, l.id, RetireWhenClosed)
		if err == nil || !r.Uncertain || r.Retired {
			t.Fatalf("result %+v, err %v: an unanswered launcher is an error", r, err)
		}
	})
}
