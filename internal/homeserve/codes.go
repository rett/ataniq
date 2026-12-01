package homeserve

import (
	"errors"
	"strings"
	"time"

	"ataniq/internal/enrollment"
	"ataniq/internal/homegate"
)

// BusyRetryAfter is the wait of a busy refusal (N1 section 2.6).
const BusyRetryAfter = 250 * time.Millisecond

// refusal builds a refusal whose detail is bounded to homegate.MaxDetail. A
// detail names members and rules only: never a key, a signature, a record
// line or a path.
func refusal(code, detail string, retry bool, after time.Duration) *homegate.Refusal {
	if len(detail) > homegate.MaxDetail {
		detail = strings.ToValidUTF8(detail[:homegate.MaxDetail], "")
	}
	return &homegate.Refusal{Code: code, Detail: detail, Retry: retry, RetryAfter: after}
}

func refusedFenced() *homegate.Refusal {
	return refusal(homegate.CodeWitnessFenced, "the witness shows another session or a higher fence", false, 0)
}

// refuse maps an error of the store, or of the issue function, to the refusal
// the gate sends, and fences the backend on the store's fenced refusal. A
// *homegate.Refusal passes unchanged.
func (b *Backend) refuse(err error) *homegate.Refusal {
	b.observe(err)
	return refusalOf(err)
}

// refusalOf maps a store reason to its code (the comments of the reasons in
// internal/enrollment name them). The detail is the reason's fixed text, never
// the error under it.
func refusalOf(err error) *homegate.Refusal {
	var r *homegate.Refusal
	if errors.As(err, &r) {
		return r
	}
	var e *enrollment.Error
	if !errors.As(err, &e) {
		return refusal(homegate.CodeHomeClosed, "the home cannot serve this request", true, 0)
	}
	detail := string(e.Reason)
	switch e.Reason {
	case enrollment.Busy:
		return refusal(homegate.CodeBusy, detail, true, BusyRetryAfter)
	case enrollment.WitnessFenced, enrollment.Retired:
		return refusal(homegate.CodeWitnessFenced, detail, false, 0)
	case enrollment.WitnessStale:
		return refusal(homegate.CodeWitnessStale, detail, true, 0)
	case enrollment.RequestConflict:
		return refusal(homegate.CodeRequestConflict, detail, false, 0)
	case enrollment.EpochExhausted:
		return refusal(homegate.CodeEpochExhausted, detail, false, 0)
	case enrollment.InvalidLaunch:
		return refusal(homegate.CodeMalformed, detail, false, 0)
	}
	// Closed, Interrupted, IdentityMismatch and anything else: the store is
	// stopped or cannot answer now.
	return refusal(homegate.CodeHomeClosed, detail, true, 0)
}
