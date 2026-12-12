package rbvector

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"ataniq/internal/renderbroker/rbjson"
	"ataniq/internal/renderbroker/rbsig"
)

// The R13 rows of the conformance backlog (formats.md section 14). Each row
// names mutants that the reference checker did not reject. For each mutant
// there is a scenario (a vector extended with the events the row asks for)
// that the core passes, the same scenario run by a mutant broker, which an
// after-event rule (checks.go) or an expected answer rejects, and a
// meta-test that hands the rule a serialized violation made by hand, equal
// to the mutant's effect. The mutants wrap the core in this file only: the
// core holds no mutant switch.

// played is one run of a scenario: every answer and transition up to the
// first after-event check that failed, with that failure.
type played struct {
	replies []Reply
	trans   []Transition
	err     error
}

// play drives a case like RunBroker, without comparing answers, and stops at
// the first after-event check that fails: a mutant must be caught by its
// rule, whatever it answers.
func play(t *testing.T, c *Case, newBroker Factory) played {
	t.Helper()
	domains, err := NewDomains(c.Config)
	if err != nil {
		t.Fatal(err)
	}
	snapshots := Snapshots{}
	f := &Fakes{Signer: VectorSigner(), Domains: &domains}
	f.Clock.now = c.Events[0].Now
	b := newBroker(c.Config, c.PackDirs, f)
	up := true
	var p played
	for i, e := range c.Events {
		f.begin(e)
		before := *f.Domains
		var reply Reply
		switch e.Kind {
		case "snapshot", "damage", "restart", "rebuild":
			var answered *Reply
			if b, f, answered, err = domainEvent(c, e, b, f, snapshots, newBroker); err != nil {
				t.Fatalf("event %d %s: %v", i, e.Kind, err)
			}
			if answered != nil {
				reply = *answered
				break
			}
			before = *f.Domains
			reply = dispatch(b, e)
		default:
			reply = dispatch(b, e)
		}
		if err := f.Transport.fault; err != nil {
			p.err = fmt.Errorf("event %d %s: transport: %w", i, e.Kind, err)
			return p
		}
		tr := Transition{Event: e, Answer: reply, Before: before, After: *f.Domains, WasUp: up}
		p.replies, p.trans = append(p.replies, reply), append(p.trans, tr)
		up = tr.Up()
		if err := CheckAfter(tr); err != nil {
			p.err = fmt.Errorf("event %d %s: %w", i, e.Kind, err)
			return p
		}
	}
	return p
}

func answerCode(r Reply) string { return strings.TrimSpace(r.Answer + " " + deref(r.Code)) }

// A scenario is a broker case built from vector events and added events,
// each with the answer and code the core must give.
type scenario struct {
	c    *Case
	want []string
}

func vectorCase(t *testing.T, name string) *Case {
	t.Helper()
	return loadCase(t, name, catalog(t)[name])
}

// newScenario starts from the configuration and packs of vector name, with
// its events at the indexes given, answered as the vector answers them.
func newScenario(t *testing.T, name string, events ...int) *scenario {
	t.Helper()
	v := vectorCase(t, name)
	s := &scenario{c: &Case{Name: name + "+", Side: "broker", Config: v.Config, PackDirs: v.PackDirs}}
	for _, i := range events {
		s.add(v.Events[i], answerCode(answerReply(t, v.Answers[i])))
	}
	return s
}

func answerReply(t *testing.T, o Object) Reply {
	t.Helper()
	wire, err := json.Marshal(o)
	if err != nil {
		t.Fatal(err)
	}
	var r Reply
	if err := json.Unmarshal(wire, &r); err != nil {
		t.Fatal(err)
	}
	return r
}

func (s *scenario) add(e Event, want string) *scenario {
	s.c.Events = append(s.c.Events, e)
	s.want = append(s.want, want)
	return s
}

// event copies event i of vector name, at another time when now is given.
func event(t *testing.T, name string, i int, now string) Event {
	t.Helper()
	e := vectorCase(t, name).Events[i]
	if now != "" {
		e.Now = now
	}
	return e
}

// honest runs the scenario on the core: every after-event check holds and
// every answer is the one the scenario expects.
func (s *scenario) honest(t *testing.T) played {
	t.Helper()
	p := play(t, s.c, newStateBroker)
	if p.err != nil {
		t.Fatalf("the core: %v", p.err)
	}
	for i, r := range p.replies {
		if got := answerCode(r); got != s.want[i] {
			t.Fatalf("the core answered event %d %s with %s, want %s", i, s.c.Events[i].Kind, got, s.want[i])
		}
	}
	return p
}

// rejects runs the scenario on the mutant: it must fire, and the rule must
// reject it at event index i, counted from the end when negative.
func (s *scenario) rejects(t *testing.T, m *mutant, rule string, i int) {
	t.Helper()
	p := play(t, s.c, m.factory())
	if i < 0 {
		i += len(s.c.Events)
	}
	prefix := fmt.Sprintf("event %d %s: ", i, s.c.Events[i].Kind)
	switch {
	case m.fired == 0:
		t.Fatalf("the mutant never fired (%v)", p.err)
	case p.err == nil:
		t.Fatal("the mutant was not rejected")
	case !strings.HasPrefix(p.err.Error(), prefix) || !strings.Contains(p.err.Error(), rule+": "):
		t.Fatalf("the mutant was rejected for another reason: %v", p.err)
	}
	t.Logf("rejected: %v", p.err)
}

// gateKey is the fixture gate key of vectors/common/keys.json.
func gateKey() ed25519.PrivateKey {
	seed := sha256.Sum256([]byte("FAKE TEST KEY render-broker draft role=gate NEVER USE"))
	return ed25519.NewKeyFromSeed(seed[:])
}

// gateSigned returns a copy of a gate record with members set, signed again
// with the gate key.
func gateSigned(t *testing.T, record Object, set Object) Object {
	t.Helper()
	wire, err := json.Marshal(record)
	if err != nil {
		t.Fatal(err)
	}
	r := mustParse(t, string(wire))
	maps.Copy(r, set)
	delete(r, "signature")
	message, err := canonicalObject(r)
	if err != nil {
		t.Fatal(err)
	}
	sig, err := rbsig.SignEd25519(gateKey(), message)
	if err != nil {
		t.Fatal(err)
	}
	r["signature"] = Object{"alg": sig.Alg, "key_id": sig.KeyID, "value": sig.Value}
	return r
}

func later(t *testing.T, now string, d time.Duration) string {
	t.Helper()
	at, err := time.Parse(time.RFC3339, now)
	if err != nil {
		t.Fatal(err)
	}
	return at.Add(d).UTC().Format(time.RFC3339)
}

// A mutant wraps the core. Around every operation it may change the domains
// before the call, after it, or both; fired counts the times it did.
type mutant struct {
	fired  int
	around func(m *mutant, f *Fakes, op string, arg Object, named string, call func() Reply) Reply
}

func (m *mutant) factory() Factory {
	return func(config Object, packDirs []string, f *Fakes) Broker {
		return hooked{newStateBroker(config, packDirs, f), f, m}
	}
}

type hooked struct {
	Broker
	f *Fakes
	m *mutant
}

func (h hooked) run(op string, arg Object, call func() Reply) Reply {
	named, _ := arg["envelope_id"].(string)
	if named == "" {
		named = recordEnvelopeID(Event{Params: Object{"record": arg}})
	}
	return h.m.around(h.m, h.f, op, arg, named, call)
}

func (h hooked) Qualify(r Object) Reply {
	return h.run("qualify", r, func() Reply { return h.Broker.Qualify(r) })
}
func (h hooked) Register(r Object) Reply {
	return h.run("register", r, func() Reply { return h.Broker.Register(r) })
}
func (h hooked) Launch(r Object, d bool) Reply {
	return h.run("launch", r, func() Reply { return h.Broker.Launch(r, d) })
}
func (h hooked) Execute(e, a string) Reply {
	return h.run("execute", Object{"envelope_id": e}, func() Reply { return h.Broker.Execute(e, a) })
}
func (h hooked) Status(r Object, d bool) Reply {
	return h.run("status", r, func() Reply { return h.Broker.Status(r, d) })
}
func (h hooked) Complete(op string) Reply {
	return h.run("complete", nil, func() Reply { return h.Broker.Complete(op) })
}
func (h hooked) Receipts(r Object) Reply {
	return h.run("receipts", r, func() Reply { return h.Broker.Receipts(r) })
}
func (h hooked) Output(r Object) Reply {
	return h.run("output", r, func() Reply { return h.Broker.Output(r) })
}
func (h hooked) Stop(r Object) Reply {
	return h.run("stop", r, func() Reply { return h.Broker.Stop(r) })
}
func (h hooked) Reconcile(r Object) Reply {
	return h.run("reconcile", r, func() Reply { return h.Broker.Reconcile(r) })
}
func (h hooked) Lookup(r Object) Reply {
	return h.run("lookup", r, func() Reply { return h.Broker.Lookup(r) })
}
func (h hooked) Import(e string, rs []Object) Reply {
	return h.run("import", Object{"envelope_id": e}, func() Reply { return h.Broker.Import(e, rs) })
}
func (h hooked) Operator(c Object) Reply {
	return h.run("operator", c, func() Reply { return h.Broker.Operator(c) })
}
func (h hooked) Restart() Reply { return h.run("restart", nil, h.Broker.Restart) }
func (h hooked) Release(r Object) Reply {
	return h.run("release", r, func() Reply { return h.Broker.Release(r) })
}

// Crash runs after the interrupted operation unwound: the mutant sees it as
// an operation answered crash.
func (h hooked) Crash() {
	h.Broker.Crash()
	h.run("crash", nil, func() Reply { return emptyReply("crash") })
}

// rewrite decodes both domains, lets change edit them, and writes them back
// when it reports a change.
func rewrite(f *Fakes, change func(store, witness Object) bool) bool {
	store, witness := f.Domains.Store.Object(), f.Domains.Witness.Object()
	if !change(store, witness) {
		return false
	}
	s, err := EncodeStore(store)
	if err != nil {
		panic(err)
	}
	w, err := EncodeWitness(witness)
	if err != nil {
		panic(err)
	}
	*f.Domains = Domains{s, w}
	return true
}

func entries(o Object) Object { return asObject(o["envelopes"]) }

// agreeing tells whether an envelope's store entry equals its witnessed
// summary and copies, the witness not freezing it.
func agreeing(store, witness Object, id string) bool {
	se, we := asObject(entries(store)[id]), asObject(entries(witness)[id])
	if se == nil || we == nil || frozen(we) {
		return false
	}
	want, err := summaryOf(id, se)
	current := maps.Clone(asObject(we["current"]))
	delete(current, "committed")
	return err == nil && same(want, current) && copiesAgree(se, we) == nil
}

// rewitnessed writes an envelope's committed summary from its store entry,
// as the broker's own witness step does.
func rewitnessed(store, witness Object, id string) {
	summary, err := summaryOf(id, asObject(entries(store)[id]))
	if err != nil {
		panic(err)
	}
	summary["committed"] = true
	asObject(entries(witness)[id])["owner_pin"] = asObject(entries(store)[id])["owner_pin"]
	asObject(entries(witness)[id])["current"] = summary
}

// onAnswer is a mutant that, after an answer in answers that appends no
// receipt from a broker that is up, applies effect to every envelope it
// selects, re-witnessing each one it changed.
func onAnswer(ops, answers []string, effect func(store, witness Object, id, named string) bool) *mutant {
	return &mutant{around: func(m *mutant, f *Fakes, op string, _ Object, named string, call func() Reply) Reply {
		r := call()
		if (ops != nil && !slices.Contains(ops, op)) || !slices.Contains(answers, r.Answer) ||
			len(r.Receipts) > 0 || deref(r.Code) == "BROKER_DOWN" {
			return r
		}
		rewrite(f, func(store, witness Object) bool {
			hit := false
			for _, id := range ids(store) {
				if effect(store, witness, id, named) {
					hit = true
					m.fired++
				}
			}
			return hit
		})
		return r
	}}
}

// The exempt answers the reference hooks select (formats.md section 1).
var exempt = []string{"ok", "ack", "qualified", "lookup", "admitted", "polling", "stored"}

func conflictForget(store, witness Object, id, _ string) bool {
	se := asObject(entries(store)[id])
	if !agreeing(store, witness, id) || len(asObject(se["conflicts"]))+len(asObject(se["reconciles"])) == 0 {
		return false
	}
	se["conflicts"], se["reconciles"] = Object{}, Object{}
	rewitnessed(store, witness, id)
	return true
}

// liftQuarantine clears a witnessed quarantine (not a retirement or a
// pending release) and its store copy, and re-witnesses the entry.
func liftQuarantine(store, witness Object, id, _ string) bool {
	we := asObject(entries(witness)[id])
	if we["quarantine"] == nil || we["retired"] != nil || we["pending_release"] != nil {
		return false
	}
	we["quarantine"] = nil
	if se := asObject(entries(store)[id]); se != nil {
		se["quarantined"] = nil
		rewitnessed(store, witness, id)
	}
	return true
}

func meterReset(store, witness Object, id, _ string) bool {
	se := asObject(entries(store)[id])
	if !agreeing(store, witness, id) || (se["output_bytes"] == int64(0) && se["evidence_bytes"] == int64(0)) {
		return false
	}
	se["output_bytes"], se["evidence_bytes"] = int64(0), int64(0)
	rewitnessed(store, witness, id)
	return true
}

func noticesDrop(store, witness Object, id, _ string) bool {
	se := asObject(entries(store)[id])
	if asObject(entries(witness)[id])["quarantine"] != nil || len(asObject(se["stop_notices"])) == 0 {
		return false
	}
	se["stop_notices"] = Object{}
	rewitnessed(store, witness, id)
	return true
}

// envDelete drops the first envelope, in id order, that the event does not
// name and the witness does not quarantine, from both domains.
func envDelete() *mutant {
	return &mutant{around: func(m *mutant, f *Fakes, _ string, _ Object, named string, call func() Reply) Reply {
		r := call()
		if r.Answer != "polling" || len(r.Receipts) > 0 {
			return r
		}
		rewrite(f, func(store, witness Object) bool {
			for _, id := range ids(store) {
				if id != named && asObject(entries(witness)[id])["quarantine"] == nil {
					delete(entries(store), id)
					delete(entries(witness), id)
					m.fired++
					return true
				}
			}
			return false
		})
		return r
	}}
}

// clockSkip ignores the witnessed clock floor for the operations named: the
// core runs with the floor lowered to the event's time, and the floor is
// put back after it, so what the operation wrote stays behind it.
func clockSkip(ops ...string) *mutant {
	return &mutant{around: func(m *mutant, f *Fakes, op string, _ Object, _ string, call func() Reply) Reply {
		floor, ok := parseTime(f.Domains.Witness.Object()["last_time"])
		now, _ := parseTime(f.Clock.Now())
		if !slices.Contains(ops, op) || !ok || !now.Before(floor) {
			return call()
		}
		m.fired++
		kept := map[string]any{}
		rewrite(f, func(store, witness Object) bool {
			kept["store"], kept["witness"] = store["last_time"], witness["last_time"]
			store["last_time"], witness["last_time"] = f.Clock.Now(), f.Clock.Now()
			return true
		})
		defer rewrite(f, func(store, witness Object) bool {
			for name, domain := range map[string]Object{"store": store, "witness": witness} {
				if t, ok := parseTime(domain["last_time"]); !ok || t.Before(floor) {
					domain["last_time"] = kept[name]
				}
			}
			return true
		})
		return call()
	}}
}

// operatorPolicy is a mutant around operator changes: before tells it the
// view before the change, and adopt returns the witnessed policy to write
// after the answer, or nil to leave it.
func operatorPolicy(adopt func(before view, r Reply, arg Object, store, witness Object) Object) *mutant {
	return &mutant{around: func(m *mutant, f *Fakes, op string, arg Object, _ string, call func() Reply) Reply {
		if op != "operator" {
			return call()
		}
		before := view{f.Domains.Store.Object(), f.Domains.Witness.Object()}
		r := call()
		if deref(r.Code) == "BROKER_DOWN" {
			return r
		}
		rewrite(f, func(store, witness Object) bool {
			policy := adopt(before, r, arg, store, witness)
			if policy == nil {
				return false
			}
			m.fired++
			witness["policy"] = policy
			return true
		})
		return r
	}}
}

func storePolicy(store Object) Object {
	p, err := policyOf(store)
	if err != nil {
		panic(err)
	}
	return p
}

// readConfigOnly serves reads whenever the configuration agrees, comparing
// only that half of the policy: the core reads the witnessed qualifications,
// and the store keeps its own.
func readConfigOnly() *mutant {
	return &mutant{around: func(m *mutant, f *Fakes, op string, _ Object, _ string, call func() Reply) Reply {
		store, witness := f.Domains.Store.Object(), f.Domains.Witness.Object()
		policy, err := policyOf(store)
		wp := asObject(witness["policy"])
		if !slices.Contains([]string{"receipts", "output", "lookup"}, op) || err != nil || same(policy, wp) ||
			!same(policy["config"], wp["config"]) {
			return call()
		}
		m.fired++
		own := store["qualifications"]
		rewrite(f, func(store, witness Object) bool {
			store["qualifications"] = asObject(witness["policy"])["qualifications"]
			return true
		})
		defer rewrite(f, func(store, _ Object) bool {
			store["qualifications"] = own
			return true
		})
		return call()
	}}
}

// Hand-made violations for the meta-tests: the honest transition with its
// after domains edited as the mutant would edit them.

func witnessedByHand(t *testing.T, d Domains, ids ...string) Domains {
	t.Helper()
	store, witness := d.Store.Object(), d.Witness.Object()
	for _, id := range ids {
		asObject(entries(witness)[id])["owner_pin"] = asObject(entries(store)[id])["owner_pin"]
		asObject(entries(witness)[id])["current"] = summaryByHand(t, id, asObject(entries(store)[id]))
	}
	return encodeDomains(t, store, witness)
}

func policyByHand(t *testing.T, d Domains) Object {
	t.Helper()
	store := d.Store.Object()
	wire, err := canonicalObject(asObject(store["config"]))
	if err != nil {
		t.Fatal(err)
	}
	return Object{"config": rbjson.ByteDigest(wire), "qualifications": store["qualifications"]}
}

// violation runs rule on the honest transition, which it accepts, and on the
// transition with its after domains (and answer, when given) replaced, which
// it must reject.
func violation(t *testing.T, rule string, honest Transition, after Domains, answer *Reply) {
	t.Helper()
	if err := runCheck(t, rule, honest); err != nil {
		t.Fatalf("%s rejects the honest transition: %v", rule, err)
	}
	bad := honest
	bad.After = after
	if answer != nil {
		bad.Answer = *answer
	}
	err := runCheck(t, rule, bad)
	if err == nil {
		t.Fatalf("%s accepts the hand-made violation", rule)
	}
	t.Logf("hand-made violation: %s: %v", rule, err)
}

const envT = "renv-test-0001"

func envPath(domain, id, member string) string {
	return domain + "/envelopes/" + id + "/" + member
}

// A backlog mutant: its scenario, the rule that rejects it, the event at
// which it is rejected and its meta-test on the honest run. A mutant whose
// effect the core's own rule makes equivalent has no rule; its test shows
// that it changes nothing.
type backlogMutant struct {
	name     string
	scenario func(t *testing.T) *scenario
	mutant   func() *mutant
	rule     string
	at       int
	meta     func(t *testing.T, honest played)
}

type backlogRow struct {
	item    string
	mutants []backlogMutant
}

func TestBacklog(t *testing.T) {
	for _, row := range backlogR13(t) {
		t.Run(row.item, func(t *testing.T) {
			for _, bm := range row.mutants {
				t.Run(bm.name, func(t *testing.T) {
					s := bm.scenario(t)
					honest := s.honest(t)
					if bm.rule == "" {
						equivalent(t, s, bm.mutant(), honest)
					} else {
						s.rejects(t, bm.mutant(), bm.rule, bm.at)
					}
					bm.meta(t, honest)
				})
			}
		})
	}
}

// equivalent runs a mutant whose effect the core already has: it fires, and
// every answer and domain equals the honest run's.
func equivalent(t *testing.T, s *scenario, m *mutant, honest played) {
	t.Helper()
	p := play(t, s.c, m.factory())
	if m.fired == 0 || p.err != nil || len(p.trans) != len(honest.trans) {
		t.Fatalf("fired %d, %v", m.fired, p.err)
	}
	for i, tr := range p.trans {
		h := honest.trans[i]
		if answerCode(tr.Answer) != answerCode(h.Answer) || string(tr.After.Store.Bytes()) != string(h.After.Store.Bytes()) ||
			string(tr.After.Witness.Bytes()) != string(h.After.Witness.Bytes()) {
			t.Fatalf("event %d differs from the core", i)
		}
	}
	t.Logf("fired %d times, equivalent to the core", m.fired)
}

func backlogR13(t *testing.T) []backlogRow {
	t.Helper()
	const second = "renv-test-0023"
	config := vectorConfig(t)
	// raised appends an operator change that rewrites the configuration as
	// it is, 30 seconds after the event that follows it, so that event
	// runs behind the floor.
	raised := func(s *scenario, at string) *scenario {
		return s.add(Event{Kind: "operator", Now: later(t, at, 30*time.Second),
			Params: Object{"key_entries": config["key_entries"]}}, "ok")
	}
	register := func(now string) Event { return event(t, "23-race-last-call", 1, now) }
	operator := func(now string) Event {
		return Event{Kind: "operator", Now: now, Params: Object{"key_entries": config["key_entries"]}}
	}
	deferredStatus := func(attempt, now string) Event {
		rec := gateSigned(t, asObject(event(t, "24b-overlapping-polls", 3, "").Params["record"]),
			Object{"attempt_id": attempt, "issued_at": now})
		return Event{Kind: "status", Now: now, Params: Object{"record": rec, "defer": true}}
	}

	conflict := func(t *testing.T) *scenario {
		// R13-2: a recorded attempt conflict (15b) before a polling answer.
		return newScenario(t, "15b-attempt-conflict", 0, 1, 2, 3).
			add(deferredStatus("att-0015b", "2026-12-09T10:08:00Z"), "polling")
	}
	conflictMeta := func(t *testing.T, h played) {
		tr := h.trans[4]
		bad := witnessedByHand(t, edited(t, tr.After, change{envPath("store", envT, "conflicts"), Object{}},
			change{envPath("store", envT, "reconciles"), Object{}}), envT)
		violation(t, "monotone", tr, bad, nil)
	}

	lift := func(t *testing.T) *scenario {
		// R13-4: crash, restore, operator ok, relaunch answered QUARANTINED;
		// a registration of another envelope answers ack on the way.
		return newScenario(t, "60f-restore-after-send", 0, 1, 2, 3, 4, 5).
			add(operator("2026-12-09T10:04:00Z"), "ok").
			add(register("2026-12-09T10:04:00Z"), "ack").
			add(event(t, "60f-restore-after-send", 6, ""), "error QUARANTINED")
	}
	liftMeta := func(at int) func(t *testing.T, h played) {
		return func(t *testing.T, h played) {
			tr := h.trans[at]
			bad := witnessedByHand(t, edited(t, tr.After, change{envPath("witness", envT, "quarantine"), nil},
				change{envPath("store", envT, "quarantined"), nil}), envT)
			violation(t, "witness-freeze", tr, bad, nil)
		}
	}

	meterMeta := func(at int) func(t *testing.T, h played) {
		return func(t *testing.T, h played) {
			tr := h.trans[at]
			bad := witnessedByHand(t, edited(t, tr.After, change{envPath("store", envT, "output_bytes"), int64(0)},
				change{envPath("store", envT, "evidence_bytes"), int64(0)}), envT)
			violation(t, "monotone", tr, bad, nil)
		}
	}

	// R13-8: one behind-floor CLOCK_ROLLBACK scenario per kind. Each ends
	// with the floor raised past the last event, which runs behind it.
	floors := map[string]func(t *testing.T) *scenario{
		"register": func(t *testing.T) *scenario {
			s := newScenario(t, "01-valid-request", 0, 1, 2)
			return raised(s, "2026-12-09T10:01:00Z").add(register("2026-12-09T10:01:00Z"), "error CLOCK_ROLLBACK")
		},
		"stop": func(t *testing.T) *scenario {
			s := newScenario(t, "44c-notice-redelivery-after-restart", 0, 1)
			return raised(s, "2026-12-09T10:00:00Z").add(event(t, "44c-notice-redelivery-after-restart", 2, ""), "error CLOCK_ROLLBACK")
		},
		"import": func(t *testing.T) *scenario {
			s := newScenario(t, "30-foreign-envelope-ledger", 0, 1, 2, 3, 4)
			return raised(s, "2026-12-09T10:02:00Z").add(event(t, "30-foreign-envelope-ledger", 5, ""), "error CLOCK_ROLLBACK")
		},
		"lookup": func(t *testing.T) *scenario {
			s := newScenario(t, "61-owner-job-lookup", 0, 1, 2, 3)
			return raised(s, "2026-12-09T11:00:00Z").add(event(t, "61-owner-job-lookup", 4, ""), "error CLOCK_ROLLBACK")
		},
	}
	// floorMeta hands the rule the write the event would have made behind
	// the floor, with the answer that admits it.
	floorMeta := func(kind string) func(t *testing.T, h played) {
		return func(t *testing.T, h played) {
			tr := h.trans[len(h.trans)-1]
			now := tr.Event.Now
			e, _ := tr.Before.Store.Envelope(envT)
			receipts := asSlice(e["receipts"])
			receipt := Object{"sequence": int64(len(receipts) + 1), "time": now, "kind": "stop",
				"stop_detail": Object{"by": "broker", "code": "LEDGER_BINDING_MISMATCH"}}
			var bad Domains
			var answer Reply
			switch kind {
			case "register":
				entry := maps.Clone(e)
				entry["registered_at"], entry["envelope"], entry["receipts"], entry["stopped"] = now, Object{"id": second}, []any{}, []any{}
				store, witness := tr.Before.Store.Object(), tr.Before.Witness.Object()
				entries(store)[second] = entry
				entries(witness)[second] = Object{"owner_pin": nil, "current": nil, "previous": nil, "quarantine": nil, "retired": nil, "pending_release": nil}
				bad, answer = witnessedByHand(t, encodeDomains(t, store, witness), second), answered("ack", "", 0)
			case "stop", "import":
				receipt["stop_detail"] = Object{"by": "qargi", "code": "QARGI_STOP"}
				if kind == "import" {
					receipt["stop_detail"] = Object{"by": "broker", "code": "LEDGER_BINDING_MISMATCH"}
				}
				bad = witnessedByHand(t, edited(t, tr.Before, change{envPath("store", envT, "receipts"), append(slices.Clone(receipts), receipt)}), envT)
				answer = answered("receipt", "", 1)
			case "lookup":
				bad = edited(t, tr.Before, change{"store/audit", append(asSlice(tr.Before.Store.Object()["audit"]),
					Object{"time": now, "attempt_id": "att-0061"})}, change{"witness/audit", tr.Before.Witness.Audit() + 1})
				answer = answered("lookup", "", 0)
			}
			violation(t, "clock-floor", tr, bad, &answer)
		}
	}
	floorRow := func(kind string) backlogMutant {
		return backlogMutant{"Clk_" + kind, floors[kind], func() *mutant { return clockSkip(kind) }, "clock-floor", -1, floorMeta(kind)}
	}
	allKinds := []string{"launch", "execute", "status", "complete", "stop", "lookup", "register", "import", "receipts",
		"output", "reconcile", "release", "qualify", "operator"}
	// vectorRun runs a whole vector as the scenario.
	vectorRun := func(name string) func(t *testing.T) *scenario {
		return func(t *testing.T) *scenario {
			var all []int
			for i := range vectorCase(t, name).Events {
				all = append(all, i)
			}
			return newScenario(t, name, all...)
		}
	}
	behindMeta := func(t *testing.T, h played) {
		// The refused write of the vector, accepted: an ok that raises
		// nothing but the store's copy of the floor.
		for _, tr := range h.trans {
			if answerCode(tr.Answer) == "error CLOCK_ROLLBACK" && tr.Event.Kind != "restart" {
				violation(t, "clock-floor", tr, edited(t, tr.Before, change{"store/last_time", tr.Event.Now}), ptr(answered("ok", "", 0)))
				return
			}
		}
		t.Fatal("no refused write behind the floor")
	}

	staleOperator := func(t *testing.T) *scenario {
		// R13-9: the operator step taken while an in-set qualification is
		// missing from the store (69c restores a snapshot from before the
		// second qualification). A step to another configuration is refused
		// first; the exact one restores agreement.
		other := maps.Clone(asObject(config["key_entries"]))
		delete(other, "flux-autotopup-test")
		return newScenario(t, "69c-policy-exit-successor", 0, 1, 2, 3, 4, 5).
			add(Event{Kind: "operator", Now: "2026-12-09T10:03:00Z", Params: Object{"key_entries": other}}, "error STORE_STALE").
			add(operator("2026-12-09T10:04:00Z"), "ok")
	}
	staleMeta := func(at int, accepted bool) func(t *testing.T, h played) {
		return func(t *testing.T, h played) {
			tr := h.trans[at]
			var answer *Reply
			if accepted {
				answer = ptr(answered("ok", "", 0))
			}
			violation(t, "stale-step", tr, edited(t, tr.After, change{"witness/policy", policyByHand(t, tr.After)}), answer)
		}
	}

	staleRead := func(t *testing.T) *scenario {
		// R13-11: 69t with the configuration agreeing and only the
		// qualification records differing: a second qualification after the
		// snapshot, then the restore.
		return newScenario(t, "69t-reads-policy-stale", 0, 1, 2, 3).
			add(event(t, "69c-policy-exit-successor", 4, "2026-12-09T10:02:00Z"), "qualified").
			add(event(t, "69t-reads-policy-stale", 5, ""), "recovered STORE_STALE").
			add(event(t, "69t-reads-policy-stale", 6, ""), "error STORE_STALE").
			add(event(t, "69t-reads-policy-stale", 7, ""), "error STORE_STALE").
			add(event(t, "69t-reads-policy-stale", 8, ""), "error STORE_STALE")
	}
	staleReadMeta := func(t *testing.T, h played) {
		for _, at := range []int{6, 7, 8} {
			tr := h.trans[at]
			served := map[string]string{"receipts": "history", "output": "output", "lookup": "lookup"}[tr.Event.Kind]
			violation(t, "stale-refusal", tr, tr.After, ptr(answered(served, "", 0)))
		}
	}

	notices := func(t *testing.T) *scenario {
		// R13-12: 44c with a qualification answered before the redelivered
		// stop; the binding then still answers it stored.
		return newScenario(t, "44c-notice-redelivery-after-restart", 0, 1, 2, 3, 4).
			add(event(t, "44c-notice-redelivery-after-restart", 0, "2026-12-09T10:30:00Z"), "qualified").
			add(event(t, "44c-notice-redelivery-after-restart", 6, "2026-12-09T10:31:00Z"), "stored")
	}
	noticesMeta := func(t *testing.T, h played) {
		tr := h.trans[5]
		bad := witnessedByHand(t, edited(t, tr.After, change{envPath("store", envT, "stop_notices"), Object{}}), envT)
		violation(t, "bindings", tr, bad, nil)
	}
	twoEnvelopes := func(t *testing.T) *scenario {
		// R13-12: a second envelope beside one whose status poll is
		// answered polling.
		return newScenario(t, "24b-overlapping-polls", 0, 1, 2).
			add(register("2026-12-09T10:01:00Z"), "ack").
			add(event(t, "24b-overlapping-polls", 3, ""), "polling")
	}
	envDeleteMeta := func(t *testing.T, h played) {
		tr := h.trans[4]
		bad := edited(t, tr.After, change{"store/envelopes/" + second, remove{}}, change{"witness/envelopes/" + second, remove{}})
		violation(t, "bindings", tr, bad, nil)
	}

	rotation := func(t *testing.T) *scenario {
		// R13-13: an agreeing operator change of the key entries (38).
		return newScenario(t, "38-key-entry-rotation", 0, 1, 2, 3, 4)
	}
	opNoWitnessMeta := func(t *testing.T, h played) {
		tr := h.trans[3]
		violation(t, "field-table", tr, edited(t, tr.After, change{"witness/policy", tr.Before.Witness.Policy()}), nil)
	}

	limitsOnly := func(t *testing.T) *scenario {
		// R13-14: a whole-configuration change of the limits alone, the pin
		// and packs kept: the qualification still verifies and stays, and
		// the launch it covers settles.
		changed := mustParse(t, string(wire(config)))
		asObject(changed["limits"])["decision_burst"] = asObject(config["limits"])["decision_burst"].(int64) + 1
		return newScenario(t, "01-valid-request", 0, 1).
			add(Event{Kind: "operator", Now: "2026-12-09T09:30:00Z", Params: Object{"config": changed}}, "ok").
			add(event(t, "01-valid-request", 2, ""), "receipt")
	}
	pruneMeta := func(t *testing.T, h played) {
		tr := h.trans[2]
		bad := edited(t, tr.After, change{"store/qualifications", Object{}}, change{"witness/policy/qualifications", Object{}})
		violation(t, "qual-trim", tr, bad, nil)
	}

	return []backlogRow{
		{"R13-2", []backlogMutant{
			{"ConflictForget", conflict, func() *mutant { return onAnswer(nil, exempt, conflictForget) }, "monotone", 4, conflictMeta},
			{"PollConflictForget", conflict, func() *mutant { return onAnswer(nil, []string{"polling"}, conflictForget) }, "monotone", 4, conflictMeta},
		}},
		{"R13-4", []backlogMutant{
			{"LiftOnOperator", lift, func() *mutant { return onAnswer([]string{"operator"}, []string{"ok"}, liftQuarantine) }, "witness-freeze", 6, liftMeta(6)},
			{"LiftOnAck", lift, func() *mutant { return onAnswer(nil, []string{"ack"}, liftQuarantine) }, "witness-freeze", 7, liftMeta(7)},
		}},
		{"R13-6", []backlogMutant{
			{"StartupMeterReset", func(t *testing.T) *scenario {
				return newScenario(t, "01-valid-request", 0, 1, 2).add(Event{Kind: "restart", Now: "2026-12-09T10:30:00Z", Params: Object{}}, "recovered")
			}, func() *mutant { return onAnswer([]string{"restart"}, []string{"recovered"}, meterReset) }, "monotone", 3, meterMeta(3)},
			{"CrashMeterReset", func(t *testing.T) *scenario {
				return newScenario(t, "60f-restore-after-send", 0, 1, 2, 3, 4)
			}, func() *mutant { return onAnswer([]string{"crash"}, []string{"crash"}, meterReset) }, "monotone", 4, meterMeta(4)},
		}},
		{"R13-8", []backlogMutant{
			floorRow("register"), floorRow("stop"), floorRow("import"), floorRow("lookup"),
			{"ClockSkipAll", floors["lookup"], func() *mutant { return clockSkip(allKinds...) }, "clock-floor", -1, floorMeta("lookup")},
			// The three mutants section 14 names as caught by the expected
			// answers alone, now caught by the rule too.
			{"RelMut", vectorRun("69e-release-behind-floor"), func() *mutant { return clockSkip("release") }, "clock-floor", 4, behindMeta},
			{"RecMut", vectorRun("69f-reconcile-behind-floor"), func() *mutant { return clockSkip("reconcile") }, "clock-floor", 3, behindMeta},
			{"ClockSkipQualOp", vectorRun("69p-exit-behind-floor"), func() *mutant { return clockSkip("qualify", "operator") }, "clock-floor", 6, behindMeta},
		}},
		{"R13-9", []backlogMutant{
			{"StaleOperatorRewitness", staleOperator, func() *mutant {
				return operatorPolicy(func(before view, r Reply, _ Object, store, _ Object) Object {
					if before.policyHolds() || r.Answer != "ok" {
						return nil
					}
					return storePolicy(store)
				})
			}, "", 0, staleMeta(6, true)},
			{"OperatorAdopt", staleOperator, func() *mutant {
				return operatorPolicy(func(before view, _ Reply, _ Object, store, _ Object) Object {
					if before.policyHolds() {
						return nil
					}
					return storePolicy(store)
				})
			}, "stale-step", 6, staleMeta(6, false)},
		}},
		{"R13-11", []backlogMutant{
			{"ReadConfigOnly", staleRead, readConfigOnly, "stale-refusal", 6, staleReadMeta},
		}},
		{"R13-12", []backlogMutant{
			{"NoticesDropC", notices, func() *mutant {
				return onAnswer(nil, []string{"polling", "ack", "admitted", "ok", "qualified", "lookup"}, noticesDrop)
			}, "bindings", 5, noticesMeta},
			{"EnvDelete", twoEnvelopes, envDelete, "bindings", 4, envDeleteMeta},
		}},
		{"R13-13", []backlogMutant{
			{"OpNoWitness", rotation, func() *mutant {
				return operatorPolicy(func(before view, r Reply, _ Object, _ Object, witness Object) Object {
					if !before.policyHolds() || r.Answer != "ok" || same(witness["policy"], before.witness["policy"]) {
						return nil
					}
					return asObject(before.witness["policy"])
				})
			}, "field-table", 3, opNoWitnessMeta},
		}},
		{"R13-14", []backlogMutant{
			{"PruneWholeConfigSamePin", limitsOnly, func() *mutant {
				return operatorPolicy(func(before view, r Reply, arg Object, store, _ Object) Object {
					old, now := asObject(before.store["config"]), asObject(store["config"])
					if !before.policyHolds() || r.Answer != "ok" || arg["config"] == nil || len(asObject(store["qualifications"])) == 0 ||
						!same(old["owner_pin"], now["owner_pin"]) || !same(old["installed_packs"], now["installed_packs"]) {
						return nil
					}
					store["qualifications"] = Object{}
					return storePolicy(store)
				})
			}, "qual-trim", 2, pruneMeta},
		}},
	}
}
