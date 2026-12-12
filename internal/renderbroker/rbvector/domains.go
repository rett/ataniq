package rbvector

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"ataniq/internal/renderbroker/rbjson"
)

// The two durable domains of formats.md section 1, held as canonical JSON.
// A Store or Witness value is immutable: it holds exactly the bytes a broker
// would write, so a domain is published whole by assigning a new value, and
// two values are equal exactly when their serialized bytes are equal.
//
// The schema is closed: every member name at every level the durable-field
// table describes is one of the table's names for that domain. The witness
// is the broker's authority and is fully typed. Store values that injected
// damage can reach (section 14) are kept as the bytes the damage left, since
// judging them is the broker's job, never the harness's.
type (
	Store   struct{ document }
	Witness struct {
		document
		edited bool // serialized input supplied by witness_edit
	}
	Domains struct {
		Store   Store
		Witness Witness
	}
)

type document struct{ wire string }

// Bytes returns an independent copy of the serialized domain.
func (d document) Bytes() []byte { return []byte(d.wire) }

// Object decodes a private working copy of the whole domain. The zero value
// holds no domain at all, and decoding it is a programming error.
func (d document) Object() Object {
	o, err := rbjson.Parse([]byte(d.wire))
	if err != nil {
		panic("rbvector: decoding a domain that was never set")
	}
	return o
}

func (d document) member(key string) any { return d.Object()[key] }

func (d document) entry(id string) (Object, bool) {
	o, ok := d.member("envelopes").(Object)[id].(Object)
	return o, ok
}

func (d document) ids() []string { return slices.Sorted(maps.Keys(d.member("envelopes").(Object))) }

// Config is the configuration the store holds.
func (s Store) Config() Object { return s.member("config").(Object) }

// Envelope returns the store entry filed under the slot id. Its own envelope
// id can differ after injected damage (misfile_envelope).
func (s Store) Envelope(id string) (Object, bool) { return s.entry(id) }

// EnvelopeIDs lists the store's slot keys in order.
func (s Store) EnvelopeIDs() []string { return s.ids() }

// Generation is the witnessed instance generation.
func (w Witness) Generation() int64 { return w.member("generation").(int64) }

// LastTime is the clock floor; ok is false while no write has raised it.
func (w Witness) LastTime() (floor string, ok bool) {
	floor, ok = w.member("last_time").(string)
	return floor, ok
}

// Audit is the last job-lookup audit sequence issued.
func (w Witness) Audit() int64 { return w.member("audit").(int64) }

// Policy is the witnessed {config, qualifications}.
func (w Witness) Policy() Object { return w.member("policy").(Object) }

// Entry returns the witness entry of an envelope id.
func (w Witness) Entry(id string) (Object, bool) { return w.entry(id) }

// EnvelopeIDs lists the witnessed envelope ids in order.
func (w Witness) EnvelopeIDs() []string { return w.ids() }

// ParseStore and ParseWitness accept only canonical bytes of a closed-schema
// domain, so a domain read back serializes to exactly the bytes it came from.
func ParseStore(wire []byte) (Store, error) {
	d, err := parseDocument(wire, storeFields)
	if err != nil {
		return Store{}, fmt.Errorf("store: %w", err)
	}
	return Store{d}, nil
}

func ParseWitness(wire []byte) (Witness, error) {
	d, err := parseDocument(wire, witnessFields)
	if err != nil {
		return Witness{}, fmt.Errorf("witness: %w", err)
	}
	if d.member("version") != int64(2) {
		return Witness{}, errors.New("unsupported witness version")
	}
	for id, raw := range d.member("envelopes").(Object) {
		e := raw.(Object)
		if (e["current"] == nil) != (e["owner_pin"] == nil) {
			return Witness{}, fmt.Errorf("envelopes.%s: invalid owner_pin", id)
		}
	}
	return Witness{document: d}, nil
}

// EncodeStore and EncodeWitness serialize a working copy and check it as
// ParseStore and ParseWitness do.
func EncodeStore(o Object) (Store, error) {
	wire, err := canonicalObject(o)
	if err != nil {
		return Store{}, fmt.Errorf("store: %w", err)
	}
	return ParseStore(wire)
}

func EncodeWitness(o Object) (Witness, error) {
	wire, err := canonicalObject(o)
	if err != nil {
		return Witness{}, fmt.Errorf("witness: %w", err)
	}
	return ParseWitness(wire)
}

// NewDomains returns the domains of a broker that has written nothing yet:
// the configuration, no envelope, no qualification, no clock floor and the
// first instance generation.
func NewDomains(config Object) (Domains, error) {
	configWire, err := canonicalObject(config)
	if err != nil {
		return Domains{}, err
	}
	s, err := EncodeStore(Object{
		"config": config, "qualifications": Object{}, "last_time": nil,
		"fenced": Object{}, "audit": []any{}, "envelopes": Object{},
	})
	if err != nil {
		return Domains{}, err
	}
	w, err := EncodeWitness(Object{
		"version": int64(2), "generation": int64(1), "last_time": nil, "audit": int64(0), "envelopes": Object{},
		"policy": Object{"config": rbjson.ByteDigest(configWire), "qualifications": Object{}},
	})
	if err != nil {
		return Domains{}, err
	}
	return Domains{s, w}, nil
}

// Rebuild reads a new process's domains from the two serialized domains and
// nothing else (vector 24h).
func Rebuild(store, witness []byte) (Domains, error) {
	s, err := ParseStore(store)
	if err != nil {
		return Domains{}, err
	}
	w, err := ParseWitness(witness)
	if err != nil {
		return Domains{}, err
	}
	return Domains{s, w}, nil
}

// The loader under test must see the exact edited bytes on subsequent
// restarts too. Ordinary broker writes still go through ParseWitness.
func (d Domains) reload() (Domains, error) {
	if !d.Witness.edited {
		return Rebuild(d.Store.Bytes(), d.Witness.Bytes())
	}
	s, err := ParseStore(d.Store.Bytes())
	return Domains{s, d.Witness}, err
}

func (w Witness) edit(edits []any) (Witness, error) {
	if len(edits) == 0 {
		return w, nil
	}
	o := w.Object()
	for i, raw := range edits {
		edit := raw.(Object)
		path := edit["path"].([]any)
		parent := o
		for _, member := range path[:len(path)-1] {
			parent, _ = parent[member.(string)].(Object)
			if parent == nil {
				return w, fmt.Errorf("witness_edit[%d]: missing object on path %v", i, path)
			}
		}
		key := path[len(path)-1].(string)
		if edit["drop"] == true {
			delete(parent, key)
		} else {
			parent[key] = deepCopy(edit["value"])
		}
	}
	wire, err := canonicalObject(o)
	if err != nil {
		return w, err
	}
	return Witness{document: document{string(wire)}, edited: true}, nil
}

// Snapshots are copies of the store by name. They belong to the vector driver
// and outlive every simulated process. The witness is never copied, so a
// restore can never lift a quarantine or reuse a generation.
type Snapshots map[string]Store

// Save copies the store under name, replacing any earlier copy of that name.
func (s Snapshots) Save(name string, d Domains) { s[name] = d.Store }

// Restore returns d with the named store copy and d's own witness.
func (s Snapshots) Restore(name string, d Domains) (Domains, error) {
	store, ok := s[name]
	if !ok {
		return d, fmt.Errorf("unknown snapshot %q", name)
	}
	d.Store = store
	return d, nil
}

func canonicalObject(o Object) ([]byte, error) {
	wire, err := json.Marshal(o)
	if err != nil {
		return nil, err
	}
	return rbjson.Canonicalize(wire)
}

func parseDocument(wire []byte, schema fields) (document, error) {
	o, err := rbjson.Parse(wire)
	if err != nil {
		return document{}, err
	}
	if err := schema.check(o); err != nil {
		return document{}, err
	}
	canonical, err := rbjson.Canonicalize(wire)
	if err != nil {
		return document{}, err
	}
	if !bytes.Equal(wire, canonical) {
		return document{}, errors.New("not canonical")
	}
	return document{string(wire)}, nil
}

// attemptMembers and storedOutputMembers are the table's
// envelopes.*.attempts.* and envelopes.*.attempts.*.outputs.* rows.
const (
	attemptMembers = `attempt_id intent_id launch_sha256 request packs model slots slot_types
	declared derived reserved called origin body_b64 shape qualification snapshot epoch phase rev
	job_id http_status ready_at result_urls readings evidence_exhausted outputs receipts slots_left
	pub_pending repeat_intent`
	storedOutputMembers = "sha256 media_type size body_b64"
)

// Injected damage can put any value in any attempt member (set_attempt), in
// a reconciliation index (set_index) and in a stored output (set_output), so
// these hold whatever the damage left; an object there keeps its names. A
// refused-pre attempt has no epoch, and pub_pending exists only once a fetch
// has set it.
var attemptFields = func() fields {
	f := fields{}
	for _, name := range strings.Fields(attemptMembers) {
		f[name] = damageValue
	}
	f["epoch?"], f["pub_pending?"] = damageValue, damageValue
	delete(f, "epoch")
	delete(f, "pub_pending")
	f["outputs"] = ifObject(dictionary(ifObject(storedOutputPatch)))
	return f
}()

// ifObject applies r to an object and accepts any other value as damage left it.
func ifObject(r rule) rule {
	return func(v any) error {
		if _, ok := v.(Object); ok {
			return r(v)
		}
		return nil
	}
}

// pair is a two-element [sequence, string] array: a witnessed stop, a plan's
// receipt reference and a plan's release reference.
func pair(v any) error {
	a, ok := v.([]any)
	if !ok || len(a) != 2 {
		return errors.New("expected [sequence, string]")
	}
	if err := num(a[0]); err != nil {
		return err
	}
	return str(a[1])
}

var (
	stopFields = fields{"code": str, "sequence": num, "by": str}
	planFields = fields{"owner_record": str, "attempts": array(record), "release": pair,
		"receipts": array(pair), "digest": str}
	// The digest is the only entry member damage removes (drop_store_digest).
	storeEntryFields = fields{
		"envelope": record, "owner_pin": fields{"principal": str, "key_id": str}.check, "digest?": str,
		"registered_at": str, "receipts": array(record), "counters": counters.check,
		"stopped": array(stopFields.check), "stop_notices": dictionary(num),
		"owner_records": dictionary(record), "reconciles": dictionary(damageValue),
		"release_plans": dictionary(planFields.check), "conflicts": dictionary(num),
		"intents": dictionary(array(str)), "terminal": boolean, "owner_slot_used": boolean,
		"evidence_bytes": num, "output_bytes": num, "bucket": record,
		"attempts": dictionary(attemptFields.check), "quarantined": nullable(str),
		"retired": nullable(fields{"by": str}.check),
	}
	storeFields = fields{
		"config": config.check, "qualifications": dictionary(record), "last_time": nullable(str),
		"fenced": dictionary(str), "audit": array(record), "envelopes": dictionary(storeEntryFields.check),
	}

	summaryFields = fields{
		"digest": str, "head": nullable(fields{"sequence": num, "sha256": str}.check),
		"counters": counters.check, "stops": array(pair), "notices": dictionary(num),
		"plans": dictionary(str), "entry": str, "committed": boolean,
	}
	pendingReleaseFields = fields{"owner_record": str, "plan_digest": str, "final": record, "frozen": record}
	witnessEntryFields   = fields{
		"owner_pin": nullable(fields{"principal": str, "key_id": str}.check),
		"current":   nullable(summaryFields.check), "previous": nullable(summaryFields.check),
		"quarantine": nullable(str), "retired": nullable(str),
		"pending_release": nullable(pendingReleaseFields.check),
	}
	policyFields  = fields{"config": str, "qualifications": dictionary(record)}
	witnessFields = fields{
		"version": num, "generation": num, "last_time": nullable(str), "audit": num, "policy": policyFields.check,
		"envelopes": dictionary(witnessEntryFields.check),
	}
)
