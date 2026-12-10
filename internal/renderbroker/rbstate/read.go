package rbstate

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"

	"ataniq/internal/renderbroker/rbjson"
	"ataniq/internal/renderbroker/rbrecord"
	"ataniq/internal/renderbroker/rbsig"
)

// The gate requests that read, settle or stop (formats.md section 4.5) and
// the two reads of section 9.
//
// Every gate request is authenticated the same way, each failure an unsigned
// error that changes nothing: the wire rules and the closed schema
// (MALFORMED); the slot-key lookup (an id the store has no entry for, a
// fenced id included, is ENVELOPE_UNKNOWN; a misfiled slot STORE_STALE); the
// signature under the envelope's gate key (BAD_SIGNATURE). A stored envelope
// record that no longer reads is STORE_STALE.
//
// The reads never append and never change either domain. Both answer a
// wrong envelope digest with the unsigned ENVELOPE_DIGEST_MISMATCH, and both
// work while the envelope is quarantined, retired or stopped (vector 46b).
// Each serves only what it can authenticate:
//   - the policy equals the witnessed policy (STORE_STALE otherwise, vector
//     69t);
//   - the chain verifies and ends at the witnessed head of the witnessed
//     digest (entryChainVerifies): every receipt is a well-formed receipt that
//     keeps the section 4.7 invariants, carries the instance key's signature
//     over its own bytes, names its own sequence, the envelope id and the
//     stored digest, and links to the receipt before it;
//   - render-output/1 also needs the store entry to equal the witnessed
//     entry, every attempt field and link included (vectors 37k, 37y, 37z).
//
// render-receipts/1 answers STORE_STALE for a chain it cannot serve
// (vectors 37t, 37u, 37v). render-output/1 answers OUTPUT_DAMAGED for one,
// and for any damage it then finds: it resolves the slot through the
// requested attempt's latest receipt, which must be that attempt's own, and
// serves the stored bytes only when they decode strictly and match that
// receipt's digest and size, with the receipt's metadata, never the stored
// metadata (vectors 37j to 37m, 37q to 37v). A slot that receipt does not
// publish, or an attempt the envelope does not hold, is OUTPUT_UNKNOWN.
// Nothing on either path raises on damaged durable evidence.

// parseGate reads a gate request strictly: the wire rules, the closed schema
// of its format, its canonical bytes (signature included) and its record
// digest.
func parseGate[T rbrecord.Record](record []byte) (T, []byte, string, error) {
	var zero T
	rec, err := rbrecord.Decode(record)
	if err != nil {
		return zero, nil, "", err
	}
	r, ok := rec.(T)
	if !ok {
		return zero, nil, "", fmt.Errorf("%w: not a %T record", rbjson.ErrMalformed, zero)
	}
	wire, err := rbjson.Canonicalize(record)
	if err != nil {
		return zero, nil, "", err
	}
	digest, err := rbjson.RecordDigest(wire)
	if err != nil {
		return zero, nil, "", err
	}
	return r, wire, digest, nil
}

// authenticate finds the store entry a gate request names and checks the
// request's signature under the envelope's gate key. It answers the entry
// and its envelope record, or the code of the first failure.
func authenticate(s *StoreDoc, w *WitnessDoc, id string, wire []byte, sig rbsig.EdSignature) (*Entry, *rbrecord.Envelope, rbrecord.Code) {
	e, slot := LookupSlot(s, w, id)
	switch slot {
	case SlotFound:
	case SlotMisfiled:
		return nil, nil, rbrecord.StoreStale
	default:
		return nil, nil, rbrecord.EnvelopeUnknown
	}
	env, _, err := ParseEnvelope(e.Envelope)
	if err != nil {
		return nil, nil, rbrecord.StoreStale
	}
	if !gateSigned(env.GateKey, wire, sig) {
		return nil, nil, rbrecord.BadSignature
	}
	return e, env, ""
}

// entryChainVerifies tells whether the entry filed under id holds a receipt chain
// a read may serve: every receipt verifies (ownReceipt), names its own
// sequence and the envelope id and stored digest, and links to the receipt
// before it, and the chain ends at the witnessed head of the witnessed
// digest.
func (b *Broker) entryChainVerifies(w *WitnessDoc, id string, e *Entry) bool {
	we := w.Envelopes[id]
	if e.Digest == nil || we == nil || we.Current == nil || we.Current.Digest != *e.Digest {
		return false
	}
	var previous *string
	for i, raw := range e.Receipts {
		r, ok := b.ownReceipt(raw)
		if !ok || int64(r.Sequence) != int64(i)+1 || string(r.Envelope.ID) != id ||
			string(r.Envelope.SHA256) != *e.Digest || !equalPtr((*string)(r.PreviousSHA256), previous) {
			return false
		}
		digest, err := rbjson.RecordDigest(raw)
		if err != nil {
			return false
		}
		previous = &digest
	}
	head, err := ReceiptHead(e.Receipts)
	return err == nil && equalPtr(head, we.Current.Head)
}

// ownReceipt reads a stored receipt and verifies it: a well-formed
// render-receipt/1 that keeps the section 4.7 invariants and carries this
// instance's signature over its own bytes. Ed25519 signatures are
// deterministic (RFC 8032), so the stored receipt verifies under the
// instance key exactly when signing its decoded members again, which also
// checks the invariants, gives back its stored bytes.
func (b *Broker) ownReceipt(raw json.RawMessage) (*rbrecord.Receipt, bool) {
	rec, err := rbrecord.Decode(raw)
	if err != nil {
		return nil, false
	}
	r, ok := rec.(*rbrecord.Receipt)
	if !ok {
		return nil, false
	}
	want, err := rbjson.Canonicalize(raw)
	if err != nil {
		return nil, false
	}
	got, err := rbrecord.NewReceipt(b.deps.Signer, r.BrokerVersion, *r)
	if err != nil || !bytes.Equal(got, want) {
		return nil, false
	}
	return r, true
}

// entryWitnessed tells whether the store entry filed under id equals its
// witnessed entry digest, whatever its meter.
func entryWitnessed(w *WitnessDoc, id string, e *Entry) bool {
	we := w.Envelopes[id]
	if we == nil || we.Current == nil {
		return false
	}
	summary, err := Summarize(id, e)
	return err == nil && summary.Entry == we.Current.Entry
}

// boundDigest is the envelope digest the store binds, or "" after damage
// left the entry without one.
func boundDigest(e *Entry) string {
	if e.Digest == nil {
		return ""
	}
	return *e.Digest
}

// Receipts answers render-receipts/1: a page of up to history_page receipts
// from from_sequence, with next_sequence while more remain. It is a read: it
// never appends and changes nothing.
func (b *Broker) Receipts(record []byte) Answer {
	end, down := b.begin()
	if down != nil {
		return *down
	}
	defer end()
	req, wire, _, err := parseGate[*rbrecord.Receipts](record)
	if err != nil {
		return Refuse(rbrecord.Malformed)
	}
	id := string(req.Envelope.ID)
	defer b.Serialize(id)()
	v, err := b.load()
	if err != nil {
		return failed(err)
	}
	s, w := v.Store, v.Witness
	e, _, code := authenticate(s, w, id, wire, req.Signature)
	switch {
	case code != "":
		return Refuse(code)
	case e.Digest == nil:
		return Refuse(rbrecord.StoreStale)
	case string(req.Envelope.SHA256) != *e.Digest:
		return Refuse(rbrecord.EnvelopeDigestMismatch)
	case !PolicyAgrees(s, w) || !b.entryChainVerifies(w, id, e):
		return Refuse(rbrecord.StoreStale)
	}
	page, more := pageAfter(e, int64(req.FromSequence)-1, s.Config.Limits.HistoryPage)
	a := answer("history")
	a.EnvelopeState = ptrTo(envelopeState(e))
	a.Returned = page
	a.NextSequence = more
	a.History = make([]json.RawMessage, 0, len(page))
	for _, sequence := range page {
		a.History = append(a.History, bytes.Clone(e.Receipts[sequence-1]))
	}
	return a
}

// pageAfter is the page of up to size sequences after the first start
// receipts of e, and the sequence that follows it while more remain.
func pageAfter(e *Entry, start, size int64) ([]int64, *int64) {
	n := int64(len(e.Receipts))
	start = min(max(start, 0), n)
	end := min(start+max(size, 0), n)
	page := make([]int64, 0, end-start)
	for sequence := start + 1; sequence <= end; sequence++ {
		page = append(page, sequence)
	}
	var more *int64
	if end < n {
		more = ptrTo(end + 1)
	}
	return page, more
}

// Output answers render-output/1: the bytes of a slot the requested
// attempt's latest receipt publishes. It is idempotent and changes nothing.
func (b *Broker) Output(record []byte) Answer {
	end, down := b.begin()
	if down != nil {
		return *down
	}
	defer end()
	req, wire, _, err := parseGate[*rbrecord.Output](record)
	if err != nil {
		return Refuse(rbrecord.Malformed)
	}
	id := string(req.Envelope.ID)
	defer b.Serialize(id)()
	v, err := b.load()
	if err != nil {
		return failed(err)
	}
	s, w := v.Store, v.Witness
	e, _, code := authenticate(s, w, id, wire, req.Signature)
	switch {
	case code != "":
		return Refuse(code)
	case e.Digest == nil:
		return Refuse(rbrecord.OutputDamaged)
	case string(req.Envelope.SHA256) != *e.Digest:
		return Refuse(rbrecord.EnvelopeDigestMismatch)
	case !PolicyAgrees(s, w):
		return Refuse(rbrecord.StoreStale)
	case !b.entryChainVerifies(w, id, e) || !entryWitnessed(w, id, e):
		return Refuse(rbrecord.OutputDamaged)
	}
	out, code := published(e, string(req.AttemptID), string(req.Slot))
	if code != "" {
		return Refuse(code)
	}
	a := answer("output")
	a.EnvelopeState = ptrTo(envelopeState(e))
	a.Output = out
	return a
}

// published resolves slot of attempt through the attempt's latest receipt on
// an entry whose chain verified and whose store equals the witness. It
// answers the output, with the receipt's metadata and the stored bytes, or
// OUTPUT_UNKNOWN for an attempt the entry does not hold or a slot the receipt
// does not publish, and OUTPUT_DAMAGED for anything that does not match.
func published(e *Entry, attempt, slot string) (json.RawMessage, rbrecord.Code) {
	a, ok, err := e.Attempt(attempt)
	switch {
	case err != nil:
		return nil, rbrecord.OutputDamaged
	case !ok || len(a.Receipts) == 0:
		return nil, rbrecord.OutputUnknown
	}
	sequence := a.Receipts[len(a.Receipts)-1]
	if sequence < 1 || sequence > int64(len(e.Receipts)) {
		return nil, rbrecord.OutputDamaged
	}
	rec, err := rbrecord.Decode(e.Receipts[sequence-1])
	if err != nil {
		return nil, rbrecord.OutputDamaged
	}
	r, ok := rec.(*rbrecord.Receipt)
	if !ok {
		return nil, rbrecord.OutputDamaged
	}
	var signed *rbrecord.PublishedOutput
	for i := range r.Outputs {
		if string(r.Outputs[i].Slot) == slot {
			signed = &r.Outputs[i]
			break
		}
	}
	switch {
	case signed == nil:
		return nil, rbrecord.OutputUnknown
	case r.AttemptID == nil || string(*r.AttemptID) != attempt:
		return nil, rbrecord.OutputDamaged
	}
	stored, ok := a.Outputs[slot]
	if !ok {
		return nil, rbrecord.OutputDamaged
	}
	data, err := base64.StdEncoding.Strict().DecodeString(stored.BodyB64)
	if err != nil || rbjson.ByteDigest(data) != string(signed.SHA256) || int64(len(data)) != int64(signed.Size) {
		return nil, rbrecord.OutputDamaged
	}
	out, err := canonical(map[string]any{"slot": slot, "media_type": signed.MediaType, "sha256": string(signed.SHA256),
		"size": int64(signed.Size), "body_b64": base64.StdEncoding.EncodeToString(data)})
	if err != nil {
		return nil, rbrecord.OutputDamaged
	}
	return out, ""
}
