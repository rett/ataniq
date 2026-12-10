package rbstate

import (
	"fmt"

	"ataniq/internal/renderbroker/rbjson"
	"ataniq/internal/renderbroker/rbrecord"
	"ataniq/internal/renderbroker/rbsig"
)

// Retirement hand-over (formats.md section 7.5): registration step 14. A
// frozen envelope that cannot be released is retired by a successor, an
// ordinary render-envelope/1 whose predecessor names the retired id, its
// digest and its spent counters. After every ordinary registration check
// the broker checks, in order, each failure an unsigned error that leaves
// both domains as they were and retires nothing:
//  1. the predecessor is witnessed (SUCCESSOR_UNVERIFIABLE);
//  2. the witness binds no live successor to it (SUCCESSOR_CONFLICT,
//     vector 66i). A bound successor is not live only when it is stranded
//     (stranded): its last committed witnessed summary has no head and zero
//     counters, the store has no entry for it, and it is neither retired nor
//     pending a release (vectors 66f, 66m);
//  3. the witness holds no pending release for it (RELEASE_PENDING, vector
//     66j);
//  4. it is stored, under its own id (SUCCESSOR_UNVERIFIABLE: a fenced or
//     misfiled slot, vector 66h), and the witness freezes it with a
//     quarantine (SUCCESSOR_NOT_FROZEN; the store's copy decides nothing,
//     vector 68b);
//  5. predecessor.sha256 is the witnessed digest (SUCCESSOR_MISMATCH,
//     vector 66c);
//  6. its stored envelope record is well-formed, names its id, has the
//     witnessed digest and verifies under the pin that accepted it
//     (SUCCESSOR_UNVERIFIABLE, vectors 66e, 66h). Its caps, work item and
//     generator are read from that record alone. The successor itself
//     verified under the current pin at registration step 2 (vector 71b);
//  7. predecessor.spent equals the spent counters (SUCCESSOR_MISMATCH,
//     vectors 66c, 66d, 66l, 59ah). They are the meter recomputed from the
//     signed records when the store passes full verification, equals the
//     witness (entry and copies included) and so is consistent with its own
//     records (verifiedSpend); otherwise the counters of the last committed
//     witnessed summary (lastCommitted). The refusal discloses, in the
//     answer's lookup member, the spend the broker will accept and the last
//     committed witnessed head, counters and stops (Disclosure);
//  8. the successor has the predecessor's work item and generator
//     (SUCCESSOR_MISMATCH);
//  9. it carries over at most the remaining budget
//     (SUCCESSOR_EXCEEDS_REMAINING, vector 66b): aggregate_units at most the
//     predecessor's less settled and reserved_open, max_calls at most its
//     max_calls less calls, per_call_units at most its per_call_units.
//
// On success the witness is written first and the store after it
// (commitSuccessor), so nothing is ever half-registered: the successor's
// committed entry, the predecessor bound as retired by it, and a stranded
// successor it replaces bound as retired by it too, so that one answers
// RETIRED for good (vector 66f). The store files the successor and follows
// the witness in the predecessor's retirement copy. Every later operation
// on the retired id that could admit, append, release or reopen answers
// RETIRED, ahead of QUARANTINED; reads still work (vectors 66, 66g, 66k,
// 66n). Those gates read the witnessed binding where each operation decides.

// Disclosure is the lookup member of a SUCCESSOR_MISMATCH refusal at check
// 7: the predecessor, the spend the broker accepts and the last committed
// witnessed head, counters and stops.
type Disclosure struct {
	Predecessor rbrecord.EnvelopeRef `json:"predecessor"`
	Spent       rbrecord.Counters    `json:"spent"`
	Witnessed   WitnessedSpend       `json:"witnessed"`
}

// WitnessedSpend is a witnessed summary's head, counters and unresolved
// stops, sorted by (sequence, code).
type WitnessedSpend struct {
	Head     *Head             `json:"head"`
	Counters rbrecord.Counters `json:"counters"`
	Stops    []StopRef         `json:"stops"`
}

// StopRef names an unresolved stop.
type StopRef struct {
	Sequence int64  `json:"sequence"`
	Code     string `json:"code"`
}

// handover is a successor's checked hand-over: the predecessor and the
// stranded successor whose binding the new one takes over, if any.
type handover struct {
	predecessor string
	stranded    *string
}

// registerSuccessor runs registration step 14 for the new envelope env, its
// canonical record wire with digest, after steps 1 to 13 passed. The caller
// holds the new id's lock and the write lock (clocked). It takes the
// predecessor's lock once the predecessor is witnessed: a witnessed id never
// reaches this step as a new id, so no registration holds that lock while it
// waits for another. It lets the write lock go while it waits for that lock
// (outside), which keeps the lock order, and then reads the clock again
// under the write lock and runs steps 3 and 6 to 13 again at that reading on
// the domains as they are then: the wait may be long, and another
// envelope's write may have raised the floor meanwhile.
func (b *Broker) registerSuccessor(env *rbrecord.Envelope, wire []byte, digest string) Answer {
	id, pid := string(env.ID), string(env.Predecessor.ID)
	v, err := b.load()
	if err != nil {
		return failed(err)
	}
	if we := v.Witness.Envelopes[pid]; we == nil || we.Current == nil {
		return Refuse(rbrecord.SuccessorUnverifiable)
	}
	var unlockPredecessor func()
	b.outside(func() { unlockPredecessor = b.Serialize(pid) })
	defer unlockPredecessor()
	now := b.now()
	if v, err = b.load(); err != nil {
		return failed(err)
	}
	s, w := v.Store, v.Witness
	if Behind(w, now) {
		return Refuse(rbrecord.ClockRollback)
	}
	if code := b.admissible(s, env, now); code != "" {
		return Refuse(code)
	}
	h, refused := b.checkSuccessor(s, w, env)
	if refused != nil {
		return *refused
	}
	entry := newEntry(wire, digest, s.Config, now)
	ack, err := b.registration(env, digest, entry, nil, now)
	if err != nil {
		return failed(err)
	}
	if err := b.commitSuccessor(id, h, entry, now); err != nil {
		return refusedBy(err)
	}
	a := answer("ack")
	a.Ack = ack
	a.EnvelopeState = ptrTo(stateOpen)
	return a
}

// checkSuccessor runs checks 1 to 9 on the successor env against the
// domains s and w. It answers the hand-over, or the refusal.
func (b *Broker) checkSuccessor(s *StoreDoc, w *WitnessDoc, env *rbrecord.Envelope) (*handover, *Answer) {
	refuse := func(code rbrecord.Code) (*handover, *Answer) {
		a := Refuse(code)
		return nil, &a
	}
	p := env.Predecessor
	pid := string(p.ID)
	// 1.
	we := w.Envelopes[pid]
	if we == nil || we.Current == nil {
		return refuse(rbrecord.SuccessorUnverifiable)
	}
	// 2.
	if we.Retired != nil && !stranded(s, w, *we.Retired) {
		return refuse(rbrecord.SuccessorConflict)
	}
	// 3.
	if we.PendingRelease != nil {
		return refuse(rbrecord.ReleasePending)
	}
	// 4.
	e, slot := LookupSlot(s, w, pid)
	if slot != SlotFound {
		return refuse(rbrecord.SuccessorUnverifiable)
	}
	if we.Quarantine == nil {
		return refuse(rbrecord.SuccessorNotFrozen)
	}
	// 5.
	witnessed := we.Current.Digest
	if string(p.SHA256) != witnessed {
		return refuse(rbrecord.SuccessorMismatch)
	}
	// 6.
	pe, ok := authenticPredecessor(pid, e, witnessed)
	if !ok {
		return refuse(rbrecord.SuccessorUnverifiable)
	}
	// 7.
	last := lastCommitted(we)
	spent, verified := b.verifiedSpend(s, w, pid, e)
	if !verified {
		if last == nil {
			return refuse(rbrecord.SuccessorUnverifiable)
		}
		spent = last.Counters
	}
	if p.Spent != spent {
		if last == nil {
			// The store verified against a prepared entry it also
			// committed, and no committed summary precedes it: that entry
			// is what the store holds.
			last = we.Current
		}
		lookup, err := canonical(disclose(pid, witnessed, spent, last))
		if err != nil {
			a := failed(fmt.Errorf("rbstate: successor disclosure: %w", err))
			return nil, &a
		}
		a := Refuse(rbrecord.SuccessorMismatch)
		a.Lookup = lookup
		return nil, &a
	}
	// 8.
	if env.WorkItem != pe.WorkItem || env.Generator != pe.Generator {
		return refuse(rbrecord.SuccessorMismatch)
	}
	// 9.
	if !withinRemaining(env.Caps, pe.Caps, spent) {
		return refuse(rbrecord.SuccessorExceedsRemaining)
	}
	h := &handover{predecessor: pid}
	if we.Retired != nil {
		h.stranded = ptrTo(*we.Retired)
	}
	return h, nil
}

// stranded tells whether the bound successor sid is not live: the store has
// no entry for it, its last committed witnessed summary has no head and zero
// counters (a prepared, never committed entry is not use), and the witness
// neither retires it nor holds a pending release for it. A successor with
// no witness entry, or with no committed summary, is not stranded.
func stranded(s *StoreDoc, w *WitnessDoc, sid string) bool {
	sw := w.Envelopes[sid]
	if sw == nil || s.Envelopes[sid] != nil || sw.Retired != nil || sw.PendingRelease != nil {
		return false
	}
	last := lastCommitted(sw)
	return last != nil && last.Head == nil && last.Counters == rbrecord.Counters{}
}

// lastCommitted is the witness entry's last committed summary: the current
// one when committed, otherwise the previous one when that is committed, or
// nil. A prepared, never committed summary is never counted.
func lastCommitted(we *WitnessEntry) *Summary {
	switch {
	case we == nil || we.Current == nil:
		return nil
	case we.Current.Committed:
		return we.Current
	case we.Previous != nil && we.Previous.Committed:
		return we.Previous
	}
	return nil
}

// authenticPredecessor reads the predecessor's stored envelope record and
// answers it when it is well-formed, names pid, has the witnessed digest and
// its owner SSHSIG verifies under the pin that accepted it (check 6).
func authenticPredecessor(pid string, e *Entry, witnessed string) (*rbrecord.Envelope, bool) {
	env, wire, err := ParseEnvelope(e.Envelope)
	if err != nil || string(env.ID) != pid {
		return nil, false
	}
	digest, err := rbjson.RecordDigest(wire)
	if err != nil || digest != witnessed {
		return nil, false
	}
	message, err := rbjson.RecordBytes(wire)
	if err != nil || rbsig.VerifySSHSIG(e.OwnerPin, envelopeNamespace, message, env.Signature) != nil {
		return nil, false
	}
	return env, true
}

// verifiedSpend answers the meter recomputed from the signed records of the
// predecessor's store entry e, filed under id, when the entry passes full
// verification against the witness's current summary and equals that
// summary and the witness's copies (EnvelopeAgrees). ok is false otherwise.
//
// Those two also make the entry consistent with its own records, the third
// condition of check 7, with nothing left to recompute: full verification
// holds the recomputed meter to the witnessed counters (point 10), the
// rebuilt stops to the witnessed stops (point 7) and each reservation to its
// latest receipt (point 5), and EnvelopeAgrees holds the stored counters and
// stops to the same witnessed summary. The recomputed meter is therefore the
// witnessed counters.
func (b *Broker) verifiedSpend(s *StoreDoc, w *WitnessDoc, id string, e *Entry) (spent rbrecord.Counters, ok bool) {
	current := w.Envelopes[id].Current
	if FullVerify(b.deps.Signer, id, e, current) != nil || EnvelopeAgrees(s, w, id) != nil {
		return rbrecord.Counters{}, false
	}
	return current.Counters, true
}

// disclose is the check 7 disclosure of the predecessor pid bound to the
// witnessed digest: the spend the broker accepts and the head, counters and
// stops of the summary last, the last committed one.
func disclose(pid, witnessed string, spent rbrecord.Counters, last *Summary) Disclosure {
	stops := []StopRef{}
	for _, p := range sortedPairs(last.Stops) {
		stops = append(stops, StopRef{Sequence: p.Sequence, Code: p.Value})
	}
	var head *Head
	if last.Head != nil {
		head = ptrTo(*last.Head)
	}
	return Disclosure{
		Predecessor: rbrecord.EnvelopeRef{ID: rbrecord.Identifier(pid), SHA256: rbrecord.Digest(witnessed)},
		Spent:       spent,
		Witnessed:   WitnessedSpend{Head: head, Counters: last.Counters, Stops: stops},
	}
}

// withinRemaining tells whether the successor's caps carry over at most the
// predecessor's remaining budget after spent (check 9). An unresolved
// reservation counts as fully spent.
func withinRemaining(successor, predecessor rbrecord.Caps, spent rbrecord.Counters) bool {
	units := int64(predecessor.AggregateUnits) - int64(spent.Settled) - int64(spent.ReservedOpen)
	calls := int64(predecessor.MaxCalls) - int64(spent.Calls)
	return int64(successor.AggregateUnits) <= units && int64(successor.MaxCalls) <= calls &&
		successor.PerCallUnits <= predecessor.PerCallUnits
}

// commitSuccessor files the successor entry under id and retires the
// predecessor of the hand-over h at now: the witness first, the store after
// it. The witness gets the successor's committed entry and binds it to the
// predecessor, and to the stranded successor it replaces, as retired; the
// store files the entry and the predecessor's retirement copy. The write is
// refused, with nothing written, when now is behind the clock floor, either
// domain already holds the id, or the predecessor's binding is no longer
// the one the checks read. A crash between the two writes (AfterPrepare)
// leaves the successor witnessed and unused with no store entry: stranded,
// so the owner's exit stays open. A save that fails, or whose answer is
// lost, takes the broker down (halt), as that crash does. A broker that is
// down writes nothing (fence).
func (b *Broker) commitSuccessor(id string, h *handover, entry *Entry, now string) error {
	if err := b.fence(); err != nil {
		return err
	}
	if err := b.ordered(); err != nil {
		return err
	}
	v, err := b.load()
	if err != nil {
		return err
	}
	s, w := v.Store, v.Witness
	if Behind(w, now) {
		return ErrClockRollback
	}
	pwe := w.Envelopes[h.predecessor]
	switch {
	case s.Envelopes[id] != nil || w.Envelopes[id] != nil:
		return refusal(rbrecord.StoreStale)
	case pwe == nil || !equalPtr(pwe.Retired, h.stranded):
		return refusal(rbrecord.StoreStale)
	}
	summary, err := Summarize(id, entry)
	if err != nil {
		return fmt.Errorf("envelope %s: %w", id, err)
	}
	summary.Committed = true
	if err := raiseFloor(s, w, now); err != nil {
		return err
	}
	if h.stranded != nil {
		if swe := w.Envelopes[*h.stranded]; swe != nil {
			swe.Retired = ptrTo(id)
		}
	}
	pwe.Retired = ptrTo(id)
	w.Envelopes[id] = &WitnessEntry{Current: &summary}
	s.Envelopes[id] = entry
	if pe := s.Envelopes[h.predecessor]; pe != nil {
		pe.Retired = &RetiredCopy{By: id}
	}
	witness, err := w.Encode()
	if err != nil {
		return err
	}
	store, err := s.Encode()
	if err != nil {
		return err
	}
	if err := b.fence(); err != nil {
		return err
	}
	if err := b.deps.Witness.SaveWitness(witness); err != nil {
		return b.halt(err)
	}
	b.witnessed(w.LastTime)
	b.checkpoint(AfterPrepare)
	if err := b.deps.Store.SaveStore(store); err != nil {
		return b.halt(err)
	}
	return nil
}
