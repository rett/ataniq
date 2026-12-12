package rbstate

import (
	"bytes"
	"cmp"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"unicode/utf8"

	"ataniq/internal/renderbroker/rbjson"
	"ataniq/internal/renderbroker/rbrecord"
	"ataniq/internal/renderbroker/rbsig"
)

// Full verification (formats.md section 7.4, "Full verification"): the one
// verification of an envelope's store entry against its signed records and
// its witnessed summary that release, replay, startup completion and the
// successor's spend all rest on. Every digest is recomputed; no summary is
// trusted. It checks, in order:
//  1. the stored envelope record is well-formed and names its id, its owner
//     SSHSIG verifies under the pin that accepted it (the entry's owner_pin,
//     never the current pin), its record digest is the bound one, and that
//     digest is the witnessed digest (vector 59r). Every stored owner record
//     is a render-reconcile/1 or render-release/1 record of this envelope,
//     filed under its own record digest, whose SSHSIG verifies under the same
//     pin in its own namespace;
//  2. the whole receipt chain verifies, signatures included (verifyChain,
//     vectors 59j, 59w);
//  3. every owner record a reconcile or release receipt names is stored as a
//     record of that kind (vector 59q), and the owner-record index points
//     each one at its own receipt, and every integer it holds at a receipt
//     that names that record (vector 59v);
//  4. every release receipt has a stored plan, and each plan re-hashes to its
//     digest (PlanDigest), is filed under its own owner record, names its own
//     release receipt by sequence and digest, and links every planned
//     sequence to the digest of the receipt now at that sequence (vector
//     59x);
//  5. each attempt reads, is filed under its own id, and its receipt list is
//     exactly its receipts in the signed chain; its phase is legal for its
//     latest signed receipt (LegalPhases) and its reservation agrees with
//     that receipt, or, with no receipt, is the full derived reservation
//     (vectors 59p, 59u, 59y);
//  6. every output a receipt publishes is stored, and its bytes still hash to
//     the signed digest and size; every stored output, published or not,
//     hashes to the digest and size recorded at its fetch (vectors 37g, 37h,
//     37n);
//  7. the stop set rebuilt from the signed records (rebuildStops) equals the
//     witnessed stops, compared by (sequence, code) as a set;
//  8. each phase has its evidence: admitted has no job id and revision 0,
//     accepted a valid job id and revision >= 1, ready a valid job id, a
//     ready time and revision >= 2 (vector 59ac);
//  9. the intent index lists exactly the admitted attempts of each intent
//     (vector 07b), and every owner-record index value is a strict JSON
//     integer (vector 59aa);
//  10. the store equals the witnessed summary, entry included (vector 59af):
//     the head, the meter recomputed from the durable records
//     (DerivedCounters), the notification bindings, the plan digests and the
//     entry digest. The digest was point 1 and the stops point 7.
//
// FullVerify works on plain values: one store entry and the witnessed
// summary it must equal, so a release can run it on its private copy and on
// its planned final state, and the successor and startup paths on stored
// state. It changes nothing, never panics on damaged durable evidence, and
// answers the first failing point, which each caller maps to its own code
// (STORE_INCONSISTENT, RELEASE_STALE and the rest).
//
// Point 10 compares the recomputed meter and point 7 the rebuilt stops, not
// the store's own counters and stop set: a release repairs those (section
// 7.4, stage 2), and the paths that need the stored values to agree compare
// them themselves (the startup's per-envelope check 4, the release's stage 1
// checks 4 and 5).

// releaseNamespace is the fixed SSHSIG namespace of render-release/1.
const releaseNamespace = "render-release"

// VerifyPoint is a point of the full verification, numbered as section 7.4
// numbers it.
type VerifyPoint int

const (
	PointEnvelope     VerifyPoint = iota + 1 // the envelope record, its pin and digest; the stored owner records
	PointChain                               // the receipt chain
	PointOwnerRecords                        // the named owner records and the owner-record index
	PointPlans                               // the stored release plans
	PointAttempts                            // receipt lists, legal phases and reservations
	PointOutputs                             // published and stored output bytes
	PointStops                               // the rebuilt stop set against the witnessed stops
	PointEvidence                            // the evidence of each phase
	PointIndexes                             // the intent index; owner-record index values
	PointWitnessed                           // the store against the witnessed summary
)

// The rows of the legal-phase table: an attempt's latest signed receipt.
const (
	RowSettled    = "settled"
	RowReconciled = "a reconciliation"
	RowRefused    = "refused"
	RowUnreadable = "uncertain with USAGE_UNREADABLE"
	RowUncertain  = "any other uncertain receipt"
	RowNone       = "none"
)

// VerifyFailure is the first point of a full verification that failed.
type VerifyFailure struct {
	Point VerifyPoint
	// Row is the legal-phase table row of the attempt whose phase or
	// reservation failed point 5, and "" for every other failure.
	Row    string
	Reason string
}

func (f *VerifyFailure) Error() string {
	if f.Row != "" {
		return fmt.Sprintf("full verification point %d (%s): %s", f.Point, f.Row, f.Reason)
	}
	return fmt.Sprintf("full verification point %d: %s", f.Point, f.Reason)
}

func failAt(point VerifyPoint, format string, args ...any) *VerifyFailure {
	return &VerifyFailure{Point: point, Reason: fmt.Sprintf(format, args...)}
}

// FullVerify runs the full verification of the store entry e, filed under
// id, against witnessed, the summary it must equal: the witness's current
// entry, or the planned final state of a release. signer is the broker key
// the receipts must carry. It answers nil when every point passes.
func FullVerify(signer Signer, id string, e *Entry, witnessed *Summary) *VerifyFailure {
	v := verification{signer: signer, id: id, e: e, witnessed: witnessed}
	return v.run()
}

func (v *verification) run() *VerifyFailure {
	if v.e == nil {
		return failAt(PointEnvelope, "no store entry")
	}
	for _, point := range []func() *VerifyFailure{v.envelope, v.chain, v.ownerRecords, v.plans, v.attempts,
		v.outputs, v.stops, v.evidence, v.indexes, v.summary} {
		if f := point(); f != nil {
			return f
		}
	}
	return nil
}

// verification is one full verification. Each point may rely on the points
// before it.
type verification struct {
	proposedRelease string // only the current vector proposal can omit its new owner check
	signer          Signer
	id              string
	e               *Entry
	witnessed       *Summary
	// owners are the stored owner records, verified (point 1).
	owners verifiedOwners
	// ledger is the receipt chain, verified (point 2).
	ledger ledger
	// unresolved is derived from the signed decisions at point 7.
	unresolved []Stop
	// typed are the attempts, every one of which reads (point 5).
	typed map[string]*Attempt
}

// Point 1.
func (v *verification) envelope() *VerifyFailure {
	e := v.e
	env, wire, err := ParseEnvelope(e.Envelope)
	if err != nil {
		return failAt(PointEnvelope, "the stored envelope record is not well-formed: %v", err)
	}
	if string(env.ID) != v.id {
		return failAt(PointEnvelope, "the stored envelope record names %q", env.ID)
	}
	message, err := rbjson.RecordBytes(wire)
	if err != nil {
		return failAt(PointEnvelope, "the stored envelope record: %v", err)
	}
	if err := rbsig.VerifySSHSIG(e.OwnerPin, envelopeNamespace, message, env.Signature); err != nil {
		return failAt(PointEnvelope, "the envelope record does not verify under its accepting pin: %v", err)
	}
	digest, err := rbjson.RecordDigest(wire)
	switch {
	case err != nil:
		return failAt(PointEnvelope, "the envelope record digest: %v", err)
	case e.Digest == nil:
		return failAt(PointEnvelope, "the store binds no envelope digest")
	case *e.Digest != digest:
		return failAt(PointEnvelope, "the envelope record digest is %s, not the bound %s", digest, *e.Digest)
	case v.witnessed == nil:
		return failAt(PointEnvelope, "no witnessed digest")
	case v.witnessed.Digest != digest:
		return failAt(PointEnvelope, "the bound digest is not the witnessed %s", v.witnessed.Digest)
	}
	v.owners = make(map[string]ownerRecord, len(e.OwnerRecords))
	for _, key := range slices.Sorted(maps.Keys(e.OwnerRecords)) {
		if key == v.proposedRelease && key != "" {
			rec, wire, err := ParseRelease(e.OwnerRecords[key])
			if err != nil {
				return failAt(PointEnvelope, "invalid proposed release")
			}
			d, err := rbjson.RecordDigest(wire)
			if err != nil || d != key {
				return failAt(PointEnvelope, "invalid proposed release digest")
			}
			v.owners[key] = ownerRecord{kind: "release", envelope: rec.Envelope, digest: d}
			continue
		}
		o, err := verifyOwnerRecord(e.OwnerPin, e.OwnerRecords[key])
		switch {
		case err != nil:
			return failAt(PointEnvelope, "stored owner record %s: %v", key, err)
		case o.digest != key:
			return failAt(PointEnvelope, "stored owner record %s has digest %s", key, o.digest)
		case o.envelope.ID != rbrecord.Identifier(v.id) || o.envelope.SHA256 != rbrecord.Digest(digest):
			return failAt(PointEnvelope, "stored owner record %s is bound to another envelope", key)
		}
		v.owners[key] = o
	}
	return nil
}

// ownerRecord is a stored owner record that verified.
type ownerRecord struct {
	kind     string // reconcile or release, the receipt kind that names it
	digest   string
	envelope rbrecord.EnvelopeRef
	// reopen is the stop a reconciliation lifts, if any.
	reopen *rbrecord.StopRef
}

// verifyOwnerRecord reads a stored owner record strictly and verifies its
// SSHSIG under pin in the namespace of its own format.
func verifyOwnerRecord(pin rbsig.OwnerPin, raw json.RawMessage) (ownerRecord, error) {
	rec, err := rbrecord.Decode(raw)
	if err != nil {
		return ownerRecord{}, err
	}
	var o ownerRecord
	var namespace string
	var sig rbsig.SSHSignature
	switch r := rec.(type) {
	case *rbrecord.Reconcile:
		o = ownerRecord{kind: "reconcile", envelope: r.Envelope, reopen: r.Decision.ReopenStop}
		namespace, sig = reconcileNamespace, r.Signature
	case *rbrecord.Release:
		o = ownerRecord{kind: "release", envelope: r.Envelope}
		namespace, sig = releaseNamespace, r.Signature
	default:
		return ownerRecord{}, errors.New("not a render-reconcile/1 or render-release/1 record")
	}
	wire, err := rbjson.Canonicalize(raw)
	if err != nil {
		return ownerRecord{}, err
	}
	message, err := rbjson.RecordBytes(wire)
	if err != nil {
		return ownerRecord{}, err
	}
	if err := rbsig.VerifySSHSIG(pin, namespace, message, sig); err != nil {
		return ownerRecord{}, fmt.Errorf("does not verify under the accepting pin: %w", err)
	}
	if o.digest, err = rbjson.RecordDigest(wire); err != nil {
		return ownerRecord{}, err
	}
	return o, nil
}

// ledger is a receipt chain that verified: each receipt decoded, with its
// record digest, at index sequence-1.
type ledger struct {
	receipts []*rbrecord.Receipt
	digests  []string
}

// at is the receipt at sequence, or nil outside the chain.
func (l ledger) at(sequence int64) *rbrecord.Receipt {
	if sequence < 1 || sequence > int64(len(l.receipts)) {
		return nil
	}
	return l.receipts[sequence-1]
}

var errReceiptOutcome = errors.New("receipt outcome violates section 10")

func decodeStoredReceipt(raw json.RawMessage) (*rbrecord.Receipt, error) {
	rec, err := rbrecord.Decode(raw)
	if err != nil {
		return nil, err
	}
	r, ok := rec.(*rbrecord.Receipt)
	if !ok {
		return nil, errors.New("not a render-receipt/1")
	}
	if !receiptCodeAllowed(*r) {
		return nil, errReceiptOutcome
	}
	return r, nil
}

// verifyChain is the one receipt-chain check: full verification's point 2,
// the reads (witnessedChainState) and the import. receipts must be
// the ledger of envelope id bound to digest: each one a well-formed
// render-receipt/1 in canonical form, at its own sequence from 1, bound to
// the envelope, linked to the receipt before it, holding the section 4.7
// invariants and carrying the signature of signer, the broker key. The
// Signer exposes no public key: an Ed25519 signature is deterministic (RFC
// 8032), so a receipt carries this broker's signature exactly when signing
// its own members again gives back its bytes. It answers the chain, or why
// it does not verify.
func verifyChain(signer Signer, id, digest string, receipts []json.RawMessage) (ledger, error) {
	if signer == nil {
		return ledger{}, errors.New("no broker key")
	}
	return extendLedger(id, digest, nil, receipts, brokerSignature(signer))
}

type receiptCheck func(json.RawMessage, *rbrecord.Receipt) error

func brokerSignature(signer Signer) receiptCheck {
	return func(raw json.RawMessage, r *rbrecord.Receipt) error {
		if signer == nil || r.Signature.KeyID != signer.KeyID() {
			return errors.New("signed by another key")
		}
		again, err := rbrecord.NewReceipt(signer, r.BrokerVersion, *r)
		if err != nil {
			return err
		}
		if !bytes.Equal(again, raw) {
			return errors.New("does not carry this broker's signature")
		}
		return nil
	}
}

func extendLedger(id, digest string, base *Head, receipts []json.RawMessage, check receiptCheck) (ledger, error) {
	l := ledger{receipts: make([]*rbrecord.Receipt, 0, len(receipts)), digests: make([]string, 0, len(receipts))}
	var previous string
	var sequence int64
	if base != nil {
		previous, sequence = base.SHA256, base.Sequence
	}
	for _, raw := range receipts {
		sequence++
		c, err := rbjson.Canonicalize(raw)
		if err != nil || !bytes.Equal(c, raw) {
			return ledger{}, fmt.Errorf("receipt %d is not canonical", sequence)
		}
		r, err := decodeStoredReceipt(raw)
		if err != nil {
			return ledger{}, fmt.Errorf("receipt %d: %w", sequence, err)
		}
		switch {
		case int64(r.Sequence) != sequence:
			return ledger{}, fmt.Errorf("receipt %d names sequence %d", sequence, r.Sequence)
		case string(r.Envelope.ID) != id || string(r.Envelope.SHA256) != digest:
			return ledger{}, fmt.Errorf("receipt %d is bound to another envelope", sequence)
		case (sequence == 1) != (r.PreviousSHA256 == nil) || (r.PreviousSHA256 != nil && string(*r.PreviousSHA256) != previous):
			return ledger{}, fmt.Errorf("receipt %d does not link to the receipt before it", sequence)
		}
		if err := check(raw, r); err != nil {
			return ledger{}, fmt.Errorf("receipt %d: %w", sequence, err)
		}
		if previous, err = rbjson.RecordDigest(raw); err != nil {
			return ledger{}, fmt.Errorf("receipt %d: %w", sequence, err)
		}
		l.receipts = append(l.receipts, r)
		l.digests = append(l.digests, previous)
	}
	return l, nil
}

// chainStops verifies the signed chain and walks its stop transitions. The
// broker signature binds the digest of each reconciliation used by the walk.
func (b *Broker) chainStops(id string, e *Entry) ([]Stop, error) {
	if b.deps.Signer == nil {
		return nil, errors.New("no broker key")
	}
	_, _, stops, err := ExtendChain(id, *e.Digest, nil, []Stop{}, e, brokerSignature(b.deps.Signer))
	return stops, err
}

// ExtendChain verifies the receipt suffix in e from base, starting with the
// witnessed stops. The caller checks each decoded receipt's signature. The
// returned head, cumulative counters and unresolved stops describe the end.
func ExtendChain(id, digest string, base *Head, stops []Stop, e *Entry, check func(json.RawMessage, *rbrecord.Receipt) error) (*Head, rbrecord.Counters, []Stop, error) {
	l, err := extendLedger(id, digest, base, e.Receipts, check)
	if err != nil {
		return nil, rbrecord.Counters{}, nil, err
	}
	var cumulative rbrecord.Counters
	if n := len(l.receipts); n > 0 {
		last := l.receipts[n-1]
		base = &Head{Sequence: int64(last.Sequence), SHA256: l.digests[n-1]}
		cumulative = last.Cumulative
	}
	stops, err = walkStops(slices.Clone(stops), l, e.reconciliationLift)
	return base, cumulative, stops, err
}

// reconciliationLift reads only the decision needed for a receipt's stop
// transition. Full verification separately authenticates the owner's signature.
func (e *Entry) reconciliationLift(r *rbrecord.Receipt) (*rbrecord.StopRef, error) {
	name := namedRecord(r)
	raw := e.OwnerRecords[name]
	digest, err := rbjson.RecordDigest(raw)
	if err != nil || digest != name {
		return nil, fmt.Errorf("receipt %d has no matching owner record", r.Sequence)
	}
	rec, err := rbrecord.Decode(raw)
	if err != nil {
		return nil, err
	}
	decision, ok := rec.(*rbrecord.Reconcile)
	if !ok {
		return nil, fmt.Errorf("receipt %d names a different kind of owner record", r.Sequence)
	}
	return decision.Decision.ReopenStop, nil
}

// Point 2.
func (v *verification) chain() *VerifyFailure {
	l, err := verifyChain(v.signer, v.id, *v.e.Digest, v.e.Receipts)
	if err != nil {
		return failAt(PointChain, "%v", err)
	}
	v.ledger = l
	return nil
}

// namedRecord is the owner record a reconcile or release receipt names, or
// "" for any other receipt.
func namedRecord(r *rbrecord.Receipt) string {
	if (r.Kind != "reconcile" && r.Kind != "release") || r.OwnerRecordSHA256 == nil {
		return ""
	}
	return string(*r.OwnerRecordSHA256)
}

// Point 3.
func (v *verification) ownerRecords() *VerifyFailure {
	e := v.e
	for i, r := range v.ledger.receipts {
		sequence := int64(i) + 1
		if r.Kind != "reconcile" && r.Kind != "release" {
			continue
		}
		named := namedRecord(r)
		if named == "" {
			return failAt(PointOwnerRecords, "%s receipt %d names no owner record", r.Kind, sequence)
		}
		o, ok := v.owners[named]
		switch {
		case !ok:
			return failAt(PointOwnerRecords, "receipt %d names owner record %s, which is not stored", sequence, named)
		case o.kind != r.Kind:
			return failAt(PointOwnerRecords, "%s receipt %d names a %s record", r.Kind, sequence, o.kind)
		}
		if indexed, ok := e.Reconciles[named]; !ok || !indexed.OK() || indexed.Value != sequence {
			return failAt(PointOwnerRecords, "the owner-record index does not point %s at its receipt %d", named, sequence)
		}
	}
	for _, key := range slices.Sorted(maps.Keys(e.Reconciles)) {
		indexed := e.Reconciles[key]
		if !indexed.OK() {
			continue // point 9
		}
		if r := v.ledger.at(indexed.Value); r == nil || namedRecord(r) != key {
			return failAt(PointOwnerRecords, "the owner-record index points %s at receipt %d, which does not name it",
				key, indexed.Value)
		}
	}
	return nil
}

// PlanDigest is a release plan's digest: the sha256 of its canonical bytes
// with digest null.
func PlanDigest(p Plan) (string, error) {
	wire, err := canonical(p)
	if err != nil {
		return "", err
	}
	o, err := rbjson.Parse(wire)
	if err != nil {
		return "", err
	}
	o["digest"] = nil
	c, err := canonical(o)
	if err != nil {
		return "", err
	}
	return rbjson.ByteDigest(c), nil
}

// Point 4.
func (v *verification) plans() *VerifyFailure {
	e := v.e
	for i, r := range v.ledger.receipts {
		if r.Kind != "release" {
			continue
		}
		if _, ok := e.ReleasePlans[namedRecord(r)]; !ok {
			return failAt(PointPlans, "release receipt %d has no stored plan", int64(i)+1)
		}
	}
	for _, key := range slices.Sorted(maps.Keys(e.ReleasePlans)) {
		p := e.ReleasePlans[key]
		digest, err := PlanDigest(p)
		switch {
		case err != nil:
			return failAt(PointPlans, "plan %s: %v", key, err)
		case digest != p.Digest:
			return failAt(PointPlans, "plan %s re-hashes to %s, not its digest %s", key, digest, p.Digest)
		case p.OwnerRecord != key:
			return failAt(PointPlans, "plan %s names owner record %s", key, p.OwnerRecord)
		}
		release := v.ledger.at(p.Release.Sequence)
		if release == nil || release.Kind != "release" || namedRecord(release) != key ||
			v.ledger.digests[p.Release.Sequence-1] != p.Release.Value {
			return failAt(PointPlans, "plan %s does not name its own release receipt at %d", key, p.Release.Sequence)
		}
		for _, link := range p.Receipts {
			if v.ledger.at(link.Sequence) == nil || v.ledger.digests[link.Sequence-1] != link.Value {
				return failAt(PointPlans, "plan %s links sequence %d to another receipt", key, link.Sequence)
			}
		}
	}
	return nil
}

// LegalPhases is the row of the legal-phase table for an attempt's latest
// signed receipt (nil for none) and the phases legal under it.
func LegalPhases(latest *rbrecord.Receipt) (row string, legal []Phase) {
	switch {
	case latest == nil:
		return RowNone, []Phase{PhaseAdmitted, PhaseAccepted, PhaseReady}
	case latest.Kind == "reconcile":
		return RowReconciled, []Phase{PhaseReconciled}
	case latest.Status == nil:
		return "", nil
	}
	switch *latest.Status {
	case "settled":
		return RowSettled, []Phase{PhaseSettled}
	case "refused", "unsupported":
		// No call was made exactly when the refusal names no provider.
		if latest.Provider == nil {
			return RowRefused, []Phase{PhaseRefusedPre}
		}
		return RowRefused, []Phase{PhaseRefused}
	case "uncertain":
		if latest.Code != nil && *latest.Code == rbrecord.UsageUnreadable {
			return RowUnreadable, []Phase{PhaseUnreadable}
		}
		return RowUncertain, []Phase{PhaseUncertain, PhaseReady}
	}
	return "", nil
}

// Point 5.
func (v *verification) attempts() *VerifyFailure {
	e := v.e
	lists := map[string][]int64{}
	for i, r := range v.ledger.receipts {
		if r.AttemptID != nil {
			id := string(*r.AttemptID)
			lists[id] = append(lists[id], int64(i)+1)
		}
	}
	for _, id := range slices.Sorted(maps.Keys(lists)) {
		if _, ok := e.Attempts[id]; !ok {
			return failAt(PointAttempts, "receipt %d names attempt %s, which is not stored", lists[id][0], id)
		}
	}
	v.typed = make(map[string]*Attempt, len(e.Attempts))
	for _, id := range slices.Sorted(maps.Keys(e.Attempts)) {
		a, _, err := e.Attempt(id)
		switch {
		case err != nil:
			return failAt(PointAttempts, "%v", err)
		case a.AttemptID != id:
			return failAt(PointAttempts, "attempt %s is filed under %s", a.AttemptID, id)
		case !slices.Equal(a.Receipts, lists[id]):
			return failAt(PointAttempts, "attempt %s lists receipts %v, not its receipts %v in the signed chain",
				id, a.Receipts, lists[id])
		}
		var latest *rbrecord.Receipt
		if n := len(a.Receipts); n > 0 {
			latest = v.ledger.at(a.Receipts[n-1])
		}
		row, legal := LegalPhases(latest)
		switch {
		case row == "":
			return failAt(PointAttempts, "the latest receipt of attempt %s is in no row of the legal-phase table", id)
		case !slices.Contains(legal, a.Phase):
			return &VerifyFailure{Point: PointAttempts, Row: row,
				Reason: fmt.Sprintf("attempt %s is %s, not %v", id, a.Phase, legal)}
		case latest == nil && a.Reserved != a.Derived:
			return &VerifyFailure{Point: PointAttempts, Row: row,
				Reason: fmt.Sprintf("attempt %s reserves %d, not its derived %d", id, a.Reserved, a.Derived)}
		case latest != nil && (latest.Units == nil || int64(latest.Units.Reserved) != a.Reserved):
			return &VerifyFailure{Point: PointAttempts, Row: row,
				Reason: fmt.Sprintf("attempt %s reserves %d, which its latest receipt does not", id, a.Reserved)}
		}
		v.typed[id] = a
	}
	return nil
}

// outputMatches tells whether a stored output's bytes decode strictly and
// hash to sha256 and size.
func outputMatches(o StoredOutput, sha256 string, size int64) bool {
	data, err := base64.StdEncoding.Strict().DecodeString(o.BodyB64)
	return err == nil && rbjson.ByteDigest(data) == sha256 && int64(len(data)) == size
}

// Point 6.
func (v *verification) outputs() *VerifyFailure {
	for i, r := range v.ledger.receipts {
		if len(r.Outputs) == 0 {
			continue
		}
		var a *Attempt
		if r.AttemptID != nil {
			a = v.typed[string(*r.AttemptID)]
		}
		for _, out := range r.Outputs {
			var stored StoredOutput
			ok := false
			if a != nil {
				stored, ok = a.Outputs[string(out.Slot)]
			}
			switch {
			case !ok:
				return failAt(PointOutputs, "receipt %d publishes %s, which is not stored", int64(i)+1, out.Slot)
			case !outputMatches(stored, string(out.SHA256), int64(out.Size)):
				return failAt(PointOutputs, "the stored bytes of %s do not hash to the digest and size receipt %d signs",
					out.Slot, int64(i)+1)
			}
		}
	}
	for _, id := range slices.Sorted(maps.Keys(v.typed)) {
		a := v.typed[id]
		for _, slot := range slices.Sorted(maps.Keys(a.Outputs)) {
			if o := a.Outputs[slot]; !outputMatches(o, o.SHA256, o.Size) {
				return failAt(PointOutputs, "the stored bytes of %s of attempt %s do not hash to the digest and size "+
					"recorded at their fetch", slot, id)
			}
		}
	}
	return nil
}

// stopsEnvelope tells whether an attempt receipt with code stops the
// envelope: a contradiction (admit.go) or a provider outcome that stops
// (outcome.go).
func StopsEnvelope(code rbrecord.Code) bool { return contradictions[code] || stopping[code] }

// stopStep applies one receipt to the preceding unresolved stops. The writer
// leaves EnvelopeState empty until this step supplies it. A decoded receipt
// already declares a state and must agree with the result.
func stopStep(stops []Stop, r *rbrecord.Receipt, lift *rbrecord.StopRef) ([]Stop, error) {
	sequence := int64(r.Sequence)
	switch {
	case r.Kind == "stop":
		if r.StopDetail == nil || r.Code == nil {
			return nil, fmt.Errorf("stop receipt %d lacks stop detail or code", sequence)
		}
		stops = append(stops, Stop{Sequence: sequence, Code: string(*r.Code), By: r.StopDetail.By})
	case r.Kind == "attempt" && r.Code != nil && StopsEnvelope(*r.Code):
		stops = append(stops, Stop{Sequence: sequence, Code: string(*r.Code), By: "broker"})
	case r.Code != nil && *r.Code == rbrecord.EnvelopeStopped && len(stops) == 0:
		return nil, fmt.Errorf("receipt %d requires a preceding stop", sequence)
	case lift != nil:
		i := slices.IndexFunc(stops, func(s Stop) bool {
			return s.Sequence == int64(lift.Sequence) && s.Code == string(lift.Code)
		})
		if i < 0 {
			return nil, fmt.Errorf("receipt %d names a resolved or absent stop at %d", sequence, lift.Sequence)
		}
		stops = slices.Delete(stops, i, i+1)
	case r.Code != nil && *r.Code == rbrecord.OwnerReopened:
		return nil, fmt.Errorf("receipt %d reopens no stop", sequence)
	}
	state := rbrecord.EnvelopeState(stopState(stops))
	if r.EnvelopeState != "" && r.EnvelopeState != state {
		return nil, fmt.Errorf("receipt %d declares %s with %d unresolved stops", sequence, r.EnvelopeState, len(stops))
	}
	r.EnvelopeState = state
	return stops, nil
}

func rebuildStops(l ledger, lookup func(*rbrecord.Receipt) (*rbrecord.StopRef, error)) ([]Stop, error) {
	return walkStops([]Stop{}, l, lookup)
}

func walkStops(stops []Stop, l ledger, lookup func(*rbrecord.Receipt) (*rbrecord.StopRef, error)) ([]Stop, error) {
	for _, r := range l.receipts {
		var lift *rbrecord.StopRef
		var err error
		if r.Kind == "reconcile" {
			lift, err = lookup(r)
			if err != nil {
				return nil, err
			}
		}
		stops, err = stopStep(stops, r, lift)
		if err != nil {
			return nil, err
		}
	}
	return stops, nil
}

type verifiedOwners map[string]ownerRecord

func (owners verifiedOwners) lift(r *rbrecord.Receipt) (*rbrecord.StopRef, error) {
	o, ok := owners[namedRecord(r)]
	if !ok {
		return nil, fmt.Errorf("receipt %d names no verified owner record", r.Sequence)
	}
	return o.reopen, nil
}

// sortedPairs sorts stops by (sequence, code).
func sortedPairs(stops []Pair) []Pair {
	out := slices.Clone(stops)
	slices.SortFunc(out, func(a, b Pair) int {
		return cmp.Or(cmp.Compare(a.Sequence, b.Sequence), cmp.Compare(a.Value, b.Value))
	})
	return out
}

// Point 7.
func (v *verification) stops() *VerifyFailure {
	stops, err := rebuildStops(v.ledger, v.owners.lift)
	if err != nil {
		return failAt(PointStops, "%v", err)
	}
	rebuilt := make([]Pair, 0, len(stops))
	for _, s := range stops {
		rebuilt = append(rebuilt, Pair{s.Sequence, s.Code})
	}
	if got, want := sortedPairs(rebuilt), sortedPairs(v.witnessed.Stops); !slices.Equal(got, want) {
		return failAt(PointStops, "the stops rebuilt from the signed records are %v, the witnessed %v", got, want)
	}
	v.unresolved = stops
	return nil
}

// validJobID tells whether a stored job id is a provider job id: a string
// of 1 to 256 characters (outcome.go reads it so).
func validJobID(id *string) bool {
	if id == nil || !utf8.ValidString(*id) {
		return false
	}
	n := utf8.RuneCountInString(*id)
	return n >= 1 && n <= 256
}

// Point 8.
func (v *verification) evidence() *VerifyFailure {
	for _, id := range slices.Sorted(maps.Keys(v.typed)) {
		a := v.typed[id]
		var missing string
		switch a.Phase {
		case PhaseAdmitted:
			if a.JobID != nil || a.Rev != 0 {
				missing = "no job id and revision 0"
			}
		case PhaseAccepted:
			if !validJobID(a.JobID) || a.Rev < 1 {
				missing = "a valid job id and revision >= 1"
			}
		case PhaseReady:
			if !validJobID(a.JobID) || a.ReadyAt == nil || !rbjson.ValidTime(*a.ReadyAt) || a.Rev < 2 {
				missing = "a valid job id, a ready time and revision >= 2"
			}
		}
		if missing != "" {
			return failAt(PointEvidence, "attempt %s is %s, which needs %s", id, a.Phase, missing)
		}
	}
	return nil
}

// Point 9.
func (v *verification) indexes() *VerifyFailure {
	admitted := map[string][]string{}
	for id, a := range v.typed {
		if a.Phase != PhaseRefusedPre {
			admitted[a.IntentID] = append(admitted[a.IntentID], id)
		}
	}
	listed := map[string][]string{}
	for intent, ids := range v.e.Intents {
		if len(ids) > 0 {
			listed[intent] = slices.Clone(ids)
		}
	}
	intents := maps.Clone(listed)
	maps.Copy(intents, admitted)
	for _, intent := range slices.Sorted(maps.Keys(intents)) {
		want, got := admitted[intent], listed[intent]
		slices.Sort(want)
		slices.Sort(got)
		if !slices.Equal(got, want) {
			return failAt(PointIndexes, "the intent index lists %v for %s, not its admitted attempts %v", got, intent, want)
		}
	}
	for _, key := range slices.Sorted(maps.Keys(v.e.Reconciles)) {
		if indexed := v.e.Reconciles[key]; !indexed.OK() {
			return failAt(PointIndexes, "the owner-record index value of %s is %s, not an integer", key, indexed.Raw)
		}
	}
	return nil
}

// DerivedCounters is the meter recomputed from the durable records of an
// entry whose attempts all read, each transition counted once: calls are
// the admitted attempts (every attempt but one refused before admission),
// reserved_open the sum of the attempts' reservations and settled the sum
// of units.settled over the signed receipts.
func DerivedCounters(e *Entry, receipts []*rbrecord.Receipt) (rbrecord.Counters, error) {
	var c rbrecord.Counters
	for _, id := range slices.Sorted(maps.Keys(e.Attempts)) {
		a, _, err := e.Attempt(id)
		if err != nil {
			return rbrecord.Counters{}, err
		}
		if a.Phase != PhaseRefusedPre {
			c.Calls++
		}
		c.ReservedOpen += rbrecord.Count(a.Reserved)
	}
	for _, r := range receipts {
		if r.Units != nil {
			c.Settled += r.Units.Settled
		}
	}
	return c, nil
}

// Point 10.
func (v *verification) summary() *VerifyFailure {
	e, w := v.e, v.witnessed
	if bad := e.Damaged(); len(bad) > 0 {
		return failAt(PointWitnessed, "damaged: %v", bad)
	}
	head, err := ReceiptHead(e.Receipts)
	if err != nil {
		return failAt(PointWitnessed, "%v", err)
	}
	counters, err := DerivedCounters(e, v.ledger.receipts)
	if err != nil {
		return failAt(PointWitnessed, "%v", err)
	}
	plans := make(map[string]string, len(e.ReleasePlans))
	for k, p := range e.ReleasePlans {
		plans[k] = p.Digest
	}
	entry, err := EntryDigest(v.id, e)
	switch {
	case err != nil:
		return failAt(PointWitnessed, "%v", err)
	case !equalPtr(head, w.Head):
		return failAt(PointWitnessed, "the head is not the witnessed head")
	case counters != w.Counters:
		return failAt(PointWitnessed, "the recomputed meter %+v is not the witnessed %+v", counters, w.Counters)
	case !maps.Equal(e.StopNotices, w.Notices):
		return failAt(PointWitnessed, "the notification bindings are not the witnessed ones")
	case !maps.Equal(plans, w.Plans):
		return failAt(PointWitnessed, "the plan digests are not the witnessed ones")
	case entry != w.Entry:
		return failAt(PointWitnessed, "the entry is not the witnessed entry")
	}
	return nil
}
