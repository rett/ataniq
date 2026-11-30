package homegate

import (
	"errors"
	"fmt"
	"time"
)

// Refusal is a refusal of the home: the error a Backend returns for a request
// it will not serve, and the error a client gets for one. The server signs it
// as a refused reply.
type Refusal struct {
	Code       string
	Detail     string
	Retry      bool
	RetryAfter time.Duration
}

// Error reports the code and detail.
func (r *Refusal) Error() string {
	if r.Detail == "" {
		return "homegate: refused: " + r.Code
	}
	return "homegate: refused: " + r.Code + ": " + r.Detail
}

// Is matches another refusal with the same code, so errors.Is(err,
// &Refusal{Code: CodeBusy}) tests a code.
func (r *Refusal) Is(target error) bool {
	t, ok := target.(*Refusal)
	return ok && t.Code == r.Code
}

// Errors of a gate connection.
var (
	// ErrUnauthenticated is a handshake that failed a check of the pins or a
	// signature, or a connection the server closed without a reply.
	ErrUnauthenticated = errors.New("homegate: unauthenticated")
	// ErrProtocol is a frame that breaks the protocol: an unsigned or badly
	// signed reply, an unexpected kind or an unknown sequence number.
	ErrProtocol = errors.New("homegate: protocol violation")
	// ErrSuperseded is a connection that a newer one from the same instance
	// replaced; reconnect and retry the same request id.
	ErrSuperseded = errors.New("homegate: superseded by a newer gate connection")
	// ErrKeepalive is a watch that went 45 s without a frame.
	ErrKeepalive = errors.New("homegate: no keepalive")
	// ErrClosed is a connection that is closed.
	ErrClosed = errors.New("homegate: connection closed")
)

func refuse(code, detail string, retry bool, after time.Duration) *Refusal {
	if len(detail) > MaxDetail {
		detail = detail[:MaxDetail]
	}
	return &Refusal{Code: code, Detail: detail, Retry: retry, RetryAfter: after}
}

func protocolf(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrProtocol, fmt.Sprintf(format, args...))
}
