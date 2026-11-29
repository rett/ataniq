package checkpoint

import (
	"time"

	"ataniq/internal/assignment"
)

// ReasonKind distinguishes refusal and conflict causes for the startup gate.
type ReasonKind string

const (
	InvalidRequest      ReasonKind = "invalid request"
	HomeMismatch        ReasonKind = "foreign home key"
	Unauthorized        ReasonKind = "unauthorized"
	KeyRoleConflict     ReasonKind = "overlapping key roles"
	NotEnrolled         ReasonKind = "slot not enrolled"
	MutationConflict    ReasonKind = "mutation ID reused"
	Superseded          ReasonKind = "receipt superseded"
	PredecessorMismatch ReasonKind = "predecessor mismatch"
	SessionConflict     ReasonKind = "session conflict"
	EnrollmentConflict  ReasonKind = "enrollment conflict"
	CounterExhausted    ReasonKind = "counter exhausted"
	InvalidSuccessor    ReasonKind = "invalid successor"

	// The refusals of yield, reclaim and the advance hold. Their spellings are
	// the codes the witness signs on the link.
	PolicyOff          ReasonKind = "policy-off"
	LeaseLive          ReasonKind = "lease-live"
	CapReached         ReasonKind = "cap-reached"
	ClassMismatch      ReasonKind = "class-mismatch"
	LaunchHeadBehind   ReasonKind = "launch-head-behind"
	HoldUnacknowledged ReasonKind = "hold-unacknowledged"
	NoticeNotReady     ReasonKind = "notice-not-ready"
	// ReclaimsChanged refuses a reclaim-ack made against reclaims other than
	// the ones on the slot now: the owner reads status again.
	ReclaimsChanged ReasonKind = "reclaims-changed"
)

// Reason supports errors.As and unwraps to ErrRefused or ErrStale. RetryAfter
// is set by a witness called in process on a lease-live refusal; the link
// carries only the code, and a home reads the remaining lease instead.
type Reason struct {
	Kind       ReasonKind
	RetryAfter time.Duration
}

func (r *Reason) Unwrap() error {
	switch r.Kind {
	case MutationConflict, Superseded, PredecessorMismatch, ReclaimsChanged, SessionConflict, EnrollmentConflict, CounterExhausted, InvalidSuccessor:
		return ErrStale
	default:
		return ErrRefused
	}
}
func (r *Reason) Error() string { return r.Unwrap().Error() + ": " + string(r.Kind) }

// Comparison describes two heads at startup. Retired uses the same spelling
// as the slot status. A sequence difference alone cannot establish ancestry.
type Comparison string

const (
	Equal      Comparison = "equal"
	HomeBehind Comparison = "home behind"
	HomeAhead  Comparison = "home ahead"
	Fork       Comparison = "fork"
	Unknown    Comparison = "unknown"
)

// Compare takes an independently replayed home head and an authenticated
// witness state. Missing or malformed evidence is Unknown. A valid tombstone
// takes precedence over the local head. Conflicting ledger identities or
// digests at a known sequence (including genesis) are forks. HomeBehind and
// HomeAhead report sequence order only. Before using either for recovery,
// replay the longer journal through the shorter head's sequence and compare
// the digest there. Divergent journals can also have unequal lengths.
// Each retained position comes from an authenticated receipt for this witness.
// A state behind retained evidence cannot establish a safe starting point.
func Compare(home assignment.Checkpoint, witness State, retained ...uint64) Comparison {
	for _, position := range retained {
		if witness.JournalSequence < position {
			return Unknown
		}
	}
	if !validState(witness) {
		return Unknown
	}
	if witness.Status == Retired {
		return Retired
	}
	if !textOK(home.Authority) || !textOK(home.Store) || !textOK(home.Incarnation) || !textOK(home.LedgerID) || !digestOK(home.Digest) {
		return Unknown
	}
	w := witness.Head
	if home.Authority != w.Authority || home.Store != w.Store || home.Incarnation != w.Incarnation || home.LedgerID != w.LedgerID {
		return Fork
	}
	if home.Sequence == 0 {
		ledger, _ := assignment.NewLedger(witness.Header) // validState checked the header.
		if home != ledger.Checkpoint() {
			return Fork
		}
	}
	switch {
	case home == w:
		return Equal
	case home.Sequence < w.Sequence:
		return HomeBehind
	case home.Sequence > w.Sequence:
		return HomeAhead
	default:
		return Fork
	}
}
