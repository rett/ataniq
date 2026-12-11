package rbstate

import (
	"maps"
	"slices"
	"testing"

	"ataniq/internal/renderbroker/rbrecord"
)

// The status, read and stop tests send gate requests on renv-a
// (admit_test.go), signed with its gate key, through the scripted transport
// of provider_test.go.

// gateRequest signs a gate request of format on renv-a with members,
// issued now.
func (e *admitEnv) gateRequest(t *testing.T, format string, members map[string]any) []byte {
	t.Helper()
	r := map[string]any{"format": format, "envelope": map[string]any{"id": "renv-a", "sha256": e.digest},
		"issued_at": e.m.now}
	maps.Copy(r, members)
	return sealLaunch(t, r, e.gate)
}

// status asks for attempt's status after known (nil: genesis).
func (e *admitEnv) status(t *testing.T, attempt string, known any, deferred bool) Answer {
	t.Helper()
	return e.b.Status(e.gateRequest(t, "render-status/1", map[string]any{"attempt_id": attempt, "known_head": known}), deferred)
}

// headAt is the head that names the stored receipt at sequence.
func (e *admitEnv) headAt(t *testing.T, sequence int64) map[string]any {
	t.Helper()
	return map[string]any{"sequence": sequence, "sha256": recordDigest(t, e.entry(t).Receipts[sequence-1])}
}

// answers checks an answer that appends nothing: kind and code, the stored
// sequences it returns, next_sequence (0 for none) and the envelope state.
func answers(t *testing.T, a Answer, kind string, c rbrecord.Code, returned []int64, more int64, state string) {
	t.Helper()
	if a.Kind != kind || code(a) != c || len(a.Receipts) != 0 || !slices.Equal(a.Returned, returned) ||
		(more == 0) != (a.NextSequence == nil) || (a.NextSequence != nil && *a.NextSequence != more) ||
		a.EnvelopeState == nil || *a.EnvelopeState != state {
		t.Fatalf("answer %s %q (%v) returned %v next %v in %v, want %s %q returned %v next %d in %s", a.Kind, code(a),
			a.Err, a.Returned, a.NextSequence, a.EnvelopeState, kind, c, returned, more, state)
	}
}

// appended checks an answer that appends one receipt at sequence with code,
// returning the stored sequences returned, and returns the receipt.
func (e *admitEnv) appended(t *testing.T, a Answer, sequence int64, c rbrecord.Code, returned []int64, state string) *rbrecord.Receipt {
	t.Helper()
	if a.Kind != "receipt" || code(a) != c || len(a.Receipts) != 1 || !slices.Equal(a.Returned, returned) ||
		a.EnvelopeState == nil || *a.EnvelopeState != state {
		t.Fatalf("answer %s %q (%v) with %d receipts returned %v in %v, want a %q receipt returning %v in %s",
			a.Kind, code(a), a.Err, len(a.Receipts), a.Returned, a.EnvelopeState, c, returned, state)
	}
	r := verifiedBy[*rbrecord.Receipt](t, e.signer, a.Receipts[0])
	if int64(r.Sequence) != sequence || (c == "") != (r.Code == nil) || (r.Code != nil && *r.Code != c) {
		t.Fatalf("receipt %+v, want sequence %d code %q", r, sequence, c)
	}
	s, w := e.m.docs(t)
	if err := EnvelopeAgrees(s, w, "renv-a"); err != nil || !w.Envelopes["renv-a"].Current.Committed {
		t.Fatalf("witness: %v", err)
	}
	return r
}

// fetchFailed launches att-1, whose fetch fails: receipt 1, settled
// FETCH_FAILED with nothing delivered.
func fetchFailed(t *testing.T, e *admitEnv) {
	t.Helper()
	e.m.transport.script(submitted("job-1"), ready("job-1", resultURL), answered(500, ""))
	r := e.provided(t, e.send(t, "att-1", "intent-1", nil, false), 1, rbrecord.FetchFailed, "settled", "open")
	if *r.Delivery != "none" || len(r.Outputs) != 0 {
		t.Fatalf("receipt %+v", r)
	}
}

func TestStatus(t *testing.T) {
	t.Run("an uncertain job is polled and the catch-up returned", func(t *testing.T) {
		e := newAdmitEnv(t, nil)
		timedOut(t, e, "job-1")
		e.m.transport.script()
		e.tick("2026-12-15T01:00:00Z") // after the expiry the job is still polled
		n := e.m.transport
		n.script(ready("job-1", resultURL), fetched("image/png", outputPNG))
		r := e.appended(t, e.status(t, "att-1", nil, false), 2, "", []int64{1}, "open")
		sends(t, n, "poll", "fetch")
		n.script()
		if *r.Status != "settled" || r.Units.Settled != 1 || *r.Delivery != "complete" || len(r.Outputs) != 1 {
			t.Fatalf("receipt %+v", r)
		}
		// Settled and delivered: the stored receipts, in order, and nothing
		// sent or written.
		answers(t, e.unchanged(t, func() Answer { return e.status(t, "att-1", nil, false) }), "stored", "", []int64{1, 2}, 0, "open")
		answers(t, e.unchanged(t, func() Answer { return e.status(t, "att-1", e.headAt(t, 2), false) }), "stored", "", []int64{2}, 0, "open")
		sends(t, n)
	})

	t.Run("an unchanged outcome appends nothing", func(t *testing.T) {
		e := newAdmitEnv(t, nil)
		timedOut(t, e, "job-1")
		e.m.transport.script()
		e.m.transport.script(step{err: ErrWallClock})
		answers(t, e.unchanged(t, func() Answer { return e.status(t, "att-1", e.headAt(t, 1), false) }), "stored", "", []int64{1}, 0, "open")
		e.m.transport.script(answered(503, ""))
		r := e.appended(t, e.status(t, "att-1", e.headAt(t, 1), false), 2, rbrecord.PollFailed, nil, "open")
		if *r.Status != "uncertain" || r.Units.Reserved != 1 {
			t.Fatalf("receipt %+v", r)
		}
	})

	t.Run("the catch-up pages and orders an older attempt's receipt", func(t *testing.T) {
		e := newAdmitEnv(t, nil)
		timedOut(t, e, "job-1")
		e.m.transport.script()
		for i, id := range []string{"att-2", "att-3"} {
			e.m.transport.script(submitted("job-x"), step{err: ErrConnectionLost})
			e.provided(t, e.send(t, id, "intent-"+id, nil, false), int64(i+2), rbrecord.PollFailed, "uncertain", "open")
		}
		e.configure(t, func(c *Config) { c.Limits.HistoryPage = 1 })
		e.m.transport.script(step{err: ErrWallClock})
		answers(t, e.status(t, "att-1", e.headAt(t, 1), false), "stored", "", []int64{1, 2}, 3, "open")
		e.m.transport.script(step{err: ErrConnectionLost})
		answers(t, e.unchanged(t, func() Answer { return e.status(t, "att-2", nil, false) }), "stored", "", []int64{1, 2}, 2, "open")
		sends(t, e.m.transport, "poll")
	})

	t.Run("a known head that forks appends RECEIPT_FORK", func(t *testing.T) {
		for name, at := range map[string]int64{"another digest": 1, "beyond the ledger": 2} {
			t.Run(name, func(t *testing.T) {
				e := newAdmitEnv(t, nil)
				timedOut(t, e, "job-1")
				e.m.transport.script()
				known := map[string]any{"sequence": at, "sha256": "sha256:" + string(make64('0'))}
				r := e.appended(t, e.status(t, "att-1", known, false), 2, rbrecord.ReceiptFork, nil, "stopped")
				sends(t, e.m.transport)
				d := r.StopDetail
				if r.Kind != "stop" || d.By != "broker" || d.Code != rbrecord.ReceiptFork || d.AtSequence == nil ||
					*d.AtSequence != at || d.EvidenceSHA256 != nil {
					t.Fatalf("stop %+v", d)
				}
				if s := e.entry(t).Stopped; len(s) != 1 || s[0] != (Stop{Code: "RECEIPT_FORK", Sequence: 2, By: "broker"}) {
					t.Fatalf("stops %+v", s)
				}
			})
		}
	})

	t.Run("a wrong envelope digest appends ENVELOPE_DIGEST_MISMATCH", func(t *testing.T) {
		e := newAdmitEnv(t, nil)
		timedOut(t, e, "job-1")
		e.m.transport.script()
		wire := e.gateRequest(t, "render-status/1", map[string]any{"attempt_id": "att-1", "known_head": nil,
			"envelope": map[string]any{"id": "renv-a", "sha256": "sha256:" + string(make64('a'))}})
		r := e.appended(t, e.b.Status(wire, false), 2, rbrecord.EnvelopeDigestMismatch, nil, "stopped")
		if r.StopDetail.By != "broker" || r.StopDetail.EvidenceSHA256 == nil || string(*r.StopDetail.EvidenceSHA256) != recordDigest(t, wire) {
			t.Fatalf("stop %+v", r.StopDetail)
		}
		sends(t, e.m.transport)
	})

	t.Run("an admission with no receipt is in flight", func(t *testing.T) {
		e := newAdmitEnv(t, nil)
		e.admitted(t, e.send(t, "att-1", "intent-1", nil, true))
		answers(t, e.unchanged(t, func() Answer { return e.status(t, "att-1", nil, false) }), "pending", rbrecord.AttemptInFlight, []int64{}, 0, "open")
		answers(t, e.unchanged(t, func() Answer { return e.status(t, "att-1", nil, true) }), "pending", rbrecord.AttemptInFlight, []int64{}, 0, "open")
	})

	t.Run("a deferred status issues a poll handle", func(t *testing.T) {
		e := newAdmitEnv(t, nil)
		timedOut(t, e, "job-1")
		e.m.transport.script()
		a := e.unchanged(t, func() Answer { return e.status(t, "att-1", nil, true) })
		answers(t, a, "polling", "", []int64{1}, 0, "open")
		if a.Handle == nil {
			t.Fatal("no handle")
		}
		d, c := e.b.Handle(*a.Handle)
		if c != "" || d.Envelope != "renv-a" || d.Attempt != "att-1" || d.Phase != PhaseUncertain || d.Rev != e.attempt(t, "att-1").Rev {
			t.Fatalf("deferred %+v %q", d, c)
		}
		sends(t, e.m.transport)
		e.m.transport.script(ready("job-1", resultURL), fetched("image/png", outputPNG))
		e.provided(t, e.b.Complete(*a.Handle), 2, "", "settled", "open")
	})

	t.Run("refusals change nothing", func(t *testing.T) {
		e := newAdmitEnv(t, nil)
		timedOut(t, e, "job-1")
		e.m.transport.script()
		other := newEdSigner(9)
		for name, c := range map[string]struct {
			code rbrecord.Code
			wire func() []byte
		}{
			"malformed": {rbrecord.Malformed, func() []byte { return []byte(`{"format": "render-status/1"}`) }},
			"unknown envelope": {rbrecord.EnvelopeUnknown, func() []byte {
				return e.gateRequest(t, "render-status/1", map[string]any{"attempt_id": "att-1", "known_head": nil,
					"envelope": map[string]any{"id": "renv-z", "sha256": e.digest}})
			}},
			"bad signature": {rbrecord.BadSignature, func() []byte {
				return sealLaunch(t, map[string]any{"format": "render-status/1", "attempt_id": "att-1", "known_head": nil,
					"envelope": map[string]any{"id": "renv-a", "sha256": e.digest}, "issued_at": e.m.now}, other)
			}},
			"unknown attempt": {rbrecord.AttemptUnknown, func() []byte {
				return e.gateRequest(t, "render-status/1", map[string]any{"attempt_id": "att-9", "known_head": nil})
			}},
		} {
			t.Run(name, func(t *testing.T) {
				want(t, e.unchanged(t, func() Answer { return e.b.Status(c.wire(), false) }), "error", c.code)
			})
		}
		sends(t, e.m.transport)
		e.change(t, func(_ *StoreDoc, w *WitnessDoc) { w.Envelopes["renv-a"].Quarantine = ptr("STORE_STALE") })
		want(t, e.unchanged(t, func() Answer { return e.status(t, "att-1", nil, false) }), "error", rbrecord.Quarantined)
	})

	t.Run("a trial attempt is never recovered", func(t *testing.T) {
		e := newAdmitEnv(t, func(r map[string]any) {
			r["purpose"] = "qualification-trial"
			r["caps"] = map[string]any{"per_call_units": 3, "aggregate_units": 4, "max_calls": 4}
		})
		timedOut(t, e, "job-1")
		e.m.transport.script()
		want(t, e.unchanged(t, func() Answer { return e.status(t, "att-1", nil, false) }), "error", rbrecord.TrialRecoveryUnqualified)
		want(t, e.unchanged(t, func() Answer { return e.status(t, "att-1", nil, true) }), "error", rbrecord.TrialRecoveryUnqualified)
		sends(t, e.m.transport)
	})

	t.Run("a refetch publishes in a reserved slot", func(t *testing.T) {
		e := newAdmitEnv(t, nil)
		fetchFailed(t, e)
		e.m.transport.script()
		e.tick("2026-12-09T10:05:00Z")
		e.m.transport.script(fetched("image/png", outputPNG))
		r := e.appended(t, e.status(t, "att-1", nil, false), 2, "", []int64{1}, "open")
		sends(t, e.m.transport, "fetch")
		if *r.Status != "settled" || r.Units.Settled != 0 || r.Units.Reserved != 0 || *r.Delivery != "complete" ||
			len(r.Outputs) != 1 || r.Cumulative.Settled != 1 {
			t.Fatalf("receipt %+v", r)
		}
		if a := e.attempt(t, "att-1"); a.SlotsLeft != 0 || a.PubPending == nil || *a.PubPending || a.Phase != PhaseSettled {
			t.Fatalf("attempt %+v", a)
		}
		answers(t, e.unchanged(t, func() Answer { return e.status(t, "att-1", nil, false) }), "stored", "", []int64{1, 2}, 0, "open")
	})

	t.Run("a refetch reserves its slot before the first byte", func(t *testing.T) {
		e := newAdmitEnv(t, nil)
		fetchFailed(t, e)
		e.m.transport.script()
		e.tick("2026-12-09T10:05:00Z")
		e.m.transport.script()
		e.m.crashAt = AfterStore
		func() {
			defer func() {
				if r := recover(); r == nil {
					t.Fatal("no crash")
				} else if _, ok := r.(crash); !ok {
					panic(r)
				}
			}()
			e.status(t, "att-1", nil, false)
		}()
		sends(t, e.m.transport)
		if a := e.attempt(t, "att-1"); a.SlotsLeft != 1 || a.PubPending == nil || !*a.PubPending || len(a.Receipts) != 1 {
			t.Fatalf("attempt %+v", a)
		}
		// The next process's status reuses the reservation, even with no
		// general slot left.
		e.b = e.start()
		e.configure(t, func(c *Config) { c.Limits.MaxReceiptsPerEnvelope = 4 })
		e.m.transport.script(fetched("image/png", outputPNG))
		e.appended(t, e.status(t, "att-1", nil, false), 2, "", []int64{1}, "open")
		if a := e.attempt(t, "att-1"); a.SlotsLeft != 0 || *a.PubPending {
			t.Fatalf("attempt %+v", a)
		}
	})

	t.Run("an expired result releases a pending reservation", func(t *testing.T) {
		e := newAdmitEnv(t, nil)
		fetchFailed(t, e)
		e.m.transport.script()
		answers(t, e.unchanged(t, func() Answer {
			e.tick("2026-12-09T10:20:00Z")
			return e.status(t, "att-1", nil, false)
		}), "stored", rbrecord.ResultExpired, []int64{1}, 0, "open")
		e.commit(t, "renv-a", func(entry *Entry) {
			a, _, _ := entry.Attempt("att-1")
			a.SlotsLeft, a.PubPending = 1, ptr(true)
			entry.Attempts["att-1"] = Valid(*a)
		})
		e.tick("2026-12-09T10:30:00Z")
		before := e.entry(t)
		answers(t, e.status(t, "att-1", nil, false), "stored", rbrecord.ResultExpired, []int64{1}, 0, "open")
		sends(t, e.m.transport)
		after := e.entry(t)
		a := e.attempt(t, "att-1")
		if a.SlotsLeft != 0 || *a.PubPending || len(after.Receipts) != len(before.Receipts) {
			t.Fatalf("attempt %+v", a)
		}
		if _, w := e.m.docs(t); *w.LastTime != "2026-12-09T10:30:00Z" {
			t.Fatalf("floor %s", *w.LastTime)
		}
		e.tick("2026-12-09T10:25:00Z")
		want(t, e.unchanged(t, func() Answer { return e.status(t, "att-1", nil, false) }), "error", rbrecord.ClockRollback)
	})

	t.Run("a refetch needs a slot before anything is fetched", func(t *testing.T) {
		e := newAdmitEnv(t, nil)
		fetchFailed(t, e)
		e.m.transport.script()
		e.configure(t, func(c *Config) { c.Limits.MaxReceiptsPerEnvelope = 3 })
		r := e.appended(t, e.status(t, "att-1", nil, false), 2, rbrecord.ReceiptCapReached, []int64{1}, "stopped")
		if r.Kind != "stop" {
			t.Fatalf("receipt %+v", r)
		}
		answers(t, e.unchanged(t, func() Answer { return e.status(t, "att-1", nil, false) }), "stored", rbrecord.ReceiptLimit, []int64{1, 2}, 0, "stopped")
		sends(t, e.m.transport)
		if a := e.attempt(t, "att-1"); a.SlotsLeft != 0 || a.PubPending != nil {
			t.Fatalf("attempt %+v", a)
		}
	})
}

// make64 is 64 copies of c.
func make64(c byte) []byte {
	b := make([]byte, 64)
	for i := range b {
		b[i] = c
	}
	return b
}
