package rbstate

import (
	"time"

	"ataniq/internal/renderbroker/rbjson"
	"ataniq/internal/renderbroker/rbrecord"
)

// Revision-conditional settlement and identical-outcome suppression
// (formats.md section 7.2).
//
// Every attempt has a revision, raised by each of its receipts and each of
// its phase changes (T-accept, T-ready, settlement or reconciliation). An
// operation records the revision it observed when it started: the poll of
// an operation's own job observes the revision of its T-accept, a deferred
// operation the revision its handle names. A poll applies its answer only
// while that revision is unchanged; the answer is still sent and read, so
// the request is recorded, but a changed revision means the operation lost
// a race, even while the phase is still uncertain (vector 24f). It then
// reports the winner's durable outcome, appending nothing and changing
// nothing:
//   - pending ATTEMPT_IN_FLIGHT while the winner is inside its operation
//     (admitted, accepted or inside T-ready; vector 24e);
//   - stored ALREADY_SETTLED once an accounting settlement or a
//     reconciliation exists (vectors 24b, 24c);
//   - stored SUPERSEDED otherwise: the winner left the attempt uncertain,
//     unreadable or refused (vector 24d).
//
// Each returns the attempt's latest receipt. The resumption of an operation
// paused inside T-ready settles only while the attempt is still at the
// revision and phase the pause recorded, so an attempt has at most one
// accounting settlement whatever completes first.
//
// An uncertain outcome identical to the attempt's latest receipt (status
// uncertain, the same code) appends nothing and returns that receipt
// (vector 14b). A stopping outcome is identical only while the stop that
// receipt made, by its sequence and code, is unresolved: once an owner
// decision lifts it, the same contradiction appends a new receipt and a new
// stop (vectors 34b, 34e).
//
// A later uncertain receipt than the attempt's first is a general receipt:
// the attempt's reserved slots are kept for its T-ready outcome and its
// reconciliation. Without a free general slot the operation gets the
// terminal stop RECEIPT_CAP_REACHED instead, and after it RECEIPT_LIMIT with
// the latest receipt returned (section 9).

// recoveryWallClock is the wall clock of a deferred operation whose handle
// names none: the largest operation.wall_clock_seconds a launch may name,
// counted from the completion.
const recoveryWallClock = 3600 * time.Second

// Complete finishes a deferred operation by its handle. In order, every
// refusal an unsigned error that changes nothing:
//   - the handle: another process's, or one this process never issued or
//     already completed, is STALE_OPERATION before any lookup (vector 24h).
//     The envelope lock serializes completions. A refusal before work
//     leaves the handle available for retry;
//   - the slot-key lookup, the attempt (gone or untyped: STORE_STALE) and
//     the witness gate of P4, before any provider call;
//   - the operation the handle continues: a pause inside T-ready resumes
//     its fetch and settlement (resume); a poll of an uncertain attempt's
//     job polls it (recoverPoll). A handle of any other phase continues no
//     operation: STALE_OPERATION.
func (b *Broker) Complete(handle string) (result Answer) {
	end, refused := b.begin()
	if refused != nil {
		return *refused
	}
	defer end(&result)
	d, code := b.Handle(handle)
	if code != "" {
		return Refuse(code)
	}
	defer b.Serialize(d.Envelope)()
	// A concurrent completion may have closed the handle while we waited.
	d, code = b.Handle(handle)
	if code != "" {
		return Refuse(code)
	}
	b.domains.Lock()
	defer b.domains.Unlock()
	mono, now := b.deps.Monotonic(), b.now()
	d.charge(now, mono)
	// A refused completion keeps the clock it observed. Never reopen a
	// handle that a crash or a completed operation already closed.
	defer func() {
		if result.Kind == "error" {
			b.state.Lock()
			defer b.state.Unlock()
			if _, open := b.handles.open[handle]; open {
				b.handles.open[handle] = d
			}
		}
	}()
	v, err := b.load()
	if err != nil {
		return failed(err)
	}
	e, slot := LookupSlot(v.Store, v.Witness, d.Envelope)
	if slot != SlotFound {
		return Refuse(slot.Code())
	}
	a, ok, err := e.Attempt(d.Attempt)
	if !ok || err != nil {
		return Refuse(rbrecord.StoreStale)
	}
	if code := Gate(v.Store, v.Witness, d.Envelope, now); code != "" {
		return Refuse(code)
	}
	if d.Phase != PhaseReady && d.Phase != PhaseUncertain {
		return Refuse(rbrecord.StaleOperation)
	}
	o, code := b.resumed(v.Store, d, e, a, now, mono)
	if code != "" {
		return Refuse(code)
	}
	if d.Phase == PhaseReady {
		result = o.resume(d.Rev)
	} else {
		result = o.recoverPoll(d.Rev)
	}
	if o.sent || result.Kind != "error" {
		b.Close(handle)
	} else {
		d.clockReadings = o.clockReadings
	}
	return result
}

// resumed is the operation a deferred operation d continues on the attempt
// a of entry e at now, with the wall clock d names or a new one counted from
// now. Each of its requests reads the clock afresh and is checked against
// the witnessed clock floor (send).
func (b *Broker) resumed(s *StoreDoc, d Deferred, e *Entry, a *Attempt, now string, mono time.Time) (*operation, rbrecord.Code) {
	env, _, err := ParseEnvelope(e.Envelope)
	if err != nil {
		return nil, rbrecord.StoreStale
	}
	before, err := Summarize(d.Envelope, e)
	if err != nil {
		return nil, rbrecord.StoreStale
	}
	if !d.charge(now, mono) {
		return nil, rbrecord.StoreStale
	}
	if b.deps.Transport == nil {
		return nil, rbrecord.BrokerDown
	}
	pack, code := b.LoadedPack(string(env.Generator.PackSHA256))
	if code != "" {
		return nil, code
	}
	o := &operation{b: b, config: s.Config, id: d.Envelope, env: env, e: e, before: before, a: a, pack: pack,
		deadline: d.Deadline, clockReadings: d.clockReadings, qualified: zeroChargeQualified(s, a)}
	return o, ""
}

// charge records both clocks even when a gate later refuses the completion.
func (d *Deferred) charge(now string, mono time.Time) bool {
	wall, err := ParseTime(now)
	if err != nil {
		if mono.After(d.latestMono) {
			d.latestMono = mono
		}
		return false
	}
	if d.Deadline.IsZero() {
		d.Deadline = wall.Add(recoveryWallClock)
	}
	if d.elapsedDeadline.IsZero() {
		d.elapsedDeadline = mono.Add(d.Deadline.Sub(wall))
	}
	d.remaining(d.Deadline, wall, mono)
	return true
}

// resume continues an operation paused inside T-ready at revision observed:
// it fetches and settles only while the attempt is still there.
func (o *operation) resume(observed int64) Answer {
	if o.a.Rev != observed || o.a.Phase != PhaseReady {
		return o.lostRace()
	}
	return o.fetchAndSettle()
}

// recoverPoll polls the stored job of an uncertain attempt, observed at
// revision observed. A trial attempt is never polled again (trial.go).
func (o *operation) recoverPoll(observed int64) Answer {
	if code := trialRecovery(o.env, o.a); code != "" {
		return Refuse(code)
	}
	if o.a.JobID == nil {
		// Unreachable: only an uncertain attempt with a job is polled.
		if o.a.Rev != observed {
			return o.lostRace()
		}
		return latestStored(o.e, o.a, "")
	}
	return o.poll(*o.a.JobID, observed)
}

// poll polls job until the provider answers an outcome, applying each answer
// only while the attempt is still at revision observed.
func (o *operation) poll(job string, observed int64) Answer {
	a, x := o.a, o.pack.Exchange
	address := PollURL(a.Origin, x, job)
	for {
		resp, err := o.send(Request{Op: "poll", Method: "GET", URL: address, AuthHeader: &x.PollAuth,
			MaxBytes: maxAnswerBytes})
		if answered, unsent := o.unsent(err); unsent {
			return answered
		}
		if a.Rev != observed {
			return o.lostRace()
		}
		out, p := JudgePoll(resp, err, job, x)
		if p == nil {
			return o.finish(out)
		}
		a.HTTPStatus = out.HTTP
		if p.ready {
			return o.ready(p)
		}
	}
}

// lostRace answers an operation that lost its race (LostRace).
func (o *operation) lostRace() Answer { return LostRace(o.e, o.a) }

// LostRace is the durable outcome of the attempt a of entry e as an
// operation that lost the race to it reports it: pending ATTEMPT_IN_FLIGHT
// while the winner is inside its operation, stored ALREADY_SETTLED once the
// attempt is settled or reconciled, and stored SUPERSEDED otherwise, each
// with the attempt's latest receipt.
func LostRace(e *Entry, a *Attempt) Answer {
	switch a.Phase {
	case PhaseAdmitted, PhaseAccepted, PhaseReady:
		answered := latestStored(e, a, rbrecord.AttemptInFlight)
		answered.Kind = "pending"
		return answered
	case PhaseSettled, PhaseReconciled:
		return latestStored(e, a, rbrecord.AlreadySettled)
	}
	return latestStored(e, a, rbrecord.Superseded)
}

// latestStored answers the attempt's latest receipt, if any, with code,
// appending nothing.
func latestStored(e *Entry, a *Attempt, code rbrecord.Code) Answer {
	answered := answer("stored")
	if code != "" {
		answered.Code = &code
	}
	answered.EnvelopeState = ptrTo(envelopeState(e))
	if n := len(a.Receipts); n > 0 {
		answered.Returned = []int64{a.Receipts[n-1]}
	}
	return answered
}

// identical answers the stored receipt for an outcome identical to the
// attempt's latest uncertain receipt, appending nothing.
func (o *operation) identical(out outcome) (Answer, bool) {
	if out.Status != "uncertain" {
		return Answer{}, false
	}
	sequence, ok := Unchanged(o.e, o.a, out.Code)
	if !ok {
		return Answer{}, false
	}
	answered := latestStored(o.e, o.a, "")
	answered.Returned = []int64{sequence}
	return answered, true
}

// Unchanged tells whether an uncertain outcome with code is identical to
// the latest receipt of the attempt a of entry e, and answers that
// receipt's sequence. It is identical when the attempt is uncertain or
// unreadable and its latest receipt is uncertain with the same code; for a
// code that stops, only while the stop that receipt made is unresolved.
func Unchanged(e *Entry, a *Attempt, code rbrecord.Code) (int64, bool) {
	if (a.Phase != PhaseUncertain && a.Phase != PhaseUnreadable) || len(a.Receipts) == 0 {
		return 0, false
	}
	sequence := a.Receipts[len(a.Receipts)-1]
	status, latest, ok := receiptOutcome(e, sequence)
	if !ok || status != "uncertain" || latest != string(code) {
		return 0, false
	}
	if !stopping[code] {
		return sequence, true
	}
	for _, s := range e.Stopped {
		if s.Sequence == sequence && s.Code == string(code) {
			return sequence, true
		}
	}
	return 0, false
}

// receiptOutcome reads the status and code of the stored receipt at
// sequence. A receipt that is missing or does not carry its own sequence
// has none.
func receiptOutcome(e *Entry, sequence int64) (status, code string, ok bool) {
	if sequence < 1 || sequence > int64(len(e.Receipts)) {
		return "", "", false
	}
	o, err := rbjson.Parse(e.Receipts[sequence-1])
	if err != nil {
		return "", "", false
	}
	if got, _ := o["sequence"].(int64); got != sequence {
		return "", "", false
	}
	status, _ = o["status"].(string)
	code, _ = o["code"].(string)
	return status, code, true
}

// room finds a free general slot for a general attempt receipt. Without one
// the operation ends, done: with the terminal stop RECEIPT_CAP_REACHED,
// written with nothing else of the operation, or, after it, RECEIPT_LIMIT
// with the attempt's latest receipt, changing nothing.
func (o *operation) room() (Answer, bool) {
	now := o.now()
	reserved, err := reservedSlots(o.e, &o.pack.ResultLifetimeSeconds, now)
	if err != nil {
		return o.failed(refusal(rbrecord.StoreStale)), true
	}
	terminal, code, err := o.b.roomFor(o.config, now, o.e, reserved, false)
	switch {
	case err != nil:
		return o.failed(err), true
	case code != "":
		return latestStored(o.e, o.a, code), true
	case terminal == nil:
		return Answer{}, false
	}
	if err := o.b.commitEntry(o.id, now, o.before, o.e); err != nil {
		return o.failed(err), true
	}
	answered := answer("receipt")
	answered.Code = ptrTo(rbrecord.ReceiptCapReached)
	answered.EnvelopeState = ptrTo(envelopeState(o.e))
	answered.Receipts = append(answered.Receipts, terminal)
	return answered, true
}
