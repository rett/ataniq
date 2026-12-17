package deskcontrol

import (
	"errors"
	"slices"
	"time"

	"ataniq/internal/approval/controlcard"
)

// Restriction carries only the evidence needed to reconstruct a limit.
// Kind denotes a desk event, Op an admission. Neither can install a window,
// pending request, connection, command authorization or credential.
type Restriction struct {
	// Line is the source journal line. Age is a proven lower bound on
	// elapsed time since spending (for windows, since possible start use).
	// Zero charges the full interval when there is no timing proof.
	Line      uint64
	Age       time.Duration
	Principal Principal
	At        time.Time
	Kind      EventKind
	Actor     string
	Op        Op
	Target    Target
}

// restore runs only while constructing a new desk. Replay is ordered by
// run and desk sequence. The pin supplies monotonic ages independently
// of wall time and disk order.
func (d *Desk) restore(r Restriction, now time.Time) error {
	if r.Age < 0 || !validPrincipal(r.Principal) || r.At.IsZero() || r.At.After(now) ||
		(r.Kind == "") == (r.Op == "") {
		return errors.New("deskcontrol: invalid recovery evidence")
	}
	ps := d.state(r.Principal)
	spent := now.Add(-r.Age)
	if r.Op != "" && !validTarget(r.Target) {
		return ErrBadRequest
	}
	switch r.Kind {
	case EventLocked:
		if r.Actor != controlcard.LockedBySeat && r.Actor != controlcard.LockedByConsole {
			return ErrBadRequest
		}
		if !ps.locked {
			ps.lockGen++
			ps.locked, ps.lockedAt, ps.lockedBy = true, r.At, r.Actor
		}
	case EventBrakeOff:
		if ps.brakeOff || r.Actor != "" && r.Actor != controlcard.LockedBySeat {
			return ErrBadRequest
		}
		if !ps.locked {
			ps.lockGen++
			ps.lockedAt = r.At
		}
		ps.brakeOff, ps.brakeOffBy = true, r.Actor
	case EventUnlocked:
		if (!ps.locked && !ps.brakeOff) || (r.Actor != "root" && r.Actor != controlcard.LockedBySeat) {
			return ErrBadRequest
		}
		ps.locked, ps.lockedBy, ps.brakeOff = false, "", false
		ps.lockedAt, ps.brakeOffBy = time.Time{}, ""
	case EventRequested:
		if ps.locked {
			return ErrLocked
		}
		ps.requests = charge(ps.requests, spent, now.Add(-time.Hour), d.lim.RequestsPerHour)
	case EventOpened, EventRenewed:
		if ps.locked {
			return ErrLocked
		}
		if until := spent.Add(d.lim.StartRequestSpacing); until.After(d.startResume) {
			d.startResume = until
		}
	case "":
		if ps.locked && r.Op != OpBrakeStop {
			return ErrLocked
		}
		switch r.Op {
		case OpBrakeStop:
			if ps.brakeOff {
				return ErrBrakeOff
			}
			ps.brakes = charge(ps.brakes, spent, now.Add(-time.Hour), d.lim.BrakePerHour)
			latest(ps.brakeLast, r.Target, spent)
		case OpStop:
			ps.stops = charge(ps.stops, spent, now.Add(-time.Minute), d.lim.StopsPerMinute)
		case OpInterrupt:
			latest(d.interruptLast, r.Target, spent)
		case OpStart:
			latest(d.startLast, r.Target, spent)
		case OpSend:
		default:
			return ErrBadRequest
		}
	default:
		return ErrBadRequest
	}
	return nil
}

// Desk sequence and append order can differ. Retain the newest spends
// in time order so pruning a rolling limit can never discard a newer one.
func charge(times []time.Time, at, cut time.Time, limit int) []time.Time {
	if !at.After(cut) {
		return times
	}
	i, _ := slices.BinarySearchFunc(times, at, time.Time.Compare)
	times = slices.Insert(times, i, at)
	if len(times) > limit {
		return times[1:]
	}
	return times
}

func latest(last map[Target]time.Time, key Target, at time.Time) {
	if at.After(last[key]) {
		last[key] = at
	}
}
