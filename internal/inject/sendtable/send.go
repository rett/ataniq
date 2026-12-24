// Package sendtable holds the send table: the runtime, version, permission
// mode and managed settings file that a message may be sent to, each row a
// candidate or qualified. Sendable reads it.
//
// It is apart from the table of tested versions in package versions. A tested
// version says only that the fence can read the version's screens. A send row
// says that sending under that one configuration is on trial or qualified. A
// row counts only for a version the tested table lists. The send table has no
// row yet, so nothing is sendable. The managed holder of a dev launch build
// calls Sendable at each start (cmd/ataniq-holder/managed_inject_linux.go)
// and takes messages only for a key it accepts.
//
// A candidate row counts only in a dev launch build. That is decided when the
// package is built, by the constant sendCandidates: send_devlaunch.go, built
// only with linux and the ataniq_devlaunch tag, derives it from hostlayout.Mode,
// and send_release.go sets it false in every other build. No caller can name
// the build. The package's own tests reach rows through the unexported
// sendable, and a test holds that no other code calls it.
//
// The package is pure: it does no input or output, starts nothing and keeps no
// state.
package sendtable

import (
	"errors"

	"ataniq/internal/inject/versions"
)

// SendKey names what a message may be sent to: one runtime, in one version
// and one permission mode, started under one managed settings file.
type SendKey struct {
	// Runtime is the runtime's key, as in versions.Entry.
	Runtime string
	// Version is the exact version. A row has no other spellings.
	Version string
	// PermissionMode is the name of the permission mode, as the runtime
	// spells it.
	PermissionMode string
	// SettingsSHA256 is the SHA-256 of the managed settings file, 64
	// lower-case hex digits.
	SettingsSHA256 string
}

// SendState says how far the sending of messages is qualified for a row.
type SendState string

const (
	// SendCandidate is a row on trial. It counts only in a dev launch build.
	SendCandidate SendState = "candidate"
	// SendQualified is a row whose qualification passed. It counts in every
	// build.
	SendQualified SendState = "qualified"
)

// SendRow is one row of the send table.
type SendRow struct {
	SendKey
	State SendState
}

// sendTable lists every combination a message may be sent to. It has no row
// yet.
var sendTable []SendRow

// Sendable returns nil when the send table has a row for exactly this key and
// the row counts in this build. Every other answer is an error that begins
// "not sendable: " and gives the reason in words for a person, in printable
// ASCII and without any value of the key.
func Sendable(key SendKey) error {
	return sendable(sendTable, key, sendCandidates)
}

// sendable is Sendable over the rows given, with candidates saying whether a
// candidate row counts.
func sendable(rows []SendRow, key SendKey, candidates bool) error {
	if key.Runtime == "" || key.Version == "" || key.PermissionMode == "" || key.SettingsSHA256 == "" {
		return notSendable("the lead's runtime, version, permission mode or managed settings file is not known")
	}
	// The reason names the first part of the key that no row goes along with.
	var runtime, version, mode bool
	for _, r := range rows {
		if r.SendKey == key {
			if _, ok := versions.Lookup(key.Runtime, key.Version); !ok {
				return notSendable("the injection is not tested with this version of the lead's runtime")
			}
			return r.State.counts(candidates)
		}
		sameRuntime := r.Runtime == key.Runtime
		sameVersion := sameRuntime && r.Version == key.Version
		runtime = runtime || sameRuntime
		version = version || sameVersion
		mode = mode || sameVersion && r.PermissionMode == key.PermissionMode
	}
	switch {
	case mode:
		return notSendable("sending messages is not qualified with the managed settings file this lead was started with")
	case version:
		return notSendable("sending messages is not qualified for this lead's permission mode")
	case runtime:
		return notSendable("sending messages is not qualified for this version of the lead's runtime")
	}
	return notSendable("sending messages is not qualified for this lead's runtime")
}

// counts returns nil when a row of this state may be used, candidates saying
// whether a candidate row counts.
func (s SendState) counts(candidates bool) error {
	switch {
	case s == SendQualified, s == SendCandidate && candidates:
		return nil
	case s == SendCandidate:
		return notSendable("sending messages to this kind of lead is still on trial, and only a dev launch build may do it")
	}
	return notSendable("the send table does not say whether sending messages to this kind of lead is qualified")
}

func notSendable(reason string) error { return errors.New("not sendable: " + reason) }
