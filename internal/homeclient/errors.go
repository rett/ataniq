package homeclient

import (
	"errors"
	"fmt"
	"unicode/utf8"

	"ataniq/internal/homegate"
)

// The reasons of an [*Error], which are also the refusal words of
// [Client.StartAllowed].
const (
	ReasonPinIncomplete     = "home-pin-incomplete"
	ReasonUnreachable       = "home-unreachable"
	ReasonUnauthenticated   = "home-unauthenticated"
	ReasonRegistryAhead     = "registry-ahead"
	ReasonRegistryBehind    = "registry-behind"
	ReasonRegistryWrite     = "registry-write"
	ReasonActivationOff     = "activation-off"
	ReasonActivationInvalid = "activation-invalid"
	ReasonActivationMiss    = "activation-mismatch"
	ReasonInhibited         = "inhibited"
	ReasonWitnessStale      = "witness-stale"
	ReasonLaunchPending     = "launch-pending"
	ReasonPredecessorOpen   = "predecessor-open"
	ReasonBindingMismatch   = "binding-mismatch"
	ReasonBindDeadline      = "bind-deadline"
	ReasonExpiredUnsent     = "expired-unsent"
	ReasonSessionReplaced   = "session-replaced"
	ReasonExpired           = "expired"
	ReasonRefused           = "refused"
	ReasonServeCheck        = "serve-check"
	// ReasonSnapshotBehind: after the one refresh the snapshot's launch log is
	// still below the record a live read is for (the live source).
	ReasonSnapshotBehind = "snapshot-behind"
	// ReasonRowMissing: the snapshot has no single, decodable row for the key
	// (the live source).
	ReasonRowMissing = "row-missing"
)

// MaxDetail bounds the detail of an [*Error].
const MaxDetail = 256

// Error is a refusal of this package. Detail names members and checks and
// never a key, a signature, a receipt or record bytes.
type Error struct {
	Reason string
	Detail string
	// Retry says that the same request may succeed later: after a launch check
	// or a new bind, not by itself.
	Retry bool
	// Code is the home's code for a refusal of Reason "refused".
	Code string

	cause error
}

// The sentinels, one per reason: errors.Is(err, ErrX) holds for every *Error
// of that reason.
var (
	// ErrBindDeadline means the command expired before any bind bytes were sent.
	ErrBindDeadline      error = &Error{Reason: ReasonBindDeadline}
	ErrPinIncomplete     error = &Error{Reason: ReasonPinIncomplete}
	ErrUnreachable       error = &Error{Reason: ReasonUnreachable}
	ErrUnauthenticated   error = &Error{Reason: ReasonUnauthenticated}
	ErrRegistryAhead     error = &Error{Reason: ReasonRegistryAhead}
	ErrRegistryBehind    error = &Error{Reason: ReasonRegistryBehind}
	ErrRegistryWrite     error = &Error{Reason: ReasonRegistryWrite}
	ErrActivationOff     error = &Error{Reason: ReasonActivationOff}
	ErrActivationInvalid error = &Error{Reason: ReasonActivationInvalid}
	ErrActivationMiss    error = &Error{Reason: ReasonActivationMiss}
	ErrInhibited         error = &Error{Reason: ReasonInhibited}
	ErrWitnessStale      error = &Error{Reason: ReasonWitnessStale}
	ErrLaunchPending     error = &Error{Reason: ReasonLaunchPending}
	ErrPredecessorOpen   error = &Error{Reason: ReasonPredecessorOpen}
	ErrBindingMismatch   error = &Error{Reason: ReasonBindingMismatch}
	ErrExpiredUnsent     error = &Error{Reason: ReasonExpiredUnsent}
	ErrSessionReplaced   error = &Error{Reason: ReasonSessionReplaced}
	ErrExpired           error = &Error{Reason: ReasonExpired}
	ErrRefused           error = &Error{Reason: ReasonRefused}
	// ErrServeCheck matches a [*ServeError] and the refusal "serve-check" of
	// StartAllowed.
	ErrServeCheck error = &Error{Reason: ReasonServeCheck}
	// ErrSnapshotBehind and ErrRowMissing are the refusals of the live source.
	ErrSnapshotBehind error = &Error{Reason: ReasonSnapshotBehind}
	ErrRowMissing     error = &Error{Reason: ReasonRowMissing}
)

var (
	// ErrNotManaged is wrapped by the refusal of New for a registry that is
	// not a managed one for these pins: another version, another instance or
	// another home.
	ErrNotManaged = errors.New("homeclient: the registry is not this daemon's managed registry")
	// ErrNoRecord is a stop for a launch the verified registry does not hold.
	ErrNoRecord = errors.New("homeclient: the registry holds no such launch")
	// ErrBadRequest is a bind request the client cannot build a body from.
	ErrBadRequest = errors.New("homeclient: invalid bind request")
)

func (e *Error) Error() string {
	s := "homeclient: " + e.Reason
	if e.Code != "" {
		s += " (" + e.Code + ")"
	}
	if e.Detail != "" {
		s += ": " + e.Detail
	}
	return s
}

// Is reports whether target is an *Error of the same reason.
func (e *Error) Is(target error) bool {
	t, ok := target.(*Error)
	return ok && t.Reason == e.Reason
}

// Unwrap returns the refusal of the home under a reason "refused".
func (e *Error) Unwrap() error { return e.cause }

// retryable says whether a reason is one a later attempt can clear.
func retryable(reason string) bool {
	switch reason {
	case ReasonUnreachable, ReasonRegistryBehind, ReasonWitnessStale, ReasonLaunchPending,
		ReasonExpiredUnsent, ReasonSessionReplaced, ReasonSnapshotBehind:
		return true
	}
	return false
}

// bound cuts s to MaxDetail bytes at a rune boundary.
func bound(s string) string {
	if len(s) <= MaxDetail {
		return s
	}
	s = s[:MaxDetail]
	for len(s) > 0 && !utf8.ValidString(s) {
		s = s[:len(s)-1]
	}
	return s
}

func fail(reason, format string, args ...any) *Error {
	return &Error{Reason: reason, Detail: bound(fmt.Sprintf(format, args...)), Retry: retryable(reason)}
}

// refusedBy turns a refusal of the home into an *Error that keeps its code.
func refusedBy(r *homegate.Refusal) *Error {
	return &Error{Reason: ReasonRefused, Code: r.Code, Detail: bound(r.Detail), Retry: r.Retry, cause: r}
}

// ServeError is the refusal of the serve check: the registry holds something
// that does not verify. It is the one start-up refusal.
type ServeError struct {
	Detail string
}

func (e *ServeError) Error() string {
	if e.Detail == "" {
		return "homeclient: serve check failed"
	}
	return "homeclient: serve check failed: " + e.Detail
}

// Is matches [ErrServeCheck].
func (e *ServeError) Is(target error) bool {
	t, ok := target.(*Error)
	return ok && t.Reason == ReasonServeCheck
}

func serveFail(format string, args ...any) *ServeError {
	return &ServeError{Detail: bound(fmt.Sprintf(format, args...))}
}
