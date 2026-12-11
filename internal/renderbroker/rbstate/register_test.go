package rbstate

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"maps"
	"testing"
	"time"

	"ataniq/internal/renderbroker/rbjson"
	"ataniq/internal/renderbroker/rbrecord"
	"ataniq/internal/renderbroker/rbsig"
)

// The registration tests sign their own envelopes with the test owner keys
// of the qualification tests, and acknowledge them with a test broker key.

// edSigner is a test broker key.
type edSigner struct{ key ed25519.PrivateKey }

func newEdSigner(seed byte) edSigner {
	return edSigner{ed25519.NewKeyFromSeed(bytes.Repeat([]byte{seed}, ed25519.SeedSize))}
}

func (s edSigner) KeyID() string {
	id, _ := rbsig.KeyID(s.key.Public().(ed25519.PublicKey))
	return id
}

func (s edSigner) Sign(message []byte) (rbsig.EdSignature, error) {
	return rbsig.SignEd25519(s.key, message)
}

// registerEnv is the policy environment with a broker key and the limits
// and key entries registration reads.
type registerEnv struct {
	*policyEnv
	signer edSigner
	gate   edSigner
}

func newRegisterEnv(t *testing.T) *registerEnv {
	t.Helper()
	e := &registerEnv{policyEnv: newPolicyEnv(t), signer: newEdSigner(5), gate: newEdSigner(6)}
	terms := e.config.KeyEntries["flux-prepaid-test"].Terms
	e.config.KeyEntries = map[string]KeyEntry{
		"flux-prepaid-test":      {Kind: "api-key", Prepaid: true, Terms: terms},
		"flux-autotopup-test":    {Kind: "api-key", Prepaid: true, AutoTopUp: true, Terms: terms},
		"flux-unprepaid-test":    {Kind: "api-key", Terms: terms},
		"flux-subscription-test": {Kind: "subscription", Prepaid: true, Terms: terms},
	}
	e.config.Limits.MaxEnvelopeLifetimeSeconds = 7 * 24 * 3600
	e.config.Limits.TrialMaxCalls, e.config.Limits.TrialMaxUnits = 4, 4
	s, w, err := NewDomains(e.config)
	if err != nil {
		t.Fatal(err)
	}
	e.m.set(t, s, w)
	e.b = e.start()
	e.tick("2026-12-09T09:00:00Z")
	want(t, e.b.Qualify(e.record(t, e.k1, nil)), "qualified", "")
	e.tick("2026-12-09T10:00:00Z")
	return e
}

// start starts a process on the domains as they are, with the broker key.
func (e *registerEnv) start() *Broker {
	deps := e.m.deps()
	deps.Packs, deps.Signer = e.packs, e.signer
	return New(deps)
}

// envelope is an unsigned ordinary envelope for id under the fixture pack
// that lies within the pack, the stored qualification and the key on file.
func (e *registerEnv) envelope(id string) map[string]any {
	return map[string]any{
		"format": "render-envelope/1", "id": id, "work_item": "work-item-1", "purpose": "ordinary",
		"generator": map[string]any{"pack": "flux-3-1", "pack_sha256": e.fixture, "model": "flux-3.1-quality",
			"operation": "submit-poll-fetch/1"},
		"unit": "image",
		"caps": map[string]any{"per_call_units": 4, "aggregate_units": 8, "max_calls": 10},
		"bounds": map[string]any{"max_images_per_call": 4, "max_mp_tier": 2, "max_reference_images": 4,
			"output_formats": []any{"jpeg", "png"}},
		"hosts": map[string]any{"submit": []any{"api.bfl.ai"}, "poll": []any{"api.bfl.ai"},
			"download": []any{"download-2.test.invalid"}},
		"not_before": "2026-12-08T00:00:00Z", "expires_at": "2026-12-15T00:00:00Z",
		"credential": map[string]any{"kind": "api-key", "label": "flux-prepaid-test",
			"prepaid": map[string]any{"declared": true, "auto_top_up": false, "source": "owner-declared"}},
		"ceiling":  map[string]any{"kind": "prepaid-balance"},
		"estimate": map[string]any{"currency": "USD", "per_unit": "0.030", "as_of": "2026-12-08", "estimate_only": true},
		"gate_key": map[string]any{"alg": "ed25519", "key_id": e.gate.KeyID(),
			"public": base64.StdEncoding.EncodeToString(e.gate.key.Public().(ed25519.PublicKey))},
		"predecessor":   nil,
		"broker_key_id": e.signer.KeyID(),
		"issued_at":     "2026-12-08T09:00:00Z",
	}
}

// sealed signs the envelope for id, changed by edit, with o.
func (e *registerEnv) sealed(t *testing.T, o owner, id string, edit func(map[string]any)) []byte {
	t.Helper()
	r := e.envelope(id)
	if edit != nil {
		edit(r)
	}
	return o.sign(t, r, "render-envelope", "sha512")
}

// change edits both domains as they are, outside any operation.
func (e *registerEnv) change(t *testing.T, f func(s *StoreDoc, w *WitnessDoc)) {
	t.Helper()
	s, w := e.m.docs(t)
	f(s, w)
	e.m.set(t, s, w)
}

// commit rewrites an envelope's entry through the three-step write, so the
// store and the witness still agree.
func (e *registerEnv) commit(t *testing.T, id string, f func(*Entry)) {
	t.Helper()
	if err := e.b.envelopeAt(id, e.m.now, func(s *StoreDoc, _ *WitnessDoc) error {
		f(s.Envelopes[id])
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// ackOf checks an acknowledgement and returns its registration record.
func (e *registerEnv) ackOf(t *testing.T, a Answer, state string) *rbrecord.Registration {
	t.Helper()
	if a.Kind != "ack" || a.Code != nil || a.EnvelopeState == nil || *a.EnvelopeState != state ||
		len(a.Receipts)+len(a.Returned) > 0 {
		t.Fatalf("answer %+v (%v), want ack %s", a, a.Err, state)
	}
	return verifiedBy[*rbrecord.Registration](t, e.signer, a.Ack)
}

// verifiedBy decodes a broker record and checks its signature.
func verifiedBy[T rbrecord.Record](t *testing.T, s edSigner, wire []byte) T {
	t.Helper()
	rec, err := rbrecord.Decode(wire)
	if err != nil {
		t.Fatalf("broker record: %v", err)
	}
	message, err := rbjson.RecordBytes(wire)
	if err != nil {
		t.Fatal(err)
	}
	var sig rbsig.EdSignature
	o, _ := rbjson.Parse(wire)
	raw, _ := json.Marshal(o["signature"])
	if err := json.Unmarshal(raw, &sig); err != nil {
		t.Fatal(err)
	}
	if err := rbsig.VerifyEd25519(s.key.Public().(ed25519.PublicKey), message, sig); err != nil {
		t.Fatalf("broker signature: %v", err)
	}
	typed, ok := rec.(T)
	if !ok {
		t.Fatalf("broker record %T", rec)
	}
	return typed
}

func TestRegister(t *testing.T) {
	t.Run("a new envelope", func(t *testing.T) {
		e := newRegisterEnv(t)
		wire := e.sealed(t, e.k1, "renv-a", nil)
		reg := e.ackOf(t, e.b.Register(wire), "open")
		digest := recordDigest(t, wire)
		if reg.Envelope.ID != "renv-a" || string(reg.Envelope.SHA256) != digest || reg.Owner != e.k1.pin ||
			reg.BrokerKeyID != e.signer.KeyID() || reg.Pack.Name != "flux-3-1" || string(reg.Pack.SHA256) != e.fixture ||
			reg.Head != nil || reg.RegisteredAt != "2026-12-09T10:00:00Z" || reg.Time != "2026-12-09T10:00:00Z" {
			t.Fatalf("registration %+v", reg)
		}
		s, w := e.m.docs(t)
		entry := s.Envelopes["renv-a"]
		if entry == nil || !bytes.Equal(entry.Envelope, canonicalWire(t, wire)) || entry.OwnerPin != e.k1.pin ||
			*entry.Digest != digest || entry.RegisteredAt != e.m.now || len(entry.Receipts) != 0 ||
			entry.Bucket.Value != (Bucket{Time: e.m.now, Tokens: e.config.Limits.DecisionBurst}) {
			t.Fatalf("store entry %+v", entry)
		}
		we := w.Envelopes["renv-a"]
		if err := EnvelopeAgrees(s, w, "renv-a"); err != nil || we.Current == nil || !we.Current.Committed ||
			we.Previous != nil || w.LastTime == nil || *w.LastTime != e.m.now {
			t.Fatalf("witness %+v: %v", we, err)
		}
		if !endsWith(e.m.log, "witness", AfterPrepare, "store", AfterStore, "witness") {
			t.Fatalf("not the three-step write: %v", e.m.log)
		}

		// The identical record later is a fresh acknowledgement that
		// changes nothing.
		e.tick("2026-12-09T11:00:00Z")
		before := e.domains()
		again := e.ackOf(t, e.b.Register(wire), "open")
		if again.RegisteredAt != reg.RegisteredAt || again.Time != "2026-12-09T11:00:00Z" || again.Head != nil {
			t.Fatalf("re-registration %+v", again)
		}
		if !bytes.Equal(before, e.domains()) {
			t.Fatal("an identical re-registration wrote")
		}
	})

	t.Run("a qualification trial", func(t *testing.T) {
		e := newRegisterEnv(t)
		trial := func(units, calls int) func(map[string]any) {
			return func(r map[string]any) {
				r["purpose"] = "qualification-trial"
				r["caps"] = map[string]any{"per_call_units": 1, "aggregate_units": units, "max_calls": calls}
				r["generator"].(map[string]any)["pack"] = "flux-3-1-alt"
				r["generator"].(map[string]any)["pack_sha256"] = e.alt
			}
		}
		// The alternative pack has no qualification: a trial needs none.
		e.ackOf(t, e.b.Register(e.sealed(t, e.k1, "renv-trial", trial(4, 4))), "open")
		e.refusedUnchanged(t, rbrecord.TrialCap, func() Answer {
			return e.b.Register(e.sealed(t, e.k1, "renv-trial-b", trial(5, 4)))
		})
		e.refusedUnchanged(t, rbrecord.TrialCap, func() Answer {
			return e.b.Register(e.sealed(t, e.k1, "renv-trial-c", trial(4, 5)))
		})
		// An ordinary envelope of that pack is not qualified.
		e.refusedUnchanged(t, rbrecord.PackNotQualified, func() Answer {
			return e.b.Register(e.sealed(t, e.k1, "renv-ord", func(r map[string]any) {
				trial(4, 4)(r)
				r["purpose"] = "ordinary"
			}))
		})
	})

	t.Run("refusal order", func(t *testing.T) {
		// Each step breaks one check of a new envelope. Applied together
		// with any later step of another group, the earlier one decides.
		type step struct {
			name, group string
			code        rbrecord.Code
			env         func(*testing.T, *registerEnv)
			edit        func(*registerEnv, map[string]any)
			signer      func(*registerEnv) owner
		}
		set := func(path ...string) func(v any) func(*registerEnv, map[string]any) {
			return func(v any) func(*registerEnv, map[string]any) {
				return func(_ *registerEnv, r map[string]any) {
					o := r
					for _, k := range path[:len(path)-1] {
						o = o[k].(map[string]any)
					}
					o[path[len(path)-1]] = v
				}
			}
		}
		steps := []step{
			{name: "policy disagrees", group: "policy", code: rbrecord.StoreStale, env: func(t *testing.T, e *registerEnv) {
				e.change(t, func(s *StoreDoc, _ *WitnessDoc) { s.Config.Version = "restored-older" })
			}},
			{name: "owner key", group: "owner", code: rbrecord.OwnerKey, signer: func(e *registerEnv) owner { return e.k2 }},
			{name: "clock", group: "clock", code: rbrecord.ClockRollback, env: func(t *testing.T, e *registerEnv) {
				e.change(t, func(_ *StoreDoc, w *WitnessDoc) { w.LastTime = ptr("2026-12-09T11:00:00Z") })
			}},
			{name: "broker", group: "broker", code: rbrecord.BrokerMismatch, edit: set("broker_key_id")(newEdSigner(7).KeyID())},
			{name: "gate key", group: "gate", code: rbrecord.GateKeyMismatch, edit: set("gate_key", "key_id")(newEdSigner(7).KeyID())},
			{name: "prepaid", group: "prepaid", code: rbrecord.PrepaidPolicy, edit: set("credential", "prepaid", "declared")(false)},
			{name: "label", group: "label", code: rbrecord.CredentialLabelUnknown, edit: set("credential", "label")("flux-unknown")},
			{name: "kind", group: "label", code: rbrecord.CredentialKind, edit: set("credential", "label")("flux-subscription-test")},
			{name: "key policy", group: "label", code: rbrecord.CredentialPolicy, edit: set("credential", "label")("flux-autotopup-test")},
			{name: "pack digest", group: "pack", code: rbrecord.PackNotInstalled, edit: set("generator", "pack_sha256")(e0digest)},
			{name: "pack support", group: "pack", code: rbrecord.PackUnsupported, edit: func(e *registerEnv, r map[string]any) {
				r["generator"].(map[string]any)["pack"] = "flux-3-1-next"
				r["generator"].(map[string]any)["pack_sha256"] = e.next
			}},
			{name: "within pack", group: "bounds", code: rbrecord.EnvelopeExceedsPack, edit: set("bounds", "max_mp_tier")(5)},
			{name: "not qualified", group: "purpose", code: rbrecord.PackNotQualified, env: func(t *testing.T, e *registerEnv) {
				e.change(t, func(s *StoreDoc, w *WitnessDoc) {
					s.Qualifications = map[string]json.RawMessage{}
					w.Policy.Qualifications = map[string]json.RawMessage{}
				})
			}},
			{name: "trial cap", group: "purpose", code: rbrecord.TrialCap, edit: func(_ *registerEnv, r map[string]any) {
				r["purpose"] = "qualification-trial"
			}},
			{name: "lifetime", group: "lifetime", code: rbrecord.EnvelopeLifetime, edit: set("expires_at")("2026-12-15T00:00:01Z")},
			{name: "successor", group: "successor", code: rbrecord.SuccessorUnverifiable, edit: set("predecessor")(map[string]any{
				"id": "renv-old", "sha256": e0digest, "spent": map[string]any{"calls": 0, "reserved_open": 0, "settled": 0}})},
		}
		run := func(t *testing.T, applied ...step) Answer {
			t.Helper()
			e := newRegisterEnv(t)
			o := e.k1
			for _, s := range applied {
				if s.env != nil {
					s.env(t, e)
				}
				if s.signer != nil {
					o = s.signer(e)
				}
			}
			wire := e.sealed(t, o, "renv-a", func(r map[string]any) {
				for _, s := range applied {
					if s.edit != nil {
						s.edit(e, r)
					}
				}
			})
			before := e.domains()
			a := e.b.Register(wire)
			if a.Kind != "error" || len(a.Receipts)+len(a.Returned) > 0 || !bytes.Equal(before, e.domains()) {
				t.Fatalf("answer %s %q wrote or carries receipts", a.Kind, code(a))
			}
			if code(a) == NotImplemented && !errors.Is(a.Err, ErrNotImplemented) {
				t.Fatalf("NOT_IMPLEMENTED without its error: %v", a.Err)
			}
			return a
		}
		for i, first := range steps {
			if got := code(run(t, first)); got != first.code {
				t.Errorf("%s alone: %q, want %q", first.name, got, first.code)
			}
			for _, later := range steps[i+1:] {
				if later.group == first.group {
					continue
				}
				if got := code(run(t, first, later)); got != first.code {
					t.Errorf("%s with %s: %q, want %q", first.name, later.name, got, first.code)
				}
			}
		}
	})

	t.Run("within the pack", func(t *testing.T) {
		e := newRegisterEnv(t)
		for name, edit := range map[string]func(map[string]any){
			"model":       func(r map[string]any) { r["generator"].(map[string]any)["model"] = "flux-other" },
			"unit":        func(r map[string]any) { r["unit"] = "video" },
			"images":      func(r map[string]any) { r["bounds"].(map[string]any)["max_images_per_call"] = 5 },
			"tier":        func(r map[string]any) { r["bounds"].(map[string]any)["max_mp_tier"] = 5 },
			"references":  func(r map[string]any) { r["bounds"].(map[string]any)["max_reference_images"] = 11 },
			"submit host": func(r map[string]any) { r["hosts"].(map[string]any)["submit"] = []any{"api.other.invalid"} },
			"poll host":   func(r map[string]any) { r["hosts"].(map[string]any)["poll"] = []any{"download-1.test.invalid"} },
			"download":    func(r map[string]any) { r["hosts"].(map[string]any)["download"] = []any{"api.bfl.ai"} },
		} {
			t.Run(name, func(t *testing.T) {
				e.refusedUnchanged(t, rbrecord.EnvelopeExceedsPack, func() Answer {
					return e.b.Register(e.sealed(t, e.k1, "renv-a", edit))
				})
			})
		}
	})

	t.Run("qualification", func(t *testing.T) {
		e := newRegisterEnv(t)
		// Within the pack, outside the qualified origins.
		for _, edit := range []func(map[string]any){
			func(r map[string]any) { r["hosts"].(map[string]any)["submit"] = []any{"api-eu.test.invalid"} },
			func(r map[string]any) { r["hosts"].(map[string]any)["download"] = []any{"download-1.test.invalid"} },
		} {
			e.refusedUnchanged(t, rbrecord.PackNotQualified, func() Answer {
				return e.b.Register(e.sealed(t, e.k1, "renv-a", edit))
			})
		}
		// The key on file under other terms: the qualification's terms no
		// longer match it.
		entries := maps.Clone(e.config.KeyEntries)
		entry := entries["flux-prepaid-test"]
		entry.Terms.PlanTier = "other-plan"
		entries["flux-prepaid-test"] = entry
		e.tick("2026-12-09T10:01:00Z")
		want(t, e.b.Operator(keyEntriesChange(t, entries)), "ok", "")
		e.refusedUnchanged(t, rbrecord.PackNotQualified, func() Answer { return e.b.Register(e.sealed(t, e.k1, "renv-a", nil)) })

		// A qualification missing a fact qualifies nothing.
		f := newRegisterEnv(t)
		f.change(t, func(s *StoreDoc, w *WitnessDoc) {
			s.Qualifications = map[string]json.RawMessage{}
			w.Policy, _ = PolicyOf(s)
		})
		want(t, f.b.Qualify(f.record(t, f.k1, func(r map[string]any) { r["facts"] = []any{"model-id", "origins"} })), "qualified", "")
		f.refusedUnchanged(t, rbrecord.PackNotQualified, func() Answer { return f.b.Register(f.sealed(t, f.k1, "renv-a", nil)) })
	})

	t.Run("lifetime", func(t *testing.T) {
		e := newRegisterEnv(t)
		for name, edit := range map[string]func(map[string]any){
			"empty":    func(r map[string]any) { r["expires_at"] = r["not_before"] },
			"reversed": func(r map[string]any) { r["not_before"] = "2026-12-16T00:00:00Z" },
			"too long": func(r map[string]any) { r["expires_at"] = "2026-12-15T00:00:01Z" },
			"expired": func(r map[string]any) {
				r["not_before"], r["expires_at"] = "2026-12-03T00:00:00Z", "2026-12-09T10:00:00Z"
			},
			"malformed": func(r map[string]any) { r["expires_at"] = "2026-12-15" },
		} {
			c := rbrecord.EnvelopeLifetime
			if name == "malformed" {
				c = rbrecord.Malformed
			}
			e.refusedUnchanged(t, c, func() Answer { return e.b.Register(e.sealed(t, e.k1, "renv-a", edit)) })
		}
	})

	t.Run("not an envelope", func(t *testing.T) {
		e := newRegisterEnv(t)
		e.refusedUnchanged(t, rbrecord.Malformed, func() Answer { return e.b.Register(nil) })
		e.refusedUnchanged(t, rbrecord.Malformed, func() Answer { return e.b.Register([]byte(`{"id":"renv-a"}`)) })
		e.refusedUnchanged(t, rbrecord.Malformed, func() Answer { return e.b.Register(e.record(t, e.k1, nil)) })
		e.refusedUnchanged(t, rbrecord.Malformed, func() Answer {
			return e.b.Register(e.sealed(t, e.k1, "renv-a", func(r map[string]any) { r["extra"] = true }))
		})
		e.refusedUnchanged(t, rbrecord.OwnerNamespace, func() Answer {
			return e.b.Register(e.k1.sign(t, e.envelope("renv-a"), "render-qualify", "sha512"))
		})
		e.b.Crash()
		e.refusedUnchanged(t, rbrecord.BrokerDown, func() Answer { return e.b.Register(e.sealed(t, e.k1, "renv-a", nil)) })
	})

	t.Run("the witness first", func(t *testing.T) {
		e := newRegisterEnv(t)
		wire := e.sealed(t, e.k1, "renv-a", nil)
		e.ackOf(t, e.b.Register(wire), "open")
		// A quarantined id answers QUARANTINED after its signature and
		// the clock.
		e.change(t, func(s *StoreDoc, w *WitnessDoc) {
			w.Envelopes["renv-a"].Quarantine = ptr("STORE_STALE")
			s.Envelopes["renv-a"].Quarantined = ptr("STORE_STALE")
		})
		e.refusedUnchanged(t, rbrecord.OwnerKey, func() Answer { return e.b.Register(e.sealed(t, e.k2, "renv-a", nil)) })
		e.refusedUnchanged(t, rbrecord.Quarantined, func() Answer { return e.b.Register(wire) })
		e.change(t, func(_ *StoreDoc, w *WitnessDoc) { w.LastTime = ptr("2026-12-09T11:00:00Z") })
		e.refusedUnchanged(t, rbrecord.ClockRollback, func() Answer { return e.b.Register(wire) })
		e.change(t, func(_ *StoreDoc, w *WitnessDoc) { w.LastTime = ptr("2026-12-09T10:00:00Z") })
		// A pending release keeps the quarantine in force.
		e.change(t, func(s *StoreDoc, w *WitnessDoc) {
			w.Envelopes["renv-a"].Quarantine, s.Envelopes["renv-a"].Quarantined = nil, nil
			w.Envelopes["renv-a"].PendingRelease = &PendingRelease{OwnerRecord: "sha256:rec", PlanDigest: "sha256:plan",
				Final: json.RawMessage(`{}`), Frozen: json.RawMessage(`{}`)}
		})
		e.refusedUnchanged(t, rbrecord.Quarantined, func() Answer { return e.b.Register(wire) })
		// A retired id answers RETIRED before anything else, its store
		// entry lost or not, whoever signed.
		e.change(t, func(s *StoreDoc, w *WitnessDoc) {
			w.Envelopes["renv-a"].PendingRelease = nil
			w.Envelopes["renv-a"].Retired = ptr("renv-b")
			s.Envelopes["renv-a"].Retired = &RetiredCopy{By: "renv-b"}
		})
		e.refusedUnchanged(t, rbrecord.Retired, func() Answer { return e.b.Register(e.sealed(t, e.k2, "renv-a", nil)) })
		e.change(t, func(s *StoreDoc, _ *WitnessDoc) { delete(s.Envelopes, "renv-a") })
		e.refusedUnchanged(t, rbrecord.Retired, func() Answer { return e.b.Register(wire) })
		// A fenced id answers QUARANTINED before any signature or policy
		// check, and its witness entry is never overwritten.
		e.change(t, func(_ *StoreDoc, w *WitnessDoc) { w.Envelopes["renv-a"].Retired = nil })
		e.refusedUnchanged(t, rbrecord.Quarantined, func() Answer { return e.b.Register(e.sealed(t, e.k2, "renv-a", nil)) })
		e.change(t, func(s *StoreDoc, _ *WitnessDoc) { s.Config.Version = "restored-older" })
		e.refusedUnchanged(t, rbrecord.Quarantined, func() Answer { return e.b.Register(wire) })
	})

	t.Run("a misfiled slot", func(t *testing.T) {
		e := newRegisterEnv(t)
		e.ackOf(t, e.b.Register(e.sealed(t, e.k1, "renv-b", nil)), "open")
		e.change(t, func(s *StoreDoc, _ *WitnessDoc) {
			c := *s.Envelopes["renv-b"]
			s.Envelopes["renv-a"] = &c
		})
		e.refusedUnchanged(t, rbrecord.StoreStale, func() Answer { return e.b.Register(e.sealed(t, e.k1, "renv-a", nil)) })
	})

	t.Run("a store that disagrees", func(t *testing.T) {
		e := newRegisterEnv(t)
		wire := e.sealed(t, e.k1, "renv-a", nil)
		e.ackOf(t, e.b.Register(wire), "open")
		// The policy disagrees: an existing id is still judged under its
		// pin first, then refused.
		e.change(t, func(s *StoreDoc, _ *WitnessDoc) { s.Config.Version = "restored-older" })
		e.refusedUnchanged(t, rbrecord.OwnerKey, func() Answer { return e.b.Register(e.sealed(t, e.k2, "renv-a", nil)) })
		e.refusedUnchanged(t, rbrecord.StoreStale, func() Answer { return e.b.Register(wire) })
		e.change(t, func(s *StoreDoc, _ *WitnessDoc) { s.Config.Version = e.config.Version })
		e.ackOf(t, e.b.Register(wire), "open")
		// The entry disagrees: neither an acknowledgement nor a conflict.
		e.change(t, func(s *StoreDoc, _ *WitnessDoc) { s.Envelopes["renv-a"].RegisteredAt = "2026-12-09T09:59:00Z" })
		e.refusedUnchanged(t, rbrecord.StoreStale, func() Answer { return e.b.Register(wire) })
		e.refusedUnchanged(t, rbrecord.StoreStale, func() Answer {
			return e.b.Register(e.sealed(t, e.k1, "renv-a", func(r map[string]any) { r["work_item"] = "work-item-2" }))
		})
	})

	t.Run("the accepting pin and conflicts", func(t *testing.T) {
		e := newRegisterEnv(t)
		original := e.sealed(t, e.k1, "renv-a", nil)
		e.ackOf(t, e.b.Register(original), "open")
		digest := recordDigest(t, original)
		// The pin rotates to K2.
		next := cloneConfig(e.storeConfig(t))
		next.OwnerPin = e.k2.pin
		e.tick("2026-12-09T10:01:00Z")
		want(t, e.b.Operator(configChange(t, next)), "ok", "")
		e.tick("2026-12-09T10:02:00Z")
		want(t, e.b.Qualify(e.record(t, e.k2, nil)), "qualified", "")

		// The existing id stays under K1: re-sending it is acknowledged
		// with K1 as its owner; the same content signed under K2, the
		// current pin, is OWNER_KEY.
		e.tick("2026-12-09T10:03:00Z")
		reg := e.ackOf(t, e.b.Register(original), "open")
		if reg.Owner != e.k1.pin {
			t.Fatalf("owner %+v, want the accepting pin", reg.Owner)
		}
		e.refusedUnchanged(t, rbrecord.OwnerKey, func() Answer { return e.b.Register(e.sealed(t, e.k2, "renv-a", nil)) })
		// A new id is judged under the current pin.
		e.refusedUnchanged(t, rbrecord.OwnerKey, func() Answer { return e.b.Register(e.sealed(t, e.k1, "renv-b", nil)) })
		e.ackOf(t, e.b.Register(e.sealed(t, e.k2, "renv-b", nil)), "open")

		// A conflicting record under K1 stops the existing ledger.
		conflicting := e.sealed(t, e.k1, "renv-a", func(r map[string]any) { r["work_item"] = "work-item-2" })
		e.tick("2026-12-09T10:04:00Z")
		a := e.b.Register(conflicting)
		r := e.conflict(t, a, 1)
		if r.PreviousSHA256 != nil || string(r.Envelope.SHA256) != digest || string(*r.StopDetail.EvidenceSHA256) != recordDigest(t, conflicting) ||
			r.Cumulative != (rbrecord.Counters{}) || r.Time != "2026-12-09T10:04:00Z" || r.BrokerVersion != next.Version {
			t.Fatalf("conflict receipt %+v", r)
		}
		s, w := e.m.docs(t)
		if entry := s.Envelopes["renv-a"]; len(entry.Receipts) != 1 || !bytes.Equal(entry.Receipts[0], a.Receipts[0]) ||
			len(entry.Stopped) != 1 || entry.Stopped[0] != (Stop{Code: "REGISTRATION_CONFLICT", Sequence: 1, By: "broker"}) ||
			*entry.Digest != digest || EnvelopeAgrees(s, w, "renv-a") != nil {
			t.Fatalf("store entry after the conflict: %+v", entry)
		}

		// An exact retransmission returns the stop and appends nothing.
		e.tick("2026-12-09T10:05:00Z")
		before := e.domains()
		a = e.b.Register(conflicting)
		if a.Kind != "stored" || a.Code != nil || *a.EnvelopeState != "stopped" || len(a.Receipts) != 0 ||
			len(a.Returned) != 1 || a.Returned[0] != 1 || !bytes.Equal(before, e.domains()) {
			t.Fatalf("retransmission: %+v", a)
		}
		// Another conflicting record appends another stop.
		e.conflict(t, e.b.Register(e.sealed(t, e.k1, "renv-a", func(r map[string]any) { r["work_item"] = "work-item-3" })), 2)
		// The original is acknowledged, stopped, at the new head.
		reg = e.ackOf(t, e.b.Register(original), "stopped")
		if reg.Head == nil || reg.Head.Sequence != 2 {
			t.Fatalf("head %+v", reg.Head)
		}
	})

	t.Run("a full ledger", func(t *testing.T) {
		e := newRegisterEnv(t)
		e.ackOf(t, e.b.Register(e.sealed(t, e.k1, "renv-a", nil)), "open")
		conflicting := e.sealed(t, e.k1, "renv-a", func(r map[string]any) { r["work_item"] = "work-item-2" })
		e.commit(t, "renv-a", func(entry *Entry) { entry.Terminal = true })
		e.refusedUnchanged(t, rbrecord.ReceiptLimit, func() Answer { return e.b.Register(conflicting) })
		// Without a general slot the conflict appends the terminal stop
		// instead, as every stop does, and after it RECEIPT_LIMIT.
		e.commit(t, "renv-a", func(entry *Entry) {
			entry.Terminal = false
			a := testAttempt("att-1", 1)
			a.SlotsLeft = e.config.Limits.MaxReceiptsPerEnvelope - 2
			entry.Attempts = map[string]Checked[Attempt]{"att-1": Valid(a)}
		})
		e.tick("2026-12-09T10:04:00Z")
		a := e.b.Register(conflicting)
		if a.Kind != "receipt" || code(a) != rbrecord.ReceiptCapReached || a.EnvelopeState == nil ||
			*a.EnvelopeState != "stopped" || len(a.Receipts) != 1 || len(a.Returned) != 0 {
			t.Fatalf("a conflict at a full ledger: %+v (%v)", a, a.Err)
		}
		r := verifiedBy[*rbrecord.Receipt](t, e.signer, a.Receipts[0])
		if r.Kind != "stop" || r.Sequence != 1 || r.Code == nil || *r.Code != rbrecord.ReceiptCapReached ||
			r.StopDetail == nil || r.StopDetail.By != "broker" || r.StopDetail.EvidenceSHA256 != nil ||
			r.Time != "2026-12-09T10:04:00Z" {
			t.Fatalf("terminal stop %+v", r)
		}
		s, w := e.m.docs(t)
		entry := s.Envelopes["renv-a"]
		if !entry.Terminal || len(entry.Receipts) != 1 || !bytes.Equal(entry.Receipts[0], a.Receipts[0]) ||
			len(entry.Stopped) != 1 || entry.Stopped[0] != (Stop{Code: "RECEIPT_CAP_REACHED", Sequence: 1, By: "broker"}) ||
			EnvelopeAgrees(s, w, "renv-a") != nil {
			t.Fatalf("store entry after the terminal stop: %+v", entry)
		}
		// The conflict itself never appended: after the terminal stop it
		// answers RECEIPT_LIMIT and changes nothing.
		e.refusedUnchanged(t, rbrecord.ReceiptLimit, func() Answer { return e.b.Register(conflicting) })
	})
}

// conflict checks a REGISTRATION_CONFLICT answer at sequence and returns
// its receipt.
func (e *registerEnv) conflict(t *testing.T, a Answer, sequence int64) *rbrecord.Receipt {
	t.Helper()
	if a.Kind != "receipt" || code(a) != rbrecord.RegistrationConflict || a.EnvelopeState == nil ||
		*a.EnvelopeState != "stopped" || len(a.Receipts) != 1 || len(a.Returned) != 0 {
		t.Fatalf("answer %+v (%v), want a REGISTRATION_CONFLICT receipt", a, a.Err)
	}
	r := verifiedBy[*rbrecord.Receipt](t, e.signer, a.Receipts[0])
	if r.Kind != "stop" || int64(r.Sequence) != sequence || r.Code == nil || *r.Code != rbrecord.RegistrationConflict ||
		r.StopDetail == nil || r.StopDetail.By != "broker" || r.StopDetail.Code != rbrecord.RegistrationConflict ||
		r.EnvelopeState != "stopped" {
		t.Fatalf("receipt %+v", r)
	}
	return r
}

// e0digest is a digest no pack has.
const e0digest = "sha256:0000000000000000000000000000000000000000000000000000000000000000"

// endsWith tells whether log ends with want.
func endsWith(log []string, want ...string) bool {
	if len(log) < len(want) {
		return false
	}
	tail := log[len(log)-len(want):]
	for i := range want {
		if tail[i] != want[i] {
			return false
		}
	}
	return true
}

func TestRegisterVerifiesOwnerBeforeEnvelopeLocks(t *testing.T) {
	e := newRegisterEnv(t)
	const id, predecessor = "renv-a", "renv-z"
	wire := e.sealed(t, e.k2, id, func(r map[string]any) {
		r["predecessor"] = map[string]any{"id": predecessor, "sha256": e.fixture, "spent": counters(rbrecord.Counters{})}
	})
	unlock := e.b.Serialize(predecessor)
	done := make(chan Answer, 1)
	go func() { done <- e.b.Register(wire) }()
	select {
	case a := <-done:
		unlock()
		want(t, a, "error", rbrecord.OwnerKey)
	case <-time.After(2 * time.Second):
		unlock()
		<-done
		t.Fatal("registration with the wrong owner key waited for the predecessor")
	}
	e.b.envelopes.mu.Lock()
	defer e.b.envelopes.mu.Unlock()
	if e.b.envelopes.locks[id] != nil {
		t.Fatal("registration with the wrong owner key took the new envelope lock")
	}
}
