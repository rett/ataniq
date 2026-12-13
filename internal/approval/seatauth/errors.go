package seatauth

import (
	"errors"

	"ataniq/internal/approval/ownerwire"
)

// The errors of the seat's authentication, found with errors.Is. Each has a
// fixed text, which begins "seatauth:" and holds nothing a caller sent, and
// most carry the word the seat gate answers it with in a method
//
//	GateCode() string
//
// which the gate's handler (package gatehost) finds through errors.As. The
// words are literal strings or values of package ownerwire: this package
// imports no package of the gate. [ErrNotSeat], [ErrPrincipal] and [ErrGate]
// carry no word: they are mistakes of the daemon's, never of a seat, and the
// gate answers them failed. The random source's error and the admin-only
// [ErrNotEnrolled] also have no seat gate word.
//
// An error that wraps one of these keeps its cause for errors.Is, a check of
// package credkind, an error of the list of keys or another fixed error of
// this package, and its text is the sentinel's, a colon and the cause's.
var (
	ErrOwnerRecovery = wordErr("seatauth: owner recovery needed", ownerwire.CodeOwnerRecovery)
	ErrEnrolled      = wordErr("seatauth: first enrollment already completed", ownerwire.CodeSeatConfirmNeeded)
	// ErrNotEnrolled refuses an add before the first pairing.
	ErrNotEnrolled = errors.New("seatauth: not-enrolled")
	// ErrKeysUnavailable says the list of keys cannot be used: there is no
	// store, or it is damaged, not private, or stopped after a failed write.
	// Nothing is added to a list that cannot be read, and an unreadable list
	// is never taken for an empty one.
	ErrKeysUnavailable = wordErr("seatauth: the list of deciding keys cannot be used", "keys-unavailable")
	// ErrKeysFull says the list holds as many credentials as it may, revoked
	// ones included.
	ErrKeysFull = wordErr("seatauth: the list of deciding keys is full", "keys-full")
	// ErrKeyUnknown says no credential has the id named, or none of the
	// caller's principal does.
	ErrKeyUnknown = wordErr("seatauth: no credential has this id", "key-unknown")
	// ErrPairingOpen says a pairing is open and the start was not asked to
	// replace it.
	ErrPairingOpen = wordErr("seatauth: a pairing is already open", "pairing-open")
	// ErrNoPairing says no credential waits to be confirmed or rejected.
	ErrNoPairing = wordErr("seatauth: no credential waits at the desk", "pairing-none")
	// ErrPairingExpired says the credential waited for its ten minutes and no
	// longer; the pairing is over.
	ErrPairingExpired = wordErr("seatauth: the pending credential expired", "pairing-expired")
	// ErrPairingChanged says the credential named (by its pending id) is not
	// the one pending now: the pairing was replaced, or ran out and another
	// took its place. Nothing was changed.
	ErrPairingChanged = wordErr("seatauth: the pending credential is not the one named", "pairing-changed")
	// ErrPairRefused says the seat's presentation was refused for the code or
	// for the state of the pairing: a wrong, used, burnt or expired code, no
	// pairing, or a credential already pending. It never says which.
	ErrPairRefused = wordErr("seatauth: the pairing code was refused", "pairing-refused")
	// ErrCredentialInvalid says the credential is not one that can be put on
	// the list: its id or its key is not of the form, its registration does
	// not hold, or it is on the list already.
	ErrCredentialInvalid = wordErr("seatauth: the credential cannot be used", "credential-invalid")
	// ErrSeatParams says params of the seat gate are not of their form: an
	// envelope (a challenge id, an assertion's lengths) the gate should not
	// have passed on, which burns nothing, or a frame whose content is wrong,
	// found after the challenge was taken and burnt.
	ErrSeatParams = wordErr("seatauth: the params are not of their form", "bad-params")
	// ErrChallengeStale says no outstanding challenge of this kind and gate
	// session has the id given (it is unknown, used, expired, of another
	// session or principal, or was dropped by a restart), or the frame is not
	// the one the challenge was drawn for.
	ErrChallengeStale = wordErr("seatauth: no outstanding challenge has this id, or the frame is not the one it was drawn for", ownerwire.CodeChallengeStale)
	// ErrChallengesFull says every room for a decision challenge is taken and
	// none can be replaced.
	ErrChallengesFull = wordErr("seatauth: every decision challenge is taken", ownerwire.CodeChallengesFull)
	// ErrAssertionInvalid says the assertion names another credential than
	// the challenge's, or did not verify, for any reason. The error wraps the
	// check that failed, an error of package credkind, for the log; it never
	// holds a byte of the assertion.
	ErrAssertionInvalid = wordErr("seatauth: the assertion was not accepted", ownerwire.CodeAssertionInvalid)
	// ErrKeyRevoked says the credential is on the list of deciding keys and
	// revoked.
	ErrKeyRevoked   = wordErr("seatauth: the credential was revoked", ownerwire.CodeKeyRevoked)
	ErrKeyProbation = wordErr("seatauth: credential probation prevents this key change", ownerwire.CodeKeyProbation)
	ErrClockBack    = wordErr("seatauth: the clock is before the newest record", ownerwire.CodeClockBack)
	// ErrKindRefused says the credential's stored kind is not a kind the
	// verifier knows ("unverified" included), or not one the caller's policy
	// accepts.
	ErrKindRefused = wordErr("seatauth: the credential's kind is not accepted", ownerwire.CodeKindRefused)

	// ErrNotSeat says the call did not come from a seat.
	ErrNotSeat = errors.New("seatauth: the call is not from a seat")
	// ErrPrincipal says a principal the caller gave is not of its form
	// ([record.ValidPrincipalID], or empty). It is a mistake of the caller,
	// never of a seat.
	ErrPrincipal = errors.New("seatauth: the principal is not 1 to 64 lower-case letters, digits and dashes")
	// ErrGate says the gate's own values are not of their form. It is a
	// mistake of the daemon, never of a seat.
	ErrGate = errors.New("seatauth: the gate's instance, origin or relying party id is not of its form")
)

// errRandom says the random source of the challenges failed or kept repeating
// itself. It has no word.
var errRandom = errors.New("seatauth: the random source of the challenges failed")

// wordError is an error of this package that has a word of its own: its text
// is the sentinel's, and its word the one the seat is told. Every sentinel is
// a pointer, so that errors.Is and == find the sentinel itself.
type wordError struct {
	text string
	word string
}

func wordErr(text, word string) error { return &wordError{text: text, word: word} }

// Error is the sentinel's own text, which holds nothing a caller sent.
func (e *wordError) Error() string { return e.text }

// GateCode is the word the seat gate answers the error with.
func (e *wordError) GateCode() string { return e.word }
