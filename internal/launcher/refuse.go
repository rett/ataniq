package launcher

import (
	"errors"
	"fmt"

	"ataniq/internal/assignment/launchrec"
	"ataniq/internal/launcher/brokerwire"
)

// Refusal is an operation the launcher refused: a code of the closed list of
// brokerwire and a detail that never holds record bytes, key material or file
// content.
type Refusal struct {
	Code   string
	Detail string
}

func (r *Refusal) Error() string {
	if r.Detail == "" {
		return "launcher: refused: " + r.Code
	}
	return "launcher: refused: " + r.Code + ": " + r.Detail
}

// refuse returns a refusal with a formatted detail.
func refuse(code, format string, args ...any) *Refusal {
	return &Refusal{Code: code, Detail: brokerwire.Detail(fmt.Sprintf(format, args...))}
}

// refusalOf returns err as a refusal: itself when it is one, a launchrec reason
// as its code, anything else unavailable.
func refusalOf(err error) *Refusal {
	var r *Refusal
	if errors.As(err, &r) {
		return r
	}
	var le *launchrec.Error
	if errors.As(err, &le) {
		return &Refusal{Code: reasonCode(le.Reason), Detail: brokerwire.Detail(le.Detail)}
	}
	return refuse(brokerwire.CodeUnavailable, "internal error")
}

// reasonCode maps a launchrec reason to the broker's code of the same name; a
// reason the broker has no code for (a replay's, never a check's) is malformed.
func reasonCode(r launchrec.Reason) string {
	switch r {
	case launchrec.ReasonBadSignature:
		return brokerwire.CodeBadSignature
	case launchrec.ReasonForeignLog:
		return brokerwire.CodeForeignLog
	case launchrec.ReasonForeignInstance:
		return brokerwire.CodeForeignInstance
	case launchrec.ReasonOtherBoot:
		return brokerwire.CodeOtherBoot
	case launchrec.ReasonExpired:
		return brokerwire.CodeExpired
	case launchrec.ReasonNameMismatch:
		return brokerwire.CodeNameMismatch
	case launchrec.ReasonDecisionMissing:
		return brokerwire.CodeDecisionMissing
	}
	return brokerwire.CodeMalformed
}
