package rbstate

import (
	"bytes"
	"encoding/json"

	"ataniq/internal/renderbroker/rbjson"
	"ataniq/internal/renderbroker/rbrecord"
)

// A ledger presented for import (formats.md section 7.4): the receipts a
// holder of the envelope's ledger presents to the broker. The broker checks,
// in order:
//  1. every presented receipt is strict JSON (MALFORMED), before any lookup;
//  2. the store slot: ENVELOPE_UNKNOWN for an id with no store entry,
//     fenced ids and a retired envelope whose entry a restore lost included
//     (vector 66n); STORE_STALE for a misfiled slot;
//  3. the witness gate of every appending path (Gate): RETIRED,
//     CLOCK_ROLLBACK, QUARANTINED (vector 59d) and STORE_STALE.
//
// A presented ledger that is exactly the stored one, receipt for receipt,
// and verifies as a chain of this envelope (chainVerifies) is answered
// restored, changing nothing. Any other ledger, a foreign receipt included
// (vector 30), stops the envelope: the stop receipt LEDGER_BINDING_MISMATCH
// by the broker, whose evidence is the digest of the canonical bytes of the
// presented array. It is a general receipt, so without a free general slot
// the import gets the terminal stop RECEIPT_CAP_REACHED instead, and after
// it RECEIPT_LIMIT.

// Import checks a ledger presented for an envelope (section 7.4).
func (b *Broker) Import(envelopeID string, receipts [][]byte) (result Answer) {
	end, down := b.begin()
	if down != nil {
		return *down
	}
	defer end(&result)
	presented := make([]json.RawMessage, 0, len(receipts))
	for _, r := range receipts {
		c, err := rbjson.Canonicalize(r)
		if err != nil {
			return Refuse(rbrecord.Malformed)
		}
		presented = append(presented, c)
	}
	defer b.Serialize(envelopeID)()
	now, unlock := b.clocked()
	defer unlock()
	v, err := b.load()
	if err != nil {
		return failed(err)
	}
	s, w := v.Store, v.Witness
	e, slot := LookupSlot(s, w, envelopeID)
	switch slot {
	case SlotFound:
	case SlotMisfiled:
		return Refuse(rbrecord.StoreStale)
	default:
		return Refuse(rbrecord.EnvelopeUnknown)
	}
	if code := Gate(s, w, envelopeID, now); code != "" {
		return Refuse(code)
	}
	if sameLedger(presented, e.Receipts) && b.chainVerifies(envelopeID, *e.Digest, presented) {
		a := answer("restored")
		a.EnvelopeState = ptrTo(envelopeState(e))
		return a
	}
	before, err := Summarize(envelopeID, e)
	if err != nil {
		return Refuse(rbrecord.StoreStale)
	}
	reserved, err := reservedSlots(e, b.resultLifetime(e), now)
	if err != nil {
		return Refuse(rbrecord.StoreStale)
	}
	terminal, code, err := b.roomFor(s.Config, now, e, reserved, false)
	switch {
	case err != nil:
		return refusedBy(err)
	case code != "":
		return Refuse(code)
	case terminal != nil:
		return b.importCommit(envelopeID, now, before, e, rbrecord.ReceiptCapReached, terminal)
	}
	evidence := rbrecord.Digest(rbjson.ByteDigest(ledgerBytes(presented)))
	stop, err := b.stopReceipt(s.Config, now, e, rbrecord.LedgerBindingMismatch,
		rbrecord.StopDetail{By: "broker", EvidenceSHA256: &evidence})
	if err != nil {
		return refusedBy(err)
	}
	return b.importCommit(envelopeID, now, before, e, rbrecord.LedgerBindingMismatch, stop)
}

// importCommit writes the entry e with its new stop receipt and answers it.
func (b *Broker) importCommit(id, now string, before Summary, e *Entry, code rbrecord.Code, receipt json.RawMessage) Answer {
	if err := b.commitEntry(id, now, before, e); err != nil {
		return refusedBy(err)
	}
	a := answer("receipt")
	a.Code = &code
	a.EnvelopeState = ptrTo(envelopeState(e))
	a.Receipts = append(a.Receipts, receipt)
	return a
}

// sameLedger tells whether two ledgers hold the same receipts, by their
// canonical bytes, in the same order.
func sameLedger(a, b []json.RawMessage) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if !bytes.Equal(a[i], b[i]) {
			return false
		}
	}
	return true
}

// ledgerBytes is the canonical bytes of an array of canonical receipts.
func ledgerBytes(receipts []json.RawMessage) []byte {
	out := []byte{'['}
	for i, r := range receipts {
		if i > 0 {
			out = append(out, ',')
		}
		out = append(out, r...)
	}
	return append(out, ']')
}
