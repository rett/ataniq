package rbstate

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"ataniq/internal/renderbroker/rbjson"
	"ataniq/internal/renderbroker/rbrecord"
)

// The authority rule of formats.md section 1: the witness is the authority
// and the store is only a copy that must match it. Every decision that
// appends, admits, retires or serves first finds the store equal to the
// witness, and takes the quarantine, the pending release, the retirement and
// the clock floor from the witness, never from the store.

// summaryExcluded are the entry members the witnessed entry digest leaves
// out: the counters and the stops are witnessed on their own, and the
// quarantine and retirement are copies of the witness.
var summaryExcluded = []string{"quarantined", "retired", "counters", "stopped"}

// EntryDigest is the witnessed entry: the sha256 of the canonical store entry
// without quarantined, retired, counters and stopped, with its slot key added
// as member key.
func EntryDigest(key string, e *Entry) (string, error) {
	wire, err := json.Marshal(e)
	if err != nil {
		return "", err
	}
	o, err := rbjson.Parse(wire)
	if err != nil {
		return "", err
	}
	for _, k := range summaryExcluded {
		delete(o, k)
	}
	o["key"] = key
	c, err := canonical(o)
	if err != nil {
		return "", err
	}
	return rbjson.ByteDigest(c), nil
}

// ReceiptHead is the head of a stored receipt chain: the last receipt's
// sequence and record digest, or nil for an empty chain.
func ReceiptHead(chain []json.RawMessage) (*Head, error) {
	if len(chain) == 0 {
		return nil, nil
	}
	last := chain[len(chain)-1]
	o, err := rbjson.Parse(last)
	if err != nil {
		return nil, fmt.Errorf("head receipt: %w", err)
	}
	sequence, ok := o["sequence"].(int64)
	if !ok {
		return nil, errors.New("head receipt has no sequence")
	}
	digest, err := rbjson.RecordDigest(last)
	if err != nil {
		return nil, err
	}
	return &Head{Sequence: sequence, SHA256: digest}, nil
}

// Summarize recomputes the witnessed summary of a store entry filed under
// key, not committed. An entry that injected damage left with a value of
// another type, or without its digest, has no summary.
func Summarize(key string, e *Entry) (Summary, error) {
	if e == nil {
		return Summary{}, errors.New("no store entry")
	}
	if bad := e.Damaged(); len(bad) > 0 {
		return Summary{}, fmt.Errorf("damaged: %s", strings.Join(bad, "; "))
	}
	if e.Digest == nil {
		return Summary{}, errors.New("no digest")
	}
	head, err := ReceiptHead(e.Receipts)
	if err != nil {
		return Summary{}, err
	}
	entry, err := EntryDigest(key, e)
	if err != nil {
		return Summary{}, err
	}
	stops := make([]Pair, 0, len(e.Stopped))
	for _, s := range e.Stopped {
		stops = append(stops, Pair{s.Sequence, s.Code})
	}
	plans := make(map[string]string, len(e.ReleasePlans))
	for k, p := range e.ReleasePlans {
		plans[k] = p.Digest
	}
	return Summary{Digest: *e.Digest, Head: head, Counters: e.Counters, Stops: stops,
		Notices: maps.Clone(e.StopNotices), Plans: plans, Entry: entry}, nil
}

// SameSummary compares two summaries, committed aside.
func SameSummary(a, b Summary) bool {
	a.Committed, b.Committed = false, false
	x, err1 := canonical(a)
	y, err2 := canonical(b)
	return err1 == nil && err2 == nil && bytes.Equal(x, y)
}

// PolicyOf recomputes the policy the store holds: the digest of its
// configuration and its stored qualification records.
func PolicyOf(s *StoreDoc) (Policy, error) {
	config, err := encode(s.Config)
	if err != nil {
		return Policy{}, fmt.Errorf("config: %w", err)
	}
	return Policy{Config: rbjson.ByteDigest(config), Qualifications: maps.Clone(s.Qualifications)}, nil
}

// PolicyAgrees tells whether the store's policy equals the witnessed one.
func PolicyAgrees(s *StoreDoc, w *WitnessDoc) bool {
	p, err := PolicyOf(s)
	return err == nil && samePolicy(p, w.Policy)
}

// copiesOf returns the store copies of a witness entry.
func copiesOf(we *WitnessEntry) (quarantined *string, retired *RetiredCopy) {
	if we == nil {
		return nil, nil
	}
	if we.Quarantine != nil {
		q := *we.Quarantine
		quarantined = &q
	}
	if we.Retired != nil {
		retired = &RetiredCopy{By: *we.Retired}
	}
	return quarantined, retired
}

// CopiesAgree tells whether a store entry's quarantine and retirement copies
// equal the witness.
func CopiesAgree(e *Entry, we *WitnessEntry) bool {
	q, r := copiesOf(we)
	return equalPtr(e.Quarantined, q) && equalPtr(e.Retired, r)
}

func equalPtr[T comparable](a, b *T) bool { return (a == nil) == (b == nil) && (a == nil || *a == *b) }

// EnvelopeAgrees tells whether the envelope's store entry, filed under id,
// equals its witnessed summary and its copies equal the witness. A missing
// entry on either side, or a witness entry with no summary, disagrees.
func EnvelopeAgrees(s *StoreDoc, w *WitnessDoc, id string) error {
	e, we := s.Envelopes[id], w.Envelopes[id]
	switch {
	case e == nil:
		return errors.New("no store entry")
	case we == nil || we.Current == nil:
		return errors.New("no witnessed summary")
	case we.OwnerPin == nil || *we.OwnerPin != e.OwnerPin:
		return errors.New("the store disagrees with the witnessed owner pin")
	}
	summary, err := Summarize(id, e)
	if err != nil {
		return err
	}
	if !SameSummary(summary, *we.Current) {
		return errors.New("the store disagrees with the witnessed summary")
	}
	if !CopiesAgree(e, we) {
		return errors.New("the store's copies disagree with the witness")
	}
	return nil
}

// RewriteCopies rewrites every witnessed store entry's copies from the
// witness and recomputes fenced: the witnessed ids with no store entry. A
// startup runs it before it compares the store with the witness, so a
// damaged copy alone never freezes an envelope.
func RewriteCopies(s *StoreDoc, w *WitnessDoc) {
	for id, e := range s.Envelopes {
		if we := w.Envelopes[id]; we != nil {
			e.Quarantined, e.Retired = copiesOf(we)
		}
	}
	s.Fenced = map[string]string{}
	for id, we := range w.Envelopes {
		if s.Envelopes[id] == nil {
			digest := ""
			if we.Current != nil {
				digest = we.Current.Digest
			}
			s.Fenced[id] = digest
		}
	}
}

// ParseTime reads a section 2.5 time.
func ParseTime(s string) (time.Time, error) {
	if !rbjson.ValidTime(s) {
		return time.Time{}, fmt.Errorf("invalid time %q", s)
	}
	return time.Parse(time.RFC3339, s)
}

// Behind tells whether now is behind the clock floor, which is the
// witness's last_time alone: the store's copy decides nothing. An unreadable
// time is behind.
func Behind(w *WitnessDoc, now string) bool {
	t, err := ParseTime(now)
	if err != nil {
		return true
	}
	if w.LastTime == nil {
		return false
	}
	floor, err := ParseTime(*w.LastTime)
	return err != nil || t.Before(floor)
}

// raiseFloor raises the witness clock floor to now, and the store's copy
// with it. The floor never goes down.
func raiseFloor(s *StoreDoc, w *WitnessDoc, now string) error {
	if Behind(w, now) {
		return ErrClockRollback
	}
	t := now
	w.LastTime = &t
	c := now
	s.LastTime = &c
	return nil
}

// SlotResult is the outcome of looking up a store entry by its key.
type SlotResult int

const (
	// SlotFound: the entry is filed under its own envelope id.
	SlotFound SlotResult = iota
	// SlotUnknown: neither the store nor the witness holds the id.
	SlotUnknown
	// SlotFenced: the witness holds the id and the store has no entry.
	SlotFenced
	// SlotMisfiled: the entry's own envelope id is not the key.
	SlotMisfiled
)

// Code is the answer of a gate or reading path: ENVELOPE_UNKNOWN for an
// unknown id and STORE_STALE for a fenced id or a misfiled entry. The
// successor path answers SUCCESSOR_UNVERIFIABLE instead, and registration
// QUARANTINED for a fenced id; those paths choose their own code.
func (r SlotResult) Code() rbrecord.Code {
	switch r {
	case SlotFound:
		return ""
	case SlotUnknown:
		return rbrecord.EnvelopeUnknown
	default:
		return rbrecord.StoreStale
	}
}

// LookupSlot finds the store entry filed under id. Every path that looks up an
// entry by its key refuses an entry whose own envelope id is not that key and
// changes nothing (vector 69).
func LookupSlot(s *StoreDoc, w *WitnessDoc, id string) (*Entry, SlotResult) {
	e := s.Envelopes[id]
	switch {
	case e == nil && w.Envelopes[id] != nil:
		return nil, SlotFenced
	case e == nil:
		return nil, SlotUnknown
	case e.EnvelopeID() != id:
		return nil, SlotMisfiled
	}
	return e, SlotFound
}

// Gate runs the witness checks of P4 in order: the witness binds no
// successor (RETIRED); the clock is not behind the witnessed floor
// (CLOCK_ROLLBACK); the witnessed quarantine is clear (QUARANTINED, also
// while a release is pending, since it keeps the quarantine in force); the
// store entry and the policy equal the witness (STORE_STALE). It answers ""
// when every check passes.
func Gate(s *StoreDoc, w *WitnessDoc, id, now string) rbrecord.Code {
	we := w.Envelopes[id]
	switch {
	case we != nil && we.Retired != nil:
		return rbrecord.Retired
	case Behind(w, now):
		return rbrecord.ClockRollback
	case we != nil && (we.Quarantine != nil || we.PendingRelease != nil):
		return rbrecord.Quarantined
	case EnvelopeAgrees(s, w, id) != nil, !PolicyAgrees(s, w):
		return rbrecord.StoreStale
	}
	return ""
}

// verifiedGate also checks the signed chain before replaying or extending
// it. An earlier broker may have committed a forbidden receipt to both
// domains, so agreement alone cannot authorize the receipt's use.
func (b *Broker) verifiedGate(s *StoreDoc, w *WitnessDoc, id, now string) rbrecord.Code {
	if code := Gate(s, w, id, now); code != "" {
		return code
	}
	e := s.Envelopes[id]
	stops, err := b.verifiedStops(id, e, w.Envelopes[id].Current.Entry)
	if err != nil || !slices.Equal(stops, e.Stopped) {
		return rbrecord.StoreStale
	}
	return ""
}

// chainMemo records a successful signature and stop walk. Its stops belong
// to the memo. Callers may compare them but never edit them.
type chainMemo struct {
	keyID string
	entry string
	stops []Stop
}

// verifiedStops requires the digest of this exact store entry. A successful
// Gate already compared it with the witness. Partial reads compute it locally.
func (b *Broker) verifiedStops(id string, e *Entry, digest string) ([]Stop, error) {
	if b.deps.Signer == nil {
		return nil, errors.New("no broker key")
	}
	b.state.Lock()
	memo, ok := b.chains[id]
	b.state.Unlock()
	if ok && memo.keyID == b.deps.Signer.KeyID() && memo.entry == digest {
		return memo.stops, nil
	}
	stops, err := b.chainStops(id, e)
	if err == nil {
		b.rememberChain(id, digest, stops)
	}
	return stops, err
}

func (b *Broker) rememberChain(id, digest string, stops []Stop) {
	b.state.Lock()
	defer b.state.Unlock()
	if b.chains == nil {
		b.chains = make(map[string]chainMemo)
	}
	b.chains[id] = chainMemo{keyID: b.deps.Signer.KeyID(), entry: digest, stops: slices.Clone(stops)}
}

// verifyAndRemember runs every full-verification point, including the owner
// signatures. Point 7 supplies the stops and point 10 binds the entry digest.
func (b *Broker) verifyAndRemember(id string, e *Entry, witnessed *Summary) *VerifyFailure {
	v := verification{signer: b.deps.Signer, id: id, e: e, witnessed: witnessed}
	if failure := v.run(); failure != nil {
		return failure
	}
	b.rememberChain(id, witnessed.Entry, v.unresolved)
	return nil
}

// envelopeIDs lists the union of the store's and the witness's envelope ids.
func envelopeIDs(s *StoreDoc, w *WitnessDoc) []string {
	ids := slices.Collect(maps.Keys(s.Envelopes))
	for id := range w.Envelopes {
		if s.Envelopes[id] == nil {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	return ids
}
