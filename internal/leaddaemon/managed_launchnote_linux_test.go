package leaddaemon

import (
	"context"
	"strings"
	"testing"

	"ataniq/internal/clientapi"
	"ataniq/internal/deskcontrol"
	"ataniq/internal/leadholder/wire"
	"ataniq/internal/leadregistry"
)

// secondDesk opens a control connection and a first-launch window for a
// second desk of the fixture's lead.
func (f *startFixture) secondDesk() clientapi.Principal {
	f.p.t.Helper()
	other := f.x.r.owner()
	other.ClientID = "desk:second"
	openOpsPeer(f.p.t, f.x, other)
	f.window(other)
	if f.m.desk.State(other).Window == nil {
		f.p.t.Fatal("the second desk has no window")
	}
	return other
}

func init() {
	// The launch notice of a role is compared with the launch each window
	// holds under the desk's own lock, so a notice that was read before a
	// newer launch and arrives after a window opened on that launch cannot
	// close it. Here the notice of the older launch is read, the registry
	// moves on, a window opens on the newer launch, and the notice arrives.
	cgCase("LaunchNoticeReadBeforeNewerWindowKeepsIt", func(t *testing.T) {
		f := newStartFixture(t)
		f.x.r.reg = f.m.reg
		_, first := f.x.r.launch("alpha")
		f.x.r.outcome("alpha", first, leadregistry.OutcomeAbandoned, leadregistry.OutcomeReasonWindowClosed)
		older := deskLaunchOf(first.Epoch, first.ID)
		_, second := f.x.r.launch("alpha")
		other := f.secondDesk()
		newer := deskLaunchOf(second.Epoch, second.ID)
		if st := f.m.desk.State(other); len(st.Window.Targets) != 1 || st.Window.Targets[0].Launch != newer {
			t.Fatalf("the second desk's window: %+v, want the newer launch %s", st.Window, newer)
		}
		f.m.desk.LaunchChanged(f.x.r.target("alpha"), older)
		st := f.m.desk.State(other)
		if st.Window == nil || len(st.Window.Targets) != 1 || st.Window.Targets[0].Launch != newer {
			t.Fatalf("a notice of the older launch %s changed the window that holds %s: %+v, closed %+v",
				older, newer, st.Window, st.LastClosed)
		}
	})

	// A start that binds nothing (here a start of the same lead that fails
	// its recheck) must not close the window of the start that did bind
	// before that one's own rebind: the winner's window holds the launch
	// from before the bind until its drive returns.
	cgCase("LosingStartKeepsWinnerWindow", func(t *testing.T) {
		f := newStartFixture(t)
		f.x.r.reg = f.m.reg
		role := mrRole(t, "alpha")
		card := f.card()
		f.approve(card)
		var bound wire.LaunchID
		f.driveWith(func(ctx context.Context, g StartGrant, rc StartRechecks, _ *deskcontrol.Admission) DriveResult {
			_, in := f.x.r.launch("alpha")
			bound = wire.LaunchID{Epoch: in.Epoch, Intent: in.ID}
			// The loser's worker finishes without a launch, a catch-up
			// records the winner's line again, and then the winner's own
			// steps end.
			f.m.starterDrive(func(context.Context, StartGrant, StartRechecks) DriveResult {
				return DriveResult{Result: resultNotDone, Reason: startTargetMoved}
			})(ctx, g, rc)
			f.m.registryLaunched(role, bound)
			if st := f.m.desk.State(g.Principal); st.Window == nil {
				t.Errorf("the winner's window closed before its own rebind: %+v", st.LastClosed)
			}
			return DriveResult{Result: resultDone, Reason: codeDevLocalRelease, Launch: bound}
		})
		r := f.start(card, "winner")
		if !r.OK || !strings.Contains(string(r.Result), `"result":"done"`) {
			t.Fatalf("the winner's receipt: %+v", r)
		}
		f.m.startWorkers.Wait()
		st := f.m.desk.State(f.x.r.owner())
		want := deskLaunchOf(bound.Epoch, bound.Intent)
		if st.Window == nil || len(st.Window.Targets) != 1 || st.Window.Targets[0].Launch != want {
			t.Fatalf("the winner's window after its start: %+v, closed %+v, want the target at %s", st.Window, st.LastClosed, want)
		}
	})

	// A start that could not prove its outcome still moves the other desks
	// off the launch the registry took, and its own window, which it could
	// not rebind, goes with them.
	cgCase("StartWithoutProofClosesItsOwnStaleWindow", func(t *testing.T) {
		f := newStartFixture(t)
		f.x.r.reg = f.m.reg
		other := f.secondDesk()
		card := f.card()
		f.approve(card)
		f.driveWith(func(context.Context, StartGrant, StartRechecks, *deskcontrol.Admission) DriveResult {
			f.x.r.launch("alpha")
			return DriveResult{Result: resultUncertain, Reason: codeDriveLaunchUncertain}
		})
		r := f.start(card, "uncertain")
		if !r.OK || !strings.Contains(string(r.Result), `"result":"uncertain"`) {
			t.Fatalf("the receipt: %+v", r)
		}
		f.m.startWorkers.Wait()
		for _, p := range []clientapi.Principal{f.x.r.owner(), other} {
			if st := f.m.desk.State(p); st.Window != nil {
				t.Fatalf("%s keeps its window on a launch the registry replaced: %+v", p.ClientID, st.Window)
			}
		}
	})

	// A launch the home client records at a launch check reaches the windows
	// that hold the lead's target even when the latest directory snapshot
	// has no row for the lead any more.
	cgCase("LaunchCheckCatchUpClosesWindowOfVanishedRow", func(t *testing.T) {
		f := newStartFixture(t)
		other := f.secondDesk()
		f.x.r.reg = f.m.reg
		line := f.x.r.record("alpha")
		f.x.home.mu.Lock()
		f.x.home.lines = append(f.x.home.lines, line)
		f.x.home.rows = nil
		f.x.home.mu.Unlock()
		if err := f.m.home.LaunchCheck(context.Background()); err != nil {
			t.Fatal(err)
		}
		if ls, err := f.m.reg.BoundLaunches(); err != nil || len(ls) != 1 {
			t.Fatalf("the launch check did not record the launch: %+v, %v", ls, err)
		}
		if rows := f.m.rowsOf(other); len(rows) != 0 {
			t.Fatalf("the directory still shows rows: %+v", rows)
		}
		for _, p := range []clientapi.Principal{f.x.r.owner(), other} {
			if st := f.m.desk.State(p); st.Window != nil {
				t.Fatalf("%s keeps its window on a launch recorded for a row the directory no longer shows: %+v", p.ClientID, st.Window)
			}
		}
	})
}

func TestLaunchSupersedes(t *testing.T) {
	const a, b = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	for _, c := range []struct {
		name           string
		held, reported deskcontrol.LaunchID
		want           bool
	}{
		{"never launched", "", deskLaunchOf(1, a), true},
		{"older held", deskLaunchOf(1, a), deskLaunchOf(2, b), true},
		{"newer held", deskLaunchOf(3, a), deskLaunchOf(2, b), false},
		{"same launch", deskLaunchOf(2, a), deskLaunchOf(2, a), false},
		{"same epoch, other intent", deskLaunchOf(2, a), deskLaunchOf(2, b), true},
		{"held does not read", "garbage", deskLaunchOf(2, b), true},
		{"reported does not read", deskLaunchOf(1, a), "garbage", false},
		{"nothing reported", deskLaunchOf(1, a), "", false},
	} {
		if got := launchSupersedes(c.held, c.reported); got != c.want {
			t.Errorf("%s: launchSupersedes(%q, %q) = %v, want %v", c.name, c.held, c.reported, got, c.want)
		}
	}
}
