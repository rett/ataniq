package leadlifecycle

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"ataniq/internal/assignment"
	"ataniq/internal/leadregistry"
	"ataniq/internal/leadrole"
	"ataniq/internal/leadunit"
	"ataniq/internal/unitid"
)

// codedUnavailable is the launcher's own refusal "unavailable" as the
// composer's handle reports it: it names the code and is
// leadunit.ErrUnavailable, as the client's refusal of that code is.
type codedUnavailable struct{}

func (codedUnavailable) Error() string {
	return "launcher refused: unavailable: the launch folders cannot be removed"
}
func (codedUnavailable) LauncherCode() string { return "unavailable" }
func (codedUnavailable) Unwrap() error        { return leadunit.ErrUnavailable }

// ranAndStopped launches the role, starts its workload and stops the launch:
// a launch that ran, whose entries are all closed.
func (m *mRig) ranAndStopped(role leadrole.Role) *dLaunch {
	m.t.Helper()
	l, _ := m.mustLaunch(role)
	_, err := m.workloadStart(role, l.id)
	noErr(m.t, err)
	_, err = m.stopLaunch(role, l.id)
	noErr(m.t, err)
	return l
}

// retireTargets are the launches as RetireClosed takes them, in the order
// given.
func retireTargets(ls ...*dLaunch) []RetireTarget {
	out := make([]RetireTarget, 0, len(ls))
	for _, l := range ls {
		out = append(out, RetireTarget{Launch: l.id, Line: l.line})
	}
	return out
}

// retireClosed runs RetireClosed with the fake clock driven.
func (m *mRig) retireClosed(role leadrole.Role, targets []RetireTarget) ([]RetireOutcome, error) {
	m.t.Helper()
	var out []RetireOutcome
	var err error
	m.drive(func() { out, err = m.ctl.RetireClosed(context.Background(), role, targets) })
	return out, err
}

func TestRetireClosed(t *testing.T) {
	lead := func(t *testing.T) (*mRig, *wLauncher, leadrole.Role) {
		m := newMRig(t)
		role := dRole(t, "alpha", "")
		m.define(role)
		w := withWorkload(m)
		return m, w, role
	}
	retireNames := func(m *mRig) []string {
		var out []string
		for _, c := range m.fl.callsOf("retire") {
			out = append(out, c.name)
		}
		return out
	}

	t.Run("RetiresAStoppedLaunch", func(t *testing.T) {
		m, _, role := lead(t)
		l := m.ranAndStopped(role)
		if n := len(m.fl.callsOf("retire")); n != 0 {
			t.Fatalf("%d retires before RetireClosed", n)
		}
		out, err := m.retireClosed(role, retireTargets(l))
		noErr(t, err)
		if len(out) != 1 || out[0] != (RetireOutcome{Launch: l.id, Retired: true}) {
			t.Fatalf("outcomes %+v, want the launch retired with no code", out)
		}
		if got := retireNames(m); len(got) != 1 || got[0] != l.name(unitid.Holder) {
			t.Fatalf("retires %v, want one of the launch", got)
		}
	})

	t.Run("OpenEntryIsRefused", func(t *testing.T) {
		m, _, role := lead(t)
		old := m.ranAndStopped(role)
		l, _ := m.mustLaunch(role)
		_, err := m.workloadStart(role, l.id)
		noErr(t, err)
		calls := m.fl.count()
		out, err := m.retireClosed(role, retireTargets(l, old))
		isErr(t, err, ErrRoleOpen)
		if out != nil {
			t.Fatalf("outcomes %+v of a refused retire", out)
		}
		m.wantNoLauncher(calls)
	})

	t.Run("UnknownRoleIsRefused", func(t *testing.T) {
		m, _, role := lead(t)
		l := m.ranAndStopped(role)
		calls := m.fl.count()
		out, err := m.retireClosed(dRole(t, "gamma", ""), retireTargets(l))
		isErr(t, err, ErrRoleOpen)
		isErr(t, err, leadregistry.ErrNoRole)
		if out != nil {
			t.Fatalf("outcomes %+v of a refused retire", out)
		}
		m.wantNoLauncher(calls)
	})

	t.Run("ScratchRegistryIsCrossMode", func(t *testing.T) {
		r := newRig(t)
		role := r.define("alpha")
		rev := r.revision()
		out, err := r.ctl.RetireClosed(context.Background(), role,
			[]RetireTarget{{Launch: assignment.LaunchID{Epoch: 1, Intent: dIntent(role, 1)}, Line: []byte("{}\n")}})
		isErr(t, err, ErrCrossMode)
		if out != nil || r.revision() != rev || len(r.fake.Calls()) != 0 {
			t.Fatal("a refused retire read, wrote or called")
		}
	})

	t.Run("RefusalBecomesItsCode", func(t *testing.T) {
		m, w, role := lead(t)
		older := m.ranAndStopped(role)
		newer := m.ranAndStopped(role)
		w.retire = func(n int) error {
			if n == 1 {
				return &wRefusal{code: "still-open"}
			}
			return nil
		}
		out, err := m.retireClosed(role, retireTargets(newer, older))
		noErr(t, err)
		want := []RetireOutcome{{Launch: newer.id, Code: "still-open"}, {Launch: older.id, Retired: true}}
		if len(out) != 2 || out[0] != want[0] || out[1] != want[1] {
			t.Fatalf("outcomes %+v, want %+v", out, want)
		}
		if got := retireNames(m); len(got) != 2 || got[0] != newer.name(unitid.Holder) || got[1] != older.name(unitid.Holder) {
			t.Fatalf("retires %v, want the newer then the older", got)
		}
	})

	t.Run("UnansweredEndsTheLoop", func(t *testing.T) {
		m, _, role := lead(t)
		older := m.ranAndStopped(role)
		newer := m.ranAndStopped(role)
		m.fl.setUnavailable("retire", -1)
		out, err := m.retireClosed(role, retireTargets(newer, older))
		isErr(t, err, leadunit.ErrUnavailable)
		if len(out) != 1 || out[0] != (RetireOutcome{Launch: newer.id, Code: "unavailable"}) {
			t.Fatalf("outcomes %+v, want the unanswered one only", out)
		}
		if got := retireNames(m); len(got) != 1 || got[0] != newer.name(unitid.Holder) {
			t.Fatalf("retires %v, want one", got)
		}
	})

	t.Run("CodedUnavailableGoesOn", func(t *testing.T) {
		m, w, role := lead(t)
		oldest := m.ranAndStopped(role)
		middle := m.ranAndStopped(role)
		newest := m.ranAndStopped(role)
		w.retire = func(n int) error {
			if n == 1 {
				return codedUnavailable{}
			}
			return nil
		}
		out, err := m.retireClosed(role, retireTargets(newest, middle, oldest))
		isErr(t, err, leadunit.ErrUnavailable)
		want := []RetireOutcome{{Launch: newest.id, Code: "unavailable"}, {Launch: middle.id, Retired: true}, {Launch: oldest.id, Retired: true}}
		if len(out) != 3 || out[0] != want[0] || out[1] != want[1] || out[2] != want[2] {
			t.Fatalf("outcomes %+v, want %+v", out, want)
		}
		if got := retireNames(m); len(got) != 3 {
			t.Fatalf("retires %v, want three", got)
		}
		if errors.Is(err, ErrRoleOpen) {
			t.Fatal("a coded refusal is read as an open role")
		}
	})

	// bindsSince are the holder names of the handles bound since calls.
	bindsSince := func(m *mRig, calls int) []string {
		m.fl.mu.Lock()
		defer m.fl.mu.Unlock()
		var out []string
		for _, c := range m.fl.calls[calls:] {
			if c.op == "launch" {
				out = append(out, c.name)
			}
		}
		return out
	}

	t.Run("LineOfAnotherRoleFails", func(t *testing.T) {
		m, _, role := lead(t)
		ours := m.ranAndStopped(role)
		// The rig's home row follows the last define, so the other role is
		// defined after the role's own launch.
		other := dRole(t, "beta", "")
		m.define(other)
		theirs := m.ranAndStopped(other)
		calls := m.fl.count()
		out, err := m.retireClosed(role, retireTargets(theirs, ours))
		noErr(t, err)
		want := []RetireOutcome{{Launch: theirs.id, Code: retireFailed}, {Launch: ours.id, Retired: true}}
		if len(out) != 2 || out[0] != want[0] || out[1] != want[1] {
			t.Fatalf("outcomes %+v, want %+v", out, want)
		}
		if got := bindsSince(m, calls); len(got) != 1 || got[0] != ours.name(unitid.Holder) {
			t.Fatalf("binds %v, want only the role's own launch", got)
		}
		if got := retireNames(m); len(got) != 1 || got[0] != ours.name(unitid.Holder) {
			t.Fatalf("retires %v, want only the role's own launch", got)
		}
	})

	t.Run("WrongLaunchIDFails", func(t *testing.T) {
		m, _, role := lead(t)
		l := m.ranAndStopped(role)
		calls := m.fl.count()
		wrong := []RetireTarget{
			{Launch: assignment.LaunchID{Epoch: l.id.Epoch + 1, Intent: l.id.Intent}, Line: l.line},
			{Launch: assignment.LaunchID{Epoch: l.id.Epoch, Intent: dIntent(role, 99)}, Line: l.line},
		}
		out, err := m.retireClosed(role, append(wrong, retireTargets(l)...))
		noErr(t, err)
		want := []RetireOutcome{{Launch: wrong[0].Launch, Code: retireFailed}, {Launch: wrong[1].Launch, Code: retireFailed}, {Launch: l.id, Retired: true}}
		if len(out) != 3 || out[0] != want[0] || out[1] != want[1] || out[2] != want[2] {
			t.Fatalf("outcomes %+v, want %+v", out, want)
		}
		if got := bindsSince(m, calls); len(got) != 1 {
			t.Fatalf("binds %v, want one, for the target whose launch is its line's", got)
		}
		if got := retireNames(m); len(got) != 1 {
			t.Fatalf("retires %v, want one", got)
		}
	})

	t.Run("HandleWithoutRetire", func(t *testing.T) {
		m, w, role := lead(t)
		l := m.ranAndStopped(role)
		w.noRetire = true
		out, err := m.retireClosed(role, retireTargets(l))
		noErr(t, err)
		if len(out) != 1 || out[0] != (RetireOutcome{Launch: l.id, Code: retireNotBuilt}) {
			t.Fatalf("outcomes %+v, want retire-not-built", out)
		}
		if got := retireNames(m); len(got) != 0 {
			t.Fatalf("retires %v of a handle without one", got)
		}
	})

	t.Run("WritesNothing", func(t *testing.T) {
		m, w, role := lead(t)
		older := m.ranAndStopped(role)
		newer := m.ranAndStopped(role)
		w.retire = func(n int) error {
			if n == 1 {
				return &wRefusal{code: "not-consumed"}
			}
			return nil
		}
		rev, calls, entry, home := m.revision(), m.fl.count(), m.get(role), m.home.counts()
		_, err := m.retireClosed(role, retireTargets(newer, older))
		noErr(t, err)
		if m.revision() != rev {
			t.Fatal("a retire wrote to the registry")
		}
		if got := m.get(role); !reflect.DeepEqual(got, entry) {
			t.Fatalf("the role is %+v after the retire, was %+v", got, entry)
		}
		if got := m.home.counts(); got != home {
			t.Fatalf("the retire asked the home: %v, was %v", got, home)
		}
		m.fl.mu.Lock()
		since := append([]lcall(nil), m.fl.calls[calls:]...)
		m.fl.mu.Unlock()
		// The bind of a handle is logged as "launch" and makes no call to the
		// launcher; the retire is the only call.
		retires := 0
		for _, c := range since {
			switch c.op {
			case "retire":
				retires++
			case "launch":
			default:
				t.Fatalf("the retire made a %s call: %+v", c.op, since)
			}
		}
		if retires != 2 {
			t.Fatalf("%d retires, want 2: %+v", retires, since)
		}
	})
}
