package clientapi

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"unicode/utf8"
)

// ConnID identifies one connection of a [ManagedServer] for its whole life. The
// server draws it from 128 random bits when it takes the stream, and puts it
// in the context of every handler call ([ConnFromContext]) and in the call of
// [ManagedOptions].OnClose. It is the key that a caller holds per-connection
// state under. It is never sent to the peer in clear: the peer is told only
// the short display form, [ConnID.Short].
type ConnID [16]byte

// IsZero reports whether id is the zero value, which the server never draws.
func (id ConnID) IsZero() bool { return id == ConnID{} }

// Short returns the display form of id, the first 4 bytes in hex. It does not
// identify a connection to anyone but a person comparing two screens.
func (id ConnID) Short() string { return hex.EncodeToString(id[:4]) }

// String returns [ConnID.Short], so that a log line or an error built with %v
// or %s never carries the whole ID.
func (id ConnID) String() string { return id.Short() }

type connIDKey struct{}

// ConnFromContext returns the ID of the connection that a managed handler call
// belongs to. It is set by [ManagedServer.ServeConn] for every call of
// [ManagedHandler] and of the gate; it is absent from a context that did not
// come from there.
func ConnFromContext(ctx context.Context) (ConnID, bool) {
	id, ok := ctx.Value(connIDKey{}).(ConnID)
	return id, ok && !id.IsZero()
}

// CloseReason tells why a connection ended, as [ManagedOptions].OnClose
// reports it. The first cause that the server saw is the one reported.
type CloseReason string

// The reasons a connection ends.
const (
	// CloseEnded: the peer closed the stream, a read or write failed, or the
	// peer sent a line that ends the connection (one over the request cap, or
	// a frame that the connection's kind does not accept).
	CloseEnded CloseReason = "ended"
	// CloseIdle: no complete request line arrived within the idle timeout.
	CloseIdle CloseReason = "idle"
	// CloseShutdown: the context of [ManagedServer.ServeConn] ended.
	CloseShutdown CloseReason = "shutdown"
	// CloseLiveness: a control connection did not echo a liveness frame in
	// time, or the frame could not be written.
	CloseLiveness CloseReason = "liveness"
	// CloseParent: a view stream ended because its parent control connection
	// ended.
	CloseParent CloseReason = "parent"
	// CloseEndedByDaemon: the daemon ended the connection
	// ([ManagedServer.End]), as a desk lock does.
	CloseEndedByDaemon CloseReason = "ended-by-daemon"
)

// Admitted is the result that a [ManagedHandler] returns for an operation
// whose effect is already admitted: the daemon has recorded the command and
// its control admission, and the effect runs or has run. The server sends it
// as the result. Before it releases it, the server checks only that the
// principal is the same and the connection is live, not the capabilities: an
// effect that happened is reported as a receipt, not turned into "forbidden"
// by a capability that changed meanwhile. Any other result keeps the full
// recheck. Return it only with a nil error body; with an error body the
// ordinary error rules apply.
type Admitted struct {
	// CommandID is the stable ID of the command, 1 to 64 printable ASCII
	// characters.
	CommandID string `json:"command_id"`
	// Admission names the control admission, 1 to 64 printable ASCII
	// characters.
	Admission string `json:"admission"`
	// Receipt is the outcome and its evidence, as the handler chose it. It is
	// omitted when nil.
	Receipt any `json:"receipt,omitempty"`
}

// admittedOf returns the receipt in result, if result is one.
func admittedOf(result any) (Admitted, bool) {
	switch r := result.(type) {
	case Admitted:
		return r, true
	case *Admitted:
		if r != nil {
			return *r, true
		}
	}
	return Admitted{}, false
}

// valid reports whether the receipt names its command and admission.
func (a Admitted) valid() bool {
	return validRequestID(a.CommandID) && validRequestID(a.Admission)
}

// The frames of a desk stream that are not requests. A frame is a JSON object
// with a "frame" member, in place of "op", and the protocol name of version 2.
const (
	// FrameOpen is the first frame of every stream of a server that has a
	// [ControlGate]: it declares the stream's kind. It carries a request_id,
	// which the answer echoes, and the "kind" member; a view stream also
	// carries "token". The answer is an ordinary response whose result is an
	// [OpenResult], or "forbidden", after which the stream is closed.
	FrameOpen = "open"
	// FrameLiveness is sent by the server on a control stream at an interval
	// (the "seq" member counts from 1), and echoed back by the peer with the
	// same "seq". It is not a request: it is never answered, never counted as
	// one and never moves the idle deadline. A peer that does not echo it in
	// time loses its stream, with [CloseLiveness].
	FrameLiveness = "liveness"
)

// The kinds of desk stream that [FrameOpen] declares.
const (
	// KindControl is the stream of the desk's broker: one per principal, the
	// only one that may issue operations, and the parent of view streams.
	KindControl = "control"
	// KindViewStream is a child of a control stream. It carries frames for
	// one target, accepts no request and ends when its parent ends.
	KindViewStream = "view-stream"
)

// ControlGate is the seam between this package and the owner of control
// state (the daemon's desk control). This package owns the frame kinds and the
// connection's life; the gate owns the decisions. A gate is called from
// connection goroutines, concurrently, with a context that carries the
// connection's ID ([ConnFromContext]) and ends with the connection, and its
// calls must return when it ends. A panic in a gate call refuses the stream.
type ControlGate interface {
	// OpenControl asks whether a control stream of principal p, with ID id,
	// may open. A non-nil error refuses it: the peer is answered "forbidden"
	// (the error's text is not sent) and the stream is closed, and OnClose does
	// not run for it. A nil result admits it: the gate holds whatever it
	// records for id until OnClose names it. This is where a second control
	// stream of a principal is refused, and where the gate closes the
	// first one's window.
	OpenControl(ctx context.Context, p Principal, id ConnID) error
	// ResolveView maps the token that a new view stream of principal p
	// presents to the issuing control stream, target and launch.
	// A non-nil error refuses the stream. The server also
	// checks that the parent is a live control stream of the same principal.
	ResolveView(ctx context.Context, p Principal, token string) (ViewGrant, error)
}

// ViewGrant is what a view token stands for.
type ViewGrant struct {
	// Parent is the ID of the control stream that issued the token.
	Parent ConnID
	// Target is the one target the view stream carries.
	Target string
	// Launch is the gate's opaque, nonempty launch ID at issuance.
	Launch string
	// GracefulEnd asks End to let the view producer send its final line
	// under the server's write timeout before closing the transport.
	GracefulEnd bool
}

// Keep the launch intent and connection ID out of diagnostics.
func (ViewGrant) String() string     { return "clientapi.ViewGrant{redacted}" }
func (v ViewGrant) GoString() string { return v.String() }

// OpenResult is the result of an accepted [FrameOpen].
type OpenResult struct {
	// Kind is the kind the stream opened as.
	Kind string `json:"kind"`
	// Conn is the stream's display ID, [ConnID.Short].
	Conn string `json:"conn"`
}

// maxViewToken is the longest view token the open frame may carry.
const maxViewToken = 256

// frame is a parsed frame.
type frame struct {
	name      string
	requestID string // open
	kind      string // open
	token     string // open, view-stream
	seq       uint64 // liveness
}

// parseFrame reads one line that may be a frame. isFrame is false when the line
// has no "frame" member (or is not a JSON object at all): it is then to be read
// as a request. When isFrame is true, fail is set when the frame is not
// well-formed, and f.requestID is the frame's request ID when it has a valid
// one.
func parseFrame(line []byte) (f frame, isFrame bool, fail *ErrorBody) {
	trimmed := bytes.TrimSpace(line)
	if !utf8.Valid(trimmed) || len(trimmed) == 0 || trimmed[0] != '{' {
		return f, false, nil
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(trimmed, &fields) != nil || fields == nil {
		return f, false, nil
	}
	if _, ok := fields["frame"]; !ok {
		return f, false, nil
	}
	invalid := &ErrorBody{Code: CodeInvalidRequest, Message: msgInvalidRequest}
	if repeatsKey(trimmed) {
		return f, true, invalid
	}
	str := func(name string) (string, bool) {
		raw, ok := fields[name]
		if !ok || len(raw) == 0 || raw[0] != '"' {
			return "", false
		}
		var s string
		if json.Unmarshal(raw, &s) != nil {
			return "", false
		}
		return s, true
	}
	if id, ok := str("request_id"); ok && validRequestID(id) {
		f.requestID = id
	}
	if proto, ok := str("protocol"); !ok || proto != ProtocolV2 {
		if ok {
			return f, true, &ErrorBody{Code: CodeUnsupportedProtocol, Message: msgUnsupportedProtocol, SupportedProtocols: []string{ProtocolV2}}
		}
		return f, true, invalid
	}
	if _, claim := fields["principal"]; claim {
		return f, true, &ErrorBody{Code: CodeForbidden, Message: msgForbidden}
	}
	f.name, _ = str("frame")
	switch f.name {
	case FrameOpen:
		if f.requestID == "" {
			return f, true, invalid
		}
		var ok bool
		if f.kind, ok = str("kind"); !ok {
			return f, true, invalid
		}
		_, hasToken := fields["token"]
		switch {
		case f.kind == KindControl && !hasToken:
		case f.kind == KindViewStream && hasToken:
			f.token, ok = str("token")
			if !ok || len(f.token) > maxViewToken || !validRequestIDChars(f.token) {
				return f, true, invalid
			}
		default:
			return f, true, invalid
		}
	case FrameLiveness:
		raw, ok := fields["seq"]
		if !ok || json.Unmarshal(raw, &f.seq) != nil || f.seq == 0 {
			return f, true, invalid
		}
	default:
		return f, true, invalid
	}
	return f, true, nil
}

// validRequestIDChars reports whether s is one or more printable ASCII
// characters, of any length up to the caller's cap.
func validRequestIDChars(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] > 0x7e {
			return false
		}
	}
	return true
}
