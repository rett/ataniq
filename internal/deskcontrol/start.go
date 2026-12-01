package deskcontrol

import "slices"

// StartRequest is the part of "lead.start-request" that this package decides
// (N4 2.6, 2.7): the connection is the live control connection of p and is not
// locked, a window is open on it at epoch, the window holds the target at the
// launch ID ref names and the directory shows it, the window allows start,
// and no start request for the target passed in the last
// [Limits].StartRequestSpacing, across every principal of the desk.
//
// A pass spends the spacing and nothing else: it does not move the idle
// deadline, writes no record and reports no event. One outstanding start card
// per home and the start grant belong to the card lifecycle, not to this
// package. A refusal spends nothing and counts toward the close of the window
// by the rule of [Desk.Admit].
func (d *Desk) StartRequest(p Principal, conn ConnID, epoch uint64, ref TargetRef) error {
	d.lock()
	defer d.unlock()
	ps := d.pr[p]
	if ps != nil {
		d.expire(ps)
	}
	if epoch == 0 || !validID(string(ref.Target), false) || !validID(string(ref.Launch), true) {
		return d.refuse(ps, conn, ErrBadRequest)
	}
	switch {
	case ps != nil && ps.locked:
		return ErrLocked
	case ps == nil || ps.conn == nil || ps.conn.id != conn:
		return ErrNoConnection
	}
	w := ps.window
	if w == nil || w.conn != conn || w.epoch != epoch {
		return d.refuse(ps, conn, ErrNoWindow)
	}
	if held := w.holds(ref.Target); held == nil || held.Launch != ref.Launch {
		return d.refuse(ps, conn, ErrTargetNotHeld)
	}
	if cur, ok := d.dir.Launch(p, ref.Target); !ok || cur != ref.Launch {
		return d.refuse(ps, conn, ErrTargetNotHeld)
	}
	if !slices.Contains(w.ops, OpStart) {
		return d.refuse(ps, conn, ErrOpNotAllowed)
	}
	now := d.now()
	if d.soon(d.startLast, ref.Target, now, d.lim.StartRequestSpacing) {
		return d.refuse(ps, conn, ErrRate)
	}
	d.startLast[ref.Target] = now
	return nil
}
