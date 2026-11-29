package homegate

import (
	"context"
	"net"
	"time"
)

// Session is one authenticated gate connection, as the server shows it to the
// Backend.
type Session struct {
	// ID counts the server's connections, from 1.
	ID uint64
	// T is the connection's transcript hash. Every signed reply is bound to it.
	T Transcript
	// UID is the peer's user id, the enrolled daemon's.
	UID uint32
}

// Challenge is the challenge of a nonce-bound witness read for this
// connection (section 2.4).
func (s Session) Challenge(nonce []byte) [32]byte { return s.T.Challenge(nonce) }

// Backend is what the home implements to serve a gate. Every method takes a
// context that ends when the connection closes, when a newer connection
// supersedes it, or at the method's server-side deadline. A method refuses
// with a [*Refusal]; any other error is sent as home-closed.
//
// Methods are called one at a time for a connection and may run at the same
// time for two connections. A Backend must make bind-launch idempotent by
// request id: the client retries the same request after a timeout or a
// superseded connection and must get the stored record.
type Backend interface {
	// Ready makes the witness read of the handshake. The server calls it once
	// per connection, only after the daemon's proof verified, and answers with
	// ready from what it returns.
	Ready(ctx context.Context, s Session) (ReadyBody, error)
	// Snapshot serves a snapshot. The reply's snapshot may be up to 256 KiB.
	Snapshot(ctx context.Context, s Session, req SnapshotRequest) (SnapshotBody, error)
	// BindLaunch serves bind-launch. The server gives it 5 s.
	BindLaunch(ctx context.Context, s Session, req BindLaunchBody) (Raw, error)
	// LookupLaunch serves lookup-launch. The server has checked the request's
	// form and that Limit is at most [MaxLookupLimit].
	LookupLaunch(ctx context.Context, s Session, req LookupLaunchRequest) (LookupLaunchBody, error)
	// Watch opens the stream of changes after the given sequences. The channel
	// carries a Change when either sequence moves, and the backend closes it to
	// end the watch; the server cancels ctx when the connection closes.
	Watch(ctx context.Context, s Session, req WatchRequest) (<-chan Change, error)
}

// Default limits (section 2.7).
const (
	DefaultHandshakeTimeout = 2 * time.Second
	DefaultFrameTimeout     = 2 * time.Second
	DefaultBindTimeout      = 5 * time.Second
	DefaultReadyTimeout     = 5 * time.Second
	DefaultKeepaliveEvery   = 15 * time.Second
	DefaultRequestDeadline  = 10 * time.Second
	DefaultKeepaliveTimeout = 45 * time.Second
	// MaxGateConnections is how many gate connections the home allows from
	// the daemon's user id.
	MaxGateConnections = 2
)

// Retry policy of a client that sends bind-launch, for the home client
// (internal/homeclient) to apply. A timed-out bind-launch is retried with the
// same request id after each wait, then fails with home-unreachable; a
// reconnect waits from ReconnectBackoffMin, doubling, up to ReconnectBackoffMax.
var (
	BindRetryWaits      = []time.Duration{250 * time.Millisecond, time.Second, 2 * time.Second}
	ReconnectBackoffMin = 100 * time.Millisecond
	ReconnectBackoffMax = 5 * time.Second
)

// Listener is the part of net.Listener that Serve uses.
type Listener interface {
	Accept() (net.Conn, error)
	Close() error
}
