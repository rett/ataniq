package command

import (
	"sort"
	"time"
)

// CommandView is a read-only copy of one command.
type CommandView struct {
	ID     string
	Kind   string
	Sender string
	State  State
	// Reason and Detail are the last reason the command was given, for
	// example the readings of the last guard that found the lead not idle.
	Reason Reason
	Detail string
	// EvidenceKind and Evidence are the last evidence recorded.
	EvidenceKind EvidenceKind
	Evidence     string
	Operator     string
	// Late are the late fence results and late delivery evidence of a command
	// that was uncertain, or that an operator resolved as "send again" or
	// "drop", in the order they were journaled. Resolution.SeenLate is their
	// number as the operator saw it. They are for the operator who decides; they
	// never end the uncertain state. They stay with the command after it ends.
	Late []LateNote
	// Admitted is when the command was admitted; Updated when it last moved.
	// Submitted is when Enter was written, and the zero time before that.
	Admitted, Updated, Submitted time.Time
	// Of is the id of the command this one replaces; Replacement the id of
	// the command that replaced this one.
	Of          string
	Replacement string
	// Desk is the binding of a desk send, with the digest and size of its
	// text and never the text; nil for every other command. HeldSince is when
	// a held desk send was held, and the zero time otherwise.
	Desk      *DeskView
	HeldSince time.Time
}

// LateNote is a late fence result or late delivery evidence, kept on a command
// that was already uncertain, or already resolved as sent again or dropped, when it
// arrived.
type LateNote struct {
	// Seq and At are the sequence number and the time of the record.
	Seq uint64
	At  time.Time
	// Reason is ReasonLateFenceResult or ReasonLateEvidence.
	Reason Reason
	// Detail is, for a late fence result, its outcome and readings.
	Detail string
	// EvidenceKind and Evidence are the observation of what the fence wrote
	// (a fence result), or the provider's report (delivery evidence).
	EvidenceKind EvidenceKind
	Evidence     string
}

// HeldPiece is one piece of late information about a command a hold is about,
// as the hold record kept it: it is shown whether or not its note could be
// stored.
type HeldPiece struct {
	// Held is the hold counter this piece set.
	Held uint64
	// ID is the command the piece is about, and At the time of the call.
	ID string
	At time.Time
	// Detail is a bounded, safe rendering of the call: "late-evidence: " and the
	// evidence, or "late-fence-result: " and what the fence wrote, its outcome
	// and its readings. It keeps line breaks, so whatever displays it must
	// quote it.
	Detail string
}

// TargetView is a read-only copy of one target's queue.
type TargetView struct {
	Target string
	// Commands are the commands still in the queue, head first: accepted,
	// queued, dispatching and uncertain ones. A target is listed when it has
	// commands or a hold.
	Commands []CommandView
	// QueuedBytes is the bytes of text the queue holds.
	QueuedBytes int
	// Frozen is true when an uncertain command freezes the queue, and FrozenBy
	// names it.
	Frozen   bool
	FrozenBy string
	// Held is true when the queue is held: late information arrived about a
	// command that an operator decided was not delivered, or is deciding, and
	// BeginDispatch refuses until an operator calls ReleaseHold. HeldFor is the
	// command the hold was first set for, HeldReason why, and HeldSince when;
	// HeldAlso lists the other commands the hold is about, in order. A held
	// queue may be empty. A queue can be both frozen and held.
	//
	// HeldSeq is the hold counter, 0 when the queue is not held: it goes up by
	// one for every piece of late information about a command that calls for a
	// hold (resolved as sent again or dropped, or uncertain with its resend half
	// written; also a piece whose note is skipped or refused), except a call
	// that repeats the last one byte for byte. ReleaseHold takes the value the
	// operator saw and is refused (ReasonHoldChanged) when it is not the current
	// one.
	//
	// HeldPieces are the last pieces of late information of this hold, oldest
	// first and at most eight, each with its counter value, its command, its
	// time and a rendering of the call. A piece is shown even when its note was
	// refused (a full note list, bad evidence), so an operator who shows
	// HeldPieces up to HeldSeq has seen what a release covers only when the
	// first piece shown has the counter the hold started at. Older pieces are
	// only in the journal (hold records), and a release screen shows them from
	// there. A release ends them with the hold.
	Held       bool
	HeldFor    string
	HeldReason Reason
	HeldSince  time.Time
	HeldAlso   []string
	HeldSeq    uint64
	HeldPieces []HeldPiece
	// BlockedNotified is true during a blocked spell: the owner was already
	// told that the lead is waiting for an approval.
	BlockedNotified bool
	// HeldSends are the desk sends of the target that are held, in the order
	// they were held (held.list), each without its text. They are not in
	// Commands and do not count against the queue's caps.
	HeldSends []HeldSendView
}

// View is a read-only copy of the queues, for the daemon to show.
type View struct {
	// Targets lists the targets that have commands in their queue, a hold or
	// held desk sends, by name.
	Targets []TargetView
	// TextsLeft are the ids of ended desk sends whose side text could not be
	// removed yet, oldest first; Tick retries them.
	TextsLeft []string
}

// View returns a copy of the queues. Ended commands are not in it; Command
// finds them.
func (m *Machine) View() View {
	var v View
	for _, key := range m.targetKeys() {
		q := m.queues[key]
		tv := TargetView{Target: key, BlockedNotified: m.blocked[key]}
		for _, c := range q {
			tv.Commands = append(tv.Commands, c.view())
			tv.QueuedBytes += c.bytes()
		}
		if f := frozenBy(q); f != nil {
			tv.Frozen, tv.FrozenBy = true, f.id
		}
		if h := m.holds[key]; h != nil {
			tv.Held, tv.HeldFor, tv.HeldReason, tv.HeldSince, tv.HeldSeq = true, h.about[0], h.reason, h.since, m.heldSeq[key]
			if len(h.about) > 1 {
				tv.HeldAlso = append([]string(nil), h.about[1:]...)
			}
			tv.HeldPieces = append([]HeldPiece(nil), h.pieces...)
		}
		for _, c := range m.held[key] {
			tv.HeldSends = append(tv.HeldSends, m.heldView(c))
		}
		v.Targets = append(v.Targets, tv)
	}
	v.TextsLeft = append([]string(nil), m.textsLeft...)
	return v
}

// Command returns a copy of any command the machine knows, ended or not.
func (m *Machine) Command(id string) (CommandView, bool) {
	c := m.cmds[id]
	if c == nil {
		return CommandView{}, false
	}
	return c.view(), true
}

func (c *command) view() CommandView {
	v := CommandView{
		ID: c.id, Kind: c.kind, Sender: c.sender.String(), State: c.state,
		Reason: c.reason, Detail: c.detail,
		EvidenceKind: c.evidenceKind, Evidence: c.evidence, Operator: c.operator,
		Admitted: c.admitted, Updated: c.updated, Of: c.of, Replacement: c.replacement,
	}
	if c.hasEnter {
		v.Submitted = c.enterAt
	}
	v.Late = append([]LateNote(nil), c.late...)
	if c.desk != nil {
		v.Desk = &DeskView{Binding: c.desk.b, Digest: c.desk.digest, Size: c.desk.size}
		if c.state == StateHeld {
			v.HeldSince = c.desk.heldAt
		}
	}
	return v
}

// targetKeys returns the rendered names of the targets that have a queue, a
// hold or held desk sends, sorted.
func (m *Machine) targetKeys() []string {
	keys := make([]string, 0, len(m.queues)+len(m.holds)+len(m.held))
	for k := range m.queues {
		keys = append(keys, k)
	}
	for k := range m.holds {
		if _, ok := m.queues[k]; !ok {
			keys = append(keys, k)
		}
	}
	for k := range m.held {
		if _, ok := m.queues[k]; !ok && m.holds[k] == nil {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	return keys
}
