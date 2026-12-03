package deskcontrol

import (
	"slices"
	"time"
)

// A request reserves one place in the hourly budget while its seat card
// is being raised. A failed raise refunds only its own reservation.
type windowCharge struct {
	id   RequestID
	conn ConnID
	at   time.Time
}

func (d *Desk) windowRateLimited(ps *principal) bool {
	cut := d.now().Add(-time.Hour)
	ps.requests = slices.DeleteFunc(ps.requests, func(c windowCharge) bool { return !c.at.After(cut) })
	return len(ps.requests) >= d.lim.RequestsPerHour
}

// WithdrawUnraised drops exactly the request whose seat card could not be
// raised. A concurrent replacement or decision wins.
func (d *Desk) WithdrawUnraised(p Principal, conn ConnID, id RequestID) {
	d.lock()
	defer d.unlock()
	ps := d.pr[p]
	if ps == nil {
		return
	}
	ps.requests = slices.DeleteFunc(ps.requests, func(c windowCharge) bool { return c.id == id && c.conn == conn })
	if ps.pending != nil && ps.pending.conn == conn && ps.pending.id == id {
		d.withdraw(ps, "card-unavailable")
	}
}
