package command

import (
	"errors"
	"fmt"
	"time"
)

// State is where a command is in its life.
type State string

// The states of a command. A state of "" in a Record's From field means the
// record creates the command, or records a refusal at admission.
const (
	// StateAccepted: the message passed admission and its text is
	// journaled; it is about to be queued.
	StateAccepted State = "accepted"
	// StateQueued: waiting in the target's first-in first-out queue.
	StateQueued State = "queued"
	// StateDispatching: the intent to send is journaled. Once Enter is
	// written the command stays dispatching, waiting for confirmation.
	StateDispatching State = "dispatching"
	// StateDelivered: the message reached the agent (by evidence, or by an
	// operator's decision).
	StateDelivered State = "delivered"
	// StateRefused: the message will not be sent. A refusal at admission
	// has no command; this is the end state of an admitted command that
	// was refused later.
	StateRefused State = "refused"
	// StateUncertain: nobody knows whether the message reached the agent.
	// It freezes the queue until an operator decides.
	StateUncertain State = "uncertain"
	// StateResolved: an operator decided that an uncertain command was not
	// delivered, and either dropped it or sent it again as a new command.
	StateResolved State = "resolved"
	// StateHeld: a desk send that its control window, the dispatch gate or a
	// restart held. It has left its queue and waits for its principal to
	// release or drop it, or for HeldTTL to pass. Only desk sends are held,
	// on form-2 records.
	StateHeld State = "held"
)

// EvidenceKind keeps the three sorts of evidence of the design (1.7) apart.
type EvidenceKind string

const (
	// EvidenceProviderReport is what the agent's own side shows, such as a
	// position in its conversation file.
	EvidenceProviderReport EvidenceKind = "provider-report"
	// EvidenceObservation is what Ataniq saw itself, such as what the
	// fence wrote.
	EvidenceObservation EvidenceKind = "ataniq-observation"
	// EvidenceOwnerDecision is a decision an operator recorded.
	EvidenceOwnerDecision EvidenceKind = "owner-decision"
)

// RecordType names the records that are not a transition of a command. The
// type of a command transition or a refusal at admission is empty, and the
// record is then read by its From and To states.
type RecordType string

const (
	// RecordHold: late information arrived about a command an operator had
	// decided was not delivered, or is deciding, and the target's queue is now
	// held. The record names the target (Target), the command the information
	// is about (ID), why it holds (Reason) and when (At). It changes no command.
	RecordHold RecordType = "queue-hold"
	// RecordRelease: an operator ended the hold of a target's queue. The record
	// names the target (Target) and the operator (Operator), and carries the
	// owner's decision as its evidence. It changes no command.
	RecordRelease RecordType = "queue-release"
	// RecordHeldRelease: an owner released a held desk send as a new command
	// (form 2). The record names the held send (ID), which it resolves as
	// operator-resend, and the new command (Replacement) with its binding
	// (Desk), which it queues at the tail of the target's queue with Of the
	// held send's id.
	RecordHeldRelease RecordType = "held-release"
)

// Record is one journal entry: one transition of one command, one refusal at
// admission, or one hold or release of a queue (Type). It is plain data and
// encodes to JSON as it is. Text is set only on the record that creates a
// command.
type Record struct {
	// Seq is the sequence number, 1 for the first record and one more for
	// each next record.
	Seq uint64 `json:"seq"`
	// V is the record form: absent (form 1) on every record that is not about
	// a desk send, and 2 on every record about one and on the refusal at
	// admission of a desk message. A form-2 record never carries Text.
	V uint8 `json:"v,omitempty"`
	// At is the time given to the call that made the record.
	At time.Time `json:"at"`
	// Type is empty for a command transition and for a refusal at admission,
	// and RecordHold or RecordRelease for the records of a queue hold.
	Type RecordType `json:"type,omitempty"`
	// ID is the command id. On a refusal at admission it is the id the
	// sender gave, cleaned and cut short, and may not be a valid id. On a hold
	// record it is the command the late information is about; on a release
	// record it is empty.
	ID string `json:"id"`
	// Target and Sender are the rendered target and sender. On a refusal at
	// admission they are cleaned and cut short.
	Target string `json:"target"`
	Sender string `json:"sender"`
	// Kind is the message kind.
	Kind string `json:"kind"`
	// From and To are the states the command moves between. From is empty
	// for a new command and for a refusal at admission.
	From State `json:"from"`
	To   State `json:"to"`
	// Reason and Detail say why. Detail is free text for a log and is
	// bounded.
	Reason Reason `json:"reason,omitempty"`
	Detail string `json:"detail,omitempty"`
	// EvidenceKind and Evidence say what the transition rests on.
	EvidenceKind EvidenceKind `json:"evidence_kind,omitempty"`
	Evidence     string       `json:"evidence,omitempty"`
	// Operator is the operator who decided, on a resolution, a withdrawal or a
	// release.
	Operator string `json:"operator,omitempty"`
	// Of is, on the record that creates a command sent again, the id of
	// the uncertain command it replaces.
	Of string `json:"of,omitempty"`
	// Replacement is, on the resolution of an uncertain command sent again,
	// the id of the new command.
	Replacement string `json:"replacement,omitempty"`
	// Held is the target's hold counter. On a hold record it is the value the
	// record sets: one more than the last hold record of the target, counted
	// over the whole journal and never reset by a release. On a release record
	// it is the value the operator saw, which must be the current one.
	Held uint64 `json:"held,omitempty"`
	// Piece is, on a hold record, the digest of the late call that caused it
	// (see pieceDigest), so that a call that repeats the last one byte for byte
	// is told from a new piece of information.
	Piece string `json:"piece,omitempty"`
	// Desk is, on the record that creates a desk send, its binding with the
	// digest and size of its text, which is kept in a side file and never in
	// the journal (see DeskRecord).
	Desk *DeskRecord `json:"desk,omitempty"`
	// Text is the whole text to deliver, header included. It is only on the
	// record that creates a command that is not a desk send.
	Text string `json:"text,omitempty"`
}

// Journal is where the state machine writes its records. Append must have
// made the record durable, in the order given, when it returns nil. When it
// returns an error the record must not be counted as written.
type Journal interface {
	Append(Record) error
}

// Refusal is the error of a call that was refused. It carries a reason code
// that is stable and fit for a log, and a detail that is bounded and safe to
// print. A message refused at admission is journaled before Refusal is
// returned; JournalErr is set when that journaling failed (the refusal
// stands, and nothing was queued).
type Refusal struct {
	Reason Reason
	Detail string
	// CommandID is the command the refusal is about, when there is one: the
	// uncertain command that freezes a queue, or the command a call named.
	CommandID string
	// Sender and Target are the rendered, cleaned parties of a refused
	// message. They are empty for refusals that are not about a message.
	Sender, Target string
	// JournalErr is not nil when the refusal could not be journaled.
	JournalErr *JournalError
}

// Error implements error.
func (r *Refusal) Error() string {
	s := fmt.Sprintf("command: refused (%s): %s", r.Reason, r.Detail)
	if r.JournalErr != nil {
		s += "; " + r.JournalErr.Error()
	}
	return s
}

// Unwrap returns the journal error, if any.
func (r *Refusal) Unwrap() error {
	if r.JournalErr == nil {
		return nil
	}
	return r.JournalErr
}

// JournalError is returned when the journal refused a record. The state is
// as it was before the call, except where the method documents otherwise.
type JournalError struct {
	// Seq is the sequence number of the record that failed.
	Seq uint64
	Err error
}

// Error implements error.
func (e *JournalError) Error() string {
	return fmt.Sprintf("command: journal append of record %d failed: %v", e.Seq, e.Err)
}

// Unwrap returns the journal's error.
func (e *JournalError) Unwrap() error { return e.Err }

// RestoreError is returned by Restore for a record that does not follow the
// state machine.
type RestoreError struct {
	// Seq is the sequence number of the record, as it was read.
	Seq uint64
	Err error
}

// Error implements error.
func (e *RestoreError) Error() string {
	return fmt.Sprintf("command: restore: record %d: %v", e.Seq, e.Err)
}

// Unwrap returns the cause.
func (e *RestoreError) Unwrap() error { return e.Err }

var errInternal = errors.New("command: internal inconsistency")
