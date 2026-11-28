package clientapi

import (
	"context"
	"encoding/hex"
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
