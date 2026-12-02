package deskcontrol

import (
	"testing"
	"time"
)

// countKind counts the events of one kind the rig has seen.
func countKind(r *rig, k EventKind) int {
	n := 0
	for _, e := range r.events() {
		if e.Kind == k {
			n++
		}
	}
	return n
}

func init() {
	// A lock of a desk whose brake is already off is a new lock instance:
	// a card raised for the brake-off alone (its instance) lifts nothing of
	// the lock that came after it.
	n4("LockAfterBrakeOffIsNewLock", func(t *testing.T) {
		for name, kind := range map[string]struct {
			brakeOff func(*rig)
			lock     func(*rig, ConnID)
			by       string
			offBy    string
		}{
			"root brake-off, console lock": {
				func(r *rig) { wantErr(t, r.d.BrakeOff(deskP), nil) },
				func(r *rig, c ConnID) { wantErr(t, r.d.LockFromConsole(deskP, c), nil) },
				"console", "",
			},
			"seat brake-off, seat lock": {
				func(r *rig) { wantErr(t, r.d.BrakeOffFromSeat(deskP), nil) },
				func(r *rig, _ ConnID) { wantErr(t, r.d.LockFromSeat(deskP), nil) },
				"seat", "seat",
			},
		} {
			t.Run(name, func(t *testing.T) {
				r := newRig(t)
				conn := r.connect(deskP)
				t1 := r.clk.now()
				kind.brakeOff(r)
				st1 := r.d.State(deskP)
				if st1.Locked || !st1.BrakeOff || st1.LockGen == 0 || !st1.LockedAt.Equal(t1) || st1.BrakeOffBy != kind.offBy {
					t.Fatalf("after the brake-off: %+v", st1)
				}
				r.clk.advance(time.Minute)
				t2 := r.clk.now()
				kind.lock(r, conn)
				st2 := r.d.State(deskP)
				if !st2.Locked || !st2.BrakeOff || st2.LockedBy != kind.by || !st2.LockedAt.Equal(t2) {
					t.Fatalf("after the lock: %+v", st2)
				}
				if st2.LockGen == st1.LockGen {
					t.Fatal("a lock of a desk without its brake kept the instance")
				}
				ev, h := r.mark()
				wantErr(t, r.d.UnlockAt(deskP, st1.LockGen), ErrLockChanged)
				r.noneSince(ev, h)
				if st := r.d.State(deskP); !st.Locked || !st.BrakeOff || st.LockGen != st2.LockGen {
					t.Fatalf("the old card lifted something: %+v", st)
				}
				wantErr(t, r.d.UnlockAt(deskP, st2.LockGen), nil)
				if st := r.d.State(deskP); st.Locked || st.BrakeOff || !st.LockedAt.IsZero() {
					t.Fatalf("after the unlock: %+v", st)
				}
			})
		}
	})

	// LockedAt is the clock reading that began the instance, and no later
	// lock or brake-off moves it.
	n4("LockedAtNamesTheInstance", func(t *testing.T) {
		r := newRig(t)
		if st := r.d.State(deskP); !st.LockedAt.IsZero() || st.BrakeOffBy != "" {
			t.Fatalf("a new desk: %+v", st)
		}
		t1 := r.clk.now()
		wantErr(t, r.d.LockFromSeat(deskP), nil)
		g1 := r.d.State(deskP).LockGen
		r.clk.advance(time.Minute)
		wantErr(t, r.d.LockFromConsole(deskP, r.connect(deskP)), nil)
		r.clk.advance(time.Minute)
		wantErr(t, r.d.BrakeOffFromSeat(deskP), nil)
		st := r.d.State(deskP)
		if st.LockGen != g1 || !st.LockedAt.Equal(t1) || st.LockedBy != "seat" || !st.Locked || !st.BrakeOff {
			t.Fatalf("a second lock and a brake-off moved the instance: %+v", st)
		}
		wantErr(t, r.d.Unlock(deskP), nil)
		if st := r.d.State(deskP); !st.LockedAt.IsZero() || st.LockedBy != "" || st.BrakeOffBy != "" {
			t.Fatalf("after the unlock: %+v", st)
		}
		r.clk.advance(time.Minute)
		t4 := r.clk.now()
		wantErr(t, r.d.BrakeOff(deskP), nil)
		st = r.d.State(deskP)
		if st.Locked || !st.BrakeOff || !st.LockedAt.Equal(t4) || st.LockGen == g1 {
			t.Fatalf("a brake-off alone: %+v", st)
		}
	})

	// The seat's brake-off names itself; root's does not; the first names it.
	n4("BrakeOffFromSeatNamed", func(t *testing.T) {
		r := newRig(t)
		ev, _ := r.mark()
		wantErr(t, r.d.BrakeOffFromSeat(deskP), nil)
		st := r.d.State(deskP)
		if !st.BrakeOff || st.BrakeOffBy != "seat" || st.LockGen == 0 {
			t.Fatalf("state: %+v", st)
		}
		got := r.events()[ev:]
		if len(got) != 1 || got[0].Kind != EventBrakeOff || got[0].Principal != deskP || got[0].Reason != "" {
			t.Fatalf("events: %+v", got)
		}
		// A later brake-off, root's, does not rewrite the name, and is not
		// news.
		wantErr(t, r.d.BrakeOff(deskP), nil)
		wantErr(t, r.d.BrakeOffFromSeat(deskP), nil)
		if st := r.d.State(deskP); st.BrakeOffBy != "seat" {
			t.Fatalf("the name was rewritten: %+v", st)
		}
		if n := countKind(r, EventBrakeOff); n != 1 {
			t.Fatalf("%d brake-off events", n)
		}
		// After the unlock the first brake-off names it again: root's stays
		// unnamed even when the seat's follows.
		wantErr(t, r.d.Unlock(deskP), nil)
		if st := r.d.State(deskP); st.BrakeOffBy != "" {
			t.Fatalf("after the unlock: %+v", st)
		}
		wantErr(t, r.d.BrakeOff(deskP), nil)
		wantErr(t, r.d.BrakeOffFromSeat(deskP), nil)
		if st := r.d.State(deskP); !st.BrakeOff || st.BrakeOffBy != "" {
			t.Fatalf("root's brake-off was named: %+v", st)
		}
		if n := countKind(r, EventBrakeOff); n != 2 {
			t.Fatalf("%d brake-off events", n)
		}
	})
}
