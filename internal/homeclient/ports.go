package homeclient

import (
	"context"

	"ataniq/internal/assignment"
	"ataniq/internal/homegate"
)

// RegistryHeader is the header of the version 3 registry (N1 section 1.4).
type RegistryHeader struct {
	Version     int
	Authority   string
	Incarnation string
	HomeKeyID   string
	LedgerID    string
	LaunchLogID string
}

// RecordedLaunch is one launch-begin of the registry, in registry order.
type RecordedLaunch struct {
	// Line is the embedded signed binding, with its LF.
	Line []byte
	// Outcome is "" while the launch is pending, else the word the registry
	// wrote: launched, adopted, failed, abandoned or expired-unsent.
	Outcome string
	// Reason is the reason that came with the outcome, if any.
	Reason string
}

// Outcome is an outcome this package asks the registry to record.
type Outcome struct {
	Key    assignment.Key
	Role   string
	Launch assignment.LaunchID
	// Outcome is "abandoned" (reason "never-sent"), "expired-unsent", or the
	// outcome a later binding's supersedes names.
	Outcome string
	Reason  string
	// RecoveredFromLog marks an outcome taken from the home's log because the
	// registry had lost it.
	RecoveredFromLog bool
}

// Inhibition is a durable refusal of starts for a key. Only the owner's
// disposition lifts it, not this package.
type Inhibition struct {
	Key    assignment.Key
	Reason string
	Detail string
	Launch *assignment.LaunchID
}

// The reasons of an Inhibition this package writes.
const (
	InhibitUnitWithoutRecord = "unit-without-record"
	InhibitRegistryBehind    = "registry-behind"
)

// Registry is this package's view of the daemon's version 3 registry. N1-09
// owns the file and the composition adapts it. Every method is safe for
// concurrent use. An inhibition written through Inhibit must survive a restart
// of the daemon: C7 and C9 cannot be worked out again once the gap is closed.
type Registry interface {
	Header() (RegistryHeader, error)
	// Launches returns every launch-begin in registry order.
	Launches() ([]RecordedLaunch, error)
	// BeginLaunchBound writes the launch-begin of a signed binding.
	BeginLaunchBound(line []byte) error
	RecordOutcome(Outcome) error
	Inhibit(Inhibition) error
	Inhibitions() ([]Inhibition, error)
}

// Units is the read-only unit inspector (N6 S6). Its source is the launcher's
// inspect, which verifies a signed launch record before it answers (N2), so
// the inspector is given the record line of the launch whose unit it asks
// about. The launcher client implements it (internal/launcher/client,
// (*Client).Present).
type Units interface {
	// Present says whether a unit of the launch the record line binds exists.
	// An error counts as present.
	Present(ctx context.Context, line []byte, unitName string) (bool, error)
}

// Consumed is the launcher's consumed-name record, the one launcher call this
// package makes. A nil Consumed means the launcher is not there yet: every
// caught-up record is treated as possibly used.
type Consumed interface {
	// Consumed says whether the launcher consumed the holder unit's name. An
	// error counts as used.
	Consumed(ctx context.Context, holderUnit string) (bool, error)
}

// WitnessSession is the witness session a home holds.
type WitnessSession struct {
	SessionKeyID string
	Fence        uint64
}

// Witness checks a witness view against the pinned witness key. N1-05 defines
// the receipt; internal/homewitness implements the port.
type Witness interface {
	// Verify checks fresh_receipt of view and, when challenge is not nil, that
	// the receipt answers it. It returns the session the receipt names.
	Verify(view homegate.WitnessView, challenge *[32]byte) (WitnessSession, error)
}

// Clock reads CLOCK_BOOTTIME.
type Clock interface {
	BoottimeNS() uint64
}

// The kinds of Disposition.
const (
	DispositionUnitWithoutRecord = "unit-without-record"
	DispositionRegistryBehind    = "registry-behind"
	DispositionRegistryAhead     = "registry-ahead"
	DispositionOutcomeRecovered  = "outcome-recovered-from-log"
	DispositionBindingMismatch   = "binding-mismatch"
)

// Disposition is an owner notice: something only the owner can settle.
type Disposition struct {
	Kind string
	// Detail names members and checks, never a key, a signature or record
	// bytes.
	Detail string
	Key    *assignment.Key
	Launch *assignment.LaunchID
}

// Notices receives the owner notices.
type Notices interface {
	Raise(Disposition)
}

// The states of the daemon's own reading of the activation record.
const (
	ActivationAbsent  = "absent"
	ActivationValid   = "valid"
	ActivationInvalid = "invalid"
)

// LocalActivation is what the daemon's own local read of the activation record
// found (N6 S4). The zero value is absent.
type LocalActivation struct {
	State  string
	Digest string
}
