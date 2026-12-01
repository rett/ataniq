package command

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// The evidence of a release of a held desk send.
const releasedEvidence = "released as a new command"

// windowEnds are the reasons that hold a desk send at the end of its window: a
// release needs a later window.
var windowEnds = map[Reason]bool{
	ReasonWindowClosed: true, ReasonWindowRenewed: true, ReasonConnectionEnded: true, ReasonDaemonRestart: true,
}

// Release is an owner's held.release of a held desk send (N4 2.6): the held
// send, the id of the new command, the operator, the digest of the text the
// console showed again, and the binding of the new command under the current
// control window.
type Release struct {
	ID, NewID, Operator, Shown string
	Binding                    DeskBinding
}

// leadOf splits the target of version 2 of a lead ("lead2/", then the
// authority, project, role, generation and binding ID, each a decimal byte
// length, a colon and its bytes: clientapi.DirectoryTarget.ID) into its five
// fields. ok is false for anything else, including bytes after the fifth field
// and a generation that is not a uint64 in decimal without leading zeroes, the
// one form DirectoryTarget.ID writes.
func leadOf(target string) (f [5]string, ok bool) {
	rest, found := strings.CutPrefix(target, "lead2/")
	if !found {
		return f, false
	}
	for i := range f {
		colon := strings.IndexByte(rest, ':')
		if colon < 1 || colon > 4 || colon > 1 && rest[0] == '0' {
			return f, false
		}
		n := 0
		for _, c := range []byte(rest[:colon]) {
			if c < '0' || c > '9' {
				return f, false
			}
			n = n*10 + int(c-'0')
		}
		rest = rest[colon+1:]
		if n > len(rest) {
			return f, false
		}
		f[i], rest = rest[:n], rest[n:]
	}
	if g, err := strconv.ParseUint(f[3], 10, 64); err != nil || strconv.FormatUint(g, 10) != f[3] {
		return f, false
	}
	return f, rest == ""
}

// sameLead reports whether two targets of version 2 are one lead under two
// ownership commits: both well formed, and the authority, project and role
// equal (the generation and the binding ID are what a commit moves).
func sameLead(a, b string) bool {
	fa, oka := leadOf(a)
	fb, okb := leadOf(b)
	return oka && okb && fa[0] == fb[0] && fa[1] == fb[1] && fa[2] == fb[2]
}

// leadsQueue reports whether target, a target v2, names the lead whose queue
// is queue (a rendered Target): it is well formed and its project is the
// queue's project. The supervisor has no target v2. A desk send is queued,
// gated, dispatched and released in the queue of its Target, while the gate is
// asked about the target of its binding, so the two must be one lead (N4 2.6,
// 3.3).
func leadsQueue(target, queue string) bool {
	f, ok := leadOf(target)
	return ok && queue == leadPrefix+f[1]
}

// releaseRule checks the new binding against the held send c: a send held by
// a window end needs a later epoch, any other the same epoch or a later one;
// a send held launch-changed needs another launch of the same target, one held
// target-changed a changed target of the same lead (sameLead), and every other
// the same target and launch. The replacement is queued in the target of c, so
// its binding must name that lead (leadsQueue): the gate, the turn rule and
// the delivery all follow it.
func releaseRule(c *command, b DeskBinding) *Refusal {
	held := c.desk.b
	if windowEnds[c.reason] && b.Epoch <= held.Epoch || b.Epoch < held.Epoch {
		return refusal(ReasonEpochNotLater, c.id, "send %q is held %s under epoch %d; a release under epoch %d", c.id, c.reason, held.Epoch, b.Epoch)
	}
	bad := !leadsQueue(b.Target, c.target.String())
	switch c.reason {
	case ReasonLaunchChanged:
		bad = bad || b.Target != held.Target || b.Launch == held.Launch
	case ReasonTargetChanged:
		bad = bad || b.Target == held.Target || !sameLead(held.Target, b.Target)
	default:
		bad = bad || b.Target != held.Target || b.Launch != held.Launch
	}
	if bad {
		return refusal(ReasonBadRelease, c.id, "send %q is held %s; the release names target %q at launch %q", c.id, c.reason, safeField(b.Target, 70), safeField(b.Launch, 70))
	}
	return nil
}

// queueRoom checks that the queue of to has room for one more command of size
// bytes.
func (m *Machine) queueRoom(id string, to Target, size int) *Refusal {
	q := m.queues[to.String()]
	if len(q) >= m.limits.MaxQueueMessages {
		return refusal(ReasonQueueFull, id, "the queue of %s holds %d commands, the limit is %d", to, len(q), m.limits.MaxQueueMessages)
	}
	bytes := size
	for _, c := range q {
		bytes += c.bytes()
	}
	if bytes > m.limits.MaxQueueBytes {
		return refusal(ReasonQueueBytes, id, "the queue of %s would hold %d bytes, the limit is %d", to, bytes, m.limits.MaxQueueBytes)
	}
	return nil
}

// ReleaseHeld is held.release: the held desk send rel.ID is resolved as
// operator-resend and its body is queued again, under rel.NewID and the new
// binding, at the tail of its target's queue, with "of" naming the held send.
// It is one record (RecordHeldRelease), so a release is never half written,
// and it spends no rate. The new text is put in the store first (an error
// there is returned and nothing is journaled), and the held text is removed
// after the record.
//
// It refuses, journaling nothing and in this order: no such command; not held
// (ReasonWrongState); another principal's (ReasonNotYours); held HeldTTL or
// more before now, which a Tick has not yet resolved as held-expired
// (ReasonWrongState; the TTL is the owner's 8 hours, Q6); a bad operator; a
// bad binding; Shown is not the digest of the held text (ReasonTextNotShown:
// the console shows the text again first); the epoch or the target and launch
// do not fit the reason it is held for (ReasonEpochNotLater, ReasonBadRelease,
// see releaseRule); the binding's expected turn is not the lead's turn now
// (ReasonTurnChanged); a bad or used new id; the new text over the cap; no
// room in the queue. A held text that is missing or changed resolves the send
// as text-lost (one record) and refuses ReasonTextLost.
func (m *Machine) ReleaseHeld(rel Release, now time.Time) (Admission, error) {
	if m.parts == nil {
		return Admission{}, ErrNoDesk
	}
	c, ref := m.heldOf(rel.ID, rel.Binding.Principal)
	b := rel.Binding
	switch {
	case ref != nil:
		return Admission{}, ref
	case !now.Before(c.desk.heldAt.Add(m.limits.HeldTTL)):
		return Admission{}, refusal(ReasonWrongState, c.id, "held send %q expired at %s; the next Tick resolves it as held-expired", c.id, c.desk.heldAt.Add(m.limits.HeldTTL).UTC().Format(time.RFC3339))
	case !validOperator(rel.Operator):
		return Admission{}, refusal(ReasonBadOperator, c.id, "a release names its operator, printable and at most %d bytes", maxOperatorBytes)
	case b.problem() != "":
		return Admission{}, refusal(ReasonBadBinding, c.id, "the desk binding's %s is not valid", b.problem())
	case rel.Shown != c.desk.digest:
		return Admission{}, refusal(ReasonTextNotShown, c.id, "the release did not see the text of %q", c.id)
	}
	if ref := releaseRule(c, b); ref != nil {
		return Admission{}, ref
	}
	if cur, _ := m.Turn(c.target, b.Launch); b.ExpectedTurn != cur {
		return Admission{}, refusal(ReasonTurnChanged, c.id, "the lead is at turn %d (in progress %v), the release saw %d (%v)", cur.Completed, cur.InProgress, b.ExpectedTurn.Completed, b.ExpectedTurn.InProgress)
	}
	switch {
	case !ValidName(rel.NewID):
		return Admission{}, refusal(ReasonBadID, c.id, "new id %q does not match the name grammar", safeField(rel.NewID, 70))
	case m.cmds[rel.NewID] != nil:
		return Admission{}, refusal(ReasonDuplicateID, c.id, "a command with id %q exists", rel.NewID)
	}
	held, lost, err := m.sideText(c)
	header := HeaderLine(c.id, c.sender, c.kind) + "\n"
	switch {
	case err != nil:
		return Admission{}, err
	case lost != "":
		ref, err := m.loseText(c, lost, now)
		if err != nil {
			return Admission{}, err
		}
		return Admission{}, ref
	}
	text := RenderText(rel.NewID, c.sender, c.kind, held[len(header):])
	if len(text) > m.limits.MaxTextBytes {
		return Admission{}, refusal(ReasonTooLong, c.id, "the text with the new id is %d bytes, the limit is %d", len(text), m.limits.MaxTextBytes)
	}
	if ref := m.queueRoom(c.id, c.target, len(text)); ref != nil {
		return Admission{}, ref
	}
	if err := m.parts.Texts.Put(rel.NewID, text); err != nil {
		return Admission{}, err
	}
	r := base(c, now)
	r.Type, r.From, r.To, r.Reason = RecordHeldRelease, StateHeld, StateResolved, ReasonOperatorResend
	r.Detail = "released as " + rel.NewID
	r.Operator, r.EvidenceKind, r.Evidence = rel.Operator, EvidenceOwnerDecision, releasedEvidence
	r.Replacement, r.Desk = rel.NewID, deskRecord(b, text)
	if err := m.commit(r); err != nil {
		m.dropText(rel.NewID)
		return Admission{}, err
	}
	return Admission{ID: rel.NewID, Target: c.target, Header: HeaderLine(rel.NewID, c.sender, c.kind), Text: text}, nil
}

// checkHeldRelease checks a release record by the rules of ReleaseHeld, except
// the text shown and the turn, which are not journaled. The deadline is
// checked at the record's time: a release at or after HeldTTL from the hold is
// refused, as ReleaseHeld refuses it.
func (m *Machine) checkHeldRelease(r Record) error {
	c := m.cmds[r.ID]
	switch {
	case c == nil || c.desk == nil || c.state != StateHeld:
		return fmt.Errorf("a release of %q, which is not a held desk send", safeField(r.ID, 70))
	case !r.At.Before(c.desk.heldAt.Add(m.limits.HeldTTL)):
		return fmt.Errorf("a release of %q at or after its hold expired at %s", c.id, c.desk.heldAt.Add(m.limits.HeldTTL).UTC().Format(time.RFC3339))
	case r.Target != c.target.String() || r.Sender != c.sender.String() || r.Kind != c.kind:
		return fmt.Errorf("a release names a different sender, target or kind than %q", c.id)
	case r.From != StateHeld || r.To != StateResolved || r.Reason != ReasonOperatorResend || r.Detail != "released as "+r.Replacement ||
		r.EvidenceKind != EvidenceOwnerDecision || r.Evidence != releasedEvidence || !validOperator(r.Operator) ||
		r.Of != "" || r.Held != 0 || r.Piece != "" || r.Desk == nil:
		return errors.New("a release resolves a held send as operator-resend, on a named operator's decision, with the new binding")
	case !ValidName(r.Replacement) || m.cmds[r.Replacement] != nil:
		return fmt.Errorf("a release names a bad or used new id %q", safeField(r.Replacement, 70))
	}
	b := r.Desk.binding()
	if b.Principal != c.desk.b.Principal {
		return fmt.Errorf("a release of %q by another principal", c.id)
	}
	if p := b.problem(); p != "" {
		return fmt.Errorf("the desk binding's %s is not valid", p)
	}
	if ref := releaseRule(c, b); ref != nil {
		return ref
	}
	if !lowerHex(r.Desk.Digest, 64) {
		return errors.New("a release carries the digest of the new text")
	}
	if min := len(HeaderLine(r.Replacement, c.sender, c.kind)) + 2; r.Desk.Size < min || r.Desk.Size > m.limits.MaxTextBytes {
		return fmt.Errorf("a new text of %d bytes, not between %d and %d", r.Desk.Size, min, m.limits.MaxTextBytes)
	}
	if ref := m.queueRoom(c.id, c.target, r.Desk.Size); ref != nil {
		return ref
	}
	return nil
}

// applyHeldRelease resolves the held send of a release record and queues the
// new command at the tail of its target's queue.
func (m *Machine) applyHeldRelease(r Record) {
	c := m.cmds[r.ID]
	key := c.target.String()
	m.held[key] = remove(m.held[key], c)
	if len(m.held[key]) == 0 {
		delete(m.held, key)
	}
	c.state, c.updated, c.reason, c.detail = StateResolved, r.At, r.Reason, r.Detail
	c.evidenceKind, c.evidence, c.operator, c.replacement = r.EvidenceKind, r.Evidence, r.Operator, r.Replacement
	n := &command{
		id: r.Replacement, kind: c.kind, sender: c.sender, target: c.target, state: StateQueued,
		reason: ReasonOperatorResend, detail: "released from " + c.id, evidenceKind: r.EvidenceKind, evidence: r.Evidence,
		operator: r.Operator, admitted: r.At, updated: r.At, of: c.id, order: r.Seq,
		desk: &deskInfo{b: r.Desk.binding(), digest: r.Desk.Digest, size: r.Desk.Size},
	}
	m.cmds[n.id] = n
	m.queues[key] = append(m.queues[key], n)
}
