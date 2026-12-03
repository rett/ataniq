package leaddaemon

import (
	"slices"
	"testing"
	"time"

	"ataniq/internal/approval/controlcard"
	"ataniq/internal/approval/ownerwire"
	"ataniq/internal/approval/record"
	"ataniq/internal/deskcontrol"
)

// The tests of the unlock card's lock (controlgate_linux.go): the card names
// the lock the desk holds, read from the desk in one step, and the service
// keeps no lock record of its own, so an event that reaches it late acts on
// the desk as it is.

// holdEvents makes the desk's events wait instead of reaching the service;
// held returns what came since. A test delivers them with Observe, in the
// order it chooses.
func (r *cgRig) holdEvents() (held func() []deskcontrol.Event) {
	r.t.Helper()
	var mu = &r.mu
	mu.Lock()
	start := len(r.deskEvs)
	r.fanout = func(deskcontrol.Event) {}
	mu.Unlock()
	return func() []deskcontrol.Event {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(r.deskEvs[start:])
	}
}

// hearEvents makes the desk's events reach the service again.
func (r *cgRig) hearEvents() {
	r.mu.Lock()
	r.fanout = nil
	r.mu.Unlock()
}

// unlockCardOf shows an unlock card and returns its unlock member.
func (r *cgRig) unlockCardOf(id string) controlcard.Unlock {
	r.t.Helper()
	shown, code := r.show(id)
	if code != "" {
		r.t.Fatalf("show %s: %s", id, code)
	}
	card, err := controlcard.Decode(shown.Card)
	if err != nil || card.Unlock == nil {
		r.t.Fatalf("card %+v %v", card, err)
	}
	return *card.Unlock
}

func init() {
	// A console lock that follows the seat's brake-off is a new lock: the
	// card of the brake-off is withdrawn, and the new unlock card names the
	// console and the time of the lock.
	cgCase("ConsoleLockAfterBrakeOffNamed", func(t *testing.T) {
		r := newCGRig(t)
		r.seatUp()
		conn, _ := r.connect(cgOwner)
		t1 := r.clk.now()
		if _, code := r.act(ownerwire.ControlActBrakeOff, cgOwner, 0); code != "" {
			t.Fatal(code)
		}
		a, code := r.act(ownerwire.ControlActUnlock, cgOwner, 0)
		if code != "" {
			t.Fatal(code)
		}
		if u := r.unlockCardOf(a); u.LockedBy != controlcard.LockedBySeat || u.LockedAt != record.FormatTime(t1) {
			t.Fatalf("the brake-off's card: %+v", u)
		}
		r.clk.advance(time.Minute)
		t2 := r.clk.now()
		if err := r.desk.LockFromConsole(cgOwner, conn); err != nil {
			t.Fatal(err)
		}
		if got := r.showState(a); got != "withdrawn" {
			t.Fatalf("the brake-off's card after the lock is %s", got)
		}
		b, code := r.act(ownerwire.ControlActUnlock, cgOwner, 0)
		if code != "" || b == a {
			t.Fatalf("the unlock card of the lock: %q %s", b, code)
		}
		if u := r.unlockCardOf(b); u.LockedBy != controlcard.LockedByConsole || u.LockedAt != record.FormatTime(t2) {
			t.Fatalf("the lock's card: %+v", u)
		}
		if out, code := r.decideCard(b, "approve"); code != "" || out.State != "approved" {
			t.Fatalf("approve: %+v %s", out, code)
		}
		if st := r.desk.State(cgOwner); st.Locked || st.BrakeOff {
			t.Fatalf("the desk is not unlocked, or its brake is not back: %+v", st)
		}
	})

	// A card raised for the brake-off alone lifts nothing of a lock that
	// came after it, whether or not the service heard of the lock.
	cgCase("BrakeOffCardCannotLiftLock", func(t *testing.T) {
		raise := func(t *testing.T) (*cgRig, deskcontrol.ConnID, string, string, ownerwire.SeatControlChallenge) {
			r := newCGRig(t)
			r.seatUp()
			conn, _ := r.connect(cgOwner)
			if _, code := r.act(ownerwire.ControlActBrakeOff, cgOwner, 0); code != "" {
				t.Fatal(code)
			}
			a, code := r.act(ownerwire.ControlActUnlock, cgOwner, 0)
			if code != "" {
				t.Fatal(code)
			}
			d := r.digest(a)
			ch, code := r.challenge(a, d, "approve")
			if code != "" {
				t.Fatal(code)
			}
			return r, conn, a, d, ch
		}
		// The lock the service does not hear of.
		r, conn, a, d, ch := raise(t)
		r.holdEvents()
		if err := r.desk.LockFromConsole(cgOwner, conn); err != nil {
			t.Fatal(err)
		}
		if got := r.showState(a); got != "pending" {
			t.Fatalf("the card moved without the event: %s", got)
		}
		if _, code := r.decide(ch.ChallengeID, a, d, "approve", cgSign(t, r.phone, ch.Challenge)); code != "approval-void" {
			t.Fatalf("an approval of the brake-off's card after a lock: %s", code)
		}
		if got := r.showState(a); got != "void" {
			t.Fatalf("the card is %s", got)
		}
		if st := r.desk.State(cgOwner); !st.Locked || !st.BrakeOff {
			t.Fatalf("the lock was lifted: %+v", st)
		}
		// The lock the service hears of withdraws the card.
		r2, conn2, a2, d2, ch2 := raise(t)
		if err := r2.desk.LockFromConsole(cgOwner, conn2); err != nil {
			t.Fatal(err)
		}
		if got := r2.showState(a2); got != "withdrawn" {
			t.Fatalf("the card after the lock is %s", got)
		}
		if _, code := r2.decide(ch2.ChallengeID, a2, d2, "approve", cgSign(t, r2.phone, ch2.Challenge)); code != "approval-void" {
			t.Fatalf("an approval of the withdrawn card: %s", code)
		}
		if _, code := r2.challenge(a2, d2, "approve"); code != "approval-void" {
			t.Fatalf("a challenge of the withdrawn card: %s", code)
		}
		if st := r2.desk.State(cgOwner); !st.Locked || !st.BrakeOff {
			t.Fatalf("the lock was lifted: %+v", st)
		}
	})

	// An unlock that reaches the service after the next lock does not delete
	// the newer lock's card or its name: the service reads the desk.
	cgCase("LateUnlockKeepsNewerLock", func(t *testing.T) {
		r := newCGRig(t)
		r.seatUp()
		if _, code := r.act(ownerwire.ControlActLock, cgOwner, 0); code != "" {
			t.Fatal(code)
		}
		a, code := r.act(ownerwire.ControlActUnlock, cgOwner, 0)
		if code != "" {
			t.Fatal(code)
		}
		held := r.holdEvents()
		r.clk.advance(time.Minute)
		t2 := r.clk.now()
		if err := r.desk.Unlock(cgOwner); err != nil {
			t.Fatal(err)
		}
		if err := r.desk.LockFromSeat(cgOwner); err != nil {
			t.Fatal(err)
		}
		evs := held()
		if len(evs) != 2 || evs[0].Kind != deskcontrol.EventUnlocked || evs[1].Kind != deskcontrol.EventLocked || evs[0].Seq >= evs[1].Seq {
			t.Fatalf("events %+v", evs)
		}
		// The newer lock's event first, the unlock's later.
		r.hearEvents()
		r.svc.Observe(evs[1])
		if got := r.showState(a); got != "withdrawn" {
			t.Fatalf("the card of the first lock is %s", got)
		}
		b, code := r.act(ownerwire.ControlActUnlock, cgOwner, 0)
		if code != "" {
			t.Fatalf("an unlock of the newer lock: %s", code)
		}
		if u := r.unlockCardOf(b); u.LockedBy != controlcard.LockedBySeat || u.LockedAt != record.FormatTime(t2) {
			t.Fatalf("the newer lock's card: %+v", u)
		}
		r.svc.Observe(evs[0])
		if got := r.showState(b); got != "pending" {
			t.Fatalf("the late unlock withdrew the newer lock's card: %s", got)
		}
		if out, code := r.decideCard(b, "approve"); code != "" || out.State != "approved" {
			t.Fatalf("approve: %+v %s", out, code)
		}
		if st := r.desk.State(cgOwner); st.Locked || st.BrakeOff {
			t.Fatalf("the newer lock was not lifted: %+v", st)
		}
	})

	// A lock event that reaches the service after the unlock records
	// nothing: the desk is open, the unlock act says so, and the next
	// brake-off is named for what it is.
	cgCase("LateLockAfterUnlock", func(t *testing.T) {
		r := newCGRig(t)
		r.seatUp()
		held := r.holdEvents()
		if err := r.desk.LockFromSeat(cgOwner); err != nil {
			t.Fatal(err)
		}
		r.clk.advance(time.Minute)
		if err := r.desk.Unlock(cgOwner); err != nil {
			t.Fatal(err)
		}
		evs := held()
		if len(evs) != 2 || evs[0].Kind != deskcontrol.EventLocked || evs[1].Kind != deskcontrol.EventUnlocked {
			t.Fatalf("events %+v", evs)
		}
		r.hearEvents()
		r.svc.Observe(evs[1])
		r.svc.Observe(evs[0])
		if id, code := r.act(ownerwire.ControlActUnlock, cgOwner, 0); code != ownerwire.CodeNotLocked || id != "" {
			t.Fatalf("an unlock of an open desk: %q %s", id, code)
		}
		if got := r.pendingIDs(); len(got) != 0 {
			t.Fatalf("cards wait: %v", got)
		}
		r.clk.advance(time.Minute)
		t3 := r.clk.now()
		if _, code := r.act(ownerwire.ControlActBrakeOff, cgOwner, 0); code != "" {
			t.Fatal(code)
		}
		id, code := r.act(ownerwire.ControlActUnlock, cgOwner, 0)
		if code != "" {
			t.Fatal(code)
		}
		if u := r.unlockCardOf(id); u.LockedBy != controlcard.LockedBySeat || u.LockedAt != record.FormatTime(t3) {
			t.Fatalf("the brake-off's card names the old lock: %+v", u)
		}
	})

	// Root's brake-off has no name the card can show (console or seat): the
	// seat's unlock of it is refused, no card is raised, and root unlocks.
	cgCase("UnnamedBrakeOffNoCard", func(t *testing.T) {
		r := newCGRig(t)
		r.seatUp()
		if err := r.desk.BrakeOff(cgOwner); err != nil {
			t.Fatal(err)
		}
		if id, code := r.act(ownerwire.ControlActUnlock, cgOwner, 0); code != "failed" || id != "" {
			t.Fatalf("an unlock of root's brake-off: %q %s", id, code)
		}
		if got := r.pendingIDs(); len(got) != 0 || len(r.cardEvents()) != 0 {
			t.Fatalf("a card was raised: %v %v", got, r.cardEvents())
		}
		// The seat's own brake-off after it does not name it.
		if _, code := r.act(ownerwire.ControlActBrakeOff, cgOwner, 0); code != "" {
			t.Fatal(code)
		}
		if st := r.desk.State(cgOwner); st.BrakeOffBy != "" || !st.BrakeOff {
			t.Fatalf("the seat's brake-off renamed root's: %+v", st)
		}
		if id, code := r.act(ownerwire.ControlActUnlock, cgOwner, 0); code != "failed" || id != "" {
			t.Fatalf("an unlock after the seat's brake-off: %q %s", id, code)
		}
		if len(r.cardEvents()) != 0 {
			t.Fatalf("a card event: %v", r.cardEvents())
		}
		if err := r.desk.Unlock(cgOwner); err != nil {
			t.Fatal(err)
		}
		if st := r.desk.State(cgOwner); st.BrakeOff || st.Locked {
			t.Fatalf("root's unlock: %+v", st)
		}
	})

	// A lock or unlock event makes the service read the desk, which can
	// expire a window and report it back into Observe: Observe must not hold
	// the service's mutex across that read.
	cgCase("LockEventsReadDeskOutsideTheLock", func(t *testing.T) {
		within := func(what string, f func()) {
			t.Helper()
			done := make(chan struct{})
			go func() { defer close(done); f() }()
			select {
			case <-done:
			case <-time.After(10 * time.Second):
				t.Fatalf("%s did not end: a desk call under the service's mutex", what)
			}
		}
		closed := func(r *cgRig) int {
			r.mu.Lock()
			defer r.mu.Unlock()
			n := 0
			for _, e := range r.deskEvs {
				if e.Kind == deskcontrol.EventClosed && e.Principal == cgOwner {
					n++
				}
			}
			return n
		}
		r := newCGRig(t)
		r.seatUp()
		conn, _ := r.openWindow(cgOwner, "tools")
		r.clk.advance(deskcontrol.DefaultIdleTimeout + time.Second)
		within("an unlock event", func() {
			r.svc.Observe(deskcontrol.Event{Kind: deskcontrol.EventUnlocked, Principal: cgOwner})
		})
		if w := r.desk.State(cgOwner).Window; w != nil {
			t.Fatalf("the window is open: %+v", w)
		}
		if n := closed(r); n != 1 {
			t.Fatalf("%d close events", n)
		}
		// A fresh window on the same connection, past its deadline again.
		info := r.request(cgOwner, conn, "tools")
		if _, err := r.desk.Decide(info.ID, true); err != nil {
			t.Fatal(err)
		}
		r.clk.advance(deskcontrol.DefaultIdleTimeout + time.Second)
		within("a lock event", func() {
			r.svc.Observe(deskcontrol.Event{Kind: deskcontrol.EventLocked, Principal: cgOwner, Actor: controlcard.LockedBySeat, Reason: "lock"})
		})
		if w := r.desk.State(cgOwner).Window; w != nil {
			t.Fatalf("the window is open: %+v", w)
		}
		if n := closed(r); n != 2 {
			t.Fatalf("%d close events", n)
		}
	})
}
