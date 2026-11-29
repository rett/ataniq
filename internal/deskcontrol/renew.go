package deskcontrol

// RenewRequest is what the console asks for with "window.renew-request".
type RenewRequest struct {
	// Targets is the list the renewed window would hold; empty keeps the
	// window's own. A target the window holds must be named at the launch the
	// window holds it at.
	Targets []TargetRef
	Nonce   string
}

// RenewRequest takes "window.renew-request" from the connection that holds
// the open window. The renewal is bound to the current window epoch and has a
// fresh short code; it keeps the window's operations and, by default, its
// targets. It replaces a pending request. A closed window, or one on another
// connection, refuses it.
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
	refs := w.targets
	if len(req.Targets) > 0 {
		refs = req.Targets
		for _, r := range refs {
			held := w.holds(r.Target)
			if held != nil && held.Launch != r.Launch {
				return RequestInfo{}, ErrTargetNotHeld
			}
		}
	}
	if !d.current(p, refs) {
		return RequestInfo{}, ErrNoTarget
	}
	r, err := d.newRequest(KindRenew, ps, conn, req.Nonce, refs, w.ops, w.epoch)
	if err != nil {
		return RequestInfo{}, err
	}
	d.raise(ps, r)
	return *d.info(ps, r), nil
}
