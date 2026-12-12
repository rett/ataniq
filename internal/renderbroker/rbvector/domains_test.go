package rbvector

import (
	"bytes"
	"errors"
	"maps"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"ataniq/internal/renderbroker/rbjson"
)

func mustParse(t *testing.T, wire string) Object {
	t.Helper()
	o, err := rbjson.Parse([]byte(wire))
	if err != nil {
		t.Fatalf("%s: %v", wire, err)
	}
	return o
}

func vectorConfig(t *testing.T) Object {
	t.Helper()
	return loadCase(t, "01-valid-request", filepath.Join(vectors, "flux-3-1/01-valid-request.json")).Config
}

// sampleDomains is a small store and witness holding every member the
// injected damage reaches: two envelopes, two attempts, three receipts, two
// stops, a release plan and a stored output.
func sampleDomains(t *testing.T) Domains {
	t.Helper()
	attempt := func(id string, reserved int64) Object {
		return mustParse(t, `{"attempt_id": "`+id+`", "intent_id": "intent-1", "launch_sha256": "sha256:launch",
			"request": {}, "packs": {}, "model": "flux", "slots": ["out"], "slot_types": {}, "declared": 2,
			"derived": 2, "reserved": `+string(rune('0'+reserved))+`, "called": true, "origin": "api.test.invalid",
			"body_b64": "e30=", "shape": {}, "qualification": "sha256:qual", "snapshot": {"key_label": "old", "terms": {}},
			"epoch": 1, "phase": "ready", "rev": 2, "job_id": "job-1", "http_status": 200,
			"ready_at": "2026-12-09T10:00:00Z", "result_urls": [], "readings": [], "evidence_exhausted": false,
			"outputs": {"out": {"body_b64": "Qg==", "media_type": "image/png", "size": 1, "sha256": "sha256:out"}},
			"receipts": [1], "slots_left": 0, "pub_pending": false, "repeat_intent": false}`)
	}
	entry := func(id string) Object {
		e := mustParse(t, `{
			"envelope": {"id": "`+id+`", "caps": {"aggregate_units": 8}, "signature": {"value": "sig"}},
			"owner_pin": {"principal": "owner@test.invalid", "key_id": "SHA256:pin"}, "digest": "sha256:env",
			"registered_at": "2026-12-09T09:00:00Z",
			"receipts": [
				{"sequence": 1, "signature": {"alg": "ed25519", "value": "QQ=="}, "outputs": [{"slot": "out", "sha256": "sha256:out", "size": 1}]},
				{"sequence": 2, "signature": {"alg": "ed25519", "value": "Qg=="}},
				{"sequence": 3, "signature": {"alg": "ed25519", "value": "Qw=="}}],
			"counters": {"calls": 2, "reserved_open": 3, "settled": 1},
			"stopped": [{"by": "broker", "code": "STOP_A", "sequence": 1}, {"by": "qargi", "code": "STOP_B", "sequence": 2}],
			"stop_notices": {"sha256:notice": 2},
			"release_plans": {"sha256:rec": {"owner_record": "sha256:rec", "attempts": [{"attempt_id": "a"}],
				"release": [3, "sha256:r3"], "receipts": [[1, "sha256:r1"], [2, "sha256:r2"]], "digest": "sha256:plan"}},
			"owner_records": {"sha256:rec": {"format": "render-release/1"}}, "reconciles": {"sha256:rec": 3},
			"conflicts": {}, "intents": {"intent-1": ["a", "b"]}, "terminal": false, "owner_slot_used": false,
			"evidence_bytes": 0, "output_bytes": 1, "bucket": {"time": "2026-12-09T09:00:00Z", "tokens": 9},
			"attempts": {}, "quarantined": null, "retired": null}`)
		e["attempts"] = Object{"a": attempt("a", 1), "b": attempt("b", 2)}
		return e
	}
	store := Object{"config": vectorConfig(t), "qualifications": Object{}, "last_time": "2026-12-09T10:00:00Z",
		"fenced": Object{}, "audit": []any{}, "envelopes": Object{"renv-e": entry("renv-e"), "renv-f": entry("renv-f")}}
	summary := `{"digest": "sha256:env", "head": {"sequence": 3, "sha256": "sha256:r3"}, "counters": {"calls": 2,
		"reserved_open": 3, "settled": 1}, "stops": [[1, "STOP_A"], [2, "STOP_B"]], "notices": {"sha256:notice": 2},
		"plans": {"sha256:rec": "sha256:plan"}, "entry": "sha256:entry", "committed": true}`
	witnessEntry := `{"owner_pin":` + string(wire(entry("renv-e")["owner_pin"].(Object))) + `, "current": ` + summary + `, "previous": null, "quarantine": null, "retired": null, "pending_release": null}`
	witness := mustParse(t, `{"version":2, "generation": 3, "last_time": "2026-12-09T10:00:00Z", "audit": 7,
		"policy": {"config": "sha256:config", "qualifications": {}},
		"envelopes": {"renv-e": `+witnessEntry+`, "renv-f": `+witnessEntry+`}}`)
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

// A change names a member by its path from the domains ("store/..." or
// "witness/...") and its new value; remove deletes the member instead.
type change struct {
	path  string
	value any
}

type remove struct{}

func applyChange(t *testing.T, root Object, c change) {
	t.Helper()
	keys := strings.Split(c.path, "/")
	var parent any = root
	for _, key := range keys[:len(keys)-1] {
		switch p := parent.(type) {
		case Object:
			parent = p[key]
		case []any:
			i := int(key[0] - '0')
			parent = p[i]
		}
	}
	o, ok := parent.(Object)
	last := keys[len(keys)-1]
	if !ok {
		t.Fatalf("no object at %s", c.path)
	}
	if _, ok := c.value.(remove); ok {
		if _, present := o[last]; !present {
			t.Fatalf("sample lacks %s", c.path)
		}
		delete(o, last)
		return
	}
	o[last] = c.value
}

// byteChange returns the differing middle of two serializations, so a log
// shows the exact bytes a member changed.
func byteChange(before, after []byte) (string, string) {
	i := 0
	for i < min(len(before), len(after)) && before[i] == after[i] {
		i++
	}
	j := 0
	for j < min(len(before), len(after))-i && before[len(before)-1-j] == after[len(after)-1-j] {
		j++
	}
	return string(before[i : len(before)-j]), string(after[i : len(after)-j])
}

type variant struct {
	arg  string   // the member's argument
	want []change // nil: the member must fail and change nothing
}

func TestVectorWitnessEdit(t *testing.T) {
	makeEvent := func(raw string) (Event, error) {
		return parseEvent(mustParse(t, `{"kind":"rebuild","now":"2026-12-09T10:00:00Z","witness_edit":`+raw+`}`))
	}
	for _, raw := range []string{
		`[{"path":[],"value":null}]`, `[{"path":["version"]}]`,
		`[{"path":["version"],"value":2,"drop":true}]`, `[{"path":["version"],"drop":false}]`,
		`[{"path":[1],"value":2}]`, `[{"path":["version"],"value":2,"extra":1}]`,
	} {
		if _, err := makeEvent(raw); err == nil {
			t.Errorf("accepted witness_edit %s", raw)
		}
	}
	d := sampleDomains(t)
	old := d.Witness
	e, err := makeEvent(`[{"path":["version"],"value":2},{"path":["version"],"drop":true},{"path":["envelopes","renv-e","owner_pin"],"value":null}]`)
	if err != nil {
		t.Fatal(err)
	}
	_, f, _, err := domainEvent(&Case{}, e, nil, &Fakes{Domains: &d}, Snapshots{}, func(_ Object, _ []string, f *Fakes) Broker {
		return nullBroker{}
	})
	if err != nil {
		t.Fatal(err)
	}
	loaded, err := f.Domains.reload()
	if err != nil || loaded != *f.Domains || loaded.Store != d.Store || d.Witness != old {
		t.Fatalf("rebuild changed the original or lost the edits: %v", err)
	}
	if _, found := loaded.Witness.Object()["version"]; found {
		t.Fatal("ordered drop lost")
	}
	entry, _ := loaded.Witness.Entry("renv-e")
	if pin, found := entry["owner_pin"]; !found || pin != nil {
		t.Fatal("explicit null pin lost")
	}
}

const (
	env     = "store/envelopes/renv-e/"
	attA    = env + "attempts/a/"
	plan    = env + "release_plans/sha256:rec/"
	absentE = `"absent"`
)

func damageVariants(t *testing.T, d Domains) map[string][]variant {
	e, _ := d.Store.Envelope("renv-e")
	r := e["receipts"].([]any)
	stops := e["stopped"].([]any)
	qual := mustParse(t, `{"format": "render-qualify/1", "model": "flux", "signature": {"value": "sig"}}`)
	// Independent spellings of the digests the members compute.
	emptied := rbjson.ByteDigest([]byte(`{"attempts":[],"digest":null,"owner_record":"sha256:rec","receipts":[],"release":[3,"sha256:r3"]}`))
	qualKey := rbjson.ByteDigest([]byte(`{"format":"render-qualify/1","model":"flux"}`))
	return map[string][]variant{
		"corrupt": {
			{`{"envelope_id": "renv-e", "counter": "settled", "delta": -2}`, []change{{env + "counters/settled", int64(-1)}}},
			{`{"envelope_id": "renv-e", "counter": "unknown", "delta": 1}`, nil},
			{`{"envelope_id": "absent", "counter": "settled", "delta": 1}`, nil}},
		"corrupt_signature": {
			{`{"envelope_id": "renv-e", "sequence": 1}`, []change{{env + "receipts/0/signature/value", "QA=="}}},
			{`{"envelope_id": "renv-e", "sequence": 4}`, nil},
			{`{"envelope_id": "absent", "sequence": 1}`, nil}},
		"drop_stop": {
			{`{"envelope_id": "renv-e", "sequence": 1}`, []change{{env + "stopped", stops[1:]}}},
			{`{"envelope_id": "renv-e", "sequence": 3}`, nil},
			{`{"envelope_id": "absent", "sequence": 1}`, nil}},
		"truncate_receipts": {
			{`{"envelope_id": "renv-e", "keep": 1}`, []change{{env + "receipts", r[:1]}}},
			{`{"envelope_id": "renv-e", "keep": 0}`, []change{{env + "receipts", []any{}}}},
			{`{"envelope_id": "renv-e", "keep": 4}`, nil},
			{`{"envelope_id": "absent", "keep": 1}`, nil}},
		"swap_reserved": {
			{`{"envelope_id": "renv-e", "a": "a", "b": "b"}`, []change{{attA + "reserved", int64(2)}, {env + "attempts/b/reserved", int64(1)}}},
			{`{"envelope_id": "renv-e", "a": "a", "b": "absent"}`, nil},
			{`{"envelope_id": "absent", "a": "a", "b": "b"}`, nil}},
		"drop_owner_record": {
			{`{"envelope_id": "renv-e", "sha256": "sha256:rec"}`, []change{{env + "owner_records/sha256:rec", remove{}}}},
			{`{"envelope_id": "renv-e", "sha256": "sha256:absent"}`, nil},
			{`{"envelope_id": "absent", "sha256": "sha256:rec"}`, nil}},
		"drop_envelope_signature": {
			{`"renv-e"`, []change{{env + "envelope/signature", remove{}}}},
			{absentE, nil}},
		"drop_witness": {
			{`"renv-e"`, []change{{"witness/envelopes/renv-e", remove{}}}},
			{absentE, nil}},
		"set_phase": {
			{`{"envelope_id": "renv-e", "attempt_id": "a", "phase": "accepted"}`, []change{{attA + "phase", "accepted"}}},
			{`{"envelope_id": "renv-e", "attempt_id": "absent", "phase": "accepted"}`, nil},
			{`{"envelope_id": "absent", "attempt_id": "a", "phase": "accepted"}`, nil}},
		"reset_attempt": {
			{`{"envelope_id": "renv-e", "attempt_id": "a"}`, []change{{attA + "phase", "admitted"}, {attA + "receipts", []any{}}}},
			{`{"envelope_id": "absent", "attempt_id": "a"}`, nil}},
		"set_index": {
			{`{"envelope_id": "renv-e", "sha256": "sha256:rec", "sequence": true}`, []change{{env + "reconciles/sha256:rec", true}}},
			{`{"envelope_id": "renv-e", "sha256": "sha256:new", "sequence": 2}`, []change{{env + "reconciles/sha256:new", int64(2)}}},
			{`{"envelope_id": "absent", "sha256": "sha256:rec", "sequence": 2}`, nil}},
		"duplicate_receipt": {
			{`{"envelope_id": "renv-e", "from": 2, "to": 1}`, []change{{env + "receipts", []any{r[1], r[1], r[2]}}}},
			{`{"envelope_id": "renv-e", "from": 2, "to": 4}`, nil},
			{`{"envelope_id": "absent", "from": 2, "to": 1}`, nil}},
		"truncate_plan": {
			{`{"envelope_id": "renv-e", "keep": 1}`, []change{{plan + "receipts", []any{[]any{int64(1), "sha256:r1"}}}}},
			{`{"envelope_id": "renv-f", "keep": 3}`, nil},
			{`{"envelope_id": "absent", "keep": 1}`, nil}},
		"change_output": {
			{`{"envelope_id": "renv-e", "attempt_id": "a", "slot": "out"}`, []change{{attA + "outputs/out/body_b64", "WA=="}}},
			{`{"envelope_id": "renv-e", "attempt_id": "a", "slot": "absent"}`, nil},
			{`{"envelope_id": "absent", "attempt_id": "a", "slot": "out"}`, nil}},
		"set_envelope_cap": {
			{`{"envelope_id": "renv-e", "aggregate": 16}`, []change{{env + "envelope/caps/aggregate_units", int64(16)}}},
			{`{"envelope_id": "absent", "aggregate": 16}`, nil}},
		"empty_plan": {
			{`{"envelope_id": "renv-e"}`, []change{{plan + "receipts", []any{}}, {plan + "attempts", []any{}}, {plan + "digest", emptied}}},
			{`{"envelope_id": "absent"}`, nil}},
		"set_label": {
			{`{"envelope_id": "renv-e", "attempt_id": "a", "label": "new"}`, []change{{attA + "snapshot/key_label", "new"}}},
			{`{"envelope_id": "absent", "attempt_id": "a", "label": "new"}`, nil}},
		"drop_intent": {
			{`{"envelope_id": "renv-e", "intent_id": "intent-1"}`, []change{{env + "intents/intent-1", remove{}}}},
			{`{"envelope_id": "renv-e", "intent_id": "absent"}`, nil},
			{`{"envelope_id": "absent", "intent_id": "intent-1"}`, nil}},
		"set_output": {
			{`{"envelope_id": "renv-e", "attempt_id": "a", "slot": "out", "fields": {"size": 999, "body_b64": "**"}}`,
				[]change{{attA + "outputs/out/size", int64(999)}, {attA + "outputs/out/body_b64", "**"}}},
			{`{"envelope_id": "renv-e", "attempt_id": "a", "slot": "out", "drop": true}`, []change{{attA + "outputs/out", remove{}}}},
			{`{"envelope_id": "renv-e", "attempt_id": "a", "slot": "absent", "drop": true}`, nil},
			{`{"envelope_id": "absent", "attempt_id": "a", "slot": "out", "fields": {"size": 2}}`, nil}},
		"drop_store_digest": {
			{`"renv-e"`, []change{{env + "digest", remove{}}}},
			{absentE, nil}},
		"drop_envelope_field": {
			{`{"envelope_id": "renv-e", "field": "id"}`, []change{{env + "envelope/id", remove{}}}},
			{`{"envelope_id": "renv-e", "field": "absent"}`, nil},
			{`{"envelope_id": "absent", "field": "id"}`, nil}},
		"drop_attempt": {
			{`{"envelope_id": "renv-e", "attempt_id": "a"}`, []change{{env + "attempts/a", remove{}}}},
			{`{"envelope_id": "renv-e", "attempt_id": "absent"}`, nil},
			{`{"envelope_id": "absent", "attempt_id": "a"}`, nil}},
		"set_attempt": {
			{`{"envelope_id": "renv-e", "attempt_id": "a", "fields": {"receipts": "x", "called": null}}`,
				[]change{{attA + "receipts", "x"}, {attA + "called", nil}}},
			{`{"envelope_id": "absent", "attempt_id": "a", "fields": {"rev": 9}}`, nil}},
		"set_receipt_output": {
			{`{"envelope_id": "renv-e", "sequence": 1, "slot": "out", "fields": {"sha256": "sha256:forged", "size": 14}}`,
				[]change{{env + "receipts/0/outputs/0/sha256", "sha256:forged"}, {env + "receipts/0/outputs/0/size", int64(14)}}},
			{`{"envelope_id": "renv-e", "sequence": 2, "slot": "out", "fields": {"size": 14}}`, nil},
			{`{"envelope_id": "absent", "sequence": 1, "slot": "out", "fields": {"size": 14}}`, nil}},
		"drop_receipt_field": {
			{`{"envelope_id": "renv-e", "sequence": 1, "field": "sequence"}`, []change{{env + "receipts/0/sequence", remove{}}}},
			{`{"envelope_id": "renv-e", "sequence": 2, "field": "outputs"}`, nil},
			{`{"envelope_id": "absent", "sequence": 1, "field": "sequence"}`, nil}},
		"drop_envelope": {
			{`"renv-e"`, []change{{"store/envelopes/renv-e", remove{}}}},
			{absentE, nil}},
		"set_owner_pin": {
			{`{"envelope_id":"renv-e","pin":{"principal":"sample","key_id":"SHA256:sample"}}`, []change{{env + "owner_pin", Object{"principal": "sample", "key_id": "SHA256:sample"}}}},
			{`{"envelope_id":"absent","pin":{"principal":"sample","key_id":"SHA256:sample"}}`, nil}},
		"set_store_quarantine": {
			{`{"envelope_id": "renv-e", "code": "INJECTED"}`, []change{{env + "quarantined", "INJECTED"}}},
			{`{"envelope_id": "absent", "code": "INJECTED"}`, nil}},
		"set_job_id": {
			{`{"envelope_id": "renv-e", "attempt_id": "a", "job_id": 5}`, []change{{attA + "job_id", int64(5)}}},
			{`{"envelope_id": "renv-e", "attempt_id": "absent", "job_id": 5}`, nil},
			{`{"envelope_id": "absent", "attempt_id": "a", "job_id": 5}`, nil}},
		"add_qualification": {
			{`{"format": "render-qualify/1", "model": "flux", "signature": {"value": "sig"}}`,
				[]change{{"store/qualifications/" + qualKey, qual}}},
			{`"not a record"`, nil}},
		"misfile_envelope": {
			{`{"from": "renv-e", "to": "renv-f"}`, []change{{"store/envelopes/renv-f", e}}},
			{`{"from": "renv-e", "to": "renv-new"}`, []change{{"store/envelopes/renv-new", e}}},
			{`{"from": "renv-e", "to": "renv-e"}`, nil},
			{`{"from": "absent", "to": "renv-f"}`, nil}},
	}
}

func TestDomains(t *testing.T) {
	sample := sampleDomains(t)
	variants := damageVariants(t, sample)

	// Every member as one function from serialized domains to serialized
	// domains: the expected documents are the sample with exactly the listed
	// members changed, so any other write fails the byte comparison.
	t.Run("damage", func(t *testing.T) {
		for _, member := range DamageMembers() {
			t.Run(member, func(t *testing.T) {
				if len(variants[member]) == 0 {
					t.Fatal("no variant")
				}
				for _, v := range variants[member] {
					arg := mustParse(t, `{"arg": `+v.arg+`}`)["arg"]
					got, err := Inject(sample, member, arg)
					if v.want == nil {
						if !errors.Is(err, ErrDamage) || got != sample {
							t.Fatalf("%s: accepted or changed the domains: %v", v.arg, err)
						}
						continue
					}
					if err != nil {
						t.Fatalf("%s: %v", v.arg, err)
					}
					want := Object{"store": sample.Store.Object(), "witness": sample.Witness.Object()}
					for _, c := range v.want {
						applyChange(t, want, c)
					}
					ws, err := EncodeStore(want["store"].(Object))
					if err != nil {
						t.Fatal(err)
					}
					ww, err := EncodeWitness(want["witness"].(Object))
					if err != nil {
						t.Fatal(err)
					}
					if !bytes.Equal(got.Store.Bytes(), ws.Bytes()) || !bytes.Equal(got.Witness.Bytes(), ww.Bytes()) {
						t.Fatalf("%s: unexpected serialized change", v.arg)
					}
					before, after := byteChange(sample.Store.Bytes(), got.Store.Bytes())
					if before == after {
						before, after = byteChange(sample.Witness.Bytes(), got.Witness.Bytes())
					}
					t.Logf("%s: %.120q -> %.120q", v.arg, before, after)
					if rebuilt, err := Rebuild(got.Store.Bytes(), got.Witness.Bytes()); err != nil || rebuilt != got {
						t.Fatalf("damaged domains do not rebuild: %v", err)
					}
				}
			})
		}
	})

	t.Run("combined", func(t *testing.T) {
		// One event naming several members (vector 59ah) applies them all,
		// atomically: a failing member leaves even the earlier ones undone.
		both := mustParse(t, `{"drop_attempt": {"envelope_id": "renv-e", "attempt_id": "a"},
			"drop_intent": {"envelope_id": "renv-e", "intent_id": "intent-1"}}`)
		got, err := ApplyDamage(sample, both)
		if err != nil {
			t.Fatal(err)
		}
		e, _ := got.Store.Envelope("renv-e")
		if _, ok := e["attempts"].(Object)["a"]; ok || len(e["intents"].(Object)) != 0 {
			t.Fatal("a member was not applied")
		}
		both["drop_witness"] = "absent"
		if got, err := ApplyDamage(sample, both); err == nil || got != sample {
			t.Fatal("partial damage")
		}
		if _, err := ApplyDamage(sample, Object{"unknown": "renv-e"}); !errors.Is(err, ErrDamage) {
			t.Fatal("accepted an unknown member")
		}
		if _, err := ApplyDamage(sample, Object{"drop_witness": int64(1)}); !errors.Is(err, ErrDamage) {
			t.Fatal("accepted a malformed argument")
		}
	})

	t.Run("members", func(t *testing.T) {
		spec := string(read(t, filepath.Join(vectors, "..", "formats.md")))
		restart := regexp.MustCompile("(?m)^\\| `restart` \\| (.+) \\|$").FindStringSubmatch(spec)
		damage := regexp.MustCompile("(?m)^\\| `damage` \\| (.+) \\|$").FindStringSubmatch(spec)
		if len(restart) != 2 || len(damage) != 2 || !strings.Contains(damage[1], "the same injected-damage members as `restart`") {
			t.Fatal("section 14 lost its restart or damage row")
		}
		var listed []string
		for _, m := range regexp.MustCompile("`([a-z_]+)`").FindAllStringSubmatch(restart[1], -1) {
			if m[1] != "restore" {
				listed = append(listed, m[1])
			}
		}
		parsed := slices.Collect(maps.Keys(damageFields))
		parsed = slices.DeleteFunc(parsed, func(k string) bool { return k == "restore?" })
		for i := range parsed {
			parsed[i] = strings.TrimSuffix(parsed[i], "?")
		}
		slices.Sort(listed)
		if len(listed) != 31 || len(slices.Compact(slices.Clone(listed))) != len(listed) {
			t.Fatalf("section 14 lists %d members: %v", len(listed), listed)
		}
		for what, got := range map[string][]string{
			"applied": DamageMembers(), "parsed": parsed, "tested": slices.Collect(maps.Keys(variants)),
		} {
			if got = slices.Sorted(slices.Values(got)); !slices.Equal(got, listed) {
				t.Errorf("%s members %v, section 14 %v", what, got, listed)
			}
		}
	})

	t.Run("schema", func(t *testing.T) {
		// The member names of each domain level are exactly the table's rows.
		spec := string(read(t, filepath.Join(vectors, "..", "formats.md")))
		_, body, _ := strings.Cut(spec, "<!-- durable-fields:begin -->")
		body, _, _ = strings.Cut(body, "<!-- durable-fields:end -->")
		table := map[string][]string{}
		for _, m := range regexp.MustCompile("(?m)^\\| `([^`]+)` \\| (store|witness) \\|").FindAllStringSubmatch(body, -1) {
			parent, name := "", m[1]
			if i := strings.LastIndex(m[1], "."); i >= 0 {
				parent, name = m[1][:i], m[1][i+1:]
			}
			table[m[2]+":"+parent] = append(table[m[2]+":"+parent], name)
		}
		names := func(f fields) []string {
			var out []string
			for k := range f {
				out = append(out, strings.TrimSuffix(k, "?"))
			}
			return out
		}
		for level, f := range map[string]fields{
			"store:": storeFields, "store:envelopes.*": storeEntryFields, "store:envelopes.*.stopped[]": stopFields,
			"store:envelopes.*.release_plans.*": planFields, "store:envelopes.*.attempts.*": attemptFields,
			"store:envelopes.*.attempts.*.outputs.*": fieldsOf(storedOutputMembers),
			"witness:":                               witnessFields, "witness:policy": policyFields, "witness:envelopes.*": witnessEntryFields,
			"witness:envelopes.*.current": summaryFields, "witness:envelopes.*.previous": summaryFields,
			"witness:envelopes.*.pending_release": pendingReleaseFields,
		} {
			want := slices.Sorted(slices.Values(table[level]))
			if got := slices.Sorted(slices.Values(names(f))); !slices.Equal(got, want) {
				t.Errorf("%s: members %v, table %v", level, got, want)
			}
			delete(table, level)
		}
		if len(table) != 0 {
			t.Errorf("table levels without a schema: %v", slices.Sorted(maps.Keys(table)))
		}

		// Closed and canonical: an unknown member, a missing member, a wrong
		// type and non-canonical bytes are refused at every domain level.
		s, w := string(sample.Store.Bytes()), string(sample.Witness.Bytes())
		for _, bad := range []struct{ store, witness string }{
			{strings.Replace(s, `{"audit":`, `{"extra":1,"audit":`, 1), w},
			{strings.Replace(s, `"bucket":`, `"buckets":`, 1), w},
			{strings.Replace(s, `"attempt_id":"a",`, `"attempt_id":"a","extra":1,`, 1), w},
			{strings.Replace(s, `"output_bytes":1,`, ``, 1), w},
			{strings.Replace(s, `"fenced":{}`, `"fenced":[]`, 1), w},
			{s + " ", w},
			{strings.Replace(s, `{"audit":`, `{ "audit":`, 1), w},
			{s, strings.Replace(w, `"committed":true`, `"committed":true,"extra":1`, 1)},
			{s, strings.Replace(w, `"stops":[[1,"STOP_A"]`, `"stops":[{"code":"STOP_A","sequence":1}]`, 1)},
			{s, strings.Replace(w, `"generation":3`, `"generation":"3"`, 1)},
			{s, strings.Replace(w, `"pending_release":null,`, ``, 1)},
		} {
			if bad.store == s && bad.witness == w {
				t.Fatal("missing mutation target")
			}
			if _, err := Rebuild([]byte(bad.store), []byte(bad.witness)); err == nil {
				t.Errorf("accepted %.200s / %.200s", bad.store, bad.witness)
			}
		}
	})

	t.Run("rebuild", func(t *testing.T) {
		s, w := sample.Store.Bytes(), sample.Witness.Bytes()
		d, err := Rebuild(s, w)
		if err != nil || d != sample || !bytes.Equal(d.Store.Bytes(), s) || !bytes.Equal(d.Witness.Bytes(), w) {
			t.Fatalf("rebuild is not byte-exact: %v", err)
		}
		// The domains share no memory with their input or their readers.
		s[0], w[0] = '!', '!'
		e, _ := d.Store.Envelope("renv-e")
		delete(e, "receipts")
		d.Store.Bytes()[0] = '!'
		if d != sample {
			t.Fatal("domains share mutable memory")
		}
		fresh, err := NewDomains(vectorConfig(t))
		if err != nil {
			t.Fatal(err)
		}
		if again, err := Rebuild(fresh.Store.Bytes(), fresh.Witness.Bytes()); err != nil || again != fresh {
			t.Fatalf("fresh domains do not rebuild: %v", err)
		}
		if fresh.Witness.Generation() != 1 || fresh.Witness.Audit() != 0 || len(fresh.Store.EnvelopeIDs()) != 0 {
			t.Fatal("fresh domains are not empty")
		}
		if _, ok := fresh.Witness.LastTime(); ok {
			t.Fatal("fresh domains have a clock floor")
		}
		if floor, ok := sample.Witness.LastTime(); !ok || floor != "2026-12-09T10:00:00Z" {
			t.Fatal("clock floor")
		}
		if !slices.Equal(sample.Store.EnvelopeIDs(), []string{"renv-e", "renv-f"}) ||
			!slices.Equal(sample.Witness.EnvelopeIDs(), []string{"renv-e", "renv-f"}) {
			t.Fatal("envelope ids")
		}
		if entry, ok := sample.Witness.Entry("renv-e"); !ok || entry["current"].(Object)["entry"] != "sha256:entry" {
			t.Fatal("witness entry")
		}
		cfg, err := canonicalObject(fresh.Store.Config())
		if err != nil || fresh.Witness.Policy()["config"] != rbjson.ByteDigest(cfg) {
			t.Fatalf("fresh policy does not witness the configuration: %v", err)
		}
	})

	t.Run("snapshot", func(t *testing.T) {
		snapshots := Snapshots{}
		snapshots.Save("first", sample)
		damaged, err := ApplyDamage(sample, mustParse(t, `{"drop_witness": "renv-e", "drop_store_digest": "renv-f"}`))
		if err != nil {
			t.Fatal(err)
		}
		snapshots.Save("second", damaged)
		// A restore replaces the store only: the witness stays the current one.
		restored, err := snapshots.Restore("first", damaged)
		if err != nil || restored.Store != sample.Store || restored.Witness != damaged.Witness {
			t.Fatalf("restore first: %v", err)
		}
		if restored, err := snapshots.Restore("second", sample); err != nil || restored.Store != damaged.Store || restored.Witness != sample.Witness {
			t.Fatalf("restore second: %v", err)
		}
		if got, err := snapshots.Restore("unknown", damaged); err == nil || got != damaged {
			t.Fatal("restored an unknown snapshot")
		}
	})

	t.Run("harness", func(t *testing.T) {
		// The driver runs the after-event checks, so the broker writes a
		// sample that keeps them.
		testHarness(t, checkedSample(t))
	})
}

func fieldsOf(names string) fields {
	f := fields{}
	for _, name := range strings.Fields(names) {
		f[name] = damageValue
	}
	return f
}

// domainBroker writes the sample domains on its first operation and records
// the domains every operation and startup finds.
type domainBroker struct {
	nullBroker
	f     *Fakes
	write Domains
	seen  *[]Domains
}

func (b *domainBroker) Operator(Object) Reply {
	*b.seen = append(*b.seen, *b.f.Domains)
	if b.write != (Domains{}) {
		*b.f.Domains, b.write = b.write, Domains{}
	}
	return emptyReply("ok")
}

// Complete is an operation like Operator. The sample is written by a
// completion, which may concern any envelope (the witness-freeze check).
func (b *domainBroker) Complete(string) Reply { return b.Operator(nil) }

// Restart refuses with CLOCK_ROLLBACK and writes nothing, which keeps the
// after-event checks on any domains a restart loads.
func (b *domainBroker) Restart() Reply {
	*b.seen = append(*b.seen, *b.f.Domains)
	r := emptyReply("error")
	code := "CLOCK_ROLLBACK"
	r.Code = &code
	return r
}

// testHarness drives snapshot, damage, restart (restore and damage) and
// rebuild through RunBroker and checks the domains the broker finds.
func testHarness(t *testing.T, sample Domains) {
	c := loadCase(t, "01-valid-request", filepath.Join(vectors, "flux-3-1/01-valid-request.json"))
	ok := maps.Clone(c.Answers[0])
	ok["answer"] = "ok"
	event := func(kind, params string) Event {
		return Event{Kind: kind, Now: c.Events[0].Now, Params: mustParse(t, params)}
	}
	operator := event("operator", `{"key_entries": {}}`)
	c.Events = []Event{
		event("snapshot", `{"name": "empty"}`),
		event("complete", `{"op_id": "i1-op1"}`), // writes the sample domains
		event("snapshot", `{"name": "sample"}`),
		event("damage", `{"corrupt": {"envelope_id": "renv-e", "counter": "settled", "delta": 1}}`),
		operator,
		event("restart", `{"restore": "empty", "drop_witness": "renv-f"}`),
		event("restart", `{"restore": "sample"}`),
		event("rebuild", `{}`),
		operator,
		event("restart", `{}`),
	}
	refused := maps.Clone(ok)
	refused["answer"], refused["code"] = "error", "CLOCK_ROLLBACK"
	c.Answers = nil
	for _, e := range c.Events {
		if e.Kind == "restart" || e.Kind == "rebuild" {
			c.Answers = append(c.Answers, refused)
		} else {
			c.Answers = append(c.Answers, ok)
		}
	}
	run := func() ([]Domains, []Object, error) {
		var seen []Domains
		var configs []Object
		write := sample
		err := RunBroker(c, func(config Object, _ []string, f *Fakes) Broker {
			configs = append(configs, config)
			b := &domainBroker{f: f, write: write, seen: &seen}
			write = Domains{}
			return b
		})
		return seen, configs, err
	}
	seen, configs, err := run()
	if err != nil {
		t.Fatal(err)
	}
	fresh, err := NewDomains(c.Config)
	if err != nil {
		t.Fatal(err)
	}
	corrupted, err := Inject(sample, "corrupt", mustParse(t, `{"envelope_id": "renv-e", "counter": "settled", "delta": 1}`))
	if err != nil {
		t.Fatal(err)
	}
	unwitnessed, err := Inject(corrupted, "drop_witness", "renv-f")
	if err != nil {
		t.Fatal(err)
	}
	want := []Domains{
		fresh,                               // first operation
		corrupted,                           // after the damage event
		{fresh.Store, unwitnessed.Witness},  // restore of the empty store with the current witness
		{sample.Store, unwitnessed.Witness}, // restore of the sample store
		{sample.Store, unwitnessed.Witness}, // rebuild: a new process on the same bytes
		{sample.Store, unwitnessed.Witness}, // its first operation
		{sample.Store, unwitnessed.Witness}, // restart without restore or damage
	}
	if len(seen) != len(want) {
		t.Fatalf("broker saw %d operations, want %d", len(seen), len(want))
	}
	for i := range want {
		if seen[i] != want[i] {
			t.Errorf("operation %d found other domains", i)
		}
	}
	if len(configs) != 2 || !maps.EqualFunc(configs[1], sample.Store.Config(), func(a, b any) bool {
		return compareObjects(Object{"v": a}, Object{"v": b}) == nil
	}) {
		t.Fatal("rebuild did not read the configuration from the store")
	}

	// A harness error is never an expected conformance failure.
	for _, bad := range []Event{
		event("restart", `{"restore": "unknown"}`),
		event("damage", `{"drop_envelope": "absent"}`),
	} {
		c.Events[9] = bad
		if _, _, err := run(); !errors.Is(err, ErrHarness) {
			t.Errorf("%s: %v", bad.Kind, err)
		}
	}
}
