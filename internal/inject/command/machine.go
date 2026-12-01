package command

import (
	"errors"
	"fmt"
	"time"
)

// Bounds on text that comes from outside and is written to the journal.
const (
	maxFieldBytes    = 96   // an id, sender or target in a refusal record
	maxDetailBytes   = 1024 // a detail or a fence reading
	maxEvidenceBytes = 512  // a piece of evidence
	maxOperatorBytes = 128  // an operator name
	maxLateNotes     = 8    // late annotations kept for one command, ended or not
	maxHeldPieces    = 8    // pieces of late information a hold shows
)

// command is the machine's memory of one command. A command that has ended
// keeps its fields and drops its text.
type command struct {
	id, kind string
	sender   Sender
	target   Target
	text     string

	state  State
	reason Reason // the last reason, kept across transitions that give none
	detail string

	evidenceKind EvidenceKind
	evidence     string
	operator     string

	// late are the annotations of an uncertain command: fence results and
	// delivery evidence that came after it became uncertain.
	late []LateNote

	admitted time.Time
	updated  time.Time
	enterAt  time.Time
	hasEnter bool

	of          string
	replacement string

	// desk is the binding of a desk send, nil for every other command. A desk
	// send keeps no text: it is in the text store.
	desk *deskInfo
	// order is the sequence number of the record that created the command.
	order uint64
}

// hold is the hold on one target's queue: the commands that late information
// arrived about, the first one first. It ends only with a release record.
type hold struct {
	about  []string
	reason Reason // of the first record
	since  time.Time
	last   string      // piece digest of the newest hold record
	pieces []HeldPiece // the newest pieces of late information, oldest first
}

// has reports whether the hold is already about the command. It is safe on
// the nil hold of a queue that is not held.
func (h *hold) has(id string) bool {
	if h == nil {
		return false
	}
	for _, a := range h.about {
		if a == id {
			return true
		}
	}
	return false
}

// Machine is the durable command state machine of one daemon: the queues of
// all targets, the rate windows of all senders and the journal they are
// written to. It is not safe for concurrent use.
//
// Every method that changes a command first appends a Record to the journal
// and applies the change only when the append succeeded, so a failed append
// leaves the state as it was. Two methods write more than one record and say
// so: Submit (accepted, then queued), Resolve with a resend, and the late calls
// RecordFence and ConfirmDelivery for a command that an operator decided about
// (the hold record of the queue, then the note).
type Machine struct {
	limits  Limits
	journal Journal
	seq     uint64

	cmds    map[string]*command
	queues  map[string][]*command // by rendered target, first in first out
	holds   map[string]*hold      // by rendered target; only a held queue has one
	heldSeq map[string]uint64     // by rendered target; the hold counter, kept after a release
	rates   map[string][]time.Time
	blocked map[string]bool // a blocked spell has been announced for the target

	held      map[string][]*command // held desk sends by rendered target, in order of holding
	parts     *DeskParts            // nil on a machine made by New or Restore
	textsLeft []string              // ids whose side text removal failed, oldest first
	// turnSeq are the turn sequences of the targets, by rendered target, for
	// the turn rule of desk sends. They are memory only, never journaled.
	turnSeq map[string]*turns
}

// New returns an empty Machine that writes to journal. It returns an error
// when the limits do not validate (the queue time limit has no default and
// must be set) or the journal is nil.
func New(limits Limits, journal Journal) (*Machine, error) {
	if err := limits.Validate(); err != nil {
		return nil, err
	}
	if journal == nil {
		return nil, errors.New("command: a journal is required")
	}
	return &Machine{
		limits:  limits,
		journal: journal,
		cmds:    map[string]*command{},
		queues:  map[string][]*command{},
		holds:   map[string]*hold{},
		heldSeq: map[string]uint64{},
		rates:   map[string][]time.Time{},
		blocked: map[string]bool{},
		turnSeq: map[string]*turns{},
		held:    map[string][]*command{},
	}, nil
}

// Limits returns the limits the machine was made with.
func (m *Machine) Limits() Limits { return m.limits }

// commit stamps the record with the next sequence number, checks that it
// follows the state machine, appends it and, only when the append succeeded,
// applies it. When the record ends a desk send (or releases a held one), its
// side text is removed after the record is durable.
func (m *Machine) commit(r Record) error {
	r.Seq = m.seq + 1
	if err := m.check(r); err != nil {
		return fmt.Errorf("%w: %v", errInternal, err)
	}
	if err := m.journal.Append(r); err != nil {
		return &JournalError{Seq: r.Seq, Err: err}
	}
	ends := ""
	if c := m.cmds[r.ID]; c != nil && c.desk != nil {
		switch {
		case r.Type == RecordHeldRelease:
			ends = c.id
		case r.Type == "" && r.From != "" && r.From != r.To &&
			(r.To == StateDelivered || r.To == StateRefused || r.To == StateResolved):
			ends = c.id
		}
	}
	m.seq = r.Seq
	m.apply(r)
	if ends != "" {
		m.dropText(ends)
	}
	return nil
}

// Message is a message to admit.
type Message struct {
	// ID is the command id, chosen by the caller and unique.
	ID string
	// From is the authenticated sender.
	From Sender
	// To is the target.
	To Target
	// Kind is the message kind, for the header.
	Kind string
	// Body is the text after the header.
	Body string
}

// Admission is the result of an admitted message.
type Admission struct {
	ID     string
	Target Target
	// Header and Text are what will be delivered.
	Header string
	Text   string
}

// Submit admits a message, or refuses it. A refusal is a *Refusal error with
// a reason code; it is journaled as a record with no command, and nothing is
// queued. The checks, in order, are: the sender, target and project names, the
// edge policy, the id and kind, a duplicate id, the whole text size, the body
// rules of CheckBody, the target's queue (messages, then bytes with this
// text) and the sender's rate (more than MaxPerWindow admitted messages in the
// RateWindow ending at now). Refused messages are not counted against the
// rate.
//
// An admitted message is journaled as accepted (with its text) and then as
// queued, in the same call. If the first append fails nothing changed. If the
// second fails the command stays accepted, at the end of its queue, and
// Submit returns the Admission together with the *JournalError; Tick (or
// Restore) completes it, and until then it holds its place in the queue and
// the queue cannot dispatch past it.
func (m *Machine) Submit(msg Message, now time.Time) (Admission, error) {
	if ref := m.admit(msg, now, nil); ref != nil {
		return Admission{}, m.refuseAdmission(msg, ref, 0, now)
	}

	header := HeaderLine(msg.ID, msg.From, msg.Kind)
	text := header + "\n" + msg.Body
	rec := Record{
		At:     now,
		ID:     msg.ID,
		Target: msg.To.String(),
		Sender: msg.From.String(),
		Kind:   msg.Kind,
		To:     StateAccepted,
		Text:   text,
	}
	if err := m.commit(rec); err != nil {
		return Admission{}, err
	}
	adm := Admission{ID: msg.ID, Target: msg.To, Header: header, Text: text}
	if err := m.commit(queuedRecord(m.cmds[msg.ID], now)); err != nil {
		return adm, err
	}
	return adm, nil
}

// refuseAdmission journals a refusal at admission, in record form v, and
// returns the refusal.
func (m *Machine) refuseAdmission(msg Message, ref *Refusal, v uint8, now time.Time) *Refusal {
	rec := Record{
		At:     now,
		V:      v,
		ID:     safeField(msg.ID, maxFieldBytes),
		Target: ref.Target,
		Sender: ref.Sender,
		Kind:   safeField(msg.Kind, maxFieldBytes),
		To:     StateRefused,
		Reason: ref.Reason,
		Detail: ref.Detail,
	}
	if err := m.commit(rec); err != nil {
		var je *JournalError
		if errors.As(err, &je) {
			ref.JournalErr = je
		}
	}
	return ref
}

func queuedRecord(c *command, now time.Time) Record {
	r := base(c, now)
	r.From, r.To = StateAccepted, StateQueued
	return r
}

// base fills the identity fields of a record for an existing command, and the
// form of a record about a desk send.
func base(c *command, now time.Time) Record {
	r := Record{At: now, ID: c.id, Target: c.target.String(), Sender: c.sender.String(), Kind: c.kind}
	if c.desk != nil {
		r.V = formDesk
	}
	return r
}

// admit applies the admission rules, and for a desk send (desk not nil) the
// changes of SubmitDesk. It reads the machine and changes nothing.
func (m *Machine) admit(msg Message, now time.Time, desk *DeskBinding) *Refusal {
	ref := func(reason Reason, format string, args ...any) *Refusal {
		detail := fmt.Sprintf(format, args...)
		if desk != nil {
			detail = desk.detailPrefix() + ": " + detail
		}
		return &Refusal{
			Reason:    reason,
			Detail:    safeField(detail, maxDetailBytes),
			CommandID: safeField(msg.ID, maxFieldBytes),
			Sender:    safeField(msg.From.String(), maxFieldBytes),
			Target:    safeField(msg.To.String(), maxFieldBytes),
		}
	}
	if msg.From.kind == principalNone || msg.To.kind == principalNone {
		return ref(ReasonBadSender, "sender or target is not set")
	}
	if !msg.From.Valid() {
		return ref(ReasonBadProject, "sender project %q does not match the name grammar", safeField(msg.From.project, 70))
	}
	if !msg.To.Valid() {
		return ref(ReasonBadProject, "target project %q does not match the name grammar", safeField(msg.To.project, 70))
	}
	if !EdgeAllowed(msg.From, msg.To) {
		return ref(ReasonEdge, "%s may not send to %s", msg.From, msg.To)
	}
	if desk != nil {
		if msg.From != Daemon() {
			return ref(ReasonEdge, "a desk send is from %s, not %s", Daemon(), msg.From)
		}
		if p := desk.problem(); p != "" {
			return ref(ReasonBadBinding, "the desk binding's %s is not valid", p)
		}
		if !leadsQueue(desk.Target, msg.To.String()) {
			return ref(ReasonBadBinding, "the desk binding's target does not name the lead %s", msg.To)
		}
	}
	if !ValidName(msg.ID) {
		return ref(ReasonBadID, "id %q does not match the name grammar", safeField(msg.ID, 70))
	}
	if !ValidName(msg.Kind) {
		return ref(ReasonBadKind, "kind %q does not match the name grammar", safeField(msg.Kind, 70))
	}
	if _, dup := m.cmds[msg.ID]; dup {
		return ref(ReasonDuplicateID, "a command with id %q exists", msg.ID)
	}
	size := len(HeaderLine(msg.ID, msg.From, msg.Kind)) + 1 + len(msg.Body)
	if size > m.limits.MaxTextBytes {
		return ref(ReasonTooLong, "text is %d bytes, the limit is %d", size, m.limits.MaxTextBytes)
	}
	if reason, detail := CheckBody(msg.Body); reason != "" {
		return ref(reason, "%s", detail)
	}
	q := m.queues[msg.To.String()]
	if len(q) >= m.limits.MaxQueueMessages {
		return ref(ReasonQueueFull, "the queue of %s holds %d commands, the limit is %d", msg.To, len(q), m.limits.MaxQueueMessages)
	}
	bytes := size
	for _, c := range q {
		bytes += c.bytes()
	}
	if bytes > m.limits.MaxQueueBytes {
		return ref(ReasonQueueBytes, "the queue of %s would hold %d bytes, the limit is %d", msg.To, bytes, m.limits.MaxQueueBytes)
	}
	key, who := msg.From.String(), msg.From.String()
	if desk != nil {
		key, who = deskRateKey(desk.Principal), "the principal"
	}
	if n := countSince(m.rates[key], now.Add(-m.limits.RateWindow)); n >= m.limits.MaxPerWindow {
		return ref(ReasonRate, "%s sent %d messages in the last %s, the limit is %d", who, n, m.limits.RateWindow, m.limits.MaxPerWindow)
	}
	return nil
}

// countSince counts the times strictly after the cut.
func countSince(times []time.Time, cut time.Time) int {
	n := 0
	for _, t := range times {
		if t.After(cut) {
			n++
		}
	}
	return n
}

// frozenBy returns the uncertain command that freezes a queue, or nil.
func frozenBy(q []*command) *command {
	for _, c := range q {
		if c.state == StateUncertain {
			return c
		}
	}
	return nil
}
