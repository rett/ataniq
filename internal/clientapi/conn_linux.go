package clientapi

import (
	"context"
	"crypto/rand"
	"net"
	"sync"
)

// connState is what the server keeps for one admitted managed connection. The
// context of every call carries it, so that code on the request path reaches
// the connection it runs for.
type connState struct {
	id     ConnID
	conn   net.Conn
	cancel context.CancelFunc

	mu        sync.Mutex
	principal Principal
	bound     bool
	reason    CloseReason
}

type connStateKey struct{}

// connStateFrom returns the state of the connection ctx belongs to; nil for a
// context that did not come from [ManagedServer.ServeConn].
func connStateFrom(ctx context.Context) *connState {
	cs, _ := ctx.Value(connStateKey{}).(*connState)
	return cs
}

// newConnID draws a connection ID. A failure of the system's random source is
// fatal to the process, as everywhere in the standard library.
func newConnID() ConnID {
	var id ConnID
	for id.IsZero() {
		if _, err := rand.Read(id[:]); err != nil {
			panic("clientapi: no random bytes for a connection ID")
		}
	}
	return id
}

// bind records the principal of the connection on the first call and reports
// whether p is that principal. A connection belongs to one principal for its
// whole life: a later proof for another is refused.
func (c *connState) bind(p Principal) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.bound {
		c.principal, c.bound = p, true
		return true
	}
	return c.principal == p
}

// bound returns the principal of the connection, when one was proved.
func (c *connState) boundPrincipal() (Principal, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.principal, c.bound
}

// setReason records why the connection ends; the first reason stays.
func (c *connState) setReason(r CloseReason) {
	c.mu.Lock()
	if c.reason == "" {
		c.reason = r
	}
	c.mu.Unlock()
}

// closeNow ends the connection for reason r: its context ends and the stream
// closes, which ends the goroutine that serves it.
func (c *connState) closeNow(r CloseReason) {
	c.setReason(r)
	c.cancel()
	c.conn.Close()
}

// finalReason returns the recorded reason, or the default for a connection
// that ended without one.
func (c *connState) finalReason(ctx context.Context) CloseReason {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.reason == "" {
		if ctx.Err() != nil {
			return CloseShutdown
		}
		return CloseEnded
	}
	return c.reason
}
