package rbstate

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"time"

	"ataniq/internal/renderbroker/rbjson"
	"ataniq/internal/renderbroker/rbpack"
	"ataniq/internal/renderbroker/rbrecord"
	"ataniq/internal/renderbroker/rbsig"
)

// Launch admission (formats.md section 6). A render-launch/1 record is
// checked in this exact order.
//
// Before authentication, every failure an unsigned error:
//   - P1: the wire rules and the closed schema, unique slot names included,
//     before any lookup (MALFORMED);
//   - P2: the envelope is registered: an id with no store entry, fenced ids
//     included, is ENVELOPE_UNKNOWN; a misfiled slot STORE_STALE;
//   - P3: the signature verifies under the envelope's gate key
//     (BAD_SIGNATURE);
//   - P4: the witness gate (RETIRED, CLOCK_ROLLBACK, QUARANTINED,
//     STORE_STALE).
//
// After authentication:
//   - A1: the envelope digest is the bound one, before any attempt lookup;
//     otherwise the stop receipt ENVELOPE_DIGEST_MISMATCH;
//   - A2: the attempt id is new. The identical launch answers
//     ATTEMPT_REPLAY with the attempt's latest receipt, or pending
//     ATTEMPT_IN_FLIGHT before its first receipt; a different launch
//     appends the stop receipt ATTEMPT_CONFLICT binding both digests, and
//     the same conflicting launch again returns that stored stop;
//   - every other answer then needs a free general receipt slot (slots.go):
//     without one, the terminal stop RECEIPT_CAP_REACHED, or RECEIPT_LIMIT
//     after it;
//   - A3 RECEIPT_SEQUENCE_GAP and A4 ENVELOPE_STOPPED;
//   - A5, the contradictions, in order: the pack, model and operation; the
//     request digest; the endpoint (the origin host in both the submit and
//     the poll hosts, the pack's submit path); the typed body; the bounds
//     (images, tier, references, format); the slots; the unit; the
//     per-call cap; declared below derived;
//   - R, the rate and receipt limits (bucket.go), unsigned, for every
//     decision but a contradiction that stops an open envelope;
//   - A6 STALE_REQUEST; A7 ENVELOPE_EXPIRED;
//   - A8, answered unsupported: the key on file (CREDENTIAL_POLICY); the
//     envelope's pack installed with its digest and loaded, for every
//     purpose (PACK_NOT_INSTALLED); for an ordinary envelope a stored
//     qualification covering the pack, model, host lists and the key's
//     current terms (QUALIFICATION_MISSING);
//   - A9, from the attempts themselves: every other attempt of the intent
//     is terminal (INTENT_OPEN), and none was closed by reconciliation
//     without repeat_intent (INTENT_CLOSED);
//   - A10: the call cap, the aggregate cap (open reservations, settled
//     units and the derived units) and the output byte budget (CAP_CALLS,
//     CAP_AGGREGATE, OUTPUT_BUDGET). A qualification trial is also held to
//     the operator's current trial caps.
//
// A refusal from A3 on is signed: an attempt receipt that records the
// attempt as refused before admission, with the derived units once the body
// was derived, and stops the envelope for a contradiction. A refusal other
// than a contradiction that stops an open envelope consumes a decision.
//
// T-admit is one serialized transaction through the three-step write: it
// consumes a decision, needs room for the attempt's three receipt slots
// beside every other attempt's and the tail (RECEIPT_LIMIT), claims the
// attempt id with its launch digest, binds it to its intent, stores the
// validated origin and the canonical body bytes, reserves the derived units
// and the three slots, consumes one call, counts the output budget,
// snapshots the key label and terms and records the covering qualification
// (none for a trial) and the instance generation. From its commit on the
// attempt is possibly sent. A deferred launch answers admitted there, and
// Execute (execute.go) runs it later; an immediate one goes on at once
// through the same send-time recheck into the provider operation (section 7,
// provider.go). Either keeps the launch's wall clock from the commit until
// the operation gives the Transport its submit or writes an outcome, so an
// immediate launch that stopped before either (a clock behind the witnessed
// floor at the submit, CLOCK_ROLLBACK) stays this process's admission, and a
// later Execute sends or refuses it as it would a deferred one.

// contradictions are the codes of A3 and A5: a refusal that stops the
// envelope.
var contradictions = map[rbrecord.Code]bool{
	rbrecord.ReceiptSequenceGap: true, rbrecord.PackMismatch: true, rbrecord.ModelNotAllowed: true,
	rbrecord.OperationMismatch: true, rbrecord.RequestDigestMismatch: true, rbrecord.HostNotAllowed: true,
	rbrecord.BodyFieldNotAllowed: true, rbrecord.BodyInvalid: true, rbrecord.BoundImages: true,
	rbrecord.BoundSize: true, rbrecord.BoundReferences: true, rbrecord.BoundFormat: true,
	rbrecord.OutputSlotsMismatch: true, rbrecord.UnitMismatch: true, rbrecord.CapPerCall: true,
	rbrecord.DeclaredBelowDerived: true,
}

// terminalPhases are the phases of an attempt that holds its intent no
// longer.
var terminalPhases = []Phase{PhaseSettled, PhaseRefused, PhaseReconciled, PhaseRefusedPre}

// verdict is a refusal of A3 to A10, answered with a signed attempt receipt.
type verdict struct {
	code rbrecord.Code
	// status is refused, or unsupported for A8.
	status string
	// derived is set once the body was derived.
	derived *int64
}

func refusedWith(code rbrecord.Code) *verdict { return &verdict{code: code, status: "refused"} }

func unsupportedWith(code rbrecord.Code, derived int64) *verdict {
	return &verdict{code: code, status: "unsupported", derived: &derived}
}

func (v *verdict) having(derived int64) *verdict {
	v.derived = &derived
	return v
}

// admission is what A5 to A10 establish for a launch that may be admitted.
type admission struct {
	shape rbpack.Body
	// qualification is the covering record's digest; nil for a trial.
	qualification *string
	key           KeyEntry
}

// launch is one launch decision: the checked record and the envelope as
// the operation read it. entry is a private copy the decision changes and
// commits; before is its summary as read.
type launch struct {
	b      *Broker
	store  *StoreDoc
	config Config
	id     string
	now    string

	record     *rbrecord.Launch
	digest     string // the launch's record digest
	body       []byte // the canonical body bytes
	bodyDigest string

	env    *rbrecord.Envelope
	entry  *Entry
	before Summary
	// pack is the envelope's pack, loaded by its digest whatever the
	// configuration installs; nil when no directory holds it.
	pack     *Pack
	lifetime *int64
}

// Launch admits a launch and, unless deferred, runs it (section 6).
func (b *Broker) Launch(record []byte, deferred bool) (result Answer) {
	end, down := b.begin()
	if down != nil {
		return *down
	}
	defer end(&result)
	// P1.
	l, wire, err := ParseLaunch(record)
	if err != nil {
		return Refuse(rbrecord.Malformed)
	}
	digest, err := rbjson.RecordDigest(wire)
	if err != nil {
		return Refuse(rbrecord.Malformed)
	}
	body, err := canonicalBody(l)
	if err != nil {
		return Refuse(rbrecord.Malformed)
	}
	id := string(l.Envelope.ID)
	defer b.Serialize(id)()
	now, unlock := b.clocked()
	defer unlock()
	v, err := b.load()
	if err != nil {
		return failed(err)
	}
	s, w := v.Store, v.Witness
	// P2.
	e, slot := LookupSlot(s, w, id)
	switch slot {
	case SlotFound:
	case SlotMisfiled:
		return Refuse(rbrecord.StoreStale)
	default:
		return Refuse(rbrecord.EnvelopeUnknown)
	}
	env, _, err := ParseEnvelope(e.Envelope)
	if err != nil {
		return Refuse(rbrecord.StoreStale)
	}
	// P3.
	if !gateSigned(env.GateKey, wire, l.Signature) {
		return Refuse(rbrecord.BadSignature)
	}
	// P4.
	if code := b.verifiedGate(s, w, id, now); code != "" {
		return Refuse(code)
	}
	before, err := Summarize(id, e)
	if err != nil {
		return Refuse(rbrecord.StoreStale)
	}
	x := &launch{b: b, store: s, config: s.Config, id: id, now: now, record: l, digest: digest, body: body,
		bodyDigest: rbjson.ByteDigest(body), env: env, entry: e, before: before}
	if pack, code := b.LoadedPack(string(env.Generator.PackSHA256)); code == "" {
		x.pack, x.lifetime = pack, &pack.ResultLifetimeSeconds
	}
	return x.decide(deferred)
}

// ParseLaunch reads a render-launch/1 record strictly (section 2.1 and the
// closed schema of section 4.4) and returns it with its canonical bytes,
// signature included.
func ParseLaunch(record []byte) (*rbrecord.Launch, []byte, error) {
	rec, err := rbrecord.Decode(record)
	if err != nil {
		return nil, nil, err
	}
	l, ok := rec.(*rbrecord.Launch)
	if !ok {
		return nil, nil, fmt.Errorf("%w: not a render-launch/1 record", rbjson.ErrMalformed)
	}
	wire, err := rbjson.Canonicalize(record)
	if err != nil {
		return nil, nil, err
	}
	return l, wire, nil
}

// canonicalBody is the canonical bytes of the launch's request body: what
// admission stores and execution submits, and the preimage of its digest.
func canonicalBody(l *rbrecord.Launch) ([]byte, error) {
	raw, err := json.Marshal(l.Request.Body)
	if err != nil {
		return nil, err
	}
	return rbjson.Canonicalize(raw)
}

// gateSigned tells whether the launch's canonical bytes carry a signature
// of the envelope's gate key.
func gateSigned(g rbrecord.GateKey, wire []byte, sig rbsig.EdSignature) bool {
	pub, err := base64.StdEncoding.Strict().DecodeString(g.Public)
	if err != nil || len(pub) != ed25519.PublicKeySize {
		return false
	}
	message, err := rbjson.RecordBytes(wire)
	return err == nil && rbsig.VerifyEd25519(ed25519.PublicKey(pub), message, sig) == nil
}

// decide runs A1 and on, after authentication.
func (x *launch) decide(deferred bool) Answer {
	l, e := x.record, x.entry
	// A1.
	if string(l.Envelope.SHA256) != *e.Digest {
		evidence := rbrecord.Digest(x.digest)
		return x.stop(rbrecord.EnvelopeDigestMismatch, rbrecord.StopDetail{By: "broker", EvidenceSHA256: &evidence}, "")
	}
	// A2.
	prior, exists, err := e.Attempt(string(l.AttemptID))
	switch {
	case err != nil:
		return Refuse(rbrecord.StoreStale)
	case exists:
		return x.again(prior)
	}
	reserved, err := reservedSlots(e, x.lifetime, x.now)
	if err != nil {
		return Refuse(rbrecord.StoreStale)
	}
	if answered, done := x.room(reserved); done {
		return answered
	}
	ad, v := x.gate()
	if v != nil {
		return x.refuse(v)
	}
	return x.admit(ad, reserved, deferred)
}

// again answers A2 for an attempt id the envelope already holds.
func (x *launch) again(prior *Attempt) Answer {
	if prior.LaunchSHA256 == x.digest {
		if len(prior.Receipts) == 0 {
			a := answer("pending")
			a.Code = ptrTo(rbrecord.AttemptInFlight)
			a.EnvelopeState = ptrTo(envelopeState(x.entry))
			return a
		}
		return x.stored(rbrecord.AttemptReplay, prior.Receipts[len(prior.Receipts)-1])
	}
	key := string(x.record.AttemptID) + " " + x.digest
	if sequence, ok := x.entry.Conflicts[key]; ok {
		return x.stored(rbrecord.AttemptConflict, sequence)
	}
	conflict := &rbrecord.Conflict{AttemptID: x.record.AttemptID, OriginalLaunchSHA256: rbrecord.Digest(prior.LaunchSHA256),
		ConflictingLaunchSHA256: rbrecord.Digest(x.digest)}
	return x.stop(rbrecord.AttemptConflict, rbrecord.StopDetail{By: "broker", Conflict: conflict}, key)
}

// stored answers a stored receipt, changing nothing.
func (x *launch) stored(code rbrecord.Code, sequence int64) Answer {
	a := answer("stored")
	a.Code = &code
	a.EnvelopeState = ptrTo(envelopeState(x.entry))
	a.Returned = []int64{sequence}
	return a
}

// room finds a free general slot for the decision's receipt. Without one it
// answers, done: the terminal stop RECEIPT_CAP_REACHED, or RECEIPT_LIMIT
// after it.
func (x *launch) room(reserved int64) (Answer, bool) {
	terminal, code, err := x.b.roomFor(x.config, x.now, x.entry, reserved, false)
	switch {
	case err != nil:
		return refusedBy(err), true
	case code != "":
		return Refuse(code), true
	case terminal != nil:
		return x.commit(rbrecord.ReceiptCapReached, terminal), true
	}
	return Answer{}, false
}

// stop appends the stop receipt code with detail, in a free general slot,
// and indexes it under conflictKey when one is given.
func (x *launch) stop(code rbrecord.Code, detail rbrecord.StopDetail, conflictKey string) Answer {
	reserved, err := reservedSlots(x.entry, x.lifetime, x.now)
	if err != nil {
		return Refuse(rbrecord.StoreStale)
	}
	if answered, done := x.room(reserved); done {
		return answered
	}
	receipt, err := x.b.stopReceipt(x.config, x.now, x.entry, code, detail)
	if err != nil {
		return refusedBy(err)
	}
	if conflictKey != "" {
		x.entry.Conflicts[conflictKey] = int64(len(x.entry.Receipts))
	}
	return x.commit(code, receipt)
}

// commit writes the private entry through the three-step write, refusing a
// store entry that changed since the operation read it, and answers the
// receipts appended to it.
func (x *launch) commit(code rbrecord.Code, receipts ...json.RawMessage) Answer {
	if err := x.write(); err != nil {
		return refusedBy(err)
	}
	a := answer("receipt")
	a.Code = &code
	a.EnvelopeState = ptrTo(envelopeState(x.entry))
	a.Receipts = receipts
	return a
}

func (x *launch) write() error { return x.b.commitEntry(x.id, x.now, x.before, x.entry) }

// gate runs A3 to A10, R aside. It answers the admission, or the first
// refusal.
func (x *launch) gate() (*admission, *verdict) {
	l, env, e := x.record, x.env, x.entry
	// A3 and A4.
	if !samePrior(l.PriorReceipt, x.before.Head) {
		return nil, refusedWith(rbrecord.ReceiptSequenceGap)
	}
	if len(e.Stopped) > 0 {
		return nil, refusedWith(rbrecord.EnvelopeStopped)
	}
	shape, v := x.contradiction()
	if v != nil {
		return nil, v
	}
	d := shape.Derived
	// A6 and A7.
	if !x.fresh() {
		return nil, refusedWith(rbrecord.StaleRequest).having(d)
	}
	if !inWindow(env, x.now) {
		return nil, refusedWith(rbrecord.EnvelopeExpired).having(d)
	}
	// A8.
	key, ok := x.b.keyOnFile(x.config, env)
	if !ok {
		return nil, unsupportedWith(rbrecord.CredentialPolicy, d)
	}
	if !packInstalled(x.config, env) {
		return nil, unsupportedWith(rbrecord.PackNotInstalled, d)
	}
	ad := &admission{shape: shape, key: key}
	if env.Purpose != "qualification-trial" {
		digest, ok := x.b.Covering(x.store, env, key)
		if !ok {
			return nil, unsupportedWith(rbrecord.QualificationMissing, d)
		}
		ad.qualification = &digest
	}
	// A9.
	if code := x.intentHeld(); code != "" {
		return nil, refusedWith(code).having(d)
	}
	// A10.
	if code := x.capped(shape); code != "" {
		return nil, refusedWith(code).having(d)
	}
	return ad, nil
}

// samePrior tells whether the launch's prior receipt names the head.
func samePrior(prior *rbrecord.Head, head *Head) bool {
	if prior == nil || head == nil {
		return prior == nil && head == nil
	}
	return int64(prior.Sequence) == head.Sequence && string(prior.SHA256) == head.SHA256
}

// contradiction runs A5 and answers the body's derived shape, or the first
// contradiction.
func (x *launch) contradiction() (rbpack.Body, *verdict) {
	l, env, p := x.record, x.env, x.pack
	if l.Generator.Pack != env.Generator.Pack || l.Generator.PackSHA256 != env.Generator.PackSHA256 {
		return rbpack.Body{}, refusedWith(rbrecord.PackMismatch)
	}
	if l.Generator.Model != env.Generator.Model {
		return rbpack.Body{}, refusedWith(rbrecord.ModelNotAllowed)
	}
	if p == nil {
		// The registered pack is no longer loaded: nothing it rules can
		// be judged, so the launch is unsupported.
		return rbpack.Body{}, &verdict{code: rbrecord.PackNotInstalled, status: "unsupported"}
	}
	if l.Operation.Kind != p.Operation {
		return rbpack.Body{}, refusedWith(rbrecord.OperationMismatch)
	}
	if string(l.Request.SHA256) != x.bodyDigest {
		return rbpack.Body{}, refusedWith(rbrecord.RequestDigestMismatch)
	}
	host := l.Endpoint.Origin[len("https://"):]
	if !slices.Contains(env.Hosts.Submit, host) || !slices.Contains(env.Hosts.Poll, host) || l.Endpoint.Path != p.SubmitPath {
		return rbpack.Body{}, refusedWith(rbrecord.HostNotAllowed)
	}
	shape, err := p.Rules.CheckBody(l.Request.Body)
	switch {
	case errors.Is(err, rbpack.ErrBodyField):
		return rbpack.Body{}, refusedWith(rbrecord.BodyFieldNotAllowed)
	case err != nil:
		return rbpack.Body{}, refusedWith(rbrecord.BodyInvalid)
	}
	bounds := env.Bounds
	switch {
	case shape.Images > int64(bounds.MaxImagesPerCall):
		return rbpack.Body{}, refusedWith(rbrecord.BoundImages)
	case shape.Tier > int64(bounds.MaxMPTier):
		return rbpack.Body{}, refusedWith(rbrecord.BoundSize)
	case shape.References > int64(bounds.MaxReferenceImages):
		return rbpack.Body{}, refusedWith(rbrecord.BoundReferences)
	case !slices.Contains(bounds.OutputFormats, shape.Format):
		return rbpack.Body{}, refusedWith(rbrecord.BoundFormat)
	}
	d := shape.Derived
	allowed := make([]string, 0, len(bounds.OutputFormats))
	for _, f := range bounds.OutputFormats {
		allowed = append(allowed, p.MediaTypes[f])
	}
	if int64(len(l.OutputSlots)) != shape.Images || slices.ContainsFunc(l.OutputSlots, func(s rbrecord.OutputSlot) bool {
		return !within(s.MediaTypes, allowed)
	}) {
		return rbpack.Body{}, refusedWith(rbrecord.OutputSlotsMismatch).having(d)
	}
	switch {
	case l.Declared.Unit != env.Unit:
		return rbpack.Body{}, refusedWith(rbrecord.UnitMismatch).having(d)
	case d > int64(env.Caps.PerCallUnits):
		return rbpack.Body{}, refusedWith(rbrecord.CapPerCall).having(d)
	case int64(l.Declared.WorstCaseUnits) < d:
		return rbpack.Body{}, refusedWith(rbrecord.DeclaredBelowDerived).having(d)
	}
	return shape, nil
}

// fresh checks A6: now - freshness <= issued_at <= now + future skew.
func (x *launch) fresh() bool {
	issued, err1 := ParseTime(string(x.record.IssuedAt))
	now, err2 := ParseTime(x.now)
	if err1 != nil || err2 != nil {
		return false
	}
	skew := int64(now.Sub(issued) / time.Second)
	limits := x.config.Limits
	return skew <= limits.LaunchFreshnessSeconds && skew >= -limits.FutureSkewSeconds
}

// intentHeld checks A9 from the attempts themselves, not from the intent
// index: an attempt of the intent that is not terminal holds it open, and
// one closed by reconciliation without repeat_intent closes it. An attempt
// refused before admission never held it.
func (x *launch) intentHeld() rbrecord.Code {
	open, closed := false, false
	for _, c := range x.entry.Attempts {
		a := c.Value
		if a.IntentID != string(x.record.IntentID) || a.Phase == PhaseRefusedPre {
			continue
		}
		switch {
		case !slices.Contains(terminalPhases, a.Phase):
			open = true
		case a.Phase == PhaseReconciled && !a.RepeatIntent:
			closed = true
		}
	}
	switch {
	case open:
		return rbrecord.IntentOpen
	case closed:
		return rbrecord.IntentClosed
	}
	return ""
}

// capped checks A10: calls + 1 <= max_calls, reserved_open + settled +
// derived <= aggregate_units, and the output byte budget holds the
// reservation of images x the pack's maximum output bytes. A qualification
// trial is held to the operator's current trial caps as well, which
// registration already held it to.
func (x *launch) capped(shape rbpack.Body) rbrecord.Code {
	env, e, limits := x.env, x.entry, x.config.Limits
	maxCalls, aggregate := int64(env.Caps.MaxCalls), int64(env.Caps.AggregateUnits)
	if env.Purpose == "qualification-trial" {
		maxCalls, aggregate = min(maxCalls, limits.TrialMaxCalls), min(aggregate, limits.TrialMaxUnits)
	}
	c := e.Counters
	switch {
	case int64(c.Calls)+1 > maxCalls:
		return rbrecord.CapCalls
	case int64(c.ReservedOpen)+int64(c.Settled)+shape.Derived > aggregate:
		return rbrecord.CapAggregate
	}
	if _, ok := x.outputBytes(shape); !ok {
		return rbrecord.OutputBudget
	}
	return ""
}

// outputBytes is the output budget used once the launch's reservation is
// counted, and whether the budget holds it.
func (x *launch) outputBytes(shape rbpack.Body) (int64, bool) {
	used, per := x.entry.OutputBytes, x.pack.MaxOutputBytes
	if shape.Images < 0 || per < 0 || (shape.Images > 0 && per > (math.MaxInt64-used)/shape.Images) {
		return 0, false
	}
	total := used + shape.Images*per
	return total, total <= x.config.Limits.OutputBytesPerEnvelope
}

// attempt is the launch's attempt as the launch names it, before any
// decision: its identity, digests, packs, model, slots, declared units,
// origin and canonical body, with nothing reserved, sent or recorded.
func (x *launch) attempt() *Attempt {
	l := x.record
	slots := make([]string, 0, len(l.OutputSlots))
	types := make(map[string][]string, len(l.OutputSlots))
	for _, s := range l.OutputSlots {
		slots = append(slots, string(s.Slot))
		types[string(s.Slot)] = slices.Clone(s.MediaTypes)
	}
	return &Attempt{
		AttemptID: string(l.AttemptID), IntentID: string(l.IntentID), LaunchSHA256: x.digest,
		Request: rbrecord.ReceiptRequest{SHA256: rbrecord.Digest(x.bodyDigest), DeclaredSHA256: l.Request.SHA256,
			LaunchSHA256: rbrecord.Digest(x.digest)},
		Packs: rbrecord.ReceiptPacks{Generator: rbrecord.PackRef{Name: l.Generator.Pack, SHA256: l.Generator.PackSHA256},
			Medium: l.Medium},
		Model: l.Generator.Model, Slots: slots, SlotTypes: types, Declared: int64(l.Declared.WorstCaseUnits),
		Origin: l.Endpoint.Origin, BodyB64: base64.StdEncoding.EncodeToString(x.body),
		ResultURLs: []string{}, Readings: []rbpack.Reading{}, Outputs: map[string]StoredOutput{}, Receipts: []int64{},
	}
}

// refuse answers a refusal of A3 to A10 with a signed attempt receipt. The
// attempt is recorded as refused before admission: it reserves nothing,
// holds no slot and never joins its intent. Its derived units are 0 when the
// refusal came before the body was derived; its receipt then says null. A
// contradiction that stops an open envelope takes no decision; every other
// refusal is a decision under R.
func (x *launch) refuse(v *verdict) Answer {
	e := x.entry
	stops := contradictions[v.code]
	if !stops || len(e.Stopped) > 0 {
		bucket, code := decide(e.Bucket.Value, int64(len(e.Receipts)), x.config.Limits, x.now)
		if code != "" {
			return Refuse(code)
		}
		e.Bucket = Valid(bucket)
	}
	a := x.attempt()
	a.Phase = PhaseRefusedPre
	if v.derived != nil {
		a.Derived = *v.derived
	}
	receipt, err := x.b.appendReceipt(x.config, x.now, e, x.refusalReceipt(v))
	if err != nil {
		return refusedBy(err)
	}
	a.Receipts, a.Rev = []int64{int64(len(e.Receipts))}, 1
	e.Attempts[a.AttemptID] = Valid(*a)
	return x.commit(v.code, receipt)
}

// refusalReceipt is the attempt receipt of a refusal before admission:
// nothing was sent, reserved or settled, so it has no provider, no usage, no
// terms and no key label.
func (x *launch) refusalReceipt(v *verdict) rbrecord.Receipt {
	l := x.record
	a := x.attempt()
	slots := make([]rbrecord.Identifier, 0, len(l.OutputSlots))
	for _, s := range l.OutputSlots {
		slots = append(slots, s.Slot)
	}
	var derived *rbrecord.Count
	if v.derived != nil {
		derived = ptrTo(rbrecord.Count(*v.derived))
	}
	return rbrecord.Receipt{
		Kind: "attempt", AttemptID: &l.AttemptID, IntentID: &l.IntentID, Request: &a.Request, Packs: &a.Packs,
		Model: &a.Model, OutputSlots: slots, Status: &v.status, Code: &v.code,
		Units: &rbrecord.Units{Unit: x.env.Unit, Declared: rbrecord.Count(a.Declared), Derived: derived},
		Usage: rbrecord.Usage{Source: "none"},
	}
}

// admit runs R and T-admit for a launch A3 to A10 accept.
func (x *launch) admit(ad *admission, reserved int64, deferred bool) Answer {
	e, env, shape := x.entry, x.env, ad.shape
	bucket, code := decide(e.Bucket.Value, int64(len(e.Receipts)), x.config.Limits, x.now)
	if code != "" {
		return Refuse(code)
	}
	if !admissionFits(e, x.config.Limits, reserved) {
		return Refuse(rbrecord.ReceiptLimit)
	}
	outputBytes, ok := x.outputBytes(shape)
	if !ok {
		return Refuse(rbrecord.StoreStale) // unreachable: A10 held the budget
	}
	a := x.attempt()
	a.Derived, a.Reserved, a.Called = shape.Derived, shape.Derived, true
	a.Shape = Shape{Images: shape.Images, Width: shape.Width, Height: shape.Height, Tier: shape.Tier,
		Derived: shape.Derived, References: shape.References, Format: shape.Format}
	a.Qualification = ad.qualification
	a.Snapshot = Snapshot{KeyLabel: string(env.Credential.Label), Terms: rbrecord.ReceiptTerms{URL: ad.key.Terms.URL,
		PlanTier: ad.key.Terms.PlanTier, Source: "owner-declared", DeclaredOn: rbrecord.Date(ad.key.Terms.DeclaredOn)}}
	a.Epoch = ptrTo(x.b.Generation())
	a.Phase, a.SlotsLeft = PhaseAdmitted, admissionSlots

	e.Bucket = Valid(bucket)
	e.Attempts[a.AttemptID] = Valid(*a)
	e.Intents[a.IntentID] = append(e.Intents[a.IntentID], a.AttemptID)
	e.Counters.Calls++
	e.Counters.ReservedOpen += rbrecord.Count(shape.Derived)
	e.OutputBytes = outputBytes
	if err := x.write(); err != nil {
		return refusedBy(err)
	}
	clock := x.b.keepWallClock(x.id, a.AttemptID, int64(x.record.Operation.WallClockSeconds))
	if !deferred {
		before, err := Summarize(x.id, e)
		if err != nil {
			return refusedBy(err)
		}
		sent := x.b.sendAttempt(x.store, x.id, e, before, env, a, clock)
		if sent.Code != nil && *sent.Code == rbrecord.ClockRollback {
			sent.Kind = "admitted"
			sent.EnvelopeState = ptrTo(envelopeState(e))
		}
		return sent
	}
	answered := answer("admitted")
	answered.EnvelopeState = ptrTo(envelopeState(e))
	return answered
}
