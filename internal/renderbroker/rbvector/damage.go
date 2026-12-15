package rbvector

import (
	"encoding/base64"
	"errors"
	"fmt"
	"maps"
	"slices"

	"ataniq/internal/renderbroker/rbjson"
)

// Injected damage (formats.md section 14). A restart applies its members to
// the store it loads, a restored copy or the current store, and a damage
// event applies them to the running store. drop_witness is the only member
// that acts on the witness.
//
// Each member is a function from the serialized domains to the serialized
// domains. A target that is not present (an envelope id, attempt, receipt,
// record, output, field or release plan) is a harness error, never a silent
// no-op: the vector is then wrong, not the broker.

// ErrDamage marks a damage member that cannot be applied to the domains.
var ErrDamage = errors.New("invalid injected damage")

type damageMember struct {
	name  string
	apply func(store, witness Object, arg any) error
}

// damageMembers lists every member of section 14 in the order the reference
// applies them when one event names several. The order matters only when two
// members touch the same entry, as misfile_envelope and drop_envelope would.
var damageMembers = []damageMember{
	{"corrupt", onEnvelope(corruptCounter)},
	{"corrupt_signature", onReceipt(corruptSignature)},
	{"drop_stop", onEnvelope(dropStop)},
	{"truncate_receipts", onEnvelope(truncateReceipts)},
	{"swap_reserved", onEnvelope(swapReserved)},
	{"drop_owner_record", onEnvelope(func(e, args Object) error { return dropIn(e, args["sha256"].(string), "owner_records") })},
	{"drop_envelope_signature", onEnvelope(func(e, _ Object) error { return dropIn(e, "signature", "envelope") })},
	{"set_phase", onAttempt(func(a, args Object) error { a["phase"] = args["phase"]; return nil })},
	{"reset_attempt", onAttempt(func(a, _ Object) error { a["phase"], a["receipts"] = "admitted", []any{}; return nil })},
	{"set_index", onEnvelope(setIndex)},
	{"duplicate_receipt", onEnvelope(duplicateReceipt)},
	{"truncate_plan", onPlans(truncatePlan)},
	{"change_output", onAttempt(changeOutput)},
	{"set_envelope_cap", onEnvelope(setEnvelopeCap)},
	{"empty_plan", onPlans(emptyPlan)},
	{"set_label", onAttempt(setLabel)},
	{"drop_intent", onEnvelope(func(e, args Object) error { return dropIn(e, args["intent_id"].(string), "intents") })},
	{"set_output", onAttempt(setOutput)},
	{"drop_store_digest", onEnvelope(func(e, _ Object) error { return dropIn(e, "digest") })},
	{"set_owner_pin", onEnvelope(func(e, args Object) error { e["owner_pin"] = args["pin"]; return nil })},
	{"drop_envelope_field", onEnvelope(func(e, args Object) error { return dropIn(e, args["field"].(string), "envelope") })},
	{"drop_attempt", onEnvelope(func(e, args Object) error { return dropIn(e, args["attempt_id"].(string), "attempts") })},
	{"set_attempt", onAttempt(func(a, args Object) error { maps.Copy(a, args["fields"].(Object)); return nil })},
	{"set_receipt_output", onReceipt(setReceiptOutput)},
	{"drop_receipt_field", onReceipt(func(r, args Object) error { return dropIn(r, args["field"].(string)) })},
	{"misfile_envelope", misfileEnvelope},
	{"drop_envelope", func(store, _ Object, arg any) error { return dropIn(store, arg.(string), "envelopes") }},
	{"set_store_quarantine", onEnvelope(func(e, args Object) error { e["quarantined"] = args["code"]; return nil })},
	{"set_job_id", onAttempt(func(a, args Object) error { a["job_id"] = args["job_id"]; return nil })},
	{"add_qualification", addQualification},
	{"drop_witness", func(_, witness Object, arg any) error { return dropIn(witness, arg.(string), "envelopes") }},
}

// DamageMembers lists the injected-damage members in application order.
func DamageMembers() []string {
	names := make([]string, len(damageMembers))
	for i, m := range damageMembers {
		names[i] = m.name
	}
	return names
}

// Inject applies one damage member to the serialized domains. The argument
// is checked as the vector parser checks it.
func Inject(d Domains, member string, arg any) (Domains, error) {
	return ApplyDamage(d, Object{member: arg})
}

// ApplyDamage applies every damage member of a restart or damage event (the
// event's parameters without restore) in damageMembers order. It is atomic:
// on error the domains are returned unchanged. The result must still be a
// closed-schema store and witness.
func ApplyDamage(d Domains, params Object) (Domains, error) {
	if len(params) == 0 {
		return d, nil
	}
	store, witness := d.Store.Object(), d.Witness.Object()
	known := 0
	for _, m := range damageMembers {
		arg, ok := params[m.name]
		if !ok {
			continue
		}
		known++
		// The domains never share a container with the event's parameters.
		arg = deepCopy(arg)
		if err := damageFields[m.name+"?"](arg); err != nil {
			return d, fmt.Errorf("%w: %s: %w", ErrDamage, m.name, err)
		}
		if err := m.apply(store, witness, arg); err != nil {
			return d, fmt.Errorf("%w: %s: %w", ErrDamage, m.name, err)
		}
	}
	if known != len(params) {
		return d, fmt.Errorf("%w: unknown member in %v", ErrDamage, slices.Sorted(maps.Keys(params)))
	}
	s, err := EncodeStore(store)
	if err != nil {
		return d, fmt.Errorf("%w: %w", ErrDamage, err)
	}
	w, err := EncodeWitness(witness)
	if err != nil {
		return d, fmt.Errorf("%w: %w", ErrDamage, err)
	}
	return Domains{s, w}, nil
}

// PlanDigest is a release plan's digest: the sha256 of the canonical plan
// with its digest member null.
func PlanDigest(plan Object) (string, error) {
	p := maps.Clone(plan)
	p["digest"] = nil
	wire, err := canonicalObject(p)
	if err != nil {
		return "", err
	}
	return rbjson.ByteDigest(wire), nil
}

type edit func(target, args Object) error

// objectAt walks o through the keys and requires an object at each step.
func objectAt(o Object, path ...string) (Object, error) {
	for _, key := range path {
		child, ok := o[key].(Object)
		if !ok {
			return nil, fmt.Errorf("%q is not present", key)
		}
		o = child
	}
	return o, nil
}

// dropIn removes key from the object at path below o.
func dropIn(o Object, key string, path ...string) error {
	parent, err := objectAt(o, path...)
	if err != nil {
		return err
	}
	if _, ok := parent[key]; !ok {
		return fmt.Errorf("%q is not present", key)
	}
	delete(parent, key)
	return nil
}

// onEnvelope applies fn to the store entry the argument names: an envelope
// id, or an object with member envelope_id.
func onEnvelope(fn edit) func(store, witness Object, arg any) error {
	return func(store, _ Object, arg any) error {
		args, ok := arg.(Object)
		if !ok {
			args = Object{"envelope_id": arg}
		}
		entry, err := objectAt(store, "envelopes", args["envelope_id"].(string))
		if err != nil {
			return fmt.Errorf("envelope %w", err)
		}
		return fn(entry, args)
	}
}

func onAttempt(fn edit) func(store, witness Object, arg any) error {
	return onEnvelope(func(entry, args Object) error {
		a, err := objectAt(entry, "attempts", args["attempt_id"].(string))
		if err != nil {
			return fmt.Errorf("attempt %w", err)
		}
		return fn(a, args)
	})
}

// receipts returns an entry's receipt chain.
func receipts(entry Object) ([]any, error) {
	items, ok := entry["receipts"].([]any)
	if !ok {
		return nil, errors.New("receipts are not present")
	}
	return items, nil
}

// receiptAt returns the receipt at a 1-based position in the chain, which is
// its sequence in an undamaged chain.
func receiptAt(entry Object, sequence int64) (Object, error) {
	items, err := receipts(entry)
	if err != nil {
		return nil, err
	}
	if sequence < 1 || sequence > int64(len(items)) {
		return nil, fmt.Errorf("receipt %d is not present", sequence)
	}
	r, ok := items[sequence-1].(Object)
	if !ok {
		return nil, fmt.Errorf("receipt %d is not an object", sequence)
	}
	return r, nil
}

func onReceipt(fn edit) func(store, witness Object, arg any) error {
	return onEnvelope(func(entry, args Object) error {
		r, err := receiptAt(entry, args["sequence"].(int64))
		if err != nil {
			return err
		}
		return fn(r, args)
	})
}

// onPlans applies fn to every release plan of the entry. Neither plan member
// names a plan; an entry without one is a harness error.
func onPlans(fn func(plan Object, args Object) error) func(store, witness Object, arg any) error {
	return onEnvelope(func(entry, args Object) error {
		plans, err := objectAt(entry, "release_plans")
		if err != nil {
			return err
		}
		if len(plans) == 0 {
			return errors.New("no release plan is present")
		}
		for _, key := range slices.Sorted(maps.Keys(plans)) {
			plan, err := objectAt(plans, key)
			if err != nil {
				return err
			}
			if err := fn(plan, args); err != nil {
				return fmt.Errorf("plan %s: %w", key, err)
			}
		}
		return nil
	})
}

// corrupt: {envelope_id, counter, delta} adds delta to one meter counter.
func corruptCounter(entry, args Object) error {
	counters, err := objectAt(entry, "counters")
	if err != nil {
		return err
	}
	name := args["counter"].(string)
	n, ok := counters[name].(int64)
	if !ok {
		return fmt.Errorf("counter %q is not present", name)
	}
	counters[name] = n + args["delta"].(int64)
	return nil
}

// corrupt_signature: {envelope_id, sequence} flips the lowest bit of the first
// byte of that receipt's signature value, which stays valid base64.
func corruptSignature(receipt, _ Object) error {
	sig, err := objectAt(receipt, "signature")
	if err != nil {
		return err
	}
	value, ok := sig["value"].(string)
	if !ok {
		return errors.New(`"value" is not present`)
	}
	raw, err := base64.StdEncoding.DecodeString(value)
	if err != nil || len(raw) == 0 {
		return errors.New("signature value is not base64 bytes")
	}
	raw[0] ^= 1
	sig["value"] = base64.StdEncoding.EncodeToString(raw)
	return nil
}

// drop_stop: {envelope_id, sequence} removes the unresolved stop at sequence.
func dropStop(entry, args Object) error {
	stops, ok := entry["stopped"].([]any)
	if !ok {
		return errors.New(`"stopped" is not present`)
	}
	kept := slices.DeleteFunc(slices.Clone(stops), func(v any) bool {
		s, ok := v.(Object)
		return ok && s["sequence"] == args["sequence"]
	})
	if len(kept) == len(stops) {
		return fmt.Errorf("no stop at sequence %d", args["sequence"])
	}
	entry["stopped"] = kept
	return nil
}

// truncate_receipts: {envelope_id, keep} keeps the first keep receipts.
func truncateReceipts(entry, args Object) error {
	items, err := receipts(entry)
	if err != nil {
		return err
	}
	keep := args["keep"].(int64)
	if keep < 0 || keep > int64(len(items)) {
		return fmt.Errorf("keep %d of %d receipts", keep, len(items))
	}
	entry["receipts"] = items[:keep]
	return nil
}

// swap_reserved: {envelope_id, a, b} exchanges two attempts' reservations.
func swapReserved(entry, args Object) error {
	if args["a"] == args["b"] {
		return errors.New("a and b name the same attempt")
	}
	a, err := objectAt(entry, "attempts", args["a"].(string))
	if err != nil {
		return fmt.Errorf("attempt %w", err)
	}
	b, err := objectAt(entry, "attempts", args["b"].(string))
	if err != nil {
		return fmt.Errorf("attempt %w", err)
	}
	a["reserved"], b["reserved"] = b["reserved"], a["reserved"]
	return nil
}

// set_index: {envelope_id, sha256, sequence} files any value as the
// reconciliation index entry of an owner record digest.
func setIndex(entry, args Object) error {
	index, err := objectAt(entry, "reconciles")
	if err != nil {
		return err
	}
	index[args["sha256"].(string)] = args["sequence"]
	return nil
}

// duplicate_receipt: {envelope_id, from, to} overwrites the receipt at
// position to with a copy of the receipt at position from.
func duplicateReceipt(entry, args Object) error {
	source, err := receiptAt(entry, args["from"].(int64))
	if err != nil {
		return err
	}
	to := args["to"].(int64)
	if _, err := receiptAt(entry, to); err != nil {
		return err
	}
	entry["receipts"].([]any)[to-1] = deepCopy(source)
	return nil
}

// truncate_plan: {envelope_id, keep} keeps the first keep receipt references
// of every release plan and leaves each plan's digest as it was.
func truncatePlan(plan, args Object) error {
	items, ok := plan["receipts"].([]any)
	if !ok {
		return errors.New(`"receipts" is not present`)
	}
	keep := args["keep"].(int64)
	if keep < 0 || keep > int64(len(items)) {
		return fmt.Errorf("keep %d of %d receipts", keep, len(items))
	}
	plan["receipts"] = items[:keep]
	return nil
}

// empty_plan: {envelope_id} empties every release plan's receipts and
// attempts and gives it a locally recomputed digest.
func emptyPlan(plan, _ Object) error {
	plan["receipts"], plan["attempts"] = []any{}, []any{}
	digest, err := PlanDigest(plan)
	if err != nil {
		return err
	}
	plan["digest"] = digest
	return nil
}

// changeOutputBody is the stored output body change_output writes: "X".
var changeOutputBody = base64.StdEncoding.EncodeToString([]byte("X"))

// change_output: {envelope_id, attempt_id, slot} replaces a stored output's
// bytes and leaves its digest and size.
func changeOutput(a, args Object) error {
	out, err := objectAt(a, "outputs", args["slot"].(string))
	if err != nil {
		return fmt.Errorf("output %w", err)
	}
	out["body_b64"] = changeOutputBody
	return nil
}

// set_envelope_cap: {envelope_id, aggregate} rewrites the signed envelope's
// aggregate cap in the store.
func setEnvelopeCap(entry, args Object) error {
	caps, err := objectAt(entry, "envelope", "caps")
	if err != nil {
		return err
	}
	caps["aggregate_units"] = args["aggregate"]
	return nil
}

// set_label: {envelope_id, attempt_id, label} rewrites the credential label
// of the attempt's admission snapshot.
func setLabel(a, args Object) error {
	snapshot, err := objectAt(a, "snapshot")
	if err != nil {
		return err
	}
	snapshot["key_label"] = args["label"]
	return nil
}

// set_output: {envelope_id, attempt_id, slot, fields} updates a stored output's
// members, or {..., drop: true} removes the stored output.
func setOutput(a, args Object) error {
	outputs, err := objectAt(a, "outputs")
	if err != nil {
		return err
	}
	slot := args["slot"].(string)
	if drop, ok := args["drop"].(bool); ok {
		if !drop {
			return errors.New("drop is false")
		}
		return dropIn(outputs, slot)
	}
	out, err := objectAt(outputs, slot)
	if err != nil {
		return fmt.Errorf("output %w", err)
	}
	maps.Copy(out, args["fields"].(Object))
	return nil
}

// set_receipt_output: {envelope_id, sequence, slot, fields} updates the
// members of the first output of that receipt filed under slot.
func setReceiptOutput(receipt, args Object) error {
	outputs, ok := receipt["outputs"].([]any)
	if !ok {
		return errors.New(`"outputs" is not present`)
	}
	for _, v := range outputs {
		if out, ok := v.(Object); ok && out["slot"] == args["slot"] {
			maps.Copy(out, args["fields"].(Object))
			return nil
		}
	}
	return fmt.Errorf("receipt output %q is not present", args["slot"])
}

// misfile_envelope: {from, to} files a copy of entry from under slot to,
// replacing any entry there. The source stays where it was.
func misfileEnvelope(store, _ Object, arg any) error {
	args := arg.(Object)
	from, to := args["from"].(string), args["to"].(string)
	if from == to {
		return errors.New("from and to name the same slot")
	}
	envelopes, err := objectAt(store, "envelopes")
	if err != nil {
		return err
	}
	entry, err := objectAt(envelopes, from)
	if err != nil {
		return fmt.Errorf("envelope %w", err)
	}
	envelopes[to] = deepCopy(entry)
	return nil
}

// add_qualification: a record stored under its record digest, as if the
// broker had accepted it.
func addQualification(store, _ Object, arg any) error {
	quals, err := objectAt(store, "qualifications")
	if err != nil {
		return err
	}
	wire, err := canonicalObject(arg.(Object))
	if err != nil {
		return err
	}
	digest, err := rbjson.RecordDigest(wire)
	if err != nil {
		return err
	}
	quals[digest] = arg
	return nil
}

// deepCopy copies a decoded value so two slots never share a container.
func deepCopy(v any) any {
	switch x := v.(type) {
	case Object:
		o := make(Object, len(x))
		for k, y := range x {
			o[k] = deepCopy(y)
		}
		return o
	case []any:
		a := make([]any, len(x))
		for i, y := range x {
			a[i] = deepCopy(y)
		}
		return a
	default:
		return x
	}
}
