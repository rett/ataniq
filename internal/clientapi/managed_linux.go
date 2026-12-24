package clientapi

import (
	"context"
	"net"
	"slices"
	"sync"
	"time"
)

// ManagedOptions configure a [ManagedServer]. The connection and time limits
// have the same defaults as [Options].
type ManagedOptions struct {
	MaxConns     int
	IdleTimeout  time.Duration
	WriteTimeout time.Duration
	// ViewWriteTimeout bounds the write of one frame of a view stream
	// ([ViewStream.Send]); zero means WriteTimeout. It allows for a peer that
	// reads nothing while it gets ready to show the view. The last frame of a
	// view ([ViewStream.SendEnd]) and every other write keep WriteTimeout.
	ViewWriteTimeout time.Duration
	Counters         *Counters
	// ResolvePrincipal must verify current enrollment from the authenticated
	// connection and respect cancellation. A missing or incomplete proof
	// refuses dispatch and delivery.
	ResolvePrincipal func(context.Context, net.Conn) (Principal, error)
	// OnClose runs exactly once for each connection that proved a principal,
	// when the connection ends for any reason: the peer closed it, the idle
	// timeout, the context of ServeConn, a write failure. It runs in the
	// connection's goroutine after the connection's last handler call has
	// returned, and ServeConn returns after it. The daemon uses it to close a
	// control window and withdraw what the connection had pending. A
	// connection that never proved a principal has nothing to report and
	// gets no call. A panic in OnClose is recovered and dropped.
	//
	// With a Gate, a view stream gets its own call too, with reason
	// [CloseParent] when its control connection ended first. The kind
	// argument is [KindControl] or [KindViewStream] and tells the two apart,
	// so that a caller ends the control window only for the control
	// connection and not for a view stream of it. It is empty without a Gate.
	OnClose func(p Principal, id ConnID, kind string, reason CloseReason)
	// Gate, when set, makes every stream open with a [FrameOpen] that
	// declares its kind, control or view stream, and asks the gate before a
	// stream opens as either. Nil keeps the plain stream of version 2, with no
	// kinds. A stream that the gate refuses gets no OnClose call; a control
	// stream that End ended while the gate decided is refused after it.
	Gate ControlGate
	// ServeView receives each view stream that opened, in its own goroutine,
	// with a context that ends with the stream or its graceful end request.
	// It sends frames with [ViewStream.Send]. ServeConn returns after it does. A panic in it
	// is recovered and ends nothing but the call. Nil leaves a view stream
	// that carries no frames. It is used only with a Gate.
	ServeView func(ctx context.Context, v *ViewStream)
	// LivenessInterval is how often a control stream gets a [FrameLiveness];
	// zero means [DefaultLivenessInterval]. LivenessTimeout is how long the
	// peer has to echo it; zero means [DefaultLivenessTimeout], and a value at
	// or over the interval is replaced by half of it. Both are used only with
	// a Gate, and only control streams get the frames.
	LivenessInterval time.Duration
	LivenessTimeout  time.Duration
}

// ManagedServer serves version 2 on authenticated desk streams. Share one
// instance across streams to enforce the advertised connection limit.
type ManagedServer struct {
	s         *server
	slots     chan struct{}
	onClose   func(Principal, ConnID, string, CloseReason)
	gate      ControlGate
	serveView func(ctx context.Context, v *ViewStream)
	viewWrite time.Duration // the limit of one ViewStream.Send

	liveInterval, liveTimeout time.Duration

	mu      sync.Mutex
	streams map[ConnID]*connState // includes streams while the gate decides
}

// NewManagedServer takes only the handler for principal-scoped data. The
// scratch inventory and its extensions belong to the Unix listener.
func NewManagedServer(h ManagedHandler, opts ManagedOptions) *ManagedServer {
	s := newServer(nil, Options{
		MaxConns: opts.MaxConns, IdleTimeout: opts.IdleTimeout,
		WriteTimeout: opts.WriteTimeout, Counters: opts.Counters,
	})
	s.protocol, s.managed, s.resolvePrincipal = ProtocolV2, h, opts.ResolvePrincipal
	interval, timeout := opts.LivenessInterval, opts.LivenessTimeout
	if interval <= 0 {
		interval = DefaultLivenessInterval
	}
	if timeout <= 0 {
		timeout = DefaultLivenessTimeout
	}
	if timeout >= interval {
		timeout = interval / 2
	}
	viewWrite := opts.ViewWriteTimeout
	if viewWrite <= 0 {
		viewWrite = s.write
	}
	return &ManagedServer{s: s, viewWrite: viewWrite, liveInterval: interval, liveTimeout: timeout, slots: make(chan struct{}, s.maxConns), onClose: opts.OnClose,
		gate: opts.Gate, serveView: opts.ServeView, streams: map[ConnID]*connState{}}
}

// ServeConn takes ownership of an already authenticated connection. It closes
// the stream on return or cancellation. The caller performs desk authentication
// and ties ctx to the lifetime of the admitted session.
//
// Each admitted connection gets a [ConnID], which every handler call sees in
// its context ([ConnFromContext]); [ManagedOptions].OnClose reports the
// connection's end.
func (m *ManagedServer) ServeConn(ctx context.Context, conn net.Conn) {
	defer conn.Close()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	m.s.counters.accepted.Add(1)
	select {
	case m.slots <- struct{}{}:
		defer func() { <-m.slots }()
	default:
		m.s.counters.overCap.Add(1)
		conn.SetWriteDeadline(time.Now().Add(minDuration(m.s.write, time.Second)))
		conn.Write(encodeError(ProtocolV2, "", &ErrorBody{Code: CodeBusy, Message: msgBusy}))
		return
	}
	cs := &connState{id: newConnID(), m: m, conn: conn, cancel: cancel, echoNote: make(chan struct{}, 1)}
	ctx = context.WithValue(context.WithValue(ctx, connIDKey{}, cs.id), connStateKey{}, cs)
	defer m.finish(ctx, cs)
	m.s.serveConn(ctx, conn)
}

// End ends the live connection with the ID id, a control connection (its view
// streams then end with [CloseParent]) or a view stream, with
// [CloseEndedByDaemon], and returns true. It returns false for an ID it does
// not hold or one already ending, and ends nothing then. A view whose grant
// requests GracefulEnd gets up to the write timeout to send its final line
// and close, also when a frame is being written that may take longer than
// that. The stream producer itself uses ViewStream.Close. Ending a
// control connection never waits for its handler. OnClose runs once in
// the connection's goroutine.
//
// A control connection is held from the moment its open frame is read, before
// the gate's decision. One ended then is refused after the gate, and gets its
// OnClose when the gate had admitted it.
func (m *ManagedServer) End(id ConnID) bool {
	m.mu.Lock()
	cs := m.streams[id]
	if cs == nil || cs.ending || id.IsZero() {
		m.mu.Unlock()
		return false
	}
	cs.ending = true
	stopView := cs.stopView
	m.mu.Unlock()
	if stopView != nil {
		cs.setReason(CloseEndedByDaemon)
		stopView(ErrViewClosing)
		timer := time.NewTimer(m.s.write)
		defer timer.Stop()
		select {
		case <-cs.transportDone:
		case <-timer.C:
		}
	}
	cs.closeNow(CloseEndedByDaemon)
	return true
}

// finish runs when the connection's serving ended, before the stream is
// closed by the deferred calls of ServeConn. It ends what hangs on the
// connection (its view streams, its callback), then reports the end.
func (m *ManagedServer) finish(ctx context.Context, cs *connState) {
	reason := cs.finalReason(ctx)
	cs.closeNow(reason)
	m.mu.Lock()
	cs.ending = true
	kind := cs.kind
	if m.streams[cs.id] == cs {
		delete(m.streams, cs.id)
	}
	children := cs.children
	cs.children = nil
	if cs.parent != nil {
		delete(cs.parent.children, cs)
	}
	m.mu.Unlock()
	for child := range children {
		child.closeNow(CloseParent)
	}
	cs.wg.Wait()
	if p, ok := cs.boundPrincipal(); ok && m.onClose != nil {
		defer func() { recover() }()
		m.onClose(p, cs.id, kind, reason)
	}
}

func (s *server) respondManaged(ctx context.Context, conn net.Conn, req Request) ([]byte, *ErrorBody) {
	forbidden := &ErrorBody{Code: CodeForbidden, Message: msgForbidden}
	if ctx.Err() != nil || s.resolvePrincipal == nil || s.managed == nil {
		return nil, forbidden
	}
	p, err := s.resolvePrincipal(ctx, conn)
	if err != nil || p.Issuer == "" || p.ClientID == "" {
		return nil, forbidden
	}
	if cs := connStateFrom(ctx); cs != nil && !cs.bind(p) {
		return nil, forbidden
	}
	handlerCtx := context.WithValue(ctx, principalKey{}, p)
	caps, err := s.managed.Capabilities(handlerCtx)
	if err != nil {
		return nil, s.internal(msgInternal)
	}
	if ctx.Err() != nil {
		return nil, forbidden
	}
	var result any
	var fail *ErrorBody
	var view TargetCapabilities
	if req.Op == OpHello {
		var ok bool
		view, ok = caps.forHello()
		if !ok {
			return nil, s.internal(msgInternal)
		}
		result = ManagedHelloResult{Protocols: []string{ProtocolV2}, Limits: s.limits(), Capabilities: view}
	} else {
		if slices.Contains(caps[req.Target], req.Op) {
			result, fail = s.handlerResult(s.managed.HandleManaged(handlerCtx, req.Target, req.Op, req.Params))
		} else {
			// A new effect needs the capability. A retry may only read the
			// journal, including after the window or grant that admitted it ended.
			reader, ok := s.managed.(ReceiptReader)
			if !ok {
				return nil, forbidden
			}
			receipt := reader.RecoverReceipt(handlerCtx, req.Target, req.Op, req.Params)
			switch refuser, ok := s.managed.(SendRefuser); {
			case receipt != nil:
				result = *receipt
			case ok && req.Op == OpLeadSend:
				// A send that was never admitted is told apart from one
				// whose outcome is unknown.
				if fail = refuser.RefuseSend(handlerCtx, req.Target, req.Params); !refusedBeforeAdmission(req.Op, fail) {
					return nil, forbidden
				}
			default:
				return nil, forbidden
			}
		}
	}

	// A result that holds something for its peer is told when the server
	// does not deliver it.
	delivered := false
	if w, ok := result.(replyWithholder); ok && fail == nil {
		defer func() {
			if !delivered {
				w.withheld()
			}
		}()
	}

	// The handler and even its JSON marshaler may run across a policy
	// change. Recheck before releasing their bytes or a handler error.
	receipt, admitted := admittedOf(result)
	admitted = admitted && fail == nil && req.Op != OpHello
	if admitted && !receipt.valid() {
		return nil, s.internal(msgInternal)
	}
	_, settled := result.(replySettled)
	settled = settled && fail == nil && req.Op != OpHello
	out, fail := s.encodeResult(req, result, fail)
	current, err := s.resolvePrincipal(ctx, conn)
	if err != nil || current != p || ctx.Err() != nil {
		return nil, forbidden
	}
	if (admitted || settled) && fail == nil {
		// The effect is admitted or done: only the principal and the
		// connection are rechecked, so that it is reported.
		delivered = true
		return out, nil
	}
	if refusedBeforeAdmission(req.Op, fail) {
		// Nothing was admitted: the refusal says so even when the window
		// that offered the send or the interrupt ended meanwhile.
		return nil, fail
	}
	currentCaps, err := s.managed.Capabilities(handlerCtx)
	if err != nil {
		return nil, s.internal(msgInternal)
	}
	if ctx.Err() != nil {
		return nil, forbidden
	}
	if req.Op == OpHello {
		if !currentCaps.permitsView(view) {
			return nil, forbidden
		}
	} else if !slices.Contains(currentCaps[req.Target], req.Op) {
		return nil, forbidden
	}
	delivered = fail == nil
	return out, fail
}
