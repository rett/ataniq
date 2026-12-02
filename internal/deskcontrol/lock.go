package deskcontrol

import (
	"time"

	"ataniq/internal/approval/controlcard"
)

// BrakeGrant is what the brake may stop: the target and the exact launch ID
// the directory records for it now. The stop goes to that launch ID through
// the lifecycle, never through launch admission.
type BrakeGrant struct {
	Target Target
	Launch LaunchID
}

// LockFromConsole is "desk.lock" from the live control connection conn.
func (d *Desk) LockFromConsole(p Principal, conn ConnID) error {
	d.lock()
	defer d.unlock()
	ps := d.pr[p]
	if ps == nil || ps.conn == nil || ps.conn.id != conn {
		return ErrNoConnection
	}
	d.lockDesk(ps, controlcard.LockedByConsole)
	return nil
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
	d.lockDesk(d.state(p), controlcard.LockedBySeat)
	return nil
}

// lockDesk closes the window, withdraws the request, ends every desk
// connection of the principal, control and view streams, and refuses new
// requests until [Desk.Unlock]. A desk that is already locked keeps the first
// lock's name. The connections are ended after the lock is
// released; the principal's record no longer holds them, so their OnClose
// finds nothing to do.
func (d *Desk) lockDesk(ps *principal, by string) {
	d.expire(ps)
	d.closeWindow(ps, CloseLock)
	d.withdraw(ps, string(CloseLock))
	var ids []ConnID
	if c := ps.conn; c != nil {
		ids = append(ids, c.id)
		for v := range c.views {
			ids = append(ids, v)
		}
		ps.conn = nil
	}
	if !ps.locked {
		// The first lock says what locked the desk; a later lock, from the
		// desk itself on a new connection or from the seat again, does not
		// rewrite it, so the unlock card names the lock that began it.
		ps.lockedBy = by
		if !ps.brakeOff {
			ps.lockGen++
		}
	}
	ps.locked = true
	d.endConns(ps.p, ids)
	d.emit(Event{Kind: EventLocked, Principal: ps.p, Reason: by})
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
// is locked again, or lost its brake again, it lifts nothing and returns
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
	ps.locked, ps.lockedBy, ps.brakeOff = false, "", false
	d.emit(Event{Kind: EventUnlocked, Principal: p})
	return nil
}

// BrakeOff switches the brake off for the desk, as "brake off for this desk"
// on the seat or root's "admin desk brake-off" does. Nothing else changes: it
// only reduces what the desk can do. The brake comes back with [Desk.Unlock].
// A principal that the control journal cannot encode is [ErrBadRequest],
// before any record of it is made or any event is emitted.
func (d *Desk) BrakeOff(p Principal) error {
	if !validPrincipal(p) {
		return ErrBadRequest
	}
	d.lock()
	defer d.unlock()
	ps := d.state(p)
	if !ps.brakeOff {
		if !ps.locked {
			ps.lockGen++
		}
		ps.brakeOff = true
		d.emit(Event{Kind: EventBrakeOff, Principal: p})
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
	if !ok || !validLaunch(launch, false) {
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
	ps.brakes = append(ps.brakes, now)
	ps.brakeLast[t] = now
	d.emit(Event{Kind: EventBrake, Principal: p, Conn: conn, Target: t, Launch: launch})
	return BrakeGrant{Target: t, Launch: launch}, nil
}
