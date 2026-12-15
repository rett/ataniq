package rbstate

import (
	"encoding/json"
	"fmt"
	"slices"

	"ataniq/internal/renderbroker/rbjson"
	"ataniq/internal/renderbroker/rbrecord"
	"ataniq/internal/renderbroker/rbsig"
)

// The owner reconciliation of formats.md section 9 (render-reconcile/1,
// section 4.6). The broker checks the record in this order, every failure an
// unsigned error that changes nothing:
//  1. the schema (MALFORMED);
//  2. the owner record checks every owner request passes (ownerRequest): the
//     store slot (ENVELOPE_UNKNOWN; a misfiled slot STORE_STALE), the owner
//     SSHSIG in namespace render-reconcile under the pin that accepted the
//     envelope, whatever the current pin (OWNER_*), the witness binds no
//     successor (RETIRED), the envelope binding (ENVELOPE_DIGEST_MISMATCH)
//     and the clock floor (CLOCK_ROLLBACK);
//  3. the witness gate of every appending path (Gate): the quarantine
//     (QUARANTINED), the store and the policy equal to the witness
//     (STORE_STALE);
//  4. an identical record already applied returns its stored receipt,
//     appending nothing (vector 39f);
//  5. the decision's shape: with an attempt it needs charged_units; without
//     one it needs reopen_stop, with charged_units null and repeat_intent
//     false (MALFORMED);
//  6. head is the envelope's current head (RECONCILE_STALE): any later
//     receipt, a newer stop included, makes an older decision stale (vector
//     39c);
//  7. reopen_stop names one of the unresolved stops by code and sequence
//     (RECONCILE_STALE);
//  8. the attempt is uncertain or unreadable (RECONCILE_NOT_OPEN), its
//     prior_receipt is its latest receipt (RECONCILE_STALE), and
//     charged_units can be added to the settled count without passing
//     2^53-1 (RECONCILE_OUT_OF_RANGE, vector 43b).
//
// The decision is then applied once, in one write through the three-step
// write. The record is stored under its record digest and indexed to its
// receipt. A named stop is lifted, and only that one: the envelope opens
// once none remains (vector 39f). With an attempt, its reservation is
// released and charged_units settled with any overrun recorded; the attempt
// is reconciled, its revision raised, its intent closed unless repeat_intent
// allows it again (vector 39b), and its receipt appended in the attempt's
// own reserved reconciliation slot, after which its remaining slots are
// freed. A reopening without an attempt is an owner record that needs a
// general slot: without one it takes the terminal stop first and then the
// owner slot, so it never bypasses the terminal stop (vector 63b); after the
// owner slot is spent it answers RECEIPT_LIMIT.

// reconcileNamespace is the fixed SSHSIG namespace of render-reconcile/1.
const reconcileNamespace = "render-reconcile"

// maxSafe is the largest integer a signed record may carry (section 2.1).
const maxSafe = 1<<53 - 1

// Reconcile applies render-reconcile/1 (section 9).
func (b *Broker) Reconcile(record []byte) (result Answer) {
	end, down := b.begin()
	if down != nil {
		return *down
	}
	defer end(&result)
	r, wire, err := ParseReconcile(record)
	if err != nil {
		return Refuse(rbrecord.Malformed)
	}
	digest, err := rbjson.RecordDigest(wire)
	if err != nil {
		return Refuse(rbrecord.Malformed)
	}
	id := string(r.Envelope.ID)
	defer b.Serialize(id)()
	now, unlock := b.clocked()
	defer unlock()
	v, err := b.load()
	if err != nil {
		return failed(err)
	}
	s, w := v.Store, v.Witness
	e, code := b.ownerRequest(s, w, id, string(r.Envelope.SHA256), wire, r.Signature, reconcileNamespace, now)
	if code != "" {
		return Refuse(code)
	}
	if !b.checkOwnerRequest() {
		if EnvelopeAgrees(s, w, id) != nil || !PolicyAgrees(s, w) {
			return Refuse(rbrecord.StoreStale)
		}
	} else if code := b.verifiedGate(s, w, id, now); code != "" {
		return Refuse(code)
	}
	before, err := Summarize(id, e)
	if err != nil {
		return Refuse(rbrecord.StoreStale)
	}
	x := &reconciliation{b: b, config: s.Config, id: id, now: now, record: r, wire: wire, digest: digest, e: e,
		before: before}
	return x.decide()
}

// ParseReconcile reads a render-reconcile/1 record strictly (section 2.1 and
// the closed schema of section 4.6) and returns it with its canonical bytes,
// signature included.
func ParseReconcile(record []byte) (*rbrecord.Reconcile, []byte, error) {
	rec, err := rbrecord.Decode(record)
	if err != nil {
		return nil, nil, err
	}
	r, ok := rec.(*rbrecord.Reconcile)
	if !ok {
		return nil, nil, fmt.Errorf("%w: not a render-reconcile/1 record", rbjson.ErrMalformed)
	}
	wire, err := rbjson.Canonicalize(record)
	if err != nil {
		return nil, nil, err
	}
	return r, wire, nil
}

// ownerRequest runs the checks every owner request on an envelope passes
// first, in order: the store slot (ENVELOPE_UNKNOWN for an id with no store
// entry, fenced ids included; STORE_STALE for a misfiled slot); the owner
// SSHSIG over the record's canonical bytes wire, in namespace, under the pin
// that accepted the envelope (its stored owner_pin, never the current pin;
// OWNER_*); the witness binds no successor (RETIRED); the record's envelope
// digest is the bound one (ENVELOPE_DIGEST_MISMATCH); the clock is not
// behind the witnessed floor (CLOCK_ROLLBACK). It answers the entry, or the
// first failing code.
func (b *Broker) ownerRequest(s *StoreDoc, w *WitnessDoc, id, envelopeDigest string, wire []byte, sig rbsig.SSHSignature,
	namespace, now string) (*Entry, rbrecord.Code) {
	e, slot := LookupSlot(s, w, id)
	switch slot {
	case SlotFound:
	case SlotMisfiled:
		return nil, rbrecord.StoreStale
	default:
		return nil, rbrecord.EnvelopeUnknown
	}
	if (namespace == "render-reconcile" || namespace == "render-release") && !b.checkOwnerRequest() {
		if Behind(w, now) {
			return nil, rbrecord.ClockRollback
		}
		return e, ""
	}
	message, err := rbjson.RecordBytes(wire)
	if err != nil {
		return nil, rbrecord.Malformed
	}
	if err := rbsig.VerifySSHSIG(e.OwnerPin, namespace, message, sig); err != nil {
		return nil, ownerCode(err)
	}
	if we := w.Envelopes[id]; we != nil && we.Retired != nil {
		return nil, rbrecord.Retired
	}
	if e.Digest == nil || *e.Digest != envelopeDigest {
		return nil, rbrecord.EnvelopeDigestMismatch
	}
	if Behind(w, now) {
		return nil, rbrecord.ClockRollback
	}
	return e, ""
}

// reconciliation is one reconcile decision on the private entry e, whose
// summary as read is before.
type reconciliation struct {
	b      *Broker
	config Config
	id     string
	now    string
	record *rbrecord.Reconcile
	wire   []byte // the record's canonical bytes, signature included
	digest string // its record digest
	e      *Entry
	before Summary
}

// decide runs steps 4 to 8 and applies the decision.
func (x *reconciliation) decide() Answer {
	r, e := x.record, x.e
	// Step 4: an identical record already applied.
	if indexed, ok := e.Reconciles[x.digest]; ok {
		sequence := indexed.Value
		if !indexed.OK() || sequence < 1 || sequence > int64(len(e.Receipts)) {
			return Refuse(rbrecord.StoreStale) // unreachable: the witness agrees
		}
		a := answer("stored")
		a.EnvelopeState = ptrTo(envelopeState(e))
		a.Returned = []int64{sequence}
		return a
	}
	// Step 5.
	d := r.Decision
	if r.Attempt == nil && (d.ChargedUnits != nil || d.RepeatIntent || d.ReopenStop == nil) ||
		r.Attempt != nil && d.ChargedUnits == nil {
		return Refuse(rbrecord.Malformed)
	}
	// Step 6.
	head, err := ReceiptHead(e.Receipts)
	if err != nil {
		return Refuse(rbrecord.StoreStale)
	}
	if x.b.checkOwnerRequest() && (head == nil || head.Sequence != int64(r.Head.Sequence) || head.SHA256 != string(r.Head.SHA256)) {
		return Refuse(rbrecord.ReconcileStale)
	}
	// Step 7.
	if ref := d.ReopenStop; ref != nil {
		named := slices.IndexFunc(e.Stopped, func(s Stop) bool {
			return s.Code == string(ref.Code) && s.Sequence == int64(ref.Sequence)
		})
		if named < 0 && x.b.checkOwnerRequest() {
			return Refuse(rbrecord.ReconcileStale)
		}
	}
	if r.Attempt == nil {
		return x.reopen()
	}
	// Step 8.
	a, ok, err := e.Attempt(string(r.Attempt.AttemptID))
	switch {
	case err != nil:
		return Refuse(rbrecord.StoreStale)
	case !ok || (a.Phase != PhaseUncertain && a.Phase != PhaseUnreadable):
		return Refuse(rbrecord.ReconcileNotOpen)
	}
	latest, code := latestReceipt(e, a)
	if code != "" {
		return Refuse(code)
	}
	prior := r.Attempt.PriorReceipt
	if latest.Sequence != int64(prior.Sequence) || latest.SHA256 != string(prior.SHA256) {
		return Refuse(rbrecord.ReconcileStale)
	}
	charged := int64(*d.ChargedUnits)
	if settled := int64(e.Counters.Settled); settled < 0 || charged > maxSafe-settled {
		return Refuse(rbrecord.ReconcileOutOfRange)
	}
	return x.settle(a, charged)
}

// latestReceipt is the head of an attempt's own receipts: the sequence and
// record digest of its latest receipt. An attempt with no receipt, or one
// whose latest receipt the ledger does not hold, has none (STORE_STALE).
func latestReceipt(e *Entry, a *Attempt) (Head, rbrecord.Code) {
	if len(a.Receipts) == 0 {
		return Head{}, rbrecord.ReconcileStale // unreachable: an uncertain attempt has a receipt
	}
	sequence := a.Receipts[len(a.Receipts)-1]
	if sequence < 1 || sequence > int64(len(e.Receipts)) {
		return Head{}, rbrecord.StoreStale
	}
	digest, err := rbjson.RecordDigest(e.Receipts[sequence-1])
	if err != nil {
		return Head{}, rbrecord.StoreStale
	}
	return Head{Sequence: sequence, SHA256: digest}, ""
}

// reopen applies a decision without an attempt: an owner record that needs a
// general slot, or the owner slot after the terminal stop.
func (x *reconciliation) reopen() Answer {
	e := x.e
	reserved, err := reservedSlots(e, x.b.resultLifetime(e), x.now)
	if err != nil {
		return Refuse(rbrecord.StoreStale)
	}
	terminal, code, err := x.b.roomFor(x.config, x.now, e, reserved, true)
	switch {
	case err != nil:
		return refusedBy(err)
	case code != "":
		return Refuse(code)
	}
	e.OwnerRecords[x.digest] = x.wire
	reopened := rbrecord.OwnerReopened
	receipt, err := x.b.appendReceipt(x.config, x.now, e, rbrecord.Receipt{Kind: "reconcile", Code: &reopened,
		OwnerRecordSHA256: ptrTo(rbrecord.Digest(x.digest)), Usage: rbrecord.Usage{Source: "none"}})
	if err != nil {
		return refusedBy(err)
	}
	if terminal != nil {
		return x.commit(reopened, terminal, receipt)
	}
	return x.commit(reopened, receipt)
}

// settle applies a decision on the uncertain or unreadable attempt a: its
// reservation is released and charged settled, with any overrun recorded,
// in the attempt's own reserved reconciliation slot.
func (x *reconciliation) settle(a *Attempt, charged int64) Answer {
	e := x.e
	env, _, err := ParseEnvelope(e.Envelope)
	if err != nil {
		return Refuse(rbrecord.StoreStale)
	}
	published, code := publishedOutputs(e, a)
	if code != "" {
		return Refuse(code)
	}
	if a.SlotsLeft < 1 || a.Reserved < 0 || int64(e.Counters.ReservedOpen) < a.Reserved {
		// Unreachable on an entry the witness agrees with: an uncertain
		// attempt holds its reconciliation slot and its reservation.
		return Refuse(rbrecord.StoreStale)
	}
	e.OwnerRecords[x.digest] = x.wire
	overrun := max(0, charged-a.Reserved)
	e.Counters.ReservedOpen -= rbrecord.Count(a.Reserved)
	e.Counters.Settled += rbrecord.Count(charged)
	a.Reserved, a.Phase, a.RepeatIntent = 0, PhaseReconciled, x.record.Decision.RepeatIntent

	reconciled := rbrecord.OwnerReconciled
	r := attemptReceipt(env, a, "")
	r.Kind, r.Status, r.Code = "reconcile", ptrTo("settled"), &reconciled
	r.OwnerRecordSHA256 = ptrTo(rbrecord.Digest(x.digest))
	r.Units.Reserved, r.Units.Settled, r.Units.Overrun = 0, rbrecord.Count(charged), rbrecord.Count(overrun)
	r.Cost, r.Outputs = nil, published
	r.Delivery = ptrTo(Delivery(len(published), len(a.Slots)))
	receipt, err := x.b.appendReceipt(x.config, x.now, e, r)
	if err != nil {
		return refusedBy(err)
	}
	a.Receipts = append(a.Receipts, int64(len(e.Receipts)))
	a.Rev++
	a.SlotsLeft = 0
	e.Attempts[a.AttemptID] = Valid(*a)
	return x.commit(reconciled, receipt)
}

// publishedOutputs are the outputs the attempt's latest receipt publishes,
// with that receipt's signed metadata, in slot order: a reconciliation
// receipt publishes them again, and its delivery reflects them.
func publishedOutputs(e *Entry, a *Attempt) ([]rbrecord.PublishedOutput, rbrecord.Code) {
	latest, code := latestReceipt(e, a)
	if code != "" {
		return nil, code
	}
	rec, err := rbrecord.Decode(e.Receipts[latest.Sequence-1])
	if err != nil {
		return nil, rbrecord.StoreStale
	}
	receipt, ok := rec.(*rbrecord.Receipt)
	if !ok {
		return nil, rbrecord.StoreStale
	}
	published := make([]rbrecord.PublishedOutput, 0, len(receipt.Outputs))
	for _, slot := range a.Slots {
		for _, out := range receipt.Outputs {
			if string(out.Slot) == slot {
				published = append(published, out)
				break
			}
		}
	}
	return published, ""
}

// commit indexes the record to its receipt, the last one appended, writes
// the private entry through the three-step write and answers the receipts
// appended to it, under the decision's code.
func (x *reconciliation) commit(code rbrecord.Code, receipts ...json.RawMessage) Answer {
	x.e.Reconciles[x.digest] = Valid(int64(len(x.e.Receipts)))
	if err := x.b.commitEntry(x.id, x.now, x.before, x.e); err != nil {
		return refusedBy(err)
	}
	a := answer("receipt")
	a.Code = &code
	a.EnvelopeState = ptrTo(envelopeState(x.e))
	a.Receipts = append(a.Receipts, receipts...)
	return a
}

// resultLifetime is the result lifetime of the envelope's pack, which an
// expired publication reservation is judged by (slots.go), or nil when the
// envelope's record does not read or its pack is not loaded.
func (b *Broker) resultLifetime(e *Entry) *int64 {
	env, _, err := ParseEnvelope(e.Envelope)
	if err != nil {
		return nil
	}
	pack, code := b.LoadedPack(string(env.Generator.PackSHA256))
	if code != "" {
		return nil
	}
	return &pack.ResultLifetimeSeconds
}
