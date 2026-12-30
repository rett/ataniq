// Package enrollment gates access to a managed assignment ledger. The owner
// provisions Binding outside the store and its restore domain. Keep the old
// root as evidence after a failure. Retire a doubtful identity through the
// owner administration capability and enroll a new key in a fresh empty root.
// A valid shorter prefix and a backup made
// at that prefix produce the same HomeBehind observation. Restoring both home
// and witness to the same point is undetectable without a newer outside record.
// The binding pins the root and the ledger by filesystem identifier and inode.
// An ordinary directory copy changes the inodes. A btrfs snapshot keeps them,
// but is another subvolume with another identifier. A reboot changes neither.
// On some filesystems, for example xfs, vfat and f2fs, the identifier follows
// the block device number.
// An offline clone preserving those identities, the credentials and all
// witness evidence cannot be distinguished locally. Likewise an equal ledger
// head alone cannot expose a witness-only rollback of session history.
// A restored witness exactly matching an outstanding signed intent's original
// predecessor is indistinguishable from one that never received that intent.
//
// Prepare creates the home ledger in place. Carry EncodePrepared's version-1
// JSON object to the owner. Its fields, in order, are version, epoch (a decimal
// string), witness_key and intent (padded standard base64 of the witness key
// and canonical checkpoint enrollment body), proof (proof of possession) and
// signature (the home signature over the preceding fields). Both signatures
// are unpadded base64url SSHSIG text. DecodePrepared requires the exact compact
// encoding, including field order, with no extra members or trailing newline.
// Submit returns a raw receipt: byte 1, a four-byte big-endian body length,
// the exact signed checkpoint body, then its unpadded base64url signature.
// Finalize authenticates this frame against the home stage and witness pin.
// ResumePrepared returns the same request after an interrupted Prepare.
// Retrying Finalize at genesis recovers the same binding after a lost return.
//
// WriteBinding and ReadBinding use a separate owner-protected restore domain.
// The version-2 binding document has version and binding members in that order.
// Its binding object uses the exported Binding field names in declaration order,
// with byte slices in padded standard base64 and the enrollment ID as 32 octets.
// Both operations verify the configured root and ledger identities and the
// header. A version-1 document pins device numbers (st_dev) in place of the
// filesystem identifiers. It is still read exactly and compared strictly, so a
// changed device number refuses. Nothing rewrites it and none is written anew.
// Records of different versions never match. A ceremony that an earlier version
// prepared cannot be finished: start it again in a new root.
//
// Start acquires a local lock, replays read-only, compares a challenged witness
// read and inspects staged evidence before its first witness mutation, the
// session claim. It confirms the claim before local cleanup and checks the
// named ledger again before admission. A staged CAS binds an occupied fence.
// A new claim cannot preserve its predecessor, so an uncommitted suffix
// requires owner reconciliation. A successful start
// is a startup decision. Actual dispatch still requires a live route fence.
// Close releases the local lock. Replacing a claimed session requires the
// owner's independent fencing and checkpoint.Administration.Release, except on
// the restart path.
//
// StartRestart is the restart path. After a crash the witness still holds the
// old session. With the owner's per-slot policy on, the new process first
// finishes the advance the old one staged, by submitting the proof the old
// session signed (a StagedSubmitter client), then waits until the witness's
// signed lease has run out and reclaims. Before it mutates anything it checks
// that the witness's lease covers the freshness bound F, and it refuses, with
// an owner action (see Action), when the policy is off, the cap is reached,
// the witness has seen a later launch log, or the stage belongs to a session
// that is no longer the witness's. A restarted or claiming home sends only
// identifiers of printable ASCII without a space. RetryAdvance repeats an
// interrupted advance in the same process, which still holds the session key.
// Shutdown is the clean stop: it stops issuing, yields the session to the
// witness, then closes, and with a stage pending it never yields.
//
// StartWithLaunchLog opens the home's launch log beside the ledger, under the
// same lock. The log (launches.v1.jsonl) lives in the state root; its head file
// (launches.head) lives in the installation binding directory, outside the
// root's restore domain, so a restored root meets a head file that is ahead of
// it. At start a torn tail is moved aside, the log is replayed and compared
// with the head file, and the refusals of that comparison keep the home down for
// the owner. BindLaunch is the log's only writer. The store fills the members of
// a record that are its own and copies the others, activation digest and
// decision included, from its caller's draft: it checks none of the conditions
// of a launch, which are the home service's. It reads no activation record, no
// boot ID and no clock but the one it was given.
package enrollment

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"

	"ataniq/internal/assignment"
	"ataniq/internal/checkpoint"
)

// Reason classifies observable failures. A clean record-boundary cut is
// indistinguishable from a rollback to the same head.
type Reason string

const (
	HomeBehind       Reason = "home behind"
	HomeAhead        Reason = "home ahead"
	Fork             Reason = "fork"
	Retired          Reason = "retired identity. Enroll afresh in a new empty root"
	Unknown          Reason = "unknown enrollment"
	Unreachable      Reason = "witness unavailable"
	Capacity         Reason = "witness capacity exhausted"
	MissingHeader    Reason = "missing ledger header"
	IdentityMismatch Reason = "store identity mismatch"
	Insecure         Reason = "unsafe store"
	Truncated        Reason = "incomplete ledger frame"
	Legacy           Reason = "legacy format"
	Corrupt          Reason = "invalid ledger"
	Interrupted      Reason = "interrupted checkpoint advance"
	Occupied         Reason = "session or store occupied"
	ClaimUncertain   Reason = "session claim outcome unknown"
	EnrollmentFailed Reason = "enrollment failed. This root cannot be used for this enrollment"
	Closed           Reason = "store closed"

	// The refusals of the witness's yield, reclaim and advance hold. Each
	// keeps its own reason so a caller can print the owner's next step.
	PolicyOff          Reason = "automatic reclaim is off for this slot"
	LeaseLive          Reason = "previous session still renewing"
	CapReached         Reason = "reclaim cap reached"
	ClassMismatch      Reason = "reclaim class refused"
	LaunchHeadBehind   Reason = "launch log behind the witness"
	HoldUnacknowledged Reason = "advance hold not acknowledged"
	NoticeNotReady     Reason = "witness notice path not ready"
	ReclaimsChanged    Reason = "reclaims changed since the owner read"

	// The refusals of the restart path itself.
	StageOtherSession Reason = "staged advance belongs to another session"
	LeaseTooShort     Reason = "witness lease too short for the freshness bound"
	InvalidRestart    Reason = "invalid restart statement"

	// The refusals of the launch paths. The comment of each names the code
	// the home's service maps it to; the store itself speaks no transport.

	// Busy: the store lock or the witness-call lane was not free in time
	// (homegate busy). Nothing was called and nothing was written.
	Busy Reason = "store busy"
	// WitnessFenced: the witness shows another session, or a higher fence,
	// than this store's (homegate witness-fenced). The store has stopped and
	// the caller closes it and exits.
	WitnessFenced Reason = "witness session fenced"

	// The refusals of the launch log at start. Each one keeps the home down
	// for the owner, who keeps the root, the binding directory and the
	// registry as evidence (see Action). Homegate names them
	// launch-log-corrupt (the owner's "invalid launch log"), launch-log-behind,
	// launch-log-ahead, launch-log-fork, launch-head-missing and
	// launch-log-missing.
	LaunchLogCorrupt  Reason = "invalid launch log"
	LaunchLogBehind   Reason = "launch log behind its head file"
	LaunchLogAhead    Reason = "launch log ahead of its head file"
	LaunchLogFork     Reason = "launch log and head file disagree"
	LaunchHeadMissing Reason = "launch head file missing"
	LaunchLogMissing  Reason = "launch log missing"

	// The refusals of BindLaunch and the reads of the log. The store speaks no
	// transport; each comment names the code homegate maps the reason to.

	// RequestConflict: the request ID is known and the request differs
	// (request-conflict). Nothing was written.
	RequestConflict Reason = "request ID reused with another request"
	// WitnessStale: no witness view is installed (witness-stale). The
	// freshness of an installed one is the home service's to judge.
	WitnessStale Reason = "no witness view"
	// EpochExhausted: the role's epoch counter is at its maximum
	// (epoch-exhausted).
	EpochExhausted Reason = "role epoch exhausted"
	// InvalidLaunch: the request or the draft is malformed (malformed), or the
	// log refused the record. Nothing was written.
	InvalidLaunch Reason = "invalid launch request"
)

type Error struct {
	Reason Reason
	Err    error
}

func (e *Error) Error() string {
	if e.Err != nil {
		return fmt.Sprintf("enrollment: %s: %v", e.Reason, e.Err)
	}
	return "enrollment: " + string(e.Reason)
}

func (e *Error) Unwrap() error { return e.Err }

func refuse(r Reason, err error) error { return &Error{r, err} }

var refusals = map[checkpoint.ReasonKind]Reason{
	checkpoint.PolicyOff:          PolicyOff,
	checkpoint.LeaseLive:          LeaseLive,
	checkpoint.CapReached:         CapReached,
	checkpoint.ClassMismatch:      ClassMismatch,
	checkpoint.LaunchHeadBehind:   LaunchHeadBehind,
	checkpoint.HoldUnacknowledged: HoldUnacknowledged,
	checkpoint.NoticeNotReady:     NoticeNotReady,
	checkpoint.ReclaimsChanged:    ReclaimsChanged,
}

func witnessError(err error) error {
	var r *checkpoint.Reason
	switch {
	case errors.Is(err, checkpoint.ErrCapacity):
		return refuse(Capacity, err)
	case errors.Is(err, checkpoint.ErrRetired):
		return refuse(Retired, err)
	case errors.As(err, &r):
		if reason, ok := refusals[r.Kind]; ok {
			return refuse(reason, err)
		}
		if r.Kind == checkpoint.SessionConflict {
			return refuse(Occupied, err)
		}
		return refuse(Unknown, err)
	case errors.Is(err, checkpoint.ErrUnknownOutcome):
		return refuse(ClaimUncertain, err)
	case errors.Is(err, checkpoint.ErrRefused), errors.Is(err, checkpoint.ErrStale):
		return refuse(Unknown, err)
	default:
		return refuse(Unreachable, err)
	}
}

// Binding is the owner's installation record. Finalize issues it after
// durable header creation and authenticated create-only registration.
type Binding struct {
	RootPath            string // Absolute path for FileRoot bindings.
	Identity            Identity
	Header              assignment.Header
	Slot                checkpoint.Slot
	Epoch               uint64
	HomePin, WitnessPin ed25519.PublicKey
	EnrollmentID        checkpoint.ID
	Receipt             checkpoint.Receipt
}

// LedgerStore is a sealed storage capability. FileRoot supplies it to Enroll
// and Start. Start keeps raw file operations and the witness client private.
// AppendAndAdvance on the admitted Store is the single managed append path.
type LedgerStore interface {
	lock(Fault) (lockedLedger, error)
}

// lockedLedger owns the file descriptors and exclusive cooperating-writer lock.
type lockedLedger interface {
	rootPath() string
	createLedger(Prepared) error
	resumePrepared() (preparedRecord, error)
	prepared() ([]byte, error)
	complete([]byte) error
	clearPrepared() error
	readLedger() (io.Reader, liveIdentity, error)
	check() error           // recheck the locked root and the ledger observed by replay
	stage() ([]byte, error) // nil for absent
	receipt() ([]byte, error)
	saveReceipt([]byte) error
	saveStage([]byte) error // exclusive create
	append([]byte) error
	discardTail([]byte) error // remove the last appended record, which no witness accepted
	clearStage() error
	close() error
}

// Fault stops an operation immediately after a named boundary. A nil Fault
// runs normally. Hooks model loss of the caller, including a lost reply.
type Fault interface{ After(boundary string) error }

func after(f Fault, point string) error {
	if f != nil {
		return f.After(point)
	}
	return nil
}

func id() checkpoint.ID {
	var v checkpoint.ID
	rand.Read(v[:])
	return v
}

func newName() string {
	v := id()
	return hex.EncodeToString(v[:16])
}

func (b Binding) request() (checkpoint.Enrollment, error) {
	raw, err := b.Header.Bytes()
	return checkpoint.Enrollment{ID: b.EnrollmentID, Slot: b.Slot, HeaderBytes: raw, HomePublicKey: b.HomePin}, err
}

// Enroll uses a fresh incarnation and ledger ID for the independently granted
// owner-selected slot and key. No binding is issued on failure, including a
// lost enrollment reply. Retire any uncertain registration before replacing it.
func Enroll(ctx context.Context, root LedgerStore, admin checkpoint.Administration, slot checkpoint.Slot, epoch uint64, home ed25519.PrivateKey, witness ed25519.PublicKey, fault Fault) (Binding, error) {
	p, err := Prepare(ctx, root, slot, epoch, home, witness, fault)
	if err != nil {
		return Binding{}, refuse(EnrollmentFailed, err)
	}
	raw, err := Submit(ctx, admin, p)
	if err == nil {
		err = after(fault, "enroll.registered")
	}
	if err != nil {
		return Binding{}, refuse(EnrollmentFailed, err)
	}
	b, err := finalize(ctx, root, p, raw, witness, fault)
	if err != nil {
		return Binding{}, refuse(EnrollmentFailed, err)
	}
	return b, nil
}
