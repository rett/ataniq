package rbstate

import (
	"maps"
	"slices"
	"testing"
	"time"

	"ataniq/internal/renderbroker/rbrecord"
)

// The execution tests admit deferred launches on renv-a (admit_test.go),
// change what the send-time recheck reads, and execute them.

// execute executes attempt on renv-a.
func (e *admitEnv) execute(attempt string) Answer { return e.b.Execute("renv-a", attempt) }

// reachesSend requires an execution whose recheck passed to send: one
// submit, whose lost connection gives the attempt its first receipt,
// uncertain PROVIDER_NO_ANSWER at sequence, with the reservation kept.
func (e *admitEnv) reachesSend(t *testing.T, attempt string, sequence int64) {
	t.Helper()
	e.m.transport.script(step{err: ErrConnectionLost})
	r := e.provided(t, e.execute(attempt), sequence, rbrecord.ProviderNoAnswer, "uncertain", "open")
	sends(t, e.m.transport, "submit")
	if r.Provider.JobRef != nil || r.Provider.HTTPStatus != nil || r.Units.Reserved != 1 || r.Usage.Source != "derived" {
		t.Fatalf("receipt %+v", r)
	}
	if a := e.attempt(t, attempt); a.Phase != PhaseUncertain || a.SlotsLeft != 2 || a.Reserved != 1 {
		t.Fatalf("attempt after the send: %+v", a)
	}
	// Sent once: a second execution finds no pending admission.
	want(t, e.unchanged(t, func() Answer { return e.execute(attempt) }), "error", rbrecord.StaleOperation)
}

// refusedAtSend executes att and requires a refusal at send at sequence:
// one signed attempt receipt with code and status in the envelope state, in
// the possibly-sent shape, with the reservation released and the attempt
// discharged in one three-step write. Nothing else in the entry changes.
func (e *admitEnv) refusedAtSend(t *testing.T, attempt string, sequence int64, c rbrecord.Code, status, state string) *rbrecord.Receipt {
	t.Helper()
	before, admitted := e.entry(t), e.attempt(t, attempt)
	e.m.log = nil
	a := e.execute(attempt)
	if a.Kind != "receipt" || code(a) != c || a.EnvelopeState == nil || *a.EnvelopeState != state ||
		len(a.Receipts) != 1 || len(a.Returned) != 0 {
		t.Fatalf("answer %s %q (%v) in %v, want a %s receipt in %s", a.Kind, code(a), a.Err, a.EnvelopeState, c, state)
	}
	if !slices.Equal(e.m.log, []string{"witness", AfterPrepare, "store", AfterStore, "witness"}) {
		t.Fatalf("not the three-step write: %v", e.m.log)
	}
	r := verifiedBy[*rbrecord.Receipt](t, e.signer, a.Receipts[0])
	released := before.Counters
	released.ReservedOpen -= rbrecord.Count(admitted.Reserved)
	if r.Kind != "attempt" || int64(r.Sequence) != sequence || r.Status == nil || *r.Status != status ||
		r.Code == nil || *r.Code != c || string(r.EnvelopeState) != state || r.AttemptID == nil ||
		string(*r.AttemptID) != attempt || r.IntentID == nil || string(*r.IntentID) != admitted.IntentID ||
		r.Request == nil || *r.Request != admitted.Request || r.Model == nil || *r.Model != admitted.Model ||
		r.Provider == nil || r.Provider.JobRef != nil || r.Provider.HTTPStatus != nil ||
		r.Usage.Source != "derived" || len(r.Usage.Readings) != 0 || r.Cost != nil || r.Delivery != nil ||
		len(r.Outputs) != 0 || r.StopDetail != nil || r.Terms == nil || *r.Terms != admitted.Snapshot.Terms ||
		r.KeyLabel == nil || string(*r.KeyLabel) != admitted.Snapshot.KeyLabel || r.Units == nil ||
		r.Units.Unit != "image" || int64(r.Units.Declared) != admitted.Declared || r.Units.Derived == nil ||
		int64(*r.Units.Derived) != admitted.Derived || r.Units.Reserved != 0 || r.Units.Settled != 0 ||
		r.Units.Overrun != 0 || r.Cumulative != released {
		t.Fatalf("receipt %+v", r)
	}
	after, got := e.entry(t), e.attempt(t, attempt)
	if got.Phase != PhaseRefused || got.Reserved != 0 || got.SlotsLeft != 0 || got.PubPending != nil ||
		got.Rev != admitted.Rev+1 || !slices.Equal(got.Receipts, []int64{sequence}) || !got.Called ||
		got.Derived != admitted.Derived || got.JobID != nil {
		t.Fatalf("attempt after the refusal %+v", got)
	}
	if after.Counters != released || after.Bucket.Value != before.Bucket.Value || after.OutputBytes != before.OutputBytes ||
		len(after.Stopped) != len(before.Stopped) || after.OwnerSlotUsed != before.OwnerSlotUsed ||
		len(after.Receipts) != len(before.Receipts)+1 {
		t.Fatalf("entry after the refusal %+v", after)
	}
	s, w := e.m.docs(t)
	if err := EnvelopeAgrees(s, w, "renv-a"); err != nil || !w.Envelopes["renv-a"].Current.Committed {
		t.Fatalf("witness: %v", err)
	}
	// Discharged for good: a second execution finds no pending admission.
	want(t, e.unchanged(t, func() Answer { return e.execute(attempt) }), "error", rbrecord.StaleOperation)
	return r
}

// refusedAtSendAnswer checks an answer that refused attempt at send at
// sequence with code: a refused attempt receipt in the possibly-sent shape,
// the attempt discharged and its reservation released.
func (e *admitEnv) refusedAtSendAnswer(t *testing.T, a Answer, attempt string, sequence int64, c rbrecord.Code) {
	t.Helper()
	r := e.provided(t, a, sequence, c, "refused", "open")
	if r.Provider.JobRef != nil || r.Provider.HTTPStatus != nil || r.Usage.Source != "derived" || r.Units.Reserved != 0 ||
		r.Cumulative.ReservedOpen != 0 {
		t.Fatalf("receipt %+v", r)
	}
	if got := e.attempt(t, attempt); got.Phase != PhaseRefused || got.SlotsLeft != 0 || got.Reserved != 0 {
		t.Fatalf("attempt %+v", got)
	}
}

// withKey changes the key on file for renv-a through an agreeing operator
// change.
func (e *admitEnv) withKey(t *testing.T, f func(*KeyEntry)) {
	t.Helper()
	e.configure(t, func(c *Config) {
		k := c.KeyEntries["flux-prepaid-test"]
		f(&k)
		c.KeyEntries["flux-prepaid-test"] = k
	})
}

// covering is the stored qualification admission would take for renv-a now.
func (e *admitEnv) covering(t *testing.T) (string, bool) {
	t.Helper()
	s, _ := e.m.docs(t)
	env, _, err := ParseEnvelope(e.entry(t).Envelope)
	if err != nil {
		t.Fatal(err)
	}
	return e.b.Covering(s, env, s.Config.KeyEntries["flux-prepaid-test"])
}

func trialEnvelope(r map[string]any) {
	r["purpose"] = "qualification-trial"
	r["caps"] = map[string]any{"per_call_units": 2, "aggregate_units": 4, "max_calls": 4}
}

func TestExecute(t *testing.T) {
	t.Run("a passing recheck reaches the send", func(t *testing.T) {
		e := newAdmitEnv(t, nil)
		e.admitted(t, e.send(t, "att-1", "intent-1", nil, true))
		e.tick("2026-12-09T10:01:00Z")
		// An operator change the recheck does not read refuses nothing.
		e.configure(t, func(c *Config) { c.Limits.DecisionBurst = 3 })
		e.reachesSend(t, "att-1", 1)
	})

	t.Run("a trial reaches the send without a qualification", func(t *testing.T) {
		e := newAdmitEnv(t, trialEnvelope)
		e.admitted(t, e.send(t, "att-1", "intent-1", nil, true))
		e.tick("2026-12-09T10:01:00Z")
		e.configure(t, func(c *Config) { c.Version = "0.0.1-test" })
		e.reachesSend(t, "att-1", 1)
	})

	t.Run("before the recheck", func(t *testing.T) {
		e := newAdmitEnv(t, nil)
		e.admitted(t, e.send(t, "att-1", "intent-1", nil, true))
		e.refusal(t, e.send(t, "att-2", "intent-2", func(r map[string]any) { r["issued_at"] = "2026-12-09T09:00:00Z" }, true),
			1, rbrecord.StaleRequest, "refused", 1, "open")
		e.tick("2026-12-09T10:01:00Z")
		for _, tc := range []struct {
			name, envelope, attempt string
			code                    rbrecord.Code
		}{
			{"unknown envelope", "renv-z", "att-1", rbrecord.EnvelopeUnknown},
			{"unknown attempt", "renv-a", "att-9", rbrecord.AttemptUnknown},
			{"refused before admission", "renv-a", "att-2", rbrecord.StaleOperation},
		} {
			t.Run(tc.name, func(t *testing.T) {
				want(t, e.unchanged(t, func() Answer { return e.b.Execute(tc.envelope, tc.attempt) }), "error", tc.code)
			})
		}
		t.Run("the gate before the recheck", func(t *testing.T) {
			e.tick("2026-12-15T00:00:00Z") // expired as well
			e.change(t, func(_ *StoreDoc, w *WitnessDoc) { w.Envelopes["renv-a"].Quarantine = ptr("STORE_STALE") })
			want(t, e.unchanged(t, e.closure("att-1")), "error", rbrecord.Quarantined)
			e.change(t, func(_ *StoreDoc, w *WitnessDoc) { w.Envelopes["renv-a"].Quarantine = nil })
			e.tick("2026-12-09T09:59:59Z")
			want(t, e.unchanged(t, e.closure("att-1")), "error", rbrecord.ClockRollback)
		})
		t.Run("an earlier process's admission", func(t *testing.T) {
			e.tick("2026-12-09T10:01:00Z")
			e.change(t, func(_ *StoreDoc, w *WitnessDoc) { w.Generation++ })
			e.b = e.start()
			want(t, e.unchanged(t, e.closure("att-1")), "error", rbrecord.StaleOperation)
		})
	})

	// A fenced id: the store lost the entry the witness holds. Execute is
	// deferred work on it, which answers STORE_STALE at run time (section
	// 7.4, vector 68); only a launch answers ENVELOPE_UNKNOWN.
	t.Run("a fenced envelope", func(t *testing.T) {
		e := newAdmitEnv(t, nil)
		e.admitted(t, e.send(t, "att-1", "intent-1", nil, true))
		launch := e.sealedLaunch(t, "att-2", "intent-2", nil)
		e.change(t, func(s *StoreDoc, _ *WitnessDoc) { delete(s.Envelopes, "renv-a") })
		want(t, e.unchanged(t, e.closure("att-1")), "error", rbrecord.StoreStale)
		want(t, e.unchanged(t, func() Answer { return e.b.Launch(launch, true) }), "error", rbrecord.EnvelopeUnknown)
	})

	// Each row changes what the recheck reads after a deferred admission;
	// the first failure in order decides.
	expire := func(t *testing.T, e *admitEnv) { e.tick("2026-12-15T00:00:00Z") }
	stop := func(t *testing.T, e *admitEnv) {
		e.refusal(t, e.send(t, "att-9", "intent-9", func(r map[string]any) { body(r)["output_format"] = "jpeg" }, false),
			1, rbrecord.BoundFormat, "refused", -1, "stopped")
	}
	autoTopUp := func(t *testing.T, e *admitEnv) { e.withKey(t, func(k *KeyEntry) { k.AutoTopUp = true }) }
	uninstall := func(t *testing.T, e *admitEnv) {
		e.configure(t, func(c *Config) { delete(c.InstalledPacks, "flux-3-1") })
	}
	planTier := func(t *testing.T, e *admitEnv) { e.withKey(t, func(k *KeyEntry) { k.Terms.PlanTier = "another-tier" }) }
	rows := []struct {
		name     string
		envelope func(map[string]any)
		setup    []func(*testing.T, *admitEnv)
		code     rbrecord.Code
		status   string
		state    string
	}{
		{name: "stopped before expired", setup: []func(*testing.T, *admitEnv){stop, expire},
			code: rbrecord.EnvelopeStopped, status: "refused", state: "stopped"},
		{name: "expired before the key", setup: []func(*testing.T, *admitEnv){autoTopUp, expire},
			code: rbrecord.EnvelopeExpired, status: "refused"},
		{name: "at expires_at", envelope: func(r map[string]any) {
			r["not_before"], r["expires_at"] = "2026-12-09T10:00:00Z", "2026-12-10T00:00:00Z"
		}, setup: []func(*testing.T, *admitEnv){func(t *testing.T, e *admitEnv) { e.tick("2026-12-10T00:00:00Z") }},
			code: rbrecord.EnvelopeExpired, status: "refused"},
		{name: "auto top-up before the pack", setup: []func(*testing.T, *admitEnv){autoTopUp, uninstall},
			code: rbrecord.CredentialPolicy, status: "unsupported"},
		{name: "key kind", setup: []func(*testing.T, *admitEnv){func(t *testing.T, e *admitEnv) {
			e.withKey(t, func(k *KeyEntry) { k.Kind = "subscription" })
		}}, code: rbrecord.CredentialPolicy, status: "unsupported"},
		{name: "not prepaid", setup: []func(*testing.T, *admitEnv){func(t *testing.T, e *admitEnv) {
			e.withKey(t, func(k *KeyEntry) { k.Prepaid = false })
		}}, code: rbrecord.CredentialPolicy, status: "unsupported"},
		{name: "label removed", setup: []func(*testing.T, *admitEnv){func(t *testing.T, e *admitEnv) {
			e.configure(t, func(c *Config) { delete(c.KeyEntries, "flux-prepaid-test") })
		}}, code: rbrecord.CredentialPolicy, status: "unsupported"},
		{name: "no key held under the label any more, before the pack", setup: []func(*testing.T, *admitEnv){uninstall,
			func(t *testing.T, e *admitEnv) { e.m.transport.missing = map[string]bool{"flux-prepaid-test": true} }},
			code: rbrecord.CredentialPolicy, status: "unsupported"},
		{name: "pack uninstalled before the terms", setup: []func(*testing.T, *admitEnv){planTier, uninstall},
			code: rbrecord.PackNotInstalled, status: "unsupported"},
		{name: "pack installed under another digest", setup: []func(*testing.T, *admitEnv){func(t *testing.T, e *admitEnv) {
			e.configure(t, func(c *Config) { c.InstalledPacks["flux-3-1"] = e.alt })
		}}, code: rbrecord.PackNotInstalled, status: "unsupported"},
		{name: "pack no longer loaded", setup: []func(*testing.T, *admitEnv){func(t *testing.T, e *admitEnv) {
			packs := maps.Clone(e.packs)
			delete(packs, "pack-fixture")
			// The same process, so the admission and its wall clock are
			// still its own; only its pack directory went away.
			e.b.deps.Packs = packs
		}}, code: rbrecord.PackNotInstalled, status: "unsupported"},
		{name: "terms rotated, a new qualification for them", setup: []func(*testing.T, *admitEnv){planTier,
			func(t *testing.T, e *admitEnv) {
				want(t, e.b.Qualify(e.record(t, e.k1, func(r map[string]any) {
					r["terms"].(map[string]any)["plan_tier"] = "another-tier"
				})), "qualified", "")
				if _, ok := e.covering(t); !ok {
					t.Fatal("the new qualification does not cover the new terms")
				}
			}}, code: rbrecord.QualificationMissing, status: "unsupported"},
	}
	for _, tc := range rows {
		t.Run(tc.name, func(t *testing.T) {
			e := newAdmitEnv(t, tc.envelope)
			e.admitted(t, e.send(t, "att-1", "intent-1", nil, true))
			e.tick("2026-12-09T10:01:00Z")
			for _, f := range tc.setup {
				f(t, e)
			}
			state := tc.state
			if state == "" {
				state = "open"
			}
			sequence := int64(len(e.entry(t).Receipts)) + 1
			e.refusedAtSend(t, "att-1", sequence, tc.code, tc.status, state)
		})
	}

	// Gap 1 of the shared vectors: the binding to the attempt's own
	// recorded qualification. An agreeing rotation prunes Q1, the
	// admission's own, with the terms unchanged; Q3 under the new pin covers
	// the same terms under another digest. Q3 would admit a new launch, and
	// a broker that accepted any covering record would send; the attempt is
	// refused.
	t.Run("only the attempt's own qualification", func(t *testing.T) {
		e := newAdmitEnv(t, nil)
		e.admitted(t, e.send(t, "att-1", "intent-1", nil, true))
		q1 := *e.attempt(t, "att-1").Qualification
		e.tick("2026-12-09T10:01:00Z")
		e.configure(t, func(c *Config) { c.OwnerPin = e.k2.pin })
		if store, witness := e.storedDigests(t); len(store) != 0 || len(witness) != 0 {
			t.Fatalf("the rotation kept %v, %v", store, witness)
		}
		// The record digest leaves the signature out, so Q3 differs from Q1
		// in content (its issue time), not only in its signer.
		q3 := e.record(t, e.k2, func(r map[string]any) { r["issued_at"] = "2026-12-09T10:00:00Z" })
		want(t, e.b.Qualify(q3), "qualified", "")
		if d, ok := e.covering(t); !ok || d != recordDigest(t, q3) || d == q1 {
			t.Fatalf("covering %s %v, want Q3 %s beside Q1 %s", d, ok, recordDigest(t, q3), q1)
		}
		r := e.refusedAtSend(t, "att-1", 1, rbrecord.QualificationMissing, "unsupported", "open")
		if r.Cumulative != (rbrecord.Counters{Calls: 1}) {
			t.Fatalf("cumulative %+v", r.Cumulative)
		}
	})

	// Gap 2 of the shared vectors: the attributed-terms equality alone. Only
	// declared_on changes, which no qualification reads, so the attempt's
	// own qualification still covers the current terms.
	t.Run("the attributed terms alone", func(t *testing.T) {
		e := newAdmitEnv(t, nil)
		e.admitted(t, e.send(t, "att-1", "intent-1", nil, true))
		own := *e.attempt(t, "att-1").Qualification
		e.tick("2026-12-09T10:01:00Z")
		e.withKey(t, func(k *KeyEntry) { k.Terms.DeclaredOn = "2026-12-09" })
		if d, ok := e.covering(t); !ok || d != own {
			t.Fatalf("covering %s %v, want the attempt's own %s", d, ok, own)
		}
		e.refusedAtSend(t, "att-1", 1, rbrecord.QualificationMissing, "unsupported", "open")
	})

	t.Run("the attributed terms of a trial", func(t *testing.T) {
		e := newAdmitEnv(t, trialEnvelope)
		e.admitted(t, e.send(t, "att-1", "intent-1", nil, true))
		if e.attempt(t, "att-1").Qualification != nil {
			t.Fatal("a trial admission records a qualification")
		}
		e.tick("2026-12-09T10:01:00Z")
		planTier(t, e)
		e.refusedAtSend(t, "att-1", 1, rbrecord.QualificationMissing, "unsupported", "open")
	})

	// A full ledger: two admissions are executed after a stop and the
	// terminal stop. Each refusal takes its attempt's own reserved slot,
	// never a general one or the owner slot (vector 63c).
	t.Run("a terminal ledger", func(t *testing.T) {
		e := newAdmitEnv(t, nil)
		e.configure(t, func(c *Config) { c.Limits.MaxReceiptsPerEnvelope, c.Limits.ReceiptReserve = 10, 3 })
		e.admitted(t, e.send(t, "att-a", "intent-a", nil, true))
		e.admitted(t, e.send(t, "att-b", "intent-b", nil, true))
		e.tick("2026-12-09T10:01:00Z")
		stop(t, e)
		e.refusal(t, e.send(t, "att-c", "intent-c", nil, false), 2, rbrecord.EnvelopeStopped, "refused", -1, "stopped")
		a := e.send(t, "att-d", "intent-d", nil, false)
		if a.Kind != "receipt" || code(a) != rbrecord.ReceiptCapReached || !e.entry(t).Terminal {
			t.Fatalf("answer %s %q (%v), want the terminal stop", a.Kind, code(a), a.Err)
		}
		e.tick("2026-12-09T10:02:00Z")
		e.refusedAtSend(t, "att-a", 4, rbrecord.EnvelopeStopped, "refused", "stopped")
		e.refusedAtSend(t, "att-b", 5, rbrecord.EnvelopeStopped, "refused", "stopped")
		entry := e.entry(t)
		reserved, err := reservedSlots(entry, nil, e.m.now)
		if err != nil || reserved != 0 || entry.OwnerSlotUsed || entry.Counters != (rbrecord.Counters{Calls: 2}) {
			t.Fatalf("after both refusals: reserved %d (%v), entry %+v", reserved, err, entry)
		}
	})
}

// closure is the execution of attempt on renv-a, for unchanged.
func (e *admitEnv) closure(attempt string) func() Answer {
	return func() Answer { return e.execute(attempt) }
}

// RunSendStopMutant exercises the common post-admission send path directly:
// the vector event grammar cannot place a stop inside an immediate launch.
func RunSendStopMutant(t *testing.T, name string) {
	e := newAdmitEnv(t, nil)
	e.admitted(t, e.send(t, "att-1", "intent-1", withWallClock(1), true))
	admitted := e.entry(t)
	e.appended(t, e.b.Stop(e.notification(t, "OUTPUT_MISMATCH", nil, nil)), 1, rbrecord.QargiStop, nil, "stopped")
	store, _ := e.m.docs(t)
	entry := store.Envelopes["renv-a"]
	env, _, err := ParseEnvelope(entry.Envelope)
	if err != nil {
		t.Fatal(err)
	}
	attempt := e.attempt(t, "att-1")
	now := e.b.now()
	clock, ok := e.b.heldWallClock("renv-a", "att-1")
	if !ok {
		t.Fatal("lost the admission clock")
	}
	mono := e.b.deps.Monotonic()
	clock.charge(now, mono.Add(-2*time.Second), clock.limit)
	switch name {
	case "WallClockFirst":
		if clock.remainingAt(now, mono) > 0 {
			t.Fatal("wall-clock-first mutant would not refuse")
		}
	case "NoImmediateStopRecheck":
		if v := e.b.sendRecheck(store, admitted, env, attempt, now); v != nil {
			t.Fatalf("admission-time check refused: %v", v)
		}
	default:
		t.Fatal(name)
	}
	before, err := Summarize("renv-a", entry)
	if err != nil {
		t.Fatal(err)
	}
	_, unlock := e.b.clocked()
	defer unlock()
	got := e.b.sendAttempt(store, "renv-a", entry, before, env, attempt, clock)
	e.provided(t, got, 2, rbrecord.EnvelopeStopped, "refused", "stopped")
	sends(t, e.m.transport)
}
