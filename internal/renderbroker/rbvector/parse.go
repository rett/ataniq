// Package rbvector drives revision 19 render broker conformance fixtures.
package rbvector

import (
	"fmt"
	"strings"

	"ataniq/internal/renderbroker/rbjson"
)

// Object uses rbjson's lossless wire types. Records under test, provider
// response bodies and injected damage values can deliberately be malformed.
type Object = map[string]any

type Case struct {
	Name, Side, Title string
	Config            Object
	PackDirs          []string
	Events            []Event
	Answers           []Object
	Qargi             []QargiCheck
}

type QargiCheck struct {
	Name            string
	Input, Expected Object
}

type Event struct {
	Kind, Now, SendNow string
	Params             Object // operation arguments only
	Provider           []Step
	CrashPoint         string
}

// Vector metadata has a closed schema, even around opaque protocol inputs.
// A trailing '?' marks a member whose absence differs from a JSON null.
type rule func(any) error
type fields map[string]rule

func (f fields) check(v any) error {
	o, ok := v.(Object)
	if !ok {
		return fmt.Errorf("expected object")
	}
	for k, x := range o {
		r, ok := f[k]
		if !ok {
			r, ok = f[k+"?"]
		}
		if !ok || strings.HasSuffix(k, "?") {
			return fmt.Errorf("unknown member %q", k)
		}
		if err := r(x); err != nil {
			return fmt.Errorf("%s: %w", k, err)
		}
	}
	for k := range f {
		if _, ok := o[k]; !ok && !strings.HasSuffix(k, "?") {
			return fmt.Errorf("missing %s", k)
		}
	}
	return nil
}

func scalar[T any](v any) error {
	if _, ok := v.(T); !ok {
		return fmt.Errorf("expected %T", *new(T))
	}
	return nil
}

func enum(names ...string) rule {
	return func(v any) error {
		for _, name := range names {
			if v == name {
				return nil
			}
		}
		return fmt.Errorf("unknown value %v", v)
	}
}

func array(r rule) rule {
	return func(v any) error {
		a, ok := v.([]any)
		if !ok {
			return fmt.Errorf("expected array")
		}
		for i, x := range a {
			if err := r(x); err != nil {
				return fmt.Errorf("[%d]: %w", i, err)
			}
		}
		return nil
	}
}

func dictionary(r rule) rule {
	return func(v any) error {
		o, ok := v.(Object)
		if !ok {
			return fmt.Errorf("expected dictionary")
		}
		for k, x := range o {
			if err := r(x); err != nil {
				return fmt.Errorf("%s: %w", k, err)
			}
		}
		return nil
	}
}

func nullable(r rule) rule {
	return func(v any) error {
		if v == nil {
			return nil
		}
		return r(v)
	}
}

var (
	str     = scalar[string]
	num     = scalar[int64]
	boolean = scalar[bool]
	record  = scalar[Object]
	terms   = fields{"declared_on": str, "plan_tier": str, "url": str}
	keys    = dictionary(fields{"kind": str, "prepaid": boolean, "auto_top_up": boolean, "terms": terms.check}.check)
	limits  = fields{
		"decision_burst": num, "decisions_per_minute": num, "evidence_bytes_per_envelope": num,
		"future_skew_seconds": num, "history_page": num, "launch_freshness_seconds": num,
		"max_envelope_lifetime_seconds": num, "max_receipts_per_envelope": num,
		"output_bytes_per_envelope": num, "receipt_reserve": num, "trial_max_calls": num, "trial_max_units": num,
	}
	config = fields{"owner_pin": fields{"key_id": str, "principal": str}.check, "version": str,
		"installed_packs": dictionary(str), "key_entries": keys, "limits": limits.check}
	ref           = fields{"id": str, "sha256": str}
	verifierInput = fields{
		"broker_key": fields{"key_id": str, "public": str}.check, "envelope": ref.check,
		"delivered": array(fields{"attempt_id": str, "body_b64": str, "slot": str}.check),
		"journal":   dictionary(fields{"generator_sha256": str, "intent_id": str, "launch_sha256": str, "request_sha256": str}.check),
		"history":   array(record), "stream": array(record),
	}
	verdict = fields{"at_sequence": nullable(num), "code": nullable(str), "head": nullable(num), "send_stop": boolean, "verdict": enum("ok", "stop")}
)

// Parse reads one case. The caller supplies bytes so the core needs no
// filesystem access. Schema errors are independent of conformance failures.
func Parse(wire []byte) (*Case, error) {
	o, err := rbjson.Parse(wire)
	if err != nil {
		return nil, err
	}
	top := fields{"case": str, "side": str, "title": str, "vector": enum("render-broker-vector/19")}
	side, _ := o["side"].(string)
	switch side {
	case "broker":
		top["inputs"] = fields{"broker": config.check, "pack_dirs": array(str), "events": array(record)}.check
		top["expected"] = fields{"answers": array(checkAnswer)}.check
	case "qargi-verifier":
		top["inputs"], top["expected"] = verifierInput.check, verdict.check
	case "qargi-verifier-set":
		top["cases"] = array(fields{"name": str, "inputs": verifierInput.check, "expected": verdict.check}.check)
	case "qargi-gate":
		top["inputs"] = fields{"broker": enum("unreachable")}.check
		top["expected"] = fields{"action": enum("pending"), "fallback_key": boolean, "local_broker": boolean, "retry": enum("exact-retransmission")}.check
	default:
		return nil, fmt.Errorf("unknown vector side %q", side)
	}
	if err := top.check(o); err != nil {
		return nil, err
	}
	c := &Case{Name: o["case"].(string), Title: o["title"].(string), Side: side}
	if side == "qargi-verifier-set" {
		seen := map[string]bool{}
		for _, item := range o["cases"].([]any) {
			x := item.(Object)
			name := x["name"].(string)
			if seen[name] {
				return nil, fmt.Errorf("duplicate verifier check %q", name)
			}
			seen[name] = true
			c.Qargi = append(c.Qargi, QargiCheck{name, x["inputs"].(Object), x["expected"].(Object)})
		}
		if len(c.Qargi) == 0 {
			return nil, fmt.Errorf("empty verifier set")
		}
		return c, nil
	}
	in, want := o["inputs"].(Object), o["expected"].(Object)
	if side != "broker" {
		c.Qargi = []QargiCheck{{c.Name, in, want}}
		return c, nil
	}
	c.Config = in["broker"].(Object)
	for _, p := range in["pack_dirs"].([]any) {
		c.PackDirs = append(c.PackDirs, p.(string))
	}
	for i, item := range in["events"].([]any) {
		e, err := parseEvent(item.(Object))
		if err != nil {
			return nil, fmt.Errorf("events[%d]: %w", i, err)
		}
		c.Events = append(c.Events, e)
	}
	for _, a := range want["answers"].([]any) {
		c.Answers = append(c.Answers, a.(Object))
	}
	if len(c.Events) == 0 || len(c.Events) != len(c.Answers) {
		return nil, fmt.Errorf("%d events, %d answers", len(c.Events), len(c.Answers))
	}
	return c, nil
}

var damageFields = fields{
	"restore?": str, "corrupt?": fields{"envelope_id": str, "counter": str, "delta": num}.check,
	"corrupt_signature?": sequenceDamage, "drop_stop?": sequenceDamage,
	"truncate_receipts?": truncateDamage, "truncate_plan?": truncateDamage,
	"swap_reserved?":           fields{"envelope_id": str, "a": str, "b": str}.check,
	"drop_owner_record?":       fields{"envelope_id": str, "sha256": str}.check,
	"drop_envelope_signature?": str, "drop_witness?": str, "drop_store_digest?": str, "drop_envelope?": str,
	"set_phase?":     fields{"envelope_id": str, "attempt_id": str, "phase": str}.check,
	"reset_attempt?": attemptDamage, "drop_attempt?": attemptDamage,
	"set_index?":            fields{"envelope_id": str, "sha256": str, "sequence": damageValue}.check,
	"duplicate_receipt?":    fields{"envelope_id": str, "from": num, "to": num}.check,
	"change_output?":        fields{"envelope_id": str, "attempt_id": str, "slot": str}.check,
	"set_envelope_cap?":     fields{"envelope_id": str, "aggregate": num}.check,
	"empty_plan?":           fields{"envelope_id": str}.check,
	"set_label?":            fields{"envelope_id": str, "attempt_id": str, "label": str}.check,
	"drop_intent?":          fields{"envelope_id": str, "intent_id": str}.check,
	"set_output?":           checkSetOutput,
	"drop_envelope_field?":  fields{"envelope_id": str, "field": str}.check,
	"set_attempt?":          fields{"envelope_id": str, "attempt_id": str, "fields": attemptPatch}.check,
	"set_receipt_output?":   fields{"envelope_id": str, "sequence": num, "slot": str, "fields": outputMetadataPatch}.check,
	"drop_receipt_field?":   fields{"envelope_id": str, "sequence": num, "field": str}.check,
	"set_store_quarantine?": fields{"envelope_id": str, "code": str}.check,
	"set_job_id?":           fields{"envelope_id": str, "attempt_id": str, "job_id": damageValue}.check,
	"set_owner_pin?":        fields{"envelope_id": str, "pin": fields{"principal": str, "key_id": str}.check}.check,
	"add_qualification?":    record, "misfile_envelope?": fields{"from": str, "to": str}.check,
}

var (
	sequenceDamage = fields{"envelope_id": str, "sequence": num}.check
	truncateDamage = fields{"envelope_id": str, "keep": num}.check
	attemptDamage  = fields{"envelope_id": str, "attempt_id": str}.check
)

// Damage can put a value of the wrong type in a known durable field.
func damageValue(any) error { return nil }

func patchFields(names string) rule {
	f := fields{}
	for _, name := range strings.Fields(names) {
		f[name+"?"] = damageValue
	}
	return f.check
}

var (
	attemptPatch        = patchFields(attemptMembers)
	outputMetadataPatch = patchFields("slot media_type sha256 size")
	storedOutputPatch   = patchFields(storedOutputMembers)
)

func checkSetOutput(v any) error {
	f := fields{"envelope_id": str, "attempt_id": str, "slot": str}
	if o, _ := v.(Object); o["drop"] != nil {
		f["drop"] = boolean
	} else {
		f["fields"] = storedOutputPatch
	}
	return f.check(v)
}

func parseEvent(o Object) (Event, error) {
	e := Event{Params: o}
	e.Kind, _ = o["kind"].(string)
	e.Now, _ = o["now"].(string)
	if !rbjson.ValidTime(e.Now) {
		return e, fmt.Errorf("invalid now")
	}
	f := fields{"kind": str, "now": str}
	switch e.Kind {
	case "register", "qualify", "output", "receipts", "stop", "lookup":
		f["record"] = record
	case "launch", "status":
		f["record"], f["defer?"] = record, boolean
		// Section 14 also permits a status read without a provider script.
		if e.Kind == "launch" {
			f["provider"] = array(record)
			f["send_now?"] = eventTime
		} else {
			f["provider?"] = array(record)
		}
	case "execute":
		f["envelope_id"], f["attempt_id"], f["provider"] = str, str, array(record)
		f["send_now?"] = eventTime
	case "complete":
		f["op_id"], f["provider"] = str, array(record)
	case "import":
		f["envelope_id"], f["receipts"] = str, array(record)
	case "operator":
		if _, ok := o["config"]; ok {
			f["config"] = config.check
		} else {
			f["key_entries"] = keys
		}
	case "snapshot":
		f["name"] = str
	case "restart", "damage":
		for k, v := range damageFields {
			f[k] = v
		}
		if e.Kind == "damage" {
			delete(f, "restore?")
		}
	case "reconcile":
		f["record"], f["crash?"] = record, enum("after-prepare")
	case "release":
		f["record"], f["crash?"] = record, enum("after-prepare", "after-store")
	case "rebuild":
		f["witness_edit?"] = array(witnessEdit)
	default:
		return e, fmt.Errorf("unknown kind %q", e.Kind)
	}
	if e.Kind == "register" || e.Kind == "release" || e.Kind == "reconcile" {
		f["request_check?"] = boolean
	}
	if err := f.check(o); err != nil {
		return e, err
	}
	steps, _ := o["provider"].([]any)
	for i, item := range steps {
		s, err := parseStep(item.(Object))
		if err != nil {
			return e, fmt.Errorf("provider[%d]: %w", i, err)
		}
		if s.At != "" && (e.Kind != "launch" || i != 0) {
			return e, fmt.Errorf("admission crash must be the first launch step")
		}
		e.Provider = append(e.Provider, s)
	}
	e.CrashPoint, _ = o["crash"].(string)
	e.SendNow, _ = o["send_now"].(string)
	for _, key := range []string{"kind", "now", "send_now", "provider", "crash"} {
		delete(o, key)
	}
	return e, nil
}

func witnessEdit(v any) error {
	o, _ := v.(Object)
	f := fields{"path": array(str)}
	if _, drop := o["drop"]; drop {
		f["drop"] = func(v any) error {
			if v != true {
				return fmt.Errorf("expected true")
			}
			return nil
		}
	} else {
		f["value"] = damageValue
	}
	if err := f.check(v); err != nil {
		return err
	}
	if len(o["path"].([]any)) == 0 {
		return fmt.Errorf("empty witness path")
	}
	return nil
}

func eventTime(v any) error {
	ts, ok := v.(string)
	if !ok || !rbjson.ValidTime(ts) {
		return fmt.Errorf("invalid timestamp")
	}
	return nil
}
