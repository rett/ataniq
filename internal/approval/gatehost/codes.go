package gatehost

import (
	"context"
	"errors"

	"ataniq/internal/approval/ownerwire"
	"ataniq/internal/approval/record"
	"ataniq/internal/seatgate"
)

// The codes the handler answers with. Each is of the grammar of
// [seatgate.ValidCode] and is never a text for a person.
const (
	// CodeUnknownOp answers an operation the handler does not serve.
	CodeUnknownOp = "unknown-op"
	// CodeBadParams answers params that the gate's strict reading or the
	// operation's decoder refuses.
	CodeBadParams = "bad-params"
	// CodeNotPinned answers a peer whose key the pin check does not know.
	CodeNotPinned = "not-pinned"
	// CodeUnavailable answers a call the service cannot take: it is closed,
	// stopped, or the call was cancelled.
	CodeUnavailable = "unavailable"
	// CodeDeadline answers a call whose deadline passed in the service.
	CodeDeadline = seatgate.CodeDeadline
	// CodeFailed answers anything else; the cause is in the log.
	CodeFailed = seatgate.CodeFailed
	// CodeDoorUnavailable answers a call the door could not serve.
	CodeDoorUnavailable = "door-unavailable"
	// CodeJournalReopened answers a call after which the journal was
	// reopened; the seat looks again.
	CodeJournalReopened = "journal-reopened"
)

// The codes of the pairing and key errors of the service, the same words the
// console knows them by.
const (
	CodeKeysUnavailable   = "keys-unavailable"
	CodeKeysFull          = "keys-full"
	CodeKeyUnknown        = "key-unknown"
	CodeKeyAmbiguous      = "key-ambiguous"
	CodePairingOpen       = "pairing-open"
	CodePairingNone       = "pairing-none"
	CodePairingExpired    = "pairing-expired"
	CodePairingChanged    = "pairing-changed"
	CodePairingRefused    = "pairing-refused"
	CodeCredentialInvalid = "credential-invalid"
)

// serviceWords are the words an error of the service may carry to be
// answered as they are: the codes of the service's own errors, and
// no other. An error carries its word in a method
//
//	GateCode() string
//
// found through [errors.As], as the genesis and chat ports' refusals do. The
// owner channel's adapter (package ownerchannel, gate.go) gives each of its
// errors that has a code of its own the word of this set that names it; the
// set is closed here, so a word outside it, which only an error that is not
// the service's can carry, is answered failed.
var serviceWords = map[string]bool{
	CodeUnavailable:                 true,
	ownerwire.CodeSeatConfirmNeeded: true,
	ownerwire.CodeOwnerRecovery:     true,
	CodeKeysUnavailable:             true,
	CodeKeysFull:                    true,
	CodeKeyUnknown:                  true,
	CodeKeyAmbiguous:                true,
	CodePairingOpen:                 true,
	CodePairingNone:                 true,
	CodePairingExpired:              true,
	CodePairingChanged:              true,
	CodePairingRefused:              true,
	CodeCredentialInvalid:           true,
	CodeDoorUnavailable:             true,
	CodeJournalReopened:             true,
	CodeBadParams:                   true,
	ownerwire.CodeChallengeStale:    true,
	ownerwire.CodeChallengesFull:    true,
	ownerwire.CodeAssertionInvalid:  true,
	ownerwire.CodeKeyRevoked:        true,
	ownerwire.CodeKeyProbation:      true,
	ownerwire.CodeClockBack:         true,
	ownerwire.CodeKindRefused:       true,
	ownerwire.CodeWaitFull:          true,
}

// controlWords are the words only seat.control answers (control.go), beside the service's
// words and the record refusals the gate passes on: a close of a window that
// is not the open one, an unlock of a desk that is not locked, an act on a
// principal that is not one of the host's desks. The set is closed: a word
// outside it, and outside the service's, is answered failed.
var controlWords = map[string]bool{
	ownerwire.CodeWindowChanged:            true,
	ownerwire.CodeNotLocked:                true,
	ownerwire.CodeUnknownDesk:              true,
	ownerwire.CodeRemovalTargetUnavailable: true,
}

// errServiceWord is the cause logged for an error of the service that carries
// a word outside [serviceWords], or an empty one. The word itself is not
// logged: the log holds only texts the handler chose.
var errServiceWord = errors.New("the service's error carries a word that is not one of its codes")

// passedRefusals are the refusal codes of the service that a seat is told as
// they are: the ones the pairing call, the reads, the login and the decision
// can meet. Any other refusal is answered failed.
var passedRefusals = map[record.Code]bool{
	record.CodeBindingMismatch:  true,
	record.CodeApprovalVoid:     true,
	record.CodeApprovalExpired:  true,
	record.CodeApprovalConsumed: true,
	record.CodeDecisionInvalid:  true,
	record.CodePreviousEpoch:    true,
	record.CodeReviewChanged:    true,
	record.CodeRecordInvalid:    true,
	record.CodeRecordTooLarge:   true,
}

// codeOf is the code to tell a seat of an error of the service. A refusal is
// looked at first, as the daemon's owner connection does, so that a refusal
// the door answered keeps its code; a cancelled call and an expired one come
// next; then the error's own word, if it carries one of [serviceWords]. Every
// other error, and an error with no word, is a failure.
func codeOf(err error) string {
	code, _ := codeAndCause(err)
	return code
}

// codeAndCause is [codeOf] and, for an error whose word is not of the set,
// the fixed cause to log in place of the error, which holds the word.
func codeAndCause(err error) (code string, cause error) {
	var re *record.Error
	switch {
	case errors.As(err, &re):
		if passedRefusals[re.Code] {
			return string(re.Code), nil
		}
		return CodeFailed, nil
	case errors.Is(err, context.Canceled):
		return CodeUnavailable, nil
	case errors.Is(err, context.DeadlineExceeded):
		return CodeDeadline, nil
	}
	var g interface{ GateCode() string }
	if errors.As(err, &g) {
		if w := g.GateCode(); serviceWords[w] {
			return w, nil
		}
		return CodeFailed, errServiceWord
	}
	return CodeFailed, nil
}
