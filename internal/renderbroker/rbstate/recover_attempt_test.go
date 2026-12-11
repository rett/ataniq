package rbstate

import (
	"bytes"
	"encoding/json"
	"slices"
	"testing"

	"ataniq/internal/renderbroker/rbjson"
	"ataniq/internal/renderbroker/rbrecord"
)

// The attempt recovery tests crash renv-a (admit_test.go) at each point an
// attempt can be left owing a receipt and start the process up again: the
// startup appends the recovery receipt of formats.md section 7.3, writes it
// in three steps and publishes it once.

// recovering starts the process up again and requires a completed startup
// that recovered n receipts with code c ("" for none), up and not deferred.
// It answers the receipts, verified, and their wire bytes.
func (e *admitEnv) recovering(t *testing.T, c rbrecord.Code, n int) ([]*rbrecord.Receipt, []json.RawMessage) {
	t.Helper()
	a := e.b.Restart()
	if a.Kind != "recovered" || code(a) != c || len(a.Receipts) != n || len(a.Returned) > 0 || e.b.Down() ||
		e.b.Deferred() {
		t.Fatalf("startup %s %q (%v) with %d receipts, down %v, want recovered %q with %d", a.Kind, code(a), a.Err,
			len(a.Receipts), e.b.Down(), c, n)
	}
	out := make([]*rbrecord.Receipt, 0, n)
	for _, wire := range a.Receipts {
		out = append(out, verifiedBy[*rbrecord.Receipt](t, e.signer, wire))
	}
	return out, a.Receipts
}

// agreed requires renv-a's store entry to equal the witness's current
// summary, committed, with full verification passing and the clock floor
// at floor.
func (e *admitEnv) agreed(t *testing.T, floor string) {
	t.Helper()
	s, w := e.m.docs(t)
	we := w.Envelopes["renv-a"]
	if err := EnvelopeAgrees(s, w, "renv-a"); err != nil || !we.Current.Committed || we.Quarantine != nil {
		t.Fatalf("witness %+v: %v", we, err)
	}
	if f := FullVerify(e.signer, "renv-a", s.Envelopes["renv-a"], we.Current); f != nil {
		t.Fatalf("full verification: %v", f)
	}
	if w.LastTime == nil || *w.LastTime != floor || s.LastTime == nil || *s.LastTime != floor {
		t.Fatalf("clock floor %v, store clock %v, want %s", w.LastTime, s.LastTime, floor)
	}
}

// crashAfterSend is a transport that sends and then crashes before any
// answer is recorded.
type crashAfterSend struct{ *scripted }

func (c crashAfterSend) Send(r Request) (Response, error) {
	_, _ = c.scripted.Send(r)
	panic(crash{})
}

// sentThenCrashed launches att-1 at 10:00 through a transport that crashes
// after the send, and leaves the process crashed.
func sentThenCrashed(t *testing.T) *admitEnv {
	t.Helper()
	e := newAdmitEnv(t, nil)
	e.m.transport.script(submitted("job-1"))
	deps := e.m.deps()
	deps.Packs, deps.Signer, deps.Transport = e.packs, e.signer, crashAfterSend{e.m.transport}
	e.b = New(deps)
	crashed(t, func() { e.send(t, "att-1", "intent-1", nil, false) })
	if len(e.m.transport.sent) != 1 {
		t.Fatalf("%d requests sent", len(e.m.transport.sent))
	}
	e.b.Crash()
	e.b = e.start()
	return e
}

// unsentThenCrashed admits att-1 at 10:00 and crashes after its store
// commit, before the witness commit and before anything is sent.
func unsentThenCrashed(t *testing.T) *admitEnv {
	t.Helper()
	e := newAdmitEnv(t, nil)
	e.m.transport.script()
	e.m.crashAt = AfterStore
	crashed(t, func() { e.send(t, "att-1", "intent-1", nil, false) })
	if len(e.m.transport.sent) != 0 {
		t.Fatalf("%d requests sent", len(e.m.transport.sent))
	}
	e.b.Crash()
	e.b = e.start()
	return e
}

// outcomeUnknown requires r to be att-1's recovery receipt
// RESTART_OUTCOME_UNKNOWN at sequence 1: uncertain, possibly sent, the call
// and the unit kept.
func outcomeUnknown(t *testing.T, r *rbrecord.Receipt) {
	t.Helper()
	if r.Kind != "attempt" || r.AttemptID == nil || *r.AttemptID != "att-1" || r.Sequence != 1 ||
		r.Status == nil || *r.Status != "uncertain" || r.Code == nil || *r.Code != rbrecord.RestartOutcomeUnknown ||
		r.Provider == nil || r.Provider.JobRef != nil || r.Provider.HTTPStatus != nil ||
		r.Usage.Source != "derived" || r.Units == nil || r.Units.Reserved != 1 || r.Units.Settled != 0 ||
		r.Cumulative != (rbrecord.Counters{Calls: 1, ReservedOpen: 1}) || r.Delivery != nil ||
		string(r.Time) != "2026-12-09T10:05:00Z" || string(r.EnvelopeState) != "open" {
		t.Fatalf("receipt %+v", r)
	}
}

func TestRecoverAttempt(t *testing.T) {
	t.Run("a deferred admission never sent is uncertain and closes only by reconcile", func(t *testing.T) {
		e := newAdmitEnv(t, nil)
		e.admitted(t, e.send(t, "att-1", "intent-1", nil, true))
		e.tick("2026-12-09T10:05:00Z")
		e.m.log = nil
		receipts, _ := e.recovering(t, "", 1)
		outcomeUnknown(t, receipts[0])
		// The generation, then the three-step write.
		if want := []string{"witness", "witness", AfterPrepare, "store", AfterStore, "witness"}; !slices.Equal(e.m.log, want) {
			t.Fatalf("writes %v, want %v", e.m.log, want)
		}
		e.agreed(t, "2026-12-09T10:05:00Z")
		if a := e.attempt(t, "att-1"); a.Phase != PhaseUncertain || a.SlotsLeft != 2 || a.Reserved != 1 ||
			!slices.Equal(a.Receipts, []int64{1}) || a.JobID != nil {
			t.Fatalf("attempt %+v", a)
		}
		// Never submitted again: the intent stays blocked and the next
		// startup owes nothing.
		if a := e.send(t, "att-2", "intent-1", nil, false); code(a) != rbrecord.IntentOpen {
			t.Fatalf("relaunch: %s %q", a.Kind, code(a))
		}
		e.tick("2026-12-09T10:06:00Z")
		e.restarted(t, "")
		if n := len(e.m.transport.sent); n != 0 {
			t.Fatalf("%d requests sent", n)
		}
	})

	t.Run("a crash before the send and a crash after it sign identical receipts", func(t *testing.T) {
		before, after := unsentThenCrashed(t), sentThenCrashed(t)
		var wires [2]json.RawMessage
		for i, e := range []*admitEnv{before, after} {
			e.tick("2026-12-09T10:05:00Z")
			receipts, raw := e.recovering(t, "", 1)
			outcomeUnknown(t, receipts[0])
			e.agreed(t, "2026-12-09T10:05:00Z")
			wires[i] = raw[0]
		}
		if !bytes.Equal(wires[0], wires[1]) {
			t.Fatalf("receipts differ:\n%s\n%s", wires[0], wires[1])
		}
	})

	t.Run("each phase is resolved from durable evidence", func(t *testing.T) {
		for _, c := range []struct {
			name    string
			records int
			check   func(t *testing.T, e *admitEnv, r *rbrecord.Receipt)
		}{
			{"accepted", 1, func(t *testing.T, e *admitEnv, r *rbrecord.Receipt) {
				if *r.Status != "uncertain" || *r.Code != rbrecord.RestartAfterAccept || r.Provider.JobRef == nil ||
					*r.Provider.JobRef != rbrecord.Digest(rbjson.ByteDigest([]byte("job-1"))) || r.Units.Reserved != 1 {
					t.Fatalf("receipt %+v", r)
				}
				if a := e.attempt(t, "att-1"); a.Phase != PhaseUncertain || a.SlotsLeft != 2 {
					t.Fatalf("attempt %+v", a)
				}
			}},
			{"ready, nothing fetched", 2, func(t *testing.T, e *admitEnv, r *rbrecord.Receipt) {
				if *r.Status != "settled" || *r.Code != rbrecord.FetchInterrupted || *r.Delivery != "none" ||
					r.Units.Settled != 1 || r.Units.Reserved != 0 || len(r.Outputs) != 0 ||
					r.Cumulative != (rbrecord.Counters{Calls: 1, Settled: 1}) {
					t.Fatalf("receipt %+v", r)
				}
				if a := e.attempt(t, "att-1"); a.Phase != PhaseSettled || a.SlotsLeft != 0 || a.Reserved != 0 {
					t.Fatalf("attempt %+v", a)
				}
			}},
			{"ready, fetched", 3, func(t *testing.T, e *admitEnv, r *rbrecord.Receipt) {
				if *r.Status != "settled" || r.Code != nil || *r.Delivery != "complete" || r.Units.Settled != 1 ||
					len(r.Outputs) != 1 || r.Outputs[0].SHA256 != rbrecord.Digest(rbjson.ByteDigest(outputPNG)) {
					t.Fatalf("receipt %+v", r)
				}
			}},
		} {
			t.Run(c.name, func(t *testing.T) {
				e := newAdmitEnv(t, nil)
				e.m.transport.script(submitted("job-1"), ready("job-1", resultURL), fetched("image/png", outputPNG))
				crashAfterRecords(t, e, c.records)
				e.b.Crash()
				e.b = e.start()
				e.tick("2026-12-09T10:05:00Z")
				sent := len(e.m.transport.sent)
				receipts, _ := e.recovering(t, "", 1)
				if r := receipts[0]; r.Sequence != 1 || string(r.Time) != "2026-12-09T10:05:00Z" {
					t.Fatalf("receipt %+v", r)
				}
				c.check(t, e, receipts[0])
				e.agreed(t, "2026-12-09T10:05:00Z")
				if len(e.m.transport.sent) != sent {
					t.Fatal("recovery reached the provider")
				}
			})
		}
	})

	t.Run("stored bytes no receipt published are published once", func(t *testing.T) {
		e := newAdmitEnv(t, nil)
		fetchFailed(t, e)
		e.tick("2026-12-09T10:05:00Z")
		e.m.transport.script(fetched("image/png", outputPNG))
		e.m.onCheckpoint = func(point string) {
			if point == AfterRecord {
				panic(crash{})
			}
		}
		crashed(t, func() { e.status(t, "att-1", nil, false) })
		e.m.onCheckpoint = nil
		e.b.Crash()
		e.b = e.start()
		e.tick("2026-12-09T10:06:00Z")
		receipts, _ := e.recovering(t, "", 1)
		r := receipts[0]
		if r.Sequence != 2 || *r.Status != "settled" || r.Code != nil || *r.Delivery != "complete" ||
			r.Units.Settled != 0 || len(r.Outputs) != 1 || r.Cumulative != (rbrecord.Counters{Calls: 1, Settled: 1}) {
			t.Fatalf("receipt %+v", r)
		}
		if a := e.attempt(t, "att-1"); a.SlotsLeft != 0 || *a.PubPending || !slices.Equal(a.Receipts, []int64{1, 2}) {
			t.Fatalf("attempt %+v", a)
		}
		e.agreed(t, "2026-12-09T10:06:00Z")
		e.tick("2026-12-09T10:07:00Z")
		e.restarted(t, "")
	})

	t.Run("a startup crash after the prepare rolls back and recovers again", func(t *testing.T) {
		e := newAdmitEnv(t, nil)
		e.admitted(t, e.send(t, "att-1", "intent-1", nil, true))
		e.tick("2026-12-09T10:04:00Z")
		store := bytes.Clone(e.m.store)
		e.m.crashAt = AfterPrepare
		crashed(t, func() { e.b.Restart() })
		e.b.Crash()
		if !bytes.Equal(store, e.m.store) {
			t.Fatal("the store changed before its step")
		}
		if _, w := e.m.docs(t); w.Envelopes["renv-a"].Current.Committed || *w.LastTime != "2026-12-09T10:04:00Z" {
			t.Fatal("the witness holds no prepared summary at the startup's clock")
		}
		e.tick("2026-12-09T10:05:00Z")
		receipts, _ := e.recovering(t, "", 1)
		outcomeUnknown(t, receipts[0])
		e.agreed(t, "2026-12-09T10:05:00Z")
		if n := len(e.entry(t).Receipts); n != 1 {
			t.Fatalf("%d receipts in the chain", n)
		}
	})

	t.Run("a startup crash after the store is marked committed and owes nothing", func(t *testing.T) {
		e := newAdmitEnv(t, nil)
		e.admitted(t, e.send(t, "att-1", "intent-1", nil, true))
		e.tick("2026-12-09T10:05:00Z")
		e.m.crashAt = AfterStore
		crashed(t, func() { e.b.Restart() })
		e.b.Crash()
		e.tick("2026-12-09T10:06:00Z")
		e.restarted(t, "")
		e.agreed(t, "2026-12-09T10:05:00Z")
		if entry := e.entry(t); len(entry.Receipts) != 1 {
			t.Fatalf("%d receipts in the chain", len(entry.Receipts))
		}
		r := verifiedBy[*rbrecord.Receipt](t, e.signer, e.entry(t).Receipts[0])
		outcomeUnknown(t, r)
	})

	t.Run("a startup that cannot recover writes nothing beyond its generation", func(t *testing.T) {
		e := newAdmitEnv(t, nil)
		e.m.transport.script(submitted("job-1"), ready("job-1", resultURL), fetched("image/png", outputPNG))
		crashAfterRecords(t, e, 2)
		e.b.Crash()
		// Without its pack the ready attempt cannot be settled.
		deps := e.m.deps()
		deps.Signer = e.signer
		e.b = New(deps)
		e.tick("2026-12-09T10:05:00Z")
		store := bytes.Clone(e.m.store)
		_, w := e.m.docs(t)
		if a := e.b.Restart(); a.Kind != "error" || code(a) != rbrecord.BrokerDown || !e.b.Down() {
			t.Fatalf("startup %+v, down %v", a, e.b.Down())
		}
		_, after := e.m.docs(t)
		w.Generation = after.Generation
		before, _ := w.Encode()
		if wire, _ := after.Encode(); !bytes.Equal(store, e.m.store) || !bytes.Equal(before, wire) {
			t.Fatal("an unfinished startup wrote")
		}
		e.b = e.start()
		receipts, _ := e.recovering(t, "", 1)
		if *receipts[0].Code != rbrecord.FetchInterrupted {
			t.Fatalf("receipt %+v", receipts[0])
		}
	})

	t.Run("an obligation without a slot freezes the envelope unchanged", func(t *testing.T) {
		e := newAdmitEnv(t, nil)
		e.admitted(t, e.send(t, "att-1", "intent-1", nil, true))
		e.commit(t, "renv-a", func(entry *Entry) {
			a, _, _ := entry.Attempt("att-1")
			a.SlotsLeft = 0
			entry.Attempts["att-1"] = Valid(*a)
		})
		e.configure(t, func(c *Config) { c.Limits.MaxReceiptsPerEnvelope = 1 })
		core := e.storeCore(t)
		e.tick("2026-12-09T10:05:00Z")
		e.restarted(t, rbrecord.Quarantined)
		e.frozenWith(t, string(rbrecord.ReceiptLimit))
		if !bytes.Equal(core, e.storeCore(t)) {
			t.Fatal("a frozen recovery changed the entry")
		}
	})

	t.Run("a deferred startup recovers at the step that restores agreement", func(t *testing.T) {
		e := newAdmitEnv(t, nil)
		e.admitted(t, e.send(t, "att-1", "intent-1", nil, true))
		s, _ := e.m.docs(t)
		config := s.Config
		e.change(t, func(s *StoreDoc, _ *WitnessDoc) { s.Config.Version = "restored-older" })
		e.tick("2026-12-09T10:02:00Z")
		if a := e.b.Restart(); a.Kind != "recovered" || code(a) != rbrecord.StoreStale || len(a.Receipts) != 0 ||
			!e.b.Deferred() {
			t.Fatalf("startup %s %q (%v)", a.Kind, code(a), a.Err)
		}
		e.tick("2026-12-09T10:05:00Z")
		a := e.b.Operator(configChange(t, config))
		if a.Kind != "ok" || a.Code != nil || len(a.Receipts) != 1 || e.b.Down() || e.b.Deferred() {
			t.Fatalf("operator exit %s %q (%v) with %d receipts", a.Kind, code(a), a.Err, len(a.Receipts))
		}
		outcomeUnknown(t, verifiedBy[*rbrecord.Receipt](t, e.signer, a.Receipts[0]))
		e.agreed(t, "2026-12-09T10:05:00Z")
	})
}
