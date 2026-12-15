package rbstate

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"

	"ataniq/internal/renderbroker/rbjson"
	"ataniq/internal/renderbroker/rbpack"
	"ataniq/internal/renderbroker/rbrecord"
)

// The owner release of formats.md section 7.4 (render-release/1, section
// 4.6): the only way a quarantined envelope leaves quarantine. A release is
// one transaction. It reads the live store once, plans on a private copy of
// the entry, and changes the store and the witness only at its commit.
// Every refusal is an unsigned error that leaves both domains byte-identical.
//
// The broker checks the record in this order:
//  1. the schema (MALFORMED);
//  2. the owner record checks of every owner request (ownerRequest): the
//     store slot (ENVELOPE_UNKNOWN; a misfiled slot STORE_STALE), the owner
//     SSHSIG in namespace render-release under the pin that accepted the
//     envelope (OWNER_*), the witness binds no successor (RETIRED) and the
//     clock is not behind the witnessed floor (CLOCK_ROLLBACK); then the
//     policy equals the witness (STORE_STALE) and, last, the record's
//     envelope binding (ENVELOPE_DIGEST_MISMATCH; RELEASE_STALE when damage
//     removed the store's digest, which leaves nothing to bind to);
//  3. replay: an identical record whose plan digest the witness's current
//     summary holds, on an envelope the witness does not quarantine. It
//     needs the store to equal the witness and to pass full verification,
//     and returns the release receipt the stored plan names (stored).
//     Anything else is RELEASE_STALE. It never runs recovery and never
//     touches live work started after the release (vector 59l);
//  4. stage 1: the witness quarantines the envelope
//     (RELEASE_NOT_QUARANTINED) and holds no pending release
//     (RELEASE_PENDING); full verification against the witnessed summary
//     (RELEASE_STALE); head names the store's head, which full verification
//     found to be the witnessed head, with the witnessed meter equal to the
//     one recomputed from the durable records (RELEASE_STALE, vectors 60e,
//     60g); counters equal that recomputed meter
//     (RELEASE_COUNTERS_MISMATCH);
//  5. stage 2: the obligations are captured once (obligations), and the
//     release plans on a private copy of the entry: the repaired counters
//     and stop set, the terminal stop the owner-slot rule requires, the
//     release receipt OWNER_RELEASED in the owner record's slot, and the
//     captured recovery receipts of section 7.3 (recoverAttempt). Each
//     planned receipt is signed with the repaired meter and the stops in
//     force at its own sequence (vector 59f). A required receipt without a
//     slot is RECEIPT_LIMIT (vector 59g); any other failure, the planned
//     final state failing full verification included, is RELEASE_STALE
//     (vector 59s);
//  6. stage 3, the commit in two phases (commitRelease): the witness records
//     the pending release with the quarantine still in force and raises its
//     clock floor; the store commits the candidate, its plan and its cleared
//     quarantine copy; the witness records the final state and clears the
//     quarantine. Each step is a crash boundary.
//
// The pending release holds the frozen state (the live entry as the release
// read it) and the planned final state (ReleaseStateOf), so a startup can
// tell a release that completed from one that never reached the store.

// Release applies render-release/1 (section 7.4).
func (b *Broker) Release(record []byte) (result Answer) {
	end, down := b.begin()
	if down != nil {
		return *down
	}
	defer end(&result)
	r, wire, err := ParseRelease(record)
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
	e, code := b.releaseRequest(s, w, id, r, wire, now)
	if code != "" {
		return Refuse(code)
	}
	x := &release{b: b, config: s.Config, id: id, now: now, record: r, wire: wire, digest: digest, e: e,
		we: w.Envelopes[id]}
	if x.we != nil && x.we.Quarantine == nil && x.we.Current != nil {
		if _, ok := x.we.Current.Plans[digest]; ok {
			return x.replay(s, w)
		}
	}
	return x.apply()
}

// ParseRelease reads a render-release/1 record strictly (section 2.1 and the
// closed schema of section 4.6) and returns it with its canonical bytes,
// signature included.
func ParseRelease(record []byte) (*rbrecord.Release, []byte, error) {
	rec, err := rbrecord.Decode(record)
	if err != nil {
		return nil, nil, err
	}
	r, ok := rec.(*rbrecord.Release)
	if !ok {
		return nil, nil, fmt.Errorf("%w: not a render-release/1 record", rbjson.ErrMalformed)
	}
	wire, err := rbjson.Canonicalize(record)
	if err != nil {
		return nil, nil, err
	}
	return r, wire, nil
}

// releaseRequest runs check 2 in the order of stage 1, point 1: the checks
// of every owner request, then the policy, then the envelope binding. It
// answers the entry, or the first failing code.
func (b *Broker) releaseRequest(s *StoreDoc, w *WitnessDoc, id string, r *rbrecord.Release, wire []byte, now string) (*Entry, rbrecord.Code) {
	e, code := b.ownerRequest(s, w, id, string(r.Envelope.SHA256), wire, r.Signature, releaseNamespace, now)
	switch code {
	case "":
		if !PolicyAgrees(s, w) {
			return nil, rbrecord.StoreStale
		}
		return e, ""
	case rbrecord.EnvelopeDigestMismatch:
		// ownerRequest checks the binding before the clock; a release
		// checks the clock and the policy first.
		switch e, _ = LookupSlot(s, w, id); {
		case Behind(w, now):
			return nil, rbrecord.ClockRollback
		case !PolicyAgrees(s, w):
			return nil, rbrecord.StoreStale
		case e == nil || e.Digest == nil:
			return nil, rbrecord.ReleaseStale
		}
	}
	return nil, code
}

// release is one release decision on the live entry e, whose witness entry
// is we.
type release struct {
	b      *Broker
	config Config
	id     string
	now    string
	record *rbrecord.Release
	wire   []byte // the record's canonical bytes, signature included
	digest string // its record digest
	e      *Entry
	we     *WitnessEntry
}

// replay answers an identical release the witness records as committed: the
// release receipt its stored plan names, appending nothing.
func (x *release) replay(s *StoreDoc, w *WitnessDoc) Answer {
	e := x.e
	plan, ok := e.ReleasePlans[x.digest]
	if _, indexed := e.Reconciles[x.digest]; !indexed || !ok || EnvelopeAgrees(s, w, x.id) != nil ||
		x.b.verifyAndRemember(x.id, e, x.we.Current) != nil {
		return Refuse(rbrecord.ReleaseStale)
	}
	// Full verification found the plan's release receipt at its sequence,
	// naming this record.
	a := answer("stored")
	a.EnvelopeState = ptrTo(envelopeState(e))
	a.Returned = []int64{plan.Release.Sequence}
	return a
}

// apply runs stage 1, plans stage 2 and commits it.
func (x *release) apply() Answer {
	e, we := x.e, x.we
	switch {
	case we == nil || x.b.checkOwnerRequest() && we.Quarantine == nil:
		return Refuse(rbrecord.ReleaseNotQuarantined)
	case x.b.checkOwnerRequest() && we.PendingRelease != nil:
		return Refuse(rbrecord.ReleasePending)
	case x.b.verifyAndRemember(x.id, e, we.Current) != nil:
		return Refuse(rbrecord.ReleaseStale)
	}
	l, owners, err := x.verified()
	if err != nil {
		return Refuse(rbrecord.ReleaseStale) // unreachable: full verification passed
	}
	head, err := ReceiptHead(e.Receipts)
	if err != nil || x.b.checkOwnerRequest() && !equalPtr(head, recordedHead(x.record.Head)) {
		return Refuse(rbrecord.ReleaseStale)
	}
	derived, err := DerivedCounters(e, l.receipts)
	switch {
	case err != nil:
		return Refuse(rbrecord.ReleaseStale)
	case x.b.checkOwnerRequest() && x.record.Counters != derived:
		return Refuse(rbrecord.ReleaseCountersMismatch)
	}
	stops, err := rebuildStops(l, owners.lift)
	if err != nil {
		return Refuse(rbrecord.ReleaseStale)
	}
	p, err := x.plan(l, derived, stops)
	if err != nil {
		return refusedBy(err)
	}
	if err := x.b.commitRelease(x.id, x.now, e, we, p); err != nil {
		return refusedBy(err)
	}
	a := answer("receipt")
	a.Code = ptrTo(rbrecord.OwnerReleased)
	a.EnvelopeState = ptrTo(envelopeState(p.candidate))
	a.Receipts = append(a.Receipts, p.receipts...)
	return a
}

// recordedHead is the head a record names, as the store names one.
func recordedHead(h *rbrecord.Head) *Head {
	if h == nil {
		return nil
	}
	return &Head{Sequence: int64(h.Sequence), SHA256: string(h.SHA256)}
}

// verified reads the live entry's signed records again, after full
// verification passed: its receipt chain and its owner records.
func (x *release) verified() (ledger, verifiedOwners, error) {
	e := x.e
	l, err := verifyChain(x.b.deps.Signer, x.id, *e.Digest, e.Receipts)
	if err != nil {
		return ledger{}, nil, err
	}
	owners := make(map[string]ownerRecord, len(e.OwnerRecords))
	for key, raw := range e.OwnerRecords {
		o, err := verifyOwnerRecord(e.OwnerPin, raw)
		if err != nil {
			return ledger{}, nil, err
		}
		owners[key] = o
	}
	return l, owners, nil
}

// Obligation is one recovery a release captures before it plans (stage 2):
// the attempt, with the revision and phase it was in, and whether the
// recovery is the publication of stored bytes no receipt has published. A
// committed plan keeps them as its attempts.
type Obligation struct {
	AttemptID   string `json:"attempt_id"`
	Rev         int64  `json:"rev"`
	Phase       Phase  `json:"phase"`
	Publication bool   `json:"publication"`
}

// obligations captures every recovery of section 7.3 the verified entry e,
// whose chain is l, still owes, in attempt order: an admitted or accepted
// attempt with no receipt, a ready attempt, and a settled attempt with
// stored bytes its latest receipt does not publish.
func obligations(e *Entry, l ledger) ([]Obligation, error) {
	out := []Obligation{}
	for _, id := range slices.Sorted(maps.Keys(e.Attempts)) {
		a, _, err := e.Attempt(id)
		if err != nil {
			return nil, err
		}
		publication := a.Phase == PhaseSettled && unpublished(a, l)
		if (a.Phase == PhaseAdmitted || a.Phase == PhaseAccepted) && len(a.Receipts) == 0 ||
			a.Phase == PhaseReady || publication {
			out = append(out, Obligation{AttemptID: id, Rev: a.Rev, Phase: a.Phase, Publication: publication})
		}
	}
	return out, nil
}

// unpublished tells whether the attempt holds stored bytes its latest signed
// receipt does not publish: the slots stored are not the slots published.
func unpublished(a *Attempt, l ledger) bool {
	published := map[string]bool{}
	if n := len(a.Receipts); n > 0 {
		if r := l.at(a.Receipts[n-1]); r != nil {
			for _, out := range r.Outputs {
				published[string(out.Slot)] = true
			}
		}
	}
	stored := map[string]bool{}
	for slot := range a.Outputs {
		stored[slot] = true
	}
	return !maps.Equal(published, stored)
}

// releasePlan is a release planned on its candidate entry: the receipts it
// appends, in order, and the pending release the witness records first.
type releasePlan struct {
	candidate *Entry
	receipts  []json.RawMessage
	pending   PendingRelease
	final     Summary
}

// plan is stage 2: it captures the obligations once and plans the release on
// a private copy of the live entry, whose verified chain is l, with the
// repaired meter derived and the rebuilt stops. Nothing is written. A
// refusal is RECEIPT_LIMIT for a required receipt without a slot, and
// RELEASE_STALE for any other failure.
func (x *release) plan(l ledger, derived rbrecord.Counters, stops []Stop) (*releasePlan, error) {
	captured, err := obligations(x.e, l)
	if err != nil {
		return nil, refusal(rbrecord.ReleaseStale)
	}
	cand, err := cloneEntry(x.e)
	if err != nil {
		return nil, refusal(rbrecord.ReleaseStale)
	}
	cand.Counters, cand.Stopped, cand.Quarantined = derived, stops, nil
	first := int64(len(cand.Receipts)) + 1
	lifetime := x.b.resultLifetime(cand)
	reserved, err := reservedSlots(cand, lifetime, x.now)
	if err != nil {
		return nil, refusal(rbrecord.ReleaseStale)
	}
	var receipts []json.RawMessage
	terminal, code, err := x.b.roomFor(x.config, x.now, cand, reserved, true)
	switch {
	case err != nil:
		return nil, refusal(rbrecord.ReleaseStale)
	case code != "":
		return nil, refusal(code)
	case terminal != nil:
		receipts = append(receipts, terminal)
	}
	cand.OwnerRecords[x.digest] = x.wire
	released := rbrecord.OwnerReleased
	receipt, err := x.b.appendReceipt(x.config, x.now, cand, rbrecord.Receipt{Kind: "release", Code: &released,
		OwnerRecordSHA256: ptrTo(rbrecord.Digest(x.digest)), Usage: rbrecord.Usage{Source: "none"}})
	if err != nil {
		return nil, refusal(rbrecord.ReleaseStale)
	}
	receipts = append(receipts, receipt)
	releaseAt := int64(len(cand.Receipts))
	cand.Reconciles[x.digest] = Valid(releaseAt)
	recovered, err := x.b.recoverAll(x.config, x.now, cand, lifetime, captured)
	switch {
	case receiptLimit(err):
		return nil, err
	case err != nil:
		return nil, refusal(rbrecord.ReleaseStale)
	}
	receipts = append(receipts, recovered...)
	attempts := make([]json.RawMessage, 0, len(captured))
	for _, ob := range captured {
		wire, err := canonical(ob)
		if err != nil {
			return nil, refusal(rbrecord.ReleaseStale)
		}
		attempts = append(attempts, wire)
	}
	p := Plan{OwnerRecord: x.digest, Attempts: attempts, Receipts: []Pair{}}
	for sequence := first; sequence <= int64(len(cand.Receipts)); sequence++ {
		d, err := rbjson.RecordDigest(cand.Receipts[sequence-1])
		if err != nil {
			return nil, refusal(rbrecord.ReleaseStale)
		}
		p.Receipts = append(p.Receipts, Pair{sequence, d})
		if sequence == releaseAt {
			p.Release = Pair{sequence, d}
		}
	}
	if p.Digest, err = PlanDigest(p); err != nil {
		return nil, refusal(rbrecord.ReleaseStale)
	}
	cand.ReleasePlans[x.digest] = p
	// The planned final state must itself pass full verification.
	final, err := Summarize(x.id, cand)
	v := verification{signer: x.b.deps.Signer, id: x.id, e: cand, witnessed: &final}
	if !x.b.checkOwnerRequest() {
		v.proposedRelease = x.digest
	}
	if err != nil || v.run() != nil {
		return nil, refusal(rbrecord.ReleaseStale)
	}
	frozenState, err := ReleaseStateOf(x.id, x.e)
	if err != nil {
		return nil, refusal(rbrecord.ReleaseStale)
	}
	finalState, err := ReleaseStateOf(x.id, cand)
	if err != nil {
		return nil, refusal(rbrecord.ReleaseStale)
	}
	frozenWire, err := encode(frozenState)
	if err != nil {
		return nil, refusal(rbrecord.ReleaseStale)
	}
	finalWire, err := encode(finalState)
	if err != nil {
		return nil, refusal(rbrecord.ReleaseStale)
	}
	return &releasePlan{candidate: cand, receipts: receipts, final: final, pending: PendingRelease{
		OwnerRecord: x.digest, PlanDigest: p.Digest, Final: finalWire, Frozen: frozenWire}}, nil
}

// cloneEntry returns an independent copy of a store entry.
func cloneEntry(e *Entry) (*Entry, error) {
	wire, err := encode(e)
	if err != nil {
		return nil, err
	}
	c := &Entry{}
	if err := decodeStrict(wire, c); err != nil {
		return nil, err
	}
	return c, nil
}

// commitRelease is stage 3: the two-phase commit of the planned release p
// of envelope id at now, which read the live entry e and the witness entry
// we. Every document is encoded before either domain changes; then, each a
// crash boundary:
//  1. the witness records the pending release, with the quarantine still in
//     force, and raises its clock floor to now (vector 69i);
//  2. the store commits the candidate entry, its copies cleared, at now;
//  3. the witness records the final summary, committed, keeping the summary
//     before it as previous, and clears the quarantine.
//
// A save that fails from phase 1 on, or whose answer is lost, takes the
// broker down (threeSteps): only a startup resolves the pending release
// (resolvePending).
func (b *Broker) commitRelease(id, now string, e *Entry, we *WitnessEntry, p *releasePlan) error {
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
	read, err1 := canonical(e)
	stored, err2 := canonical(s.Envelopes[id])
	readW, err3 := canonical(we)
	storedW, err4 := canonical(w.Envelopes[id])
	if err := errors.Join(err1, err2, err3, err4); err != nil {
		return err
	}
	if !bytes.Equal(read, stored) || !bytes.Equal(readW, storedW) || !PolicyAgrees(s, w) {
		return refusal(rbrecord.ReleaseStale)
	}
	current := w.Envelopes[id]
	var ev Evidence
	if err := ev.add(id, lastCommitted(current), &p.final, p.candidate); err != nil {
		return err
	}
	floor := now
	w.LastTime = &floor
	pending := p.pending
	current.PendingRelease = &pending
	prepared, err := w.Encode()
	if err != nil {
		return err
	}
	s.Envelopes[id] = p.candidate
	at := now
	s.LastTime = &at
	store, err := s.Encode()
	if err != nil {
		return err
	}
	previous := *current.Current
	final := p.final
	final.Committed = true
	current.Previous, current.Current = &previous, &final
	current.Quarantine, current.PendingRelease = nil, nil
	committed, err := w.Encode()
	if err != nil {
		return err
	}
	if err := b.fence(); err != nil {
		return err
	}
	if err := b.threeSteps(w.LastTime, prepared, store, committed, ev); err != nil {
		return err
	}
	b.rememberChain(id, final.Entry, p.candidate.Stopped)
	return nil
}

// ReleaseState is a state a pending release commits to in the witness
// (section 7.4, stage 3): the frozen state, the live entry as the release
// read it, and the planned final state. It holds the witnessed summary of
// the entry, its quarantine copy and, for every attempt, the members a
// recovery depends on.
type ReleaseState struct {
	Summary     Summary                   `json:"summary"`
	Quarantined *string                   `json:"quarantined"`
	Attempts    map[string]ReleaseAttempt `json:"attempts"`
}

// ReleaseAttempt is an attempt as a release state commits it: its revision,
// phase, reservation and slots, its credential attribution, qualification,
// job id and ready time (vector 59ad), its receipt links (sequence to the
// record digest of the receipt now there) and the digest of each stored
// output recomputed from its bytes.
type ReleaseAttempt struct {
	Rev           int64             `json:"rev"`
	Phase         Phase             `json:"phase"`
	Reserved      int64             `json:"reserved"`
	SlotsLeft     int64             `json:"slots_left"`
	PubPending    bool              `json:"pub_pending"`
	Snapshot      Snapshot          `json:"snapshot"`
	Qualification *string           `json:"qualification"`
	JobID         *string           `json:"job_id"`
	ReadyAt       *string           `json:"ready_at"`
	Receipts      []Pair            `json:"receipts"`
	Outputs       map[string]string `json:"outputs"`
}

// ReleaseStateOf recomputes the release state of the store entry e filed
// under id, every digest from the bytes. An entry damage left with a value
// of another type, a receipt link outside the chain or stored bytes that do
// not decode have none.
func ReleaseStateOf(id string, e *Entry) (ReleaseState, error) {
	summary, err := Summarize(id, e)
	if err != nil {
		return ReleaseState{}, err
	}
	st := ReleaseState{Summary: summary, Attempts: make(map[string]ReleaseAttempt, len(e.Attempts))}
	if e.Quarantined != nil {
		q := *e.Quarantined
		st.Quarantined = &q
	}
	for _, aid := range slices.Sorted(maps.Keys(e.Attempts)) {
		a, _, err := e.Attempt(aid)
		if err != nil {
			return ReleaseState{}, err
		}
		ra := ReleaseAttempt{Rev: a.Rev, Phase: a.Phase, Reserved: a.Reserved, SlotsLeft: a.SlotsLeft,
			PubPending: a.PubPending != nil && *a.PubPending, Snapshot: a.Snapshot,
			Qualification: a.Qualification, JobID: a.JobID, ReadyAt: a.ReadyAt,
			Receipts: make([]Pair, 0, len(a.Receipts)), Outputs: make(map[string]string, len(a.Outputs))}
		for _, sequence := range a.Receipts {
			if sequence < 1 || sequence > int64(len(e.Receipts)) {
				return ReleaseState{}, fmt.Errorf("attempt %s links receipt %d outside the chain", aid, sequence)
			}
			d, err := rbjson.RecordDigest(e.Receipts[sequence-1])
			if err != nil {
				return ReleaseState{}, err
			}
			ra.Receipts = append(ra.Receipts, Pair{sequence, d})
		}
		for slot, o := range a.Outputs {
			data, err := base64.StdEncoding.Strict().DecodeString(o.BodyB64)
			if err != nil {
				return ReleaseState{}, fmt.Errorf("attempt %s output %s: %w", aid, slot, err)
			}
			ra.Outputs[slot] = rbjson.ByteDigest(data)
		}
		st.Attempts[aid] = ra
	}
	return st, nil
}

// recovery appends the recovery receipts of section 7.3 to the private
// entry e at now, resolving each attempt from durable evidence only: it
// never sends anything. lifetime is the result lifetime its capacity
// checks judge expired publication reservations by.
type recovery struct {
	b        *Broker
	config   Config
	now      string
	e        *Entry
	lifetime *int64
}

// attempt recovers the attempt a and answers the receipts it appended:
//   - admitted with no receipt: uncertain RESTART_OUTCOME_UNKNOWN, never
//     submitted again;
//   - accepted with no receipt: uncertain RESTART_AFTER_ACCEPT, with its job;
//   - ready: settled from the store, with the ready-evidence findings
//     recomputed from the durable result addresses, and FETCH_INTERRUPTED
//     only when there is none and delivery is incomplete (vector 36b);
//   - settled with stored bytes no receipt has published: settled, units
//     settled 0, publishing them exactly once.
//
// Any other attempt owes nothing. A receipt the attempt's reserved slots
// cannot hold needs a free general slot; without one it is RECEIPT_LIMIT
// and the entry is left as it was found only up to that receipt, so the
// caller discards it.
func (r *recovery) attempt(a *Attempt) ([]json.RawMessage, error) {
	env, _, err := ParseEnvelope(r.e.Envelope)
	if err != nil {
		return nil, err
	}
	switch {
	case a.Phase == PhaseAdmitted && len(a.Receipts) == 0:
		return r.uncertain(env, a, rbrecord.RestartOutcomeUnknown)
	case a.Phase == PhaseAccepted && len(a.Receipts) == 0:
		return r.uncertain(env, a, rbrecord.RestartAfterAccept)
	case a.Phase == PhaseReady:
		return r.settle(env, a)
	case a.Phase == PhaseSettled:
		return r.publish(env, a)
	}
	return nil, nil
}

// pack is the envelope's loaded pack, which settling and publishing read.
func (r *recovery) pack(env *rbrecord.Envelope) (*Pack, error) {
	pack, code := r.b.LoadedPack(string(env.Generator.PackSHA256))
	if code != "" {
		return nil, fmt.Errorf("pack %s: %s", env.Generator.PackSHA256, code)
	}
	return pack, nil
}

// slot decides where the attempt's next receipt goes: in its own reserved
// slot when it is an obligation and one is left (reserved true), and
// otherwise in a free general slot. Without either it is RECEIPT_LIMIT.
func (r *recovery) slot(a *Attempt, obligation bool) (reserved bool, err error) {
	if obligation && a.SlotsLeft > 0 {
		return true, nil
	}
	held, err := reservedSlots(r.e, r.lifetime, r.now)
	if err != nil {
		return false, err
	}
	if !generalFree(r.e, r.config.Limits, held) {
		return false, refusal(rbrecord.ReceiptLimit)
	}
	return false, nil
}

// uncertain appends the attempt's first receipt, uncertain with code, its
// reservation kept.
func (r *recovery) uncertain(env *rbrecord.Envelope, a *Attempt, code rbrecord.Code) ([]json.RawMessage, error) {
	reserved, err := r.slot(a, true)
	if err != nil {
		return nil, err
	}
	a.Phase = PhaseUncertain
	if reserved {
		a.SlotsLeft--
	}
	receipt := attemptReceipt(env, a, "")
	receipt.Status = ptrTo("uncertain")
	receipt.Units.Reserved = rbrecord.Count(a.Reserved)
	return r.conclude(a, receipt, code)
}

// settle settles a ready attempt from the store: the settlement of section 8
// from its ready readings, with delivery from the stored bytes.
func (r *recovery) settle(env *rbrecord.Envelope, a *Attempt) ([]json.RawMessage, error) {
	pack, err := r.pack(env)
	if err != nil {
		return nil, err
	}
	reserved, err := r.slot(a, true)
	if err != nil {
		return nil, err
	}
	e := r.e
	var findings []rbrecord.Code
	if len(a.ResultURLs) != len(a.Slots) {
		findings = append(findings, rbrecord.OutputCountMismatch)
	}
	for _, address := range a.ResultURLs {
		if !ResultHostAllowed(address, env.Hosts.Download, pack.DownloadHosts) {
			findings = append(findings, rbrecord.DownloadHostNotAllowed)
		}
	}
	if len(findings) == 0 && !fullyDelivered(a) {
		findings = append(findings, rbrecord.FetchInterrupted)
	}
	shape := rbpack.Body{Images: a.Shape.Images, Width: a.Shape.Width, Height: a.Shape.Height, Tier: a.Shape.Tier,
		Derived: a.Shape.Derived, References: a.Shape.References, Format: a.Shape.Format}
	s := pack.Rules.Settle(shape, a.Readings, int64(e.Counters.Settled), a.EvidenceExhausted)
	status, code := ReadyOutcome(s, findings)
	outputs := storedOutputs(a)
	receipt := attemptReceipt(env, a, pack.Exchange.CostPath)
	receipt.Status, receipt.Outputs = &status, outputs
	receipt.Delivery = ptrTo(Delivery(len(outputs), len(a.Slots)))
	if status == "uncertain" {
		a.Phase = PhaseUnreadable
		if reserved {
			a.SlotsLeft--
		}
		receipt.Units.Reserved = rbrecord.Count(a.Reserved)
	} else {
		e.Counters.ReservedOpen -= rbrecord.Count(a.Reserved)
		e.Counters.Settled += rbrecord.Count(s.Settled)
		a.Reserved, a.Phase, a.SlotsLeft = 0, PhaseSettled, 0
		receipt.Units.Settled, receipt.Units.Overrun = rbrecord.Count(s.Settled), rbrecord.Count(s.Overrun)
	}
	return r.conclude(a, receipt, code)
}

// publish publishes the stored bytes of a settled attempt that no receipt
// has published, exactly once, in the publication slot its refetch reserved.
func (r *recovery) publish(env *rbrecord.Envelope, a *Attempt) ([]json.RawMessage, error) {
	pending := a.PubPending != nil && *a.PubPending
	pack, err := r.pack(env)
	if err != nil {
		return nil, err
	}
	reserved, err := r.slot(a, pending)
	if err != nil {
		return nil, err
	}
	var code rbrecord.Code
	if !fullyDelivered(a) {
		code = rbrecord.FetchInterrupted
	}
	outputs := storedOutputs(a)
	receipt := attemptReceipt(env, a, pack.Exchange.CostPath)
	receipt.Status, receipt.Outputs = ptrTo("settled"), outputs
	receipt.Delivery = ptrTo(Delivery(len(outputs), len(a.Slots)))
	receipt.Units.Reserved = rbrecord.Count(a.Reserved)
	if reserved {
		a.SlotsLeft--
	}
	if a.PubPending != nil {
		a.PubPending = ptrTo(false)
	}
	return r.conclude(a, receipt, code)
}

// conclude appends the attempt's receipt with code, stopping the envelope
// for a code that stops, and records it on the attempt.
func (r *recovery) conclude(a *Attempt, receipt rbrecord.Receipt, code rbrecord.Code) ([]json.RawMessage, error) {
	e := r.e
	if a.SlotsLeft < 0 || int64(e.Counters.ReservedOpen) < 0 {
		return nil, fmt.Errorf("attempt %s: no slot or reservation left", a.AttemptID)
	}
	if code != "" {
		receipt.Code = &code
	}
	wire, err := r.b.appendReceipt(r.config, r.now, e, receipt)
	if err != nil {
		return nil, err
	}
	a.Receipts = append(a.Receipts, int64(len(e.Receipts)))
	a.Rev++
	e.Attempts[a.AttemptID] = Valid(*a)
	return []json.RawMessage{wire}, nil
}
