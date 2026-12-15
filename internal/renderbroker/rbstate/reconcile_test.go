package rbstate

import (
	"slices"
	"testing"

	"ataniq/internal/renderbroker/rbjson"
	"ataniq/internal/renderbroker/rbrecord"
)

// The reconciliation tests decide attempts and stops of renv-a
// (admit_test.go) with owner records signed by K1, the pin that accepted it.

// headOf is the envelope's current head as a record names it.
func (e *admitEnv) headOf(t *testing.T) map[string]any {
	t.Helper()
	head, err := ReceiptHead(e.entry(t).Receipts)
	if err != nil || head == nil {
		t.Fatalf("head %v: %v", head, err)
	}
	return map[string]any{"sequence": head.Sequence, "sha256": head.SHA256}
}

// latestOf names the attempt's latest receipt as a record names it.
func (e *admitEnv) latestOf(t *testing.T, attempt string) map[string]any {
	t.Helper()
	h, code := latestReceipt(e.entry(t), e.attempt(t, attempt))
	if code != "" {
		t.Fatalf("latest receipt of %s: %s", attempt, code)
	}
	return map[string]any{"sequence": h.Sequence, "sha256": h.SHA256}
}

// settleRecord is an unsigned decision on attempt at the current head that
// charges charged units.
func (e *admitEnv) settleRecord(t *testing.T, attempt string, charged int64, repeat bool) map[string]any {
	t.Helper()
	return e.ownerDecision(t, map[string]any{"attempt_id": attempt, "prior_receipt": e.latestOf(t, attempt)},
		map[string]any{"charged_units": charged, "reopen_stop": nil, "repeat_intent": repeat})
}

// reopenRecord is an unsigned reopening of the stop (code, sequence) at the
// current head.
func (e *admitEnv) reopenRecord(t *testing.T, code rbrecord.Code, sequence int64) map[string]any {
	t.Helper()
	return e.ownerDecision(t, nil, map[string]any{"charged_units": nil,
		"reopen_stop": map[string]any{"code": string(code), "sequence": sequence}, "repeat_intent": false})
}

func (e *admitEnv) ownerDecision(t *testing.T, attempt, decision map[string]any) map[string]any {
	t.Helper()
	var a any
	if attempt != nil {
		a = attempt
	}
	return map[string]any{
		"format": "render-reconcile/1", "envelope": map[string]any{"id": "renv-a", "sha256": e.digest},
		"head": e.headOf(t), "attempt": a, "decision": decision,
		"evidence": map[string]any{"kind": "provider-statement", "reference": "statement line 1",
			"sha256": rbjson.ByteDigest([]byte("statement"))},
		"issued_at": e.m.now,
	}
}

// reconcile signs the record with o in the reconcile namespace and applies
// it.
func (e *admitEnv) reconcile(t *testing.T, o owner, r map[string]any) Answer {
	t.Helper()
	return e.b.Reconcile(o.sign(t, r, reconcileNamespace, "sha512"))
}

// uncertainAttempt launches attempt for intent and loses the connection
// after the send: receipt sequence leaves it uncertain with its units kept.
func (e *admitEnv) uncertainAttempt(t *testing.T, attempt, intent string, sequence int64) {
	t.Helper()
	e.m.transport.script(step{err: ErrConnectionLost})
	e.provided(t, e.send(t, attempt, intent, nil, false), sequence, rbrecord.ProviderNoAnswer, "uncertain", "open")
}

// boundsStop launches a contradiction for attempt: the refusal at sequence
// stops the envelope with BOUND_REFERENCES.
func (e *admitEnv) boundsStop(t *testing.T, attempt string, sequence int64) {
	t.Helper()
	a := e.send(t, attempt, "intent-"+attempt, func(r map[string]any) {
		body(r)["reference_images"] = []any{reference(), reference()}
	}, false)
	e.refusal(t, a, sequence, rbrecord.BoundReferences, "refused", -1, "stopped")
}

// ownerReceipts checks an appending answer with code in state and returns
// its receipts, verified.
func (e *admitEnv) ownerReceipts(t *testing.T, a Answer, c rbrecord.Code, state string, n int) []*rbrecord.Receipt {
	t.Helper()
	if a.Kind != "receipt" || code(a) != c || a.EnvelopeState == nil || *a.EnvelopeState != state ||
		len(a.Receipts) != n || len(a.Returned) != 0 {
		t.Fatalf("answer %s %q (%v) in %v with %d receipts, want %d %s receipts in %s",
			a.Kind, code(a), a.Err, a.EnvelopeState, len(a.Receipts), n, c, state)
	}
	var out []*rbrecord.Receipt
	for _, raw := range a.Receipts {
		out = append(out, verifiedBy[*rbrecord.Receipt](t, e.signer, raw))
	}
	s, w := e.m.docs(t)
	if err := EnvelopeAgrees(s, w, "renv-a"); err != nil || !w.Envelopes["renv-a"].Current.Committed {
		t.Fatalf("witness: %v", err)
	}
	return out
}

func TestReconcile(t *testing.T) {
	t.Run("an owner reconciliation settles an uncertain attempt once", func(t *testing.T) {
		e := newAdmitEnv(t, nil)
		e.uncertainAttempt(t, "att-1", "intent-1", 1)
		before := e.attempt(t, "att-1")
		e.tick("2026-12-09T10:05:00Z")
		wire := e.k1.sign(t, e.settleRecord(t, "att-1", 2, false), reconcileNamespace, "sha512")
		digest := recordDigest(t, wire)
		r := e.ownerReceipts(t, e.b.Reconcile(wire), rbrecord.OwnerReconciled, "open", 1)[0]
		if r.Kind != "reconcile" || int64(r.Sequence) != 2 || *r.Status != "settled" || r.OwnerRecordSHA256 == nil ||
			string(*r.OwnerRecordSHA256) != digest || r.Units.Reserved != 0 || r.Units.Settled != 2 ||
			r.Units.Overrun != 1 || *r.Delivery != "none" || len(r.Outputs) != 0 || r.Cost != nil ||
			r.Provider == nil || r.Provider.JobRef != nil || r.Usage.Source != "derived" || r.KeyLabel == nil ||
			r.Terms == nil || r.Cumulative != (rbrecord.Counters{Calls: 1, Settled: 2}) || string(r.Time) != e.m.now {
			t.Fatalf("receipt %+v", r)
		}
		entry, a := e.entry(t), e.attempt(t, "att-1")
		if a.Phase != PhaseReconciled || a.Rev != before.Rev+1 || a.Reserved != 0 || a.SlotsLeft != 0 ||
			a.RepeatIntent || !slices.Equal(a.Receipts, []int64{1, 2}) {
			t.Fatalf("attempt %+v", a)
		}
		if !sameRecord(entry.OwnerRecords[digest], wire) || entry.Reconciles[digest].Value != 2 {
			t.Fatalf("owner record %s not stored and indexed", digest)
		}
		// The identical record returns its receipt, at a stale head too.
		e.tick("2026-12-09T10:06:00Z")
		reported(t, e.unchanged(t, func() Answer { return e.b.Reconcile(wire) }), "stored", "", "open", 2)
		// Another decision on the reconciled attempt is not open.
		record := e.settleRecord(t, "att-1", 1, false)
		e.refusedUnchanged(t, rbrecord.ReconcileNotOpen, func() Answer { return e.reconcile(t, e.k1, record) })
		// Without repeat_intent the intent is closed.
		e.refusal(t, e.send(t, "att-2", "intent-1", nil, false), 3, rbrecord.IntentClosed, "refused", 1, "open")
	})

	t.Run("repeat_intent lets the intent launch again", func(t *testing.T) {
		e := newAdmitEnv(t, nil)
		e.uncertainAttempt(t, "att-1", "intent-1", 1)
		e.ownerReceipts(t, e.reconcile(t, e.k1, e.settleRecord(t, "att-1", 0, true)), rbrecord.OwnerReconciled, "open", 1)
		if a := e.attempt(t, "att-1"); !a.RepeatIntent {
			t.Fatalf("attempt %+v", a)
		}
		e.uncertainAttempt(t, "att-2", "intent-1", 3)
	})

	t.Run("refusals change nothing", func(t *testing.T) {
		e := newAdmitEnv(t, nil)
		e.uncertainAttempt(t, "att-1", "intent-1", 1)
		e.tick("2026-12-09T10:05:00Z")
		ok := e.settleRecord(t, "att-1", 1, false)
		edited := func(f func(r map[string]any)) map[string]any {
			r := e.settleRecord(t, "att-1", 1, false)
			f(r)
			return r
		}
		for _, c := range []struct {
			name   string
			code   rbrecord.Code
			record func() []byte
		}{
			{"not a record", rbrecord.Malformed, func() []byte { return []byte(`{"format": "render-reconcile/1"}`) }},
			{"another format", rbrecord.Malformed, func() []byte {
				return e.k1.sign(t, e.launch(t, "att-9", "intent-9"), reconcileNamespace, "sha512")
			}},
			{"the envelope namespace", rbrecord.OwnerNamespace, func() []byte {
				return e.k1.sign(t, ok, envelopeNamespace, "sha512")
			}},
			{"another owner key", rbrecord.OwnerKey, func() []byte { return e.k2.sign(t, ok, reconcileNamespace, "sha512") }},
			{"an unknown envelope", rbrecord.EnvelopeUnknown, func() []byte {
				return e.k1.sign(t, edited(func(r map[string]any) { r["envelope"].(map[string]any)["id"] = "renv-z" }), reconcileNamespace, "sha512")
			}},
			{"another envelope digest", rbrecord.EnvelopeDigestMismatch, func() []byte {
				return e.k1.sign(t, edited(func(r map[string]any) {
					r["envelope"].(map[string]any)["sha256"] = rbjson.ByteDigest([]byte("other"))
				}), reconcileNamespace, "sha512")
			}},
			{"an attempt without charged units", rbrecord.Malformed, func() []byte {
				return e.k1.sign(t, edited(func(r map[string]any) { r["decision"].(map[string]any)["charged_units"] = nil }), reconcileNamespace, "sha512")
			}},
			{"a reopening that charges", rbrecord.Malformed, func() []byte {
				return e.k1.sign(t, edited(func(r map[string]any) { r["attempt"] = nil }), reconcileNamespace, "sha512")
			}},
			{"a reopening that names no stop", rbrecord.Malformed, func() []byte {
				return e.k1.sign(t, edited(func(r map[string]any) {
					r["attempt"] = nil
					r["decision"].(map[string]any)["charged_units"] = nil
				}), reconcileNamespace, "sha512")
			}},
			{"a reopening that repeats the intent", rbrecord.Malformed, func() []byte {
				return e.k1.sign(t, edited(func(r map[string]any) {
					r["attempt"] = nil
					r["decision"] = map[string]any{"charged_units": nil, "repeat_intent": true,
						"reopen_stop": map[string]any{"code": "QARGI_STOP", "sequence": 1}}
				}), reconcileNamespace, "sha512")
			}},
			{"a stale head", rbrecord.ReconcileStale, func() []byte {
				return e.k1.sign(t, edited(func(r map[string]any) {
					r["head"].(map[string]any)["sha256"] = rbjson.ByteDigest([]byte("older"))
				}), reconcileNamespace, "sha512")
			}},
			{"a stop that is not unresolved", rbrecord.ReconcileStale, func() []byte {
				return e.k1.sign(t, edited(func(r map[string]any) {
					r["decision"].(map[string]any)["reopen_stop"] = map[string]any{"code": "QARGI_STOP", "sequence": 1}
				}), reconcileNamespace, "sha512")
			}},
			{"an unknown attempt", rbrecord.ReconcileNotOpen, func() []byte {
				return e.k1.sign(t, edited(func(r map[string]any) { r["attempt"].(map[string]any)["attempt_id"] = "att-9" }), reconcileNamespace, "sha512")
			}},
			{"a stale prior receipt", rbrecord.ReconcileStale, func() []byte {
				return e.k1.sign(t, edited(func(r map[string]any) {
					r["attempt"].(map[string]any)["prior_receipt"] = map[string]any{"sequence": 1, "sha256": rbjson.ByteDigest([]byte("x"))}
				}), reconcileNamespace, "sha512")
			}},
		} {
			e.refusedUnchanged(t, c.code, func() Answer { return e.b.Reconcile(c.record()) })
		}
	})

	t.Run("a charge the settled count cannot hold", func(t *testing.T) {
		e := newAdmitEnv(t, nil)
		e.m.transport.script(submitted("job-0"), ready("job-0", resultURL), fetched("image/png", outputPNG))
		e.provided(t, e.send(t, "att-0", "intent-0", nil, false), 1, "", "settled", "open")
		e.uncertainAttempt(t, "att-1", "intent-1", 2)
		over := e.settleRecord(t, "att-1", maxSafe, false)
		e.refusedUnchanged(t, rbrecord.ReconcileOutOfRange, func() Answer { return e.reconcile(t, e.k1, over) })
		// The largest charge it can hold applies.
		e.ownerReceipts(t, e.reconcile(t, e.k1, e.settleRecord(t, "att-1", maxSafe-1, false)), rbrecord.OwnerReconciled, "open", 1)
		if s := e.entry(t).Counters.Settled; s != maxSafe {
			t.Fatalf("settled %d", s)
		}
	})

	t.Run("the witness gate", func(t *testing.T) {
		e := newAdmitEnv(t, nil)
		e.uncertainAttempt(t, "att-1", "intent-1", 1)
		record := e.settleRecord(t, "att-1", 1, false)
		e.tick("2026-12-09T09:59:00Z")
		e.refusedUnchanged(t, rbrecord.ClockRollback, func() Answer { return e.reconcile(t, e.k1, record) })
		e.tick("2026-12-09T10:05:00Z")
		e.change(t, func(_ *StoreDoc, w *WitnessDoc) { w.Envelopes["renv-a"].Quarantine = ptr("STORE_STALE") })
		e.refusedUnchanged(t, rbrecord.Quarantined, func() Answer { return e.reconcile(t, e.k1, record) })
		e.change(t, func(_ *StoreDoc, w *WitnessDoc) { w.Envelopes["renv-a"].Retired = ptr("renv-z") })
		e.refusedUnchanged(t, rbrecord.Retired, func() Answer { return e.reconcile(t, e.k1, record) })
		e.change(t, func(s *StoreDoc, w *WitnessDoc) {
			w.Envelopes["renv-a"].Quarantine, w.Envelopes["renv-a"].Retired = nil, nil
			s.Envelopes["renv-a"].Quarantined, s.Envelopes["renv-a"].Retired = nil, nil
			s.Envelopes["renv-a"].EvidenceBytes++
		})
		e.refusedUnchanged(t, rbrecord.StoreStale, func() Answer { return e.reconcile(t, e.k1, record) })
	})

	t.Run("a reopening lifts only the stop it names", func(t *testing.T) {
		e := newAdmitEnv(t, nil)
		e.boundsStop(t, "att-1", 1)
		config := e.storeConfig(t)
		e.commit(t, "renv-a", func(en *Entry) {
			if _, err := e.b.stopReceipt(config, e.m.now, en, rbrecord.QargiStop, rbrecord.StopDetail{By: "qargi"}); err != nil {
				t.Fatal(err)
			}
		})
		e.tick("2026-12-09T10:05:00Z")
		r := e.ownerReceipts(t, e.reconcile(t, e.k1, e.reopenRecord(t, rbrecord.BoundReferences, 1)), rbrecord.OwnerReopened, "stopped", 1)[0]
		if r.Kind != "reconcile" || int64(r.Sequence) != 3 || r.Status != nil || r.Units != nil || r.AttemptID != nil ||
			r.Provider != nil || r.Terms != nil || r.KeyLabel != nil || r.Usage.Source != "none" || r.OwnerRecordSHA256 == nil {
			t.Fatalf("receipt %+v", r)
		}
		if stops := e.entry(t).Stopped; len(stops) != 1 || stops[0].Code != string(rbrecord.QargiStop) || stops[0].Sequence != 2 {
			t.Fatalf("stops %+v", stops)
		}
		// A decision naming the lifted stop is stale; the remaining one opens.
		lifted := e.reopenRecord(t, rbrecord.BoundReferences, 1)
		e.refusedUnchanged(t, rbrecord.ReconcileStale, func() Answer { return e.reconcile(t, e.k1, lifted) })
		e.ownerReceipts(t, e.reconcile(t, e.k1, e.reopenRecord(t, rbrecord.QargiStop, 2)), rbrecord.OwnerReopened, "open", 1)
		if a := e.entry(t); len(a.Stopped) != 0 || a.Terminal || a.OwnerSlotUsed {
			t.Fatalf("entry %+v", a)
		}
	})

	t.Run("a reopening at a full ledger takes the terminal stop first", func(t *testing.T) {
		e := newAdmitEnv(t, nil)
		e.configure(t, func(c *Config) { c.Limits.MaxReceiptsPerEnvelope, c.Limits.ReceiptReserve = 4, 0 })
		e.boundsStop(t, "att-1", 1)
		e.refusal(t, e.send(t, "att-2", "intent-2", nil, false), 2, rbrecord.EnvelopeStopped, "refused", -1, "stopped")
		e.tick("2026-12-09T10:05:00Z")
		rs := e.ownerReceipts(t, e.reconcile(t, e.k1, e.reopenRecord(t, rbrecord.BoundReferences, 1)), rbrecord.OwnerReopened, "stopped", 2)
		if rs[0].Kind != "stop" || *rs[0].Code != rbrecord.ReceiptCapReached || int64(rs[0].Sequence) != 3 ||
			rs[1].Kind != "reconcile" || *rs[1].Code != rbrecord.OwnerReopened || int64(rs[1].Sequence) != 4 {
			t.Fatalf("receipts %+v %+v", rs[0], rs[1])
		}
		if en := e.entry(t); !en.Terminal || !en.OwnerSlotUsed || len(en.Stopped) != 1 {
			t.Fatalf("entry %+v", en)
		}
		// The owner slot is spent: another reopening has no room.
		record := e.reopenRecord(t, rbrecord.ReceiptCapReached, 3)
		e.refusedUnchanged(t, rbrecord.ReceiptLimit, func() Answer { return e.reconcile(t, e.k1, record) })
	})

	t.Run("an attempt at a full ledger is reconciled in its own slot", func(t *testing.T) {
		e := newAdmitEnv(t, nil)
		e.configure(t, func(c *Config) { c.Limits.MaxReceiptsPerEnvelope, c.Limits.ReceiptReserve = 6, 0 })
		e.uncertainAttempt(t, "att-1", "intent-1", 1)
		config := e.storeConfig(t)
		e.commit(t, "renv-a", func(en *Entry) {
			if _, err := e.b.stopReceipt(config, e.m.now, en, rbrecord.ReceiptCapReached, rbrecord.StopDetail{By: "broker"}); err != nil {
				t.Fatal(err)
			}
		})
		r := e.ownerReceipts(t, e.reconcile(t, e.k1, e.settleRecord(t, "att-1", 1, false)), rbrecord.OwnerReconciled, "stopped", 1)[0]
		if int64(r.Sequence) != 3 || e.entry(t).OwnerSlotUsed {
			t.Fatalf("receipt %d, owner slot used %v", r.Sequence, e.entry(t).OwnerSlotUsed)
		}
	})

	t.Run("an unreadable attempt publishes its outputs again", func(t *testing.T) {
		e := newAdmitEnv(t, nil)
		e.m.transport.script(submitted("job-1"), unreadyUsage("job-1"), fetched("image/png", outputPNG))
		first := e.provided(t, e.send(t, "att-1", "intent-1", nil, false), 1, rbrecord.UsageUnreadable, "uncertain", "stopped")
		r := e.ownerReceipts(t, e.reconcile(t, e.k1, e.settleRecord(t, "att-1", 1, false)), rbrecord.OwnerReconciled, "stopped", 1)[0]
		if !slices.Equal(r.Outputs, first.Outputs) || len(r.Outputs) != 1 || *r.Delivery != "complete" ||
			r.Provider.JobRef == nil || r.Usage.Source != "provider-reported" || r.Cost != nil {
			t.Fatalf("receipt %+v", r)
		}
	})

	t.Run("the accepting pin decides after a rotation", func(t *testing.T) {
		e := newAdmitEnv(t, nil)
		e.uncertainAttempt(t, "att-1", "intent-1", 1)
		e.configure(t, func(c *Config) { c.OwnerPin = e.k2.pin })
		record := e.settleRecord(t, "att-1", 1, false)
		e.refusedUnchanged(t, rbrecord.OwnerKey, func() Answer { return e.reconcile(t, e.k2, record) })
		e.ownerReceipts(t, e.reconcile(t, e.k1, record), rbrecord.OwnerReconciled, "open", 1)
	})
}
