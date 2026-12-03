package homeclient

import (
	"context"
	"net"
	"time"

	"ataniq/internal/homegate"
)

type bindDeadlineKey struct{}

type bindDeadline struct {
	receipt, grantWall, grantElapsed time.Time
	now                              func() time.Time
}

// WithBindDeadline bounds the writing of a bind frame on the command clock.
// Reading a reply and looking up a possibly delivered bind use the parent
// context. A nil clock uses time.Now.
func WithBindDeadline(ctx context.Context, at time.Time, now func() time.Time) context.Context {
	return WithBindDeadlines(ctx, now, at, at, at)
}

// WithBindDeadlines limits an unsent bind by the receipt deadline and both
// grant deadlines. The serialized grant deadline uses wall time. The other
// deadlines retain their elapsed readings. All three use one clock sample.
func WithBindDeadlines(ctx context.Context, now func() time.Time, receipt, grantWall, grantElapsed time.Time) context.Context {
	if now == nil {
		now = time.Now
	}
	return context.WithValue(ctx, bindDeadlineKey{}, bindDeadline{receipt, grantWall, grantElapsed, now})
}

func (d bindDeadline) remaining() time.Duration {
	now := d.now()
	return min(d.receipt.Sub(now), d.grantWall.Sub(now), d.grantElapsed.Sub(now))
}

// One Bind owns this state across all its connections and retry waits.
type bindWrite struct {
	bindDeadline
	wrote bool
}

func (w *bindWrite) expiredUnsent() bool {
	return w != nil && !w.wrote && w.remaining() <= 0
}

type homeConn struct {
	*homegate.Conn
	wire *bindTransport
}

func (c *homeConn) bindOrLookup(ctx context.Context, body homegate.BindLaunchBody, w *bindWrite) (homegate.Raw, error) {
	if w != nil && w.wrote {
		// A refusal or an empty lookup cannot prove that a bind still in
		// flight was refused. Only a verified record can settle it here.
		reply, err := c.LookupLaunch(ctx, homegate.LookupLaunchRequest{RequestID: body.RequestID})
		if err != nil || len(reply.Records) != 1 {
			return nil, fail(ReasonUnreachable, "lookup did not confirm the bind-launch")
		}
		return reply.Records[0], nil
	}
	c.wire.limit = w
	defer func() { c.wire.limit = nil }()
	return c.BindLaunch(ctx, body)
}

// The client lane serializes all requests on this connection. Bind sets the
// limit only around the gate's synchronous marshal and write of its frame.
type bindTransport struct {
	net.Conn
	requestDeadline time.Time
	limit           *bindWrite
}

func (c *bindTransport) SetWriteDeadline(d time.Time) error {
	c.requestDeadline = d
	return c.Conn.SetWriteDeadline(d)
}

func (c *bindTransport) Write(frame []byte) (int, error) {
	if c.limit == nil {
		return c.Conn.Write(frame)
	}
	// Sample the socket clock first so converting the remaining command
	// time to a socket deadline can only shorten the write window.
	start := time.Now()
	left := c.limit.remaining()
	if left <= 0 {
		return 0, ErrBindDeadline
	}
	d := start.Add(left)
	if !c.requestDeadline.IsZero() && c.requestDeadline.Before(d) {
		d = c.requestDeadline
	}
	if err := c.Conn.SetWriteDeadline(d); err != nil {
		return 0, err
	}
	n, err := homegate.WriteChecked(c.Conn, frame, func() error {
		if c.limit.remaining() <= 0 {
			return ErrBindDeadline
		}
		return nil
	})
	c.limit.wrote = n > 0
	return n, err
}
