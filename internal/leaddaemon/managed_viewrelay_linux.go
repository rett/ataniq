package leaddaemon

// The view relay (the N4 control note, 1.1 and 2.1 rule 4): the daemon copies
// a managed holder's screen onto a desk view stream, with no input path. The
// desk never talks to a holder. A view stream opened with a view token that
// its live control connection got from view.open reaches Serve; the relay
// then registers a fresh bound viewer ticket with the target's holder, over
// the authenticated control exchange, attaches to the holder's attach socket
// as the enrolled daemon with a bound Hello, checks the Welcome, and copies
// the holder's frames, in order and unparsed, onto the stream as viewwire
// lines. Whatever ends one side ends the other. A reconnect is a new token, a
// new stream, a new ticket and a fresh snapshot.
//
// The relay writes nothing to a holder but one Hello and at most one Detach,
// and reads nothing from the view stream. It knows no path: the composition
// passes the dial. No error, end line or formatted value holds the ticket, the
// token, the desk connection hash or the launch intent; the file has no
// logger.

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"sync"
	"time"

	"ataniq/internal/clientapi"
	"ataniq/internal/leadholder/wire"
	"ataniq/internal/viewwire"
)

// The answers of [ViewHolder].Ticket that are not an unreachable holder.
var (
	// ErrViewHolderBusy: the holder's viewer place, or its one viewer
	// ticket, is taken.
	ErrViewHolderBusy = errors.New("leaddaemon: the holder's viewer place is taken")
	// ErrViewHolderRefused: the holder refused the bound viewer ticket
	// (another launch, a fenced desk connection, a malformed request).
	ErrViewHolderRefused = errors.New("leaddaemon: the holder refused the viewer ticket")
)

// ViewHolders finds the holder a view stream shows. The composition
// implements it over the directory and the launches it holds.
type ViewHolders interface {
	// ViewHolder returns the holder of the target's current launch for
	// principal p. It rechecks that the target is a current row of p's
	// directory, so the view is authorized again when it is redeemed: an
	// error, or a ViewHolder without a valid launch, refuses the view.
	ViewHolder(ctx context.Context, p clientapi.Principal, target string) (ViewHolder, error)
}

// ViewHolder is one holder as the relay reaches it. Its String and GoString
// leave the launch out.
type ViewHolder struct {
	// Launch is the holder's launch, which the ticket's binding names and
	// whose role epoch the Welcome must carry.
	Launch wire.LaunchID
	// Lead is the lead name the holder's Welcome must carry.
	Lead string
	// Ticket registers a bound viewer ticket over the authenticated control
	// exchange. It returns nil when the holder took it, [ErrViewHolderBusy] or
	// [ErrViewHolderRefused], or any other error for a holder that could not
	// be reached.
	Ticket func(ctx context.Context, ticket string, bind wire.AttachBinding) error
	// Dial connects to the holder's attach socket.
	Dial func(ctx context.Context) (net.Conn, error)
}

func (h ViewHolder) String() string   { return "leaddaemon.ViewHolder{redacted}" }
func (h ViewHolder) GoString() string { return h.String() }

// The defaults of [ViewRelayConfig].
const (
	DefaultViewMaxRelays        = 8
	DefaultViewHandshakeTimeout = 10 * time.Second
	DefaultViewBusyRetries      = 3
	DefaultViewBusyWait         = 200 * time.Millisecond
	DefaultViewDetachWait       = time.Second
)

// viewDetachWrite bounds the write of the Detach: it is best effort.
const viewDetachWrite = 200 * time.Millisecond

// viewHelloName is the client name of the relay's Hello, and viewHelloColumns
// and viewHelloRows its size: a viewer's size is not applied.
const (
	viewHelloName    = "ataniq-desk-view"
	viewHelloColumns = 80
	viewHelloRows    = 24
)

// ViewRelayConfig configures a [ViewRelay]. A zero number takes its default.
type ViewRelayConfig struct {
	// Holders finds the holder of a view. Required.
	Holders ViewHolders
	// Rand draws the tickets; nil is crypto/rand.
	Rand io.Reader
	// MaxRelays is how many views are relayed at once; a stream over it ends
	// relay-busy.
	MaxRelays int
	// HandshakeTimeout bounds the ticket call, the dial and the wait for the
	// Welcome, each.
	HandshakeTimeout time.Duration
	// BusyRetries is how many times a busy answer to the ticket is asked
	// again, BusyWait apart, before the view ends holder-busy.
	BusyRetries int
	BusyWait    time.Duration
	// DetachWait is how long, after the Detach, the relay reads and drops
	// what the holder still sends before it closes the connection.
	DetachWait time.Duration
}

func (c ViewRelayConfig) String() string   { return "leaddaemon.ViewRelayConfig{redacted}" }
func (c ViewRelayConfig) GoString() string { return c.String() }

// ViewRelay relays managed holders' screens to desk view streams. Serve is
// the managed server's ServeView.
type ViewRelay struct {
	cfg ViewRelayConfig

	randMu sync.Mutex

	mu   sync.Mutex
	open map[clientapi.ConnID]context.CancelCauseFunc // by view-stream ID
}

func (r *ViewRelay) String() string   { return "leaddaemon.ViewRelay{redacted}" }
func (r *ViewRelay) GoString() string { return r.String() }

// NewViewRelay checks the config and returns the relay.
func NewViewRelay(cfg ViewRelayConfig) (*ViewRelay, error) {
	if cfg.Holders == nil {
		return nil, errors.New("leaddaemon: ViewRelayConfig.Holders is required")
	}
	if cfg.MaxRelays < 0 || cfg.HandshakeTimeout < 0 || cfg.BusyRetries < 0 || cfg.BusyWait < 0 || cfg.DetachWait < 0 {
		return nil, errors.New("leaddaemon: a ViewRelayConfig number is negative")
	}
	if cfg.Rand == nil {
		cfg.Rand = rand.Reader
	}
	if cfg.MaxRelays == 0 {
		cfg.MaxRelays = DefaultViewMaxRelays
	}
	if cfg.HandshakeTimeout == 0 {
		cfg.HandshakeTimeout = DefaultViewHandshakeTimeout
	}
	if cfg.BusyRetries == 0 {
		cfg.BusyRetries = DefaultViewBusyRetries
	}
	if cfg.BusyWait == 0 {
		cfg.BusyWait = DefaultViewBusyWait
	}
	if cfg.DetachWait == 0 {
		cfg.DetachWait = DefaultViewDetachWait
	}
	return &ViewRelay{cfg: cfg, open: map[clientapi.ConnID]context.CancelCauseFunc{}}, nil
}

// End closes the relay of one view stream: the holder is detached, the stream
// gets the end line "closing" and is closed. It reports whether the stream
// was relayed.
func (r *ViewRelay) End(id clientapi.ConnID) bool {
	r.mu.Lock()
	cancel := r.open[id]
	r.mu.Unlock()
	if cancel != nil {
		cancel(clientapi.ErrViewClosing)
	}
	return cancel != nil
}

// admit takes a place for the stream id, or reports false at the cap.
func (r *ViewRelay) admit(id clientapi.ConnID, cancel context.CancelCauseFunc) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.open) >= r.cfg.MaxRelays {
		return false
	}
	r.open[id] = cancel
	return true
}

func (r *ViewRelay) release(id clientapi.ConnID) {
	r.mu.Lock()
	delete(r.open, id)
	r.mu.Unlock()
}

// newTicket draws a ticket; the reader need not be safe for concurrent use.
func (r *ViewRelay) newTicket() (string, error) {
	r.randMu.Lock()
	defer r.randMu.Unlock()
	return wire.NewTicketFrom(r.cfg.Rand)
}

// Serve relays one view stream until either side ends it. It is the managed
// server's ServeView: it returns when the stream's context ends, after the
// holder's connection is closed.
func (r *ViewRelay) Serve(ctx context.Context, v *clientapi.ViewStream) {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	var enc viewwire.Encoder
	end := func(reason string) {
		if context.Cause(ctx) == clientapi.ErrViewClosing {
			// End interrupted a step: the daemon closes the view, whatever
			// the step made of it (a cancelled ticket call or dial).
			reason = viewwire.EndClosing
		}
		if line, err := enc.End(reason); err == nil {
			_ = v.SendEnd(line)
		}
		v.Close()
	}
	if !r.admit(v.ID(), cancel) {
		end(viewwire.EndRelayBusy)
		return
	}
	defer r.release(v.ID())

	if context.Cause(ctx) == clientapi.ErrViewClosing {
		end(viewwire.EndClosing)
		return
	}
	h, err := r.cfg.Holders.ViewHolder(ctx, v.Principal(), v.Target())
	// Resolution rechecks the current row. Never redirect an older token
	// to its replacement, even if the role epoch stayed the same.
	if err != nil || h.Launch.Validate() != nil || v.Launch() != string(deskLaunchOf(h.Launch.Epoch, h.Launch.Intent)) ||
		h.Lead == "" || h.Ticket == nil || h.Dial == nil {
		end(viewwire.EndNoLaunch)
		return
	}
	ticket, err := r.newTicket()
	if err != nil {
		end(viewwire.EndHolderUnreachable)
		return
	}
	// The binding names the view stream's own connection: one stream is one
	// holder viewer, and a drain names exactly the streams it fences.
	sum := v.ID().Hash()
	bind := wire.AttachBinding{DeskConn: hex.EncodeToString(sum[:]), Launch: h.Launch}
	if reason := r.register(ctx, h, ticket, bind); reason != "" {
		end(reason)
		return
	}
	dctx, dcancel := context.WithTimeout(ctx, r.cfg.HandshakeTimeout)
	nc, err := h.Dial(dctx)
	dcancel()
	if err != nil || nc == nil {
		end(viewwire.EndHolderUnreachable)
		return
	}
	hc := &viewHolderConn{conn: nc, ctx: ctx}
	stop := context.AfterFunc(ctx, hc.interrupt)
	defer stop()
	rd, reason := r.attach(hc, h, ticket, bind)
	if reason != "" {
		nc.Close()
		end(reason)
		return
	}
	if rd == nil {
		// The desk side ended during the handshake, and the stream is closed
		// with it; or the daemon closes the view (End), which leaves the
		// stream open, so it gets the end line and is closed here.
		nc.Close()
		if context.Cause(ctx) == clientapi.ErrViewClosing {
			end(viewwire.EndClosing)
		}
		return
	}
	if reason := r.relay(ctx, hc, rd, &enc, v); reason != "" {
		nc.Close()
		end(reason)
		return
	}
	// The desk side ended (the stream's context, its parent, a lock, the
	// daemon's shutdown, a failed Send) or the daemon closes the view: the
	// holder's viewer place is let go before Serve returns.
	hc.detach(r.cfg.DetachWait)
	if context.Cause(ctx) == clientapi.ErrViewClosing {
		end(viewwire.EndClosing)
	}
}

// register registers the bound viewer ticket, asking again on busy. It
// returns the end reason of a refusal, or "".
func (r *ViewRelay) register(ctx context.Context, h ViewHolder, ticket string, bind wire.AttachBinding) string {
	for try := 0; ; try++ {
		tctx, cancel := context.WithTimeout(ctx, r.cfg.HandshakeTimeout)
		err := h.Ticket(tctx, ticket, bind)
		cancel()
		switch {
		case err == nil:
			return ""
		case errors.Is(err, ErrViewHolderRefused):
			return viewwire.EndHolderRefused
		case !errors.Is(err, ErrViewHolderBusy):
			return viewwire.EndHolderUnreachable
		case try >= r.cfg.BusyRetries:
			return viewwire.EndHolderBusy
		}
		t := time.NewTimer(r.cfg.BusyWait)
		select {
		case <-t.C:
		case <-ctx.Done():
			t.Stop()
			return viewwire.EndClosing
		}
	}
}

// viewHolderConn is the relay's connection to a holder. The end of the
// stream's context interrupts the handshake or a read, except once the relay detaches.
type viewHolderConn struct {
	conn      net.Conn
	ctx       context.Context
	mu        sync.Mutex
	detaching bool
}

// interrupt wakes a blocked Hello write or frame read when the stream ends.
func (hc *viewHolderConn) interrupt() {
	hc.mu.Lock()
	defer hc.mu.Unlock()
	if !hc.detaching {
		_ = hc.conn.SetDeadline(time.Unix(1, 0))
	}
}

// setDeadline sets the handshake and frame deadline, or keeps the past one when the
// stream's context has ended, so that the interrupt is never undone.
func (hc *viewHolderConn) setDeadline(d time.Time) {
	hc.mu.Lock()
	defer hc.mu.Unlock()
	if hc.ctx.Err() != nil {
		d = time.Unix(1, 0)
	}
	_ = hc.conn.SetDeadline(d)
}

// detach writes one Detach (best effort), reads and drops what the holder
// still sends until it closes or wait passes, and closes the connection.
func (hc *viewHolderConn) detach(wait time.Duration) {
	hc.mu.Lock()
	hc.detaching = true
	hc.mu.Unlock()
	_ = hc.conn.SetWriteDeadline(time.Now().Add(min(viewDetachWrite, wait)))
	if wire.Write(hc.conn, wire.ToHolder, wire.TypeDetach, nil) == nil {
		_ = hc.conn.SetReadDeadline(time.Now().Add(wait))
		_, _ = io.Copy(io.Discard, hc.conn)
	}
	hc.conn.Close()
}

// attach sends the one Hello and reads the Welcome. It returns the reader
// with the Welcome as its first frame, or the end reason of a refusal, or
// neither when the desk side ended first.
func (r *ViewRelay) attach(hc *viewHolderConn, h ViewHolder, ticket string, bind wire.AttachBinding) (*welcomed, string) {
	hello, err := wire.EncodeHello(wire.Hello{
		Version: wire.ProtocolVersion, Ticket: ticket, Bind: &bind,
		Name: viewHelloName, Columns: viewHelloColumns, Rows: viewHelloRows,
	})
	if err != nil {
		return nil, viewwire.EndHolderRefused
	}
	deadline := time.Now().Add(r.cfg.HandshakeTimeout)
	hc.setDeadline(deadline)
	if err := wire.Write(hc.conn, wire.ToHolder, wire.TypeHello, hello); err != nil {
		if hc.ctx.Err() != nil {
			return nil, ""
		}
		return nil, viewwire.EndHolderUnreachable
	}
	rd := wire.NewReader(hc.conn, wire.ToClient)
	f, err := rd.Next()
	switch {
	case hc.ctx.Err() != nil:
		return nil, ""
	case err != nil && frameLayerError(err):
		return nil, viewwire.EndHolderProtocol
	case err != nil:
		var ne net.Error
		if errors.As(err, &ne) && ne.Timeout() {
			return nil, viewwire.EndHolderUnreachable
		}
		return nil, viewwire.EndHolderRefused
	case f.Type == wire.TypeNotice:
		if n, err := wire.DecodeNotice(f.Payload); err == nil && n.Reason == wire.ReasonRefusedBusy {
			return nil, viewwire.EndHolderBusy
		}
		return nil, viewwire.EndHolderRefused
	case f.Type != wire.TypeWelcome:
		return nil, viewwire.EndHolderRefused
	}
	w, err := wire.DecodeWelcome(f.Payload)
	if err != nil || w.Version != wire.ProtocolVersion || w.Role != wire.RoleViewer ||
		w.Lead != h.Lead || w.Epoch != h.Launch.Epoch {
		return nil, viewwire.EndHolderRefused
	}
	hc.setDeadline(time.Time{})
	return &welcomed{rd: rd, welcome: f}, ""
}

// welcomed is the holder's reader after a good Welcome, and that Welcome.
type welcomed struct {
	rd      *wire.Reader
	welcome wire.Frame
}

func frameLayerError(err error) bool {
	return errors.Is(err, wire.ErrUnknownType) || errors.Is(err, wire.ErrTooLarge) || errors.Is(err, wire.ErrTooSmall)
}

// relay copies the Welcome and then every frame of the holder onto the
// stream, as viewwire lines, one frame at a time. It returns the end reason
// of a holder-side end, or "" when the desk side ended (or the daemon closes
// the view).
func (r *ViewRelay) relay(ctx context.Context, hc *viewHolderConn, w *welcomed, enc *viewwire.Encoder, v *clientapi.ViewStream) string {
	f := w.welcome
	w.welcome = wire.Frame{}
	for {
		if ctx.Err() != nil {
			return ""
		}
		if err := enc.EachLine(f.Type, f.Payload, v.Send); err != nil {
			if errors.Is(err, viewwire.ErrLine) || errors.Is(err, viewwire.ErrTooLarge) {
				return viewwire.EndHolderProtocol
			}
			return ""
		}
		var err error
		if f, err = w.rd.Next(); err != nil {
			switch {
			case ctx.Err() != nil:
				return ""
			case frameLayerError(err):
				return viewwire.EndHolderProtocol
			}
			return viewwire.EndHolderEnded
		}
	}
}
