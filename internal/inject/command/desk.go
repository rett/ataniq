package command

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"time"
)

// ErrNoDesk is returned by every desk call on a machine made by New or
// Restore, which has no desk parts. Nothing is journaled.
var ErrNoDesk = errors.New("command: desk sends need a machine made by NewDesk or RestoreDesk")

// formDesk is the record form of every record about a desk send.
const formDesk = 2

// maxDeskField is the most bytes of an issuer, client ID, target, launch or
// bound session in a desk binding.
const maxDeskField = 256

// DeskPrincipal is the desk principal a send was admitted for. Its parts are
// opaque and compared whole.
type DeskPrincipal struct {
	Issuer, ClientID string
}

// String renders the principal for a detail, issuer "/" client ID.
func (p DeskPrincipal) String() string { return p.Issuer + "/" + p.ClientID }

// Turn is the turn state of a lead at one launch: how many turns completed
// and whether one is running. It has the fields of deskcontrol.Turn.
type Turn struct {
	Completed  uint64
	InProgress bool
}

// DeskBinding is what a desk send was admitted under, at control admission
// (N4 2.6): the principal, the control window's epoch, the target as the
// directory names it (target v2), the full launch ID, the home session bound
// at admission, the turn the lead was at, and the control admission's ID. The
// launch and session are opaque and compared whole; the target is compared
// whole and must be a well-formed target v2 whose project is that of the
// send's rendered Target, which stays its queue (leadsQueue).
type DeskBinding struct {
	Principal    DeskPrincipal
	Epoch        uint64
	Target       string
	Launch       string
	BoundSession string
	ExpectedTurn Turn
	AdmissionID  string
}

// problem names the first member of the binding that is not valid, or is
// empty. Issuer, client ID, target, launch and bound session are 1 to 256
// bytes of 0x21 to 0x7e without a quote or a backslash, the epoch is not 0 and
// the admission ID is 32 lower-case hexadecimal digits.
func (b DeskBinding) problem() string {
	switch {
	case !journalSafe(b.Principal.Issuer, maxDeskField):
		return "issuer"
	case !journalSafe(b.Principal.ClientID, maxDeskField):
		return "client ID"
	case b.Epoch == 0:
		return "epoch"
	case !journalSafe(b.Target, maxDeskField):
		return "target"
	case !journalSafe(b.Launch, maxDeskField):
		return "launch"
	case !journalSafe(b.BoundSession, maxDeskField):
		return "bound session"
	case !lowerHex(b.AdmissionID, 32):
		return "admission ID"
	}
	return ""
}

// detailPrefix is what a refusal of a desk send says of who sent it: "desk",
// the principal and "admission" with the admission ID. A member that is not
// valid (problem) is left out, never copied: the refusal may be for that very
// member, and its bytes are the caller's, not checked.
func (b DeskBinding) detailPrefix() string {
	p := "desk"
	if journalSafe(b.Principal.Issuer, maxDeskField) && journalSafe(b.Principal.ClientID, maxDeskField) {
		p += " " + b.Principal.String()
	}
	if lowerHex(b.AdmissionID, 32) {
		p += " admission " + b.AdmissionID
	}
	return p
}

// journalSafe reports whether s is 1 to limit bytes of 0x21 to 0x7e without a
// quote or a backslash: the identifier grammar of the control journal.
func journalSafe(s string, limit int) bool {
	if len(s) < 1 || len(s) > limit {
		return false
	}
	for i := 0; i < len(s); i++ {
		if c := s[i]; c < 0x21 || c > 0x7e || c == '"' || c == '\\' {
			return false
		}
	}
	return true
}

// lowerHex reports whether s is n lower-case hexadecimal digits.
func lowerHex(s string, n int) bool {
	if len(s) != n {
		return false
	}
	for i := 0; i < len(s); i++ {
		if c := s[i]; (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// textDigest is the digest a desk send's record carries for its text: the
// SHA-256 of the whole text, header included, in lower-case hexadecimal.
func textDigest(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:])
}

// DeskRecord is the desk member of a form-2 record: the binding, flattened,
// with the digest and size of the side text.
type DeskRecord struct {
	Issuer         string `json:"issuer"`
	ClientID       string `json:"client_id"`
	Epoch          uint64 `json:"epoch"`
	Target         string `json:"target"`
	Launch         string `json:"launch"`
	BoundSession   string `json:"bound_session"`
	TurnCompleted  uint64 `json:"turn_completed"`
	TurnInProgress bool   `json:"turn_in_progress"`
	AdmissionID    string `json:"admission_id"`
	// Digest is textDigest of the whole text and Size its length in bytes.
	Digest string `json:"digest"`
	Size   int    `json:"size"`
}

func deskRecord(b DeskBinding, text string) *DeskRecord {
	return &DeskRecord{
		Issuer: b.Principal.Issuer, ClientID: b.Principal.ClientID, Epoch: b.Epoch,
		Target: b.Target, Launch: b.Launch, BoundSession: b.BoundSession,
		TurnCompleted: b.ExpectedTurn.Completed, TurnInProgress: b.ExpectedTurn.InProgress,
		AdmissionID: b.AdmissionID, Digest: textDigest(text), Size: len(text),
	}
}

func (d *DeskRecord) binding() DeskBinding {
	return DeskBinding{
		Principal: DeskPrincipal{Issuer: d.Issuer, ClientID: d.ClientID}, Epoch: d.Epoch,
		Target: d.Target, Launch: d.Launch, BoundSession: d.BoundSession,
		ExpectedTurn: Turn{Completed: d.TurnCompleted, InProgress: d.TurnInProgress},
		AdmissionID:  d.AdmissionID,
	}
}

// deskInfo is the machine's memory of a desk send: its binding and the digest
// and size of its side text, never the text.
type deskInfo struct {
	b      DeskBinding
	digest string
	size   int
	heldAt time.Time // when it was held, while it is held
}

// GateInput is what BeginDispatch asks the dispatch gate about a desk send,
// field for field deskcontrol.DispatchInput.
type GateInput struct {
	Principal    DeskPrincipal
	Epoch        uint64
	Target       string
	Launch       string
	BoundSession string
	// TurnHolds is the verdict of the turn rule.
	TurnHolds bool
}

// GateVerdict is the gate's answer, field for field
// deskcontrol.DispatchVerdict: Pass, or the reason to hold the send.
type GateVerdict struct {
	Pass bool
	Hold Reason
}

// DispatchGate is asked before every paste of a desk send. The composition
// adapts deskcontrol's gate to it.
type DispatchGate interface {
	GateDispatch(GateInput) GateVerdict
}

// DeskParts are what a machine needs for desk sends: the dispatch gate and the
// store of the side texts.
type DeskParts struct {
	Gate  DispatchGate
	Texts TextStore
}

// NewDesk returns an empty Machine that takes desk sends besides the other
// commands. Both parts are required.
func NewDesk(limits Limits, journal Journal, parts DeskParts) (*Machine, error) {
	if parts.Gate == nil || parts.Texts == nil {
		return nil, errors.New("command: desk sends need a dispatch gate and a text store")
	}
	m, err := New(limits, journal)
	if err != nil {
		return nil, err
	}
	m.parts = &parts
	return m, nil
}

// deskRateKey is the key of a principal's rate window. No Sender renders it.
func deskRateKey(p DeskPrincipal) string { return "desk:" + p.String() }

// SubmitDesk admits a desk send, or refuses it. The rules are those of Submit,
// in its order, with three changes: the sender must be Daemon (the header
// renders from=ataniq; the principal is in the binding), anything else is
// refused as edge-refused; the binding is checked right after the edge, and
// its target must name the lead of msg.To (ReasonBadBinding); and the rate
// window is the principal's, so desk sends neither spend nor meet the
// daemon's own budget. A refusal is journaled as a
// form-2 record whose detail names the principal and the admission ID, each
// only when it is valid (a refusal for a bad member never copies it).
//
// On admission the text is put in the text store first: an error there is
// returned and nothing is journaled. Then the accepted record (form 2, with
// the binding, the digest and the size, no text) and the queued record are
// journaled as Submit does; when the accepted record fails, the stored text is
// removed again.
func (m *Machine) SubmitDesk(msg Message, b DeskBinding, now time.Time) (Admission, error) {
	if m.parts == nil {
		return Admission{}, ErrNoDesk
	}
	if ref := m.admit(msg, now, &b); ref != nil {
		return Admission{}, m.refuseAdmission(msg, ref, formDesk, now)
	}
	text := RenderText(msg.ID, msg.From, msg.Kind, msg.Body)
	if err := m.parts.Texts.Put(msg.ID, text); err != nil {
		return Admission{}, err
	}
	rec := Record{
		At: now, V: formDesk, ID: msg.ID, Target: msg.To.String(), Sender: msg.From.String(),
		Kind: msg.Kind, To: StateAccepted, Desk: deskRecord(b, text),
	}
	if err := m.commit(rec); err != nil {
		m.dropText(msg.ID)
		return Admission{}, err
	}
	adm := Admission{ID: msg.ID, Target: msg.To, Header: HeaderLine(msg.ID, msg.From, msg.Kind), Text: text}
	if err := m.commit(queuedRecord(m.cmds[msg.ID], now)); err != nil {
		return adm, err
	}
	return adm, nil
}

// checkForm checks the form of a record: form 2 exactly on the records about
// desk sends (and maybe on a refusal at admission), no text on form 2, and a
// desk member only on the creation of a desk send.
func (m *Machine) checkForm(r Record) error {
	if r.V != 0 && r.V != formDesk {
		return fmt.Errorf("record form %d is not known", r.V)
	}
	if r.V == formDesk && r.Text != "" {
		return errors.New("a form-2 record carries no text")
	}
	creates := r.Type == "" && r.From == "" && r.To == StateAccepted
	if r.Desk != nil && !(creates && r.V == formDesk) && r.Type != RecordHeldRelease {
		return errors.New("only the creation or the release of a desk send carries a desk member")
	}
	var desk bool
	switch {
	case r.Type == "" && r.From == "" && r.To == StateRefused:
		if r.Reason == ReasonBadBinding && r.V != formDesk {
			return errors.New("a refusal for a bad binding is form 2")
		}
		return nil
	case creates:
		if r.V == formDesk && r.Desk == nil {
			return errors.New("a form-2 creation carries its desk binding")
		}
		return nil
	case r.Type == RecordHeldRelease:
		desk = true
	case r.Type == RecordRelease, r.Type == "" && r.From == "":
	default:
		c := m.cmds[r.ID]
		if c == nil {
			return nil // refused as an unknown command
		}
		desk = c.desk != nil
	}
	if desk != (r.V == formDesk) {
		if desk {
			return fmt.Errorf("a record about desk send %q is form 2", r.ID)
		}
		return errors.New("a form-2 record about a command that is not a desk send")
	}
	return nil
}

// checkNewDesk checks the creation of a desk send, whose text is not in the
// record: the sender is the daemon, the binding is valid, and the digest and
// size can be those of a text with the command's header.
func (m *Machine) checkNewDesk(r Record) error {
	if r.Sender != Daemon().String() {
		return fmt.Errorf("a desk send is from %s, not %q", Daemon(), safeField(r.Sender, 70))
	}
	d := r.Desk
	if p := d.binding().problem(); p != "" {
		return fmt.Errorf("the desk binding's %s is not valid", p)
	}
	if !leadsQueue(d.Target, r.Target) {
		return fmt.Errorf("the desk binding's target does not name the lead %q", safeField(r.Target, 70))
	}
	if !lowerHex(d.Digest, 64) {
		return errors.New("a desk send carries the digest of its text")
	}
	if min := len(HeaderLine(r.ID, Daemon(), r.Kind)) + 2; d.Size < min || d.Size > m.limits.MaxTextBytes {
		return fmt.Errorf("a desk text of %d bytes, not between %d and %d", d.Size, min, m.limits.MaxTextBytes)
	}
	return nil
}

// bytes is what the command counts against the queue's byte cap: its text,
// or for a desk send the size of its side text.
func (c *command) bytes() int {
	if c.desk != nil {
		return c.desk.size
	}
	return len(c.text)
}

// live reports whether c is a desk send whose text is still needed.
func (c *command) live() bool {
	switch c.state {
	case StateAccepted, StateQueued, StateDispatching, StateUncertain, StateHeld:
		return c.desk != nil
	}
	return false
}

// DeskView is the binding of a desk send with the digest and size of its
// text, and never the text.
type DeskView struct {
	Binding DeskBinding
	Digest  string
	Size    int
}

// RestoreDesk is Restore for a machine with desk parts. It replays the records
// as Restore does and makes the same completions. Then, each as a new record
// stamped now, every queued desk send is held as daemon-restart (the epochs of
// an earlier process are never asked about, and no turn from before the
// restart is known), and every held desk send whose text is missing or does
// not match its record is resolved as text-lost. A send held before keeps its
// reason and the time it was held. Last it sweeps the text store: every text
// whose id is not a desk send that is accepted, queued, dispatching, uncertain
// or held is removed. A store error other than a missing text fails the
// restore with that error and no machine.
func RestoreDesk(limits Limits, journal Journal, records []Record, parts DeskParts, now time.Time) (*Machine, error) {
	m, err := NewDesk(limits, journal, parts)
	if err != nil {
		return nil, err
	}
	if err := m.replay(records); err != nil {
		return nil, err
	}
	if err := m.complete(now); err != nil {
		return nil, err
	}
	for _, key := range m.targetKeys() {
		for _, c := range append([]*command(nil), m.queues[key]...) {
			if c.desk == nil || c.state != StateQueued {
				continue
			}
			if err := m.hold(c, ReasonDaemonRestart, "queued when the daemon restarted", now); err != nil {
				return nil, err
			}
		}
	}
	for _, key := range m.targetKeys() {
		for _, c := range append([]*command(nil), m.held[key]...) {
			if err := m.loseIfLost(c, now); err != nil {
				return nil, err
			}
		}
	}
	if err := m.sweepTexts(); err != nil {
		return nil, err
	}
	return m, nil
}

// deskDispatch is the part of BeginDispatch for a queued desk send at the
// head. It computes the turn rule and asks the gate once. A verdict that names
// one of the nine reasons holds the send (one record) and the call is refused
// with ReasonHeadHeld; a contradictory verdict writes nothing and is refused
// with ReasonBadVerdict. On a pass it reads the text and checks it against its
// record. A text that is missing or does not match resolves the send as
// text-lost, and the call is refused with ReasonTextLost; any other store
// error is returned and nothing is written.
func (m *Machine) deskDispatch(head *command, now time.Time) (string, error) {
	b := head.desk.b
	v := m.parts.Gate.GateDispatch(GateInput{
		Principal: b.Principal, Epoch: b.Epoch, Target: b.Target, Launch: b.Launch,
		BoundSession: b.BoundSession, TurnHolds: m.turnHolds(head),
	})
	switch {
	case v.Pass && v.Hold == "":
	case !v.Pass && holdReasons[v.Hold]:
		if err := m.hold(head, v.Hold, "held by the dispatch gate", now); err != nil {
			return "", err
		}
		return "", refusal(ReasonHeadHeld, head.id, "desk send %q is held (%s); the next head may dispatch", head.id, v.Hold)
	default:
		return "", refusal(ReasonBadVerdict, head.id, "the dispatch gate answered pass %v with %q", v.Pass, safeField(string(v.Hold), 40))
	}
	text, lost, err := m.sideText(head)
	if err != nil {
		return "", err
	}
	if lost != "" {
		ref, err := m.loseText(head, lost, now)
		if err != nil {
			return "", err
		}
		return "", ref
	}
	return text, nil
}
