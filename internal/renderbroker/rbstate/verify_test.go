package rbstate

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"

	"ataniq/internal/renderbroker/rbjson"
	"ataniq/internal/renderbroker/rbrecord"
)

// The full verification tests build renv-a (admit_test.go) through real
// operations into a state that holds an attempt under every row of the
// legal-phase table, then damage its serialized form one way at a time.
//
//	1-2   att-1 accepted, its wall clock spent; a deferred poll completes it,
//	      settled with its output published (row settled)
//	3     att-2 refused by the provider after the call (row refused)
//	4-5   att-3 uncertain, then reconciled by the owner (row a reconciliation)
//	6     att-4 admitted deferred, executed and left uncertain (row any other
//	      uncertain receipt)
//	-     att-5 admitted deferred and never executed (row none)
//	7     att-6 refused before admission, STALE_REQUEST (row refused, no call)
//	8-9   a qargi stop, reopened by the owner
//	10-11 att-7 accepted; a deferred poll finds its usage unreadable, which
//	      stops the envelope (row uncertain with USAGE_UNREADABLE)
//	12    a release, filed as release (A14b) will file it: the owner record,
//	      its index, the release receipt and the plan

const verifiedID = "renv-a"

// operated runs the operations of the table above, all but the release.
func operated(t *testing.T) *admitEnv {
	t.Helper()
	e := newAdmitEnv(t, nil)
	n := e.m.transport
	timedOut(t, e, "job-1")
	e.tick("2026-12-09T10:01:00Z")
	n.script(ready("job-1", resultURL), fetched("image/png", outputPNG))
	e.provided(t, e.b.Complete(e.pollHandle(t)), 2, "", "settled", "open")

	e.tick("2026-12-09T10:02:00Z")
	n.script(answered(402, `{"detail": "Insufficient credits"}`))
	e.provided(t, e.send(t, "att-2", "intent-2", nil, false), 3, rbrecord.ProviderNoCredit, "refused", "open")
	e.uncertainAttempt(t, "att-3", "intent-3", 4)
	e.tick("2026-12-09T10:03:00Z")
	e.ownerReceipts(t, e.reconcile(t, e.k1, e.settleRecord(t, "att-3", 1, false)), rbrecord.OwnerReconciled, "open", 1)

	e.tick("2026-12-09T10:04:00Z")
	e.admitted(t, e.send(t, "att-4", "intent-4", nil, true))
	e.reachesSend(t, "att-4", 6)
	e.admitted(t, e.send(t, "att-5", "intent-5", nil, true))
	e.refusal(t, e.send(t, "att-6", "intent-6", func(r map[string]any) { r["issued_at"] = "2026-12-09T09:00:00Z" }, false),
		7, rbrecord.StaleRequest, "refused", 1, "open")

	e.tick("2026-12-09T10:05:00Z")
	notice := e.notification(t, "OUTPUT_MISMATCH", nil, nil)
	e.qargiStop(t, e.b.Stop(notice), notice, 8, "OUTPUT_MISMATCH", nil)
	e.ownerReceipts(t, e.reconcile(t, e.k1, e.reopenRecord(t, rbrecord.QargiStop, 8)), rbrecord.OwnerReopened, "open", 1)

	e.tick("2026-12-09T10:06:00Z")
	n.script(submitted("job-7"), step{err: ErrWallClock})
	e.provided(t, e.send(t, "att-7", "intent-7", nil, false), 10, rbrecord.ProviderTimeout, "uncertain", "open")
	a := e.attempt(t, "att-7")
	n.script(unreadyUsage("job-7"), fetched("image/png", outputPNG))
	e.provided(t, e.b.Complete(e.b.Issue(Deferred{Envelope: verifiedID, Attempt: "att-7", Rev: a.Rev, Phase: a.Phase})),
		11, rbrecord.UsageUnreadable, "uncertain", "stopped")
	return e
}

// release files a release the way render-release/1 commits one, on the
// domains as they are: the owner's record stored and indexed, its release
// receipt appended, its plan stored, and the witness's current entry the
// summary of the result, committed.
func (e *admitEnv) release(t *testing.T) {
	t.Helper()
	s, w := e.m.docs(t)
	entry := s.Envelopes[verifiedID]
	record := map[string]any{
		"format": "render-release/1", "envelope": map[string]any{"id": verifiedID, "sha256": e.digest},
		"head": e.headOf(t),
		"counters": map[string]any{"calls": int64(entry.Counters.Calls), "reserved_open": int64(entry.Counters.ReservedOpen),
			"settled": int64(entry.Counters.Settled)},
		"evidence": map[string]any{"kind": "owner-review", "reference": "review 1",
			"sha256": rbjson.ByteDigest([]byte("review"))},
		"issued_at": e.m.now,
	}
	wire := canonicalWire(t, e.k1.sign(t, record, releaseNamespace, "sha512"))
	digest := recordDigest(t, wire)
	entry.OwnerRecords[digest] = wire
	released := rbrecord.OwnerReleased
	receipt, err := e.b.appendReceipt(s.Config, e.m.now, entry, rbrecord.Receipt{Kind: "release", Code: &released,
		OwnerRecordSHA256: ptr(rbrecord.Digest(digest)), Usage: rbrecord.Usage{Source: "none"}}, "")
	if err != nil {
		t.Fatal(err)
	}
	sequence := int64(len(entry.Receipts))
	entry.Reconciles[digest] = Valid(sequence)
	link := Pair{sequence, recordDigest(t, receipt)}
	plan := Plan{OwnerRecord: digest, Attempts: []json.RawMessage{}, Release: link, Receipts: []Pair{link}}
	if plan.Digest, err = PlanDigest(plan); err != nil {
		t.Fatal(err)
	}
	entry.ReleasePlans[digest] = plan
	summary := mustSummary(t, entry)
	summary.Committed = true
	we := w.Envelopes[verifiedID]
	we.Previous, we.Current = we.Current, &summary
	e.m.set(t, s, w)
}

// verifyDomains runs the full verification of renv-a on serialized domains.
func verifyDomains(t *testing.T, signer Signer, store, witness []byte) *VerifyFailure {
	t.Helper()
	s, err := ParseStore(store)
	if err != nil {
		t.Fatal(err)
	}
	w, err := ParseWitness(witness)
	if err != nil {
		t.Fatal(err)
	}
	return FullVerify(signer, verifiedID, s.Envelopes[verifiedID], w.Envelopes[verifiedID].Current)
}

// objectDigest is the record digest of a record in its object form.
func objectDigest(t *testing.T, o any) string {
	t.Helper()
	wire, err := json.Marshal(o)
	if err != nil {
		t.Fatal(err)
	}
	return recordDigest(t, wire)
}

// rehash gives a plan in its object form its own digest again.
func rehash(t *testing.T, plan map[string]any) {
	t.Helper()
	wire, err := json.Marshal(plan)
	if err != nil {
		t.Fatal(err)
	}
	var p Plan
	if err := json.Unmarshal(wire, &p); err != nil {
		t.Fatal(err)
	}
	if plan["digest"], err = PlanDigest(p); err != nil {
		t.Fatal(err)
	}
}

func TestFullVerify(t *testing.T) {
	e := operated(t)
	signer := e.signer
	if f := verifyDomains(t, signer, e.m.store, e.m.witness); f != nil {
		t.Fatalf("the state real operations built: %v", f)
	}
	e.release(t)
	store, witness := e.m.store, e.m.witness
	if f := verifyDomains(t, signer, store, witness); f != nil {
		t.Fatalf("the state with a release: %v", f)
	}

	// The passing state's parts the damage names.
	s, w := e.m.docs(t)
	entry := s.Envelopes[verifiedID]
	var reconcileRecord, releaseRecord string
	for digest, raw := range entry.OwnerRecords {
		if strings.Contains(string(raw), `"render-release/1"`) {
			releaseRecord = digest
		} else if r, _ := rbjson.Parse(raw); r["decision"].(map[string]any)["reopen_stop"] == nil {
			reconcileRecord = digest
		}
	}
	if reconcileRecord == "" || releaseRecord == "" || len(entry.OwnerRecords) != 3 || len(entry.Receipts) != 12 ||
		len(w.Envelopes[verifiedID].Current.Stops) != 1 {
		t.Fatalf("the passing state is not the one the table describes: %d owner records, %d receipts",
			len(entry.OwnerRecords), len(entry.Receipts))
	}
	for id, want := range map[string]Phase{"att-1": PhaseSettled, "att-2": PhaseRefused, "att-3": PhaseReconciled,
		"att-4": PhaseUncertain, "att-5": PhaseAdmitted, "att-6": PhaseRefusedPre, "att-7": PhaseUnreadable} {
		if a, _, _ := entry.Attempt(id); a == nil || a.Phase != want {
			t.Fatalf("attempt %s is not %s", id, want)
		}
	}
	envelope := func(o map[string]any) map[string]any { return at(o, "envelopes", verifiedID) }
	attempt := func(o map[string]any, id string) map[string]any { return at(envelope(o), "attempts", id) }
	receipt := func(o map[string]any, sequence int) map[string]any {
		return envelope(o)["receipts"].([]any)[sequence-1].(map[string]any)
	}
	plan := func(o map[string]any) map[string]any { return at(envelope(o), "release_plans", releaseRecord) }
	current := func(o map[string]any) map[string]any { return at(o, "envelopes", verifiedID, "current") }
	stray := "sha256:" + strings.Repeat("a", 64)

	type damage struct {
		name    string
		point   VerifyPoint
		row     string
		store   func(o map[string]any)
		witness func(o map[string]any)
	}
	cases := []damage{
		// Point 1.
		{name: "the envelope record loses its signature (59r)", point: PointEnvelope,
			store: func(o map[string]any) { delete(envelope(o)["envelope"].(map[string]any), "signature") }},
		{name: "the envelope record changes under its signature", point: PointEnvelope,
			store: func(o map[string]any) { envelope(o)["envelope"].(map[string]any)["work_item"] = "work-item-2" }},
		{name: "the envelope record names another id", point: PointEnvelope,
			store: func(o map[string]any) { envelope(o)["envelope"].(map[string]any)["id"] = "renv-b" }},
		{name: "the accepting pin is another key", point: PointEnvelope,
			store: func(o map[string]any) { envelope(o)["owner_pin"].(map[string]any)["key_id"] = e.k2.pin.KeyID }},
		{name: "the bound digest is gone (59ae)", point: PointEnvelope,
			store: func(o map[string]any) { delete(envelope(o), "digest") }},
		{name: "the bound digest is another", point: PointEnvelope,
			store: func(o map[string]any) { envelope(o)["digest"] = stray }},
		{name: "the witnessed digest is another", point: PointEnvelope,
			witness: func(o map[string]any) { current(o)["digest"] = stray }},
		{name: "a stored owner record changes under its signature", point: PointEnvelope,
			store: func(o map[string]any) {
				record := at(envelope(o), "owner_records", reconcileRecord)
				record["evidence"].(map[string]any)["reference"] = "statement line 2"
			}},
		{name: "a stored owner record is filed under another digest", point: PointEnvelope,
			store: func(o map[string]any) {
				records := at(envelope(o), "owner_records")
				records[stray] = records[reconcileRecord]
			}},

		// Point 2.
		{name: "a receipt signature is damaged (59j)", point: PointChain,
			store: func(o map[string]any) {
				sig := receipt(o, 1)["signature"].(map[string]any)
				value, err := base64.StdEncoding.DecodeString(sig["value"].(string))
				if err != nil {
					t.Fatal(err)
				}
				value[0] ^= 1
				sig["value"] = base64.StdEncoding.EncodeToString(value)
			}},
		{name: "receipt 1 is a copy of receipt 2 (59w)", point: PointChain,
			store: func(o map[string]any) { envelope(o)["receipts"].([]any)[0] = receipt(o, 2) }},
		{name: "a receipt member changes", point: PointChain,
			store: func(o map[string]any) { receipt(o, 3)["time"] = "2026-12-09T10:59:00Z" }},

		// Point 3.
		{name: "a reconciliation's owner record is gone (59q)", point: PointOwnerRecords,
			store: func(o map[string]any) { delete(at(envelope(o), "owner_records"), reconcileRecord) }},
		{name: "the index points a release at its recovery receipt (59v)", point: PointOwnerRecords,
			store: func(o map[string]any) { at(envelope(o), "reconciles")[releaseRecord] = int64(11) }},
		{name: "the index of a named record holds true (59aa)", point: PointOwnerRecords,
			store: func(o map[string]any) { at(envelope(o), "reconciles")[releaseRecord] = true }},
		{name: "the index points a record no receipt names at a receipt", point: PointOwnerRecords,
			store: func(o map[string]any) { at(envelope(o), "reconciles")[stray] = int64(1) }},
		{name: "the index points a record past the chain", point: PointOwnerRecords,
			store: func(o map[string]any) { at(envelope(o), "reconciles")[stray] = int64(13) }},

		// Point 4.
		{name: "a plan keeps only its first link, its digest unchanged (59x)", point: PointPlans,
			store: func(o map[string]any) { plan(o)["receipts"] = []any{} }},
		{name: "a release has no stored plan", point: PointPlans,
			store: func(o map[string]any) { delete(at(envelope(o), "release_plans"), releaseRecord) }},
		{name: "a plan names another receipt as its release", point: PointPlans,
			store: func(o map[string]any) {
				plan(o)["release"] = []any{int64(1), objectDigest(t, receipt(o, 1))}
				rehash(t, plan(o))
			}},
		{name: "a plan links a sequence to another digest", point: PointPlans,
			store: func(o map[string]any) {
				plan(o)["receipts"] = []any{[]any{int64(12), objectDigest(t, receipt(o, 11))}}
				rehash(t, plan(o))
			}},
		{name: "a plan is filed under another owner record", point: PointPlans,
			store: func(o map[string]any) {
				plan(o)["owner_record"] = reconcileRecord
				rehash(t, plan(o))
			}},

		// Point 5.
		{name: "an attempt is reset under its signed receipts (59y)", point: PointAttempts,
			store: func(o map[string]any) {
				attempt(o, "att-1")["phase"], attempt(o, "att-1")["receipts"] = "admitted", []any{}
			}},
		{name: "a receipt names an attempt the store lacks", point: PointAttempts,
			store: func(o map[string]any) { delete(at(envelope(o), "attempts"), "att-2") }},
		{name: "an attempt does not read", point: PointAttempts,
			store: func(o map[string]any) { at(envelope(o), "attempts")["att-5"] = "admitted" }},
		{name: "an attempt is filed under another id", point: PointAttempts,
			store: func(o map[string]any) { attempt(o, "att-5")["attempt_id"] = "att-9" }},
		{name: "settled: reset to ready (59u)", point: PointAttempts, row: RowSettled,
			store: func(o map[string]any) { attempt(o, "att-1")["phase"] = "ready" }},
		{name: "settled: reservations exchanged (59p)", point: PointAttempts, row: RowSettled,
			store: func(o map[string]any) {
				attempt(o, "att-1")["reserved"], attempt(o, "att-4")["reserved"] = int64(1), int64(0)
			}},
		{name: "a reconciliation: reopened as uncertain", point: PointAttempts, row: RowReconciled,
			store: func(o map[string]any) { attempt(o, "att-3")["phase"] = "uncertain" }},
		{name: "refused after a call: refused-pre", point: PointAttempts, row: RowRefused,
			store: func(o map[string]any) { attempt(o, "att-2")["phase"] = "refused-pre" }},
		{name: "refused before admission: refused", point: PointAttempts, row: RowRefused,
			store: func(o map[string]any) { attempt(o, "att-6")["phase"] = "refused" }},
		{name: "uncertain with USAGE_UNREADABLE: uncertain", point: PointAttempts, row: RowUnreadable,
			store: func(o map[string]any) { attempt(o, "att-7")["phase"] = "uncertain" }},
		{name: "any other uncertain receipt: settled", point: PointAttempts, row: RowUncertain,
			store: func(o map[string]any) { attempt(o, "att-4")["phase"] = "settled" }},
		{name: "any other uncertain receipt: its reservation released", point: PointAttempts, row: RowUncertain,
			store: func(o map[string]any) { attempt(o, "att-4")["reserved"] = int64(0) }},
		{name: "none: uncertain", point: PointAttempts, row: RowNone,
			store: func(o map[string]any) { attempt(o, "att-5")["phase"] = "uncertain" }},
		{name: "none: less than the full derived reservation", point: PointAttempts, row: RowNone,
			store: func(o map[string]any) { attempt(o, "att-5")["reserved"] = int64(0) }},

		// Point 6.
		{name: "a published output's bytes change (37g)", point: PointOutputs,
			store: func(o map[string]any) {
				at(attempt(o, "att-1"), "outputs", "intent-1-image-1")["body_b64"] = "WA=="
			}},
		{name: "a published output is not stored", point: PointOutputs,
			store: func(o map[string]any) { delete(at(attempt(o, "att-1"), "outputs"), "intent-1-image-1") }},
		{name: "an unpublished stored output's bytes do not hash to its fetch (37n)", point: PointOutputs,
			store: func(o map[string]any) {
				at(attempt(o, "att-4"), "outputs")["intent-4-image-1"] = map[string]any{"sha256": rbjson.ByteDigest([]byte("Y")),
					"media_type": "image/png", "size": int64(1), "body_b64": "dGFtcGVyZWQ="}
			}},

		// Point 7.
		{name: "the witness lacks a stop the records hold", point: PointStops,
			witness: func(o map[string]any) { current(o)["stops"] = []any{} }},
		{name: "the witness holds a stop the records lifted", point: PointStops,
			witness: func(o map[string]any) {
				current(o)["stops"] = append(current(o)["stops"].([]any), []any{int64(8), "QARGI_STOP"})
			}},

		// Point 8.
		{name: "admitted set to ready without evidence (59ac)", point: PointEvidence,
			store: func(o map[string]any) { attempt(o, "att-5")["phase"] = "ready" }},
		{name: "admitted set to accepted without evidence (59ac)", point: PointEvidence,
			store: func(o map[string]any) { attempt(o, "att-5")["phase"] = "accepted" }},
		{name: "admitted with a job id", point: PointEvidence,
			store: func(o map[string]any) { attempt(o, "att-5")["job_id"] = "job-5" }},
		{name: "ready while a poll settles, without a job id", point: PointEvidence,
			store: func(o map[string]any) { attempt(o, "att-4")["phase"] = "ready" }},
		{name: "accepted with an empty job id", point: PointEvidence,
			store: func(o map[string]any) {
				attempt(o, "att-5")["phase"], attempt(o, "att-5")["job_id"], attempt(o, "att-5")["rev"] = "accepted", "", int64(1)
			}},

		// Point 9.
		{name: "an open intent's entry is gone (07b)", point: PointIndexes,
			store: func(o map[string]any) { delete(at(envelope(o), "intents"), "intent-5") }},
		{name: "an attempt refused before admission joins its intent", point: PointIndexes,
			store: func(o map[string]any) { at(envelope(o), "intents")["intent-6"] = []any{"att-6"} }},
		{name: "an intent lists another intent's attempt", point: PointIndexes,
			store: func(o map[string]any) { at(envelope(o), "intents")["intent-4"] = []any{"att-4", "att-5"} }},
		{name: "an owner-record index value is true (59aa)", point: PointIndexes,
			store: func(o map[string]any) { at(envelope(o), "reconciles")[stray] = true }},

		// Point 10.
		{name: "a consistent forged ready attempt (59af)", point: PointWitnessed,
			store: func(o map[string]any) {
				a := attempt(o, "att-5")
				a["job_id"], a["phase"], a["ready_at"], a["rev"] = "job-forged", "ready", "2026-12-09T10:04:00Z", int64(2)
				a["result_urls"] = []any{"https://download-2.test.invalid/out/forged"}
			}},
		{name: "a plan emptied with its digest recomputed (59ab)", point: PointWitnessed,
			store: func(o map[string]any) {
				plan(o)["receipts"], plan(o)["attempts"] = []any{}, []any{}
				rehash(t, plan(o))
			}},
		{name: "the receipts end before the witnessed head", point: PointWitnessed,
			witness: func(o map[string]any) { current(o)["head"].(map[string]any)["sequence"] = int64(13) }},
		{name: "the witnessed meter is not the recomputed one", point: PointWitnessed,
			witness: func(o map[string]any) { current(o)["counters"].(map[string]any)["settled"] = int64(1) }},
		{name: "a notification binding is gone", point: PointWitnessed,
			store: func(o map[string]any) { envelope(o)["stop_notices"] = map[string]any{} }},
		{name: "the decision bucket does not read", point: PointWitnessed,
			store: func(o map[string]any) { envelope(o)["bucket"] = true }},
		{name: "an attempt's credential label changes", point: PointWitnessed,
			store: func(o map[string]any) { at(attempt(o, "att-4"), "snapshot")["key_label"] = "flux-other-label" }},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			damagedStore, damagedWitness := store, witness
			if c.store != nil {
				damagedStore = edit(t, store, c.store)
			}
			if c.witness != nil {
				damagedWitness = edit(t, witness, c.witness)
			}
			f := verifyDomains(t, signer, damagedStore, damagedWitness)
			if f == nil || f.Point != c.point || f.Row != c.row {
				t.Fatalf("got %v, want point %d (row %q)", f, c.point, c.row)
			}
			t.Log(f)
		})
	}

	// The store's own meter and stop set are not judged: a release repairs
	// them, and the startup and release checks that need them compare them
	// with the witness themselves.
	t.Run("the stored meter and stops are repaired, not judged", func(t *testing.T) {
		damaged := edit(t, store, func(o map[string]any) {
			envelope(o)["counters"].(map[string]any)["settled"] = int64(0)
			envelope(o)["stopped"] = []any{}
		})
		if f := verifyDomains(t, signer, damaged, witness); f != nil {
			t.Fatal(f)
		}
	})

	t.Run("ready is legal while a poll settles", func(t *testing.T) {
		damaged := edit(t, store, func(o map[string]any) {
			a := attempt(o, "att-4")
			a["phase"], a["job_id"], a["ready_at"], a["rev"] = "ready", "job-4", "2026-12-09T10:04:00Z", int64(2)
		})
		// Legal under its uncertain receipt and with its evidence; only the
		// witness, which never saw it, refuses it.
		if f := verifyDomains(t, signer, damaged, witness); f == nil || f.Point != PointWitnessed {
			t.Fatalf("got %v, want point %d", f, PointWitnessed)
		}
	})

	t.Run("nothing to verify against", func(t *testing.T) {
		for _, f := range []*VerifyFailure{
			FullVerify(signer, verifiedID, nil, w.Envelopes[verifiedID].Current),
			FullVerify(signer, verifiedID, entry, nil),
		} {
			if f == nil || f.Point != PointEnvelope {
				t.Fatalf("got %v, want point %d", f, PointEnvelope)
			}
		}
		if f := FullVerify(nil, verifiedID, entry, w.Envelopes[verifiedID].Current); f == nil || f.Point != PointChain {
			t.Fatalf("without a broker key: %v", f)
		}
		if f := FullVerify(newEdSigner(9), verifiedID, entry, w.Envelopes[verifiedID].Current); f == nil ||
			f.Point != PointChain {
			t.Fatalf("under another broker key: %v", f)
		}
	})

	t.Run("it changes nothing", func(t *testing.T) {
		before, err := canonical(entry)
		if err != nil {
			t.Fatal(err)
		}
		if f := FullVerify(signer, verifiedID, entry, w.Envelopes[verifiedID].Current); f != nil {
			t.Fatal(f)
		}
		after, err := canonical(entry)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(before, after) {
			t.Fatal("the entry changed")
		}
	})
}
