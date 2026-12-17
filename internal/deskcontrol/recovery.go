package deskcontrol

import (
	"errors"
	"time"

	"ataniq/internal/approval/controlcard"
)

// Restriction carries only the evidence needed to reconstruct a limit.
// Kind denotes a desk event, Op an admission. Neither can install a window,
// pending request, connection, command authorization or credential.
type Restriction struct {
	Principal Principal
	At        time.Time
	Kind      EventKind
	Actor     string
	Op        Op
	Target    Target
}

// restore runs only while constructing a new desk. Replay is ordered by
// run and desk sequence. Journal timestamps have no monotonic component.
// Charge prior spends at startup (up to each cap) for a full interval so
// that a clock step across a restart can never replenish a budget.
func (d *Desk) restore(r Restriction, now time.Time) error {
	if !validPrincipal(r.Principal) || r.At.IsZero() || r.At.After(now) ||
		(r.Kind == "") == (r.Op == "") {
		return errors.New("deskcontrol: invalid recovery evidence")
	}
	ps := d.state(r.Principal)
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
		if len(ps.requests) < d.lim.RequestsPerHour {
			ps.requests = append(ps.requests, now)
		}
	case EventOpened, EventRenewed:
		if ps.locked {
			return ErrLocked
		}
		// A request for a start can spend spacing at any time under an
		// open window, even if the card never reached admission. There is
		// no durable timestamp for that spend. Wait out one full interval.
		d.startResume = now.Add(d.lim.StartRequestSpacing)
	case "":
		if ps.locked && r.Op != OpBrakeStop {
			return ErrLocked
		}
		switch r.Op {
		case OpBrakeStop:
			if ps.brakeOff {
				return ErrBrakeOff
			}
			if len(ps.brakes) < d.lim.BrakePerHour {
				ps.brakes = append(ps.brakes, now)
			}
			ps.brakeLast[r.Target] = now
		case OpStop:
			if len(ps.stops) < d.lim.StopsPerMinute {
				ps.stops = append(ps.stops, now)
			}
		case OpInterrupt:
			d.interruptLast[r.Target] = now
		case OpStart:
			d.startLast[r.Target] = now
		case OpSend:
		default:
			return ErrBadRequest
		}
	default:
		return ErrBadRequest
	}
	return nil
}
