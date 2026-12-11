package rbvector

// A test-only Go port of qargi's receipt check (formats.md section 12): the
// functions qargi_verify and qargi_gate of the revision 16 reference,
// tools/refbroker.py, whose sha256 in tools/TOOLS.sha256 is
// 19f09f09c802b9a9a763ce74d289e386968558d1b07451d2a409258c020efd67. The
// reference is not vendored. The port follows formats.md first, then the
// vectors, then the reference where both are silent. It also ports the parts
// of the reference the verifier calls: the render-receipt/1 schema
// (validate_record), the section 4.7 invariants (receipt_invariants) and the
// signature check (verify_ed). It deliberately shares no code with rbrecord
// or rbstate beyond the wire codec, so it checks the broker independently.
//
// The drift pin: TestQargiVerify hashes section 12 of the vendored formats.md
// against qargiSection12SHA256 and, when ATANIQ_RB_REFERENCE names a copy of
// refbroker.py, that file against qargiReferenceSHA256. A change to either
// means this port must be compared with the new text before the pin moves.

import (
	"bytes"
	"cmp"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"ataniq/internal/renderbroker/rbjson"
	"ataniq/internal/renderbroker/rbsig"
)

const (
	qargiReferenceFile   = "tools/refbroker.py"
	qargiReferenceSHA256 = "19f09f09c802b9a9a763ce74d289e386968558d1b07451d2a409258c020efd67"
	qargiSection12SHA256 = "742075240cb12f37b85166cbc45f738928b79c55643429a8ce2f30314e5cbc7d"
	qvMaxInt             = 1<<53 - 1
)

// The reasons take gives. qvGap is internal: a sequence beyond the next one,
// which triggers the history read before it becomes RECEIPT_SEQUENCE_GAP.
const (
	qvMalformed    = "RECEIPT_MALFORMED"
	qvBadSignature = "RECEIPT_BAD_SIGNATURE"
	qvEnvelope     = "ENVELOPE_DIGEST_MISMATCH"
	qvFork         = "RECEIPT_FORK"
	qvSequenceGap  = "RECEIPT_SEQUENCE_GAP"
	qvIntent       = "INTENT_MISMATCH"
	qvOutput       = "OUTPUT_MISMATCH"
	qvGap          = "GAP"
)

// qargiCheck answers one qargi vector input, as RunQargi expects.
func qargiCheck(side string, input Object) Object {
	if side == "qargi-gate" {
		return qargiGate(input)
	}
	return qargiVerify(input)
}

// qargiGate is qargi's gate when the broker cannot be reached: the render
// waits, with no fallback key and no local broker, and is later retransmitted
// exactly (section 11, rule 3).
func qargiGate(input Object) Object {
	if input["broker"] == "unreachable" {
		return Object{"action": "pending", "fallback_key": false, "local_broker": false, "retry": "exact-retransmission"}
	}
	return Object{"action": "send"}
}

func qvObject(v any) Object {
	o, _ := v.(Object)
	return o
}

// qvHarness answers an input the reference itself could not evaluate (it
// raises). No verdict compares equal to it.
func qvHarness(why string) Object { return Object{"harness_error": why} }

type qargiVerifier struct {
	pub     ed25519.PublicKey
	keyID   string
	env     any
	journal Object
	held    map[int64]Object
}

// qargiVerify is qargi_verify: the checks of section 12 in order over the
// live stream, reading the history page once at the first gap. A malformed
// receipt is RECEIPT_MALFORMED, never a panic.
func qargiVerify(input Object) Object {
	// A key that does not decode to 32 bytes verifies no signature, as in
	// the reference (which raises only on base64 padding errors).
	text, _ := qvObject(input["broker_key"])["public"].(string)
	pub, err := base64.StdEncoding.DecodeString(text)
	id := ""
	if err == nil {
		id, err = rbsig.KeyID(pub)
	}
	if err != nil {
		pub = nil
	}
	journal, ok := input["journal"].(Object)
	stream, ok2 := input["stream"].([]any)
	if !ok || !ok2 {
		return qvHarness("no journal or stream")
	}
	v := &qargiVerifier{pub: pub, keyID: id, env: input["envelope"], journal: journal, held: map[int64]Object{}}

	// Every history entry is an object with an integer sequence before its
	// sequence orders anything or names the stop (vector q14).
	history, _ := input["history"].([]any)
	for _, h := range history {
		if _, ok := qvObject(h)["sequence"].(int64); !ok {
			return v.stop(qvMalformed, nil)
		}
	}
	history = slices.Clone(history)
	slices.SortStableFunc(history, func(a, b any) int {
		return cmp.Compare(qvObject(a)["sequence"].(int64), qvObject(b)["sequence"].(int64))
	})

	usedHistory := false
	for _, r := range stream {
		why := v.take(r)
		if why == qvGap && !usedHistory {
			usedHistory = true
			// The whole page: overlap with held receipts, the triggering
			// sequence and any suffix beyond it (vectors q10, q12).
			for _, h := range history {
				if w := v.take(h); w != "" {
					if w == qvGap {
						w = qvSequenceGap
					}
					return v.stop(w, qvObject(h)["sequence"])
				}
			}
			why = v.take(r)
		}
		switch why {
		case "":
		case qvGap:
			return v.stop(qvSequenceGap, qvObject(r)["sequence"])
		default:
			return v.stop(why, qvObject(r)["sequence"])
		}
	}

	delivered, _ := input["delivered"].([]any)
	for _, item := range delivered {
		d := qvObject(item)
		text, _ := d["body_b64"].(string)
		data, err := base64.StdEncoding.DecodeString(text)
		var latest Object
		for _, s := range slices.Sorted(maps.Keys(v.held)) {
			if v.held[s]["attempt_id"] == d["attempt_id"] {
				latest = v.held[s]
			}
		}
		var out Object
		outputs, _ := latest["outputs"].([]any)
		for _, o := range outputs {
			if qvObject(o)["slot"] == d["slot"] {
				out = qvObject(o)
				break
			}
		}
		if err != nil || out == nil || out["sha256"] != rbjson.ByteDigest(data) || out["size"] != int64(len(data)) {
			return v.stop(qvOutput, nil)
		}
	}

	// The envelope's state is the latest verified receipt's (vector q11).
	verdict := "ok"
	head := v.head()
	if head != nil && v.held[head.(int64)]["envelope_state"] == "stopped" {
		verdict = "stopped-by-broker"
	}
	return Object{"verdict": verdict, "code": nil, "at_sequence": nil, "head": head, "send_stop": false}
}

func (v *qargiVerifier) head() any {
	if len(v.held) == 0 {
		return nil
	}
	return slices.Max(slices.Collect(maps.Keys(v.held)))
}

// stop answers a failure. at_sequence is the offending sequence only when
// it is a valid positive wire integer, otherwise null (vectors q15, 65).
func (v *qargiVerifier) stop(code string, at any) Object {
	if n, ok := at.(int64); !ok || n < 1 || n > qvMaxInt {
		at = nil
	}
	return Object{"verdict": "stop", "code": code, "at_sequence": at, "head": v.head(), "send_stop": true}
}

// take runs one receipt through checks 1 to 5 and holds it when it passes.
// It answers "" for a verified or idempotent receipt, qvGap, or the code.
func (v *qargiVerifier) take(x any) string {
	r, ok := x.(Object)
	if !ok {
		return qvMalformed
	}
	if _, err := qvCanonical(r); err != nil {
		return qvMalformed
	}
	if !v.signed(r) {
		return qvBadSignature
	}
	if !qvReceipt(r) || !qvInvariants(r) {
		return qvMalformed
	}
	if !reflect.DeepEqual(r["envelope"], v.env) {
		return qvEnvelope
	}
	s := r["sequence"].(int64)
	if held, ok := v.held[s]; ok {
		if qvDigest(held) == qvDigest(r) {
			return ""
		}
		return qvFork
	}
	next := int64(1)
	if head := v.head(); head != nil {
		next = head.(int64) + 1
	}
	if s != next {
		return qvGap
	}
	var previous any
	if s > 1 {
		previous = qvDigest(v.held[s-1])
	}
	if r["previous_sha256"] != previous {
		return qvFork
	}
	if attempt := r["attempt_id"]; attempt != nil {
		j, ok := v.journal[attempt.(string)].(Object)
		request, packs := qvObject(r["request"]), qvObject(r["packs"])
		if !ok || request["launch_sha256"] != j["launch_sha256"] || request["declared_sha256"] != j["request_sha256"] ||
			r["intent_id"] != j["intent_id"] || qvObject(packs["generator"])["sha256"] != j["generator_sha256"] {
			return qvIntent
		}
	}
	v.held[s] = r
	return ""
}

// signed is verify_ed: an Ed25519 signature by the pinned broker key over
// the canonical record without its top-level signature.
func (v *qargiVerifier) signed(r Object) bool {
	sig, ok := r["signature"].(Object)
	if !ok || v.pub == nil || sig["alg"] != "ed25519" || sig["key_id"] != v.keyID {
		return false
	}
	value, ok := sig["value"].(string)
	if !ok || !qvBase64.MatchString(value) {
		return false
	}
	raw, err := base64.StdEncoding.DecodeString(value)
	if err != nil || len(raw) != ed25519.SignatureSize {
		return false
	}
	unsigned := maps.Clone(r)
	delete(unsigned, "signature")
	message, err := qvCanonical(unsigned)
	return err == nil && ed25519.Verify(v.pub, message, raw)
}

func qvCanonical(r Object) ([]byte, error) {
	wire, err := json.Marshal(r)
	if err != nil {
		return nil, err
	}
	return rbjson.Canonicalize(wire)
}

// qvDigest is the record digest. Only canonical receipts are held.
func qvDigest(r Object) string {
	unsigned := maps.Clone(r)
	delete(unsigned, "signature")
	c, err := qvCanonical(unsigned)
	if err != nil {
		panic(err)
	}
	return rbjson.ByteDigest(c)
}

// The render-receipt/1 schema, a port of the reference's closed validator:
// every member present, no other member, null only where allowed, string
// lengths counted in code points, integers within the wire range.
type qvSpec func(any) bool

func qvRe(pattern string) qvSpec {
	re := regexp.MustCompile(`^(?:` + pattern + `)$`)
	return func(v any) bool {
		s, ok := v.(string)
		return ok && re.MatchString(s)
	}
}

func qvStr(lo, hi int) qvSpec {
	return func(v any) bool {
		s, ok := v.(string)
		n := utf8.RuneCountInString(s)
		return ok && lo <= n && n <= hi
	}
}

func qvInt(lo, hi int64) qvSpec {
	return func(v any) bool {
		n, ok := v.(int64)
		return ok && lo <= n && n <= hi
	}
}

func qvBool(v any) bool { _, ok := v.(bool); return ok }

func qvEnum(names ...string) qvSpec {
	return func(v any) bool {
		s, ok := v.(string)
		return ok && slices.Contains(names, s)
	}
}

func qvNullOr(spec qvSpec) qvSpec { return func(v any) bool { return v == nil || spec(v) } }

func qvList(item qvSpec, lo, hi int) qvSpec {
	return func(v any) bool {
		a, ok := v.([]any)
		if !ok || len(a) < lo || len(a) > hi {
			return false
		}
		for _, x := range a {
			if !item(x) {
				return false
			}
		}
		return true
	}
}

func qvObj(members map[string]qvSpec) qvSpec {
	return func(v any) bool {
		o, ok := v.(Object)
		if !ok || len(o) != len(members) {
			return false
		}
		for k, spec := range members {
			x, ok := o[k]
			if !ok || !spec(x) {
				return false
			}
		}
		return true
	}
}

var qvTimePattern = qvRe(`[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}Z`)

// qvTime is the reference's TIME: the spelling and a real calendar time
// from year 1.
func qvTime(v any) bool {
	if !qvTimePattern(v) {
		return false
	}
	t, err := time.Parse("2006-01-02T15:04:05Z", v.(string))
	return err == nil && t.Year() >= 1
}

var (
	qvBase64  = regexp.MustCompile(`^[A-Za-z0-9+/]*={0,2}$`)
	qvID      = qvRe(`[a-z0-9][a-z0-9-]{0,63}`)
	qvDig     = qvRe(`sha256:[0-9a-f]{64}`)
	qvKeyID   = qvRe(`SHA256:[A-Za-z0-9+/]{43}`)
	qvCode    = qvRe(`[A-Z_]{3,40}`)
	qvDate    = qvRe(`[0-9]{4}-[0-9]{2}-[0-9]{2}`)
	qvPos     = qvInt(1, qvMaxInt)
	qvNat     = qvInt(0, qvMaxInt)
	qvEnvRef  = qvObj(map[string]qvSpec{"id": qvID, "sha256": qvDig})
	qvSigEd   = qvObj(map[string]qvSpec{"alg": qvEnum("ed25519"), "key_id": qvKeyID, "value": qvRe(`[A-Za-z0-9+/]*={0,2}`)})
	qvReading = qvObj(map[string]qvSpec{"path": qvStr(1, 80), "unit": qvStr(1, 40), "value": qvStr(1, 64),
		"valid": qvBool, "phase": qvEnum("submit", "ready")})
	qvUnits = qvObj(map[string]qvSpec{"unit": qvStr(1, 40), "declared": qvNullOr(qvPos), "derived": qvNullOr(qvNat),
		"reserved": qvNat, "settled": qvNat, "overrun": qvNat})
	qvCounters = qvObj(map[string]qvSpec{"calls": qvNat, "reserved_open": qvNat, "settled": qvNat})
	qvReceipt  = qvObj(map[string]qvSpec{
		"format": qvEnum("render-receipt/1"), "kind": qvEnum("attempt", "stop", "reconcile", "release"),
		"envelope": qvEnvRef, "attempt_id": qvNullOr(qvID), "intent_id": qvNullOr(qvID),
		"sequence": qvPos, "previous_sha256": qvNullOr(qvDig),
		"request": qvNullOr(qvObj(map[string]qvSpec{"sha256": qvDig, "declared_sha256": qvDig, "launch_sha256": qvDig})),
		"packs": qvNullOr(qvObj(map[string]qvSpec{
			"generator": qvObj(map[string]qvSpec{"name": qvID, "sha256": qvDig}),
			"medium":    qvObj(map[string]qvSpec{"name": qvID, "sha256": qvDig, "spec_sha256": qvDig})})),
		"model": qvNullOr(qvStr(1, 80)), "output_slots": qvList(qvID, 0, 16),
		"status": qvNullOr(qvEnum("settled", "uncertain", "refused", "unsupported")),
		"code":   qvNullOr(qvCode),
		"stop_detail": qvNullOr(qvObj(map[string]qvSpec{
			"by": qvEnum("broker", "qargi", "owner"), "code": qvCode, "at_sequence": qvNullOr(qvPos),
			"evidence_sha256": qvNullOr(qvDig),
			"conflict": qvNullOr(qvObj(map[string]qvSpec{"attempt_id": qvID, "original_launch_sha256": qvDig,
				"conflicting_launch_sha256": qvDig}))})),
		"owner_record_sha256": qvNullOr(qvDig),
		"envelope_state":      qvEnum("open", "stopped"),
		"provider": qvNullOr(qvObj(map[string]qvSpec{"job_ref": qvNullOr(qvDig),
			"http_status": qvNullOr(qvInt(100, 599))})),
		"units": qvNullOr(qvUnits),
		"usage": qvObj(map[string]qvSpec{"source": qvEnum("provider-reported", "derived", "none"),
			"readings": qvList(qvReading, 0, 8)}),
		"cost":       qvNullOr(qvReading),
		"delivery":   qvNullOr(qvEnum("complete", "partial", "none")),
		"cumulative": qvCounters,
		"outputs": qvList(qvObj(map[string]qvSpec{"slot": qvID, "sha256": qvDig, "media_type": qvStr(1, 40),
			"size": qvNat}), 0, 16),
		"terms": qvNullOr(qvObj(map[string]qvSpec{"url": qvStr(1, 300), "plan_tier": qvStr(1, 80),
			"source": qvEnum("owner-declared"), "declared_on": qvDate})),
		"key_label": qvNullOr(qvID), "broker_version": qvStr(1, 40), "time": qvTime, "signature": qvSigEd,
	})
)

// qvInvariants is receipt_invariants: the section 4.7 cross-field rules by
// kind and status, on a receipt that already passed the schema.
func qvInvariants(r Object) bool {
	null := func(names ...string) bool {
		for _, name := range names {
			if r[name] != nil {
				return false
			}
		}
		return true
	}
	empty := func(name string) bool { return len(r[name].([]any)) == 0 }
	attempt := []string{"attempt_id", "intent_id", "request", "packs", "model"}
	unattempted := append(slices.Clone(attempt), "status", "units", "provider", "cost", "delivery")
	kind, code, units := r["kind"], r["code"], qvObject(r["units"])
	owner := code == "OWNER_RECONCILED" || code == "OWNER_REOPENED" || code == "OWNER_RELEASED"
	source := qvObject(r["usage"])["source"]
	switch {
	case kind == "stop" || kind == "release":
		if !null(unattempted...) || !empty("outputs") || !empty("output_slots") || source != "none" {
			return false
		}
		if kind == "stop" {
			return r["stop_detail"] != nil && code != nil && r["envelope_state"] == "stopped" &&
				r["owner_record_sha256"] == nil && !owner
		}
		return r["stop_detail"] == nil && code == "OWNER_RELEASED" && r["owner_record_sha256"] != nil
	case kind == "reconcile" && r["attempt_id"] == nil:
		return null(unattempted...) && code == "OWNER_REOPENED" && r["owner_record_sha256"] != nil &&
			r["stop_detail"] == nil && empty("outputs")
	}
	// An attempt-bearing receipt carries every journal field and its units.
	for _, name := range append(attempt, "status", "units") {
		if r[name] == nil {
			return false
		}
	}
	if r["stop_detail"] != nil {
		return false
	}
	status := r["status"]
	if kind == "reconcile" {
		return status == "settled" && units["reserved"] == int64(0) && code == "OWNER_RECONCILED" &&
			r["delivery"] != nil && r["owner_record_sha256"] != nil
	}
	if r["owner_record_sha256"] != nil || owner || code == "RECEIPT_CAP_REACHED" {
		return false
	}
	switch status {
	case "refused", "unsupported":
		return units["reserved"] == int64(0) && units["settled"] == int64(0) && units["overrun"] == int64(0) &&
			empty("outputs") && r["delivery"] == nil && code != nil && (r["provider"] != nil || source == "none")
	case "uncertain":
		reserved, _ := units["reserved"].(int64)
		return units["derived"] != nil && units["reserved"] == units["derived"] && reserved > 0 &&
			units["settled"] == int64(0) && code != nil && r["provider"] != nil &&
			(r["delivery"] != nil) == (code == "USAGE_UNREADABLE") && (r["delivery"] != nil || empty("outputs"))
	default:
		return r["provider"] != nil && r["delivery"] != nil && units["reserved"] == int64(0)
	}
}

// qargiCompose is the composition of section 12's last paragraph, as the
// reference checker's compose runs it: qargi journals the first launch of
// every attempt and verifies, per envelope, every receipt the broker returned
// in order, those of history reads included, against the envelope a register
// acknowledged. Each stream must verify, or end on a stopped envelope. It
// answers the number of receipts verified.
func qargiCompose(events []Event, answers []Object, brokerKey Object) (int, error) {
	journal := Object{}
	envelopes := map[string]Object{}
	streams := map[string][]any{}
	var order []string
	for i, e := range events {
		answer := answers[i]
		record, _ := e.Params["record"].(Object)
		if e.Kind == "register" && answer["answer"] == "ack" {
			id, _ := record["id"].(string)
			envelopes[id] = record
		}
		_, hasAttempt := record["attempt_id"]
		_, hasIntent := record["intent_id"]
		attempt, _ := record["attempt_id"].(string)
		if _, seen := journal[attempt]; e.Kind == "launch" && hasAttempt && hasIntent && !seen {
			launch, err := qvCanonicalRecord(record)
			request, generator := qvObject(record["request"]), qvObject(record["generator"])
			if err != nil || request == nil || generator == nil {
				return 0, fmt.Errorf("event %d: launch record cannot be journalled", i)
			}
			journal[attempt] = Object{"launch_sha256": launch, "request_sha256": request["sha256"],
				"intent_id": record["intent_id"], "generator_sha256": generator["pack_sha256"]}
		}
		receipts, _ := answer["receipts"].([]any)
		history, _ := answer["history"].([]any)
		for _, r := range append(slices.Clone(receipts), history...) {
			id, ok := qvObject(qvObject(r)["envelope"])["id"].(string)
			if !ok {
				return 0, fmt.Errorf("event %d: a receipt names no envelope", i)
			}
			if streams[id] == nil {
				order = append(order, id)
			}
			streams[id] = append(streams[id], r)
		}
	}
	count := 0
	for _, id := range order {
		envelope, ok := envelopes[id]
		if !ok {
			return 0, fmt.Errorf("envelope %s has receipts but no acknowledged registration", id)
		}
		digest, err := qvCanonicalRecord(envelope)
		if err != nil {
			return 0, fmt.Errorf("envelope %s: %w", id, err)
		}
		verdict := qargiVerify(Object{"broker_key": brokerKey, "envelope": Object{"id": id, "sha256": digest},
			"journal": journal, "stream": streams[id], "history": []any{}, "delivered": []any{}})
		if verdict["verdict"] != "ok" && verdict["verdict"] != "stopped-by-broker" {
			return 0, fmt.Errorf("envelope %s: qargi verdict %v", id, verdict)
		}
		count += len(streams[id])
	}
	return count, nil
}

func qvCanonicalRecord(r Object) (string, error) {
	wire, err := json.Marshal(r)
	if err != nil {
		return "", err
	}
	return rbjson.RecordDigest(wire)
}

// The fixture keys of vectors/common/keys.json.
func qvKeys(t *testing.T) map[string]Object {
	t.Helper()
	o, err := rbjson.Parse(read(t, filepath.Join(vectors, "common/keys.json")))
	if err != nil {
		t.Fatal(err)
	}
	keys := map[string]Object{}
	for role, k := range qvObject(qvObject(o["ed25519"])["keys"]) {
		keys[role] = qvObject(k)
	}
	return keys
}

func qvBrokerKey(t *testing.T) Object {
	t.Helper()
	k := qvKeys(t)["broker"]
	return Object{"key_id": k["key_id"], "public": k["public"]}
}

// qvSign re-signs a copy of r with the fixture key of role.
func qvSign(t *testing.T, role string, r Object) Object {
	t.Helper()
	seed, err := hex.DecodeString(qvKeys(t)[role]["seed_hex"].(string))
	if err != nil {
		t.Fatal(err)
	}
	key := ed25519.NewKeyFromSeed(seed)
	out := qvCopy(t, r)
	delete(out, "signature")
	message, err := qvCanonical(out)
	if err != nil {
		t.Fatal(err)
	}
	sig, err := rbsig.SignEd25519(key, message)
	if err != nil {
		t.Fatal(err)
	}
	out["signature"] = Object{"alg": sig.Alg, "key_id": sig.KeyID, "value": sig.Value}
	return out
}

// qvCopy deep-copies a wire object through the strict codec.
func qvCopy(t *testing.T, r Object) Object {
	t.Helper()
	wire, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	o, err := rbjson.Parse(wire)
	if err != nil {
		t.Fatal(err)
	}
	return o
}

func qvInput(t *testing.T, name string) Object {
	t.Helper()
	c := loadCase(t, name, catalog(t)[name])
	return qvCopy(t, c.Qargi[0].Input)
}

func qvStop(code string, at, head any) Object {
	return Object{"verdict": "stop", "code": code, "at_sequence": at, "head": head, "send_stop": true}
}

func qvOK(verdict string, head any) Object {
	return Object{"verdict": verdict, "code": nil, "at_sequence": nil, "head": head, "send_stop": false}
}

func TestQargiVerify(t *testing.T) {
	t.Run("section-12-pin", func(t *testing.T) {
		formats := read(t, "../testdata/render-broker/formats.md")
		start := bytes.Index(formats, []byte("\n## 12. "))
		end := bytes.Index(formats, []byte("\n## 13. "))
		if start < 0 || end < start {
			t.Fatal("formats.md has no section 12 followed by section 13")
		}
		sum := sha256.Sum256(formats[start+1 : end+1])
		if got := hex.EncodeToString(sum[:]); got != qargiSection12SHA256 {
			t.Fatalf("formats.md section 12 is %s, the port pins %s: compare the port with the new text, then move the pin", got, qargiSection12SHA256)
		}
	})

	t.Run("reference-pin", func(t *testing.T) {
		path := os.Getenv("ATANIQ_RB_REFERENCE")
		if path == "" {
			t.Logf("ATANIQ_RB_REFERENCE is unset: the %s digest check is skipped (pinned %s)", qargiReferenceFile, qargiReferenceSHA256)
			return
		}
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(data)
		if got := hex.EncodeToString(sum[:]); got != qargiReferenceSHA256 {
			t.Fatalf("ATANIQ_RB_REFERENCE is %s, the port is of %s %s", got, qargiReferenceFile, qargiReferenceSHA256)
		}
		t.Logf("ATANIQ_RB_REFERENCE matches the pinned %s", qargiReferenceFile)
	})

	t.Run("qargi-vectors", func(t *testing.T) {
		files := catalog(t)
		checks := 0
		for _, name := range slices.Sorted(maps.Keys(files)) {
			c := loadCase(t, name, files[name])
			if c.Side == "broker" {
				continue
			}
			if err := RunQargi(c, qargiCheck); err != nil {
				t.Errorf("%s: %v", name, err)
			}
			checks += len(c.Qargi)
		}
		if checks != 32 {
			t.Errorf("%d qargi checks, want 32 (q13 holds 18)", checks)
		}
	})

	t.Run("broker-vectors", func(t *testing.T) {
		files := catalog(t)
		key := qvBrokerKey(t)
		total, cases := 0, 0
		for _, name := range slices.Sorted(maps.Keys(files)) {
			c := loadCase(t, name, files[name])
			if c.Side != "broker" {
				continue
			}
			n, err := qargiCompose(c.Events, c.Answers, key)
			if err != nil {
				t.Errorf("%s: %v", name, err)
			}
			total += n
			cases++
		}
		if total == 0 {
			t.Fatal("no broker receipt was verified")
		}
		t.Logf("%d receipts of %d broker vectors pass qargi's verifier", total, cases)
	})

	t.Run("compose-refuses", func(t *testing.T) {
		c := loadCase(t, "01-valid-request", catalog(t)["01-valid-request"])
		key := qvBrokerKey(t)
		if _, err := qargiCompose(c.Events, c.Answers, key); err != nil {
			t.Fatal(err)
		}
		forged := slices.Clone(c.Answers)
		found := false
		for i, a := range forged {
			if receipts, _ := a["receipts"].([]any); len(receipts) > 0 {
				a = qvCopy(t, a)
				a["receipts"].([]any)[0] = qvSign(t, "rogue", qvObject(a["receipts"].([]any)[0]))
				forged[i], found = a, true
				break
			}
		}
		if !found {
			t.Fatal("01-valid-request returns no receipt")
		}
		if _, err := qargiCompose(c.Events, forged, key); err == nil || !strings.Contains(err.Error(), qvBadSignature) {
			t.Errorf("a rogue receipt composed: %v", err)
		}
		unregistered := slices.Clone(c.Events)
		for i, e := range unregistered {
			if e.Kind == "register" {
				unregistered[i].Kind = "status"
			}
		}
		if _, err := qargiCompose(unregistered, c.Answers, key); err == nil {
			t.Error("receipts of an envelope never acknowledged composed")
		}
	})

	t.Run("gate", func(t *testing.T) {
		if got := qargiGate(Object{"broker": "reachable"}); !reflect.DeepEqual(got, Object{"action": "send"}) {
			t.Errorf("reachable broker: %v", got)
		}
	})

	t.Run("mutations", func(t *testing.T) {
		qargiVerifyMutations(t)
	})
}

// qargiVerifyMutations starts from q11's verified stream (a refused attempt
// that stops the envelope, the owner's reopening and a settled attempt) and
// q08's delivered bytes, and changes one thing at a time.
func qargiVerifyMutations(t *testing.T) {
	base := qvInput(t, "q11-reopened-state")
	stream := base["stream"].([]any)
	r1, r2, r3 := qvObject(stream[0]), qvObject(stream[1]), qvObject(stream[2])
	resign := func(r Object, change func(Object)) Object {
		r = qvCopy(t, r)
		change(r)
		return qvSign(t, "broker", r)
	}
	with := func(change func(in Object)) Object {
		in := qvCopy(t, base)
		change(in)
		return in
	}
	streamOf := func(rs ...any) func(Object) {
		return func(in Object) { in["stream"] = append([]any{}, rs...) }
	}
	delivered := qvInput(t, "q08-correct-output")
	for _, tc := range []struct {
		name string
		in   Object
		want Object
	}{
		{"q11 as given", base, qvOK("ok", int64(3))},
		{"duplicates are idempotent", with(streamOf(r1, r1, r2, r1, r3, r3)), qvOK("ok", int64(3))},
		{"a stopped latest receipt", with(streamOf(r1)), qvOK("stopped-by-broker", int64(1))},
		{"nothing received", with(streamOf()), qvOK("ok", nil)},
		{"a rogue signature", with(streamOf(qvSign(t, "rogue", r1))), qvStop(qvBadSignature, int64(1), nil)},
		{"a signature with no value", with(streamOf(resign(r1, func(r Object) {}), func() Object {
			r := qvCopy(t, r2)
			delete(r["signature"].(Object), "value")
			return r
		}())), qvStop(qvBadSignature, int64(2), int64(1))},
		{"a signature that is not base64", with(streamOf(func() Object {
			r := qvCopy(t, r1)
			r["signature"].(Object)["value"] = "not base64!"
			return r
		}())), qvStop(qvBadSignature, int64(1), nil)},
		{"a signature checked before the schema", with(streamOf(func() Object {
			r := qvCopy(t, r1)
			r["extra"] = true
			return r
		}())), qvStop(qvBadSignature, int64(1), nil)},
		{"a receipt that is not an object", with(streamOf(r1, "receipt")), qvStop(qvMalformed, nil, int64(1))},
		{"an extra member", with(streamOf(resign(r1, func(r Object) { r["extra"] = true }))), qvStop(qvMalformed, int64(1), nil)},
		{"a model too long", with(streamOf(resign(r1, func(r Object) { r["model"] = strings.Repeat("é", 81) }))), qvStop(qvMalformed, int64(1), nil)},
		{"declared zero units", with(streamOf(resign(r1, func(r Object) { r["units"].(Object)["declared"] = int64(0) }))), qvStop(qvMalformed, int64(1), nil)},
		{"a reopening with units", with(streamOf(r1, resign(r2, func(r Object) { r["units"] = r1["units"] }))), qvStop(qvMalformed, int64(2), int64(1))},
		{"a refusal with overrun", with(streamOf(resign(r1, func(r Object) { r["units"].(Object)["overrun"] = int64(1) }))), qvStop(qvMalformed, int64(1), nil)},
		{"a stop with output slots", with(streamOf(r1, resign(r2, func(r Object) {
			r["kind"], r["code"], r["owner_record_sha256"], r["envelope_state"] = "stop", "ENVELOPE_STOPPED", nil, "stopped"
			r["stop_detail"] = Object{"by": "broker", "code": "ENVELOPE_STOPPED", "at_sequence": nil, "evidence_sha256": nil, "conflict": nil}
			r["output_slots"] = []any{"slot-1"}
		}))), qvStop(qvMalformed, int64(2), int64(1))},
		{"an attempt with the cap code", with(streamOf(resign(r1, func(r Object) { r["code"] = "RECEIPT_CAP_REACHED" }))), qvStop(qvMalformed, int64(1), nil)},
		{"the largest wire sequence", with(streamOf(resign(r1, func(r Object) { r["sequence"] = int64(qvMaxInt) }))), qvStop(qvSequenceGap, int64(qvMaxInt), nil)},
		{"a sequence above the wire range", with(streamOf(func() Object {
			r := qvCopy(t, r1)
			r["sequence"] = int64(qvMaxInt + 1)
			return r
		}())), qvStop(qvMalformed, nil, nil)},
		{"a string sequence", with(streamOf(r1, resign(r2, func(r Object) { r["sequence"] = "2" }))), qvStop(qvMalformed, nil, int64(1))},
		{"a boolean sequence", with(streamOf(r1, resign(r2, func(r Object) { r["sequence"] = true }))), qvStop(qvMalformed, nil, int64(1))},
		{"another envelope", with(func(in Object) { in["envelope"].(Object)["id"] = "renv-test-0002" }), qvStop(qvEnvelope, int64(1), nil)},
		{"another envelope digest", with(streamOf(r1, resign(r2, func(r Object) {
			r["envelope"].(Object)["sha256"] = rbjson.ByteDigest(nil)
		}))), qvStop(qvEnvelope, int64(2), int64(1))},
		{"a changed copy of a held sequence", with(streamOf(r1, resign(r1, func(r Object) { r["time"] = "2026-12-09T10:00:01Z" }))), qvStop(qvFork, int64(1), int64(1))},
		{"a broken link", with(streamOf(r1, resign(r2, func(r Object) { r["previous_sha256"] = rbjson.ByteDigest(nil) }))), qvStop(qvFork, int64(2), int64(1))},
		{"a first receipt with a link", with(streamOf(resign(r1, func(r Object) { r["previous_sha256"] = rbjson.ByteDigest(nil) }))), qvStop(qvFork, int64(1), nil)},
		{"a gap with no history", with(streamOf(r1, r3)), qvStop(qvSequenceGap, int64(3), int64(1))},
		{"a gap the history fills", with(func(in Object) { in["stream"], in["history"] = []any{r1, r3}, []any{r3, r2, r1} }), qvOK("ok", int64(3))},
		{"a gap the history leaves", with(func(in Object) { in["stream"], in["history"] = []any{r1, r3}, []any{r3} }), qvStop(qvSequenceGap, int64(3), int64(1))},
		{"history read once", with(func(in Object) {
			in["stream"], in["history"] = []any{r2, r3, resign(r3, func(r Object) { r["sequence"] = int64(5) })}, []any{r1}
		}), qvStop(qvSequenceGap, int64(5), int64(3))},
		{"a history copy forking the live one", with(func(in Object) {
			in["stream"] = []any{r1, r3}
			in["history"] = []any{r2, resign(r3, func(r Object) { r["time"] = "2026-12-09T10:07:00Z" })}
		}), qvStop(qvFork, int64(3), int64(3))},
		{"a live copy forking a history entry", with(func(in Object) {
			in["stream"] = []any{r1, r3, resign(r3, func(r Object) { r["time"] = "2026-12-09T10:07:00Z" })}
			in["history"] = []any{r2}
		}), qvStop(qvFork, int64(3), int64(3))},
		{"a malformed history entry", with(func(in Object) { in["history"] = []any{r1, Object{"sequence": "2"}} }), qvStop(qvMalformed, nil, nil)},
		{"a history entry that is not an object", with(func(in Object) { in["history"] = []any{[]any{}} }), qvStop(qvMalformed, nil, nil)},
		{"a boolean history sequence", with(func(in Object) { in["history"] = []any{Object{"sequence": false}} }), qvStop(qvMalformed, nil, nil)},
		{"a bad history signature", with(func(in Object) {
			in["stream"], in["history"] = []any{r1, r3}, []any{qvSign(t, "rogue", r2)}
		}), qvStop(qvBadSignature, int64(2), int64(1))},
		{"no journal entry", with(func(in Object) { delete(in["journal"].(Object), "att-q11b") }), qvStop(qvIntent, int64(3), int64(2))},
		{"another launch", with(func(in Object) {
			qvObject(in["journal"].(Object)["att-q11a"])["launch_sha256"] = rbjson.ByteDigest(nil)
		}), qvStop(qvIntent, int64(1), nil)},
		{"another declared body", with(func(in Object) {
			qvObject(in["journal"].(Object)["att-q11a"])["request_sha256"] = rbjson.ByteDigest(nil)
		}), qvStop(qvIntent, int64(1), nil)},
		{"another intent", with(func(in Object) { qvObject(in["journal"].(Object)["att-q11b"])["intent_id"] = "intent-other" }), qvStop(qvIntent, int64(3), int64(2))},
		{"another pack", with(func(in Object) {
			qvObject(in["journal"].(Object)["att-q11b"])["generator_sha256"] = rbjson.ByteDigest(nil)
		}), qvStop(qvIntent, int64(3), int64(2))},
		{"q08 as given", delivered, qvOK("ok", int64(2))},
		{"delivered bytes that are not base64", func() Object {
			in := qvCopy(t, delivered)
			qvObject(in["delivered"].([]any)[0])["body_b64"] = "%%%"
			return in
		}(), qvStop(qvOutput, nil, int64(2))},
		{"delivered bytes of an unknown slot", func() Object {
			in := qvCopy(t, delivered)
			qvObject(in["delivered"].([]any)[0])["slot"] = "other-slot"
			return in
		}(), qvStop(qvOutput, nil, int64(2))},
		{"delivered bytes of an attempt not held", func() Object {
			in := qvCopy(t, delivered)
			qvObject(in["delivered"].([]any)[0])["attempt_id"] = "att-other"
			return in
		}(), qvStop(qvOutput, nil, int64(2))},
		{"a broker key of the wrong length", with(func(in Object) { in["broker_key"].(Object)["public"] = "AAAA" }), qvStop(qvBadSignature, int64(1), nil)},
		{"a broker key that is not base64", with(func(in Object) { in["broker_key"].(Object)["public"] = "%" }), qvStop(qvBadSignature, int64(1), nil)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := compareObjects(tc.want, qargiVerify(tc.in)); err != nil {
				t.Error(err)
			}
		})
	}
}
