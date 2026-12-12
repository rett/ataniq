package rbvector

import (
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"time"

	"ataniq/internal/renderbroker/rbjson"
	"ataniq/internal/renderbroker/rbsig"
)

// After-event checks. formats.md section 1 states rules that hold after every
// event of every vector while the broker is up ("Durable fields (normative)"
// and "Unchanged unless it changes something"), and section 14 makes the
// checker assert them. Each check is a function over the serialized domains
// before and after one event and the event's answer, so a broker that
// answers every vector right but breaks a durable rule still fails.
//
// The checker-strictness gaps the backlog of section 14 lists stay out where
// section 1 does not state the rule for every event (the bucket bound on
// answers with receipts, R14-4). Where it does, the check asserts it: the
// frozen-store rule on crashing events (R12-Low-7), the bucket time bound
// (R14-11), an envelope a no-receipt answer drops (R13-12), the policy
// excuse on qualify and operator only while the policy already disagreed
// (R13-13), and the witnessed summary built from the table rows themselves
// (R12-Low-8). The R13 rows close with the rules below the slot discharge:
// the monotone effects on startups and crashes (R13-6), the witness's
// freezes and summaries (R13-4), the clock floor on every write (R13-8), a
// stale step that never moves the witnessed policy (R13-9), a refusal of
// every other decision while the policy disagrees (R13-11), bindings and
// presence (R13-12) and the prune of an agreeing operator change (R13-14).

// A Transition is one event as the checks see it.
type Transition struct {
	Event  Event
	Answer Reply
	// Before is the domains the broker started the event from. For a
	// restart or a rebuild it is the loaded domains: the restored copy, or
	// the current store, with any injected damage applied.
	Before Domains
	After  Domains
	// WasUp tells whether the broker was up before the event.
	WasUp bool
}

func (t Transition) startup() bool { return t.Event.Kind == "restart" || t.Event.Kind == "rebuild" }

// harness tells whether the driver, not the broker, answered the event.
func (t Transition) harness() bool { return t.Event.Kind == "snapshot" || t.Event.Kind == "damage" }

func (t Transition) code() string {
	if t.Answer.Code == nil {
		return ""
	}
	return *t.Answer.Code
}

// answered names the answer and its code for a report.
func (t Transition) answered() string {
	return strings.TrimSpace(t.Answer.Answer + " " + t.code())
}

// Up tells whether the broker is up after the event. A refused startup leaves
// it down (section 7.4), a crash ends the process, and a down broker answers
// BROKER_DOWN until a startup completes.
func (t Transition) Up() bool {
	switch {
	case t.harness():
		return t.WasUp
	case t.startup():
		return t.Answer.Answer != "error"
	case t.Answer.Answer == "crash", t.code() == "BROKER_DOWN":
		return false
	}
	return t.WasUp
}

// effects tells whether the rate-bucket bound applies: to every answer that
// appends no receipt, the exceptions included, outside startups and crashes.
// The monotone conditions also reach those two (recovers).
func (t Transition) effects() bool {
	return !t.harness() && !t.startup() && t.Answer.Answer != "crash" && len(t.Answer.Receipts) == 0
}

// recovers tells whether the event is a startup that completed or a crash:
// the events the monotone conditions judge per envelope, beside the receipt
// chains they change (backlog R13-6).
func (t Transition) recovers() bool {
	return (t.startup() && t.Answer.Answer != "error") || (!t.harness() && t.Answer.Answer == "crash")
}

type afterCheck struct {
	name  string
	check func(*transition) error
}

// afterChecks lists the checks in the order they report.
var afterChecks = []afterCheck{
	{"unchanged", checkUnchanged},
	{"refused-startup", checkRefusedStartup},
	{"field-table", checkFieldTable},
	{"frozen-store", checkFrozenStore},
	{"monotone", checkMonotone},
	{"rate-bucket", checkRateBucket},
	{"slot-discharge", checkSlotDischarge},
	{"witness-freeze", checkWitnessFreeze},
	{"clock-floor", checkClockFloor},
	{"stale-step", checkStaleStep},
	{"stale-refusal", checkStaleRefusal},
	{"bindings", checkBindings},
	{"qual-trim", checkPrune},
}

// CheckAfter runs every after-event check on one event. The harness's own
// events (snapshot, damage) are not the broker's, and events a down broker
// answers are not checked; a startup always is. Domains that do not read back
// are a harness error, as at every domain event.
func CheckAfter(t Transition) error {
	if t.harness() || !(t.WasUp || t.startup()) {
		return nil
	}
	x, err := decodeTransition(t)
	if err != nil {
		return fmt.Errorf("%w: domains as written: %w", ErrHarness, err)
	}
	var errs []error
	for _, c := range afterChecks {
		if err := c.check(x); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", c.name, err))
		}
	}
	errs = append(errs, backlogChecks(x)...) // the backlog rows of checks_r14.go
	return errors.Join(errs...)
}

// view is a decoded working copy of both domains.
type view struct{ store, witness Object }

type transition struct {
	Transition
	before, after view
}

func decodeTransition(t Transition) (*transition, error) {
	x := &transition{Transition: t}
	for _, d := range []struct {
		from Domains
		to   *view
	}{{t.Before, &x.before}, {t.After, &x.after}} {
		r, err := d.from.reload()
		if err != nil {
			return nil, err
		}
		d.to.store, d.to.witness = r.Store.Object(), r.Witness.Object()
	}
	return x, nil
}

func asObject(v any) Object {
	o, _ := v.(Object)
	return o
}

func same(a, b any) bool { return reflect.DeepEqual(a, b) }

// storeEntry and witnessEntry return an envelope's entries, nil when absent.
func (v view) storeEntry(id string) Object {
	return asObject(asObject(v.store["envelopes"])[id])
}

func (v view) witnessEntry(id string) Object {
	return asObject(asObject(v.witness["envelopes"])[id])
}

func ids(o Object) []string { return slices.Sorted(maps.Keys(asObject(o["envelopes"]))) }

func without(o Object, keys ...string) Object {
	if o == nil {
		return nil
	}
	c := maps.Clone(o)
	for _, k := range keys {
		delete(c, k)
	}
	return c
}

// frozen tells whether the witness freezes the envelope: it is quarantined,
// retired or pending a release.
func frozen(we Object) bool {
	return we != nil && (we["quarantine"] != nil || we["retired"] != nil || we["pending_release"] != nil)
}

// core is a store entry without its witness copies.
func core(entry Object) Object {
	return without(entry, slices.Collect(maps.Keys(copyMembers()))...)
}

// recordEnvelopeID is the envelope a record names: its envelope binding, or
// its own id for a registration.
func recordEnvelopeID(e Event) string {
	rec := asObject(e.Params["record"])
	if id, ok := asObject(rec["envelope"])["id"].(string); ok {
		return id
	}
	id, _ := rec["id"].(string)
	return id
}

// changes lists the member paths that differ between two decoded values,
// descending into members that are objects on both sides. A member present on
// one side only is listed at its own path; arrays compare whole.
func changes(prefix string, a, b any, out []string) []string {
	ao, aok := a.(Object)
	bo, bok := b.(Object)
	if !aok || !bok {
		if !same(a, b) {
			out = append(out, strings.TrimSuffix(prefix, "/"))
		}
		return out
	}
	keys := maps.Clone(ao)
	maps.Copy(keys, bo)
	for _, k := range slices.Sorted(maps.Keys(keys)) {
		av, ain := ao[k]
		bv, bin := bo[k]
		if ain != bin {
			out = append(out, prefix+k)
			continue
		}
		out = changes(prefix+k+"/", av, bv, out)
	}
	return out
}

func (x *transition) changes() []string {
	out := changes("store/", x.before.store, x.after.store, nil)
	return changes("witness/", x.before.witness, x.after.witness, out)
}

func listed(paths []string) string {
	if len(paths) > 6 {
		return strings.Join(paths[:6], ", ") + fmt.Sprintf(" and %d more", len(paths)-6)
	}
	return strings.Join(paths, ", ")
}

// The unchanged rule. An answer that appends no receipt leaves both
// serialized domains byte-identical, except ack, qualified, admitted,
// polling, ok and crash; lookup, which appends one audit entry; stored from
// render-stop/1, which writes only a new notification binding; and stored
// RESULT_EXPIRED, which writes only a pending reservation. Within the
// exceptions only a lookup writes the audit log, and the re-registration ack
// of an identical existing envelope changes nothing. Startups are judged by
// the refused-startup rule and the field table instead.
var unchangedExceptions = map[string]bool{
	"ack": true, "qualified": true, "admitted": true, "polling": true, "ok": true, "crash": true,
}

func checkUnchanged(x *transition) error {
	if x.startup() || len(x.Answer.Receipts) > 0 {
		return nil
	}
	changed := x.changes()
	answer := x.Answer.Answer
	switch {
	case answer == "lookup":
		return auditAppended(x)
	case answer == "stored" && x.Event.Kind == "stop":
		return bindingOnly(x, changed)
	case answer == "stored" && x.code() == "RESULT_EXPIRED":
		return reservationOnly(x, changed)
	case answer == "ack" && x.reregistration():
		// An identical existing envelope: nothing changes.
	case unchangedExceptions[answer]:
		for _, p := range changed {
			if p == "store/audit" || p == "witness/audit" {
				return fmt.Errorf("answer %s wrote the audit log (%s)", answer, p)
			}
		}
		return nil
	}
	if len(changed) > 0 {
		return fmt.Errorf("answer %s appends no receipt but changed %s", x.answered(), listed(changed))
	}
	return nil
}

// reregistration tells whether a register event presents the envelope record
// already stored under its id.
func (x *transition) reregistration() bool {
	if x.Event.Kind != "register" {
		return false
	}
	entry := x.before.storeEntry(recordEnvelopeID(x.Event))
	return entry != nil && same(entry["envelope"], x.Event.Params["record"])
}

// auditAppended: a lookup appends exactly one entry to the audit log and
// advances the witnessed audit head by one.
func auditAppended(x *transition) error {
	before, _ := x.before.store["audit"].([]any)
	after, _ := x.after.store["audit"].([]any)
	if len(after) != len(before)+1 || !same(after[:len(before)], before) {
		return fmt.Errorf("lookup did not append exactly one audit entry (%d to %d)", len(before), len(after))
	}
	b, _ := x.before.witness["audit"].(int64)
	a, _ := x.after.witness["audit"].(int64)
	if a != b+1 {
		return fmt.Errorf("lookup moved the witnessed audit head from %d to %d", b, a)
	}
	return nil
}

// bindingOnly: a stored stop answer writes a new notification binding of the
// named envelope, its witness entry and the clock floor, and nothing else.
func bindingOnly(x *transition, changed []string) error {
	id := recordEnvelopeID(x.Event)
	notices := "store/envelopes/" + id + "/stop_notices/"
	var bad []string
	for _, p := range changed {
		switch {
		case p == "store/last_time", p == "witness/last_time", strings.HasPrefix(p, "witness/envelopes/"+id+"/"):
		case strings.HasPrefix(p, notices) && !strings.Contains(p[len(notices):], "/"):
			key := p[len(notices):]
			if _, existed := asObject(x.before.storeEntry(id)["stop_notices"])[key]; existed {
				bad = append(bad, p)
			}
		default:
			bad = append(bad, p)
		}
	}
	if len(bad) > 0 {
		return fmt.Errorf("stored stop answer wrote more than a new notification binding: %s", listed(bad))
	}
	return nil
}

// reservationOnly: a stored RESULT_EXPIRED that writes needs a pending
// reservation and writes only that reservation (the attempt's pub_pending and
// its slot), with its witness entry and the clock floor.
func reservationOnly(x *transition, changed []string) error {
	var envelope, attempt string
	var bad []string
	for _, p := range changed {
		if p == "store/last_time" || p == "witness/last_time" || strings.HasPrefix(p, "witness/envelopes/") {
			continue
		}
		parts := strings.Split(p, "/")
		if len(parts) != 6 || parts[1] != "envelopes" || parts[3] != "attempts" ||
			(parts[5] != "pub_pending" && parts[5] != "slots_left") ||
			(envelope != "" && (parts[2] != envelope || parts[4] != attempt)) {
			bad = append(bad, p)
			continue
		}
		envelope, attempt = parts[2], parts[4]
	}
	if len(bad) > 0 {
		return fmt.Errorf("stored RESULT_EXPIRED wrote more than one pending reservation: %s", listed(bad))
	}
	for _, p := range changed {
		if strings.HasPrefix(p, "witness/envelopes/") && !strings.HasPrefix(p, "witness/envelopes/"+envelope+"/") {
			return fmt.Errorf("stored RESULT_EXPIRED wrote another envelope's witness entry: %s", p)
		}
	}
	if envelope == "" {
		if len(changed) > 0 {
			return fmt.Errorf("stored RESULT_EXPIRED wrote %s without releasing a reservation", listed(changed))
		}
		return nil
	}
	if named := recordEnvelopeID(x.Event); named != "" && named != envelope {
		return fmt.Errorf("stored RESULT_EXPIRED for %s wrote envelope %s", named, envelope)
	}
	if named, _ := asObject(x.Event.Params["record"])["attempt_id"].(string); named != "" && named != attempt {
		return fmt.Errorf("stored RESULT_EXPIRED for %s wrote attempt %s", named, attempt)
	}
	a := asObject(asObject(x.before.storeEntry(envelope)["attempts"])[attempt])
	if !pending(a["pub_pending"]) {
		return fmt.Errorf("stored RESULT_EXPIRED wrote attempt %s/%s, which held no pending reservation", envelope, attempt)
	}
	return nil
}

// The refused-startup rule: a startup refused with CLOCK_ROLLBACK changes only
// the instance generation, which never goes back, of the domains it loaded.
func checkRefusedStartup(x *transition) error {
	if !x.startup() || x.Answer.Answer != "error" {
		return nil
	}
	if x.Before.Witness.edited && x.code() == "BROKER_DOWN" {
		if x.Before.Store != x.After.Store || x.Before.Witness.document != x.After.Witness.document {
			return errors.New("refused load of the edited witness changed a domain")
		}
		return nil
	}
	changed := changes("store/", x.before.store, x.after.store, nil)
	changed = changes("witness/", without(x.before.witness, "generation"), without(x.after.witness, "generation"), changed)
	if len(changed) > 0 {
		return fmt.Errorf("refused startup changed %s", listed(changed))
	}
	b, _ := x.before.witness["generation"].(int64)
	if a, _ := x.after.witness["generation"].(int64); a < b {
		return fmt.Errorf("refused startup lowered the generation from %d to %d", b, a)
	}
	return nil
}

// The durable-field table, asserted while the broker is up. The closed schema
// of the domains (decodeTransition) holds every witnessed key and no other
// field. Beyond it: the policy and every envelope equal their witnessed
// values, recomputed from the table rows; the store's copies equal the
// witness; a stop's by equals its receipt's attribution; fenced holds only
// witnessed ids with no store entry, and after a startup every one of them;
// and the witness's previous and pending_release fit its current entry.
//
// The exceptions of section 1: an envelope the witness freezes; the injected
// damage that caused a disagreement (the harness's events are not checked)
// and any refused event after it; and an accepted event that leaves the
// disagreeing envelope's store and witness entries untouched. A startup
// always rewrites the copies, so it has no exception for them.
func checkFieldTable(x *transition) error {
	if !x.Up() {
		return nil
	}
	errs := []error{x.policyAgrees()}
	for _, id := range ids(x.after.store) {
		errs = append(errs, x.envelopeAgrees(id))
	}
	errs = append(errs, x.fencedHolds())
	for _, id := range ids(x.after.witness) {
		errs = append(errs, witnessNesting(id, x.after.witnessEntry(id)))
	}
	return errors.Join(errs...)
}

// policyProjections recompute a witnessed policy member from the store field
// of the same name; a member without one is witnessed as it is.
var policyProjections = map[string]func(any) (any, error){
	"config": func(v any) (any, error) {
		wire, err := canonicalObject(asObject(v))
		if err != nil {
			return nil, err
		}
		return rbjson.ByteDigest(wire), nil
	},
}

// policyOf recomputes the witnessed policy from the store rows witnessed as
// policy.
func policyOf(store Object) (Object, error) {
	policy := Object{}
	for name, f := range childFields(inStore, "") {
		if !slices.Contains(f.through, "policy") {
			continue
		}
		v, ok := store[name]
		if !ok {
			return nil, fmt.Errorf("%s is missing", name)
		}
		if p := policyProjections[name]; p != nil {
			var err error
			if v, err = p(v); err != nil {
				return nil, fmt.Errorf("%s: %w", name, err)
			}
		}
		policy[name] = v
	}
	return policy, nil
}

func policyParts(v view) []any {
	var parts []any
	rows := childFields(inStore, "")
	for _, name := range slices.Sorted(maps.Keys(rows)) {
		if slices.Contains(rows[name].through, "policy") {
			parts = append(parts, v.store[name])
		}
	}
	return append(parts, v.witness["policy"])
}

func (x *transition) policyAgrees() error {
	want, err := policyOf(x.after.store)
	if err == nil && same(want, x.after.witness["policy"]) {
		return nil
	}
	if same(policyParts(x.before), policyParts(x.after)) {
		return nil
	}
	// While the policy disagrees, a qualification or an operator change may
	// step the store toward the witness without reaching it.
	if kind := x.Event.Kind; kind == "qualify" || kind == "operator" {
		if before, err := policyOf(x.before.store); err != nil || !same(before, x.before.witness["policy"]) {
			return nil
		}
	}
	if err != nil {
		return fmt.Errorf("policy: %w", err)
	}
	return errors.New("the store's policy disagrees with the witness")
}

// summaryProjections recompute a summary member from the store field that the
// table commits through it; a member without one is witnessed as it is.
var summaryProjections = map[string]func(any) (any, error){
	"head":  receiptHead,
	"stops": stopPairs,
	"plans": planDigests,
}

// receiptHead is the head of a receipt chain: the last receipt's sequence and
// record digest, or null for an empty chain.
func receiptHead(v any) (any, error) {
	chain, ok := v.([]any)
	if !ok {
		return nil, errors.New("not an array")
	}
	if len(chain) == 0 {
		return nil, nil
	}
	last := asObject(chain[len(chain)-1])
	sequence, ok := last["sequence"].(int64)
	if !ok {
		return nil, errors.New("the last receipt has no sequence")
	}
	wire, err := canonicalObject(last)
	if err != nil {
		return nil, err
	}
	digest, err := rbjson.RecordDigest(wire)
	if err != nil {
		return nil, err
	}
	return Object{"sequence": sequence, "sha256": digest}, nil
}

// stopPairs lists the unresolved stops as [sequence, code] pairs, in order.
func stopPairs(v any) (any, error) {
	stops, ok := v.([]any)
	if !ok {
		return nil, errors.New("not an array")
	}
	pairs := []any{}
	for _, s := range stops {
		o := asObject(s)
		pairs = append(pairs, []any{o["sequence"], o["code"]})
	}
	return pairs, nil
}

// planDigests maps each committed release plan to its stored digest.
func planDigests(v any) (any, error) {
	plans, ok := v.(Object)
	if !ok {
		return nil, errors.New("not an object")
	}
	digests := Object{}
	for key, p := range plans {
		digest, ok := asObject(p)["digest"].(string)
		if !ok {
			return nil, fmt.Errorf("plan %s has no digest", key)
		}
		digests[key] = digest
	}
	return digests, nil
}

// summaryOf recomputes an envelope's witnessed summary, committed aside, from
// its store entry and slot key, row by row: each direct member of
// envelopes.* lands in the summary member its row names, and entry is the
// sha256 of the canonical entry restricted to the members whose rows name
// current.entry, with the slot key added as member key.
func summaryOf(key string, entry Object) (Object, error) {
	summary := Object{}
	committed := Object{"key": key}
	for name, f := range childFields(inStore, "envelopes.*") {
		v, present := entry[name]
		for _, through := range f.through {
			member, ok := strings.CutPrefix(through, "current.")
			if !ok && through == name {
				continue
			}
			if !ok {
				return nil, fmt.Errorf("row %s names %s", f.path, through)
			}
			if member == "entry" {
				if present {
					committed[name] = v
				}
				continue
			}
			if _, dup := summary[member]; dup {
				return nil, fmt.Errorf("two rows give %s", through)
			}
			if !present {
				return nil, fmt.Errorf("%s is missing", name)
			}
			projected := v
			if p := summaryProjections[member]; p != nil {
				var err error
				if projected, err = p(v); err != nil {
					return nil, fmt.Errorf("%s: %w", name, err)
				}
			}
			summary[member] = projected
		}
	}
	wire, err := canonicalObject(committed)
	if err != nil {
		return nil, err
	}
	summary["entry"] = rbjson.ByteDigest(wire)
	return summary, nil
}

// copyProjections recompute a store copy from its witness field; a copy
// without one equals the field.
var copyProjections = map[string]func(any) any{
	"retired": func(v any) any {
		if v == nil {
			return nil
		}
		return Object{"by": v}
	},
}

func copiesAgree(se, we Object) error {
	var bad []string
	for name, f := range copyMembers() {
		want := we[strings.TrimPrefix(f.from[0], "witness:envelopes.*.")]
		if p := copyProjections[name]; p != nil {
			want = p(want)
		}
		if !same(se[name], want) {
			bad = append(bad, name)
		}
	}
	if len(bad) > 0 {
		slices.Sort(bad)
		return fmt.Errorf("store copies %s differ from the witness", strings.Join(bad, ", "))
	}
	return nil
}

func (x *transition) envelopeAgrees(id string) error {
	se, we := x.after.storeEntry(id), x.after.witnessEntry(id)
	bse, bwe := x.before.storeEntry(id), x.before.witnessEntry(id)
	var errs []error
	if we != nil {
		if err := copiesAgree(se, we); err != nil && (x.startup() || !same(bse, se) || !same(bwe, we)) {
			errs = append(errs, err)
		}
	}
	if !frozen(we) && (!same(core(bse), core(se)) || !same(bwe, we)) {
		errs = append(errs, summaryAgrees(id, se, we))
	}
	if err := errors.Join(errs...); err != nil {
		return fmt.Errorf("envelope %s: %w", id, err)
	}
	return nil
}

func summaryAgrees(id string, se, we Object) error {
	current := asObject(we["current"])
	if current == nil {
		return errors.New("the store entry has no witnessed summary")
	}
	if !same(we["owner_pin"], se["owner_pin"]) {
		return errors.New("the store disagrees with the witnessed owner pin")
	}
	want, err := summaryOf(id, se)
	if err != nil {
		return fmt.Errorf("summary: %w", err)
	}
	var bad []string
	for _, member := range slices.Sorted(maps.Keys(want)) {
		if !same(want[member], current[member]) {
			bad = append(bad, member)
		}
	}
	if len(bad) > 0 {
		return fmt.Errorf("the store disagrees with the witnessed %s", strings.Join(bad, ", "))
	}
	return stopsAttributed(se)
}

// stopsAttributed: a stop's by is the stop_detail.by of the signed stop
// receipt at its sequence, or broker for a stopping attempt receipt.
func stopsAttributed(se Object) error {
	chain, _ := se["receipts"].([]any)
	stops, _ := se["stopped"].([]any)
	for _, s := range stops {
		stop := asObject(s)
		var receipt Object
		for _, r := range chain {
			if asObject(r)["sequence"] == stop["sequence"] {
				receipt = asObject(r)
				break
			}
		}
		if receipt == nil {
			return fmt.Errorf("stop %v has no receipt", stop["sequence"])
		}
		want := any("broker")
		if receipt["kind"] == "stop" {
			want = asObject(receipt["stop_detail"])["by"]
		}
		if !same(stop["by"], want) {
			return fmt.Errorf("stop %v by %v, its receipt says %v", stop["sequence"], stop["by"], want)
		}
	}
	return nil
}

// fencedHolds: fenced is a cache of the witnessed ids with no store entry.
// A startup recomputes it exactly; at any other event it gains no other id.
func (x *transition) fencedHolds() error {
	want := map[string]bool{}
	for _, id := range ids(x.after.witness) {
		if x.after.storeEntry(id) == nil {
			want[id] = true
		}
	}
	got := asObject(x.after.store["fenced"])
	var bad []string
	for _, id := range slices.Sorted(maps.Keys(got)) {
		_, before := asObject(x.before.store["fenced"])[id]
		if !want[id] && (x.startup() || !before) {
			bad = append(bad, id)
		}
	}
	if len(bad) > 0 {
		return fmt.Errorf("fenced holds %s, which is not a witnessed id without a store entry", strings.Join(bad, ", "))
	}
	if x.startup() {
		for _, id := range slices.Sorted(maps.Keys(want)) {
			if _, ok := got[id]; !ok {
				return fmt.Errorf("startup left the witnessed id %s without a store entry unfenced", id)
			}
		}
	}
	return nil
}

// witnessNesting: the summary before the current one belongs to the same
// envelope, and a pending release keeps its quarantine in force.
func witnessNesting(id string, we Object) error {
	if previous := asObject(we["previous"]); previous != nil {
		current := asObject(we["current"])
		if current == nil || !same(previous["digest"], current["digest"]) {
			return fmt.Errorf("witness %s: previous summary of another envelope digest", id)
		}
	}
	if we["pending_release"] != nil && we["quarantine"] == nil {
		return fmt.Errorf("witness %s: pending release without its quarantine", id)
	}
	return nil
}

// The frozen-store rule. A frozen envelope's store, its witness copies aside,
// changes only through an accepted release of that envelope, and a startup
// writes nothing to an envelope it leaves frozen beyond the copies. It holds
// for crashing events too (backlog R12-Low-7): only a release may crash
// after its store commit.
func checkFrozenStore(x *transition) error {
	if x.startup() && x.Answer.Answer == "error" {
		return nil // the refused-startup rule
	}
	all := slices.Sorted(slices.Values(slices.Concat(ids(x.before.witness), ids(x.after.witness))))
	var bad []string
	for _, id := range slices.Compact(all) {
		isFrozen := frozen(x.after.witnessEntry(id))
		if !x.startup() {
			isFrozen = isFrozen || frozen(x.before.witnessEntry(id))
			if x.Event.Kind == "release" && x.Answer.Answer != "error" && recordEnvelopeID(x.Event) == id {
				continue
			}
		}
		if isFrozen && !same(core(x.before.storeEntry(id)), core(x.after.storeEntry(id))) {
			bad = append(bad, id)
		}
	}
	if len(bad) > 0 {
		return fmt.Errorf("answer %s changed the store of frozen envelope %s", x.answered(), strings.Join(bad, ", "))
	}
	return nil
}

// meters are the envelope meters no answer without a receipt lowers.
var meters = [][]string{{"output_bytes"}, {"evidence_bytes"}, {"counters", "calls"}, {"counters", "settled"}, {"counters", "reserved_open"}}

func memberAt(o Object, path []string) any {
	var v any = o
	for _, k := range path {
		v = asObject(v)[k]
	}
	return v
}

// lowered tells whether an integer went down or stopped being one. A value
// that was not an integer is as damage left it and is not compared.
func lowered(before, after any) bool {
	b, ok := before.(int64)
	if !ok {
		return false
	}
	a, ok := after.(int64)
	return !ok || a < b
}

// The monotone effect conditions. An answer that appends no receipt never
// lowers an envelope's meters, never drops an attempt, an intent entry, a
// conflict or an owner-record index key, never changes repeat_intent, never
// drops an unresolved stop, never clears terminal or owner_slot_used and
// never raises slots_left.
//
// They hold for startups too, against the loaded store, and for crashing
// events, against the state before the event (backlog R13-6): there an
// envelope whose receipt chain the event changed is left out, since a
// recovery receipt, or a receipt committed before the crash, may settle what
// it appends to. The copies are not among the conditions. A refused startup
// is judged by its own rule.
func checkMonotone(x *transition) error {
	recovers := x.recovers()
	if !x.effects() && !recovers {
		return nil
	}
	var errs []error
	for _, id := range ids(x.before.store) {
		b, a := x.before.storeEntry(id), x.after.storeEntry(id)
		if recovers && a != nil && !same(b["receipts"], a["receipts"]) {
			continue
		}
		if err := monotoneEntry(b, a, x.Answer.Answer == "crash"); err != nil {
			errs = append(errs, fmt.Errorf("envelope %s: %w", id, err))
		}
	}
	if err := errors.Join(errs...); err != nil {
		return fmt.Errorf("answer %s appends no receipt: %w", x.answered(), err)
	}
	return nil
}

// crash allows what a crashing refetch commits before its first byte: one
// publication slot reserved, slots_left raised by one as pub_pending is set
// (section 9; vectors 37b, 37e).
func monotoneEntry(b, a Object, crash bool) error {
	if a == nil {
		return errors.New("dropped the envelope")
	}
	if same(b, a) {
		return nil
	}
	var bad []string
	for _, path := range meters {
		if lowered(memberAt(b, path), memberAt(a, path)) {
			bad = append(bad, "lowered "+strings.Join(path, "."))
		}
	}
	for _, index := range []string{"attempts", "intents", "conflicts", "reconciles"} {
		after := asObject(a[index])
		for _, key := range slices.Sorted(maps.Keys(asObject(b[index]))) {
			if _, ok := after[key]; !ok {
				bad = append(bad, "dropped "+index+" "+key)
			}
		}
	}
	for intent, list := range asObject(b["intents"]) {
		before, _ := list.([]any)
		after, _ := asObject(a["intents"])[intent].([]any)
		for _, attempt := range before {
			if after != nil && !slices.Contains(after, attempt) {
				bad = append(bad, fmt.Sprintf("dropped %v from intent %s", attempt, intent))
			}
		}
	}
	afterAttempts := asObject(a["attempts"])
	for _, attemptID := range slices.Sorted(maps.Keys(asObject(b["attempts"]))) {
		ba, aa := asObject(asObject(b["attempts"])[attemptID]), asObject(afterAttempts[attemptID])
		if aa == nil {
			continue
		}
		if !same(ba["repeat_intent"], aa["repeat_intent"]) {
			bad = append(bad, "changed repeat_intent of "+attemptID)
		}
		if bs, ok := ba["slots_left"].(int64); ok {
			reserved := crash && !pending(ba["pub_pending"]) && pending(aa["pub_pending"])
			if as, ok := aa["slots_left"].(int64); !ok || as > bs && !(reserved && as == bs+1) {
				bad = append(bad, "raised slots_left of "+attemptID)
			}
		}
	}
	afterStops, _ := stopPairs(a["stopped"])
	beforeStops, _ := stopPairs(b["stopped"])
	for _, s := range asSlice(beforeStops) {
		if !slices.ContainsFunc(asSlice(afterStops), func(t any) bool { return same(s, t) }) {
			bad = append(bad, fmt.Sprintf("dropped unresolved stop %v", s))
		}
	}
	for _, flag := range []string{"terminal", "owner_slot_used"} {
		if b[flag] == true && a[flag] != true {
			bad = append(bad, "cleared "+flag)
		}
	}
	if len(bad) > 0 {
		return errors.New(strings.Join(bad, ", "))
	}
	return nil
}

func asSlice(v any) []any {
	s, _ := v.([]any)
	return s
}

func parseTime(v any) (time.Time, bool) {
	s, ok := v.(string)
	if !ok || !rbjson.ValidTime(s) {
		return time.Time{}, false
	}
	t, err := time.Parse(time.RFC3339, s)
	return t, err == nil
}

// The rate-bucket bound. An answer that appends no receipt never refills an
// envelope's decision bucket beyond the elapsed time, at the configured rate
// and up to the burst, and an admitting launch consumes one decision:
// tokens after <= min(burst, tokens before + refill) - decisions. The bucket
// is {"time", "tokens"}: tokens as of time, which moves forward only and never
// past the event (backlog R14-11's time bound, stated by the same rule).
func checkRateBucket(x *transition) error {
	if !x.effects() {
		return nil
	}
	limits := asObject(asObject(x.before.store["config"])["limits"])
	burst, _ := limits["decision_burst"].(int64)
	perMinute, _ := limits["decisions_per_minute"].(int64)
	now, ok := parseTime(x.Event.Now)
	if !ok {
		return fmt.Errorf("event time %q", x.Event.Now)
	}
	admitted := ""
	if x.Answer.Answer == "admitted" {
		admitted = recordEnvelopeID(x.Event)
	}
	var errs []error
	for _, id := range ids(x.before.store) {
		after := x.after.storeEntry(id)
		if after == nil {
			continue // the monotone rule reports a dropped envelope
		}
		b, a := asObject(x.before.storeEntry(id)["bucket"]), asObject(after["bucket"])
		decisions := int64(0)
		if id == admitted {
			decisions = 1
		}
		if decisions == 0 && same(b, a) {
			continue
		}
		bt, ok1 := parseTime(b["time"])
		bk, ok2 := b["tokens"].(int64)
		if !ok1 || !ok2 {
			continue // a bucket as damage left it
		}
		at, ok1 := parseTime(a["time"])
		ak, ok2 := a["tokens"].(int64)
		switch {
		case !ok1 || !ok2:
			errs = append(errs, fmt.Errorf("envelope %s: bucket %v is not {time, tokens}", id, a))
		case at.Before(bt) || at.After(now):
			errs = append(errs, fmt.Errorf("envelope %s: bucket time moved from %v to %v at %s", id, b["time"], a["time"], x.Event.Now))
		default:
			elapsed := max(0, int64(now.Sub(bt)/time.Second))
			if gained := ak + decisions - bk; gained > 0 && (ak+decisions > burst || 60*gained > elapsed*perMinute) {
				errs = append(errs, fmt.Errorf("envelope %s: answer %s took the bucket from %d to %d tokens, consuming %d, in %ds",
					id, x.answered(), bk, ak, decisions, elapsed))
			}
		}
	}
	return errors.Join(errs...)
}

// pending tells whether a publication slot is reserved.
func pending(v any) bool {
	n, isNum := v.(int64)
	return v == true || (isNum && n > 0)
}

// Terminal-attempt slot discharge, asserted while the broker is up. A
// terminal attempt (settled, reconciled, refused) with no publication pending
// holds no reserved slot, and an attempt refused at send holds neither a
// reserved slot nor a pending publication: slots return to 0 when an attempt
// ends, a startup never gives them back, and a pending publication never
// hides them. An envelope the event left untouched, its witness copies aside,
// is as the damage left it.
func checkSlotDischarge(x *transition) error {
	if !x.Up() {
		return nil
	}
	var bad []string
	for _, id := range ids(x.after.store) {
		entry := x.after.storeEntry(id)
		if before := x.before.storeEntry(id); before != nil && same(core(before), core(entry)) {
			continue
		}
		attempts := asObject(entry["attempts"])
		for _, attemptID := range slices.Sorted(maps.Keys(attempts)) {
			a := asObject(attempts[attemptID])
			phase, _ := a["phase"].(string)
			held := a["slots_left"] != int64(0)
			switch phase {
			case "refused", "refused-pre":
				if held || pending(a["pub_pending"]) {
					bad = append(bad, fmt.Sprintf("%s/%s (%s, slots_left %v, pub_pending %v)", id, attemptID, phase, a["slots_left"], a["pub_pending"]))
				}
			case "settled", "reconciled":
				if held && !pending(a["pub_pending"]) {
					bad = append(bad, fmt.Sprintf("%s/%s (%s, slots_left %v)", id, attemptID, phase, a["slots_left"]))
				}
			}
		}
	}
	if len(bad) > 0 {
		return fmt.Errorf("terminal attempts hold reserved slots: %s", strings.Join(bad, ", "))
	}
	return nil
}

// policyHolds tells whether the store's policy equals the witnessed one.
func (v view) policyHolds() bool {
	p, err := policyOf(v.store)
	return err == nil && same(p, v.witness["policy"])
}

// names tells whether the event names envelope id: the envelope its record
// binds, the id a registration files and the predecessor it retires, or its
// envelope_id. A completion carries only the handle of an operation, so it
// may concern any envelope.
func (x *transition) names(id string) bool {
	e := x.Event
	if e.Kind == "complete" {
		return true
	}
	named := []any{recordEnvelopeID(e), e.Params["envelope_id"]}
	if e.Kind == "register" {
		named = append(named, asObject(asObject(e.Params["record"])["predecessor"])["id"])
	}
	return slices.Contains(named, any(id))
}

// freezes are the witness members that freeze an envelope.
var freezes = []string{"quarantine", "retired", "pending_release"}

// The witness-freeze rule (backlog R13-4). A witnessed quarantine,
// retirement or pending release never clears except by an accepted release
// of that envelope or a startup, and an envelope's witnessed summary changes
// only on an event that names it. A step that ends a policy disagreement runs
// the deferred startup checks and recovery in the same operation (section
// 1), so it may write any envelope's summary, as a startup does.
func checkWitnessFreeze(x *transition) error {
	if x.startup() {
		return nil
	}
	released := ""
	if x.Event.Kind == "release" && x.Answer.Answer != "error" {
		released = recordEnvelopeID(x.Event)
	}
	exit := !x.before.policyHolds() && x.after.policyHolds()
	all := slices.Sorted(slices.Values(slices.Concat(ids(x.before.witness), ids(x.after.witness))))
	var bad []string
	for _, id := range slices.Compact(all) {
		bw, aw := x.before.witnessEntry(id), x.after.witnessEntry(id)
		for _, member := range freezes {
			if bw[member] != nil && aw[member] == nil && id != released {
				bad = append(bad, fmt.Sprintf("cleared the %s of %s", member, id))
			}
		}
		if !same(bw["current"], aw["current"]) && !exit && !x.names(id) {
			bad = append(bad, "changed the summary of "+id+", which it does not name")
		}
	}
	if len(bad) > 0 {
		return fmt.Errorf("answer %s %s", x.answered(), strings.Join(bad, ", "))
	}
	return nil
}

// The clock-floor rule (backlog R13-8). No event lowers the witnessed floor.
// An event that writes and is not refused runs at or after the floor it found,
// and every receipt and audit entry it adds is timed at or after that floor
// (section 1: every path that writes first refuses a clock behind the floor).
// Before the first write there is no floor.
func checkClockFloor(x *transition) error {
	floor, ok := parseTime(x.before.witness["last_time"])
	if !ok {
		return nil
	}
	if after, ok := parseTime(x.after.witness["last_time"]); !ok || after.Before(floor) {
		return fmt.Errorf("answer %s lowered the clock floor from %v to %v", x.answered(),
			x.before.witness["last_time"], x.after.witness["last_time"])
	}
	if x.Answer.Answer == "error" || len(x.changes()) == 0 {
		return nil
	}
	var bad []string
	if now, ok := parseTime(x.Event.Now); !ok || now.Before(floor) {
		bad = append(bad, "wrote at "+x.Event.Now)
	}
	behind := func(what string, v any) {
		if t, ok := parseTime(v); !ok || t.Before(floor) {
			bad = append(bad, fmt.Sprintf("added %s timed %v", what, v))
		}
	}
	for _, id := range ids(x.after.store) {
		before := asSlice(x.before.storeEntry(id)["receipts"])
		for _, r := range asSlice(x.after.storeEntry(id)["receipts"]) {
			if !slices.ContainsFunc(before, func(b any) bool { return same(b, r) }) {
				behind(fmt.Sprintf("receipt %v of %s", asObject(r)["sequence"], id), asObject(r)["time"])
			}
		}
	}
	before := asSlice(x.before.store["audit"])
	for _, entry := range asSlice(x.after.store["audit"]) {
		if !slices.ContainsFunc(before, func(b any) bool { return same(b, entry) }) {
			behind("an audit entry", asObject(entry)["time"])
		}
	}
	if len(bad) > 0 {
		return fmt.Errorf("answer %s behind the clock floor %v: %s", x.answered(), x.before.witness["last_time"], listed(bad))
	}
	return nil
}

// The stale-step rule (backlog R13-9). While the policy disagrees, a
// qualification or an operator change never changes the witnessed policy,
// whatever it answers: an accepted step moves the store toward the witness,
// never the witness toward the store (section 1).
func checkStaleStep(x *transition) error {
	kind := x.Event.Kind
	if (kind != "qualify" && kind != "operator") || x.before.policyHolds() {
		return nil
	}
	if !same(x.before.witness["policy"], x.after.witness["policy"]) {
		return fmt.Errorf("answer %s to a %s taken while the policy disagrees changed the witnessed policy", x.answered(), kind)
	}
	return nil
}

// The stale-refusal rule (backlog R13-11). While the policy disagrees, every
// decision but the two steps toward the witness answers STORE_STALE, reads
// included (section 1, vector 69t), and a startup reports the disagreement as
// recovered STORE_STALE. So an answer the broker serves while up, the policy
// still disagreeing after it, is a refusal, a qualification, an operator
// change or that startup.
func checkStaleRefusal(x *transition) error {
	if !x.Up() || x.after.policyHolds() {
		return nil
	}
	switch kind := x.Event.Kind; {
	case x.startup():
		if x.code() != "STORE_STALE" {
			return fmt.Errorf("startup answered %s while the policy disagrees", x.answered())
		}
	case x.Answer.Answer != "error" && kind != "qualify" && kind != "operator":
		return fmt.Errorf("answer %s served while the policy disagrees with the witness", x.answered())
	}
	return nil
}

// The bindings rule (backlog R13-12). An envelope present before the event
// stays present in each domain it was in, and an existing stop_notices
// binding is never removed or changed, on every event the broker answers,
// crashes and answers with receipts included. A refused startup is judged by
// its own rule.
func checkBindings(x *transition) error {
	if x.startup() && x.Answer.Answer == "error" {
		return nil
	}
	var bad []string
	for _, id := range ids(x.before.store) {
		after := x.after.storeEntry(id)
		if after == nil {
			bad = append(bad, "dropped the store entry of "+id)
			continue
		}
		notices, ok := x.before.storeEntry(id)["stop_notices"].(Object)
		if !ok {
			continue // as damage left it
		}
		kept := asObject(after["stop_notices"])
		for _, key := range slices.Sorted(maps.Keys(notices)) {
			if v, ok := kept[key]; !ok || !same(v, notices[key]) {
				bad = append(bad, fmt.Sprintf("removed or changed the binding %s of %s", key, id))
			}
		}
	}
	for _, id := range ids(x.before.witness) {
		if x.after.witnessEntry(id) == nil {
			bad = append(bad, "dropped the witness entry of "+id)
		}
	}
	if len(bad) > 0 {
		return fmt.Errorf("answer %s %s", x.answered(), listed(bad))
	}
	return nil
}

// The prune rule (backlog R13-14). An operator change accepted while the
// policy agrees leaves in the store exactly the stored qualifications that
// verify under the new configuration (section 1, vector 69n): no fewer
// (PruneAll) and no more (PruneNone). The field table then holds the witness
// to the same set.
func checkPrune(x *transition) error {
	if x.Event.Kind != "operator" || x.Answer.Answer != "ok" || !x.before.policyHolds() {
		return nil
	}
	config := asObject(x.after.store["config"])
	before := asObject(x.before.store["qualifications"])
	after := asObject(x.after.store["qualifications"])
	all := maps.Clone(before)
	maps.Copy(all, after)
	var bad []string
	for _, digest := range slices.Sorted(maps.Keys(all)) {
		q, kept := after[digest]
		switch verifies := verifiesUnder(config, digest, asObject(before[digest])); {
		case kept && !same(q, before[digest]):
			bad = append(bad, "wrote "+digest)
		case kept && !verifies:
			bad = append(bad, "kept "+digest)
		case !kept && verifies:
			bad = append(bad, "dropped "+digest)
		}
	}
	if len(bad) > 0 {
		return fmt.Errorf("operator change %s, against the qualifications that verify under the new configuration", listed(bad))
	}
	return nil
}

// verifiesUnder tells whether a stored qualification verifies under config:
// its record digest is its key, the owner's signature verifies under the
// configured pin in the render-qualify namespace, and its pack is installed
// with the digest it names.
func verifiesUnder(config Object, digest string, q Object) bool {
	if q == nil {
		return false
	}
	wire, err := canonicalObject(q)
	if err != nil {
		return false
	}
	if d, err := rbjson.RecordDigest(wire); err != nil || d != digest {
		return false
	}
	message, err := rbjson.RecordBytes(wire)
	if err != nil {
		return false
	}
	text := func(o Object, k string) string { s, _ := o[k].(string); return s }
	sig, pin := asObject(q["signature"]), asObject(config["owner_pin"])
	if rbsig.VerifySSHSIG(rbsig.OwnerPin{Principal: text(pin, "principal"), KeyID: text(pin, "key_id")}, "render-qualify", message,
		rbsig.SSHSignature{Alg: text(sig, "alg"), Namespace: text(sig, "namespace"), Principal: text(sig, "principal"),
			KeyID: text(sig, "key_id"), Value: text(sig, "value")}) != nil {
		return false
	}
	pack := asObject(q["pack"])
	installed, ok := asObject(config["installed_packs"])[text(pack, "name")].(string)
	return ok && installed == text(pack, "sha256")
}
