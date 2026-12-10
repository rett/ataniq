package rbstate

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io/fs"
	"maps"
	"slices"

	"ataniq/internal/renderbroker/rbjson"
	"ataniq/internal/renderbroker/rbrecord"
)

// The owner job lookup of formats.md section 9 (render-job-lookup/1, owner
// decision Q17): an owner-only interface keyed by envelope digest, attempt
// and job_ref. The broker checks, in order, every failure an unsigned error
// that changes nothing:
//  1. the schema (MALFORMED);
//  2. the owner record checks of every owner request (ownerRequest): the
//     store slot, the owner SSHSIG in namespace render-lookup under the pin
//     that accepted the envelope, the retirement (RETIRED), the binding
//     (ENVELOPE_DIGEST_MISMATCH) and the clock floor (CLOCK_ROLLBACK);
//  3. the store is readable (readable): the policy equals the witness, the
//     receipt chain verifies and ends at the witnessed head of the witnessed
//     digest, and the entry equals the witnessed entry, so the job id read
//     is the witnessed one (STORE_STALE, vectors 61c, 69t). A lookup is a
//     read: it works on a quarantined envelope;
//  4. the attempt exists (ATTEMPT_UNKNOWN);
//  5. the stored plain job id hashes to job_ref, or both are null
//     (JOB_REF_MISMATCH);
//  6. the envelope's pack is loaded, for its vendor (PACK_NOT_INSTALLED).
//
// It then appends an audit entry (its sequence, the time, the envelope
// digest, the attempt, the job_ref, the signer's key id and the record
// digest) to the store's audit log and takes its sequence from the
// witnessed audit head, raising both together with the clock floor, so a
// restored store never repeats a sequence (vector 69u). It answers the job
// id (or recorded false), the vendor, the key label and the owner-declared
// terms snapshotted at admission, and the audit sequence. It never answers a
// polling URL, a result URL or a credential (vector 61).

// lookupNamespace is the fixed SSHSIG namespace of render-job-lookup/1.
const lookupNamespace = "render-lookup"

// AuditEntry is one entry of the store's job-lookup audit log. It never
// decides an outcome.
type AuditEntry struct {
	Sequence       int64   `json:"seq"`
	Time           string  `json:"time"`
	Kind           string  `json:"kind"`
	EnvelopeSHA256 string  `json:"envelope_sha256"`
	AttemptID      string  `json:"attempt_id"`
	JobRef         *string `json:"job_ref"`
	By             string  `json:"by"`
	RequestSHA256  string  `json:"request_sha256"`
}

// JobAnswer is the lookup member of a job lookup's answer.
type JobAnswer struct {
	EnvelopeSHA256 string                `json:"envelope_sha256"`
	AttemptID      string                `json:"attempt_id"`
	JobRef         *string               `json:"job_ref"`
	JobID          *string               `json:"job_id"`
	Recorded       bool                  `json:"recorded"`
	Vendor         string                `json:"vendor"`
	KeyLabel       string                `json:"key_label"`
	Terms          rbrecord.ReceiptTerms `json:"terms"`
	AuditSequence  int64                 `json:"audit_sequence"`
}

// JobLookup answers render-job-lookup/1 (section 9).
func (b *Broker) JobLookup(record []byte) Answer {
	end, down := b.begin()
	if down != nil {
		return *down
	}
	defer end()
	r, wire, err := ParseJobLookup(record)
	if err != nil {
		return Refuse(rbrecord.Malformed)
	}
	digest, err := rbjson.RecordDigest(wire)
	if err != nil {
		return Refuse(rbrecord.Malformed)
	}
	id := string(r.Envelope.ID)
	defer b.Serialize(id)()
	now := b.now()
	v, err := b.load()
	if err != nil {
		return failed(err)
	}
	s, w := v.Store, v.Witness
	e, code := ownerRequest(s, w, id, string(r.Envelope.SHA256), wire, r.Signature, lookupNamespace, now)
	if code != "" {
		return Refuse(code)
	}
	if !b.readable(s, w, id, e) {
		return Refuse(rbrecord.StoreStale)
	}
	a, ok, err := e.Attempt(string(r.AttemptID))
	switch {
	case err != nil:
		return Refuse(rbrecord.StoreStale)
	case !ok:
		return Refuse(rbrecord.AttemptUnknown)
	}
	var stored *string
	if a.JobID != nil {
		stored = ptrTo(rbjson.ByteDigest([]byte(*a.JobID)))
	}
	if !equalPtr(stored, (*string)(r.JobRef)) {
		return Refuse(rbrecord.JobRefMismatch)
	}
	env, _, err := ParseEnvelope(e.Envelope)
	if err != nil {
		return Refuse(rbrecord.StoreStale) // unreachable: the chain and entry are witnessed
	}
	vendor, ok := b.packVendor(string(env.Generator.PackSHA256))
	if !ok {
		return Refuse(rbrecord.PackNotInstalled)
	}
	found := JobAnswer{EnvelopeSHA256: *e.Digest, AttemptID: a.AttemptID, JobRef: stored, JobID: a.JobID,
		Recorded: a.JobID != nil, Vendor: vendor, KeyLabel: a.Snapshot.KeyLabel, Terms: a.Snapshot.Terms}
	err = b.CommitGlobal(now, func(s *StoreDoc, w *WitnessDoc) error {
		found.AuditSequence = w.Audit + 1
		entry, err := encode(AuditEntry{Sequence: found.AuditSequence, Time: now, Kind: "job-lookup",
			EnvelopeSHA256: *e.Digest, AttemptID: a.AttemptID, JobRef: stored, By: r.Signature.KeyID,
			RequestSHA256: digest})
		if err != nil {
			return err
		}
		w.Audit = found.AuditSequence
		s.Audit = append(s.Audit, entry)
		return nil
	})
	if err != nil {
		return refusedBy(err)
	}
	lookup, err := canonical(found)
	if err != nil {
		return failed(err)
	}
	answered := answer("lookup")
	answered.EnvelopeState = ptrTo(envelopeState(e))
	answered.Lookup = lookup
	return answered
}

// ParseJobLookup reads a render-job-lookup/1 record strictly (section 2.1
// and the closed schema of section 4.6) and returns it with its canonical
// bytes, signature included.
func ParseJobLookup(record []byte) (*rbrecord.JobLookup, []byte, error) {
	rec, err := rbrecord.Decode(record)
	if err != nil {
		return nil, nil, err
	}
	r, ok := rec.(*rbrecord.JobLookup)
	if !ok {
		return nil, nil, fmt.Errorf("%w: not a render-job-lookup/1 record", rbjson.ErrMalformed)
	}
	wire, err := rbjson.Canonicalize(record)
	if err != nil {
		return nil, nil, err
	}
	return r, wire, nil
}

// readable tells whether a read may serve from the store entry e filed under
// id: the policy equals the witnessed one, the entry's digest is the
// witnessed digest, its receipt chain verifies (chainVerifies) and ends at
// the witnessed head, and the entry equals the witnessed entry. A read
// trusts nothing else, so whatever it serves is the witnessed state.
func (b *Broker) readable(s *StoreDoc, w *WitnessDoc, id string, e *Entry) bool {
	we := w.Envelopes[id]
	if !PolicyAgrees(s, w) || we == nil || we.Current == nil || e.Digest == nil || *e.Digest != we.Current.Digest {
		return false
	}
	head, err := ReceiptHead(e.Receipts)
	if err != nil || !equalPtr(head, we.Current.Head) || !b.chainVerifies(id, *e.Digest, e.Receipts) {
		return false
	}
	entry, err := EntryDigest(id, e)
	return err == nil && entry == we.Current.Entry
}

// chainVerifies tells whether receipts is a ledger of envelope id bound to
// digest: each a well-formed render-receipt/1 in canonical form at its own
// sequence from 1, bound to the envelope, linked to the one before it, that
// holds the section 4.7 invariants and carries this broker's signature. The
// broker key is the Signer's, which exposes no public key: an Ed25519
// signature is deterministic, so a receipt carries this broker's signature
// exactly when signing its own fields again gives back its bytes.
func (b *Broker) chainVerifies(id, digest string, receipts []json.RawMessage) bool {
	if b.deps.Signer == nil {
		return false
	}
	previous := ""
	for i, raw := range receipts {
		c, err := rbjson.Canonicalize(raw)
		if err != nil || !bytes.Equal(c, raw) {
			return false
		}
		rec, err := rbrecord.Decode(raw)
		if err != nil {
			return false
		}
		r, ok := rec.(*rbrecord.Receipt)
		if !ok || int64(r.Sequence) != int64(i)+1 || string(r.Envelope.ID) != id || string(r.Envelope.SHA256) != digest ||
			(i == 0) != (r.PreviousSHA256 == nil) || (i > 0 && string(*r.PreviousSHA256) != previous) ||
			r.Signature.KeyID != b.deps.Signer.KeyID() {
			return false
		}
		again, err := rbrecord.NewReceipt(b.deps.Signer, r.BrokerVersion, *r)
		if err != nil || !bytes.Equal(again, raw) {
			return false
		}
		if previous, err = rbjson.RecordDigest(raw); err != nil {
			return false
		}
	}
	return true
}

// packVendor is the vendor the generator.json of the pack directory with the
// skill-manifest/1 digest names (service.vendor), when that pack is loaded.
func (b *Broker) packVendor(digest string) (string, bool) {
	if _, code := b.LoadedPack(digest); code != "" {
		return "", false
	}
	for _, dir := range slices.Sorted(maps.Keys(b.deps.Packs)) {
		fsys := b.deps.Packs[dir]
		if d, err := ManifestDigest(dir, fsys); err != nil || d != digest {
			continue
		}
		raw, err := fs.ReadFile(fsys, "generator.json")
		if err != nil {
			return "", false
		}
		root, err := rbjson.Parse(raw)
		if err != nil {
			return "", false
		}
		service, _ := root["service"].(map[string]any)
		vendor, ok := service["vendor"].(string)
		return vendor, ok
	}
	return "", false
}
