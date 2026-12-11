package rbstate

import (
	"encoding/json"
	"slices"

	"ataniq/internal/renderbroker/rbrecord"
)

// render-stop/1 (formats.md section 9): how a stop seen only by
// qargi reaches the broker. In order, every refusal an unsigned error that
// changes nothing:
//   - the authentication of a gate request (read.go);
//   - the witness gate of P4 (RETIRED, CLOCK_ROLLBACK, QUARANTINED,
//     STORE_STALE): a stop appends, so a frozen or disagreeing envelope takes
//     none (vector 44d);
//   - A1: a wrong envelope digest appends the stop receipt
//     ENVELOPE_DIGEST_MISMATCH, as a launch does.
//
// Then the notification is bound, each binding a witnessed member of the
// summary:
//   - an exact retransmission, by record digest, returns the receipt its
//     binding names and changes nothing, even after the stop was lifted and
//     the broker restarted (vector 44c);
//   - a new notification with the same detail (code, at_sequence and
//     evidence) as an unresolved stop by qargi returns that stop's receipt,
//     and its own digest is bound to it before it is acknowledged: a stored
//     answer that writes the new binding and nothing else;
//   - anything else appends the stop receipt QARGI_STOP, by qargi, with the
//     notification's detail, in a free general slot, and binds the
//     notification to it. Once the owner lifted the earlier stop, the same
//     detail is genuinely new and stops again (vector 44b).
//
// A stop takes no launch decision, so it goes through at a saturated rate
// bucket; without a general slot it gets the terminal stop
// RECEIPT_CAP_REACHED instead, and after it RECEIPT_LIMIT (section 9).

// Stop answers render-stop/1.
func (b *Broker) Stop(record []byte) (result Answer) {
	end, down := b.begin()
	if down != nil {
		return *down
	}
	defer end(&result)
	req, wire, digest, err := parseGate[*rbrecord.Stop](record)
	if err != nil {
		return Refuse(rbrecord.Malformed)
	}
	id := string(req.Envelope.ID)
	defer b.Serialize(id)()
	now, unlock := b.clocked()
	defer unlock()
	v, err := b.load()
	if err != nil {
		return failed(err)
	}
	s, w := v.Store, v.Witness
	e, env, code := authenticate(s, w, id, wire, req.Signature)
	if code != "" {
		return Refuse(code)
	}
	if code := b.verifiedGate(s, w, id, now); code != "" {
		return Refuse(code)
	}
	before, err := Summarize(id, e)
	if err != nil {
		return Refuse(rbrecord.StoreStale)
	}
	x := &gateWrite{b: b, config: s.Config, id: id, now: now, e: e, before: before, lifetime: b.lifetimeOf(env)}
	if string(req.Envelope.SHA256) != *e.Digest {
		return x.stop(rbrecord.EnvelopeDigestMismatch,
			rbrecord.StopDetail{By: "broker", EvidenceSHA256: ptrTo(rbrecord.Digest(digest))}, "")
	}
	if sequence, ok := e.StopNotices[digest]; ok {
		return storedSequences(e, sequence)
	}
	if sequence, ok := sameQargiStop(e, req); ok {
		e.StopNotices[digest] = sequence
		if err := b.commitEntry(id, now, before, e); err != nil {
			return refusedBy(err)
		}
		return storedSequences(e, sequence)
	}
	detail := rbrecord.StopDetail{By: "qargi", Code: req.Code, AtSequence: req.AtSequence, EvidenceSHA256: req.EvidenceSHA256}
	return x.stop(rbrecord.QargiStop, detail, digest)
}

// sameQargiStop finds, in sequence order, an unresolved stop whose signed
// receipt is a stop by qargi with the notification's code, at_sequence and
// evidence, and answers its sequence.
func sameQargiStop(e *Entry, req *rbrecord.Stop) (int64, bool) {
	sequences := make([]int64, 0, len(e.Stopped))
	for _, s := range e.Stopped {
		sequences = append(sequences, s.Sequence)
	}
	slices.Sort(sequences)
	for _, sequence := range slices.Compact(sequences) {
		if sequence < 1 || sequence > int64(len(e.Receipts)) {
			continue
		}
		rec, err := rbrecord.Decode(e.Receipts[sequence-1])
		if err != nil {
			continue
		}
		r, ok := rec.(*rbrecord.Receipt)
		if !ok || r.Kind != "stop" || r.StopDetail == nil || int64(r.Sequence) != sequence {
			continue
		}
		d := r.StopDetail
		if d.By == "qargi" && d.Code == req.Code && equalPtr(d.AtSequence, req.AtSequence) &&
			equalPtr(d.EvidenceSHA256, req.EvidenceSHA256) {
			return sequence, true
		}
	}
	return 0, false
}

// storedSequences answers stored receipts, with no code, in the entry's
// envelope state.
func storedSequences(e *Entry, sequences ...int64) Answer {
	a := answer("stored")
	a.EnvelopeState = ptrTo(envelopeState(e))
	a.Returned = sequences
	return a
}

// gateWrite is a gate request that appends to the private entry e of
// envelope id, read as before; lifetime is the pack's result lifetime, nil
// when the pack is not loaded (an expired publication slot then counts in
// full).
type gateWrite struct {
	b        *Broker
	config   Config
	id, now  string
	e        *Entry
	before   Summary
	lifetime *int64
}

// lifetimeOf is the result lifetime of the envelope's pack, or nil when no
// pack directory holds it.
func (b *Broker) lifetimeOf(env *rbrecord.Envelope) *int64 {
	if pack, code := b.LoadedPack(string(env.Generator.PackSHA256)); code == "" {
		return &pack.ResultLifetimeSeconds
	}
	return nil
}

// stop appends the stop receipt code with detail, by detail.By, in a free
// general slot, binds the notification digest notice to it when one is
// given, and commits it. Without a general slot it appends the terminal stop
// RECEIPT_CAP_REACHED instead, and after it answers RECEIPT_LIMIT.
func (x *gateWrite) stop(code rbrecord.Code, detail rbrecord.StopDetail, notice string) Answer {
	b, e := x.b, x.e
	reserved, err := reservedSlots(e, x.lifetime, x.now)
	if err != nil {
		return Refuse(rbrecord.StoreStale)
	}
	terminal, refused, err := b.roomFor(x.config, x.now, e, reserved, false)
	switch {
	case err != nil:
		return refusedBy(err)
	case refused != "":
		return Refuse(refused)
	case terminal != nil:
		return x.commit(rbrecord.ReceiptCapReached, terminal)
	}
	if detail.Code == "" {
		detail.Code = code
	}
	r := rbrecord.Receipt{Kind: "stop", Code: &code, StopDetail: &detail, Usage: rbrecord.Usage{Source: "none"}}
	receipt, err := b.appendReceipt(x.config, x.now, e, r, detail.By)
	if err != nil {
		return refusedBy(err)
	}
	if notice != "" {
		e.StopNotices[notice] = int64(len(e.Receipts))
	}
	return x.commit(code, receipt)
}

// commit writes the private entry through the three-step write and answers
// the receipt appended to it.
func (x *gateWrite) commit(code rbrecord.Code, receipt json.RawMessage) Answer {
	if err := x.b.commitEntry(x.id, x.now, x.before, x.e); err != nil {
		return refusedBy(err)
	}
	a := answer("receipt")
	a.Code = &code
	a.EnvelopeState = ptrTo(envelopeState(x.e))
	a.Receipts = append(a.Receipts, receipt)
	return a
}
