package rbstate

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"time"

	"ataniq/internal/renderbroker/rbjson"
	"ataniq/internal/renderbroker/rbrecord"
	"ataniq/internal/renderbroker/rbsig"
)

// Registration (formats.md section 5) under the owner rulings on the
// accepting pin and on re-registration. The broker checks a
// render-envelope/1 record in this order, every failure an unsigned error
// except the conflict of step 4:
//  1. the schema (MALFORMED);
//  2. decided from the witness first: a retired id answers RETIRED and a
//     fenced id (witnessed, with no store entry) QUARANTINED, so the witness
//     entry is never overwritten (vectors 68, 71b); a misfiled store slot
//     answers STORE_STALE (vector 69). A new id, neither stored nor
//     witnessed, needs the policy to equal the witnessed one before any
//     signature check, so an unwitnessed pin never judges it (STORE_STALE,
//     vector 72b). Then the owner signature in namespace render-envelope
//     (OWNER_*): under the pin that accepted the stored entry for an
//     existing id, whatever the current pin (vector 71), and under the
//     current pin for a new id;
//  3. the clock is not behind the witnessed floor (CLOCK_ROLLBACK);
//  4. for an existing id: quarantined or pending a release, QUARANTINED;
//     a store entry or policy that disagrees with the witness, STORE_STALE
//     (vector r11); the same digest, a fresh acknowledgement with the
//     current head that changes nothing; another digest, a stop receipt
//     REGISTRATION_CONFLICT appended to the existing ledger, or, for an
//     exact retransmission of a conflicting record whose stop is still
//     unresolved, that stop, appending nothing (vector 72d);
//  5. the policy equals the witnessed policy (STORE_STALE);
//  6. broker_key_id is this instance (BROKER_MISMATCH);
//  7. gate_key.key_id is the fingerprint of gate_key.public
//     (GATE_KEY_MISMATCH);
//  8. the signed prepaid declaration: declared, no automatic top-up
//     (PREPAID_POLICY);
//  9. the key on file: under exactly the label (CREDENTIAL_LABEL_UNKNOWN),
//     of kind api-key (CREDENTIAL_KIND), prepaid with automatic top-up off
//     (CREDENTIAL_POLICY);
//  10. the pack installed under that digest (PACK_NOT_INSTALLED) and
//     supported (PACK_UNSUPPORTED);
//  11. the envelope within the pack: model, operation, unit, bounds and
//     hosts (ENVELOPE_EXCEEDS_PACK);
//  12. an ordinary envelope needs a stored qualification that verifies
//     under the current configuration, names this pack digest and model,
//     lists every fact, covers each host list and carries the terms URL
//     and plan tier of the key on file (PACK_NOT_QUALIFIED); a
//     qualification trial needs none, within the trial caps (TRIAL_CAP);
//  13. the lifetime: 0 < expires_at - not_before <= the configured
//     maximum, and now before expires_at (ENVELOPE_LIFETIME);
//  14. for a successor, the checks of section 7.5, which a later row
//     builds: until then a successor answers NotImplemented.
//
// A new envelope is filed through the three-step write: its store entry is
// bound to the current owner pin, which verifies it and its owner records
// forever after, and its witness entry is created. The answer is a signed
// render-registration/1.

// envelopeNamespace is the fixed SSHSIG namespace of render-envelope/1.
const envelopeNamespace = "render-envelope"

// qualificationFacts are the facts an ordinary envelope's qualification
// lists, every one of them (section 4.2).
var qualificationFacts = []string{"model-id", "request-schema", "billing-rule", "references-billing", "tiers",
	"response-mapping", "zero-charge-outcomes", "recovery-non-billable", "origins"}

const (
	stateOpen    = "open"
	stateStopped = "stopped"
)

// Register registers an envelope (section 5).
func (b *Broker) Register(record []byte) Answer {
	end, down := b.begin()
	if down != nil {
		return *down
	}
	defer end()
	env, wire, err := ParseEnvelope(record)
	if err != nil {
		return Refuse(rbrecord.Malformed)
	}
	digest, err := rbjson.RecordDigest(wire)
	if err != nil {
		return Refuse(rbrecord.Malformed)
	}
	message, err := rbjson.RecordBytes(wire)
	if err != nil {
		return Refuse(rbrecord.Malformed)
	}
	id := string(env.ID)
	defer b.Serialize(id)()
	now := b.now()
	v, err := b.load()
	if err != nil {
		return failed(err)
	}
	s, w := v.Store, v.Witness

	// Step 2: the witness first, then the owner signature.
	we := w.Envelopes[id]
	if we != nil && we.Retired != nil {
		return Refuse(rbrecord.Retired)
	}
	e, slot := LookupSlot(s, w, id)
	pin := s.Config.OwnerPin
	switch slot {
	case SlotFenced:
		return Refuse(rbrecord.Quarantined)
	case SlotMisfiled:
		return Refuse(rbrecord.StoreStale)
	case SlotFound:
		pin = e.OwnerPin
	case SlotUnknown:
		if !PolicyAgrees(s, w) {
			return Refuse(rbrecord.StoreStale)
		}
	}
	if err := rbsig.VerifySSHSIG(pin, envelopeNamespace, message, env.Signature); err != nil {
		return Refuse(ownerCode(err))
	}
	// Step 3.
	if Behind(w, now) {
		return Refuse(rbrecord.ClockRollback)
	}
	if slot == SlotFound {
		return b.reregister(s, w, id, env, digest, now)
	}

	// Step 5 held at step 2 for a new id. Steps 6 to 13.
	if code := b.admissible(s, env, now); code != "" {
		return Refuse(code)
	}
	// Step 14.
	if env.Predecessor != nil {
		return notImplemented("register: successor checks (section 7.5)")
	}

	entry := newEntry(wire, digest, s.Config, now)
	ack, err := b.registration(env, digest, entry, nil, now)
	if err != nil {
		return failed(err)
	}
	err = b.CommitEnvelope(id, now, func(s *StoreDoc, w *WitnessDoc) error {
		// Registration never overwrites an entry in either domain. The
		// envelope's lock and the policy lock keep both as they were
		// read; this only refuses a write that would.
		if s.Envelopes[id] != nil || w.Envelopes[id] != nil {
			return refusal(rbrecord.StoreStale)
		}
		s.Envelopes[id] = entry
		return nil
	})
	if err != nil {
		return refusedBy(err)
	}
	a := answer("ack")
	a.Ack = ack
	a.EnvelopeState = ptrTo(stateOpen)
	return a
}

// reregister decides step 4 for an id the store holds, after its owner
// signature verified under the accepting pin and the clock check.
func (b *Broker) reregister(s *StoreDoc, w *WitnessDoc, id string, env *rbrecord.Envelope, digest, now string) Answer {
	if we := w.Envelopes[id]; we != nil && (we.Quarantine != nil || we.PendingRelease != nil) {
		return Refuse(rbrecord.Quarantined)
	}
	if EnvelopeAgrees(s, w, id) != nil || !PolicyAgrees(s, w) {
		return Refuse(rbrecord.StoreStale)
	}
	e := s.Envelopes[id]
	head, err := ReceiptHead(e.Receipts)
	if err != nil {
		return Refuse(rbrecord.StoreStale)
	}
	if *e.Digest == digest {
		ack, err := b.registration(env, digest, e, head, now)
		if err != nil {
			return failed(err)
		}
		a := answer("ack")
		a.Ack = ack
		a.EnvelopeState = ptrTo(envelopeState(e))
		return a
	}
	if sequence, ok := conflictStop(e, digest); ok {
		a := answer("stored")
		a.EnvelopeState = ptrTo(stateStopped)
		a.Returned = []int64{sequence}
		return a
	}
	if e.Terminal {
		return Refuse(rbrecord.ReceiptLimit)
	}
	if !generalSlot(e, s.Config.Limits) {
		return notImplemented("register: the terminal stop at a full ledger (section 9)")
	}
	receipt, err := b.conflictReceipt(s.Config.Version, id, e, head, digest, now)
	if err != nil {
		return failed(err)
	}
	err = b.CommitEnvelope(id, now, func(s *StoreDoc, _ *WitnessDoc) error {
		e := s.Envelopes[id]
		if e == nil {
			return refusal(rbrecord.StoreStale)
		}
		current, err := ReceiptHead(e.Receipts)
		if err != nil || !sameHead(current, head) {
			return refusal(rbrecord.StoreStale)
		}
		e.Receipts = append(e.Receipts, receipt)
		e.Stopped = append(e.Stopped, Stop{Code: string(rbrecord.RegistrationConflict), Sequence: nextSequence(head), By: "broker"})
		return nil
	})
	if err != nil {
		return refusedBy(err)
	}
	a := answer("receipt")
	code := rbrecord.RegistrationConflict
	a.Code = &code
	a.EnvelopeState = ptrTo(stateStopped)
	a.Receipts = []json.RawMessage{receipt}
	return a
}

// admissible runs registration steps 6 to 13 on a new envelope under the
// store's configuration and qualifications, whose policy agrees with the
// witness, at time now. It answers the first failing code, or "" when the
// envelope may be registered.
func (b *Broker) admissible(s *StoreDoc, env *rbrecord.Envelope, now string) rbrecord.Code {
	config := s.Config
	if b.deps.Signer == nil || env.BrokerKeyID != b.deps.Signer.KeyID() {
		return rbrecord.BrokerMismatch
	}
	if !gateKeyMatches(env.GateKey) {
		return rbrecord.GateKeyMismatch
	}
	if prepaid := env.Credential.Prepaid; !prepaid.Declared || prepaid.AutoTopUp {
		return rbrecord.PrepaidPolicy
	}
	key, ok := config.KeyEntries[string(env.Credential.Label)]
	switch {
	case !ok:
		return rbrecord.CredentialLabelUnknown
	case key.Kind != "api-key":
		return rbrecord.CredentialKind
	case !key.Prepaid || key.AutoTopUp:
		return rbrecord.CredentialPolicy
	}
	pack, code := b.InstalledPack(config, string(env.Generator.Pack), string(env.Generator.PackSHA256))
	if code != "" {
		return code
	}
	if !withinPack(env, pack) {
		return rbrecord.EnvelopeExceedsPack
	}
	switch env.Purpose {
	case "qualification-trial":
		if int64(env.Caps.AggregateUnits) > config.Limits.TrialMaxUnits || int64(env.Caps.MaxCalls) > config.Limits.TrialMaxCalls {
			return rbrecord.TrialCap
		}
	default:
		if !b.qualified(s, env, key) {
			return rbrecord.PackNotQualified
		}
	}
	if !lifetimeHolds(env, config.Limits, now) {
		return rbrecord.EnvelopeLifetime
	}
	return ""
}

// ParseEnvelope reads a render-envelope/1 record strictly (section 2.1 and
// the closed schema of section 4.1) and returns it with its canonical
// bytes, signature included.
func ParseEnvelope(record []byte) (*rbrecord.Envelope, []byte, error) {
	rec, err := rbrecord.Decode(record)
	if err != nil {
		return nil, nil, err
	}
	env, ok := rec.(*rbrecord.Envelope)
	if !ok {
		return nil, nil, fmt.Errorf("%w: not a render-envelope/1 record", rbjson.ErrMalformed)
	}
	wire, err := rbjson.Canonicalize(record)
	if err != nil {
		return nil, nil, err
	}
	return env, wire, nil
}

// gateKeyMatches tells whether the gate key's key_id is the OpenSSH SHA256
// fingerprint of its public key.
func gateKeyMatches(g rbrecord.GateKey) bool {
	pub, err := base64.StdEncoding.Strict().DecodeString(g.Public)
	if err != nil {
		return false
	}
	id, err := rbsig.KeyID(ed25519.PublicKey(pub))
	return err == nil && id == g.KeyID
}

// withinPack tells whether the envelope lies within the pack: its model,
// operation, enforced unit, bounds and hosts (submit and poll within the
// service hosts, download within the download hosts).
func withinPack(env *rbrecord.Envelope, p *Pack) bool {
	bounds := env.Bounds
	return slices.Contains(p.Models, env.Generator.Model) && env.Generator.Operation == p.Operation &&
		env.Unit == p.Unit && int64(bounds.MaxImagesPerCall) <= p.MaxPerRequest &&
		int64(bounds.MaxMPTier) <= p.MaxMPTier && int64(bounds.MaxReferenceImages) <= p.MaxReferences &&
		within(bounds.OutputFormats, p.OutputFormats) && within(env.Hosts.Submit, p.Hosts) &&
		within(env.Hosts.Poll, p.Hosts) && within(env.Hosts.Download, p.DownloadHosts)
}

// qualified tells whether a stored qualification record qualifies an
// ordinary envelope (Covering).
func (b *Broker) qualified(s *StoreDoc, env *rbrecord.Envelope, key KeyEntry) bool {
	_, ok := b.Covering(s, env, key)
	return ok
}

// Covering returns the digest of the first stored qualification record, in
// digest order, that qualifies an ordinary envelope under the key entry: it
// verifies under the store's configuration (stored records are re-verified
// at every use), names the envelope's pack digest and model, lists every
// fact, covers each of its host lists, and carries the terms URL and plan
// tier of the key entry. Registration and admission decide by it.
func (b *Broker) Covering(s *StoreDoc, env *rbrecord.Envelope, key KeyEntry) (string, bool) {
	for _, digest := range slices.Sorted(maps.Keys(s.Qualifications)) {
		q, wire, err := ParseQualification(s.Qualifications[digest])
		if err != nil || b.VerifyQualification(s.Config, q, wire) != "" {
			continue
		}
		if covers(q, env, key) {
			return digest, true
		}
	}
	return "", false
}

// covers tells whether a qualification record covers an ordinary envelope
// under the key entry: it names the envelope's pack digest and model, lists
// every fact, covers each of its host lists, and carries the terms URL and
// plan tier of the key entry. Admission and the send-time recheck read it
// after verifying the record.
func covers(q *rbrecord.Qualify, env *rbrecord.Envelope, key KeyEntry) bool {
	return q.Pack.SHA256 == env.Generator.PackSHA256 && q.Model == env.Generator.Model &&
		within(qualificationFacts, q.Facts) && within(env.Hosts.Submit, q.Origins.Submit) &&
		within(env.Hosts.Poll, q.Origins.Poll) && within(env.Hosts.Download, q.Origins.Download) &&
		q.Terms.URL == key.Terms.URL && q.Terms.PlanTier == key.Terms.PlanTier
}

// lifetimeHolds checks step 13: 0 < expires_at - not_before <= the
// configured maximum lifetime, and now before expires_at.
func lifetimeHolds(env *rbrecord.Envelope, limits Limits, now string) bool {
	notBefore, err1 := ParseTime(string(env.NotBefore))
	expires, err2 := ParseTime(string(env.ExpiresAt))
	at, err3 := ParseTime(now)
	if err1 != nil || err2 != nil || err3 != nil {
		return false
	}
	life := expires.Sub(notBefore)
	return life > 0 && life <= time.Duration(limits.MaxEnvelopeLifetimeSeconds)*time.Second && at.Before(expires)
}

// newEntry is the store entry of a newly registered envelope: its canonical
// signed record and digest, bound to the owner pin that accepts it, with an
// empty ledger and meter and a full decision bucket as of now.
func newEntry(wire []byte, digest string, config Config, now string) *Entry {
	return &Entry{
		Envelope: json.RawMessage(wire), OwnerPin: config.OwnerPin, Digest: ptrTo(digest), RegisteredAt: now,
		Receipts: []json.RawMessage{}, Stopped: []Stop{}, StopNotices: map[string]int64{},
		OwnerRecords: map[string]json.RawMessage{}, Reconciles: map[string]Checked[int64]{},
		ReleasePlans: map[string]Plan{}, Conflicts: map[string]int64{}, Intents: map[string][]string{},
		Bucket:   Valid(Bucket{Time: now, Tokens: config.Limits.DecisionBurst}),
		Attempts: map[string]Checked[Attempt]{},
	}
}

// registration signs the render-registration/1 acknowledgement (section
// 4.3) of the envelope filed as e: the owner pin that accepted it, its pack,
// the current head, its state, its first registration time and now.
func (b *Broker) registration(env *rbrecord.Envelope, digest string, e *Entry, head *Head, now string) (json.RawMessage, error) {
	r := rbrecord.Registration{
		Envelope:      rbrecord.EnvelopeRef{ID: env.ID, SHA256: rbrecord.Digest(digest)},
		Owner:         e.OwnerPin,
		Pack:          rbrecord.PackRef{Name: env.Generator.Pack, SHA256: env.Generator.PackSHA256},
		Head:          recordHead(head),
		EnvelopeState: rbrecord.EnvelopeState(envelopeState(e)),
		RegisteredAt:  rbrecord.Timestamp(e.RegisteredAt),
		Time:          rbrecord.Timestamp(now),
	}
	wire, err := rbrecord.NewRegistration(b.deps.Signer, r)
	if err != nil {
		return nil, fmt.Errorf("rbstate: sign registration: %w", err)
	}
	return wire, nil
}

// conflictReceipt signs the stop receipt REGISTRATION_CONFLICT that a record
// with another digest appends to the ledger of e after head. Its evidence is
// the conflicting record's digest, which identifies a retransmission.
func (b *Broker) conflictReceipt(version, id string, e *Entry, head *Head, digest, now string) (json.RawMessage, error) {
	code := rbrecord.RegistrationConflict
	var previous *rbrecord.Digest
	if head != nil {
		previous = ptrTo(rbrecord.Digest(head.SHA256))
	}
	r := rbrecord.Receipt{
		Kind:           "stop",
		Envelope:       rbrecord.EnvelopeRef{ID: rbrecord.Identifier(id), SHA256: rbrecord.Digest(*e.Digest)},
		Sequence:       rbrecord.Positive(nextSequence(head)),
		PreviousSHA256: previous,
		OutputSlots:    []rbrecord.Identifier{},
		Code:           &code,
		StopDetail:     &rbrecord.StopDetail{By: "broker", Code: code, EvidenceSHA256: ptrTo(rbrecord.Digest(digest))},
		EnvelopeState:  stateStopped,
		Usage:          rbrecord.Usage{Source: "none", Readings: []rbrecord.Reading{}},
		Cumulative:     e.Counters,
		Outputs:        []rbrecord.PublishedOutput{},
		Time:           rbrecord.Timestamp(now),
	}
	wire, err := rbrecord.NewReceipt(b.deps.Signer, version, r)
	if err != nil {
		return nil, fmt.Errorf("rbstate: sign registration conflict: %w", err)
	}
	return wire, nil
}

// conflictStop finds an unresolved REGISTRATION_CONFLICT stop whose signed
// receipt names the record digest as its evidence: an exact retransmission
// of the conflicting record returns it and appends nothing.
func conflictStop(e *Entry, digest string) (int64, bool) {
	for _, stop := range e.Stopped {
		if stop.Code != string(rbrecord.RegistrationConflict) || stop.Sequence < 1 || stop.Sequence > int64(len(e.Receipts)) {
			continue
		}
		o, err := rbjson.Parse(e.Receipts[stop.Sequence-1])
		if err != nil {
			continue
		}
		detail, _ := o["stop_detail"].(map[string]any)
		if o["sequence"] == stop.Sequence && detail["code"] == stop.Code && detail["evidence_sha256"] == digest {
			return stop.Sequence, true
		}
	}
	return 0, false
}

// generalSlot tells whether the ledger has a free general slot beyond the
// receipt invariant of section 9: receipts + reserved completion slots +
// tail <= cap, the tail being the terminal stop and the owner slot. It
// counts every reserved slot, an expired publication's included, so it
// never finds a slot the invariant does not leave.
func generalSlot(e *Entry, limits Limits) bool {
	used := int64(len(e.Receipts)) + 1 // the terminal stop
	if !e.OwnerSlotUsed {
		used++
	}
	for _, a := range e.Attempts {
		if !a.OK() {
			return false
		}
		used += a.Value.SlotsLeft
	}
	return used+1 <= limits.MaxReceiptsPerEnvelope
}

// envelopeState is open with no unresolved stop and stopped otherwise.
func envelopeState(e *Entry) string {
	if len(e.Stopped) > 0 {
		return stateStopped
	}
	return stateOpen
}

func nextSequence(head *Head) int64 {
	if head == nil {
		return 1
	}
	return head.Sequence + 1
}

func sameHead(a, b *Head) bool { return equalPtr(a, b) }

func recordHead(h *Head) *rbrecord.Head {
	if h == nil {
		return nil
	}
	return &rbrecord.Head{Sequence: rbrecord.Positive(h.Sequence), SHA256: rbrecord.Digest(h.SHA256)}
}

func ptrTo[T any](v T) *T { return &v }
