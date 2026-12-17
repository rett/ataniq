package deskcontrol

import (
	"errors"
	"sync"
	"time"

	"ataniq/internal/approval/controlcard"
)

// ErrRevocationUnrecorded means the restriction took effect immediately
// but its durability cannot be confirmed.
var ErrRevocationUnrecorded = errors.New("deskcontrol: restriction applied, journal unavailable")

// BrakeGrant is what the brake may stop: the target and the exact launch ID
// the directory records for it now. The stop goes to that launch ID through
// the lifecycle, never through launch admission.
type BrakeGrant struct {
	Target Target
	Launch LaunchID
}

// LockFromConsole is "desk.lock" from the live control connection conn.
func (d *Desk) LockFromConsole(p Principal, conn ConnID) error {
	return d.LockFromConsoleWithReply(p, conn, nil)
}

// LockFromConsoleWithReply revokes the parent and ends its views immediately.
// A live request loop may take responsibility for ending its own transport
// after its final, bounded receipt write. Otherwise the desk ends it here.
func (d *Desk) LockFromConsoleWithReply(p Principal, conn ConnID, endAfterReply func() bool) error {
	d.lock()
	defer d.unlock()
	ps := d.pr[p]
	if ps == nil || ps.conn == nil || ps.conn.id != conn {
		return ErrNoConnection
	}
	return d.lockDesk(ps, controlcard.LockedByConsole, endAfterReply)
}

// LockFromSeat is "lock this desk" from the seat. It needs no connection: the
// owner uses it to remove a first session he did not know of. A principal
// that the control journal cannot encode is [ErrBadRequest], before any record
// of it is made or any event is emitted.
func (d *Desk) LockFromSeat(p Principal) error {
	if !validPrincipal(p) {
		return ErrBadRequest
	}
	d.lock()
	defer d.unlock()
	return d.lockDesk(d.state(p), controlcard.LockedBySeat, nil)
}

// lockDesk closes the window, withdraws the request, ends every desk
// connection of the principal, control and view streams, and refuses new
// requests until [Desk.Unlock]. A desk that is already locked keeps the first
// lock's name. The connections are ended after the lock is
// released; the principal's record no longer holds them, so their OnClose
// finds nothing to do.
func (d *Desk) lockDesk(ps *principal, by string, endAfterReply func() bool) error {
	d.expire(ps)
	ev := Event{Kind: EventLocked, Principal: ps.p, Actor: by, Reason: string(CloseLock)}
	if ps.window != nil {
		ev.Epoch, ev.Request = ps.window.epoch, ps.window.request
	}
	if ps.conn != nil {
		ev.Conn = ps.conn.id
	}
	d.closeWindowBy(ps, CloseLock, by)
	d.withdraw(ps, string(CloseLock))
	c := ps.conn
	ps.conn = nil
	if !ps.locked {
		// The first lock says what locked the desk; a later lock, from the
		// desk itself on a new connection or from the seat again, does not
		// rewrite it, so the unlock card names the lock that began it. A
		// desk that was not locked is a new instance, even when its brake
		// was already off: a card raised for the brake-off alone then lifts
		// nothing of this lock.
		ps.lockedBy = by
		ps.lockGen++
		ps.lockedAt = d.now()
	}
	ps.locked = true
	if c != nil {
		// OnClose can no longer mutate this connection's views. End all
		// producers together so a slow reader cannot keep another view
		// alive. Closing the parent first would cut off their final lines.
		d.post(func() {
			var views sync.WaitGroup
			for v := range c.views {
				views.Go(func() { d.endConn(ps.p, v) })
			}
			views.Wait()
			if endAfterReply == nil || !endAfterReply() {
				d.endConn(ps.p, c.id)
			}
		})
	}
	return d.revoke(ev)
}

// revoke records a restriction while still serialized, before any transport
// cleanup or reply. Even a broken journal cannot veto a revocation. The
// managed appender fences restart in that case.
func (d *Desk) revoke(ev Event) error {
	var err error
	ev = d.number(ev)
	if d.appendEvent != nil && d.appendEvent(ev) != nil {
		err = ErrRevocationUnrecorded
	}
	if d.sink != nil {
		d.post(func() { d.sink(ev) })
	}
	return err
}

// Unlock lifts a lock and brings the brake back. It is the effect of root's
// "admin desk unlock" ([Desk.UnlockAt] is an approved unlock card's). It
// returns [ErrNotLocked] for a desk that is neither locked nor without its
// brake, and [ErrBadRequest], before any event, for a principal that the
// control journal cannot encode.
func (d *Desk) Unlock(p Principal) error {
	return d.unlockDesk(p, false, 0)
}

// UnlockAt is [Desk.Unlock] of one lock: the lock instance gen that
// [State].LockGen gave when the unlock card was raised. It is the effect of
// an approved unlock card on the seat. When the desk was unlocked since and
// is locked again, or lost its brake again, or was locked since the card was
// raised for its brake-off alone, it lifts nothing and returns
// [ErrLockChanged]: an approval lifts the lock it was raised for and no later
// one. The check and the unlock are one step under the mutex.
func (d *Desk) UnlockAt(p Principal, gen uint64) error {
	return d.unlockDesk(p, true, gen)
}

func (d *Desk) unlockDesk(p Principal, check bool, gen uint64) error {
	if !validPrincipal(p) {
		return ErrBadRequest
	}
	d.lock()
	defer d.unlock()
	ps := d.pr[p]
	if ps == nil || (!ps.locked && !ps.brakeOff) {
		return ErrNotLocked
	}
	if check && ps.lockGen != gen {
		return ErrLockChanged
	}
	by := "root"
	if check {
		by = controlcard.LockedBySeat
	}
	if err := d.commitDecision(Event{Kind: EventUnlocked, Principal: p, Reason: by}); err != nil {
		return ErrJournal
	}
	ps.locked, ps.lockedBy, ps.brakeOff, ps.brakeUnrecorded = false, "", false, false
	ps.lockedAt, ps.brakeOffBy = time.Time{}, ""
	return nil
}

// BrakeOff switches the brake off for the desk, as root's "admin desk
// brake-off" does: the switch is unnamed, [State].BrakeOffBy stays empty.
// Nothing else changes: it only reduces what the desk can do. The brake comes
// back with [Desk.Unlock]. A desk that was not locked is under a new lock
// instance from then on. A principal that the control journal cannot encode
// is [ErrBadRequest], before any record of it is made or any event is
// emitted.
func (d *Desk) BrakeOff(p Principal) error {
	return d.brakeOff(p, "")
}

// BrakeOffFromSeat is [Desk.BrakeOff] as "brake off for this desk" on the
// seat: the same effect and the same event, with the seat as the name that
// [State].BrakeOffBy gives, so an unlock card can say who switched the brake
// off. The first brake-off names it; a later one, from either, does not
// rewrite it until the unlock.
func (d *Desk) BrakeOffFromSeat(p Principal) error {
	return d.brakeOff(p, controlcard.LockedBySeat)
}

func (d *Desk) brakeOff(p Principal, by string) error {
	if !validPrincipal(p) {
		return ErrBadRequest
	}
	d.lock()
	defer d.unlock()
	ps := d.state(p)
	if !ps.brakeOff {
		if !ps.locked {
			ps.lockGen++
			ps.lockedAt = d.now()
		}
		ps.brakeOff = true
		ps.brakeOffBy = by
		ps.brakeUnrecorded = d.revoke(Event{Kind: EventBrakeOff, Principal: p, Actor: by}) != nil
	}
	if ps.brakeUnrecorded {
		return ErrRevocationUnrecorded
	}
	return nil
}

// Brake takes "lead.brake-stop" from the live control connection conn: the
// view tier's one stop, which needs no window and works while the desk is
// locked. It refuses, spending nothing, when the brake is off, the target is
// not a current directory row that has a launch, the principal has used
// [Limits].BrakePerHour in the last hour, or the target was braked within
// [Limits].BrakePerTarget. A grant counts against both limits.
func (d *Desk) Brake(p Principal, conn ConnID, t Target) (BrakeGrant, error) {
	return d.brake(p, conn, t, "", nil)
}

func (d *Desk) brake(p Principal, conn ConnID, t Target, exact LaunchID, admit func() error) (BrakeGrant, error) {
	if !validTarget(t) {
		return BrakeGrant{}, ErrBadRequest
	}
	d.lock()
	defer d.unlock()
	ps := d.pr[p]
	if ps == nil || ps.conn == nil || ps.conn.id != conn {
		return BrakeGrant{}, ErrNoConnection
	}
	if ps.brakeOff {
		return BrakeGrant{}, ErrBrakeOff
	}
	launch, ok := d.dir.Launch(p, t)
	if !ok || !validLaunch(launch, false) || (exact != "" && launch != exact) {
		return BrakeGrant{}, ErrNoTarget
	}
	now := d.now()
	ps.brakes = pruneBefore(ps.brakes, now.Add(-time.Hour))
	for k, at := range ps.brakeLast {
		if now.Sub(at) >= d.lim.BrakePerTarget {
			delete(ps.brakeLast, k)
		}
	}
	if len(ps.brakes) >= d.lim.BrakePerHour {
		return BrakeGrant{}, ErrRate
	}
	if _, soon := ps.brakeLast[t]; soon {
		return BrakeGrant{}, ErrRate
	}
	if admit != nil {
		if err := admit(); err != nil {
			return BrakeGrant{}, err
		}
	}
	ps.brakes = append(ps.brakes, now)
	ps.brakeLast[t] = now
	d.emit(Event{Kind: EventBrake, Principal: p, Conn: conn, Target: t, Launch: launch})
	return BrakeGrant{Target: t, Launch: launch}, nil
}
