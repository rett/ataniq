package launchrec

import (
	"fmt"

	"ataniq/internal/assignment"
	"ataniq/internal/unitid"
)

// The words and limits of the launch log.
const (
	// Namespace is the SSHSIG namespace of a launch record. The message the
	// home signs also starts with it and a NUL byte.
	Namespace = "ataniq.assignment.launch.v1"
	// ChainDomain is the domain of the chain hash.
	ChainDomain = "ataniq.launch.chain.v1"
	// Format is the header's format word.
	Format = "ataniq-launch-log"
	// Schema is the schema of the header and of the record.
	Schema = 1
	// DaemonStore is the holder's store word of a managed daemon.
	DaemonStore = "ataniqd"
	// MaxRecordBytes is the longest record line, without its LF.
	MaxRecordBytes = 8 << 10
	// MaxHeaderBytes is the longest header line, without its LF.
	MaxHeaderBytes = 1 << 10
	// StartWindowNS is how long after issue a record may start a unit, in
	// nanoseconds of CLOCK_BOOTTIME.
	StartWindowNS = 60_000_000_000
	// MaxRequestBytes is the longest bind-launch request body that
	// RequestDigest takes: the limit of a homegate frame.
	MaxRequestBytes = 64 << 10

	// DecisionKindSeatStart is the only kind of decision of schema 1.
	DecisionKindSeatStart = "seat-start"

	maxSignatureBytes = 2 << 10
	maxOutcomeBytes   = 32
	maxCardIDBytes    = 48
	cardIDPrefix      = "cc-"
	timeLayout        = "2006-01-02T15:04:05Z"
)

// Reason is the closed set of reasons a refusal has.
type Reason string

// The reasons of a refusal.
const (
	// ReasonMalformed: the bytes are not a canonical header or record of
	// schema 1, or a value is outside its rule.
	ReasonMalformed Reason = "malformed"
	// ReasonBadSignature: the signature does not verify under the pinned
	// key in the launch namespace.
	ReasonBadSignature Reason = "bad-signature"
	// ReasonNameMismatch: the unit does not derive from the record's tuple.
	ReasonNameMismatch Reason = "name-mismatch"
	// ReasonForeignLedger: the header names another ledger.
	ReasonForeignLedger Reason = "foreign-ledger"
	// ReasonForeignLog: the record belongs to another log.
	ReasonForeignLog Reason = "foreign-log"
	// ReasonForeignInstance: the record is for another daemon authority or
	// incarnation.
	ReasonForeignInstance Reason = "foreign-instance"
	// ReasonOtherBoot: the record was issued on another boot.
	ReasonOtherBoot Reason = "other-boot"
	// ReasonExpired: the start window of the record is over, or has not
	// begun.
	ReasonExpired Reason = "expired"
	// ReasonDecisionMissing: a lead record has no decision.
	ReasonDecisionMissing Reason = "decision-missing"
	// ReasonTorn: the file's last line has no LF.
	ReasonTorn Reason = "torn"
	// ReasonCorrupt: a complete line of the log fails a check of the replay.
	ReasonCorrupt Reason = "corrupt"
	// ReasonEpochExhausted: a role's epoch counter is at its maximum.
	ReasonEpochExhausted Reason = "epoch-exhausted"
)

// Error is every refusal of this package.
type Error struct {
	Reason Reason
	// Detail names the members and checks that failed. It holds no key,
	// signature or record bytes.
	Detail string
	// Offset is, for ReasonTorn, the byte offset where the torn line
	// starts: the length of the complete prefix of the file.
	Offset int

	cause error
}

// The sentinels, one per reason. errors.Is(err, ErrX) is true for every
// *Error of that reason, and for a corrupt replay error also for the reason
// of the check that failed under it.
var (
	ErrMalformed       error = &Error{Reason: ReasonMalformed}
	ErrBadSignature    error = &Error{Reason: ReasonBadSignature}
	ErrNameMismatch    error = &Error{Reason: ReasonNameMismatch}
	ErrForeignLedger   error = &Error{Reason: ReasonForeignLedger}
	ErrForeignLog      error = &Error{Reason: ReasonForeignLog}
	ErrForeignInstance error = &Error{Reason: ReasonForeignInstance}
	ErrOtherBoot       error = &Error{Reason: ReasonOtherBoot}
	ErrExpired         error = &Error{Reason: ReasonExpired}
	ErrDecisionMissing error = &Error{Reason: ReasonDecisionMissing}
	ErrTorn            error = &Error{Reason: ReasonTorn}
	ErrCorrupt         error = &Error{Reason: ReasonCorrupt}
	ErrEpochExhausted  error = &Error{Reason: ReasonEpochExhausted}
)

func (e *Error) Error() string {
	s := "launchrec: " + string(e.Reason)
	if e.Detail != "" {
		s += ": " + e.Detail
	}
	if e.cause != nil {
		s += " (" + e.cause.Error() + ")"
	}
	return s
}

// Is reports whether target is an *Error of the same reason, so that the
// sentinels match.
func (e *Error) Is(target error) bool {
	t, ok := target.(*Error)
	return ok && t.Reason == e.Reason
}

// Unwrap returns the refusal under a corrupt replay error, if any.
func (e *Error) Unwrap() error { return e.cause }

const maxDetail = 256

func fail(r Reason, format string, args ...any) *Error {
	d := fmt.Sprintf(format, args...)
	if len(d) > maxDetail {
		d = d[:maxDetail]
	}
	return &Error{Reason: r, Detail: d}
}

func malformed(format string, args ...any) *Error {
	return fail(ReasonMalformed, format, args...)
}

// Header is line 1 of the launch log. It names the ledger the log serves.
type Header struct {
	// Authority is the ledger authority: 64 lower-case hex digits, the
	// instance authority of the daemon the home serves.
	Authority string `json:"authority"`
	// Format is Format.
	Format string `json:"format"`
	// Incarnation is the ledger incarnation: 32 lower-case hex digits.
	Incarnation string `json:"incarnation"`
	// KeyID is the home key's OpenSSH SHA-256 fingerprint.
	KeyID string `json:"key_id"`
	// LedgerID is the ledger's ID: 32 lower-case hex digits.
	LedgerID string `json:"ledger_id"`
	// LogID names this log: 32 lower-case hex digits.
	LogID string `json:"log_id"`
	// Schema is Schema.
	Schema int `json:"schema"`
	// Store is the ledger's store.
	Store string `json:"store"`
}

// LedgerRef is the ledger checkpoint a record was issued under.
type LedgerRef struct {
	Digest   string `json:"digest"`
	LedgerID string `json:"ledger_id"`
	Sequence uint64 `json:"sequence,string"`
}

// Holder is the row's holder at issue: the executing daemon.
type Holder struct {
	Authority   string `json:"authority"`
	BindingID   string `json:"binding_id"`
	Incarnation string `json:"incarnation"`
	// Store is DaemonStore.
	Store string `json:"store"`
}

// Parent is the lead launch a coordinator lives under.
type Parent struct {
	LaunchIntent string `json:"launch_intent"`
	RoleEpoch    uint64 `json:"role_epoch,string"`
}

// Decision is the seat decision a launch rests on. The home copies it from
// the request and does not check the assertion behind it.
type Decision struct {
	CardID     string `json:"card_id"`
	CardSHA256 string `json:"card_sha256"`
	// DecidedAt is in UTC to the second, as 2006-01-02T15:04:05Z.
	DecidedAt string `json:"decided_at"`
	// Kind is DecisionKindSeatStart.
	Kind string `json:"kind"`
}

// Unit is the U1 name of the launch's holder unit and the digest it derives
// from.
type Unit struct {
	Name        string `json:"name"`
	TupleDigest string `json:"tuple_digest"`
}

// The outcomes the home signs in supersedes: the terminal outcomes a managed
// registry records for a launch (internal/leadregistry Outcome, without
// pending). The home client writes the word back to the registry when it
// recovers a lost outcome from the log (N1 section 1.4), so the home signs no
// other. The record's codec keeps its wider rule, of a-z and hyphen, for the
// lines already in a log.
var supersededOutcomes = []string{"launched", "adopted", "failed", "abandoned", "expired-unsent"}

// SupersededOutcome reports whether s is an outcome the home signs in
// supersedes: one the registry records.
func SupersededOutcome(s string) bool {
	for _, o := range supersededOutcomes {
		if s == o {
			return true
		}
	}
	return false
}

// SupersededOutcomes returns the outcomes SupersededOutcome accepts.
func SupersededOutcomes() []string {
	return append([]string(nil), supersededOutcomes...)
}

// Supersedes names the previous launch of the role, with the outcome the
// daemon reported for it.
type Supersedes struct {
	LaunchIntent string `json:"launch_intent"`
	// Outcome is 1 to 32 bytes of a-z and hyphen, and not "pending".
	Outcome   string `json:"outcome"`
	RoleEpoch uint64 `json:"role_epoch,string"`
}

// Session is the witness session the home held at issue.
type Session struct {
	Fence           uint64 `json:"fence,string"`
	SessionKeyID    string `json:"session_key_id"`
	WitnessRevision uint64 `json:"witness_revision,string"`
}

// WitnessView is the verified challenged read the issue relied on.
type WitnessView struct {
	FreshReceiptDigest string `json:"fresh_receipt_digest"`
	SentBoottimeNS     uint64 `json:"sent_boottime_ns,string"`
	SentRealtimeNS     uint64 `json:"sent_realtime_ns,string"`
}

// Record is one LaunchBound line of the launch log: every member of the
// schema-1 table and nothing else. Counters are decimal strings on the wire.
type Record struct {
	Schema       int    `json:"schema"`
	Sequence     uint64 `json:"sequence,string"`
	PreviousHash string `json:"previous_hash"`
	LogID        string `json:"log_id"`

	Ledger       LedgerRef       `json:"ledger"`
	Key          assignment.Key  `json:"key"`
	Head         assignment.Head `json:"head"`
	PublicDigest string          `json:"public_digest"`
	Holder       Holder          `json:"holder"`

	// Role is the canonical role text of a lead or a coordinator.
	Role string `json:"role"`
	// RoleEpoch and LaunchIntent are drawn by the home and name the launch.
	RoleEpoch    uint64 `json:"role_epoch,string"`
	LaunchIntent string `json:"launch_intent"`
	// Parent is present if and only if Role is a coordinator.
	Parent *Parent `json:"parent"`
	// Decision is null or the seat decision.
	Decision *Decision `json:"decision"`
	Unit     Unit      `json:"unit"`

	ProfileDigest      string `json:"profile_digest"`
	BootID             string `json:"boot_id"`
	IssuedBoottimeNS   uint64 `json:"issued_boottime_ns,string"`
	NotAfterBoottimeNS uint64 `json:"not_after_boottime_ns,string"`

	Supersedes  *Supersedes `json:"supersedes"`
	Session     Session     `json:"session"`
	WitnessView WitnessView `json:"witness_view"`

	ActivationDigest string `json:"activation_digest"`
	RequestID        string `json:"request_id"`
	RequestDigest    string `json:"request_digest"`

	// Signature is the SSHSIG armor of the home's signature. It is empty
	// only in the value passed to Seal.
	Signature string `json:"signature"`
}

// Tuple returns the U1 tuple of the launch: the executing daemon's authority
// and incarnation (the holder's), the role, its launch and the parent launch
// of a coordinator. The purpose is not in the tuple: it is the name's suffix.
func (r Record) Tuple() unitid.Tuple {
	t := unitid.Tuple{
		Authority:   r.Holder.Authority,
		Incarnation: r.Holder.Incarnation,
		Role:        r.Role,
		Launch:      unitid.Launch{Epoch: r.RoleEpoch, Intent: r.LaunchIntent},
	}
	if r.Parent != nil {
		t.Parent = &unitid.Launch{Epoch: r.Parent.RoleEpoch, Intent: r.Parent.LaunchIntent}
	}
	return t
}

// LaunchID returns the launch the record binds: its role epoch and intent.
func (r Record) LaunchID() assignment.LaunchID {
	return assignment.LaunchID{Epoch: r.RoleEpoch, Intent: r.LaunchIntent}
}

// WorkloadName returns the name of the launch's workload unit, which follows
// from the tuple's digest like the holder unit's (the record's unit.name).
func (r Record) WorkloadName() (string, error) {
	d, err := r.Tuple().Digest()
	if err != nil {
		return "", malformed("unit: the tuple is invalid: %v", err)
	}
	name, err := d.UnitName(unitid.Workload)
	if err != nil {
		return "", malformed("unit: %v", err)
	}
	return name, nil
}

// clone returns a copy that shares no pointer with r.
func (r Record) clone() Record {
	if r.Parent != nil {
		p := *r.Parent
		r.Parent = &p
	}
	if r.Decision != nil {
		d := *r.Decision
		r.Decision = &d
	}
	if r.Supersedes != nil {
		s := *r.Supersedes
		r.Supersedes = &s
	}
	return r
}
