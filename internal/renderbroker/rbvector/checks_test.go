package rbvector

import (
	"encoding/json"
	"errors"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"ataniq/internal/renderbroker/rbjson"
)

const afterNow = "2026-12-09T10:00:00Z"

func encodeDomains(t *testing.T, store, witness Object) Domains {
	t.Helper()
	s, err := EncodeStore(store)
	if err != nil {
		t.Fatal(err)
	}
	w, err := EncodeWitness(witness)
	if err != nil {
		t.Fatal(err)
	}
	return Domains{s, w}
}

// summaryByHand spells the witnessed summary of section 1 out from its text,
// independently of the table-driven checker: digest, receipt head (sequence
// and record digest of the last receipt), counters, unresolved stops as
// (sequence, code), notification bindings, plan digests, and entry, the
// sha256 of the canonical store entry without quarantined, retired, counters
// and stopped, with its slot key added as key.
func summaryByHand(t *testing.T, key string, e Object) Object {
	t.Helper()
	var head any
	if receipts := e["receipts"].([]any); len(receipts) > 0 {
		last := receipts[len(receipts)-1].(Object)
		wire, err := canonicalObject(last)
		if err != nil {
			t.Fatal(err)
		}
		digest, err := rbjson.RecordDigest(wire)
		if err != nil {
			t.Fatal(err)
		}
		head = Object{"sequence": last["sequence"], "sha256": digest}
	}
	stops := []any{}
	for _, s := range e["stopped"].([]any) {
		stops = append(stops, []any{s.(Object)["sequence"], s.(Object)["code"]})
	}
	plans := Object{}
	for k, p := range e["release_plans"].(Object) {
		plans[k] = p.(Object)["digest"]
	}
	entry := maps.Clone(e)
	for _, k := range []string{"quarantined", "retired", "counters", "stopped"} {
		delete(entry, k)
	}
	entry["key"] = key
	wire, err := canonicalObject(entry)
	if err != nil {
		t.Fatal(err)
	}
	return Object{"digest": e["digest"], "head": head, "counters": e["counters"], "stops": stops,
		"notices": e["stop_notices"], "plans": plans, "entry": rbjson.ByteDigest(wire), "committed": true}
}

// rewitness returns d with every store envelope's witnessed summary
// recomputed by hand, and a fresh witness entry for an unwitnessed one.
func rewitness(t *testing.T, d Domains) Domains {
	t.Helper()
	store, witness := d.Store.Object(), d.Witness.Object()
	entries := witness["envelopes"].(Object)
	for id, e := range store["envelopes"].(Object) {
		we, ok := entries[id].(Object)
		if !ok {
			we = Object{"owner_pin": e.(Object)["owner_pin"], "previous": nil, "quarantine": nil, "retired": nil, "pending_release": nil}
			entries[id] = we
		}
		we["current"] = summaryByHand(t, id, e.(Object))
	}
	return encodeDomains(t, store, witness)
}

// edited returns d with the changes applied (paths as in TestDomains).
func edited(t *testing.T, d Domains, changes ...change) Domains {
	t.Helper()
	root := Object{"store": d.Store.Object(), "witness": d.Witness.Object()}
	for _, c := range changes {
		applyChange(t, root, c)
	}
	return encodeDomains(t, root["store"].(Object), root["witness"].(Object))
}

// checkedSample is the sample of TestDomains made to satisfy every after-event
// check: its receipts carry their kinds (the second is qargi's stop), and the
// witness holds the store's summaries, policy and copies.
func checkedSample(t *testing.T) Domains {
	t.Helper()
	store := sampleDomains(t).Store.Object()
	for _, e := range store["envelopes"].(Object) {
		r := e.(Object)["receipts"].([]any)
		r[0].(Object)["kind"], r[2].(Object)["kind"] = "attempt", "attempt"
		r[1].(Object)["kind"] = "stop"
		r[1].(Object)["stop_detail"] = Object{"by": "qargi", "code": "STOP_B"}
	}
	config, err := canonicalObject(store["config"].(Object))
	if err != nil {
		t.Fatal(err)
	}
	witness := Object{"version": int64(2), "generation": int64(3), "last_time": afterNow, "audit": int64(0), "envelopes": Object{},
		"policy": Object{"config": rbjson.ByteDigest(config), "qualifications": Object{}}}
	return rewitness(t, encodeDomains(t, store, witness))
}

func answered(answer, code string, receipts int) Reply {
	r := emptyReply(answer)
	if code != "" {
		r.Code = &code
	}
	for range receipts {
		r.Receipts = append(r.Receipts, Object{"format": "render-receipt/1"})
	}
	return r
}

func runCheck(t *testing.T, name string, tr Transition) error {
	t.Helper()
	x, err := decodeTransition(tr)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range afterChecks {
		if c.name == name {
			return c.check(x)
		}
	}
	t.Fatalf("no check %s", name)
	return nil
}

type afterCase struct {
	name   string
	t      Transition
	reject bool
}

const (
	envE  = "store/envelopes/renv-e/"
	wEnvE = "witness/envelopes/renv-e/"
)

func afterCases(t *testing.T, valid Domains) map[string][]afterCase {
	at := func(kind, params string, r Reply, before, after Domains) Transition {
		return Transition{Event: Event{Kind: kind, Now: afterNow, Params: mustParse(t, params)},
			Answer: r, Before: before, After: after, WasUp: true}
	}
	when := func(now string, tr Transition) Transition {
		tr.Event.Now = now
		return tr
	}
	with := func(cs ...change) Domains { return edited(t, valid, cs...) }
	wit := func(cs ...change) Domains { return rewitness(t, edited(t, valid, cs...)) }
	later := "2026-12-09T10:00:01Z"
	const (
		read    = `{"record": {"envelope": {"id": "renv-e"}, "from_sequence": 1}}`
		status  = `{"record": {"envelope": {"id": "renv-e"}, "attempt_id": "a"}}`
		release = `{"record": {"envelope": {"id": "renv-e"}}}`
		op      = `{"key_entries": {}}`
	)
	history, ok, polling := answered("history", "", 0), answered("ok", "", 0), answered("polling", "", 0)
	recovered, rollback := answered("recovered", "", 0), answered("error", "CLOCK_ROLLBACK", 0)
	e, _ := valid.Store.Envelope("renv-e")
	registerSame, _ := json.Marshal(Object{"record": e["envelope"]})
	auditEntry := Object{"time": afterNow, "attempt_id": "a"}
	pendingA := wit(change{attA + "pub_pending", true}, change{attA + "slots_left", int64(1)})
	qual := mustParse(t, `{"format": "render-qualify/1", "model": "flux"}`)
	stale := with(change{"store/qualifications/sha256:q", qual})
	frozenE := with(change{wEnvE + "quarantine", "STORE_STALE"}, change{envE + "quarantined", "STORE_STALE"})
	frozenEdit := func(cs ...change) Domains {
		return edited(t, frozenE, cs...)
	}
	bucket := func(time string, tokens int64) change {
		return change{envE + "bucket", Object{"time": time, "tokens": tokens}}
	}
	missingF := with(change{"store/envelopes/renv-f", remove{}})
	// For the backlog R13 rules: a receipt appended at a given time, a
	// clock behind the floor, and a qualification that verifies under the
	// sample's configuration, stored and witnessed.
	earlier := "2026-12-09T09:59:00Z"
	receipts := e["receipts"].([]any)
	timed := func(at string) Object {
		return Object{"sequence": int64(len(receipts) + 1), "time": at, "kind": "attempt",
			"signature": Object{"alg": "ed25519", "value": "RA=="}}
	}
	newReceipt := timed(afterNow)
	qualRecord := loadCase(t, "01-valid-request", filepath.Join(vectors, "flux-3-1/01-valid-request.json")).Events[0].Params["record"].(Object)
	qualWire, err := canonicalObject(qualRecord)
	if err != nil {
		t.Fatal(err)
	}
	qualDigest, err := rbjson.RecordDigest(qualWire)
	if err != nil {
		t.Fatal(err)
	}
	qualified := with(change{"store/qualifications/" + qualDigest, qualRecord}, change{"witness/policy/qualifications/" + qualDigest, qualRecord})

	return map[string][]afterCase{
		"unchanged": {
			{"a read writes the store", at("receipts", read, history, valid, with(change{"store/last_time", later})), true},
			{"an unsigned error writes the witness", at("status", status, answered("error", "STORE_STALE", 0), valid, with(change{"witness/last_time", later})), true},
			{"a stored replay writes an attempt", at("launch", status, answered("stored", "ATTEMPT_REPLAY", 0), valid, wit(change{attA + "rev", int64(3)})), true},
			{"ok raises the clock floor", at("operator", op, ok, valid, with(change{"store/last_time", later}, change{"witness/last_time", later})), false},
			{"ok writes the audit log", at("operator", op, ok, valid, with(change{"store/audit", []any{auditEntry}})), true},
			{"a lookup appends one audit entry", at("lookup", status, answered("lookup", "", 0), valid,
				with(change{"store/audit", []any{auditEntry}}, change{"witness/audit", int64(1)})), false},
			{"a lookup appends two audit entries", at("lookup", status, answered("lookup", "", 0), valid,
				with(change{"store/audit", []any{auditEntry, auditEntry}}, change{"witness/audit", int64(2)})), true},
			{"a lookup leaves the audit head", at("lookup", status, answered("lookup", "", 0), valid,
				with(change{"store/audit", []any{auditEntry}})), true},
			{"a stored stop indexes a new binding", at("stop", release, answered("stored", "", 0), valid,
				wit(change{envE + "stop_notices/sha256:new", int64(2)}, change{"witness/last_time", later})), false},
			{"a stored stop changes a binding", at("stop", release, answered("stored", "", 0), valid,
				wit(change{envE + "stop_notices/sha256:notice", int64(3)})), true},
			{"a stored stop writes beyond a binding", at("stop", release, answered("stored", "", 0), valid,
				wit(change{envE + "stop_notices/sha256:new", int64(2)}, change{envE + "terminal", true})), true},
			{"RESULT_EXPIRED releases a pending reservation", at("status", status, answered("stored", "RESULT_EXPIRED", 0), pendingA, valid), false},
			{"RESULT_EXPIRED without a pending reservation", at("status", status, answered("stored", "RESULT_EXPIRED", 0), valid,
				wit(change{attA + "pub_pending", true})), true},
			{"RESULT_EXPIRED writes beyond the reservation", at("status", status, answered("stored", "RESULT_EXPIRED", 0), pendingA,
				wit(change{attA + "rev", int64(3)})), true},
			{"an identical re-registration writes", at("register", string(registerSame), answered("ack", "", 0), valid,
				with(change{"store/last_time", later})), true},
			{"a new registration writes", at("register", `{"record": {"id": "renv-new"}}`, answered("ack", "", 0), valid,
				with(change{"store/last_time", later})), false},
			{"an answer with a receipt writes", at("launch", status, answered("receipt", "", 1), valid, wit(change{attA + "rev", int64(3)})), false},
		},
		"refused-startup": {
			{"only the generation changes", at("restart", `{}`, rollback, valid, with(change{"witness/generation", int64(4)})), false},
			{"the clock floor changes", at("restart", `{}`, rollback, valid,
				with(change{"witness/generation", int64(4)}, change{"witness/last_time", later})), true},
			{"the store changes", at("restart", `{}`, rollback, valid, with(change{"store/fenced/renv-x", "STORE_STALE"})), true},
			{"the generation goes back", at("restart", `{}`, rollback, valid, with(change{"witness/generation", int64(2)})), true},
			{"a rebuild changes an envelope", at("rebuild", `{}`, rollback, valid, wit(change{attA + "rev", int64(3)})), true},
		},
		"field-table": {
			{"a counter", at("operator", op, ok, valid, with(change{envE + "counters/settled", int64(2)})), true},
			{"the witnessed head", at("operator", op, ok, valid, with(change{wEnvE + "current/head/sequence", int64(2)})), true},
			{"an attempt field committed through entry", at("operator", op, ok, valid, with(change{attA + "rev", int64(3)})), true},
			{"a release plan digest", at("operator", op, ok, valid, with(change{wEnvE + "current/plans/sha256:rec", "sha256:other"})), true},
			{"a store copy", at("operator", op, ok, valid, with(change{envE + "quarantined", "STORE_STALE"})), true},
			{"a stop's attribution", at("operator", op, ok, valid, with(change{envE + "stopped/1/by", "broker"})), true},
			{"an unwitnessed store entry", at("operator", op, ok, valid, with(change{"witness/envelopes/renv-f", remove{}})), true},
			{"the policy", at("operator", op, ok, valid, with(change{"store/config/limits/history_page", int64(99)})), true},
			{"a qualification step while the policy disagrees", at("qualify", read, answered("qualified", "", 0), stale,
				with(change{"store/qualifications/sha256:q", qual}, change{"store/qualifications/sha256:r", qual})), false},
			{"a policy write on another event while it disagrees", at("register", read, answered("ack", "", 0), stale,
				with(change{"store/qualifications/sha256:q", qual}, change{"store/qualifications/sha256:r", qual})), true},
			{"an untouched policy disagreement", at("receipts", read, history, stale, stale), false},
			{"a startup fences junk", at("restart", `{}`, recovered, valid, with(change{"store/fenced/renv-x", "STORE_STALE"})), true},
			{"a startup leaves a witnessed id unfenced", at("restart", `{}`, recovered, missingF, missingF), true},
			{"a startup fences a witnessed id", at("restart", `{}`, recovered, missingF,
				with(change{"store/envelopes/renv-f", remove{}}, change{"store/fenced/renv-f", "STORE_STALE"})), false},
			{"a run-time event fences junk", at("operator", op, ok, valid, with(change{"store/fenced/renv-x", "STORE_STALE"})), true},
			{"a pending release without its quarantine", at("operator", op, ok, valid, with(change{wEnvE + "pending_release",
				Object{"owner_record": "sha256:rel", "plan_digest": "sha256:plan", "final": Object{}, "frozen": Object{}}})), true},
			{"a previous summary of another envelope", at("operator", op, ok, valid, with(change{wEnvE + "previous",
				summaryByHand(t, "renv-x", e)}, change{wEnvE + "previous/digest", "sha256:other"})), true},
			{"a frozen envelope disagrees", at("operator", op, ok, valid, edited(t, frozenE, change{envE + "counters/settled", int64(2)})), false},
			{"an untouched disagreement", at("operator", op, ok, with(change{envE + "counters/settled", int64(2)}),
				with(change{envE + "counters/settled", int64(2)})), false},
			{"a touched disagreement", at("operator", op, ok, with(change{envE + "counters/settled", int64(2)}),
				with(change{envE + "counters/settled", int64(2)}, change{envE + "output_bytes", int64(2)})), true},
			{"a startup keeps a damaged copy", at("restart", `{}`, recovered, with(change{envE + "quarantined", "STORE_STALE"}),
				with(change{envE + "quarantined", "STORE_STALE"})), true},
			{"a startup rewrites a damaged copy", at("restart", `{}`, recovered, with(change{envE + "quarantined", "STORE_STALE"}), valid), false},
			{"a crash is not judged", at("launch", status, answered("crash", "", 0), valid, with(change{envE + "counters/settled", int64(2)})), false},
		},
		"frozen-store": {
			{"an operator change writes a frozen store", at("operator", op, ok, frozenE, frozenEdit(change{envE + "output_bytes", int64(2)})), true},
			{"its release writes it", at("release", release, answered("receipt", "OWNER_RELEASED", 1), frozenE,
				frozenEdit(change{envE + "output_bytes", int64(2)})), false},
			{"another envelope's release writes it", at("release", `{"record": {"envelope": {"id": "renv-f"}}}`, answered("receipt", "", 1), frozenE,
				frozenEdit(change{envE + "output_bytes", int64(2)})), true},
			{"a refused release writes it", at("release", release, answered("error", "RELEASE_STALE", 0), frozenE,
				frozenEdit(change{envE + "output_bytes", int64(2)})), true},
			{"a crash writes it", at("launch", status, answered("crash", "", 0), frozenE, frozenEdit(change{attA + "phase", "uncertain"})), true},
			{"a store entry of a frozen envelope is dropped", at("operator", op, ok, frozenE, frozenEdit(change{"store/envelopes/renv-e", remove{}})), true},
			{"a startup rewrites only the copies", at("restart", `{}`, recovered, frozenEdit(change{envE + "quarantined", nil}), frozenE), false},
			{"a startup freezes and writes", at("restart", `{}`, recovered, valid, frozenEdit(change{attA + "phase", "uncertain"})), true},
			{"a startup freezes without writing", at("restart", `{}`, recovered, valid, frozenE), false},
		},
		"monotone": {
			{"output_bytes lowered", at("status", status, polling, valid, with(change{envE + "output_bytes", int64(0)})), true},
			{"evidence_bytes lowered", at("status", status, polling, valid, with(change{envE + "evidence_bytes", int64(-1)})), true},
			{"calls lowered", at("status", status, polling, valid, with(change{envE + "counters/calls", int64(1)})), true},
			{"settled lowered", at("status", status, polling, valid, with(change{envE + "counters/settled", int64(0)})), true},
			{"reserved_open lowered", at("status", status, polling, valid, with(change{envE + "counters/reserved_open", int64(2)})), true},
			{"an attempt dropped", at("status", status, polling, valid, with(change{envE + "attempts/b", remove{}})), true},
			{"an intent entry dropped", at("status", status, polling, valid, with(change{envE + "intents/intent-1", remove{}})), true},
			{"an attempt dropped from its intent", at("status", status, polling, valid, with(change{envE + "intents/intent-1", []any{"a"}})), true},
			{"a conflict key dropped", at("status", status, polling, with(change{envE + "conflicts/sha256:c", int64(1)}), valid), true},
			{"an owner-record index key dropped", at("status", status, polling, valid, with(change{envE + "reconciles/sha256:rec", remove{}})), true},
			{"repeat_intent changed", at("status", status, polling, valid, with(change{attA + "repeat_intent", true})), true},
			{"slots_left raised", at("status", status, polling, valid, with(change{attA + "slots_left", int64(1)})), true},
			{"an unresolved stop dropped", at("status", status, polling, valid, with(change{envE + "stopped", e["stopped"].([]any)[1:]})), true},
			{"terminal cleared", at("status", status, polling, with(change{envE + "terminal", true}), valid), true},
			{"owner_slot_used cleared", at("status", status, polling, with(change{envE + "owner_slot_used", true}), valid), true},
			{"an envelope dropped", at("operator", op, ok, valid, with(change{"store/envelopes/renv-f", remove{}})), true},
			{"meters raised", at("status", status, polling, valid, with(change{envE + "output_bytes", int64(2)}, change{attA + "slots_left", int64(0)})), false},
			{"an answer with a receipt lowers", at("status", status, answered("receipt", "", 1), valid, with(change{envE + "counters/reserved_open", int64(2)})), false},
			// Backlog R13-6: crashes and startups too, beside the receipt
			// chains they change.
			{"a crash lowers", at("status", status, answered("crash", "", 0), valid, with(change{envE + "counters/reserved_open", int64(2)})), true},
			{"a startup lowers", at("restart", `{}`, recovered, valid, with(change{envE + "counters/reserved_open", int64(2)})), true},
			{"a startup lowers beside its recovery receipt", at("restart", `{}`, recovered, valid,
				with(change{envE + "counters/reserved_open", int64(2)}, change{envE + "receipts", append(slices.Clone(receipts), newReceipt)})), false},
			{"a crash lowers beside a committed receipt", at("status", status, answered("crash", "", 0), valid,
				with(change{envE + "counters/reserved_open", int64(2)}, change{envE + "receipts", append(slices.Clone(receipts), newReceipt)})), false},
			{"a refused startup lowers", at("restart", `{}`, rollback, valid, with(change{envE + "counters/reserved_open", int64(2)})), false},
			{"a crash reserves a publication slot", at("status", status, answered("crash", "", 0), valid,
				with(change{attA + "slots_left", int64(1)}, change{attA + "pub_pending", true})), false},
			{"a crash raises slots_left without a reservation", at("status", status, answered("crash", "", 0), valid,
				with(change{attA + "slots_left", int64(1)})), true},
			{"a crash reserves two slots", at("status", status, answered("crash", "", 0), valid,
				with(change{attA + "slots_left", int64(2)}, change{attA + "pub_pending", true})), true},
			{"a poll reserves a publication slot", at("status", status, polling, valid,
				with(change{attA + "slots_left", int64(1)}, change{attA + "pub_pending", true})), true},
		},
		"rate-bucket": {
			{"a poll refills without elapsed time", at("status", status, polling, with(bucket(afterNow, 5)), with(bucket(afterNow, 6))), true},
			{"a poll refills one decision in a second", at("status", status, polling, with(bucket("2026-12-09T09:59:59Z", 5)), with(bucket(afterNow, 6))), false},
			{"a poll refills two decisions in a second", at("status", status, polling, with(bucket("2026-12-09T09:59:59Z", 5)), with(bucket(afterNow, 7))), true},
			{"a poll refills beyond the burst", at("status", status, polling, valid, with(bucket(afterNow, 11))), true},
			{"the bucket time goes back", at("status", status, polling, with(bucket(afterNow, 5)), with(bucket("2026-12-09T09:59:00Z", 5))), true},
			{"the bucket time passes the event", at("status", status, polling, with(bucket(afterNow, 5)), with(bucket(later, 5))), true},
			{"an admission consumes nothing", at("launch", status, answered("admitted", "", 0), with(bucket(afterNow, 5)), with(bucket(afterNow, 5))), true},
			{"an admission consumes one decision", at("launch", status, answered("admitted", "", 0), with(bucket(afterNow, 5)), with(bucket(afterNow, 4))), false},
			{"an admission at a full bucket", at("launch", status, answered("admitted", "", 0), valid, with(bucket(afterNow, 10))), true},
			{"an admission after a full refill", at("launch", status, answered("admitted", "", 0), valid, with(bucket(afterNow, 9))), false},
			{"a bucket of another shape", at("status", status, polling, valid, with(change{envE + "bucket", Object{"tokens": int64(5)}})), true},
			{"a later poll refills within the rate", when(later, at("status", status, polling, with(bucket(afterNow, 5)), with(bucket(later, 6)))), false},
			{"an answer with a receipt refills", at("status", status, answered("receipt", "", 1), with(bucket(afterNow, 5)), with(bucket(afterNow, 9))), false},
		},
		"slot-discharge": {
			{"a settled attempt keeps its slots", at("operator", op, ok, valid, with(change{attA + "phase", "settled"}, change{attA + "slots_left", int64(2)})), true},
			{"a settled attempt with a publication pending", at("operator", op, ok, valid,
				with(change{attA + "phase", "settled"}, change{attA + "slots_left", int64(1)}, change{attA + "pub_pending", true})), false},
			{"a reconciled attempt discharged", at("operator", op, ok, valid, with(change{attA + "phase", "reconciled"})), false},
			{"a refused attempt hides slots behind a publication", at("operator", op, ok, valid,
				with(change{attA + "phase", "refused"}, change{attA + "slots_left", int64(1)}, change{attA + "pub_pending", true})), true},
			{"a refused attempt with a pending publication", at("operator", op, ok, valid,
				with(change{attA + "phase", "refused"}, change{attA + "pub_pending", true})), true},
			{"an attempt refused before the call keeps a slot", at("operator", op, ok, valid,
				with(change{attA + "phase", "refused-pre"}, change{attA + "slots_left", int64(1)})), true},
			{"a startup gives slots back", at("restart", `{}`, recovered, with(change{attA + "phase", "refused"}),
				with(change{attA + "phase", "refused"}, change{attA + "slots_left", int64(3)})), true},
			{"damage the event left untouched", at("operator", op, ok, with(change{attA + "phase", "settled"}, change{attA + "slots_left", int64(2)}),
				with(change{attA + "phase", "settled"}, change{attA + "slots_left", int64(2)})), false},
			{"a crash is not judged", at("launch", status, answered("crash", "", 0), valid,
				with(change{attA + "phase", "settled"}, change{attA + "slots_left", int64(2)})), false},
		},
		"witness-freeze": {
			{"an operator change lifts a quarantine", at("operator", op, ok, frozenE, valid), true},
			{"its release lifts it", at("release", release, answered("receipt", "OWNER_RELEASED", 1), frozenE, valid), false},
			{"another envelope's release lifts it", at("release", `{"record": {"envelope": {"id": "renv-f"}}}`, answered("receipt", "", 1), frozenE, valid), true},
			{"a refused release lifts it", at("release", release, answered("error", "RELEASE_STALE", 0), frozenE, valid), true},
			{"a startup lifts it", at("restart", `{}`, recovered, frozenE, valid), false},
			{"an ack lifts a retirement", at("register", `{"record": {"id": "renv-new"}}`, answered("ack", "", 0),
				with(change{wEnvE + "retired", "renv-f"}, change{envE + "retired", Object{"by": "renv-f"}}), valid), true},
			{"an event that names the envelope writes its summary", at("status", status, polling, valid, wit(change{attA + "rev", int64(3)})), false},
			{"an event that names another envelope writes its summary", at("status", `{"record": {"envelope": {"id": "renv-f"}, "attempt_id": "a"}}`,
				polling, valid, wit(change{attA + "rev", int64(3)})), true},
			{"an operator change writes a summary", at("operator", op, ok, valid, wit(change{attA + "rev", int64(3)})), true},
			{"a completion writes a summary", at("complete", `{"op_id": "i1-op1"}`, polling, valid, wit(change{attA + "rev", int64(3)})), false},
			{"a step that ends a policy disagreement writes a summary", at("operator", op, ok, stale, wit(change{attA + "rev", int64(3)})), false},
		},
		"clock-floor": {
			{"a write behind the floor", when(earlier, at("operator", op, ok, valid, with(change{"store/last_time", earlier}))), true},
			{"a later write", when(later, at("operator", op, ok, valid, with(change{"store/last_time", later}, change{"witness/last_time", later}))), false},
			{"a refusal behind the floor", when(earlier, at("status", status, answered("error", "CLOCK_ROLLBACK", 0), valid, valid)), false},
			{"an answer behind the floor that writes nothing", when(earlier, at("receipts", read, history, valid, valid)), false},
			{"the floor lowered", at("operator", op, ok, valid, with(change{"witness/last_time", earlier})), true},
			{"a receipt timed behind the floor", at("launch", status, answered("receipt", "", 1), valid,
				wit(change{envE + "receipts", append(slices.Clone(receipts), timed(earlier))})), true},
			{"a receipt timed at the floor", at("launch", status, answered("receipt", "", 1), valid,
				wit(change{envE + "receipts", append(slices.Clone(receipts), timed(afterNow))})), false},
			{"an audit entry timed behind the floor", at("lookup", status, answered("lookup", "", 0), valid,
				with(change{"store/audit", []any{Object{"time": earlier, "attempt_id": "a"}}}, change{"witness/audit", int64(8)})), true},
			{"a startup behind the floor that writes", when(earlier, at("restart", `{}`, recovered, valid, with(change{"witness/generation", int64(4)}))), true},
			{"no floor yet", when(earlier, at("operator", op, ok, with(change{"witness/last_time", nil}),
				with(change{"witness/last_time", nil}, change{"store/last_time", earlier}))), false},
		},
		"stale-step": {
			{"a refused step writes the witnessed policy", at("operator", op, answered("error", "STORE_STALE", 0), stale,
				edited(t, stale, change{"witness/policy/qualifications/sha256:q", qual})), true},
			{"an accepted step writes the witnessed policy", at("operator", op, ok, stale,
				edited(t, stale, change{"witness/policy/qualifications/sha256:q", qual})), true},
			{"an accepted step restores the store", at("operator", op, ok, stale, valid), false},
			{"a qualification while the policy agrees", at("qualify", read, answered("qualified", "", 0), valid,
				with(change{"store/qualifications/sha256:q", qual}, change{"witness/policy/qualifications/sha256:q", qual})), false},
			{"a qualification while the policy disagrees", at("qualify", read, answered("qualified", "", 0), stale,
				edited(t, stale, change{"witness/policy/qualifications/sha256:q", qual})), true},
		},
		"stale-refusal": {
			{"a read served while the policy disagrees", at("receipts", read, history, stale, stale), true},
			{"a launch admitted while it disagrees", at("launch", status, answered("admitted", "", 0), stale, stale), true},
			{"a read refused while it disagrees", at("receipts", read, answered("error", "STORE_STALE", 0), stale, stale), false},
			{"a qualification step while it disagrees", at("qualify", read, answered("qualified", "", 0), stale, stale), false},
			{"a startup reports it", at("restart", `{}`, answered("recovered", "STORE_STALE", 0), stale, stale), false},
			{"a startup does not report it", at("restart", `{}`, recovered, stale, stale), true},
			{"a crash while it disagrees", at("status", status, answered("crash", "", 0), stale, stale), false},
		},
		"bindings": {
			{"a binding removed", at("operator", op, ok, valid, wit(change{envE + "stop_notices/sha256:notice", remove{}})), true},
			{"a binding changed", at("status", status, answered("receipt", "", 1), valid, wit(change{envE + "stop_notices/sha256:notice", int64(3)})), true},
			{"a binding added", at("stop", release, answered("stored", "", 0), valid, wit(change{envE + "stop_notices/sha256:new", int64(2)})), false},
			{"a crash drops a witness entry", at("launch", status, answered("crash", "", 0), valid, with(change{"witness/envelopes/renv-f", remove{}})), true},
			{"an answer with a receipt drops a store entry", at("launch", status, answered("receipt", "", 1), valid, missingF), true},
			{"a startup drops a store entry", at("restart", `{}`, recovered, valid, missingF), true},
			{"a startup keeps a lost entry lost", at("restart", `{}`, recovered, missingF, missingF), false},
		},
		"qual-trim": {
			{"an agreeing change keeps what verifies", at("operator", op, ok, qualified, qualified), false},
			{"an agreeing change prunes what verifies", at("operator", op, ok, qualified, valid), true},
			{"a pack removal keeps what no longer verifies", at("operator", op, ok, qualified,
				edited(t, qualified, change{"store/config/installed_packs/flux-3-1", remove{}})), true},
			{"a pack removal prunes it", at("operator", op, ok, qualified, edited(t, valid, change{"store/config/installed_packs/flux-3-1", remove{}})), false},
			{"a change rewrites a qualification", at("operator", op, ok, qualified,
				edited(t, qualified, change{"store/qualifications/" + qualDigest + "/model", "flux-other"})), true},
			{"a stale step is not judged", at("operator", op, ok, with(change{"store/qualifications/" + qualDigest, qualRecord}), valid), false},
			{"a refused change is not judged", at("operator", op, answered("error", "CLOCK_ROLLBACK", 0), qualified, valid), false},
		},
	}
}

func TestAfterChecks(t *testing.T) {
	valid := checkedSample(t)
	cases := afterCases(t, valid)

	// The sample summaries are spelled out by hand; the checker builds them
	// from the table rows. The two agree.
	for _, id := range valid.Store.EnvelopeIDs() {
		e, _ := valid.Store.Envelope(id)
		w, _ := valid.Witness.Entry(id)
		got, err := summaryOf(id, e)
		want := w["current"].(Object)
		delete(want, "committed")
		if err != nil || compareObjects(want, got) != nil {
			t.Fatalf("%s: summary %v, by hand %v: %v", id, got, want, err)
		}
	}

	// Every check passes on an unchanged valid state, whatever the answer.
	unchanged := []Transition{}
	for _, ev := range []struct {
		kind string
		r    Reply
	}{
		{"receipts", answered("history", "", 0)}, {"status", answered("error", "STORE_STALE", 0)},
		{"status", answered("polling", "", 0)}, {"operator", answered("ok", "", 0)},
		{"launch", answered("crash", "", 0)}, {"launch", answered("receipt", "", 1)},
		{"restart", answered("recovered", "", 0)}, {"restart", answered("error", "CLOCK_ROLLBACK", 0)},
		{"rebuild", answered("recovered", "QUARANTINED", 0)},
	} {
		unchanged = append(unchanged, Transition{Event: Event{Kind: ev.kind, Now: afterNow, Params: Object{}},
			Answer: ev.r, Before: valid, After: valid, WasUp: true})
	}
	if err := CheckAfter(unchanged[0]); err != nil {
		t.Fatalf("valid sample: %v", err)
	}

	for _, c := range afterChecks {
		t.Run(c.name, func(t *testing.T) {
			if len(cases[c.name]) == 0 {
				t.Fatal("no case")
			}
			for _, tr := range unchanged {
				if err := runCheck(t, c.name, tr); err != nil {
					t.Errorf("unchanged valid state, %s %s: %v", tr.Event.Kind, tr.Answer.Answer, err)
				}
			}
			for _, k := range cases[c.name] {
				err := runCheck(t, c.name, k.t)
				switch {
				case k.reject && err == nil:
					t.Errorf("%s: not reported", k.name)
				case !k.reject && err != nil:
					t.Errorf("%s: %v", k.name, err)
				case k.reject:
					t.Logf("%s: %v", k.name, err)
					// The harness's entry point reports it under the check's name.
					if all := CheckAfter(k.t); all == nil || !strings.Contains(all.Error(), c.name+": ") {
						t.Errorf("%s: CheckAfter reported %v", k.name, all)
					}
				}
			}
		})
	}
	if len(cases) != len(afterChecks) {
		t.Errorf("cases for %d checks, %d checks", len(cases), len(afterChecks))
	}

	t.Run("harness", func(t *testing.T) {
		testAfterHarness(t, valid)
	})
}

// scriptedBroker answers each broker event with the next scripted step and
// applies its write to the domains first.
type scriptedBroker struct {
	nullBroker
	f     *Fakes
	steps []scripted
	next  *int
}

type scripted struct {
	reply Reply
	write func(Domains) Domains
}

func (b *scriptedBroker) step() Reply {
	s := b.steps[*b.next]
	*b.next++
	if s.write != nil {
		*b.f.Domains = s.write(*b.f.Domains)
	}
	return s.reply
}

func (b *scriptedBroker) Complete(string) Reply { return b.step() }
func (b *scriptedBroker) Receipts(Object) Reply { return b.step() }
func (b *scriptedBroker) Restart() Reply        { return b.step() }

// testAfterHarness shows the checks wired into RunBroker after every event:
// a write on a read is reported, a refused startup is judged against the
// domains it loaded, and a down broker's answers are not judged.
func testAfterHarness(t *testing.T, valid Domains) {
	config := loadCase(t, "01-valid-request", filepath.Join(vectors, "flux-3-1/01-valid-request.json")).Config
	run := func(events []string, steps []scripted) error {
		c := &Case{Name: "after-harness", Side: "broker", Config: config}
		for i, kind := range events {
			params := Object{}
			switch kind {
			case "complete":
				params["op_id"] = "i1-op1"
			case "receipts":
				params["record"] = Object{}
			case "restart":
				params["drop_witness"] = "renv-f"
			}
			c.Events = append(c.Events, Event{Kind: kind, Now: afterNow, Params: params})
			wire, err := json.Marshal(struct {
				Reply
				Outbound []Outbound `json:"outbound"`
			}{steps[i].reply, []Outbound{}})
			if err != nil {
				t.Fatal(err)
			}
			c.Answers = append(c.Answers, mustParse(t, string(wire)))
		}
		next := 0
		return RunBroker(c, func(_ Object, _ []string, f *Fakes) Broker {
			return &scriptedBroker{f: f, steps: steps, next: &next}
		})
	}
	ok, history, down := answered("ok", "", 0), answered("history", "", 0), answered("error", "BROKER_DOWN", 0)
	rollback := answered("error", "CLOCK_ROLLBACK", 0)
	write := func(d Domains) func(Domains) Domains { return func(Domains) Domains { return d } }
	bump := func(cs ...change) func(Domains) Domains {
		return func(d Domains) Domains { return edited(t, d, cs...) }
	}
	// A completion, which may concern any envelope (witness-freeze), writes
	// the sample. The restart drops renv-f's witness entry and is refused:
	// it changes only the generation of what it loaded, and the broker is
	// then down.
	events := []string{"complete", "receipts", "restart", "receipts"}

	good := []scripted{{ok, write(valid)}, {history, nil}, {rollback, bump(change{"witness/generation", int64(4)})},
		{down, bump(change{"store/last_time", "2026-12-09T10:00:01Z"})}}
	if err := run(events, good); err != nil {
		t.Fatalf("a broker that keeps every rule: %v", err)
	}
	for name, want := range map[string]struct {
		at    int
		step  scripted
		check string
	}{
		"a read that writes":    {1, scripted{history, bump(change{"store/last_time", "2026-12-09T10:00:01Z"})}, "event 1 receipts: unchanged: "},
		"a startup that drifts": {2, scripted{rollback, bump(change{"witness/last_time", "2026-12-09T10:00:01Z"})}, "event 2 restart: refused-startup: "},
	} {
		steps := slices.Clone(good)
		steps[want.at] = want.step
		err := run(events, steps)
		if err == nil || errors.Is(err, ErrHarness) || !strings.Contains(err.Error(), want.check) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
