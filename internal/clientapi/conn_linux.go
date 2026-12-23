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

	// Liveness: the last seq the server sent and the last the peer echoed.
	live     sync.Mutex
	sentSeq  uint64
	echoSeq  uint64
	echoNote chan struct{} // capacity 1: an echo arrived

	view *ViewStream // set once, before the stream is served, for a view stream

	// Guarded by the server's mutex (ManagedServer.mu).
	kind          string
	ending        bool
	stopView      context.CancelCauseFunc
	transportDone <-chan struct{}
	parent        *connState
	children      map[*connState]struct{}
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
// closes, which ends the goroutine that serves it. It takes no write lock, and
// the close ends a write that is blocked.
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
	return c.writeWithin(line, c.m.s.write)
}

// ViewStream is the server's end of a view stream, for the [ManagedOptions]
// ServeView callback. It carries frames for one target. The peer can send it
// nothing: any line from the peer ends the stream.
type ViewStream struct {
	cs     *connState
	parent ConnID
	target string
	launch string
	ctx    context.Context // producer context, independent of the transport on a graceful end
}

// Keep the launch intent and connection IDs out of diagnostics.
func (ViewStream) String() string     { return "clientapi.ViewStream{redacted}" }
func (v ViewStream) GoString() string { return v.String() }

// ID returns the view stream's own connection ID.
func (v *ViewStream) ID() ConnID { return v.cs.id }

// Parent returns the ID of the control connection that the stream is a child
// of.
func (v *ViewStream) Parent() ConnID { return v.parent }

// Target returns the one target the stream carries.
func (v *ViewStream) Target() string { return v.target }

// Launch returns the opaque launch ID from the single-use grant.
func (v *ViewStream) Launch() string { return v.launch }

// Principal returns the principal that opened the stream: the one that the
// gate resolved the token for, and the principal of its parent.
func (v *ViewStream) Principal() Principal {
	p, _ := v.cs.boundPrincipal()
	return p
}

// Close ends the stream, as a failed Send does: its context ends and the peer
// reads the end of the stream. ServeView calls it when it has nothing more to
// send, so that a stream whose source ended does not stay open until the peer
// closes it. It may be called more than once, from any goroutine.
func (v *ViewStream) Close() { v.cs.closeNow(CloseEnded) }

// ErrBadFrame is returned by [ViewStream.Send] for a frame that is not one
// line within the response cap.
var ErrBadFrame = errors.New("clientapi: a stream frame must be one line within the response limit")

// ErrViewClosing is the cause of the view producer's context when the
// daemon ends a stream whose grant requested GracefulEnd. The producer can
// still send its end line before closing the stream.
var ErrViewClosing = errors.New("clientapi: the daemon is closing the view")

// viewEndHead is how the end line of a view stream starts, as package viewwire
// writes it. That package imports this one, so the text is repeated here. The
// relay's tests in package leaddaemon check that it still matches.
var viewEndHead = []byte(`{"protocol":"` + ProtocolV2 + `","frame":"view-end",`)

// Send writes one frame to the peer: the bytes of frame followed by an LF.
// The frame must hold no LF and be within [MaxResponseBytes] with its LF. A
// failed write ends the stream, and Send returns its error; so does a Send
// after the stream ended.
//
// The write may take [ManagedOptions].ViewWriteTimeout. Only the end line has
// the shorter WriteTimeout: nothing follows it, so a peer that does not read
// must not hold the producer's place any longer than that.
func (v *ViewStream) Send(frame []byte) error {
	if len(frame)+1 > MaxResponseBytes || bytes.IndexByte(frame, '\n') >= 0 {
		return ErrBadFrame
	}
	line := append(append(make([]byte, 0, len(frame)+1), frame...), '\n')
	limit := v.cs.m.viewWrite
	if bytes.HasPrefix(frame, viewEndHead) {
		limit = v.cs.m.s.write
	}
	if err := v.cs.writeWithin(line, limit); err != nil {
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
		// Recorded unbound before the gate decides, so that End reaches the
		// stream while the gate admits it (a desk lock may end the gate's
		// record of it then). A refused stream is dropped, still unbound, and
		// gets no OnClose. An admitted one is bound first, so that one End
		// reached meanwhile is refused here and reported by OnClose, which
		// releases the gate's record. No view opens under an unbound parent.
		m.mu.Lock()
		cs.kind = KindControl
		m.streams[cs.id] = cs
		m.mu.Unlock()
		if guardGate(func() error { return gate.OpenControl(ctx, p, cs.id) }) != nil {
			m.mu.Lock()
			if m.streams[cs.id] == cs {
				delete(m.streams, cs.id)
			}
			m.mu.Unlock()
			return forbidden
		}
		cs.bind(p)
		m.mu.Lock()
		ending := cs.ending
		m.mu.Unlock()
		if ending {
			return forbidden
		}
	case KindViewStream:
		// A lock can reach End as soon as ResolveView admits the token.
		// Until the stream is bound it has no producer to finish.
		m.mu.Lock()
		m.streams[cs.id] = cs
		m.mu.Unlock()
		var grant ViewGrant
		err := guardGate(func() (err error) {
			grant, err = gate.ResolveView(ctx, p, f.token)
			return err
		})
		if err != nil || grant.Parent.IsZero() || grant.Target == "" || grant.Launch == "" {
			return forbidden
		}
		m.mu.Lock()
		parent := m.streams[grant.Parent]
		live := !cs.ending && parent != nil && parent.kind == KindControl && !parent.ending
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
			cs.view = &ViewStream{cs: cs, parent: grant.Parent, target: grant.Target, launch: grant.Launch, ctx: ctx}
			if grant.GracefulEnd && m.serveView != nil {
				cs.view.ctx, cs.stopView = context.WithCancelCause(ctx)
				cs.transportDone = ctx.Done()
			}
		}
		m.mu.Unlock()
		if !live {
			return forbidden
		}
		cs.bind(p)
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
	// Anything the peer says is a request, and a view stream accepts none. The
	// refusal waits for a frame that is being written, but not for longer than
	// the write timeout.
	s.counters.forbidden.Add(1)
	defer time.AfterFunc(s.write, func() { cs.closeNow(CloseEnded) }).Stop()
	cs.write(encodeError(ProtocolV2, "", &ErrorBody{Code: CodeForbidden, Message: msgForbidden}))
}

// inbound is one read of a control stream's reader: a request line, a line
// over the limit.
type inbound struct {
	line     []byte
	tooLarge bool
}

// controlQueue is how many request lines a control stream's reader holds for
// the request loop while a handler runs. A peer that has more in flight waits
// on the stream, and its echoes wait with them.
const controlQueue = 16

type finalControlReplyKey struct{}

// EndControlAfterReply asks the synchronous control request loop to end after
// this write attempt, before serving another queued request.
func EndControlAfterReply(ctx context.Context) bool {
	final, ok := ctx.Value(finalControlReplyKey{}).(*bool)
	if ok {
		*final = true
	}
	return ok
}

// serveControl runs a control stream after its open: a reader goroutine takes
// every line off the stream at once, answers the liveness frames itself and
// queues the request lines for this loop, which answers them one at a time.
// A handler that runs longer than the liveness timeout therefore never costs
// the peer the stream while it keeps echoing. The idle limit counts from the
// end of the previous response; nothing the reader handles resets it.
func (s *server) serveControl(ctx context.Context, conn net.Conn, br *bufio.Reader, cs *connState) {
	conn.SetReadDeadline(time.Time{})
	in := make(chan inbound, controlQueue)
	cs.wg.Add(1)
	go s.readControl(ctx, br, cs, in)
	idle := time.NewTimer(s.idle)
	defer idle.Stop()
	for {
		var msg inbound
		select {
		case <-ctx.Done():
			return
		case <-idle.C:
			s.counters.idleTimeouts.Add(1)
			cs.setReason(CloseIdle)
			return
		case msg = <-in:
		}
		if msg.tooLarge {
			s.counters.tooLarge.Add(1)
			conn.SetWriteDeadline(time.Now().Add(s.write))
			conn.Write(encodeError(s.protocol, "", &ErrorBody{Code: CodeTooLarge, Message: msgTooLarge}))
			finish(conn)
			return
		}
		if !idle.Stop() {
			select {
			case <-idle.C:
			default:
			}
		}
		var final bool
		call := context.WithValue(ctx, finalControlReplyKey{}, &final)
		if cs.write(s.respond(call, conn, msg.line)) != nil || final {
			if final {
				cs.setReason(CloseEndedByDaemon)
			}
			return
		}
		idle.Reset(s.idle)
	}
}

// readControl is the reader goroutine of a control stream. It ends when the
// stream does.
func (s *server) readControl(ctx context.Context, br *bufio.Reader, cs *connState, in chan<- inbound) {
	defer cs.wg.Done()
	for {
		line, tooLarge, err := readLine(br, nil, MaxRequestBytes)
		if err != nil {
			// End the authority of a handler that is still processing a request.
			cs.closeNow(cs.finalReason(ctx))
			return
		}
		if !tooLarge {
			if f, isFrame, fail := parseFrame(line); isFrame {
				if fail == nil && f.name == FrameLiveness {
					cs.echo(f.seq)
					continue
				}
				if fail == nil {
					// An open frame on a stream that is already open.
					fail = &ErrorBody{Code: CodeInvalidRequest, Message: msgInvalidRequest}
				}
				s.counters.invalid.Add(1)
				if cs.write(encodeError(ProtocolV2, f.requestID, fail)) != nil {
					cs.closeNow(cs.finalReason(ctx))
					return
				}
				continue
			}
		}
		select {
		case in <- inbound{line: line, tooLarge: tooLarge}:
		case <-ctx.Done():
			return
		}
		if tooLarge {
			return
		}
	}
}

// Liveness defaults of [ManagedOptions].
const (
	// DefaultLivenessInterval is how often a control stream gets a liveness
	// frame.
	DefaultLivenessInterval = 10 * time.Second
	// DefaultLivenessTimeout is how long the peer has to echo it.
	DefaultLivenessTimeout = 5 * time.Second
)

// echo records the peer's echo of liveness frame seq. An echo of a frame the
// server did not send, or of an older one than already echoed, counts for
// nothing.
func (c *connState) echo(seq uint64) {
	c.live.Lock()
	ok := seq <= c.sentSeq && seq > c.echoSeq
	if ok {
		c.echoSeq = seq
	}
	c.live.Unlock()
	if ok {
		select {
		case c.echoNote <- struct{}{}:
		default:
		}
	}
}

func (c *connState) echoed(seq uint64) bool {
	c.live.Lock()
	defer c.live.Unlock()
	return c.echoSeq >= seq
}

// writeWithin is write with its own deadline.
func (c *connState) writeWithin(line []byte, d time.Duration) error {
	c.wmu.Lock()
	defer c.wmu.Unlock()
	c.conn.SetWriteDeadline(time.Now().Add(d))
	_, err := c.conn.Write(line)
	return err
}

// runLiveness sends a liveness frame every interval and ends the connection
// when the peer does not echo one within the timeout, or it cannot be written.
// It returns when the connection's context ends.
func (s *server) runLiveness(ctx context.Context, cs *connState) {
	defer cs.wg.Done()
	interval, timeout := cs.m.liveInterval, cs.m.liveTimeout
	tick := time.NewTicker(interval)
	defer tick.Stop()
	for seq := uint64(1); ; seq++ {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		line, err := marshalLine(struct {
			Protocol string `json:"protocol"`
			Frame    string `json:"frame"`
			Seq      uint64 `json:"seq"`
		}{ProtocolV2, FrameLiveness, seq})
		if err != nil {
			cs.closeNow(CloseLiveness)
			return
		}
		cs.live.Lock()
		cs.sentSeq = seq
		cs.live.Unlock()
		if cs.writeWithin(line, timeout) != nil {
			cs.closeNow(CloseLiveness)
			return
		}
		deadline := time.NewTimer(timeout)
		for !cs.echoed(seq) {
			select {
			case <-cs.echoNote:
			case <-deadline.C:
				cs.closeNow(CloseLiveness)
				return
			case <-ctx.Done():
				deadline.Stop()
				return
			}
		}
		deadline.Stop()
	}
}
