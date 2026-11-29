package deskcontrol

import (
	"context"

	"ataniq/internal/clientapi"
)

// OpenControl is the [clientapi.ControlGate] decision for a new control
// stream. A principal has one control connection. A second one is refused, and
// the seat is told ([EventSecondConn]): a second process of the desk's UID
// opening a connection is something the owner should hear of. The first
// connection stays.
func (d *Desk) OpenControl(ctx context.Context, p Principal, id ConnID) error {
	if got, ok := clientapi.ConnFromContext(ctx); !ok || got != id {
		return ErrConnContext
	}
	return d.openControl(p, id)
}

func (d *Desk) openControl(p Principal, id ConnID) error {
	d.lock()
	defer d.unlock()
	ps := d.state(p)
	if ps.conn != nil {
		d.emit(Event{Kind: EventSecondConn, Principal: p, Conn: id, Reason: "refused"})
		return ErrSecondControl
	}
	ps.conn = &controlConn{id: id, opened: d.now(), views: map[ConnID]struct{}{}, tokens: map[string]Target{}}
	return nil
}

// ResolveView is the [clientapi.ControlGate] decision for a new view stream.
// The token must have been issued by [Desk.IssueView] on the live control
// connection of p; it is used up by the first stream that presents it. The
// view stream's own ID, from the context, is remembered so that [State]
// counts it until it ends.
func (d *Desk) ResolveView(ctx context.Context, p Principal, token string) (clientapi.ViewGrant, error) {
	vid, ok := clientapi.ConnFromContext(ctx)
	if !ok {
		return clientapi.ViewGrant{}, ErrConnContext
	}
	return d.resolveView(p, vid, token)
}

func (d *Desk) resolveView(p Principal, vid ConnID, token string) (clientapi.ViewGrant, error) {
	d.lock()
	defer d.unlock()
	ps := d.pr[p]
	if ps == nil || ps.conn == nil {
		return clientapi.ViewGrant{}, ErrUnknownToken
	}
	target, ok := ps.conn.tokens[token]
	if !ok {
		return clientapi.ViewGrant{}, ErrUnknownToken
	}
	delete(ps.conn.tokens, token)
	ps.conn.views[vid] = struct{}{}
	return clientapi.ViewGrant{Parent: ps.conn.id, Target: string(target)}, nil
}

// IssueView returns a view token for one target, bound to the control
// connection conn of p. It is the view tier's "view.open": it needs only
// a live control connection and a target that is a current row of the
// principal's directory. A token is used up by one view stream. A
// connection holds at most [Limits].MaxViewTokens tokens that no stream has
// used.
func (d *Desk) IssueView(p Principal, conn ConnID, t Target) (string, error) {
	if !validID(string(t), false) {
		return "", ErrBadRequest
	}
	d.lock()
	defer d.unlock()
	ps := d.pr[p]
	if ps == nil || ps.conn == nil || ps.conn.id != conn {
		return "", ErrNoConnection
	}
	if _, ok := d.dir.Launch(p, t); !ok {
		return "", ErrNoTarget
	}
	if len(ps.conn.tokens) >= d.lim.MaxViewTokens {
		return "", ErrTooManyTokens
	}
	token, err := d.random(16)
	if err != nil {
		return "", err
	}
	ps.conn.tokens[token] = t
	return token, nil
}

// OnClose is the OnClose of the managed server's options. When the control
// connection of a principal ends, for any reason, the principal has no
// control connection left, and with it go the view tokens it had not yet
// used. A view stream's end only forgets the stream. A connection the package
// does not know is ignored.
func (d *Desk) OnClose(p Principal, id ConnID, kind string, _ clientapi.CloseReason) {
	d.lock()
	defer d.unlock()
	ps := d.pr[p]
	if ps == nil || ps.conn == nil {
		return
	}
	switch kind {
	case clientapi.KindViewStream:
		delete(ps.conn.views, id)
	case clientapi.KindControl:
		if ps.conn.id != id {
			return
		}
		ps.conn = nil
	}
}
