package deskcontrol

import "time"

// RenewRequest is what the console asks for with "window.renew-request".
type RenewRequest struct {
	// Targets is the list the renewed window would hold; empty keeps the
	// window's own. A renewal can only narrow the window: every target named
	// must be one the window holds, at the launch the window holds it at.
	Targets []TargetRef
	Nonce   string
}

// RenewRequest takes "window.renew-request" from the connection that holds
// the open window. The renewal is bound to the current window epoch and has a
// fresh short code; it keeps the window's operations and, by default, its
// targets. It replaces a pending request. A closed window, or one on another
// connection, refuses it. A renewal counts against [Limits].RequestsPerHour
// exactly as [Desk.Request] does (a refusal spends nothing), and it may name
// only targets the window already holds, so that it cannot add a lead: a
// target the window does not hold is [ErrNoTarget], and one it holds at
// another launch is [ErrTargetNotHeld]. A break-glass window is never renewed
// ([ErrBreakGlassRenew], nothing spent): root opens a new one after it
// closes.
func (d *Desk) RenewRequest(p Principal, conn ConnID, req RenewRequest) (RequestInfo, error) {
	if !validNonce(req.Nonce) || (len(req.Targets) > 0 && !d.validTargets(req.Targets)) {
		return RequestInfo{}, ErrBadRequest
	}
	d.lock()
	defer d.unlock()
	ps := d.pr[p]
	if ps == nil {
		return RequestInfo{}, ErrNoWindow
	}
	d.expire(ps)
	w := ps.window
	if w == nil || ps.conn == nil || ps.conn.id != conn || w.conn != conn {
		return RequestInfo{}, ErrNoWindow
	}
	if w.breakGlass {
		return RequestInfo{}, ErrBreakGlassRenew
	}
	refs := w.targets
	if len(req.Targets) > 0 {
		refs = req.Targets
		for _, r := range refs {
			held := w.holds(r.Target)
			if held == nil {
				return RequestInfo{}, ErrNoTarget
			}
			if held.Launch != r.Launch {
				return RequestInfo{}, ErrTargetNotHeld
			}
		}
	}
	now := d.now()
	ps.requests = pruneBefore(ps.requests, now.Add(-time.Hour))
	if len(ps.requests) >= d.lim.RequestsPerHour {
		return RequestInfo{}, ErrRate
	}
	if !d.current(p, refs) {
		return RequestInfo{}, ErrNoTarget
	}
	r, err := d.newRequest(KindRenew, ps, conn, req.Nonce, refs, w.ops, w.epoch)
	if err != nil {
		return RequestInfo{}, err
	}
	ps.requests = append(ps.requests, now)
	d.raise(ps, r)
	return *d.info(ps, r), nil
}
