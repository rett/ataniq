package rbstate

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"ataniq/internal/renderbroker/rbjson"
	"ataniq/internal/renderbroker/rbpack"
	"ataniq/internal/renderbroker/rbrecord"
)

// The provider operation of formats.md section 7.1, through the injected
// Transport: submit, then poll until the job is ready, then fetch each slot,
// and the settlement of section 8. It runs once an attempt is admitted and
// its send-time recheck passed, for an immediate launch and for Execute
// alike, under the envelope's lock. A deferred operation continues it: a
// poll of a stored job or a pause inside T-ready (revision.go).
//
// Each request is built here from durable state alone: the submit goes to
// the attempt's stored origin and the pack's submit path with exactly the
// stored body bytes, whose digest must equal request.sha256; the poll goes
// to the same origin, the pack's poll path and the job id encoded by
// rfc3986-query-value/1; a fetch goes to a result address whose host is in
// both download lists, with no credential. The Transport follows no
// redirect, retries nothing and keeps no cookie: a 3xx comes back as it is
// and is REDIRECT_REFUSED. Every request carries what remains of the
// operation's wall clock: the deadline is fixed once, operation.
// wall_clock_seconds after the operation's first reading, and each request
// is given the deadline less the latest reading the operation has taken, its
// own reading for that request included (sendClock), also bounded by the
// elapsed budget on a monotonic clock. A poll that finds it spent sends nothing and is
// PROVIDER_TIMEOUT. No request goes out at a reading behind the witnessed
// clock floor.
//
// What the provider answers is recorded durably before the operation acts
// on it, each through the three-step write and followed by the after-record
// crash boundary: T-accept (the job id, the answer's status and its submit
// readings), T-ready (the ready time, the result addresses and the ready
// readings) and T-fetched (the bytes of one slot). Fetched bytes are
// published only by a receipt. The outcome that ends the operation, its
// receipt, the counter changes and the stop are one more write (outcome.go
// decides which outcome).
//
// Once the operation has given the Transport a request, every write of it
// that fails (a domain it cannot load, a clock behind the floor, a receipt
// it cannot sign, a save) takes the broker down (halt): the store may still
// hold the attempt admitted or accepted with none of what the provider
// answered, and only a startup decides such an attempt, from durable
// evidence alone (section 7.3). A broker that went on serving could later
// refuse at send, and release, a request the provider received.

// Transport sends one request to the provider and answers its response. It
// never follows a redirect, never retries and holds no cookie or proxy
// credential. ErrNotSent means nothing was sent. A body read failure
// returns the received HTTP status alongside the error. ErrWallClock may
// occur before dispatch or during the exchange.
type Transport interface {
	Send(r Request) (Response, error)
}

// KeyHolder is a Transport that holds the provider keys itself and tells
// whether one is on file under a label. Admission (A8) and the send-time
// recheck refuse CREDENTIAL_POLICY when it holds none under the envelope's
// label. A Transport that is not a KeyHolder holds every key.
type KeyHolder interface {
	HoldsKey(label string) bool
}

// Suspender is a Transport that can pause an operation inside T-ready, just
// before its first fetch: the operation is then answered polling with a
// handle, and a later completion resumes it (formats.md section 14).
type Suspender interface {
	SuspendBeforeFetch() bool
}

// Request is one outbound request. The six members a vector records are
// Op, Method, URL, AuthHeader, ContentType and the digest of Body.
type Request struct {
	Op     string // submit, poll or fetch
	Method string
	URL    string
	// AuthHeader names the header that carries the key on file under
	// KeyLabel; nil sends no credential (a fetch).
	AuthHeader  *string
	KeyLabel    string
	ContentType *string
	// Body is the exact bytes to send; nil sends none.
	Body []byte
	// Timeout is what remains of the operation's wall clock.
	Timeout time.Duration
	// MaxBytes bounds the response body the Transport reads; a longer body
	// may be cut at MaxBytes+1 bytes.
	MaxBytes int64
	// MediaTypes lists the types the fetched slot accepts.
	MediaTypes []string
}

// maxAnswerBytes bounds a submit or poll answer the operation reads.
const maxAnswerBytes = 1 << 20

// operation is one provider operation on the attempt a of the private entry
// e, which the operation commits after every step; before is the entry's
// summary as last committed.
type operation struct {
	b      *Broker
	config Config
	id     string
	env    *rbrecord.Envelope
	e      *Entry
	before Summary
	a      *Attempt
	pack   *Pack
	*operationBudget
	// qualified tells whether the attempt's own qualification establishes
	// its zero-charge outcomes (section 4.2): a trial never does.
	qualified bool
	// sent is set once the operation has given the Transport a request:
	// from then on a write that fails takes the broker down (failed).
	sent bool
}

// sendAttempt runs the send-time recheck and then the provider operation of
// the admitted attempt a of entry e, whose summary as committed is before,
// with the admission's budget, shared by all executions of the attempt.
// On the first recheck failure nothing is sent and the admission is
// refused at send, a write that refuses a reading behind the witnessed clock
// floor. An admission whose wall clock this process no longer holds is
// not its own to send (STALE_OPERATION), and without a Transport nothing can
// be sent (BROKER_DOWN); either changes nothing. Otherwise the submit reads
// the clock again (send): one behind the witnessed floor is CLOCK_ROLLBACK,
// which changes nothing and sends nothing, and an envelope whose validity
// window closed while the recheck ran is refused at send at that reading
// (A7, ENVELOPE_EXPIRED), before anything is sent. The operation takes the wall
// clock a deferred admission kept (takeWallClock) as it gives the Transport
// the submit, or when it writes an outcome, so no later execution sends or
// refuses the attempt again.
func (b *Broker) sendAttempt(s *StoreDoc, id string, e *Entry, before Summary, env *rbrecord.Envelope, a *Attempt,
	clock *admissionClock) Answer {
	mono := b.deps.Monotonic()
	now := b.now()
	validClock := clock.charge(now, mono, clock.limit)
	if v := b.sendRecheck(s, e, env, a, now); v != nil {
		return b.refuseAtSend(s.Config, id, now, e, before, env, a, v)
	}
	switch {
	case clock.limit <= 0:
		return Refuse(rbrecord.StaleOperation)
	case b.deps.Transport == nil:
		return Refuse(rbrecord.BrokerDown)
	}
	pack, code := b.LoadedPack(string(env.Generator.PackSHA256))
	if code != "" || !validClock {
		return Refuse(rbrecord.StoreStale) // unreachable: the recheck loaded it
	}
	o := &operation{b: b, config: s.Config, id: id, env: env, e: e, before: before, a: a, pack: pack,
		operationBudget: &clock.operationBudget, qualified: zeroChargeQualified(s, a)}
	return o.run()
}

// run submits, polls and fetches, and settles.
func (o *operation) run() Answer {
	a, x := o.a, o.pack.Exchange
	body, err := base64.StdEncoding.Strict().DecodeString(a.BodyB64)
	if err != nil || rbjson.ByteDigest(body) != string(a.Request.SHA256) {
		return Refuse(rbrecord.StoreStale) // unreachable: admission stored them
	}
	resp, err := o.send(Request{Op: "submit", Method: "POST", URL: a.Origin + o.pack.SubmitPath,
		AuthHeader: &x.SubmitAuth, ContentType: ptrTo("application/json"), Body: body, MaxBytes: maxAnswerBytes})
	if answered, unsent := o.unsent(err); unsent {
		return answered
	}
	var closed *windowClosed
	if errors.As(err, &closed) {
		// The window closed while the recheck ran: the recheck's refusal
		// of A7 at the submit's own reading, with nothing sent.
		return o.b.refuseAtSend(o.config, o.id, closed.at, o.e, o.before, o.env, a,
			refusedWith(rbrecord.EnvelopeExpired).having(a.Derived))
	}
	if errors.Is(err, ErrNoKey) {
		// The key went between the recheck and the send, and nothing was
		// sent: the refusal at send of the key entry (P4). The request was
		// given to the Transport, so a write of it that fails takes the
		// broker down, as every write of the operation does from then on.
		answered, err := o.b.writeSendRefusal(o.config, o.id, o.now(), o.e, o.before, o.env, a,
			unsupportedWith(rbrecord.CredentialPolicy, a.Derived))
		if err != nil {
			return o.failed(err)
		}
		return answered
	}
	out, acc := JudgeSubmit(resp, err, x, func(status int, members map[string]json.RawMessage) bool {
		return o.pack.Rules.ZeroCharge(o.qualified, status, members)
	})
	if acc == nil {
		return o.finish(out)
	}
	// T-accept.
	a.JobID, a.HTTPStatus, a.Phase = &acc.job, out.HTTP, PhaseAccepted
	o.read("submit", acc.members)
	a.Rev++
	if answered, ok := o.record(); !ok {
		return answered
	}
	if !pollingAddressMatches(acc.members, x, PollURL(a.Origin, x, acc.job)) {
		return o.finish(uncertain(rbrecord.PollURLMismatch, out.HTTP))
	}
	return o.poll(acc.job, a.Rev)
}

// ready records T-ready and goes on to the fetch and the settlement.
func (o *operation) ready(p *polled) Answer {
	a := o.a
	a.ReadyAt, a.ResultURLs, a.Phase = ptrTo(o.now()), p.urls, PhaseReady
	o.read("ready", p.members)
	a.Rev++
	if answered, ok := o.record(); !ok {
		return answered
	}
	if s, ok := o.b.deps.Transport.(Suspender); ok && s.SuspendBeforeFetch() {
		h := o.b.Issue(Deferred{Envelope: o.id, Attempt: a.AttemptID, Rev: a.Rev, Phase: a.Phase,
			operationBudget: *o.operationBudget})
		answered := answer("polling")
		answered.Handle = &h
		answered.EnvelopeState = ptrTo(envelopeState(o.e))
		return answered
	}
	return o.fetchAndSettle()
}

// fetchAndSettle fetches every slot that has an allowed result address,
// storing each output as it comes (T-fetched), and settles.
func (o *operation) fetchAndSettle() Answer {
	findings, answered, ok := o.fetchMissing()
	if !ok {
		return answered
	}
	return o.settle(findings)
}

// fetchMissing fetches every slot that has an allowed result address and no
// stored output yet, storing each output as it comes (T-fetched), and
// answers the ready-evidence and fetch findings in slot order. A write that
// fails ends the operation with its answer (ok false).
func (o *operation) fetchMissing() (findings []rbrecord.Code, answered Answer, ok bool) {
	a := o.a
	if len(a.ResultURLs) != len(a.Slots) {
		findings = append(findings, rbrecord.OutputCountMismatch)
	}
	for i, slot := range a.Slots {
		if i >= len(a.ResultURLs) {
			break
		}
		if _, stored := a.Outputs[slot]; stored {
			continue
		}
		address := a.ResultURLs[i]
		if !ResultHostAllowed(address, o.env.Hosts.Download, o.pack.DownloadHosts) {
			findings = append(findings, rbrecord.DownloadHostNotAllowed)
			continue
		}
		resp, err := o.send(Request{Op: "fetch", Method: "GET", URL: address, MaxBytes: o.pack.MaxOutputBytes, MediaTypes: a.SlotTypes[slot]})
		if answered, unsent := o.unsent(err); unsent {
			return nil, answered, false
		}
		code, stored := JudgeFetch(resp, err, a.SlotTypes[slot], o.pack.MaxOutputBytes)
		if stored == nil {
			findings = append(findings, code)
			continue
		}
		a.Outputs[slot] = *stored
		if answered, ok := o.record(); !ok {
			return nil, answered, false
		}
	}
	return findings, Answer{}, true
}

// settle is the settlement of section 8 from the ready readings, in one
// write with its receipt.
func (o *operation) settle(findings []rbrecord.Code) Answer {
	a, e := o.a, o.e
	shape := rbpack.Body{Images: a.Shape.Images, Width: a.Shape.Width, Height: a.Shape.Height, Tier: a.Shape.Tier,
		Derived: a.Shape.Derived, References: a.Shape.References, Format: a.Shape.Format}
	s := o.pack.Rules.Settle(shape, a.Readings, int64(e.Counters.Settled), a.EvidenceExhausted)
	status, code := ReadyOutcome(s, findings)
	outputs := storedOutputs(a)
	r := attemptReceipt(o.env, a, o.pack.Exchange.CostPath)
	r.Status, r.Outputs = &status, outputs
	r.Delivery = ptrTo(Delivery(len(outputs), len(a.Slots)))
	if status == "uncertain" {
		a.Phase = PhaseUnreadable
		a.SlotsLeft--
		r.Units.Reserved = rbrecord.Count(a.Reserved)
	} else {
		e.Counters.ReservedOpen -= rbrecord.Count(a.Reserved)
		e.Counters.Settled += rbrecord.Count(s.Settled)
		a.Reserved, a.Phase, a.SlotsLeft = 0, PhaseSettled, 0
		r.Units.Settled, r.Units.Overrun = rbrecord.Count(s.Settled), rbrecord.Count(s.Overrun)
	}
	return o.conclude(r, code)
}

// finish ends the operation on a submit or poll outcome: uncertain with the
// reservation kept and the attempt's job, if any, kept for recovery; or
// refused, a qualified zero-charge answer, with its units released and the
// attempt discharged. The call stays consumed either way. An uncertain
// outcome identical to the attempt's latest uncertain receipt appends
// nothing (revision.go); a later uncertain receipt than the attempt's first
// is a general receipt, which needs a free general slot.
func (o *operation) finish(out outcome) Answer {
	a, e := o.a, o.e
	if answered, ok := o.identical(out); ok {
		return answered
	}
	general := out.Status != "refused" && len(a.Receipts) > 0
	if general {
		if answered, done := o.room(); done {
			return answered
		}
	}
	if out.HTTP != nil {
		a.HTTPStatus = out.HTTP
	}
	r := attemptReceipt(o.env, a, o.pack.Exchange.CostPath)
	r.Status = &out.Status
	if out.Status == "refused" {
		e.Counters.ReservedOpen -= rbrecord.Count(a.Reserved)
		a.Reserved, a.Phase, a.SlotsLeft = 0, PhaseRefused, 0
	} else {
		a.Phase = PhaseUncertain
		if !general {
			a.SlotsLeft--
		}
		r.Units.Reserved = rbrecord.Count(a.Reserved)
	}
	return o.conclude(r, out.Code)
}

// conclude appends the attempt's receipt r with code in the attempt's own
// reserved slot, stopping the envelope for a code that stops, and commits it
// with the attempt's changes.
func (o *operation) conclude(r rbrecord.Receipt, code rbrecord.Code) Answer {
	a, e := o.a, o.e
	if a.SlotsLeft < 0 || int64(e.Counters.ReservedOpen) < 0 {
		// Unreachable on an entry the witness agrees with: an admission
		// holds its slots and its reservation until it is discharged.
		return o.failed(refusal(rbrecord.StoreStale))
	}
	stopBy := ""
	if code != "" {
		r.Code = &code
		if stopping[code] {
			stopBy = "broker"
		}
	}
	now := o.now()
	receipt, err := o.b.appendReceipt(o.config, now, e, r, stopBy)
	if err != nil {
		return o.failed(err)
	}
	a.Receipts = append(a.Receipts, int64(len(e.Receipts)))
	a.Rev++
	if err := o.commit(now); err != nil {
		return o.failed(err)
	}
	answered := answer("receipt")
	if code != "" {
		answered.Code = &code
	}
	answered.EnvelopeState = ptrTo(envelopeState(e))
	answered.Receipts = append(answered.Receipts, receipt)
	return answered
}

// record commits what the provider answered and passes the after-record
// crash boundary. A write that fails ends the operation with its answer.
func (o *operation) record() (Answer, bool) {
	if err := o.commit(o.now()); err != nil {
		return o.failed(err), false
	}
	o.b.checkpoint(AfterRecord)
	return Answer{}, true
}

// failed answers a write of the operation that failed: the write's own
// answer (refusedBy) before the operation gave the Transport a request, and
// BROKER_DOWN with the broker taken down (halt) from then on, whatever
// failed.
func (o *operation) failed(err error) Answer {
	var h *halted
	if o.sent && !errors.As(err, &h) {
		err = o.b.halt(err)
	}
	return refusedBy(err)
}

// commit writes the private entry with the attempt through the three-step
// write, refusing an entry that changed since the operation last wrote it.
// The write decides the attempt, so a wall clock its admission kept is taken.
func (o *operation) commit(now string) error {
	o.e.Attempts[o.a.AttemptID] = Valid(*o.a)
	if err := o.b.commitEntry(o.id, now, o.before, o.e); err != nil {
		return err
	}
	o.b.takeWallClock(o.id, o.a.AttemptID)
	before, err := Summarize(o.id, o.e)
	if err != nil {
		return err
	}
	o.before = before
	return nil
}

// send sends one request with what remains of the wall clock, and sends
// nothing once it has run out. It reads the clock afresh for each request,
// just before it is sent (sendClock), and the request's timeout is the
// deadline less the later of that reading and the latest the operation took
// before it: a reading behind an earlier one, legal while it is not behind
// the floor, never gives a request more than the wall clock that remained
// (at most operation.wall_clock_seconds), and the window check below still
// judges the submit at its own reading. A reading behind the witnessed
// clock floor sends nothing (errBehindFloor): the floor is the witness's,
// global to every envelope, so another operation's write that raised it
// while this one ran counts, and a reading this operation saved or wrote
// never does. The operation holds the write lock for the checks (clocked)
// and lets it go only while the Transport has the request (outside), so
// other envelopes write meanwhile and every later reading of the operation
// is taken after their writes. It sends
// nothing either once the broker is down (errDown): another operation's
// halt, or a crash, may have come while this one ran, since begin checks the
// down state only at its start. Both are read under the lock that halt and
// Crash take to set the down state, with nothing after them but the
// arithmetic of the request, so a halt recorded before the check stops the
// send, and one recorded after it comes after the send began. The submit is
// sent only while the envelope's validity window (A7) is open at that
// reading (windowClosed): the recheck ran at an earlier one. The first
// request given to the Transport takes the wall clock its admission kept.
func (o *operation) send(r Request) (Response, error) {
	if err := o.prepareSend(&r); err != nil {
		return Response{}, err
	}
	var resp Response
	var err error
	o.b.outside(func() { resp, err = o.b.deps.Transport.Send(r) })
	if o.b.Down() {
		return Response{}, errDown
	}
	return resp, err
}

// prepareSend charges both clocks and consumes the admission under the same
// state lock. There is no subsequent wait for a credential write before Send.
func (o *operation) prepareSend(r *Request) error {
	o.b.state.Lock()
	defer o.b.state.Unlock()
	reading, err := o.b.sendClockLocked()
	r.Timeout = o.remainingAt(reading, o.b.deps.Monotonic())
	if err != nil {
		return err
	}
	if r.Op == "submit" && !inWindow(o.env, reading) {
		return &windowClosed{at: reading}
	}
	if r.Timeout <= 0 {
		return ErrWallClock
	}
	r.KeyLabel = o.a.Snapshot.KeyLabel
	if r.AuthHeader == nil {
		r.KeyLabel = ""
	}
	if !o.sent {
		o.b.handles.takeWallClock(o.id, o.a.AttemptID)
	}
	o.sent = true
	return nil
}

// now returns the actual wall reading for the record and charges it to the
// operation. The witness and validity checks always use the actual reading.
func (o *operation) now() string {
	reading := o.b.now()
	o.remainingAt(reading, o.b.deps.Monotonic())
	return reading
}

func (o *operationBudget) remainingAt(reading string, mono time.Time) time.Duration {
	wall, err := ParseTime(reading)
	if err != nil {
		o.observeElapsed(mono)
		return 0
	}
	return o.remaining(wall, mono)
}

type operationBudget struct {
	Deadline time.Time
	// latest is the latest clock reading the operation has taken, from its
	// first: what remains of its wall clock is measured from it, never from
	// an earlier reading.
	latest time.Time
	// elapsedDeadline can only move earlier, even if the wall clock reverses.
	elapsedDeadline time.Time
	latestMono      time.Time // high-water mark of elapsed-clock readings
}

// charge records both clocks even when a gate later refuses the operation.
func (d *operationBudget) charge(now string, mono time.Time, limit time.Duration) bool {
	if d.elapsedDeadline.IsZero() {
		d.elapsedDeadline = mono.Add(limit)
	}
	wall, err := ParseTime(now)
	if err != nil {
		d.observeElapsed(mono)
		return false
	}
	if d.Deadline.IsZero() {
		d.Deadline = wall.Add(limit)
	}
	d.remaining(wall, mono)
	return true
}

// remaining tightens the elapsed deadline whenever the wall clock leaves
// less time. Subsequent requests and pauses consume that shorter budget.
func (o *operationBudget) remaining(wall, mono time.Time) time.Duration {
	o.observeElapsed(mono)
	mono = o.latestMono
	if wall.After(o.latest) {
		o.latest = wall
	}
	if end := mono.Add(o.Deadline.Sub(o.latest)); end.Before(o.elapsedDeadline) {
		o.elapsedDeadline = end
	}
	return o.elapsedDeadline.Sub(mono)
}

func (o *operationBudget) observeElapsed(mono time.Time) {
	if mono.After(o.latestMono) {
		o.latestMono = mono
	}
}

var (
	// errDown is a request the operation did not give the Transport
	// because the broker went down after the operation began.
	errDown = errors.New("rbstate: the broker went down while the operation ran; the request was not sent")
	// errBehindFloor is a request the operation did not give the Transport
	// because the clock read earlier than the witnessed clock floor.
	errBehindFloor = fmt.Errorf("%w: the clock is behind the witnessed floor; the request was not sent", ErrClockRollback)
)

// windowClosed is a submit the operation did not give the Transport because
// the envelope's validity window was closed at the clock reading at, taken
// for it after the send-time recheck.
type windowClosed struct{ at string }

func (w *windowClosed) Error() string {
	return "rbstate: the envelope's validity window closed before the submit; the request was not sent"
}

// unsent answers a request send did not give the Transport, and ok false for
// any other result. A broker that went down (errDown) answers BROKER_DOWN
// and the operation writes nothing: only a startup decides what the domains
// hold. A clock behind the floor (errBehindFloor) ends the operation as a
// write behind the floor does (failed): CLOCK_ROLLBACK with nothing written
// before the operation's first request, and the broker taken down after it.
func (o *operation) unsent(err error) (Answer, bool) {
	switch {
	case errors.Is(err, errDown):
		return failed(err), true
	case errors.Is(err, errBehindFloor):
		return o.failed(err), true
	}
	return Answer{}, false
}

// read records the usage readings of an answer in phase against the
// envelope's evidence budget, setting the attempt's evidence latch when the
// budget runs out.
func (o *operation) read(phase string, members map[string]json.RawMessage) {
	e, a := o.e, o.a
	ev := o.pack.Rules.Readings(phase, members, max(0, o.config.Limits.EvidenceBytesPerEnvelope-e.EvidenceBytes))
	a.Readings = append(a.Readings, ev.Readings...)
	e.EvidenceBytes += ev.BytesUsed
	a.EvidenceExhausted = a.EvidenceExhausted || ev.Exhausted
}

// AfterRecord is the crash boundary just after a provider answer is
// recorded durably.
const AfterRecord = "after-record"

// storedOutputs are the outputs stored for the attempt a, in slot order: what
// its next receipt publishes.
func storedOutputs(a *Attempt) []rbrecord.PublishedOutput {
	outputs := make([]rbrecord.PublishedOutput, 0, len(a.Slots))
	for _, slot := range a.Slots {
		if out, ok := a.Outputs[slot]; ok {
			outputs = append(outputs, rbrecord.PublishedOutput{Slot: rbrecord.Identifier(slot),
				SHA256: rbrecord.Digest(out.SHA256), MediaType: out.MediaType, Size: rbrecord.Count(out.Size)})
		}
	}
	return outputs
}

// attemptReceipt is the attempt receipt of a as it stands: its identity,
// digests, packs, model and slots, its provider facts (the job reference
// and the last answer's status), its usage (provider-reported once a ready
// reading exists, derived otherwise, the attempt being possibly sent) with
// the last ready reading at costPath as its cost, and the units it declared and
// derived, none reserved, settled or overrun until the caller says so.
func attemptReceipt(env *rbrecord.Envelope, a *Attempt, costPath string) rbrecord.Receipt {
	slots := make([]rbrecord.Identifier, 0, len(a.Slots))
	for _, s := range a.Slots {
		slots = append(slots, rbrecord.Identifier(s))
	}
	provider := &rbrecord.Provider{HTTPStatus: a.HTTPStatus}
	if a.JobID != nil {
		provider.JobRef = ptrTo(rbrecord.Digest(rbjson.ByteDigest([]byte(*a.JobID))))
	}
	usage := rbrecord.Usage{Source: "derived", Readings: make([]rbrecord.Reading, 0, len(a.Readings))}
	var cost *rbrecord.Reading
	for _, r := range a.Readings {
		reading := rbrecord.Reading{Path: r.Path, Unit: r.Unit, Value: r.Value, Valid: r.Valid, Phase: r.Phase}
		usage.Readings = append(usage.Readings, reading)
		if r.Phase == "ready" {
			usage.Source = "provider-reported"
			if r.Path == costPath {
				cost = &reading
			}
		}
	}
	terms := a.Snapshot.Terms
	return rbrecord.Receipt{
		Kind: "attempt", AttemptID: ptrTo(rbrecord.Identifier(a.AttemptID)),
		IntentID: ptrTo(rbrecord.Identifier(a.IntentID)), Request: &a.Request, Packs: &a.Packs, Model: &a.Model,
		OutputSlots: slots, Provider: provider, Cost: cost,
		Units: &rbrecord.Units{Unit: env.Unit, Declared: rbrecord.Count(a.Declared),
			Derived: ptrTo(rbrecord.Count(a.Derived))},
		Usage: usage, Terms: &terms, KeyLabel: ptrTo(rbrecord.Identifier(a.Snapshot.KeyLabel)),
	}
}
