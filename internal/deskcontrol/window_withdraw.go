package deskcontrol

import (
	"slices"
	"time"
)

func (d *Desk) windowRateLimited(ps *principal) bool {
	cut := d.now().Add(-time.Hour)
	ps.requests = slices.DeleteFunc(ps.requests, func(at time.Time) bool { return !at.After(cut) })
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
	if ps.pending != nil && ps.pending.conn == conn && ps.pending.id == id {
		d.withdraw(ps, "card-unavailable")
	}
}
