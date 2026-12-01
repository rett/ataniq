// Package seatauth is the authentication of the seat, the owner's phone: the
// login, the store of the challenges the daemon draws for the phone to sign,
// the check of an assertion against a key of the paired list, the memory of
// the sign counters, and the pairing, whose seat side is redeemed through
// package seatpair.
//
// It decides nothing and journals nothing. It binds a challenge to a gate
// session and a principal, and proves that a paired key signed it at this
// gate's origin and relying party id. What a challenge is about, a card's
// decision today, is the caller's business: package ownerchannel builds the
// frame of a decision, checks it against its record and writes the journal,
// and calls this package for the rest. It is a leaf so that a command that may
// not import the owner channel (a managed daemon's control gate, a root's
// pairing) can serve the same login and pairing with the same rules.
//
// # What it holds
//
// A [Store] holds the outstanding challenges, in memory only: 32 decision
// challenges and 16 login challenges at most, each good for [ChallengeLife]
// and one use, found only by the gate session and principal it was drawn for.
// An [Auth], made with [New], holds one Store, the counter memory and the one
// pairing, so a restart, which makes a new Auth, drops every challenge and the
// pairing, and the owner starts again.
//
// The seat's side of an Auth has the signatures of package gatehost's
// LoginPort and PairPort, which this package does not import: SeatLoginChallenge,
// SeatLogin and PairPresent. The desk's side of the pairing (PairStart,
// PairStatus, PairConfirm and PairReject) is without authorisation: the caller
// checks who may start, confirm or reject, and holds its own lock around the
// call. For a caller that makes decisions the helpers of a decision are
// exported: the seat-only rule ([SeatOnly]), the gate's form ([CheckGate]),
// the assertion's bounds ([AssertionShaped]), the key lookup, the kind policy
// and the counter.
//
// # Errors
//
// Every refusal is an exported sentinel whose text begins "seatauth:" and holds
// nothing a caller sent, and whose method GateCode gives the word the seat gate
// answers it with, a literal or a value of package ownerwire, so that the
// gate's handler reads it through errors.As without this package importing the
// handler. See errors.go.
//
// # Locks
//
// The Store's one lock guards its entries and takes no other. The Auth's
// counter lock makes the compare and the raise of a sign counter one step, reads
// the list of keys again under it, and takes no other lock of the Auth; the
// pairing's lock guards the pairing and is taken before the list is read, never
// while the counter lock is held. The caller keeps its own lock for what writes
// the list of keys (ownerchannel's pmu), taken before any of these. No lock of
// this package is held across a call out but the list of keys, the clock and the
// callbacks of [Config] (Notice, NoticeAbout and SeatLog), which take no lock of
// their caller.
//
// # Imports
//
// A file of this package imports the standard library and packages seatkeys,
// credkind, seatpair, ownerwire and record, and nothing that opens a socket or
// runs a program. It names no path, account or unit, and no build constraint of
// it names a tag. The files that name a type of package seatkeys, which is built
// for Linux only, end in _linux.go.
package seatauth
