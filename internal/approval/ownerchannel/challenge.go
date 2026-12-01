package ownerchannel

import "ataniq/internal/approval/seatauth"

// The bounds of the challenges of the seat gate (docs/design/seat-gate.md,
// "The store"). The store itself is package seatauth's, and these are its
// values.
const (
	// ChallengeLife is how long a challenge may be used, measured with the
	// clock's reading as [Config].Now gives it, monotonic part included, as
	// the pairing's times are.
	ChallengeLife = seatauth.ChallengeLife
	// MaxDecisionChallenges is the most decision challenges outstanding at
	// once. A 33rd is refused [ErrChallengesFull], unless one expired or is
	// replaced.
	MaxDecisionChallenges = seatauth.MaxDecisionChallenges
	// MaxLoginChallenges is the most login challenges outstanding at once.
	// A login challenge is never refused for room: the oldest is dropped.
	MaxLoginChallenges = seatauth.MaxLoginChallenges
)

// The errors of the seat gate's challenges, found with errors.Is. Each has a
// fixed text that holds nothing a caller sent; the gate answers each with
// the code of package ownerwire that names it. The store's own errors are
// package seatauth's, and [mapAuth] turns each into the one of these.
var (
	// ErrChallengeStale says no outstanding challenge of this kind and gate
	// session has the id given (it is unknown, used, expired, of another
	// session, or was dropped by a restart), or the frame is not the one
	// the challenge was drawn for (ownerwire.CodeChallengeStale).
	ErrChallengeStale = gateErr("ownerchannel: no outstanding challenge has this id, or the frame is not the one it was drawn for")
	// ErrChallengesFull says every room for a decision challenge is taken
	// and none can be replaced (ownerwire.CodeChallengesFull).
	ErrChallengesFull = gateErr("ownerchannel: every decision challenge is taken")
)
