package ownerchannel

import (
	"ataniq/internal/approval/gatehost"
	"ataniq/internal/approval/ownerwire"
)

// This file is the service's adapter to the seat gate's handler (package
// gatehost). The handler imports nothing of this package: it names the
// values of its ports in package ownerwire and reads the code of an error of
// the service from the error itself, in a method
//
//	GateCode() string
//
// found through errors.As, as it reads the genesis and chat ports' refusals.
// This file holds the other half: the errors of the service that have a code
// of their own carry it, and the service is held to every port the handler
// takes.

var (
	_ gatehost.Port         = (*Service)(nil)
	_ gatehost.SeatPort     = (*Service)(nil)
	_ gatehost.WaitPort     = (*Service)(nil)
	_ gatehost.ChatWaitPort = (*Service)(nil)
	_ gatehost.PairPort     = (*Service)(nil)
	_ gatehost.LoginPort    = (*Service)(nil)
)

// gateError is an error of the service that has a code of its own: its text
// is the sentinel's and its word the one the seat is told. Every sentinel is
// a pointer, so that errors.Is and == find the sentinel itself, and the
// package's other errors are not gateErrors and carry no word.
type gateError struct {
	text string
	code string // set once, by init, from gateWords
}

// gateErr makes the sentinel with text. The sentinels that have a code of
// their own are the ones of gateWords, which gives each its word; a
// sentinel made here and not named there carries none.
func gateErr(text string) error { return &gateError{text: text} }

// Error is the sentinel's own text, which holds nothing a caller sent.
func (e *gateError) Error() string { return e.text }

// GateCode is the code the seat gate answers the error with, or "" for an
// error that has none (the handler answers that failed).
func (e *gateError) GateCode() string { return e.code }

// gateWords maps each sentinel of the service that has a code of its own to
// the word the seat gate answers it with, in the order the gate's handler
// once looked for them. Each word is one of the handler's closed set; a test
// of this package holds the table to the codes the handler answers, and every
// exported sentinel of the package to this table or to a failure. ErrNotSeat,
// which the handler never causes, and the package's other errors have no word.
var gateWords = []struct {
	err  error
	code string
}{
	{ErrClosed, gatehost.CodeUnavailable},
	{ErrStopped, gatehost.CodeUnavailable},
	{ErrOwnerRecovery, "owner-recovery-needed"},
	{ErrEnrolled, ownerwire.CodeSeatConfirmNeeded},
	{ErrKeysUnavailable, gatehost.CodeKeysUnavailable},
	{ErrKeysFull, gatehost.CodeKeysFull},
	{ErrKeyUnknown, gatehost.CodeKeyUnknown},
	{ErrKeyAmbiguous, gatehost.CodeKeyAmbiguous},
	{ErrPairingOpen, gatehost.CodePairingOpen},
	{ErrNoPairing, gatehost.CodePairingNone},
	{ErrPairingExpired, gatehost.CodePairingExpired},
	{ErrPairingChanged, gatehost.CodePairingChanged},
	{ErrPairRefused, gatehost.CodePairingRefused},
	{ErrCredentialInvalid, gatehost.CodeCredentialInvalid},
	{ErrDoorUnavailable, gatehost.CodeDoorUnavailable},
	{ErrJournalReopened, gatehost.CodeJournalReopened},
	{ErrSeatParams, gatehost.CodeBadParams},
	{ErrChallengeStale, ownerwire.CodeChallengeStale},
	{ErrChallengesFull, ownerwire.CodeChallengesFull},
	{ErrAssertionInvalid, ownerwire.CodeAssertionInvalid},
	{ErrKeyRevoked, ownerwire.CodeKeyRevoked},
	{ErrKeyProbation, ownerwire.CodeKeyProbation},
	{ErrClockBack, ownerwire.CodeClockBack},
	{ErrKindRefused, ownerwire.CodeKindRefused},
	{ErrWaitFull, ownerwire.CodeWaitFull},
	{ErrWaitRecovery, gatehost.CodeUnavailable},
}

// init gives each sentinel of gateWords its word. It runs once, before any
// goroutine of the package, and a table that is not made of gateErrors, names
// one twice or gives an empty word stops the program: the table is code.
func init() {
	for _, w := range gateWords {
		e, ok := w.err.(*gateError)
		if !ok || e.code != "" || w.code == "" {
			panic("ownerchannel: gateWords names an error that cannot take a word")
		}
		e.code = w.code
	}
}
