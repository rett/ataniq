package rbstate

import (
	"bytes"
	"encoding/json"
	"maps"
	"slices"
	"testing"

	"ataniq/internal/renderbroker/rbrecord"
)

func keyEntriesChange(t *testing.T, entries map[string]KeyEntry) []byte {
	t.Helper()
	wire, err := json.Marshal(map[string]any{"key_entries": entries})
	if err != nil {
		t.Fatal(err)
	}
	return wire
}

func configChange(t *testing.T, c Config) []byte {
	t.Helper()
	wire, err := json.Marshal(map[string]any{"config": c})
	if err != nil {
		t.Fatal(err)
	}
	return wire
}

func cloneConfig(c Config) Config {
	c.InstalledPacks = maps.Clone(c.InstalledPacks)
	c.KeyEntries = maps.Clone(c.KeyEntries)
	return c
}

// storedDigests lists the store's and the witness's qualification digests.
func (e *policyEnv) storedDigests(t *testing.T) (store, witness []string) {
	t.Helper()
	s, w := e.qualifications(t)
	return slices.Sorted(maps.Keys(s)), slices.Sorted(maps.Keys(w))
}

func (e *policyEnv) storeConfig(t *testing.T) Config {
	t.Helper()
	s, _ := e.m.docs(t)
	return s.Config
}

func TestOperator(t *testing.T) {
	t.Run("key entries", func(t *testing.T) {
		e := newPolicyEnv(t)
		entries := maps.Clone(e.config.KeyEntries)
		entry := entries["flux-prepaid-test"]
		entry.Terms.PlanTier = "rotated-plan"
		entries["flux-prepaid-test"] = entry
		entries["flux-subscription-test"] = KeyEntry{Kind: "subscription", Terms: entry.Terms}
		e.tick("2026-12-09T10:01:00Z")
		want(t, e.b.Operator(keyEntriesChange(t, entries)), "ok", "")
		got := e.storeConfig(t)
		wantConfig := cloneConfig(e.config)
		wantConfig.KeyEntries = entries
		if mustDigest(t, got) != mustDigest(t, wantConfig) || !e.agrees(t) {
			t.Fatalf("config %+v", got)
		}
		if _, w := e.m.docs(t); w.LastTime == nil || *w.LastTime != e.m.now {
			t.Fatal("the operator change did not raise the clock floor")
		}
	})

	t.Run("whole configuration", func(t *testing.T) {
		e := newPolicyEnv(t)
		next := cloneConfig(e.config)
		next.Version = "0.0.1-test"
		next.Limits.DecisionBurst = 3
		e.tick("2026-12-09T10:01:00Z")
		want(t, e.b.Operator(configChange(t, next)), "ok", "")
		if mustDigest(t, e.storeConfig(t)) != mustDigest(t, next) || !e.agrees(t) {
			t.Fatal("the whole configuration was not applied and witnessed")
		}
	})

	t.Run("refusals", func(t *testing.T) {
		e := newPolicyEnv(t)
		e.tick("2026-12-09T10:05:00Z")
		want(t, e.b.Operator(keyEntriesChange(t, e.config.KeyEntries)), "ok", "")
		missing, _ := json.Marshal(map[string]any{"key_entries": map[string]any{"k": map[string]any{"kind": "api-key"}}})
		for _, c := range []struct {
			name   string
			change []byte
			code   rbrecord.Code
		}{
			{"no change", nil, rbrecord.Malformed},
			{"empty", []byte(`{}`), rbrecord.Malformed},
			{"both", []byte(`{"key_entries":{},"config":null}`), rbrecord.Malformed},
			{"unknown member", []byte(`{"limits":{}}`), rbrecord.Malformed},
			{"null entries", []byte(`{"key_entries":null}`), rbrecord.Malformed},
			{"incomplete entry", missing, rbrecord.Malformed},
			{"config member unknown", bytes.Replace(configChange(t, e.config), []byte(`"version"`), []byte(`"extra":1,"version"`), 1), rbrecord.Malformed},
			{"config member missing", bytes.Replace(configChange(t, e.config), []byte(`"version":"0.0.0-test",`), nil, 1), rbrecord.Malformed},
			{"duplicate member", []byte(`{"key_entries":{},"key_entries":{}}`), rbrecord.Malformed},
		} {
			t.Run(c.name, func(t *testing.T) {
				e.refusedUnchanged(t, c.code, func() Answer { return e.b.Operator(c.change) })
			})
		}
		t.Run("clock", func(t *testing.T) {
			e.tick("2026-12-09T10:04:59Z")
			defer e.tick("2026-12-09T10:05:00Z")
			e.refusedUnchanged(t, rbrecord.ClockRollback, func() Answer { return e.b.Operator(keyEntriesChange(t, e.config.KeyEntries)) })
		})
		t.Run("down", func(t *testing.T) {
			e.b.Crash()
			e.refusedUnchanged(t, rbrecord.BrokerDown, func() Answer { return e.b.Operator(nil) })
		})
	})

	// A pin rotation prunes every qualification under the old pin, from the
	// store and the witness together; rotating back prunes the new pin's.
	t.Run("rotation prunes", func(t *testing.T) {
		e := newPolicyEnv(t)
		a1, alt1 := e.record(t, e.k1, nil), e.record(t, e.k1, func(r map[string]any) {
			r["pack"] = map[string]any{"name": "flux-3-1-alt", "sha256": e.alt}
		})
		e.tick("2026-12-09T10:01:00Z")
		want(t, e.b.Qualify(a1), "qualified", "")
		want(t, e.b.Qualify(alt1), "qualified", "")
		k2 := cloneConfig(e.config)
		k2.OwnerPin = e.k2.pin
		e.tick("2026-12-09T10:02:00Z")
		want(t, e.b.Operator(configChange(t, k2)), "ok", "")
		if s, w := e.storedDigests(t); len(s) != 0 || len(w) != 0 || !e.agrees(t) {
			t.Fatalf("after the rotation: store %v, witness %v", s, w)
		}
		a2 := e.record(t, e.k2, nil)
		want(t, e.b.Qualify(a2), "qualified", "")
		e.refusedUnchanged(t, rbrecord.OwnerKey, func() Answer { return e.b.Qualify(a1) })
		e.tick("2026-12-09T10:03:00Z")
		want(t, e.b.Operator(configChange(t, e.config)), "ok", "")
		if s, w := e.storedDigests(t); len(s) != 0 || len(w) != 0 {
			t.Fatalf("after rotating back: store %v, witness %v", s, w)
		}
	})

	// Only what no longer verifies is pruned: a removed pack's records go,
	// other packs' records and every record under a limits-only or a terms
	// change stay.
	t.Run("prune precision", func(t *testing.T) {
		e := newPolicyEnv(t)
		a, alt := e.record(t, e.k1, nil), e.record(t, e.k1, func(r map[string]any) {
			r["pack"] = map[string]any{"name": "flux-3-1-alt", "sha256": e.alt}
		})
		e.tick("2026-12-09T10:01:00Z")
		want(t, e.b.Qualify(a), "qualified", "")
		want(t, e.b.Qualify(alt), "qualified", "")
		both := []string{recordDigest(t, a), recordDigest(t, alt)}
		slices.Sort(both)

		limits := cloneConfig(e.config)
		limits.Limits.MaxReceiptsPerEnvelope = 8
		want(t, e.b.Operator(configChange(t, limits)), "ok", "")
		entries := maps.Clone(e.config.KeyEntries)
		entry := entries["flux-prepaid-test"]
		entry.Terms.PlanTier, entry.AutoTopUp = "rotated-plan", true
		entries["flux-prepaid-test"] = entry
		want(t, e.b.Operator(keyEntriesChange(t, entries)), "ok", "")
		if s, w := e.storedDigests(t); !slices.Equal(s, both) || !slices.Equal(w, both) {
			t.Fatalf("limits and terms changes pruned: store %v, witness %v", s, w)
		}

		removed := cloneConfig(e.storeConfig(t))
		delete(removed.InstalledPacks, "flux-3-1-alt")
		want(t, e.b.Operator(configChange(t, removed)), "ok", "")
		if s, w := e.storedDigests(t); !slices.Equal(s, []string{recordDigest(t, a)}) || !slices.Equal(w, s) || !e.agrees(t) {
			t.Fatalf("pack removal: store %v, witness %v", s, w)
		}
		// A reinstalled pack under another digest does not bring a record back.
		removed.InstalledPacks["flux-3-1-alt"] = e.fixture
		want(t, e.b.Operator(configChange(t, removed)), "ok", "")
		e.refusedUnchanged(t, rbrecord.PackNotInstalled, func() Answer { return e.b.Qualify(alt) })
	})

	// While the policy disagrees, only the witnessed configuration is
	// accepted, and the step restores exactly the witnessed qualifications.
	t.Run("operator exit", func(t *testing.T) {
		e := newPolicyEnv(t)
		a := e.record(t, e.k1, nil)
		e.tick("2026-12-09T10:01:00Z")
		want(t, e.b.Qualify(a), "qualified", "")
		snapshot := bytes.Clone(e.m.store)
		revoked := maps.Clone(e.config.KeyEntries)
		entry := revoked["flux-prepaid-test"]
		entry.Kind, entry.Prepaid = "subscription", false
		revoked["flux-prepaid-test"] = entry
		alt := e.record(t, e.k1, func(r map[string]any) {
			r["pack"] = map[string]any{"name": "flux-3-1-alt", "sha256": e.alt}
		})
		e.tick("2026-12-09T10:02:00Z")
		want(t, e.b.Operator(keyEntriesChange(t, revoked)), "ok", "")
		want(t, e.b.Qualify(alt), "qualified", "")
		_, w := e.m.docs(t)
		policy := w.Policy

		// The restored copy has the old key entries, lacks alt and holds a
		// record outside the witnessed set.
		s, err := ParseStore(snapshot)
		if err != nil {
			t.Fatal(err)
		}
		forged := e.record(t, e.k1, func(r map[string]any) { r["issued_at"] = "2026-12-08T09:30:00Z" })
		s.Qualifications[recordDigest(t, forged)] = canonicalWire(t, forged)
		restored, _ := s.Encode()
		e.tick("2026-12-09T10:03:00Z")
		e.stale(t, restored)

		other := cloneConfig(e.config)
		other.KeyEntries = revoked
		other.Version = "0.0.9-other"
		e.tick("2026-12-09T10:04:00Z")
		for name, change := range map[string][]byte{
			"another configuration": configChange(t, other),
			"the restored entries":  keyEntriesChange(t, e.config.KeyEntries),
			"the restored config":   configChange(t, e.config),
		} {
			t.Run(name, func(t *testing.T) {
				e.refusedUnchanged(t, rbrecord.StoreStale, func() Answer { return e.b.Operator(change) })
			})
		}
		// No other policy change gets through: a qualification outside the
		// set, or an operator change, while the policy disagrees.
		e.refusedUnchanged(t, rbrecord.StoreStale, func() Answer { return e.b.Qualify(e.record(t, e.k2, nil)) })
		e.tick("2026-12-09T10:01:59Z")
		e.refusedUnchanged(t, rbrecord.ClockRollback, func() Answer { return e.b.Operator(keyEntriesChange(t, revoked)) })

		// The exact witnessed configuration, given as key entries.
		e.tick("2026-12-09T10:05:00Z")
		want(t, e.b.Operator(keyEntriesChange(t, revoked)), "ok", "")
		store, witness := e.qualifications(t)
		if !samePolicy(Policy{Qualifications: store}, Policy{Qualifications: witness}) || !e.agrees(t) {
			t.Fatalf("store %v, witness %v", slices.Sorted(maps.Keys(store)), slices.Sorted(maps.Keys(witness)))
		}
		_, w = e.m.docs(t)
		if !samePolicy(w.Policy, policy) || *w.LastTime != e.m.now || e.b.Deferred() || e.b.Down() {
			t.Fatal("the exit must leave the witnessed policy, raise the floor and finish the deferred startup")
		}
	})

	// A run-time disagreement (a forged qualification injected into the
	// running store) defers no startup: the exact step restores agreement
	// and nothing else runs (vector 38c).
	t.Run("run-time disagreement", func(t *testing.T) {
		e := newPolicyEnv(t)
		e.tick("2026-12-09T10:01:00Z")
		want(t, e.b.Qualify(e.record(t, e.k1, nil)), "qualified", "")
		s, _ := e.m.docs(t)
		forged := e.record(t, e.k1, func(r map[string]any) { r["issued_at"] = "2026-12-08T09:30:00Z" })
		s.Qualifications[recordDigest(t, forged)] = canonicalWire(t, forged)
		e.m.set(t, s, nil)
		e.tick("2026-12-09T10:02:00Z")
		want(t, e.b.Operator(keyEntriesChange(t, e.config.KeyEntries)), "ok", "")
		if st, w := e.storedDigests(t); len(st) != 1 || !slices.Equal(st, w) || !e.agrees(t) || e.b.Down() {
			t.Fatalf("store %v, witness %v", st, w)
		}
	})

	t.Run("operator exit runs the deferred startup checks", func(t *testing.T) {
		e := newPolicyEnv(t)
		e.tick("2026-12-09T10:01:00Z")
		register(t, e.b, "renv-a")
		snapshot := bytes.Clone(e.m.store)
		next := cloneConfig(e.config)
		next.OwnerPin = e.k2.pin
		want(t, e.b.Operator(configChange(t, next)), "ok", "")
		e.tick("2026-12-09T10:02:00Z")
		e.stale(t, snapshot)
		e.tick("2026-12-09T10:03:00Z")
		// The exit restores agreement and runs the deferred checks in the
		// same operation: the test entry's stored envelope is no record, so
		// step 1 freezes it, in the witness and in the store's copy.
		want(t, e.b.Operator(configChange(t, next)), "ok", "")
		if e.b.Down() || e.b.Deferred() {
			t.Fatalf("down %v, deferred %v", e.b.Down(), e.b.Deferred())
		}
		s, w := e.m.docs(t)
		if q := w.Envelopes["renv-a"].Quarantine; q == nil || *q != BindingInvalid || !CopiesAgree(s.Envelopes["renv-a"], w.Envelopes["renv-a"]) {
			t.Fatalf("quarantine %v, copy %v", q, s.Envelopes["renv-a"].Quarantined)
		}
	})

	t.Run("steps toward the witness only", func(t *testing.T) {
		w := Policy{Config: "sha256:w", Qualifications: map[string]json.RawMessage{"a": json.RawMessage(`{"a":1}`)}}
		q := func(kv ...string) map[string]json.RawMessage {
			m := map[string]json.RawMessage{}
			for i := 0; i < len(kv); i += 2 {
				m[kv[i]] = json.RawMessage(kv[i+1])
			}
			return m
		}
		for _, c := range []struct {
			name          string
			before, after Policy
			ok            bool
		}{
			{"put back the witnessed record", Policy{"sha256:s", q()}, Policy{"sha256:s", q("a", `{"a":1}`)}, true},
			{"replace bytes by the witnessed", Policy{"sha256:s", q("a", `{"a":2}`)}, Policy{"sha256:s", q("a", `{"a":1}`)}, true},
			{"remove a record outside the set", Policy{"sha256:s", q("x", `{}`)}, Policy{"sha256:s", q()}, true},
			{"take the witnessed config", Policy{"sha256:s", q()}, Policy{"sha256:w", q()}, true},
			{"another config", Policy{"sha256:s", q()}, Policy{"sha256:t", q()}, false},
			{"add a record outside the set", Policy{"sha256:s", q()}, Policy{"sha256:s", q("x", `{}`)}, false},
			{"other bytes under a witnessed digest", Policy{"sha256:s", q()}, Policy{"sha256:s", q("a", `{"a":2}`)}, false},
			{"remove the witnessed record", Policy{"sha256:s", q("a", `{"a":1}`)}, Policy{"sha256:s", q()}, false},
		} {
			if got := towardWitness(c.before, c.after, w); got != c.ok {
				t.Errorf("%s: %v", c.name, got)
			}
		}
	})
}

func mustDigest(t *testing.T, c Config) string {
	t.Helper()
	d, err := configDigest(c)
	if err != nil {
		t.Fatal(err)
	}
	return d
}
