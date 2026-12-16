package deskcontrol

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
)

func sameIDs(got, want []ConnID) bool {
	cmp := func(a, b ConnID) int { return slices.Compare(a[:], b[:]) }
	slices.SortFunc(got, cmp)
	slices.SortFunc(want, cmp)
	return slices.Equal(got, want)
}

func init() {
	n4("LockEndsAllConns", func(t *testing.T) {
		for name, lock := range map[string]func(*rig, ConnID){
			"console": func(r *rig, c ConnID) { wantErr(t, r.d.LockFromConsole(deskP, c), nil) },
			"seat":    func(r *rig, _ ConnID) { r.d.LockFromSeat(deskP) },
		} {
			t.Run(name, func(t *testing.T) {
				r := newRig(t)
				r.rows.set(deskP, "a", "L1")
				conn := r.connect(deskP)
				other := r.connect(otherP)
				w := r.window(deskP, conn, ref("a", "L1"))
				var views []ConnID
				for i := range 2 {
					token, err := r.d.IssueView(deskP, conn, ref("a", "L1"))
					if err != nil {
						t.Fatal(err)
					}
					v := ConnID{0xA0 + byte(i)}
					if _, err := r.d.resolveView(deskP, v, token); err != nil {
						t.Fatal(err)
					}
					views = append(views, v)
				}
				if _, err := r.d.RenewRequest(deskP, conn, RenewRequest{Nonce: nonce}); err != nil {
					t.Fatal(err)
				}
				lock(r, conn)
				if got := r.endedList(); !sameIDs(got, append([]ConnID{conn}, views...)) {
					t.Fatalf("connections ended: %v", got)
				}
				st := r.d.State(deskP)
				if !st.Locked || st.HasConn || st.Views != 0 || st.Window != nil || st.Pending != nil || st.LastClosed.Reason != CloseLock {
					t.Fatalf("state: %+v", st)
				}
				if got := r.holdList(); len(got) != 1 || got[0] != (hold{deskP, w.Epoch, "", HoldWindowClosed}) {
					t.Fatalf("holds: %+v", got)
				}
				// The streams' own OnClose, which comes later, finds nothing to do.
				ev, h := r.mark()
				r.d.OnClose(deskP, conn, "control", "shutdown")
				for _, v := range views {
					r.d.OnClose(deskP, v, "view-stream", "parent")
				}
				r.noneSince(ev, h)
				// Nothing of another principal moved.
				if st := r.d.State(otherP); st.Locked || !st.HasConn || st.Conn != other {
					t.Fatalf("the other principal: %+v", st)
				}
				last := r.events()[len(r.events())-1]
				if last.Kind != EventLocked || last.Principal != deskP {
					t.Fatalf("last event %+v", last)
				}
			})
		}
		r := newRig(t)
		wantErr(t, r.d.LockFromConsole(deskP, ConnID{1}), ErrNoConnection)
		conn := r.connect(deskP)
		wantErr(t, r.d.LockFromConsole(deskP, ConnID{2}), ErrNoConnection)
		wantErr(t, r.d.LockFromConsole(otherP, conn), ErrNoConnection)
	})

	n4("LockKeepsTheFirstLocker", func(t *testing.T) {
		for name, order := range map[string][2]string{"seat first": {"seat", "console"}, "console first": {"console", "seat"}} {
			t.Run(name, func(t *testing.T) {
				r := newRig(t)
				lock := func(by string) {
					t.Helper()
					if by == "seat" {
						r.d.LockFromSeat(deskP)
						return
					}
					// A locked desk may open a new control connection, and
					// the desk itself locks again on it.
					wantErr(t, r.d.LockFromConsole(deskP, r.connect(deskP)), nil)
				}
				lock(order[0])
				lock(order[1])
				if st := r.d.State(deskP); !st.Locked || st.LockedBy != order[0] {
					t.Fatalf("after %s then %s: Locked=%v LockedBy=%q", order[0], order[1], st.Locked, st.LockedBy)
				}
				// An unlock clears it, and the next lock names its own cause.
				wantErr(t, r.d.Unlock(deskP), nil)
				lock(order[1])
				if st := r.d.State(deskP); !st.Locked || st.LockedBy != order[1] {
					t.Fatalf("a lock after the unlock: Locked=%v LockedBy=%q", st.Locked, st.LockedBy)
				}
			})
		}
	})

	n4("LockRefusesNew", func(t *testing.T) {
		r := newRig(t)
		r.rows.set(deskP, "a", "L1")
		conn := r.connect(deskP)
		q := WindowRequest{Targets: []TargetRef{ref("a", "L1")}, Ops: []Op{OpStop}, Nonce: nonce}
		pending, err := r.d.Request(deskP, conn, q)
		if err != nil {
			t.Fatal(err)
		}
		r.d.LockFromSeat(deskP)
		// What waited for a decision is gone, and a decision on it is void.
		_, err = r.d.Decide(pending.ID, true)
		wantErr(t, err, ErrVoid)
		// The owner can reconnect; the desk is still locked: no request, from
		// any connection, until it is unlocked.
		conn2 := r.connect(deskP)
		_, err = r.d.Request(deskP, conn2, q)
		wantErr(t, err, ErrLocked)
		if st := r.d.State(deskP); !st.Locked || st.LockedBy != "seat" || st.Pending != nil {
			t.Fatalf("state: %+v", st)
		}
		// A request that was pending at the moment of the lock cannot be
		// decided later either, even by an approval that arrives after unlock.
		wantErr(t, r.d.Unlock(deskP), nil)
		_, err = r.d.Decide(pending.ID, true)
		wantErr(t, err, ErrVoid)
		if _, err := r.d.Request(deskP, conn2, q); err != nil {
			t.Fatalf("after unlock: %v", err)
		}
		wantErr(t, r.d.Unlock(deskP), ErrNotLocked)
	})

	n4("BrakeWithoutWindow", func(t *testing.T) {
		r := newRig(t)
		r.rows.set(deskP, "a", "L1")
		r.rows.set(deskP, "never", "")
		conn := r.connect(deskP)
		got, err := r.d.Brake(deskP, conn, "a")
		if err != nil || got != (BrakeGrant{"a", "L1"}) {
			t.Fatalf("Brake: %+v %v", got, err)
		}
		last := r.events()[len(r.events())-1]
		if last.Kind != EventBrake || last.Target != "a" || last.Launch != "L1" {
			t.Fatalf("event %+v", last)
		}
		// The brake is the view tier's: it asks for no window, and it neither
		// opens nor changes one.
		if st := r.d.State(deskP); st.Window != nil || st.Pending != nil {
			t.Fatalf("state: %+v", st)
		}
		r.clk.advance(time.Minute)
		w := r.window(deskP, conn, ref("a", "L1"))
		r.clk.advance(time.Minute)
		if _, err := r.d.Brake(deskP, conn, "a"); err != nil {
			t.Fatal(err)
		}
		if st := r.d.State(deskP).Window; st == nil || st.Epoch != w.Epoch || st.Effects != 0 || !st.IdleDeadline.Equal(w.IdleDeadline) {
			t.Fatalf("the brake moved the window: %+v", st)
		}
		// It needs a live connection, a target that is a row, with a launch.
		_, err = r.d.Brake(deskP, ConnID{0x77}, "a")
		wantErr(t, err, ErrNoConnection)
		_, err = r.d.Brake(otherP, conn, "a")
		wantErr(t, err, ErrNoConnection)
		_, err = r.d.Brake(deskP, conn, "zz")
		wantErr(t, err, ErrNoTarget)
		_, err = r.d.Brake(deskP, conn, "never")
		wantErr(t, err, ErrNoTarget)
		_, err = r.d.Brake(deskP, conn, "")
		wantErr(t, err, ErrBadRequest)

		// A locked desk still has it: the brake only reduces.
		r.d.LockFromSeat(deskP)
		conn2 := r.connect(deskP)
		r.clk.advance(time.Minute)
		if got, err := r.d.Brake(deskP, conn2, "a"); err != nil || got.Launch != "L1" {
			t.Fatalf("Brake while locked: %+v %v", got, err)
		}
	})

	n4("BrakeRateLimited", func(t *testing.T) {
		r := newRig(t)
		conn := r.connect(deskP)
		names := []Target{"t1", "t2", "t3", "t4", "t5", "t6", "t7"}
		for _, n := range names {
			r.rows.set(deskP, n, "L1")
		}
		// One per target per minute; a refusal spends nothing.
		if _, err := r.d.Brake(deskP, conn, "t1"); err != nil {
			t.Fatal(err)
		}
		for range 10 {
			_, err := r.d.Brake(deskP, conn, "t1")
			wantErr(t, err, ErrRate)
		}
		r.clk.advance(59 * time.Second)
		_, err := r.d.Brake(deskP, conn, "t1")
		wantErr(t, err, ErrRate)
		r.clk.advance(time.Second)
		if _, err := r.d.Brake(deskP, conn, "t1"); err != nil {
			t.Fatalf("a minute later: %v", err)
		}
		// Six per hour per principal: two are spent, four more are allowed.
		for _, n := range names[1:5] {
			if _, err := r.d.Brake(deskP, conn, n); err != nil {
				t.Fatalf("%s: %v", n, err)
			}
		}
		_, err = r.d.Brake(deskP, conn, "t6")
		wantErr(t, err, ErrRate)
		// Another principal has its own budget.
		other := r.connect(otherP)
		r.rows.set(otherP, "o1", "L1")
		if _, err := r.d.Brake(otherP, other, "o1"); err != nil {
			t.Fatal(err)
		}
		// The budget comes back an hour after the first brake.
		r.clk.advance(time.Hour)
		for _, n := range names[:6] {
			if _, err := r.d.Brake(deskP, conn, n); err != nil {
				t.Fatalf("%s after the hour: %v", n, err)
			}
		}
		_, err = r.d.Brake(deskP, conn, "t7")
		wantErr(t, err, ErrRate)
	})

	n4("BrakeOffRefuses", func(t *testing.T) {
		r := newRig(t)
		r.rows.set(deskP, "a", "L1")
		r.rows.set(otherP, "a", "L1")
		conn := r.connect(deskP)
		oconn := r.connect(otherP)
		w := r.window(deskP, conn, ref("a", "L1"))
		r.d.BrakeOff(deskP)
		_, err := r.d.Brake(deskP, conn, "a")
		wantErr(t, err, ErrBrakeOff)
		// Switching the brake off only reduces: the window is untouched, the
		// refusal spent nothing, and another desk keeps its brake.
		if st := r.d.State(deskP); !st.BrakeOff || st.Window == nil || st.Window.Epoch != w.Epoch || st.Locked {
			t.Fatalf("state: %+v", st)
		}
		if _, err := r.d.Brake(otherP, oconn, "a"); err != nil {
			t.Fatal(err)
		}
		// It stays off across a reconnect, and a repeated switch is not news.
		r.d.OnClose(deskP, conn, "control", "ended")
		conn = r.connect(deskP)
		ev, h := r.mark()
		r.d.BrakeOff(deskP)
		r.noneSince(ev, h)
		_, err = r.d.Brake(deskP, conn, "a")
		wantErr(t, err, ErrBrakeOff)
		// Only an unlock brings it back; it needs no lock to have been set.
		wantErr(t, r.d.Unlock(deskP), nil)
		if _, err := r.d.Brake(deskP, conn, "a"); err != nil {
			t.Fatalf("after unlock: %v", err)
		}
		if st := r.d.State(deskP); st.BrakeOff || st.Locked {
			t.Fatalf("state: %+v", st)
		}
		// A lock does not switch the brake off, and an unlock lifts both.
		r.d.LockFromSeat(deskP)
		r.d.BrakeOff(deskP)
		wantErr(t, r.d.Unlock(deskP), nil)
		if st := r.d.State(deskP); st.BrakeOff || st.Locked {
			t.Fatalf("state: %+v", st)
		}
		if !errors.Is(r.d.Unlock(deskP), ErrNotLocked) {
			t.Fatal("a second unlock")
		}
	})

	// The seat's five principal-only entry points write a journaled event
	// from a principal the caller names: one that the journal cannot encode
	// is refused as malformed before any record or event, as the connection
	// and the admission already do.
	n4("SeatEntryPointsRefuseBadPrincipal", func(t *testing.T) {
		bad := map[string]Principal{
			"empty issuer":        {Issuer: "", ClientID: "desk:x"},
			"empty client":        {Issuer: "instance", ClientID: ""},
			"quote in issuer":     {Issuer: `inst"ance`, ClientID: "desk:x"},
			"backslash in client": {Issuer: "instance", ClientID: `desk\x`},
			"space in client":     {Issuer: "instance", ClientID: "desk x"},
			"newline in issuer":   {Issuer: "inst\nance", ClientID: "desk:x"},
			"NUL in client":       {Issuer: "instance", ClientID: "desk\x00x"},
			"non-ASCII issuer":    {Issuer: "instan\u00e7e", ClientID: "desk:x"},
			"long client":         {Issuer: "instance", ClientID: strings.Repeat("c", 257)},
		}
		calls := map[string]func(*Desk, Principal) error{
			"LockFromSeat":     func(d *Desk, p Principal) error { return d.LockFromSeat(p) },
			"BrakeOff":         func(d *Desk, p Principal) error { return d.BrakeOff(p) },
			"BrakeOffFromSeat": func(d *Desk, p Principal) error { return d.BrakeOffFromSeat(p) },
			"Unlock":           func(d *Desk, p Principal) error { return d.Unlock(p) },
			"UnlockAt":         func(d *Desk, p Principal) error { return d.UnlockAt(p, 1) },
		}
		for call, f := range calls {
			for name, p := range bad {
				t.Run(call+"/"+name, func(t *testing.T) {
					r := newRig(t)
					ev, h := r.mark()
					wantErr(t, f(r.d, p), ErrBadRequest)
					r.noneSince(ev, h)
					if st := r.d.State(p); st != (State{}) {
						t.Fatalf("a record was made: %+v", st)
					}
					if got := r.d.seq; got != 0 {
						t.Fatalf("sequence moved to %d", got)
					}
				})
			}
		}
		// A good principal still works through all of them.
		r := newRig(t)
		wantErr(t, r.d.LockFromSeat(deskP), nil)
		wantErr(t, r.d.BrakeOff(deskP), nil)
		wantErr(t, r.d.BrakeOffFromSeat(deskP), nil)
		wantErr(t, r.d.Unlock(deskP), nil)
	})

	// UnlockAt lifts the lock it names and no later one: the lock instance
	// rises when a desk neither locked nor without its brake becomes either,
	// and not while it stays so.
	n4("UnlockAtNamesTheLock", func(t *testing.T) {
		r := newRig(t)
		wantErr(t, r.d.UnlockAt(deskP, 0), ErrNotLocked)
		wantErr(t, r.d.LockFromSeat(deskP), nil)
		first := r.d.State(deskP).LockGen
		// A second lock and a brake off under the same lock keep it.
		wantErr(t, r.d.LockFromSeat(deskP), nil)
		wantErr(t, r.d.BrakeOff(deskP), nil)
		if got := r.d.State(deskP).LockGen; got != first || first == 0 {
			t.Fatalf("the lock moved from %d to %d under one lock", first, got)
		}
		// Lifted another way and set again: the first lock's unlock lifts
		// nothing.
		wantErr(t, r.d.Unlock(deskP), nil)
		wantErr(t, r.d.LockFromSeat(deskP), nil)
		second := r.d.State(deskP).LockGen
		if second == first {
			t.Fatal("a new lock kept the old instance")
		}
		ev, h := r.mark()
		wantErr(t, r.d.UnlockAt(deskP, first), ErrLockChanged)
		r.noneSince(ev, h)
		if st := r.d.State(deskP); !st.Locked {
			t.Fatalf("an earlier lock's unlock lifted the later one: %+v", st)
		}
		wantErr(t, r.d.UnlockAt(deskP, second), nil)
		if st := r.d.State(deskP); st.Locked || st.BrakeOff {
			t.Fatalf("still locked: %+v", st)
		}
		// A brake off alone is a lock instance of its own.
		wantErr(t, r.d.BrakeOff(deskP), nil)
		third := r.d.State(deskP).LockGen
		if third == second {
			t.Fatal("a brake off on an open desk kept the old instance")
		}
		wantErr(t, r.d.UnlockAt(deskP, second), ErrLockChanged)
		wantErr(t, r.d.UnlockAt(deskP, third), nil)
		if st := r.d.State(deskP); st.BrakeOff {
			t.Fatalf("the brake is still off: %+v", st)
		}
	})
}
