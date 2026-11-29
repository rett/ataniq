package deskcontrol

import (
	"errors"
	"io"
	"time"

	"ataniq/internal/clientapi"
)

// Principal and ConnID are the desk principal and the connection ID of
// [clientapi].
type (
	Principal = clientapi.Principal
	ConnID    = clientapi.ConnID
)

// Target is a lead as the directory names it (the home's target, version 2).
// The package holds it as an opaque value and compares it for equality.
type Target string

// LaunchID is the full launch ID of a lead's launch. The package holds it as
// an opaque value and compares it for equality. The zero value says that the
// target has never been launched.
type LaunchID string

// maxIDLen caps a target and a launch ID.
const maxIDLen = 256

func validID(s string, empty bool) bool {
	if s == "" {
		return empty
	}
	if len(s) > maxIDLen {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < 0x21 || s[i] > 0x7e {
			return false
		}
	}
	return true
}

// The refusals of a call. Each is a state, not a crash: none of them has
// changed anything.
var (
	ErrNoConnection   = errors.New("deskcontrol: not the live control connection of the principal")
	ErrSecondControl  = errors.New("deskcontrol: the principal already has a control connection")
	ErrNoTarget       = errors.New("deskcontrol: no such target for this principal")
	ErrBadRequest     = errors.New("deskcontrol: the request is malformed")
	ErrUnknownToken   = errors.New("deskcontrol: unknown view token")
	ErrTooManyTokens  = errors.New("deskcontrol: too many view tokens outstanding")
	ErrRandomness     = errors.New("deskcontrol: no randomness")
	ErrConnContext    = errors.New("deskcontrol: the context does not carry the connection ID")
	errNilDirectory   = errors.New("deskcontrol: Config.Directory is required")
	errNilRandom      = errors.New("deskcontrol: Config.Rand is required")
	errNilClock       = errors.New("deskcontrol: Config.Now is required")
	errNegativeLimits = errors.New("deskcontrol: a limit is negative")
)

// Directory is the daemon's view of the directory rows. It is called with the
// package's lock held, so it must not call back into the [Desk].
type Directory interface {
	// Launch returns the current launch ID of a target that the principal
	// may control, and false for a target that is not a current row of the
	// principal's directory.
	Launch(p Principal, t Target) (LaunchID, bool)
}

// EventKind names an [Event].
type EventKind string

// The events the package reports.
const (
	EventSecondConn EventKind = "second-connection"
)

// Event is one thing that happened. It carries no code, no nonce and no text.
type Event struct {
	// Seq numbers the events of a [Desk] from 1, in the order they happened.
	// It is assigned under the Desk's mutex, while the sink is called after
	// the mutex is released, so two events of two calls may reach the sink
	// out of order: a journal orders them by Seq.
	Seq       uint64
	Kind      EventKind
	Principal Principal
	Conn      ConnID
	// Reason says what became of what the event is about.
	Reason string
	At     time.Time
}

// Limits are the numbers of the desk. A zero field takes its default.
type Limits struct {
	// MaxViewTokens caps the view tokens a control connection has not yet
	// used. Default 16.
	MaxViewTokens int
}

// The defaults of [Limits].
const (
	DefaultMaxViewTokens = 16
)

func (l Limits) withDefaults() (Limits, error) {
	if l.MaxViewTokens < 0 {
		return l, errNegativeLimits
	}
	if l.MaxViewTokens == 0 {
		l.MaxViewTokens = DefaultMaxViewTokens
	}
	return l, nil
}

// Config configures a [Desk].
type Config struct {
	// Now is the clock. It must carry a monotonic reading (time.Now does), so
	// that a step of the wall clock moves no deadline. A test passes a fake.
	Now func() time.Time
	// Rand draws view tokens; crypto/rand's reader in the daemon.
	Rand io.Reader
	// Directory answers which targets a principal may control, and at which
	// launch.
	Directory Directory
	// Sink hears of every [Event], after the lock is released. Nil drops them.
	Sink func(Event)
	// Limits are the numbers; a zero field takes its default.
	Limits Limits
}
