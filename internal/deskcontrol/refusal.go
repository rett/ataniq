package deskcontrol

// refuse counts a refusal of a control operation toward the close of the
// window and returns err. It counts only while a window is open on the live
// control connection conn of the principal: a refusal from another connection
// does not count, so another process of the desk's UID cannot close the
// owner's window by failing on purpose. It runs under the mutex, after the
// deadlines were checked.
//
// A refusal spends nothing: it writes no record, remembers no command ID,
// moves no deadline and reports no event. The one thing it can do is close
// the window, through [Desk.closeWindow]: the epoch advances first, the
// queued sends of the epoch are held window-closed, a pending renewal is
// withdrawn and the closed event says [CloseRefusals].
func (d *Desk) refuse(ps *principal, conn ConnID, err error) error {
	if ps == nil || ps.conn == nil || ps.conn.id != conn {
		return err
	}
	w := ps.window
	if w == nil || w.conn != conn {
		return err
	}
	now := d.now()
	w.refusals = append(pruneBefore(w.refusals, now.Add(-d.lim.RefusalSpan)), now)
	if len(w.refusals) >= d.lim.RefusalsToClose {
		d.closeWindow(ps, CloseRefusals)
	}
	return err
}

// NoteRefusal counts one refusal of a control operation that the daemon made
// itself (the launch gate, a target that is not stopped, a card tuple that
// does not match), by the rule of [Desk.Admit]: it counts when a window is
// open on conn, the live control connection of p. [Limits].RefusalsToClose of
// them within [Limits].RefusalSpan close the window with [CloseRefusals],
// in this call. It spends nothing else.
func (d *Desk) NoteRefusal(p Principal, conn ConnID) {
	d.lock()
	defer d.unlock()
	ps := d.pr[p]
	if ps == nil {
		return
	}
	d.expire(ps)
	d.refuse(ps, conn, nil)
}
