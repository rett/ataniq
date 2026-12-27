// Package sendtable holds the send table: the runtime, version, permission
// mode, managed settings file and environment that a message may be sent to,
// each row a candidate or qualified. Sendable reads it.
//
// It is apart from the table of tested versions in package versions. A tested
// version says only that the fence can read the version's screens. A send row
// says that sending under that one configuration is on trial or qualified. A
// row counts only for a version the tested table lists. The send table has one
// row, a candidate. The managed holder of a dev launch build calls Sendable at
// each start (cmd/ataniq-holder/managed_inject_linux.go) and takes messages only
// for a key it accepts.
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
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"slices"
	"strings"

	"ataniq/internal/inject/versions"
)

// SendKey names what a message may be sent to: one runtime, in one version
// and one permission mode, started under one managed settings file and in one
// environment.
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
	// AgentEnvSHA256 is EnvSHA256 of the environment the agent was started
	// with. A client can draw another screen under another variable, so a row
	// holds only for the environment its screens were recorded in.
	AgentEnvSHA256 string
}

// EnvSHA256 is the hash of an environment for SendKey.AgentEnvSHA256: the
// SHA-256, 64 lower-case hex digits, of the NAME=VALUE entries, sorted, joined
// with a line feed, and one line feed at the end. The order of pairs does not
// count, as it does not for the profile digest. An entry must hold no line feed:
// the sandbox profile refuses a value with one.
func EnvSHA256(pairs []string) string {
	sum := sha256.Sum256([]byte(strings.Join(slices.Sorted(slices.Values(pairs)), "\n") + "\n"))
	return hex.EncodeToString(sum[:])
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

// sendTable lists every combination a message may be sent to.
var sendTable = []SendRow{
	// The managed Claude lead of the dev agent kit, on trial: it counts only in
	// a dev launch build. The settings file is
	// packs/claude/sandbox/dev/2.1.351/managed-settings.json, the environment
	// that of the kit's Claude profile.
	{SendKey: SendKey{
		Runtime:        "claude",
		Version:        "2.1.351",
		PermissionMode: "acceptEdits",
		SettingsSHA256: "8594871745a84d00107e2597021f47573d99b19ccf99077ff46fa7692bc5b6a2",
		AgentEnvSHA256: "4cd921f93fed5e118a47e8cc244b79f25025d3bfbc55f85d5bcb0693113a30d8",
	}, State: SendCandidate},
}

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
	if key.Runtime == "" || key.Version == "" || key.PermissionMode == "" || key.SettingsSHA256 == "" || key.AgentEnvSHA256 == "" {
		return notSendable("the lead's runtime, version, permission mode, managed settings file or environment is not known")
	}
	// The reason names the first part of the key that no row goes along with.
	var runtime, version, mode, settings bool
	for _, r := range rows {
		if r.SendKey == key {
			if _, ok := versions.Lookup(key.Runtime, key.Version); !ok {
				return notSendable("the injection is not tested with this version of the lead's runtime")
			}
			return r.State.counts(candidates)
		}
		sameRuntime := r.Runtime == key.Runtime
		sameVersion := sameRuntime && r.Version == key.Version
		sameMode := sameVersion && r.PermissionMode == key.PermissionMode
		runtime = runtime || sameRuntime
		version = version || sameVersion
		mode = mode || sameMode
		settings = settings || sameMode && r.SettingsSHA256 == key.SettingsSHA256
	}
	switch {
	case settings:
		return notSendable("sending messages is not qualified with the environment this lead was started with")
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
