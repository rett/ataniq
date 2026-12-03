package deskcontrol

import (
	"testing"
	"time"

	"ataniq/internal/clientapi"
)

func init() {
	n4("LaunchIDChangeDropsTarget", func(t *testing.T) {
		r := newRig(t)
		conn := r.connect(deskP)
		w := r.window(deskP, conn, ref("a", "L1"), ref("b", "L1"))
		r.d.LaunchChanged("a", "L2")
		st := r.d.State(deskP)
		if st.Window == nil || len(st.Window.Targets) != 1 || st.Window.Targets[0] != ref("b", "L1") || st.Window.Epoch != w.Epoch {
			t.Fatalf("window after the change: %+v", st.Window)
		}
		_, err := r.d.Authorize(deskP, conn, ref("a", "L1"), OpStop)
		wantErr(t, err, ErrTargetNotHeld)
		_, err = r.d.Authorize(deskP, conn, ref("a", "L2"), OpStop) // the target does not come back
		wantErr(t, err, ErrTargetNotHeld)
		if got := r.holdList(); len(got) != 1 || got[0] != (hold{deskP, w.Epoch, "a", HoldLaunchChanged}) {
			t.Fatalf("holds: %+v", got)
		}
		dropped := r.events()[len(r.events())-1]
		if dropped.Kind != EventTargetDropped || dropped.Target != "a" || dropped.Launch != "L1" || dropped.Reason != "launch-changed" {
			t.Fatalf("event: %+v", dropped)
		}
		// The same launch reported again, and a lead the window does not hold,
		// change nothing.
		ev, h := r.mark()
		r.d.LaunchChanged("b", "L1")
		r.d.LaunchChanged("zzz", "L5")
		r.noneSince(ev, h)
		// The last target gone closes the window.
		r.d.LaunchChanged("b", "L9")
		if got := r.d.State(deskP); got.Window != nil || got.LastClosed.Reason != CloseNoTargets {
			t.Fatalf("state: %+v", got)
		}
		if got := r.holdList(); len(got) != 3 || got[2] != (hold{deskP, w.Epoch, "", HoldWindowClosed}) {
			t.Fatalf("holds: %+v", got)
		}
	})

	// A launch change and an ownership commit drop a target for different
	// reasons, and the owner names a different thing again after each: the
	// sends are held launch-changed for the first, target-changed for the
	// second.
	n4("LaunchChangeHoldsLaunchChanged", func(t *testing.T) {
		r := newRig(t)
		conn := r.connect(deskP)
		w := r.window(deskP, conn, ref("a", "L1"), ref("b", "L1"), ref("c", "L1"))
		r.d.LaunchChanged("a", "L2")
		r.d.OwnershipChanged("b")
		// An ownership commit drops the target whatever its launch, and a launch
		// change after it finds nothing to drop.
		r.d.LaunchChanged("b", "L9")
		want := []hold{
			{deskP, w.Epoch, "a", HoldLaunchChanged},
			{deskP, w.Epoch, "b", HoldTargetChanged},
		}
		got := r.holdList()
		if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
			t.Fatalf("holds: %+v, want %+v", got, want)
		}
		if HoldLaunchChanged != "launch-changed" || HoldTargetChanged != "target-changed" {
			t.Fatalf("the words: %q %q", HoldLaunchChanged, HoldTargetChanged)
		}
	})

	n4("StartRebindsTarget", func(t *testing.T) {
		r := newRig(t)
		conn := r.connect(deskP)
		r.window(deskP, conn, ref("a", "L1"), ref("b", "L1"))
		a, err := r.d.Authorize(deskP, conn, ref("a", "L1"), OpStart)
		if err != nil {
			t.Fatal(err)
		}
		r.clk.advance(10 * time.Minute)
		if err := r.d.StartRebind(a, "L2"); err != nil {
			t.Fatal(err)
		}
		st := r.d.State(deskP).Window
		if len(st.Targets) != 2 || st.Targets[0] != ref("a", "L2") || st.Targets[1] != ref("b", "L1") {
			t.Fatalf("targets: %+v", st.Targets)
		}
		if want := st.OpenedAt.Add(40 * time.Minute); !st.IdleDeadline.Equal(want) || st.Effects != 1 {
			t.Fatalf("a start that launched is an effect: idle %v effects %d", st.IdleDeadline, st.Effects)
		}
		if _, err := r.d.Authorize(deskP, conn, ref("a", "L2"), OpStop); err != nil {
			t.Fatal(err)
		}
		_, err = r.d.Authorize(deskP, conn, ref("a", "L1"), OpStop)
		wantErr(t, err, ErrTargetNotHeld)
		// The directory then shows the launch the window already holds.
		ev, h := r.mark()
		r.d.LaunchChanged("a", "L2")
		r.noneSince(ev, h)
		// Nothing else rebinds: the same authorization cannot do it twice, a
		// stop's cannot do it at all, and a stale epoch cannot.
		wantErr(t, r.d.StartRebind(a, "L3"), ErrTargetNotHeld)
		stop, _ := r.d.Authorize(deskP, conn, ref("a", "L2"), OpStop)
		wantErr(t, r.d.StartRebind(stop, "L3"), ErrStartRebind)
		start2, _ := r.d.Authorize(deskP, conn, ref("b", "L1"), OpStart)
		wantErr(t, r.d.StartRebind(start2, "bad launch"), ErrStartRebind)
		wantErr(t, r.d.StartRebind(start2, ""), ErrStartRebind)
		r.d.CloseFromSeat(deskP)
		wantErr(t, r.d.StartRebind(start2, "L3"), ErrNoWindow)
	})

	n4("OwnershipCommitDropsTarget", func(t *testing.T) {
		r := newRig(t)
		conn := r.connect(deskP)
		conn2 := r.connect(otherP)
		w := r.window(deskP, conn, ref("a", "L1"), ref("b", "L1"))
		w2 := r.window(otherP, conn2, ref("a", "L1"))
		r.d.OwnershipChanged("a")
		st := r.d.State(deskP).Window
		if st == nil || len(st.Targets) != 1 || st.Targets[0] != ref("b", "L1") {
			t.Fatalf("window: %+v", st)
		}
		if got := r.d.State(otherP); got.Window != nil || got.LastClosed.Reason != CloseNoTargets {
			t.Fatalf("the other principal's window kept its only target: %+v", got)
		}
		holds := r.holdList()
		if len(holds) != 3 {
			t.Fatalf("holds: %+v", holds)
		}
		seen := map[hold]bool{}
		for _, x := range holds {
			seen[x] = true
		}
		for _, want := range []hold{
			{deskP, w.Epoch, "a", HoldTargetChanged},
			{otherP, w2.Epoch, "a", HoldTargetChanged},
			{otherP, w2.Epoch, "", HoldWindowClosed},
		} {
			if !seen[want] {
				t.Errorf("missing hold %+v in %+v", want, holds)
			}
		}
		_, err := r.d.Authorize(deskP, conn, ref("a", "L1"), OpStop)
		wantErr(t, err, ErrTargetNotHeld)
		var reason string
		for _, e := range r.events() {
			if e.Kind == EventTargetDropped && e.Principal == deskP {
				reason = e.Reason
			}
		}
		if reason != "ownership-changed" {
			t.Fatalf("reason %q", reason)
		}
	})
}

func init() {
	byNumber := func(c *Config) {
		c.LaunchSupersedes = func(held, reported LaunchID) bool { return held < reported }
	}

	// A notice is compared with the launch the window holds, under the
	// desk's lock: one that was read before a newer launch, and arrives after
	// a window opened on it, drops nothing.
	n4("LaunchNoticeOfOlderLaunchKeepsWindow", func(t *testing.T) {
		r := newRig(t, byNumber)
		conn := r.connect(deskP)
		w := r.window(deskP, conn, ref("a", "L2"), ref("b", ""))
		ev, h := r.mark()
		r.d.LaunchChanged("a", "L1")
		r.d.LaunchChanged("a", "L2")
		r.noneSince(ev, h)
		// A lead that was never launched holds the empty launch, which any
		// launch replaces.
		r.d.LaunchChanged("b", "L1")
		st := r.d.State(deskP).Window
		if st == nil || len(st.Targets) != 1 || st.Targets[0] != ref("a", "L2") || st.Epoch != w.Epoch {
			t.Fatalf("window: %+v", st)
		}
		r.d.LaunchChanged("a", "L3")
		if got := r.d.State(deskP); got.Window != nil || got.LastClosed.Reason != CloseNoTargets {
			t.Fatalf("state: %+v", got)
		}
	})

	// The windows are walked by the targets they hold, so a launch reaches a
	// lead whose row the directory does not show.
	n4("LeadLaunchChangedFindsHeldTargets", func(t *testing.T) {
		r := newRig(t, byNumber)
		tgt := func(project string) Target {
			return Target(clientapi.DirectoryTarget{Authority: "auth", ProjectID: project, LeadRole: project + "/lead", Generation: 1, BindingID: "b-" + project}.ID())
		}
		conn, conn2 := r.connect(deskP), r.connect(otherP)
		r.window(deskP, conn, ref(tgt("alpha"), "L1"), ref(tgt("beta"), "L1"))
		r.window(otherP, conn2, ref(tgt("alpha"), "L1"))
		r.rows.set(deskP, tgt("alpha"), "")
		r.rows.set(otherP, tgt("alpha"), "")
		r.d.LeadLaunchChanged("alpha/lead", "L2")
		st := r.d.State(deskP).Window
		if st == nil || len(st.Targets) != 1 || st.Targets[0].Target != tgt("beta") {
			t.Fatalf("window of the first desk: %+v", st)
		}
		if got := r.d.State(otherP); got.Window != nil || got.LastClosed.Reason != CloseNoTargets {
			t.Fatalf("second desk: %+v", got)
		}
	})

	// A start under the window rebinds the target to the launch it made, so
	// another start's notice of that launch, delivered first, keeps the
	// window until the start ends; the start's recheck refuses meanwhile.
	n4("StartInFlightKeepsTargetForItsRebind", func(t *testing.T) {
		r := newRig(t, byNumber)
		conn := r.connect(deskP)
		w := r.window(deskP, conn, ref("a", "L1"))
		adm := r.admitOK(deskP, conn, areq("cmd-1", w.Epoch, ref("a", "L1"), OpStart))
		r.d.LaunchChanged("a", "L2")
		if st := r.d.State(deskP).Window; st == nil || st.Targets[0] != ref("a", "L1") {
			t.Fatalf("window dropped the target of a running start: %+v", st)
		}
		if got := reasonOf(t, r.d.RecheckStart(adm)); got != RecheckLaunchChanged {
			t.Fatalf("recheck after a notice: %q", got)
		}
		if err := r.d.StartRebind(adm.Authorization, "L2"); err != nil {
			t.Fatal(err)
		}
		r.d.EndStart(adm)
		ev, h := r.mark()
		r.d.LaunchChanged("a", "L2")
		r.noneSince(ev, h)
		if st := r.d.State(deskP).Window; st == nil || st.Targets[0] != ref("a", "L2") {
			t.Fatalf("window after the rebind: %+v", st)
		}
	})

	// A start that does not rebind (it bound nothing, or could not prove its
	// launch) leaves the target stale, and ending it drops the target; a
	// launch newer than the one it rebinds to drops it too.
	n4("StartInFlightDropsStaleTargetWhenItEnds", func(t *testing.T) {
		r := newRig(t, byNumber)
		conn := r.connect(deskP)
		w := r.window(deskP, conn, ref("a", "L1"), ref("b", "L1"))
		adm := r.admitOK(deskP, conn, areq("cmd-1", w.Epoch, ref("a", "L1"), OpStart))
		other := r.admitOK(deskP, conn, areq("cmd-2", w.Epoch, ref("b", "L1"), OpStart))
		r.d.LaunchChanged("a", "L2")
		r.d.LaunchChanged("b", "L2")
		r.d.EndStart(adm)
		if st := r.d.State(deskP).Window; st == nil || len(st.Targets) != 1 || st.Targets[0] != ref("b", "L1") {
			t.Fatalf("window after the first start ended: %+v", st)
		}
		wantErr(t, r.d.StartRebind(other.Authorization, "L1x"), ErrTargetNotHeld)
		if got := r.d.State(deskP); got.Window != nil || got.LastClosed.Reason != CloseNoTargets {
			t.Fatalf("state: %+v", got)
		}
	})

	// Two starts admitted for one target hold it until both have ended.
	n4("TwoStartsInFlightHoldTargetUntilBothEnd", func(t *testing.T) {
		r := newRig(t, byNumber)
		conn := r.connect(deskP)
		w := r.window(deskP, conn, ref("a", "L1"))
		first := r.admitOK(deskP, conn, areq("cmd-1", w.Epoch, ref("a", "L1"), OpStart))
		second := r.admitOK(deskP, conn, areq("cmd-2", w.Epoch, ref("a", "L1"), OpStart))
		r.d.LaunchChanged("a", "L2")
		r.d.EndStart(first)
		if st := r.d.State(deskP).Window; st == nil {
			t.Fatal("the window closed while a start was still running")
		}
		r.d.EndStart(first) // ending twice changes nothing
		if st := r.d.State(deskP).Window; st == nil {
			t.Fatal("ending a start twice ended the other")
		}
		r.d.EndStart(second)
		if got := r.d.State(deskP); got.Window != nil || got.LastClosed.Reason != CloseNoTargets {
			t.Fatalf("state: %+v", got)
		}
	})
}
