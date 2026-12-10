package rbstate

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"testing"

	"ataniq/internal/renderbroker/rbjson"
	"ataniq/internal/renderbroker/rbrecord"
)

// The admission tests register renv-a, an ordinary envelope under the
// fixture pack, and send it launches signed with its gate key. Its caps
// and bounds sit inside the pack's, so each bound can be crossed alone:
// 3 units per call, 8 in all, 10 calls; 2 images per call, tier 2, one
// reference image and png only.

// admitEnv is the registration environment with renv-a registered under
// operator limits that set every admission limit.
type admitEnv struct {
	*registerEnv
	digest string // renv-a's record digest
}

func admitLimits() Limits {
	return Limits{DecisionBurst: 10, DecisionsPerMinute: 60, EvidenceBytesPerEnvelope: 1 << 20, FutureSkewSeconds: 60,
		HistoryPage: 100, LaunchFreshnessSeconds: 300, MaxEnvelopeLifetimeSeconds: 7 * 24 * 3600,
		MaxReceiptsPerEnvelope: 4096, OutputBytesPerEnvelope: 256 << 20, ReceiptReserve: 64, TrialMaxCalls: 4, TrialMaxUnits: 4}
}

// newAdmitEnv registers renv-a, changed by edit, at 10:00.
func newAdmitEnv(t *testing.T, edit func(map[string]any)) *admitEnv {
	t.Helper()
	e := &admitEnv{registerEnv: newRegisterEnv(t)}
	e.configure(t, func(c *Config) { c.Limits = admitLimits() })
	wire := e.sealed(t, e.k1, "renv-a", func(r map[string]any) {
		r["caps"] = map[string]any{"per_call_units": 3, "aggregate_units": 8, "max_calls": 10}
		r["bounds"] = map[string]any{"max_images_per_call": 2, "max_mp_tier": 2, "max_reference_images": 1,
			"output_formats": []any{"png"}}
		if edit != nil {
			edit(r)
		}
	})
	e.ackOf(t, e.b.Register(wire), "open")
	e.digest = recordDigest(t, wire)
	return e
}

// configure applies an operator change of the whole configuration.
func (e *admitEnv) configure(t *testing.T, f func(*Config)) {
	t.Helper()
	c := cloneConfig(e.storeConfig(t))
	f(&c)
	want(t, e.b.Operator(configChange(t, c)), "ok", "")
}

func (e *admitEnv) entry(t *testing.T) *Entry {
	t.Helper()
	s, _ := e.m.docs(t)
	return s.Envelopes["renv-a"]
}

func (e *admitEnv) attempt(t *testing.T, id string) *Attempt {
	t.Helper()
	a, ok, err := e.entry(t).Attempt(id)
	if !ok || err != nil {
		t.Fatalf("attempt %s: %v %v", id, ok, err)
	}
	return a
}

// launch is an unsigned conforming launch of one 1024x1024 png on renv-a
// for attempt and intent, at the current head, issued now.
func (e *admitEnv) launch(t *testing.T, attempt, intent string) map[string]any {
	t.Helper()
	head, err := ReceiptHead(e.entry(t).Receipts)
	if err != nil {
		t.Fatal(err)
	}
	var prior any
	if head != nil {
		prior = map[string]any{"sequence": head.Sequence, "sha256": head.SHA256}
	}
	return map[string]any{
		"format": "render-launch/1", "attempt_id": attempt, "intent_id": intent,
		"envelope":  map[string]any{"id": "renv-a", "sha256": e.digest},
		"generator": map[string]any{"pack": "flux-3-1", "pack_sha256": e.fixture, "model": "flux-3.1-quality"},
		"operation": map[string]any{"kind": "submit-poll-fetch/1", "wall_clock_seconds": 300},
		"endpoint":  map[string]any{"origin": "https://api.bfl.ai", "path": "/v1/flux-3.1-quality"},
		"request": map[string]any{"media_type": "application/json", "body": map[string]any{
			"prompt": "a lighthouse at dusk", "num_images": 1, "width": 1024, "height": 1024, "output_format": "png"}},
		"declared":      map[string]any{"unit": "image", "worst_case_units": 1},
		"output_slots":  []any{map[string]any{"slot": intent + "-image-1", "media_types": []any{"image/png"}}},
		"medium":        map[string]any{"name": "illustration", "sha256": "sha256:" + strings.Repeat("1", 64), "spec_sha256": "sha256:" + strings.Repeat("2", 64)},
		"prior_receipt": prior,
		"issued_at":     e.m.now,
	}
}

// sealLaunch states the body's digest unless the record states one, and
// signs the record with key.
func sealLaunch(t *testing.T, r map[string]any, key edSigner) []byte {
	t.Helper()
	if request, ok := r["request"].(map[string]any); ok {
		if _, stated := request["sha256"]; !stated {
			body, err := json.Marshal(request["body"])
			if err != nil {
				t.Fatal(err)
			}
			if request["sha256"], err = rbjson.BodyDigest(body); err != nil {
				t.Fatal(err)
			}
		}
	}
	delete(r, "signature")
	wire, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	message, err := rbjson.RecordBytes(wire)
	if err != nil {
		t.Fatal(err)
	}
	if r["signature"], err = key.Sign(message); err != nil {
		t.Fatal(err)
	}
	if wire, err = json.Marshal(r); err != nil {
		t.Fatal(err)
	}
	return wire
}

// send signs the launch for attempt and intent, changed by edit, with the
// gate key and sends it.
func (e *admitEnv) send(t *testing.T, attempt, intent string, edit func(map[string]any), deferred bool) Answer {
	t.Helper()
	return e.b.Launch(e.sealedLaunch(t, attempt, intent, edit), deferred)
}

func (e *admitEnv) sealedLaunch(t *testing.T, attempt, intent string, edit func(map[string]any)) []byte {
	t.Helper()
	r := e.launch(t, attempt, intent)
	if edit != nil {
		edit(r)
	}
	return sealLaunch(t, r, e.gate)
}

func body(r map[string]any) map[string]any {
	return r["request"].(map[string]any)["body"].(map[string]any)
}

// images asks for n images of width x height and names n slots.
func images(n, width, height int, declared int) func(map[string]any) {
	return func(r map[string]any) {
		b := body(r)
		b["num_images"], b["width"], b["height"] = n, width, height
		slots := []any{}
		for i := range n {
			slots = append(slots, map[string]any{"slot": "slot-" + string(rune('a'+i)), "media_types": []any{"image/png"}})
		}
		r["output_slots"] = slots
		r["declared"].(map[string]any)["worst_case_units"] = declared
	}
}

// reference is a typed png reference image.
func reference() map[string]any {
	data := []byte("\x89PNG\r\n\x1a\nreference")
	return map[string]any{"media_type": "image/png", "data_b64": base64.StdEncoding.EncodeToString(data),
		"sha256": rbjson.ByteDigest(data)}
}

// admitted checks a deferred admission's answer.
func (e *admitEnv) admitted(t *testing.T, a Answer) {
	t.Helper()
	want(t, a, "admitted", "")
	if a.EnvelopeState == nil || *a.EnvelopeState != "open" {
		t.Fatalf("admitted in state %v", a.EnvelopeState)
	}
}

// refusal checks a signed refusal at sequence: an attempt receipt with
// code and status, its derived units (-1 for null), and the envelope state
// after it. It returns the receipt.
func (e *admitEnv) refusal(t *testing.T, a Answer, sequence int64, c rbrecord.Code, status string, derived int64, state string) *rbrecord.Receipt {
	t.Helper()
	if a.Kind != "receipt" || code(a) != c || a.EnvelopeState == nil || *a.EnvelopeState != state ||
		len(a.Receipts) != 1 || len(a.Returned) != 0 {
		t.Fatalf("answer %s %q (%v) in %v, want a %s receipt in %s", a.Kind, code(a), a.Err, a.EnvelopeState, c, state)
	}
	r := verifiedBy[*rbrecord.Receipt](t, e.signer, a.Receipts[0])
	if r.Kind != "attempt" || int64(r.Sequence) != sequence || r.Status == nil || *r.Status != status || r.Code == nil ||
		*r.Code != c || string(r.EnvelopeState) != state || r.Provider != nil || r.Usage.Source != "none" ||
		len(r.Usage.Readings) != 0 || r.Terms != nil || r.KeyLabel != nil || r.Delivery != nil || len(r.Outputs) != 0 ||
		r.Units == nil || r.Units.Unit != "image" || r.Units.Reserved != 0 || r.Units.Settled != 0 || r.Units.Overrun != 0 {
		t.Fatalf("receipt %+v", r)
	}
	if got := r.Units.Derived; (derived < 0) != (got == nil) || (got != nil && int64(*got) != derived) {
		t.Fatalf("derived %v, want %d", got, derived)
	}
	return r
}

// refusedPre checks the stored attempt of a refusal before admission: it
// reserves nothing, holds no slot, has no generation and never joins its
// intent.
func (e *admitEnv) refusedPre(t *testing.T, id string, sequence int64) {
	t.Helper()
	entry := e.entry(t)
	a := e.attempt(t, id)
	if a.Phase != PhaseRefusedPre || a.SlotsLeft != 0 || a.Reserved != 0 || a.Called || a.Epoch != nil ||
		a.PubPending != nil || a.Rev != 1 || !slices.Equal(a.Receipts, []int64{sequence}) {
		t.Fatalf("refused attempt %+v", a)
	}
	for intent, list := range entry.Intents {
		if slices.Contains(list, id) {
			t.Fatalf("refused attempt %s joined intent %s", id, intent)
		}
	}
}

// unchanged requires an answer that leaves both domains byte-identical.
func (e *admitEnv) unchanged(t *testing.T, op func() Answer) Answer {
	t.Helper()
	before := e.domains()
	a := op()
	if !bytes.Equal(before, e.domains()) {
		t.Fatalf("answer %s %q changed the domains", a.Kind, code(a))
	}
	return a
}

func TestAdmit(t *testing.T) {
	t.Run("a deferred admission is one transaction", func(t *testing.T) {
		e := newAdmitEnv(t, nil)
		qualifications, _ := e.qualifications(t)
		if len(qualifications) != 1 {
			t.Fatalf("%d stored qualifications", len(qualifications))
		}
		covering := slices.Collect(maps.Keys(qualifications))[0]
		e.tick("2026-12-09T10:00:30Z")
		e.m.log = nil
		e.admitted(t, e.send(t, "att-1", "intent-1", nil, true))
		if !slices.Equal(e.m.log, []string{"witness", AfterPrepare, "store", AfterStore, "witness"}) {
			t.Fatalf("not the three-step write: %v", e.m.log)
		}
		entry, a := e.entry(t), e.attempt(t, "att-1")
		body, err := base64.StdEncoding.DecodeString(a.BodyB64)
		if err != nil || !bytes.Equal(body, canonicalWire(t, []byte(`{"prompt":"a lighthouse at dusk","num_images":1,"width":1024,"height":1024,"output_format":"png"}`))) {
			t.Fatalf("stored body %q", body)
		}
		if a.Phase != PhaseAdmitted || a.Rev != 0 || a.SlotsLeft != 3 || a.Derived != 1 || a.Reserved != 1 ||
			a.Declared != 1 || !a.Called || a.Epoch == nil || *a.Epoch != e.b.Generation() ||
			a.Qualification == nil || *a.Qualification != covering || a.Origin != "https://api.bfl.ai" ||
			a.Shape != (Shape{Images: 1, Width: 1024, Height: 1024, Tier: 1, Derived: 1, Format: "png"}) ||
			a.Snapshot.KeyLabel != "flux-prepaid-test" || a.Snapshot.Terms.Source != "owner-declared" ||
			a.Snapshot.Terms.URL != "https://terms.test.invalid" || len(a.Receipts) != 0 || a.JobID != nil ||
			string(a.Request.SHA256) != rbjson.ByteDigest(body) || a.Request.DeclaredSHA256 != a.Request.SHA256 ||
			string(a.Request.LaunchSHA256) != a.LaunchSHA256 || !slices.Equal(a.Slots, []string{"intent-1-image-1"}) {
			t.Fatalf("admitted attempt %+v", a)
		}
		if entry.Counters != (rbrecord.Counters{Calls: 1, ReservedOpen: 1}) || entry.OutputBytes != 20_000_000 ||
			!slices.Equal(entry.Intents["intent-1"], []string{"att-1"}) || len(entry.Receipts) != 0 ||
			entry.Bucket.Value != (Bucket{Time: "2026-12-09T10:00:30Z", Tokens: 9}) {
			t.Fatalf("entry after admission %+v", entry)
		}
		s, w := e.m.docs(t)
		if err := EnvelopeAgrees(s, w, "renv-a"); err != nil || !w.Envelopes["renv-a"].Current.Committed {
			t.Fatalf("witness: %v", err)
		}

		// The identical launch is in flight until its first receipt.
		a2 := e.unchanged(t, func() Answer { return e.b.Launch(e.sealedLaunch(t, "att-1", "intent-1", nil), true) })
		want(t, a2, "pending", rbrecord.AttemptInFlight)
		if *a2.EnvelopeState != "open" {
			t.Fatalf("pending in %s", *a2.EnvelopeState)
		}
	})

	t.Run("an immediate admission goes on into execution", func(t *testing.T) {
		e := newAdmitEnv(t, nil)
		e.m.transport.script(step{err: ErrConnectionLost})
		e.m.log = nil
		e.provided(t, e.send(t, "att-1", "intent-1", nil, false), 1, rbrecord.ProviderNoAnswer, "uncertain", "open")
		// The admission commits before anything is sent, and the outcome
		// after it.
		write := []string{"witness", AfterPrepare, "store", AfterStore, "witness"}
		if !slices.Equal(e.m.log, append(slices.Clone(write), write...)) {
			t.Fatalf("writes %v", e.m.log)
		}
		sends(t, e.m.transport, "submit")
		if e.attempt(t, "att-1").Phase != PhaseUncertain || e.entry(t).Counters.Calls != 1 {
			t.Fatal("the admission was not sent")
		}
	})

	t.Run("an immediate admission is rechecked at send", func(t *testing.T) {
		e := newAdmitEnv(t, nil)
		e.m.transport.script()
		// The envelope expires between the admission's store commit and
		// the send: the recheck reads the clock again and refuses.
		e.m.onCheckpoint = func(point string) {
			if point == AfterStore {
				e.m.now, e.m.onCheckpoint = "2026-12-15T00:00:01Z", nil
			}
		}
		e.refusedAtSendAnswer(t, e.send(t, "att-1", "intent-1", nil, false), "att-1", 1, rbrecord.EnvelopeExpired)
		sends(t, e.m.transport)
	})

	t.Run("before authentication", func(t *testing.T) {
		e := newAdmitEnv(t, nil)
		rogue := newEdSigner(9)
		for name, tc := range map[string]struct {
			wire func() []byte
			code rbrecord.Code
		}{
			"missing member": {func() []byte {
				return sealLaunch(t, deleted(e.launch(t, "att-1", "intent-1"), "declared"), e.gate)
			}, rbrecord.Malformed},
			"duplicate slots, rogue key": {func() []byte {
				r := e.launch(t, "att-1", "intent-1")
				slot := map[string]any{"slot": "dup", "media_types": []any{"image/png"}}
				r["output_slots"] = []any{slot, slot}
				return sealLaunch(t, r, rogue)
			}, rbrecord.Malformed},
			"not a launch": {func() []byte { return e.sealed(t, e.k1, "renv-a", nil) }, rbrecord.Malformed},
			"unknown envelope": {func() []byte {
				return e.sealedLaunch(t, "att-1", "intent-1", func(r map[string]any) { r["envelope"].(map[string]any)["id"] = "renv-z" })
			}, rbrecord.EnvelopeUnknown},
			"another key": {func() []byte { return sealLaunch(t, e.launch(t, "att-1", "intent-1"), rogue) }, rbrecord.BadSignature},
		} {
			t.Run(name, func(t *testing.T) {
				want(t, e.unchanged(t, func() Answer { return e.b.Launch(tc.wire(), false) }), "error", tc.code)
			})
		}
	})

	t.Run("the witness gate", func(t *testing.T) {
		for name, tc := range map[string]struct {
			setup func(e *admitEnv)
			id    string
			code  rbrecord.Code
		}{
			"misfiled slot": {func(e *admitEnv) {
				e.change(t, func(s *StoreDoc, _ *WitnessDoc) { s.Envelopes["renv-b"] = s.Envelopes["renv-a"] })
			}, "renv-b", rbrecord.StoreStale},
			"fenced": {func(e *admitEnv) {
				e.change(t, func(s *StoreDoc, _ *WitnessDoc) { delete(s.Envelopes, "renv-a") })
			}, "renv-a", rbrecord.EnvelopeUnknown},
			"retired before quarantined": {func(e *admitEnv) {
				e.change(t, func(_ *StoreDoc, w *WitnessDoc) {
					w.Envelopes["renv-a"].Retired, w.Envelopes["renv-a"].Quarantine = ptr("renv-z"), ptr("STORE_STALE")
				})
			}, "renv-a", rbrecord.Retired},
			"clock behind the floor": {func(e *admitEnv) { e.tick("2026-12-09T09:59:59Z") }, "renv-a", rbrecord.ClockRollback},
			"quarantined": {func(e *admitEnv) {
				e.change(t, func(_ *StoreDoc, w *WitnessDoc) { w.Envelopes["renv-a"].Quarantine = ptr("STORE_STALE") })
			}, "renv-a", rbrecord.Quarantined},
			"store disagrees": {func(e *admitEnv) {
				e.change(t, func(s *StoreDoc, _ *WitnessDoc) { s.Envelopes["renv-a"].Counters.Calls = 7 })
			}, "renv-a", rbrecord.StoreStale},
		} {
			t.Run(name, func(t *testing.T) {
				e := newAdmitEnv(t, nil)
				r := e.launch(t, "att-1", "intent-1")
				tc.setup(e)
				r["envelope"].(map[string]any)["id"] = tc.id
				r["issued_at"] = e.m.now
				wire := sealLaunch(t, r, e.gate)
				want(t, e.unchanged(t, func() Answer { return e.b.Launch(wire, false) }), "error", tc.code)
			})
		}
	})

	t.Run("A1 before the attempt lookup", func(t *testing.T) {
		e := newAdmitEnv(t, nil)
		e.admitted(t, e.send(t, "att-1", "intent-1", nil, true))
		r := e.launch(t, "att-1", "intent-1")
		r["envelope"].(map[string]any)["sha256"] = e0digest
		body(r)["prompt"] = ""
		wire := sealLaunch(t, r, e.gate)
		a := e.b.Launch(wire, false)
		if a.Kind != "receipt" || code(a) != rbrecord.EnvelopeDigestMismatch || *a.EnvelopeState != "stopped" {
			t.Fatalf("answer %+v (%v)", a, a.Err)
		}
		rec := verifiedBy[*rbrecord.Receipt](t, e.signer, a.Receipts[0])
		if rec.Kind != "stop" || rec.StopDetail == nil || rec.StopDetail.EvidenceSHA256 == nil ||
			string(*rec.StopDetail.EvidenceSHA256) != recordDigest(t, wire) || rec.Cumulative.Calls != 1 {
			t.Fatalf("receipt %+v", rec)
		}
		if a := e.attempt(t, "att-1"); a.Phase != PhaseAdmitted || len(a.Receipts) != 0 {
			t.Fatalf("the admitted attempt changed: %+v", a)
		}
	})

	t.Run("A2 replay and conflict", func(t *testing.T) {
		e := newAdmitEnv(t, nil)
		stale := func(r map[string]any) { r["issued_at"] = "2026-12-09T09:50:00Z" }
		e.refusal(t, e.send(t, "att-1", "intent-1", stale, false), 1, rbrecord.StaleRequest, "refused", 1, "open")
		e.refusedPre(t, "att-1", 1)
		replay := e.unchanged(t, func() Answer {
			return e.b.Launch(e.sealedLaunch(t, "att-1", "intent-1", func(r map[string]any) { stale(r); r["prior_receipt"] = nil }), false)
		})
		if replay.Kind != "stored" || code(replay) != rbrecord.AttemptReplay || !slices.Equal(replay.Returned, []int64{1}) ||
			len(replay.Receipts) != 0 || *replay.EnvelopeState != "open" {
			t.Fatalf("replay %+v", replay)
		}

		// The same id with other content: a stop binding both digests.
		original := e.attempt(t, "att-1").LaunchSHA256
		wire := e.sealedLaunch(t, "att-1", "intent-1", func(r map[string]any) { body(r)["prompt"] = "another" })
		a := e.b.Launch(wire, false)
		if a.Kind != "receipt" || code(a) != rbrecord.AttemptConflict || *a.EnvelopeState != "stopped" {
			t.Fatalf("answer %+v (%v)", a, a.Err)
		}
		rec := verifiedBy[*rbrecord.Receipt](t, e.signer, a.Receipts[0])
		c := rec.StopDetail.Conflict
		if rec.Kind != "stop" || rec.Sequence != 2 || c == nil || c.AttemptID != "att-1" ||
			string(c.OriginalLaunchSHA256) != original || string(c.ConflictingLaunchSHA256) != recordDigest(t, wire) {
			t.Fatalf("conflict receipt %+v", rec)
		}
		if entry := e.entry(t); entry.Conflicts["att-1 "+recordDigest(t, wire)] != 2 || e.attempt(t, "att-1").LaunchSHA256 != original {
			t.Fatalf("conflict index %v", entry.Conflicts)
		}
		again := e.unchanged(t, func() Answer { return e.b.Launch(wire, false) })
		if again.Kind != "stored" || code(again) != rbrecord.AttemptConflict || !slices.Equal(again.Returned, []int64{2}) {
			t.Fatalf("retransmitted conflict %+v", again)
		}
	})

	// Each row adds faults to one launch; the first in order decides.
	type row struct {
		name     string
		envelope func(map[string]any)
		setup    func(t *testing.T, e *admitEnv)
		edit     func(map[string]any)
		code     rbrecord.Code
		status   string
		derived  int64 // -1 for null
		stops    bool
	}
	expired := func(t *testing.T, e *admitEnv) { e.tick("2026-12-15T00:00:00Z") }
	admitOne := func(t *testing.T, e *admitEnv) { e.admitted(t, e.send(t, "att-0", "intent-1", nil, true)) }
	rows := []row{
		{name: "gap before everything after it", edit: func(r map[string]any) {
			r["prior_receipt"] = map[string]any{"sequence": 1, "sha256": e0digest}
			r["generator"].(map[string]any)["model"] = "other"
		}, code: rbrecord.ReceiptSequenceGap, derived: -1, stops: true},
		{name: "pack before model", edit: func(r map[string]any) {
			r["generator"].(map[string]any)["pack_sha256"] = e0digest
			r["generator"].(map[string]any)["model"] = "other"
		}, code: rbrecord.PackMismatch, derived: -1, stops: true},
		{name: "model", edit: func(r map[string]any) { r["generator"].(map[string]any)["model"] = "other" },
			code: rbrecord.ModelNotAllowed, derived: -1, stops: true},
		{name: "operation", edit: func(r map[string]any) { r["operation"].(map[string]any)["kind"] = "sync/1" },
			code: rbrecord.OperationMismatch, derived: -1, stops: true},
		{name: "request digest before the host", edit: func(r map[string]any) {
			r["request"].(map[string]any)["sha256"] = e0digest
			r["endpoint"].(map[string]any)["origin"] = "https://api-eu.test.invalid"
		}, code: rbrecord.RequestDigestMismatch, derived: -1, stops: true},
		{name: "host outside the envelope", edit: func(r map[string]any) {
			r["endpoint"].(map[string]any)["origin"] = "https://api-eu.test.invalid"
		}, code: rbrecord.HostNotAllowed, derived: -1, stops: true},
		{name: "host only for polling", envelope: func(r map[string]any) {
			r["hosts"].(map[string]any)["poll"] = []any{"api.bfl.ai", "api-eu.test.invalid"}
		}, edit: func(r map[string]any) { r["endpoint"].(map[string]any)["origin"] = "https://api-eu.test.invalid" },
			code: rbrecord.HostNotAllowed, derived: -1, stops: true},
		{name: "path", edit: func(r map[string]any) { r["endpoint"].(map[string]any)["path"] = "/v1/other" },
			code: rbrecord.HostNotAllowed, derived: -1, stops: true},
		{name: "unknown body field", edit: func(r map[string]any) { body(r)["sync"] = true },
			code: rbrecord.BodyFieldNotAllowed, derived: -1, stops: true},
		{name: "invalid body", edit: func(r map[string]any) { body(r)["prompt"] = "" },
			code: rbrecord.BodyInvalid, derived: -1, stops: true},
		{name: "nested reference", edit: func(r map[string]any) {
			ref := reference()
			ref["media_type"] = map[string]any{"type": "image/png"}
			body(r)["reference_images"] = []any{ref}
		}, code: rbrecord.BodyInvalid, derived: -1, stops: true},
		{name: "images before size", edit: images(3, 2048, 2048, 12), code: rbrecord.BoundImages, derived: -1, stops: true},
		{name: "size", edit: images(1, 2048, 2048, 4), code: rbrecord.BoundSize, derived: -1, stops: true},
		{name: "references", edit: func(r map[string]any) { body(r)["reference_images"] = []any{reference(), reference()} },
			code: rbrecord.BoundReferences, derived: -1, stops: true},
		{name: "format", edit: func(r map[string]any) { body(r)["output_format"] = "jpeg" },
			code: rbrecord.BoundFormat, derived: -1, stops: true},
		{name: "slot count", edit: func(r map[string]any) {
			r["output_slots"] = append(r["output_slots"].([]any), map[string]any{"slot": "extra", "media_types": []any{"image/png"}})
		}, code: rbrecord.OutputSlotsMismatch, derived: 1, stops: true},
		{name: "slot media type", edit: func(r map[string]any) {
			r["output_slots"] = []any{map[string]any{"slot": "only", "media_types": []any{"image/png", "image/jpeg"}}}
		}, code: rbrecord.OutputSlotsMismatch, derived: 1, stops: true},
		{name: "unit before the per-call cap", edit: func(r map[string]any) {
			images(2, 1440, 1440, 4)(r)
			r["declared"].(map[string]any)["unit"] = "megapixel"
		}, code: rbrecord.UnitMismatch, derived: 4, stops: true},
		{name: "per-call cap before declared", edit: images(2, 1440, 1440, 1), code: rbrecord.CapPerCall, derived: 4, stops: true},
		{name: "declared below derived", edit: images(2, 1024, 1024, 1), code: rbrecord.DeclaredBelowDerived, derived: 2, stops: true},
		{name: "a contradiction before expiry", setup: expired, edit: func(r map[string]any) { body(r)["output_format"] = "jpeg" },
			code: rbrecord.BoundFormat, derived: -1, stops: true},
		{name: "a contradiction before an open intent", setup: admitOne,
			edit: func(r map[string]any) { r["endpoint"].(map[string]any)["path"] = "/v1/other" },
			code: rbrecord.HostNotAllowed, derived: -1, stops: true},
		{name: "stale before expired", setup: expired, edit: func(r map[string]any) { r["issued_at"] = "2026-12-14T23:54:59Z" },
			code: rbrecord.StaleRequest, derived: 1},
		{name: "issued too far ahead", edit: func(r map[string]any) { r["issued_at"] = "2026-12-09T10:01:01Z" },
			code: rbrecord.StaleRequest, derived: 1},
		{name: "expired", setup: expired, code: rbrecord.EnvelopeExpired, derived: 1},
		{name: "not yet valid", envelope: func(r map[string]any) {
			r["not_before"], r["expires_at"] = "2026-12-09T12:00:00Z", "2026-12-10T00:00:00Z"
		}, code: rbrecord.EnvelopeExpired, derived: 1},
		{name: "expired before the key", setup: func(t *testing.T, e *admitEnv) {
			e.configure(t, func(c *Config) { c.KeyEntries["flux-prepaid-test"] = KeyEntry{Kind: "subscription", Prepaid: true} })
			expired(t, e)
		}, code: rbrecord.EnvelopeExpired, derived: 1},
		{name: "key before the pack", setup: func(t *testing.T, e *admitEnv) {
			e.configure(t, func(c *Config) {
				k := c.KeyEntries["flux-prepaid-test"]
				k.AutoTopUp = true
				c.KeyEntries["flux-prepaid-test"] = k
				delete(c.InstalledPacks, "flux-3-1")
			})
		}, code: rbrecord.CredentialPolicy, status: "unsupported", derived: 1},
		{name: "pack uninstalled", setup: func(t *testing.T, e *admitEnv) {
			e.configure(t, func(c *Config) { delete(c.InstalledPacks, "flux-3-1") })
		}, code: rbrecord.PackNotInstalled, status: "unsupported", derived: 1},
		{name: "no key held under the label, before the pack", setup: func(t *testing.T, e *admitEnv) {
			e.m.transport.missing = map[string]bool{"flux-prepaid-test": true}
			e.configure(t, func(c *Config) { delete(c.InstalledPacks, "flux-3-1") })
		}, code: rbrecord.CredentialPolicy, status: "unsupported", derived: 1},
		{name: "terms rotated", setup: func(t *testing.T, e *admitEnv) {
			e.configure(t, func(c *Config) {
				k := c.KeyEntries["flux-prepaid-test"]
				k.Terms.PlanTier = "another-tier"
				c.KeyEntries["flux-prepaid-test"] = k
			})
		}, code: rbrecord.QualificationMissing, status: "unsupported", derived: 1},
		{name: "intent open before the caps", envelope: func(r map[string]any) {
			r["caps"].(map[string]any)["max_calls"] = 1
		}, setup: admitOne, code: rbrecord.IntentOpen, derived: 1},
		{name: "intent closed", setup: func(t *testing.T, e *admitEnv) {
			admitOne(t, e)
			e.commit(t, "renv-a", func(entry *Entry) {
				a := entry.Attempts["att-0"].Value
				a.Phase, a.SlotsLeft = PhaseReconciled, 0
				entry.Attempts["att-0"] = Valid(a)
			})
		}, code: rbrecord.IntentClosed, derived: 1},
		{name: "calls", envelope: func(r map[string]any) { r["caps"].(map[string]any)["max_calls"] = 1 },
			setup: func(t *testing.T, e *admitEnv) { e.admitted(t, e.send(t, "att-0", "intent-0", nil, true)) },
			code:  rbrecord.CapCalls, derived: 1},
		{name: "aggregate", envelope: func(r map[string]any) { r["caps"].(map[string]any)["aggregate_units"] = 3 },
			setup: func(t *testing.T, e *admitEnv) {
				e.admitted(t, e.send(t, "att-0", "intent-0", images(2, 1024, 1024, 2), true))
			}, edit: images(2, 1024, 1024, 2), code: rbrecord.CapAggregate, derived: 2},
		{name: "output budget", setup: func(t *testing.T, e *admitEnv) {
			e.configure(t, func(c *Config) { c.Limits.OutputBytesPerEnvelope = 30_000_000 })
			e.admitted(t, e.send(t, "att-0", "intent-0", nil, true))
		}, code: rbrecord.OutputBudget, derived: 1},
		{name: "trial caps", envelope: func(r map[string]any) {
			r["purpose"] = "qualification-trial"
			r["caps"] = map[string]any{"per_call_units": 2, "aggregate_units": 4, "max_calls": 4}
		}, setup: func(t *testing.T, e *admitEnv) {
			e.admitted(t, e.send(t, "att-0", "intent-0", nil, true))
			if e.attempt(t, "att-0").Qualification != nil {
				t.Fatal("a trial admission records a qualification")
			}
			e.configure(t, func(c *Config) { c.Limits.TrialMaxCalls = 1 })
		}, code: rbrecord.CapCalls, derived: 1},
	}
	for _, tc := range rows {
		t.Run(tc.name, func(t *testing.T) {
			e := newAdmitEnv(t, tc.envelope)
			if tc.setup != nil {
				tc.setup(t, e)
			}
			before := e.entry(t)
			edit := func(r map[string]any) {
				r["issued_at"] = e.m.now
				if tc.edit != nil {
					tc.edit(r)
				}
			}
			status := tc.status
			if status == "" {
				status = "refused"
			}
			state := "open"
			if tc.stops {
				state = "stopped"
			}
			sequence := int64(len(before.Receipts)) + 1
			rec := e.refusal(t, e.send(t, "att-1", "intent-1", edit, true), sequence, tc.code, status, tc.derived, state)
			if rec.Cumulative != before.Counters {
				t.Fatalf("cumulative %+v, want %+v", rec.Cumulative, before.Counters)
			}
			e.refusedPre(t, "att-1", sequence)
			after := e.entry(t)
			wantStops := len(before.Stopped)
			if tc.stops {
				wantStops++
			}
			if after.Counters != before.Counters || after.OutputBytes != before.OutputBytes || len(after.Stopped) != wantStops {
				t.Fatalf("entry after the refusal %+v", after)
			}
			if tc.stops && after.Stopped[len(after.Stopped)-1] != (Stop{Code: string(tc.code), Sequence: sequence, By: "broker"}) {
				t.Fatalf("stop %+v", after.Stopped)
			}
		})
	}

	t.Run("an attempt refused before admission holds no intent", func(t *testing.T) {
		e := newAdmitEnv(t, nil)
		e.refusal(t, e.send(t, "att-1", "intent-1", func(r map[string]any) { r["issued_at"] = "2026-12-09T09:00:00Z" }, true),
			1, rbrecord.StaleRequest, "refused", 1, "open")
		e.admitted(t, e.send(t, "att-2", "intent-1", nil, true))
	})

	t.Run("a reconciliation with repeat_intent reopens the intent", func(t *testing.T) {
		e := newAdmitEnv(t, nil)
		e.admitted(t, e.send(t, "att-0", "intent-1", nil, true))
		e.commit(t, "renv-a", func(entry *Entry) {
			a := entry.Attempts["att-0"].Value
			a.Phase, a.SlotsLeft, a.RepeatIntent = PhaseReconciled, 0, true
			entry.Attempts["att-0"] = Valid(a)
		})
		e.admitted(t, e.send(t, "att-1", "intent-1", nil, true))
		if got := e.entry(t).Intents["intent-1"]; !slices.Equal(got, []string{"att-0", "att-1"}) {
			t.Fatalf("intent index %v", got)
		}
	})

	t.Run("A4 on a stopped envelope", func(t *testing.T) {
		e := newAdmitEnv(t, nil)
		e.refusal(t, e.send(t, "att-1", "intent-1", func(r map[string]any) { body(r)["output_format"] = "jpeg" }, false),
			1, rbrecord.BoundFormat, "refused", -1, "stopped")
		e.refusal(t, e.send(t, "att-2", "intent-2", images(2, 1440, 1440, 1), false),
			2, rbrecord.EnvelopeStopped, "refused", -1, "stopped")
		if stops := e.entry(t).Stopped; len(stops) != 1 {
			t.Fatalf("stops %+v", stops)
		}
	})
}

func deleted(r map[string]any, member string) map[string]any {
	delete(r, member)
	return r
}
