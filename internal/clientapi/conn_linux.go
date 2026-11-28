package clientapi

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"net"
	"sync"
	"time"
)

// connState is what the server keeps for one admitted managed connection. The
// context of every call carries it, so that code on the request path reaches
// the connection it runs for.
type connState struct {
	id     ConnID
	m      *ManagedServer
	conn   net.Conn
	cancel context.CancelFunc
	wg     sync.WaitGroup // goroutines of the connection besides its own

	wmu sync.Mutex // serialises writes to conn

	mu        sync.Mutex
	principal Principal
	bound     bool
	reason    CloseReason

	view *ViewStream // set once, before the stream is served, for a view stream

	// Guarded by the server's mutex (ManagedServer.mu).
	kind     string
	ending   bool
	parent   *connState
	children map[*connState]struct{}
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

// write sends one line to the peer under the connection's write lock and the
// server's write timeout.
func (c *connState) write(line []byte) error {
	c.wmu.Lock()
	defer c.wmu.Unlock()
	c.conn.SetWriteDeadline(time.Now().Add(c.m.s.write))
	_, err := c.conn.Write(line)
	return err
}

// ViewStream is the server's end of a view stream, for the [ManagedOptions]
// ServeView callback. It carries frames for one target. The peer can send it
// nothing: any line from the peer ends the stream.
type ViewStream struct {
	cs     *connState
	parent ConnID
	target string
}

// ID returns the view stream's own connection ID.
func (v *ViewStream) ID() ConnID { return v.cs.id }

// Parent returns the ID of the control connection that the stream is a child
// of.
func (v *ViewStream) Parent() ConnID { return v.parent }

// Target returns the one target the stream carries.
func (v *ViewStream) Target() string { return v.target }

// ErrBadFrame is returned by [ViewStream.Send] for a frame that is not one
// line within the response cap.
var ErrBadFrame = errors.New("clientapi: a stream frame must be one line within the response limit")

// Send writes one frame to the peer: the bytes of frame followed by an LF.
// The frame must hold no LF and be within [MaxResponseBytes] with its LF. A
// failed write ends the stream, and Send returns its error; so does a Send
// after the stream ended.
func (v *ViewStream) Send(frame []byte) error {
	if len(frame)+1 > MaxResponseBytes || bytes.IndexByte(frame, '\n') >= 0 {
		return ErrBadFrame
	}
	line := append(append(make([]byte, 0, len(frame)+1), frame...), '\n')
	if err := v.cs.write(line); err != nil {
		v.cs.closeNow(CloseEnded)
		return err
	}
	return nil
}

// admitDesk runs the first frame of a stream of a server that has a gate. It
// reports whether the stream goes on, and as which kind.
func (s *server) admitDesk(ctx context.Context, conn net.Conn, br *bufio.Reader, cs *connState) (kind string, ok bool) {
	conn.SetReadDeadline(time.Now().Add(s.idle))
	line, tooLarge, err := readLine(br, nil, MaxRequestBytes)
	if err != nil {
		s.noteReadError(ctx, cs, err)
		return "", false
	}
	refuse := func(id string, fail *ErrorBody) {
		switch fail.Code {
		case CodeForbidden:
			s.counters.forbidden.Add(1)
		case CodeInvalidRequest:
			s.counters.invalid.Add(1)
		case CodeUnsupportedProtocol, CodeUnsupportedOperation:
			s.counters.unsupported.Add(1)
		}
		cs.write(encodeError(ProtocolV2, id, fail))
	}
	if tooLarge {
		s.counters.tooLarge.Add(1)
		cs.write(encodeError(ProtocolV2, "", &ErrorBody{Code: CodeTooLarge, Message: msgTooLarge}))
		return "", false
	}
	f, isFrame, fail := parseFrame(line)
	switch {
	case fail != nil:
		refuse(f.requestID, fail)
		return "", false
	case !isFrame || f.name != FrameOpen:
		refuse("", &ErrorBody{Code: CodeForbidden, Message: msgForbidden})
		return "", false
	}
	if fail := s.openDesk(ctx, conn, cs, f); fail != nil {
		refuse(f.requestID, fail)
		return "", false
	}
	out, err := marshalLine(successResponse{Protocol: ProtocolV2, RequestID: f.requestID, OK: true,
		Result: OpenResult{Kind: f.kind, Conn: cs.id.Short()}})
	if err != nil || cs.write(out) != nil {
		return "", false
	}
	return f.kind, true
}

// openDesk proves the principal, asks the gate and records the stream as its
// kind. It returns the refusal, or nil when the stream is admitted.
func (s *server) openDesk(ctx context.Context, conn net.Conn, cs *connState, f frame) *ErrorBody {
	forbidden := &ErrorBody{Code: CodeForbidden, Message: msgForbidden}
	if s.resolvePrincipal == nil {
		return forbidden
	}
	p, err := s.resolvePrincipal(ctx, conn)
	if err != nil || p.Issuer == "" || p.ClientID == "" || ctx.Err() != nil {
		return forbidden
	}
	m, gate := cs.m, cs.m.gate
	switch f.kind {
	case KindControl:
		if guardGate(func() error { return gate.OpenControl(ctx, p, cs.id) }) != nil {
			return forbidden
		}
		cs.bind(p)
		m.mu.Lock()
		cs.kind = KindControl
		m.controls[cs.id] = cs
		m.mu.Unlock()
	case KindViewStream:
		var grant ViewGrant
		err := guardGate(func() (err error) {
			grant, err = gate.ResolveView(ctx, p, f.token)
			return err
		})
		if err != nil || grant.Parent.IsZero() || grant.Target == "" {
			return forbidden
		}
		m.mu.Lock()
		parent := m.controls[grant.Parent]
		live := parent != nil && !parent.ending
		if live {
			parent.mu.Lock()
			live = parent.bound && parent.principal == p
			parent.mu.Unlock()
		}
		if live {
			if parent.children == nil {
				parent.children = map[*connState]struct{}{}
			}
			parent.children[cs] = struct{}{}
			cs.parent, cs.kind = parent, KindViewStream
		}
		m.mu.Unlock()
		if !live {
			return forbidden
		}
		cs.bind(p)
		cs.view = &ViewStream{cs: cs, parent: grant.Parent, target: grant.Target}
	}
	return nil
}

// guardGate runs a call of the gate and turns a panic into an error, which
// refuses the stream.
func guardGate(call func() error) (err error) {
	defer func() {
		if recover() != nil {
			err = errors.New("clientapi: the control gate panicked")
		}
	}()
	return call()
}

// noteReadError records why a read of the connection failed.
func (s *server) noteReadError(ctx context.Context, cs *connState, err error) {
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() && ctx.Err() == nil {
		s.counters.idleTimeouts.Add(1)
		if cs != nil {
			cs.setReason(CloseIdle)
		}
	}
}

// serveViewStream runs a view stream: the callback sends frames, and the peer
// may send nothing. It returns when the stream ends.
func (s *server) serveViewStream(ctx context.Context, conn net.Conn, br *bufio.Reader, cs *connState) {
	if serve := cs.m.serveView; serve != nil {
		cs.wg.Add(1)
		go func() {
			defer cs.wg.Done()
			defer func() { recover() }()
			serve(ctx, cs.view)
		}()
	}
	conn.SetReadDeadline(time.Time{})
	if _, _, err := readLine(br, nil, MaxRequestBytes); err != nil {
		return
	}
	// Anything the peer says is a request, and a view stream accepts none.
	s.counters.forbidden.Add(1)
	cs.write(encodeError(ProtocolV2, "", &ErrorBody{Code: CodeForbidden, Message: msgForbidden}))
}
