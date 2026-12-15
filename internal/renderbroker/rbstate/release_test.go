package rbstate

import (
	"encoding/json"
	"slices"
	"testing"

	"ataniq/internal/renderbroker/rbjson"
	"ataniq/internal/renderbroker/rbrecord"
)

// The release tests quarantine renv-a (admit_test.go) as a startup does,
// writing the quarantine to the witness and its copy to the store, and
// release it with records signed by K1, the pin that accepted it.

// quarantine freezes renv-a with code, after applying damage to its store
// entry.
func (e *admitEnv) quarantine(t *testing.T, code string, damage func(*Entry)) {
	t.Helper()
	e.change(t, func(s *StoreDoc, w *WitnessDoc) {
		entry := s.Envelopes["renv-a"]
		if damage != nil {
			damage(entry)
		}
		q, c := code, code
		w.Envelopes["renv-a"].Quarantine, entry.Quarantined = &q, &c
	})
}

// corrupt is the counter fault of vector 59b: one more unit settled.
func corrupt(entry *Entry) { entry.Counters.Settled++ }

// storeHead is renv-a's stored head as a record names it, nil for none.
func (e *admitEnv) storeHead(t *testing.T) any {
	t.Helper()
	head, err := ReceiptHead(e.entry(t).Receipts)
	if err != nil {
		t.Fatal(err)
	}
	if head == nil {
		return nil
	}
	return map[string]any{"sequence": head.Sequence, "sha256": head.SHA256}
}

// derived is renv-a's meter recomputed from its durable records.
func (e *admitEnv) derived(t *testing.T) rbrecord.Counters {
	t.Helper()
	entry := e.entry(t)
	l, err := verifyChain(e.signer, "renv-a", *entry.Digest, entry.Receipts)
	if err != nil {
		t.Fatal(err)
	}
	c, err := DerivedCounters(entry, l.receipts)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// releaseRecord is an unsigned release of renv-a at the stored head with
// the recomputed meter, issued now.
func (e *admitEnv) releaseRecord(t *testing.T) map[string]any {
	t.Helper()
	c := e.derived(t)
	return map[string]any{
		"format": "render-release/1", "envelope": map[string]any{"id": "renv-a", "sha256": e.digest},
		"head":     e.storeHead(t),
		"counters": map[string]any{"calls": c.Calls, "reserved_open": c.ReservedOpen, "settled": c.Settled},
		"evidence": map[string]any{"kind": "owner-review", "reference": "store review 1",
			"sha256": rbjson.ByteDigest([]byte("review"))},
		"issued_at": e.m.now,
	}
}

// sealRelease signs a release record with o in the release namespace.
func sealRelease(t *testing.T, o owner, r map[string]any) []byte {
	t.Helper()
	return o.sign(t, r, releaseNamespace, "sha512")
}

// released checks an accepted release: n receipts, the release receipt at
// sequence among them, in state. It checks that the witness committed the
// final state, cleared the quarantine and kept the summary before it as
// previous, and returns the receipts.
func (e *admitEnv) released(t *testing.T, a Answer, wire []byte, sequence int64, state string, n int) []*rbrecord.Receipt {
	t.Helper()
	receipts := e.ownerReceipts(t, a, rbrecord.OwnerReleased, state, n)
	digest := recordDigest(t, wire)
	var found bool
	for _, r := range receipts {
		if r.Kind != "release" {
			continue
		}
		found = true
		if int64(r.Sequence) != sequence || r.Code == nil || *r.Code != rbrecord.OwnerReleased ||
			r.OwnerRecordSHA256 == nil || string(*r.OwnerRecordSHA256) != digest || r.AttemptID != nil ||
			r.Status != nil || r.Units != nil || r.Provider != nil || r.StopDetail != nil || r.Delivery != nil ||
			len(r.Outputs) != 0 || r.Usage.Source != "none" || string(r.Time) != e.m.now {
			t.Fatalf("release receipt %+v", r)
		}
	}
	if !found {
		t.Fatal("no release receipt")
	}
	s, w := e.m.docs(t)
	entry, we := s.Envelopes["renv-a"], w.Envelopes["renv-a"]
	if we.Quarantine != nil || we.PendingRelease != nil || entry.Quarantined != nil || we.Previous == nil ||
		w.LastTime == nil || *w.LastTime != e.m.now || s.LastTime == nil || *s.LastTime != e.m.now {
		t.Fatalf("witness %+v after the release", we)
	}
	plan, ok := entry.ReleasePlans[digest]
	if !ok || plan.OwnerRecord != digest || plan.Release.Sequence != sequence || we.Current.Plans[digest] != plan.Digest ||
		entry.Reconciles[digest].Value != sequence || !sameRecord(entry.OwnerRecords[digest], wire) {
		t.Fatalf("plan %+v", plan)
	}
	if d, err := PlanDigest(plan); err != nil || d != plan.Digest {
		t.Fatalf("plan digest %s: %v", d, err)
	}
	if f := FullVerify(e.signer, "renv-a", entry, we.Current); f != nil {
		t.Fatalf("the released entry: %v", f)
	}
	return receipts
}

// crashed runs op, which must end the process at a crash boundary.
func crashed(t *testing.T, op func()) {
	t.Helper()
	defer func() {
		if r := recover(); r == nil {
			t.Fatal("no crash")
		} else if _, ok := r.(crash); !ok {
			panic(r)
		}
	}()
	op()
}

// pending reads the witness's pending release of renv-a.
func (e *admitEnv) pending(t *testing.T) (*PendingRelease, ReleaseState, ReleaseState) {
	t.Helper()
	_, w := e.m.docs(t)
	we := w.Envelopes["renv-a"]
	if we.PendingRelease == nil || we.Quarantine == nil {
		t.Fatalf("witness %+v holds no pending release under its quarantine", we)
	}
	var final, frozen ReleaseState
	if err := decodeStrict(we.PendingRelease.Final, &final); err != nil {
		t.Fatal(err)
	}
	if err := decodeStrict(we.PendingRelease.Frozen, &frozen); err != nil {
		t.Fatal(err)
	}
	return we.PendingRelease, final, frozen
}

// stateOf is renv-a's release state recomputed from the store, canonical.
func (e *admitEnv) stateOf(t *testing.T) []byte {
	t.Helper()
	st, err := ReleaseStateOf("renv-a", e.entry(t))
	if err != nil {
		t.Fatal(err)
	}
	wire, err := encode(st)
	if err != nil {
		t.Fatal(err)
	}
	return wire
}

func TestRelease(t *testing.T) {
	t.Run("a down broker answers BROKER_DOWN", func(t *testing.T) {
		m := newMemory(t)
		b := New(m.deps())
		before := slices.Concat(m.store, m.witness)
		if a := b.Release(nil); code(a) != rbrecord.Malformed || len(a.Receipts)+len(a.Returned) > 0 {
			t.Fatalf("%+v", a)
		}
		b.Crash()
		if a := b.Release(nil); code(a) != rbrecord.BrokerDown {
			t.Fatalf("after a crash: %+v", a)
		}
		if !slices.Equal(before, slices.Concat(m.store, m.witness)) {
			t.Fatal("a refused release wrote")
		}
	})

	t.Run("a release resumes the recovery the quarantine interrupted", func(t *testing.T) {
		e := newAdmitEnv(t, nil)
		e.admitted(t, e.send(t, "att-1", "intent-1", nil, true))
		e.quarantine(t, "STORE_STALE", corrupt)
		_, w := e.m.docs(t)
		before := *w.Envelopes["renv-a"].Current
		e.tick("2026-12-09T10:02:00Z")
		wire := sealRelease(t, e.k1, e.releaseRecord(t))
		e.m.log = nil
		receipts := e.released(t, e.b.Release(wire), wire, 1, "open", 2)
		if want := []string{"witness", AfterPrepare, "store", AfterStore, "witness"}; !slices.Equal(e.m.log, want) {
			t.Fatalf("writes %v, want %v", e.m.log, want)
		}
		// The repaired meter signs both receipts; the recovery receipt is
		// the attempt's first, uncertain and never submitted again.
		r := receipts[1]
		repaired := rbrecord.Counters{Calls: 1, ReservedOpen: 1}
		if receipts[0].Cumulative != repaired || r.Kind != "attempt" || int64(r.Sequence) != 2 ||
			*r.Status != "uncertain" || *r.Code != rbrecord.RestartOutcomeUnknown || r.Units.Reserved != 1 ||
			r.Provider == nil || r.Provider.JobRef != nil || r.Provider.HTTPStatus != nil || r.Usage.Source != "derived" ||
			r.Cumulative != repaired || r.Delivery != nil {
			t.Fatalf("recovery receipt %+v", r)
		}
		entry, a := e.entry(t), e.attempt(t, "att-1")
		if entry.Counters != repaired || a.Phase != PhaseUncertain || a.SlotsLeft != 2 || a.Rev != 1 ||
			!slices.Equal(a.Receipts, []int64{2}) {
			t.Fatalf("attempt %+v, counters %+v", a, entry.Counters)
		}
		digest := recordDigest(t, wire)
		plan := entry.ReleasePlans[digest]
		var ob Obligation
		if len(plan.Attempts) != 1 || decodeStrict(plan.Attempts[0], &ob) != nil ||
			ob != (Obligation{AttemptID: "att-1", Rev: 0, Phase: PhaseAdmitted}) || len(plan.Receipts) != 2 ||
			plan.Receipts[0] != plan.Release || plan.Receipts[1] != (Pair{2, recordDigest(t, entry.Receipts[1])}) {
			t.Fatalf("plan %+v", plan)
		}
		s, w := e.m.docs(t)
		if !SameSummary(*w.Envelopes["renv-a"].Previous, before) || EnvelopeAgrees(s, w, "renv-a") != nil {
			t.Fatal("the witness did not commit the final state over the summary before it")
		}
		// An identical record later returns its receipt, appending nothing,
		// and the envelope admits again.
		e.tick("2026-12-09T10:03:00Z")
		answers(t, e.unchanged(t, func() Answer { return e.b.Release(wire) }), "stored", "", []int64{1}, 0, "open")
		e.admitted(t, e.send(t, "att-2", "intent-2", nil, true))
		answers(t, e.unchanged(t, func() Answer { return e.b.Release(wire) }), "stored", "", []int64{1}, 0, "open")
		if a := e.attempt(t, "att-2"); a.Phase != PhaseAdmitted || len(a.Receipts) != 0 {
			t.Fatalf("the replay touched live work: %+v", a)
		}
	})

	t.Run("stage 1 refuses in order and changes nothing", func(t *testing.T) {
		e := newAdmitEnv(t, nil)
		e.m.transport.script(submitted("job-1"), ready("job-1", resultURL), fetched("image/png", outputPNG))
		e.provided(t, e.send(t, "att-1", "intent-1", nil, false), 1, "", "settled", "open")
		e.tick("2026-12-09T10:02:00Z")
		record := func(edit func(map[string]any)) []byte {
			r := e.releaseRecord(t)
			if edit != nil {
				edit(r)
			}
			return sealRelease(t, e.k1, r)
		}
		release := func(wire []byte) func() Answer { return func() Answer { return e.b.Release(wire) } }
		e.refusedUnchanged(t, rbrecord.ReleaseNotQuarantined, release(record(nil)))
		e.quarantine(t, "STORE_STALE", corrupt)
		bad := map[string]func(map[string]any){
			"head": func(r map[string]any) { r["head"] = nil },
			"counters": func(r map[string]any) {
				r["counters"] = map[string]any{"calls": 1, "reserved_open": 0, "settled": 2}
			},
			"digest": func(r map[string]any) {
				r["envelope"] = map[string]any{"id": "renv-a", "sha256": rbjson.ByteDigest([]byte("other"))}
			},
		}
		e.refusedUnchanged(t, rbrecord.Malformed, release([]byte(`{"format": "render-release/1"}`)))
		e.refusedUnchanged(t, rbrecord.OwnerNamespace, release(e.k1.sign(t, e.releaseRecord(t), reconcileNamespace, "sha512")))
		e.refusedUnchanged(t, rbrecord.ReleaseStale, release(record(bad["head"])))
		e.refusedUnchanged(t, rbrecord.ReleaseCountersMismatch, release(record(bad["counters"])))
		e.refusedUnchanged(t, rbrecord.EnvelopeDigestMismatch, release(record(bad["digest"])))
		// The clock and the policy come before the binding.
		late := record(bad["digest"])
		e.tick("2026-12-09T09:59:00Z")
		e.refusedUnchanged(t, rbrecord.ClockRollback, release(late))
		e.refusedUnchanged(t, rbrecord.ClockRollback, release(record(nil)))
		e.tick("2026-12-09T10:02:00Z")
		good := record(nil)
		s0, w0 := e.m.docs(t)
		e.change(t, func(s *StoreDoc, _ *WitnessDoc) { s.Config.Version = "0.0.0-other" })
		e.refusedUnchanged(t, rbrecord.StoreStale, release(late))
		e.refusedUnchanged(t, rbrecord.StoreStale, release(good))
		e.m.set(t, s0, w0)
		// Damage that full verification finds is RELEASE_STALE.
		for name, damage := range map[string]func(*Entry){
			"a receipt signature": func(entry *Entry) {
				entry.Receipts[0] = editReceipt(t, entry.Receipts[0], func(r map[string]any) { r["time"] = "2026-12-09T10:00:01Z" })
			},
			"stored output bytes": func(entry *Entry) {
				setOutput(t, entry, func(o *StoredOutput) { o.BodyB64 = "dGFtcGVyZWQ=" })
			},
			"the store's digest": func(entry *Entry) { entry.Digest = nil },
		} {
			t.Run(name, func(t *testing.T) {
				e.quarantine(t, "STORE_STALE", damage)
				e.refusedUnchanged(t, rbrecord.ReleaseStale, release(good))
				e.m.set(t, s0, w0)
			})
		}
		// A pending release holds every other release off; a retired
		// envelope is never released.
		e.change(t, func(_ *StoreDoc, w *WitnessDoc) {
			w.Envelopes["renv-a"].PendingRelease = &PendingRelease{OwnerRecord: "sha256:x", PlanDigest: "sha256:y",
				Final: json.RawMessage(`{}`), Frozen: json.RawMessage(`{}`)}
		})
		e.refusedUnchanged(t, rbrecord.ReleasePending, release(good))
		e.change(t, func(_ *StoreDoc, w *WitnessDoc) { w.Envelopes["renv-a"].Retired = ptr("renv-b") })
		e.refusedUnchanged(t, rbrecord.Retired, release(good))
		e.m.set(t, s0, w0)
		e.released(t, e.b.Release(good), good, 2, "open", 1)
	})

	t.Run("a release at a full ledger takes the terminal stop and the owner slot", func(t *testing.T) {
		e := newAdmitEnv(t, nil)
		e.configure(t, func(c *Config) { c.Limits.MaxReceiptsPerEnvelope, c.Limits.ReceiptReserve = 8, 3 })
		e.uncertainAttempt(t, "att-1", "intent-1", 1)
		e.uncertainAttempt(t, "att-2", "intent-2", 2)
		e.quarantine(t, "STORE_STALE", corrupt)
		e.tick("2026-12-09T10:03:00Z")
		wire := sealRelease(t, e.k1, e.releaseRecord(t))
		receipts := e.released(t, e.b.Release(wire), wire, 4, "stopped", 2)
		stop := receipts[0]
		repaired := rbrecord.Counters{Calls: 2, ReservedOpen: 2}
		if stop.Kind != "stop" || int64(stop.Sequence) != 3 || *stop.Code != rbrecord.ReceiptCapReached ||
			stop.Cumulative != repaired || receipts[1].Cumulative != repaired || receipts[1].EnvelopeState != "stopped" {
			t.Fatalf("receipts %+v %+v", stop, receipts[1])
		}
		if entry := e.entry(t); !entry.Terminal || !entry.OwnerSlotUsed || len(entry.ReleasePlans[recordDigest(t, wire)].Receipts) != 2 {
			t.Fatalf("entry terminal %v, owner slot %v", entry.Terminal, entry.OwnerSlotUsed)
		}
		// Each uncertain attempt is still reconciled in its own slot.
		e.ownerReceipts(t, e.reconcile(t, e.k1, e.settleRecord(t, "att-1", 1, false)), rbrecord.OwnerReconciled, "stopped", 1)
		// With the owner slot spent, a later release has no slot: the
		// envelope stays frozen exactly as it was (vector 59g).
		e.quarantine(t, "STORE_STALE", corrupt)
		e.tick("2026-12-09T10:04:00Z")
		again := sealRelease(t, e.k1, e.releaseRecord(t))
		e.refusedUnchanged(t, rbrecord.ReceiptLimit, func() Answer { return e.b.Release(again) })
	})

	t.Run("a crash after prepare leaves the release pending", func(t *testing.T) {
		e := newAdmitEnv(t, nil)
		e.admitted(t, e.send(t, "att-1", "intent-1", nil, true))
		e.quarantine(t, "STORE_STALE", corrupt)
		store := e.m.store
		frozen := e.stateOf(t)
		e.tick("2026-12-09T10:02:00Z")
		wire := sealRelease(t, e.k1, e.releaseRecord(t))
		e.m.crashAt = AfterPrepare
		crashed(t, func() { e.b.Release(wire) })
		if string(e.m.store) != string(store) {
			t.Fatal("the store changed before its commit")
		}
		p, final, got := e.pending(t)
		frozenWire, _ := encode(got)
		_, w := e.m.docs(t)
		if p.OwnerRecord != recordDigest(t, wire) || string(frozenWire) != string(frozen) || final.Quarantined != nil ||
			final.Summary.Head == nil || final.Summary.Head.Sequence != 2 || final.Attempts["att-1"].Phase != PhaseUncertain ||
			*w.LastTime != e.m.now {
			t.Fatalf("pending release %+v, final %+v", p, final)
		}
		// A new process finds the release pending and changes nothing.
		e.b = e.start()
		e.refusedUnchanged(t, rbrecord.ReleasePending, func() Answer { return e.b.Release(wire) })
	})

	t.Run("a crash after the store commit leaves the planned final state", func(t *testing.T) {
		e := newAdmitEnv(t, nil)
		e.admitted(t, e.send(t, "att-1", "intent-1", nil, true))
		e.quarantine(t, "STORE_STALE", corrupt)
		e.tick("2026-12-09T10:02:00Z")
		wire := sealRelease(t, e.k1, e.releaseRecord(t))
		e.m.crashAt = AfterStore
		crashed(t, func() { e.b.Release(wire) })
		p, _, _ := e.pending(t)
		_, w := e.m.docs(t)
		plan := e.entry(t).ReleasePlans[p.OwnerRecord]
		if string(e.stateOf(t)) != string(p.Final) || plan.Digest != p.PlanDigest || e.entry(t).Quarantined != nil ||
			w.Envelopes["renv-a"].Quarantine == nil {
			t.Fatal("the store does not hold the planned final state")
		}
		var final ReleaseState
		if err := decodeStrict(p.Final, &final); err != nil {
			t.Fatal(err)
		}
		if f := FullVerify(e.signer, "renv-a", e.entry(t), &final.Summary); f != nil {
			t.Fatalf("the committed candidate: %v", f)
		}
	})

	t.Run("recovery resolves each attempt from durable evidence", func(t *testing.T) {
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
					r.Cumulative != (rbrecord.Counters{Calls: 1, Settled: 1}) || r.Usage.Source != "provider-reported" {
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
				e.b = e.start()
				e.quarantine(t, "STORE_STALE", corrupt)
				e.tick("2026-12-09T10:02:00Z")
				wire := sealRelease(t, e.k1, e.releaseRecord(t))
				receipts := e.released(t, e.b.Release(wire), wire, 1, "open", 2)
				c.check(t, e, receipts[1])
			})
		}

		t.Run("stored bytes no receipt published", func(t *testing.T) {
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
			e.b = e.start()
			if a := e.attempt(t, "att-1"); a.SlotsLeft != 1 || !*a.PubPending || len(a.Outputs) != 1 {
				t.Fatalf("attempt %+v", a)
			}
			e.quarantine(t, "STORE_STALE", corrupt)
			e.tick("2026-12-09T10:06:00Z")
			wire := sealRelease(t, e.k1, e.releaseRecord(t))
			r := e.released(t, e.b.Release(wire), wire, 2, "open", 2)[1]
			if *r.Status != "settled" || r.Code != nil || *r.Delivery != "complete" || r.Units.Settled != 0 ||
				len(r.Outputs) != 1 || r.Cumulative != (rbrecord.Counters{Calls: 1, Settled: 1}) {
				t.Fatalf("receipt %+v", r)
			}
			var ob Obligation
			plan := e.entry(t).ReleasePlans[recordDigest(t, wire)]
			if decodeStrict(plan.Attempts[0], &ob) != nil || !ob.Publication || ob.Phase != PhaseSettled {
				t.Fatalf("obligation %+v", ob)
			}
			if a := e.attempt(t, "att-1"); a.SlotsLeft != 0 || *a.PubPending || !slices.Equal(a.Receipts, []int64{1, 3}) {
				t.Fatalf("attempt %+v", a)
			}
		})
	})

	t.Run("a planning error discards the candidate", func(t *testing.T) {
		e := newAdmitEnv(t, nil)
		e.m.transport.script(submitted("job-1"), ready("job-1", resultURL), fetched("image/png", outputPNG))
		crashAfterRecords(t, e, 2)
		e.quarantine(t, "STORE_STALE", corrupt)
		e.tick("2026-12-09T10:02:00Z")
		wire := sealRelease(t, e.k1, e.releaseRecord(t))
		// Without its pack the ready attempt cannot be settled.
		deps := e.m.deps()
		deps.Signer = e.signer
		e.b = New(deps)
		e.refusedUnchanged(t, rbrecord.ReleaseStale, func() Answer { return e.b.Release(wire) })
		e.b = e.start()
		e.released(t, e.b.Release(wire), wire, 1, "open", 2)
	})

	t.Run("a replay needs the store to equal the witness", func(t *testing.T) {
		e := newAdmitEnv(t, nil)
		e.quarantine(t, "STORE_STALE", corrupt)
		e.tick("2026-12-09T10:01:00Z")
		wire := sealRelease(t, e.k1, e.releaseRecord(t))
		e.released(t, e.b.Release(wire), wire, 1, "open", 1)
		s0, w0 := e.m.docs(t)
		for name, damage := range map[string]func(*Entry){
			"the meter":         corrupt,
			"the plan":          func(entry *Entry) { delete(entry.ReleasePlans, recordDigest(t, wire)) },
			"the record index":  func(entry *Entry) { delete(entry.Reconciles, recordDigest(t, wire)) },
			"the owner record":  func(entry *Entry) { delete(entry.OwnerRecords, recordDigest(t, wire)) },
			"the release index": func(entry *Entry) { entry.Reconciles[recordDigest(t, wire)] = Valid(int64(2)) },
		} {
			t.Run(name, func(t *testing.T) {
				e.change(t, func(s *StoreDoc, _ *WitnessDoc) { damage(s.Envelopes["renv-a"]) })
				e.refusedUnchanged(t, rbrecord.ReleaseStale, func() Answer { return e.b.Release(wire) })
				e.m.set(t, s0, w0)
			})
		}
		// On a quarantined envelope the identical record is a new release,
		// refused here because its head is no longer the envelope's.
		e.quarantine(t, "STORE_STALE", nil)
		e.refusedUnchanged(t, rbrecord.ReleaseStale, func() Answer { return e.b.Release(wire) })
	})
}
