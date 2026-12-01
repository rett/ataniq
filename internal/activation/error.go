package activation

import "fmt"

// Reason is the word of a refusal. The first four are the home's detail words
// (activation-off with a reason); the last three are the daemon's and the
// launcher's own.
type Reason string

// The reasons.
const (
	// ReasonAbsent: no record is installed (the owner has not activated, or root
	// deactivated).
	ReasonAbsent Reason = "absent"
	// ReasonInvalid: the record, its signature or its pin is damaged, untrusted
	// or not signed by the pinned signer.
	ReasonInvalid Reason = "invalid"
	// ReasonRollback: the record's epoch is lower than one already accepted, or
	// a second record reuses an accepted epoch.
	ReasonRollback Reason = "rollback"
	// ReasonOutOfScope: the home and project are not in the record's scope.
	ReasonOutOfScope Reason = "out-of-scope"
	// ReasonMismatch: a pinned member differs from the caller's own value.
	ReasonMismatch Reason = "mismatch"
	// ReasonPhase: the record's phase does not allow the operation.
	ReasonPhase Reason = "phase"
	// ReasonBuildMismatch: an executable does not hash to the record's build.
	ReasonBuildMismatch Reason = "build-mismatch"
)

// Error is a refusal. Its Detail names members and rules only: never a file's
// contents and never a path other than the three fixed ones.
type Error struct {
	Reason Reason
	Detail string
}

// The sentinels, one per reason; errors.Is(err, ErrRollback) is true for every
// *Error of that reason.
var (
	ErrAbsent        error = &Error{Reason: ReasonAbsent}
	ErrInvalid       error = &Error{Reason: ReasonInvalid}
	ErrRollback      error = &Error{Reason: ReasonRollback}
	ErrOutOfScope    error = &Error{Reason: ReasonOutOfScope}
	ErrMismatch      error = &Error{Reason: ReasonMismatch}
	ErrPhase         error = &Error{Reason: ReasonPhase}
	ErrBuildMismatch error = &Error{Reason: ReasonBuildMismatch}
)

// Error returns the reason, then the detail.
func (e *Error) Error() string {
	if e.Detail == "" {
		return "activation: " + string(e.Reason)
	}
	return "activation: " + string(e.Reason) + ": " + e.Detail
}

// Is matches a sentinel of the same reason.
func (e *Error) Is(target error) bool {
	t, ok := target.(*Error)
	return ok && t.Detail == "" && t.Reason == e.Reason
}

func refuse(r Reason, format string, args ...any) *Error {
	return &Error{Reason: r, Detail: fmt.Sprintf(format, args...)}
}

func invalid(format string, args ...any) *Error { return refuse(ReasonInvalid, format, args...) }
