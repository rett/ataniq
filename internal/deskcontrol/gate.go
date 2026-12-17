package deskcontrol

import (
	"context"
	"math"
	"time"

	"ataniq/internal/clientapi"
)

// OpenControl is the [clientapi.ControlGate] decision for a new control
// stream. A principal has one control connection. A second one is refused, and
// when the principal has a window open or a request pending, that window is
// closed and that request withdrawn: a second process of the desk's UID
// opening a connection ends what the first one held, and the seat is told
// ([EventSecondConn]). The first connection stays. A locked principal may
// open a control connection: it is the view tier and the brake, and it is how
// the owner gets back in after a lock. A principal with an empty part, or a
// part outside the journal's identifier grammar, is [ErrBadRequest].
func (d *Desk) OpenControl(ctx context.Context, p Principal, id ConnID) error {
	if got, ok := clientapi.ConnFromContext(ctx); !ok || got != id {
		return ErrConnContext
	}
	return d.openControl(p, id)
}

func (d *Desk) openControl(p Principal, id ConnID) error {
	// A principal that the control journal cannot encode never holds a
	// connection: its first event would break the journal.
	if !validPrincipal(p) {
		return ErrBadRequest
	}
	d.lock()
	defer d.unlock()
	ps := d.state(p)
	d.expire(ps)
	if ps.conn != nil {
		reason := "refused"
		switch {
		case ps.window != nil:
			reason = "window-closed"
		case ps.pending != nil:
			reason = "request-withdrawn"
		}
		d.closeWindow(ps, CloseSecondConn)
		d.withdraw(ps, string(CloseSecondConn))
		d.emit(Event{Kind: EventSecondConn, Principal: p, Conn: id, Reason: reason})
		return ErrSecondControl
	}
	ps.conn = &controlConn{id: id, opened: d.now(), views: map[ConnID]struct{}{}, tokens: map[string]TargetRef{}}
	return nil
}

// pruneViewTokens runs under the desk lock on both issue and redemption.
// If elapsed time is unreliable, discard the outstanding grants so they
// cannot become valid again when the clock catches up.
func (c *controlConn) pruneViewTokens(now time.Time) (time.Duration, error) {
	// Sub falls back to wall time if either reading lacks a monotonic
	// component. A fake clock may omit it consistently.
	hasMonotonic := func(t time.Time) bool { return t != t.Round(0) }
	elapsed := now.Sub(c.opened)
	if c.opened.IsZero() || now.IsZero() || hasMonotonic(now) != hasMonotonic(c.opened) ||
		elapsed < 0 || elapsed == math.MaxInt64 {
		clear(c.tokens)
		return 0, errViewClock
	}
	for key := range c.tokens {
		issued, err := viewTokenIssued(key)
		if err != nil || issued < 0 || issued > elapsed {
			clear(c.tokens)
			return 0, errViewClock
		}
		if elapsed-issued >= viewTokenTTL {
			delete(c.tokens, key)
		}
	}
	return elapsed, nil
}

// ResolveView is the [clientapi.ControlGate] decision for a new view stream.
// The token must have been issued by [Desk.IssueView] on the live control
// connection of p; it is used up by the first stream that presents it. The
// view stream's own ID, from the context, is remembered so that a lock ends
// it.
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
	if _, err := ps.conn.pruneViewTokens(d.now()); err != nil {
		return clientapi.ViewGrant{}, ErrUnknownToken
	}
	key, ok := ps.conn.findViewToken(token)
	if !ok {
		return clientapi.ViewGrant{}, ErrUnknownToken
	}
	ref := ps.conn.tokens[key]
	delete(ps.conn.tokens, key)
	ps.conn.views[vid] = struct{}{}
	return clientapi.ViewGrant{Parent: ps.conn.id, Target: string(ref.Target), Launch: string(ref.Launch), GracefulEnd: true}, nil
}

// IssueView returns a view token for one target and launch, bound to the control
// connection conn of p. It is the view tier's "view.open": it needs no
// window. The selected launch must still match the principal's directory.
// One stream consumes a token. Unused tokens expire after 30 seconds.
// A connection holds at most [Limits].MaxViewTokens live tokens.
func (d *Desk) IssueView(p Principal, conn ConnID, ref TargetRef) (string, error) {
	if !validTarget(ref.Target) || !validLaunch(ref.Launch, false) {
		return "", ErrBadRequest
	}
	d.lock()
	defer d.unlock()
	ps := d.pr[p]
	if ps == nil || ps.conn == nil || ps.conn.id != conn {
		return "", ErrNoConnection
	}
	if ps.locked {
		return "", ErrLocked
	}
	if launch, ok := d.dir.Launch(p, ref.Target); !ok || launch != ref.Launch {
		return "", ErrNoTarget
	}
	issued, err := ps.conn.pruneViewTokens(d.now())
	if err != nil {
		return "", err
	}
	if len(ps.conn.tokens) >= d.lim.MaxViewTokens {
		return "", ErrTooManyTokens
	}
	token, err := d.random(16)
	if err != nil {
		return "", err
	}
	if _, exists := ps.conn.findViewToken(token); exists {
		return "", ErrRandomness
	}
	ps.conn.tokens[viewTokenKey(token, issued)] = ref
	return token, nil
}

// OnClose is the OnClose of the managed server's options. When the control
// connection of a principal ends, for any reason, its window closes, a
// request it made is withdrawn, the sends queued under the window are held
// (connection-ended) and the principal has no control connection left. A view
// stream's end only forgets the stream. A connection the package does not
// know (a lock already took it) is ignored.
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
		d.closeWindow(ps, CloseConnection)
		d.withdraw(ps, string(CloseConnection))
		ps.conn = nil
	}
}
