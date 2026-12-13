package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"ataniq/internal/approval/controlcard"
	"ataniq/internal/approval/ownerwire"
	"ataniq/internal/approval/record"
	"ataniq/internal/seatapp"
)

// The hooks of the seat journal on the control cards' path: every control
// decision is written and synced to the journal before it is sent, and its
// outcome is written after; the seat's own acts on a desk are written after
// they are taken. A control card is one whose id begins "cc-"; every other
// card (a Qargi card) takes the path it always took and is never journaled.

// maxPendingControl is the most control challenges the hook keeps room for
// at once, as the link keeps room for the answers at the gate.
const maxPendingControl = 64

// errCredentialSize says the assertion's credential id is not the size of a
// passkey's: nothing was journaled and nothing was sent.
var errCredentialSize = errors.New("ataniq-seat: the credential id is not of a passkey's size")

// shownControlSource is what the daemon port must have for a control decision
// to be relayed: the canonical bytes of the card it showed under a digest
// (package seatlink's Daemon has it). A port without it relays none.
type shownControlSource interface {
	ShownControlBytes(id, sha256 string) ([]byte, bool)
}

// isControlID reports whether id is a control card's.
func isControlID(id string) bool { return strings.HasPrefix(id, seatapp.ControlID) }

// pendingControl is a control decision between its challenge and its
// decision: what the phone was asked to sign, kept so that the decision is
// written from what was asked and never from what the browser sent.
type pendingControl struct {
	id, binding string
	approve     bool
	card        []byte
	kind        string
	key         string
	expires     time.Time
}

// controlHook is the journal's side of one gate's guard: the shared journal,
// the gate's pin that every record names, and the pending decisions of this
// gate. A nil hook, or one with no journal, refuses every control decision
// with seat-journal-off.
type controlHook struct {
	j    *seatJournal
	gate string
	logf func(format string, args ...any)
	now  func() time.Time

	mu      sync.Mutex
	pending map[string]pendingControl
	order   []string
}

// newControlHook makes the hook of the gate with the pin gate over the
// journal j, which is nil when no journal was asked for. logf, when not nil,
// receives fixed lines that end in a newline.
func newControlHook(j *seatJournal, gate string, logf func(string, ...any)) *controlHook {
	return &controlHook{j: j, gate: gate, logf: logf, now: time.Now, pending: map[string]pendingControl{}}
}

// code is the code that refuses control decisions now, or "".
func (h *controlHook) code() string {
	if h == nil {
		return codeJournalOff
	}
	return h.j.status()
}

func (h *controlHook) log(format string, args ...any) {
	if h != nil && h.logf != nil {
		h.logf(format, args...)
	}
}

// refusal is the error of a decision refused for the journal's code.
func refusal(code string) error {
	return fmt.Errorf("%w (%s)", seatapp.ErrDecisionsInhibited, code)
}

// journalCode is the fixed code of an error of the journal.
func journalCode(err error) string {
	var je *journalError
	if errors.As(err, &je) {
		return je.code
	}
	return codeJournalFailed
}

// forget drops the pending entry of a challenge.
func (h *controlHook) forget(id string) {
	if h == nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.removeLocked(id)
}

func (h *controlHook) removeLocked(id string) {
	if _, ok := h.pending[id]; !ok {
		return
	}
	delete(h.pending, id)
	for i, o := range h.order {
		if o == id {
			h.order = append(h.order[:i], h.order[i+1:]...)
			break
		}
	}
}

// take removes and returns the pending entry of a challenge.
func (h *controlHook) take(id string) (pendingControl, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	p, ok := h.pending[id]
	h.removeLocked(id)
	return p, ok
}

// keep stores the pending entry of a challenge. It first drops the entries
// whose time ran out and then the oldest ones, as many as it takes to keep
// at most maxPendingControl, and returns their ids for the inner port to be
// told.
func (h *controlHook) keep(id string, p pendingControl) (evicted []string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	now := h.now()
	h.removeLocked(id)
	for _, o := range append([]string(nil), h.order...) {
		if !now.Before(h.pending[o].expires) {
			h.removeLocked(o)
			evicted = append(evicted, o)
		}
	}
	for len(h.order) >= maxPendingControl {
		o := h.order[0]
		h.removeLocked(o)
		evicted = append(evicted, o)
	}
	h.pending[id] = p
	h.order = append(h.order, id)
	return evicted
}

// challenge is DecideChallenge for a control card, after the guard allowed
// it: it checks that the card the link showed is the one the page named, with
// the bytes the phone was shown, and keeps what the phone is asked to sign.
func (h *controlHook) challenge(g guardedDaemon, ctx context.Context, r seatapp.DecideChallengeRequest) (seatapp.DecideChallenge, error) {
	if code := h.code(); code != "" {
		return seatapp.DecideChallenge{}, g.refuse(code)
	}
	src, ok := g.Daemon.(shownControlSource)
	if !ok {
		return seatapp.DecideChallenge{}, seatapp.ErrCardChanged
	}
	b, ok := src.ShownControlBytes(r.ID, r.BindingSHA256)
	if !ok {
		return seatapp.DecideChallenge{}, seatapp.ErrCardChanged
	}
	// The port is asked, not trusted: the bytes must be the digest asked, be
	// canonical, and name this card and the gate this guard is for.
	card, err := controlcard.Decode(b)
	if err != nil || record.Digest(b) != r.BindingSHA256 || card.ID != r.ID || card.Home.Gate != h.gate {
		return seatapp.DecideChallenge{}, seatapp.ErrCardChanged
	}
	if canon, err := controlcard.Encode(card); err != nil || !bytes.Equal(canon, b) {
		return seatapp.DecideChallenge{}, seatapp.ErrCardChanged
	}
	ch, err := g.Daemon.DecideChallenge(ctx, r)
	if err != nil {
		return ch, err
	}
	if !record.IsLowerHex(ch.ID, ownerwire.ChallengeIDLength) || !record.IsLowerHex(r.Credential, ownerwire.KeyIDLength) {
		g.DropChallenge(ch.ID)
		return seatapp.DecideChallenge{}, seatapp.ErrCardChanged
	}
	for _, id := range h.keep(ch.ID, pendingControl{id: r.ID, binding: r.BindingSHA256, approve: r.Approve,
		card: b, kind: card.Kind, key: r.Credential, expires: ch.Expires}) {
		g.innerDrop(id)
	}
	return ch, nil
}

// decide is Decide for a control card, after the guard allowed it: it writes
// the decision to the journal and syncs it, and only then relays the
// decision; it writes the outcome after.
func (h *controlHook) decide(g guardedDaemon, ctx context.Context, r seatapp.DecideRequest) (seatapp.DecideResult, error) {
	if code := h.code(); code != "" {
		// No journal, or one that cannot be written: nothing is relayed, and
		// the room of the challenge is let go.
		h.forget(r.ChallengeID)
		g.innerDrop(r.ChallengeID)
		return seatapp.DecideResult{}, g.refuse(code)
	}
	p, ok := h.take(r.ChallengeID)
	f := r.Frame
	if !ok || p.id != f.ID || p.binding != f.BindingSHA256 || p.approve != f.Approve {
		g.innerDrop(r.ChallengeID)
		return seatapp.DecideResult{}, seatapp.ErrCardChanged
	}
	if n := len(r.CredentialID); n < ownerwire.MinCredentialIDBytes || n > ownerwire.MaxCredentialIDBytes {
		g.innerDrop(r.ChallengeID)
		return seatapp.DecideResult{}, errCredentialSize
	}
	word := record.DecisionDeny
	if p.approve {
		word = record.DecisionApprove
	}
	seq, err := h.j.append(&jDecision{Kind: jkDecision, Gate: h.gate, CardID: p.id, CardKind: p.kind, CardSHA256: p.binding,
		Card: p.card, Decision: word, KeyID: p.key, CredentialID: base64.RawURLEncoding.EncodeToString(r.CredentialID),
		ChallengeID: r.ChallengeID})
	if err != nil {
		g.innerDrop(r.ChallengeID)
		return seatapp.DecideResult{}, g.refuse(journalCode(err))
	}
	res, derr := g.Daemon.Decide(ctx, r)
	o := &jOutcome{Kind: jkOutcome, Ref: seq}
	switch {
	case derr == nil && stateWord(res.State):
		o.Result, o.State = jrReported, res.State
	case derr == nil:
		o.Result, o.Code = jrUnknown, "state-unusable"
	default:
		o.Result, o.Code = resultOfError(derr)
	}
	if _, err := h.j.append(o); err != nil {
		h.log("ataniq-seat: the outcome of a control decision could not be written: %s\n", journalCode(err))
	}
	return res, derr
}

// refusedErrors are the errors the app's port declares for a call that, for
// certain, did nothing, with the fixed code the journal gives each.
var refusedErrors = []struct {
	err  error
	code string
}{
	{seatapp.ErrChallengeStale, "challenge-stale"},
	{seatapp.ErrCardChanged, "card-changed"},
	{seatapp.ErrCardExpired, "card-expired"},
	{seatapp.ErrCannotDecide, "cannot-decide"},
	{seatapp.ErrAssertionRefused, "assertion-refused"},
	{seatapp.ErrKeyRevoked, "key-revoked"},
	{seatapp.ErrKeyProbation, ownerwire.CodeKeyProbation},
	{seatapp.ErrClockBack, ownerwire.CodeClockBack},
	{seatapp.ErrKindRefused, "kind-refused"},
	{seatapp.ErrBusy, "busy"},
	{seatapp.ErrNotOffered, "not-offered"},
	{seatapp.ErrDaemonUnavailable, "unavailable"},
	{seatapp.ErrTooLarge, "too-large"},
	{seatapp.ErrRemovalTargetUnavailable, ownerwire.CodeRemovalTargetUnavailable},
	{seatapp.ErrControlStale, "control-stale"},
	{seatapp.ErrNoCard, "no-card"},
}

// resultOfError is the result and the code of a call that failed: a listed
// refusal says for certain that nothing was done; the lost answer and any
// error not in the table say that it is not known.
func resultOfError(err error) (result, code string) {
	if errors.Is(err, seatapp.ErrOutcomeUnknown) {
		return jrUnknown, "outcome-unknown"
	}
	for _, e := range refusedErrors {
		if errors.Is(err, e.err) {
			return jrRefused, e.code
		}
	}
	return jrUnknown, "other-error"
}

// act journals one of the seat's own acts on a desk after the inner port
// answered it. A key-removal request has already ensured the marker. A
// failed write is logged and makes the journal failed, and the act stands.
func (h *controlHook) act(a seatapp.ControlActRequest, res seatapp.ControlActResult, err error) {
	if h == nil || h.j.status() != "" {
		return
	}
	rec := &jAct{Kind: jkAct, Gate: h.gate, Act: a.Act, Principal: a.Principal, Epoch: a.Epoch, RemoveKeyID: a.RemoveKeyID}
	if err != nil {
		rec.Result, rec.Code = resultOfError(err)
	} else {
		rec.Result = jrReported
		if a.Act == seatapp.ControlActUnlock || a.Act == seatapp.ControlActKeyRemove {
			if ownerwire.ValidControlCardID(res.Card) {
				rec.CardID = res.Card
			} else {
				rec.Result, rec.Code = jrUnknown, "other-error"
			}
		}
	}
	if !actOK(rec) {
		// Not a record the journal can hold (the call never went out, as the
		// link refuses such a request): nothing happened, nothing to keep.
		h.log("ataniq-seat: an act was not journaled: not a form the journal holds\n")
		return
	}
	if _, jerr := h.j.append(rec); jerr != nil {
		h.log("ataniq-seat: an act could not be journaled: %s\n", journalCode(jerr))
	}
}
