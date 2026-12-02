package launchhandoff

import (
	"errors"
	"time"
)

// The bytes of the two messages and the bounds of their waits.
const (
	// Version is the only version of both messages.
	Version byte = 1
	// CodeReady is the code of the ready message.
	CodeReady byte = 1
	// SecretSize is the length of the launch secret, in bytes.
	SecretSize = 32
	// ReadySize is the length of the ready message: the version and the code.
	ReadySize = 2
	// HandoffSize is the length of the handoff message's data: the version and
	// the secret.
	HandoffSize = 1 + SecretSize
	// ReadyTimeout bounds the launcher's wait for the ready message.
	ReadyTimeout time.Duration = 10 * time.Second
	// HandoffTimeout bounds the holder's wait for the handoff message.
	HandoffTimeout time.Duration = 10 * time.Second
)

// dataRoom is the size of the buffer a message is received into: larger than
// either message, so that a longer one is seen as such.
const dataRoom = 64

// ErrRefused is wrapped by every refusal of the package: a caller tests this
// one sentinel.
var ErrRefused = errors.New("launchhandoff: refused")

// The refusals. The list is closed; none of them holds a byte of a message.
var (
	// ErrSize is a message whose data is not of the size its kind has.
	ErrSize = refusal("a message is not of its size")
	// ErrVersion is a message of another version, or a ready message of another
	// code.
	ErrVersion = refusal("a message is not of this version or code")
	// ErrRights is a message that does not carry the descriptors its kind
	// carries: none with the ready, exactly one with the handoff, and no other
	// control data.
	ErrRights = refusal("a message does not carry the expected descriptors")
	// ErrTruncated is a message whose data or control data did not fit.
	ErrTruncated = refusal("a message or its control data is truncated")
	// ErrNoMessage is end of file, a zero-length message, or no message before
	// the deadline.
	ErrNoMessage = refusal("no message came")
	// ErrNotMaster is a handoff whose descriptor is not a pseudo-terminal
	// master.
	ErrNotMaster = refusal("the descriptor is not a pseudo-terminal master")
	// ErrZeroSecret is a secret of all zero bytes, sent or received.
	ErrZeroSecret = refusal("the secret is all zero")
	// ErrNoDeadline is a file that cannot take a deadline: the wait would have
	// no bound.
	ErrNoDeadline = refusal("the file cannot take a deadline")
	// ErrSocket is a failure of the socket itself; it also wraps the system's
	// error.
	ErrSocket = refusal("the socket failed")
)

type refusalError struct{ what string }

func (e *refusalError) Error() string { return ErrRefused.Error() + ": " + e.what }
func (e *refusalError) Unwrap() error { return ErrRefused }

func refusal(what string) error { return &refusalError{what} }

// readyMessage returns the bytes of the ready message.
func readyMessage() [ReadySize]byte { return [ReadySize]byte{Version, CodeReady} }

// checkReady checks the data of a received ready message.
func checkReady(b []byte) error {
	switch {
	case len(b) == 0:
		return ErrNoMessage
	case len(b) != ReadySize:
		return ErrSize
	case b[0] != Version || b[1] != CodeReady:
		return ErrVersion
	}
	return nil
}

// checkHandoff checks the data of a received handoff message.
func checkHandoff(b []byte) error {
	switch {
	case len(b) == 0:
		return ErrNoMessage
	case len(b) != HandoffSize:
		return ErrSize
	case b[0] != Version:
		return ErrVersion
	}
	return nil
}

func allZero(b []byte) bool {
	var or byte
	for _, c := range b {
		or |= c
	}
	return or == 0
}
