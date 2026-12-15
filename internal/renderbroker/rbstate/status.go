package rbstate

import (
	"slices"
	"time"

	"ataniq/internal/renderbroker/rbjson"
	"ataniq/internal/renderbroker/rbpack"
	"ataniq/internal/renderbroker/rbrecord"
)

// render-status/1 (formats.md section 9). In order, every refusal an
// unsigned error that changes nothing:
//   - the authentication of a gate request (read.go);
//   - an envelope the witness binds to a successor is only read: its status
//     is the retired read below;
//   - the witness gate of P4 (CLOCK_ROLLBACK, QUARANTINED, STORE_STALE);
//   - A1: a wrong envelope digest appends the stop receipt
//     ENVELOPE_DIGEST_MISMATCH;
//   - the catch-up: known_head null means genesis; otherwise it must name
//     the stored receipt at its sequence, or the broker appends the stop
//     receipt RECEIPT_FORK at that sequence. Both stops need a free general
//     slot: without one the terminal stop RECEIPT_CAP_REACHED, and after it
//     RECEIPT_LIMIT, never an exception (vector 63d);
//   - the attempt: one the envelope does not hold is ATTEMPT_UNKNOWN.
//
// Then, for the attempt:
//   - admitted, accepted or ready with no receipt: pending
//     ATTEMPT_IN_FLIGHT;
//   - a recovery (an uncertain attempt with a job, or a settled one not
//     fully delivered) of an attempt no qualification covers:
//     TRIAL_RECOVERY_UNQUALIFIED, sending nothing (vector r15c);
//   - deferred, for an uncertain attempt with a job: polling with a handle
//     that a later completion polls with, at the attempt's revision now;
//   - an uncertain attempt with a job is polled now (revision.go), after
//     expiry, a reached cap or a stop too;
//   - a settled attempt that is not fully delivered: once its result has
//     expired, nothing is fetched and the answer is stored RESULT_EXPIRED; a
//     publication slot a refetch reserved is released, the one write this
//     answer makes (vectors 37o, 37p, 69h). Within the result lifetime, and
//     with every result address in the envelope's download hosts, it is
//     refetched (refetch);
//   - anything else returns the attempt's latest receipt, stored.
//
// Every answer but an error or a pause carries the catch-up: up to
// history_page receipts after known_head, merged with the operation's own
// stored receipt, deduplicated and in sequence order (vectors 14c, 51,
// 51b), with next_sequence while more remain. A receipt the operation
// appends is in receipts, not returned.
//
// A retired envelope's status is a read (section 7.5): a wrong envelope
// digest is the unsigned ENVELOPE_DIGEST_MISMATCH; it needs the policy to
// agree and the chain to verify and end at the witnessed head (STORE_STALE
// otherwise, vector 66k); a fork, or an attempt with no receipt, answers
// RETIRED, an attempt the envelope does not hold ATTEMPT_UNKNOWN; otherwise
// it returns the catch-up and the attempt's latest receipt, stored, with
// code RETIRED. It never polls, fetches or appends.

// Status answers render-status/1; with deferred it starts a poll and returns
// its handle.
func (b *Broker) Status(record []byte, deferred bool) (result Answer) {
	end, down := b.begin()
	if down != nil {
		return *down
	}
	defer end(&result)
	req, wire, digest, err := parseGate[*rbrecord.Status](record)
	if err != nil {
		return Refuse(rbrecord.Malformed)
	}
	id := string(req.Envelope.ID)
	defer b.Serialize(id)()
	b.domains.Lock()
	defer b.domains.Unlock()
	mono, now := b.deps.Monotonic(), b.now()
	v, err := b.load()
	if err != nil {
		return failed(err)
	}
	s, w := v.Store, v.Witness
	e, env, code := authenticate(s, w, id, wire, req.Signature)
	if code != "" {
		return Refuse(code)
	}
	if we := w.Envelopes[id]; we != nil && we.Retired != nil {
		return b.retiredStatus(s, w, id, e, req)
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
	page, more, forked := catchUp(e, req.KnownHead, s.Config.Limits.HistoryPage)
	if forked {
		return x.stop(rbrecord.ReceiptFork, rbrecord.StopDetail{By: "broker", AtSequence: ptrTo(int64(req.KnownHead.Sequence))}, "")
	}
	a, ok, err := e.Attempt(string(req.AttemptID))
	switch {
	case err != nil:
		return Refuse(rbrecord.StoreStale)
	case !ok:
		return Refuse(rbrecord.AttemptUnknown)
	case inFlight(a) && len(a.Receipts) == 0:
		answered := answer("pending")
		answered.Code = ptrTo(rbrecord.AttemptInFlight)
		answered.EnvelopeState = ptrTo(envelopeState(e))
		return withCatchUp(answered, page, more)
	}
	if recovering(a) {
		if code := trialRecovery(env, a); code != "" {
			return Refuse(code)
		}
	}
	if deferred && a.Phase == PhaseUncertain && a.JobID != nil {
		h := b.Issue(Deferred{Envelope: id, Attempt: a.AttemptID, Rev: a.Rev, Phase: PhaseUncertain})
		answered := answer("polling")
		answered.Handle = &h
		answered.EnvelopeState = ptrTo(envelopeState(e))
		return withCatchUp(answered, page, more)
	}
	answered, worked := b.statusWork(s, env, id, now, mono, e, before, a)
	if !worked {
		answered = latestStored(e, a, "")
	}
	switch answered.Kind {
	case "error", "polling":
		// An unsigned refusal carries nothing; a pause inside T-ready
		// answers only its handle.
		return answered
	}
	return withCatchUp(answered, page, more)
}

// statusWork is the work a status does on the attempt a of the private entry
// e, whose summary as read is before: a poll of its stored job, the release
// of an expired publication slot, or a refetch. worked is false when there is
// none to do.
func (b *Broker) statusWork(s *StoreDoc, env *rbrecord.Envelope, id, now string, mono time.Time, e *Entry, before Summary, a *Attempt) (answered Answer, worked bool) {
	if a.Phase == PhaseUncertain && a.JobID != nil {
		o, code := b.resumed(s, Deferred{Envelope: id, Attempt: a.AttemptID, Rev: a.Rev, Phase: a.Phase}, e, a, now, mono)
		if code != "" {
			return Refuse(code), true
		}
		return o.recoverPoll(a.Rev), true
	}
	if a.Phase != PhaseSettled || fullyDelivered(a) || a.ReadyAt == nil {
		return Answer{}, false
	}
	pack, code := b.LoadedPack(string(env.Generator.PackSHA256))
	if code != "" {
		return Refuse(code), true
	}
	if resultExpired(a, pack.ResultLifetimeSeconds, now) {
		if a.PubPending != nil && *a.PubPending {
			a.SlotsLeft--
			a.PubPending = ptrTo(false)
			e.Attempts[a.AttemptID] = Valid(*a)
			if err := b.commitEntry(id, now, before, e); err != nil {
				return refusedBy(err), true
			}
		}
		return latestStored(e, a, rbrecord.ResultExpired), true
	}
	if len(a.ResultURLs) != len(a.Slots) || slices.ContainsFunc(a.ResultURLs, func(u string) bool {
		return !ResultHostAllowed(u, env.Hosts.Download)
	}) {
		return Answer{}, false
	}
	o, code := b.resumed(s, Deferred{Envelope: id, Attempt: a.AttemptID, Rev: a.Rev, Phase: a.Phase}, e, a, now, mono)
	if code != "" {
		return Refuse(code), true
	}
	return o.refetch(), true
}

// refetch fetches the outputs a settled attempt has not stored, within the
// result lifetime, and publishes them with a settled receipt that settles
// nothing more. Its publication needs a slot: a slot a refetch interrupted
// before its first byte reserved is reused (vectors 37e, 37f); otherwise the
// capacity is checked before anything is fetched or stored, and without it
// the attempt gets the terminal stop RECEIPT_CAP_REACHED, or after it stored
// RECEIPT_LIMIT with its latest receipt (vector 37c). With it, the refetch
// reserves the publication slot durably before its first fetch, so bytes a
// crash interrupts can always be published (vector 37d). The receipt carries
// the first fetch finding that stops, or else the first that does not, and
// stops the envelope for a code that stops.
func (o *operation) refetch() Answer {
	a := o.a
	if a.PubPending == nil || !*a.PubPending {
		if answered, done := o.room(); done {
			return answered
		}
		a.SlotsLeft++
		a.PubPending = ptrTo(true)
		if err := o.commit(o.now()); err != nil {
			return o.failed(err)
		}
	}
	findings, answered, ok := o.fetchMissing()
	if !ok {
		return answered
	}
	_, code := ReadyOutcome(rbpack.Settlement{}, findings)
	outputs := storedOutputs(a)
	status := "settled"
	r := attemptReceipt(o.env, a, o.pack.Exchange.CostPath)
	r.Status, r.Outputs = &status, outputs
	r.Delivery = ptrTo(Delivery(len(outputs), len(a.Slots)))
	r.Units.Reserved = rbrecord.Count(a.Reserved)
	a.SlotsLeft--
	a.PubPending = ptrTo(false)
	return o.conclude(r, code)
}

// inFlight tells whether an attempt is inside its operation: admitted,
// accepted or ready.
func inFlight(a *Attempt) bool {
	return a.Phase == PhaseAdmitted || a.Phase == PhaseAccepted || a.Phase == PhaseReady
}

// recovering tells whether a status would recover the attempt: poll its
// stored job, or refetch its outputs.
func recovering(a *Attempt) bool {
	return (a.Phase == PhaseUncertain && a.JobID != nil) || (a.Phase == PhaseSettled && !fullyDelivered(a))
}

// fullyDelivered tells whether every slot of the attempt has stored bytes.
func fullyDelivered(a *Attempt) bool {
	for _, slot := range a.Slots {
		if _, ok := a.Outputs[slot]; !ok {
			return false
		}
	}
	return true
}

// catchUp is the page of up to size sequences after known (null: genesis)
// and the sequence that follows it while more remain. forked is set when
// known does not name the stored receipt at its sequence.
func catchUp(e *Entry, known *rbrecord.Head, size int64) (page []int64, more *int64, forked bool) {
	start := int64(0)
	if known != nil {
		start = int64(known.Sequence)
		if start < 1 || start > int64(len(e.Receipts)) {
			return nil, nil, true
		}
		digest, err := rbjson.RecordDigest(e.Receipts[start-1])
		if err != nil || digest != string(known.SHA256) {
			return nil, nil, true
		}
	}
	page, more = pageAfter(e, start, size)
	return page, more, false
}

// withCatchUp merges the catch-up page into the answer's returned
// sequences, deduplicated and in sequence order, and sets next_sequence.
func withCatchUp(a Answer, page []int64, more *int64) Answer {
	returned := slices.Concat(page, a.Returned)
	slices.Sort(returned)
	a.Returned = slices.Compact(returned)
	a.NextSequence = more
	return a
}

// retiredStatus is the status of an envelope the witness binds to a
// successor: a read of its stored receipts, never a poll or an append.
func (b *Broker) retiredStatus(s *StoreDoc, w *WitnessDoc, id string, e *Entry, req *rbrecord.Status) Answer {
	switch {
	case e.Digest == nil:
		return Refuse(rbrecord.StoreStale)
	case string(req.Envelope.SHA256) != *e.Digest:
		return Refuse(rbrecord.EnvelopeDigestMismatch)
	case !PolicyAgrees(s, w):
		return Refuse(rbrecord.StoreStale)
	}
	state, _ := b.witnessedChainState(w, id, e)
	if state == "" {
		return Refuse(rbrecord.StoreStale)
	}
	page, more, forked := catchUp(e, req.KnownHead, s.Config.Limits.HistoryPage)
	a, ok, err := e.Attempt(string(req.AttemptID))
	switch {
	case err != nil:
		return Refuse(rbrecord.StoreStale)
	case !ok:
		return Refuse(rbrecord.AttemptUnknown)
	case forked || len(a.Receipts) == 0:
		return Refuse(rbrecord.Retired)
	}
	result := latestStored(e, a, rbrecord.Retired)
	result.EnvelopeState = ptrTo(state)
	return withCatchUp(result, page, more)
}
