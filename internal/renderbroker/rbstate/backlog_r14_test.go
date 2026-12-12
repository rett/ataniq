package rbstate_test

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"ataniq/internal/renderbroker/rbjson"
	"ataniq/internal/renderbroker/rbrecord"
	"ataniq/internal/renderbroker/rbsig"
	"ataniq/internal/renderbroker/rbstate"
	"ataniq/internal/renderbroker/rbvector"
)

// The conformance backlog of formats.md section 14: the R12-Low rows, the
// R14 rows and the review additions (SlotsLeakRestart, SlotsLeakPending,
// EitherPinRelRec, FencedAfterSig). Each mutant the backlog names is shipped
// here as runnable test code (R14-13), never as a switch in the broker:
//
//   - a scenario: a vector, or a vector with events added or moved, run on
//     the rbstate core through rbvector's driver, which compares every answer
//     and runs every after-event check, including those of checks_r14.go;
//   - the mutant: the core wrapped so that, after it answers, the mutant's
//     effect is applied to the durable domains (or to the answer). The driver
//     must reject it, by the after-event check named, or by the expected
//     answers for the mutants only the answers can catch;
//   - a meta-test: the mutant's effect applied by hand to the serialized
//     domains of the scenario's own transition, fed to rbvector.CheckAfter,
//     which must name the check while the unchanged transition passes; for an
//     answer mutant, the expected answer with the mutant's effect applied,
//     which rbvector.Compare must reject.
//
// The package is rbstate_test because rbvector imports rbstate. The adapter
// below repeats the one of rbvector's core tests (core_test.go), which an
// external package cannot reach, over rbvector's exported fakes.

const vectorDir = "../testdata/render-broker/vectors/flux-3-1"

// The core as rbvector sees it: the domains in Fakes.Domains, the fake
// clock, the vector signer and the fake transport of the current event.

type storeDomain struct{ f *rbvector.Fakes }

func (d storeDomain) LoadStore() ([]byte, error) { return d.f.Domains.Store.Bytes(), nil }

func (d storeDomain) SaveStore(wire []byte) error {
	s, err := rbvector.ParseStore(wire)
	if err != nil {
		return err
	}
	d.f.Domains.Store = s
	return nil
}

type witnessDomain struct{ f *rbvector.Fakes }

func (d witnessDomain) LoadWitness() ([]byte, error) { return d.f.Domains.Witness.Bytes(), nil }

func (d witnessDomain) SaveWitness(wire []byte, _ rbstate.Evidence) error {
	w, err := rbvector.ParseWitness(wire)
	if err != nil {
		return err
	}
	d.f.Domains.Witness = w
	return nil
}

type process struct{ f *rbvector.Fakes }

func (p process) Now() string             { return p.f.Clock.Now() }
func (p process) Checkpoint(point string) { p.f.Transport.Checkpoint(point) }

type transport struct{ f *rbvector.Fakes }

func (t transport) Send(r rbstate.Request) (rbstate.Response, error) {
	step, event, err := t.f.Transport.Send(rbvector.Request{Op: r.Op, Method: r.Method, URL: r.URL,
		AuthHeader: r.AuthHeader, ContentType: r.ContentType, Body: r.Body})
	switch {
	case err != nil:
		return rbstate.Response{}, err
	case event == "wall-clock-exceeded":
		return rbstate.Response{}, rbstate.ErrWallClock
	case event == "connection-lost-after-send":
		return rbstate.Response{}, rbstate.ErrConnectionLost
	}
	status, _ := step["status"].(int64)
	resp := rbstate.Response{Status: int(status)}
	if r.Op == "fetch" {
		resp.MediaType, _ = step["media_type"].(string)
		b64, _ := step["body_b64"].(string)
		resp.Body, err = base64.StdEncoding.DecodeString(b64)
		return resp, err
	}
	text, _ := step["body_text"].(string)
	resp.Body = []byte(text)
	return resp, nil
}

func (t transport) SuspendBeforeFetch() bool { return t.f.Transport.SuspendBeforeFetch() }

func wire(o rbvector.Object) []byte {
	b, err := json.Marshal(o)
	if err != nil {
		panic(err)
	}
	return b
}

func decoded(raw json.RawMessage) rbvector.Object {
	if len(raw) == 0 {
		return nil
	}
	o, err := rbjson.Parse(raw)
	if err != nil {
		return rbvector.Object{"unreadable": err.Error()}
	}
	return o
}

func decodedAll(raws []json.RawMessage) []rbvector.Object {
	out := make([]rbvector.Object, 0, len(raws))
	for _, r := range raws {
		out = append(out, decoded(r))
	}
	return out
}

func reply(a rbstate.Answer) rbvector.Reply {
	r := rbvector.Reply{Answer: a.Kind, Handle: a.Handle, EnvelopeState: a.EnvelopeState, NextSequence: a.NextSequence,
		Ack: decoded(a.Ack), Output: decoded(a.Output), Lookup: decoded(a.Lookup), Receipts: decodedAll(a.Receipts),
		Returned: append([]int64{}, a.Returned...)}
	if a.Code != nil {
		code := string(*a.Code)
		r.Code = &code
	}
	if a.History != nil {
		r.History = decodedAll(a.History)
	}
	return r
}

// A call is one broker operation as the driver ran it: the operation and
// its arguments, the domains it started from (for a startup, the domains it
// loaded) and left, and its answer.
type call struct {
	op            string
	args          rbvector.Object
	before, after rbvector.Domains
	reply         rbvector.Reply
}

// A mutation applies a mutant's effect to a call the core answered: it may
// change the domains the call left and its answer.
type mutation func(c *call)

// probe wraps the core: it records every call and applies the mutation, if
// any, after the core answers. A crash is recorded under the operation it
// interrupted, with the answer crash.
type probe struct {
	b      *rbstate.Broker
	f      *rbvector.Fakes
	calls  *[]call
	mutate mutation
	open   call
}

func (p *probe) enter(op string, args rbvector.Object) {
	p.open = call{op: op, args: args, before: *p.f.Domains}
}

func (p *probe) done(a rbstate.Answer) rbvector.Reply { return p.finish(reply(a)) }

func (p *probe) finish(r rbvector.Reply) rbvector.Reply {
	c := p.open
	c.after, c.reply = *p.f.Domains, r
	if p.mutate != nil {
		p.mutate(&c)
		*p.f.Domains = c.after
	}
	*p.calls = append(*p.calls, c)
	return c.reply
}

func (p *probe) Qualify(r rbvector.Object) rbvector.Reply {
	p.enter("qualify", r)
	return p.done(p.b.Qualify(wire(r)))
}

func (p *probe) Register(r rbvector.Object) rbvector.Reply {
	p.enter("register", r)
	return p.done(p.b.Register(wire(r)))
}

func (p *probe) Launch(r rbvector.Object, deferred bool) rbvector.Reply {
	p.enter("launch", r)
	return p.done(p.b.Launch(wire(r), deferred))
}

func (p *probe) Execute(envelopeID, attemptID string) rbvector.Reply {
	p.enter("execute", rbvector.Object{"envelope_id": envelopeID, "attempt_id": attemptID})
	return p.done(p.b.Execute(envelopeID, attemptID))
}

func (p *probe) Status(r rbvector.Object, deferred bool) rbvector.Reply {
	p.enter("status", r)
	return p.done(p.b.Status(wire(r), deferred))
}

func (p *probe) Complete(opID string) rbvector.Reply {
	p.enter("complete", rbvector.Object{"op_id": opID})
	return p.done(p.b.Complete(opID))
}

func (p *probe) Receipts(r rbvector.Object) rbvector.Reply {
	p.enter("receipts", r)
	return p.done(p.b.Receipts(wire(r)))
}

func (p *probe) Output(r rbvector.Object) rbvector.Reply {
	p.enter("output", r)
	return p.done(p.b.Output(wire(r)))
}

func (p *probe) Stop(r rbvector.Object) rbvector.Reply {
	p.enter("stop", r)
	return p.done(p.b.Stop(wire(r)))
}

func (p *probe) Reconcile(r rbvector.Object) rbvector.Reply {
	p.enter("reconcile", r)
	return p.done(p.b.Reconcile(wire(r)))
}

func (p *probe) Lookup(r rbvector.Object) rbvector.Reply {
	p.enter("lookup", r)
	return p.done(p.b.JobLookup(wire(r)))
}

func (p *probe) Import(envelopeID string, receipts []rbvector.Object) rbvector.Reply {
	p.enter("import", rbvector.Object{"envelope_id": envelopeID})
	raws := make([][]byte, 0, len(receipts))
	for _, r := range receipts {
		raws = append(raws, wire(r))
	}
	return p.done(p.b.Import(envelopeID, raws))
}

func (p *probe) Operator(change rbvector.Object) rbvector.Reply {
	p.enter("operator", change)
	return p.done(p.b.Operator(wire(change)))
}

func (p *probe) Restart() rbvector.Reply {
	p.enter("restart", nil)
	return p.done(p.b.Restart())
}

func (p *probe) Release(r rbvector.Object) rbvector.Reply {
	p.enter("release", r)
	return p.done(p.b.Release(wire(r)))
}

func (p *probe) Crash() {
	p.b.Crash()
	p.finish(rbvector.Reply{Answer: "crash", Receipts: []rbvector.Object{}, Returned: []int64{}})
}

// A run is a case driven on the core: the driver's verdict and every call.
type run struct {
	err   error
	calls []call
}

func drive(c *rbvector.Case, mutate mutation) run {
	r := &run{}
	r.err = rbvector.RunBroker(c, func(_ rbvector.Object, dirs []string, f *rbvector.Fakes) rbvector.Broker {
		packs := map[string]fs.FS{}
		for _, dir := range dirs {
			packs[dir] = os.DirFS(filepath.Join(vectorDir, dir))
		}
		b := rbstate.New(rbstate.Deps{Store: storeDomain{f}, Witness: witnessDomain{f}, Clock: process{f},
			Monotonic: func() time.Time { return time.Unix(0, 0) },
			Signer:    f.Signer, Boundary: process{f}, Packs: packs, Transport: transport{f}})
		return &probe{b: b, f: f, calls: &r.calls, mutate: mutate}
	})
	return *r
}

// callIndex is the call that answered event i: the driver answers snapshot
// and damage events itself.
func callIndex(c *rbvector.Case, i int) int {
	k := 0
	for _, e := range c.Events[:i] {
		if e.Kind != "snapshot" && e.Kind != "damage" {
			k++
		}
	}
	return k
}

// eventIndex is the event call k answered.
func eventIndex(c *rbvector.Case, k int) int {
	for i := range c.Events {
		if c.Events[i].Kind != "snapshot" && c.Events[i].Kind != "damage" && callIndex(c, i) == k {
			return i
		}
	}
	return -1
}

func vector(t *testing.T, name string) *rbvector.Case {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(vectorDir, name+".json"))
	if err != nil {
		t.Fatal(err)
	}
	c, err := rbvector.Parse(data)
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return c
}

// insert adds an event and its expected answer before event i.
func insert(c *rbvector.Case, i int, e rbvector.Event, answer rbvector.Object) {
	c.Events = slices.Insert(c.Events, i, e)
	c.Answers = slices.Insert(c.Answers, i, answer)
}

// truncate keeps the first n events.
func truncate(c *rbvector.Case, n int) {
	c.Events, c.Answers = c.Events[:n], c.Answers[:n]
}

func clone(o rbvector.Object) rbvector.Object {
	c, err := rbjson.Parse(wire(o))
	if err != nil {
		panic(err)
	}
	return c
}

// unsigned is an answer without a receipt: an unsigned error, or ok.
func unsigned(answer string, code any) rbvector.Object {
	return rbvector.Object{"ack": nil, "answer": answer, "code": code, "envelope_state": nil, "handle": nil,
		"history": nil, "lookup": nil, "next_sequence": nil, "outbound": []any{}, "output": nil,
		"receipts": []any{}, "returned": []any{}}
}

// answerOf is the expected answer of a reply when nothing was sent.
func answerOf(r rbvector.Reply) rbvector.Object {
	b, err := json.Marshal(struct {
		rbvector.Reply
		Outbound []rbvector.Outbound `json:"outbound"`
	}{r, []rbvector.Outbound{}})
	if err != nil {
		panic(err)
	}
	o, err := rbjson.Parse(b)
	if err != nil {
		panic(err)
	}
	return o
}

func code(r rbvector.Reply) string {
	if r.Code == nil {
		return ""
	}
	return *r.Code
}

func answered(r rbvector.Reply) string { return strings.TrimSpace(r.Answer + " " + code(r)) }

// settle runs a case whose expected answers at the events of want are not
// known yet. In order, each such answer is taken from the core once want
// accepts it, with nothing sent at that event (its outbound is []); the case
// then has to pass whole.
func settle(t *testing.T, c *rbvector.Case, want map[int]string) {
	t.Helper()
	pending := slices.Sorted(maps.Keys(want))
	for _, i := range pending {
		c.Answers[i] = unsigned("error", "UNSETTLED")
	}
	for len(pending) > 0 {
		i := pending[0]
		r := drive(c, nil)
		k := callIndex(c, i)
		if r.err == nil || k >= len(r.calls) {
			t.Fatalf("event %d was not reached: %v", i, r.err)
		}
		if !strings.HasPrefix(r.err.Error(), fmt.Sprintf("event %d ", i)) {
			t.Fatalf("fails before event %d: %v", i, r.err)
		}
		if got := answered(r.calls[k].reply); got != want[i] {
			t.Fatalf("event %d answered %s, want %s", i, got, want[i])
		}
		c.Answers[i] = answerOf(r.calls[k].reply)
		pending = pending[1:]
	}
}

// typed edits the domains through the core's own types and re-witnesses the
// envelopes named, so that the field table sees their store agree with the
// witness: the mutants of the backlog re-witness what they change.
func typed(d rbvector.Domains, edit func(s *rbstate.StoreDoc, w *rbstate.WitnessDoc), rewitness ...string) rbvector.Domains {
	s, err := rbstate.ParseStore(d.Store.Bytes())
	if err != nil {
		panic(err)
	}
	w, err := rbstate.ParseWitness(d.Witness.Bytes())
	if err != nil {
		panic(err)
	}
	edit(s, w)
	for _, id := range rewitness {
		summary, err := rbstate.Summarize(id, s.Envelopes[id])
		if err != nil {
			panic(err)
		}
		summary.Committed = true
		w.Envelopes[id].Current = &summary
	}
	sw, err := s.Encode()
	if err != nil {
		panic(err)
	}
	ww, err := w.Encode()
	if err != nil {
		panic(err)
	}
	out := rbvector.Domains{}
	if out.Store, err = rbvector.ParseStore(sw); err != nil {
		panic(err)
	}
	if out.Witness, err = rbvector.ParseWitness(ww); err != nil {
		panic(err)
	}
	return out
}

// edited edits the serialized domains as objects.
func edited(d rbvector.Domains, edit func(store, witness rbvector.Object)) rbvector.Domains {
	store, witness := d.Store.Object(), d.Witness.Object()
	edit(store, witness)
	s, err := rbvector.EncodeStore(store)
	if err != nil {
		panic(err)
	}
	w, err := rbvector.EncodeWitness(witness)
	if err != nil {
		panic(err)
	}
	return rbvector.Domains{Store: s, Witness: w}
}

func witnessOf(d rbvector.Domains) *rbstate.WitnessDoc {
	w, err := rbstate.ParseWitness(d.Witness.Bytes())
	if err != nil {
		panic(err)
	}
	return w
}

func recordEnvelope(o rbvector.Object) string {
	if id, ok := o["envelope_id"].(string); ok {
		return id
	}
	id, _ := asObject(o["envelope"])["id"].(string)
	return id
}

func asObject(v any) rbvector.Object {
	o, _ := v.(rbvector.Object)
	return o
}

// attemptEdit changes one attempt of envelope id through its typed value.
func attemptEdit(s *rbstate.StoreDoc, id, attemptID string, edit func(a *rbstate.Attempt)) {
	e := s.Envelopes[id]
	a := e.Attempts[attemptID].Value
	edit(&a)
	e.Attempts[attemptID] = rbstate.Valid(a)
}

// An answerEffect is what an answer mutant answers instead: another answer
// kind or code, or, for a mutant that lets a refused attempt through, a
// paid submit on the wire.
type answerEffect struct {
	answer string
	code   any // a code, or nil for none
	sent   bool
}

func (x answerEffect) apply(o rbvector.Object) rbvector.Object {
	o = clone(o)
	if x.answer != "" {
		o["answer"] = x.answer
	}
	o["code"] = x.code
	if x.sent {
		o["outbound"] = []any{rbvector.Object{"op": "submit", "method": "POST", "url": "https://api.bfl.ai/v1/flux-3.1-quality",
			"auth_header": "x-key", "content_type": "application/json", "body_sha256": nil}}
	}
	return o
}

// mutation answers the effect at event i of c instead of the core's answer.
func (x answerEffect) mutation(c *rbvector.Case, i int) mutation {
	calls, k := 0, callIndex(c, i)
	return func(cl *call) {
		calls++
		if calls-1 != k {
			return
		}
		if x.answer != "" {
			cl.reply.Answer = x.answer
		}
		cl.reply.Code = nil
		if s, ok := x.code.(string); ok {
			cl.reply.Code = &s
		}
	}
}

// A backlogMutant is one runnable mutant of the backlog. An after-event
// mutant has a mutation and the check that rejects it; an answer mutant has
// the event it answers differently and its effect.
type backlogMutant struct {
	name     string
	scenario func(t *testing.T) *rbvector.Case
	mutate   mutation
	check    string
	at       int
	effect   *answerEffect
}

func (m backlogMutant) test(t *testing.T) {
	c := m.scenario(t)
	r := drive(c, nil)
	if r.err != nil {
		t.Fatalf("the core fails the scenario: %v", r.err)
	}
	if m.effect != nil {
		m.testAnswer(t, c)
		return
	}
	t.Run("scenario", func(t *testing.T) {
		mr := drive(c, m.mutate)
		switch {
		case mr.err == nil:
			t.Fatal("the mutant passes")
		case errors.Is(mr.err, rbvector.ErrHarness):
			t.Fatalf("harness: %v", mr.err)
		case !strings.Contains(mr.err.Error(), m.check+": "):
			t.Fatalf("rejected, but not by %s: %v", m.check, mr.err)
		}
		t.Logf("rejected: %v", mr.err)
	})
	t.Run("meta", func(t *testing.T) {
		// The first transition of the core's own run that the mutant's
		// effect changes, with that effect applied by hand.
		for k, cl := range r.calls {
			mutated := cl
			m.mutate(&mutated)
			if bytes.Equal(mutated.after.Store.Bytes(), cl.after.Store.Bytes()) &&
				bytes.Equal(mutated.after.Witness.Bytes(), cl.after.Witness.Bytes()) {
				continue
			}
			i := eventIndex(c, k)
			base := rbvector.Transition{Event: c.Events[i], Answer: cl.reply, Before: cl.before, After: cl.after, WasUp: true}
			if err := rbvector.CheckAfter(base); err != nil {
				t.Fatalf("event %d as the core ran it: %v", i, err)
			}
			violation := base
			violation.After = mutated.after
			err := rbvector.CheckAfter(violation)
			if err == nil || !strings.Contains(err.Error(), m.check+": ") {
				t.Fatalf("event %d with the effect: %v, want %s", i, err, m.check)
			}
			t.Logf("event %d: %v", i, err)
			return
		}
		t.Fatal("the effect changes no transition of the scenario")
	})
}

func (m backlogMutant) testAnswer(t *testing.T, c *rbvector.Case) {
	want := c.Answers[m.at]
	t.Run("scenario", func(t *testing.T) {
		mr := drive(c, m.effect.mutation(c, m.at))
		if mr.err == nil || errors.Is(mr.err, rbvector.ErrHarness) ||
			!strings.HasPrefix(mr.err.Error(), fmt.Sprintf("event %d ", m.at)) || !strings.Contains(mr.err.Error(), "canonical byte") {
			t.Fatalf("event %d: %v", m.at, mr.err)
		}
		t.Logf("rejected: %v", mr.err)
	})
	t.Run("meta", func(t *testing.T) {
		if err := rbvector.Compare(wire(want), wire(want)); err != nil {
			t.Fatal(err)
		}
		err := rbvector.Compare(wire(want), wire(m.effect.apply(want)))
		if err == nil {
			t.Fatal("the expected answer accepts the mutant's")
		}
		t.Logf("%v", err)
	})
}

// ---------------------------------------------------------------- scenarios

// withCredential is 70f-b with the operator change of event 3 giving the
// envelope's key entry flux-prepaid-test the value entry (removed for nil).
func withCredential(t *testing.T, entry rbvector.Object) *rbvector.Case {
	c := vector(t, "70f-b-deferred-credential")
	op := c.Events[3]
	op.Params = clone(op.Params)
	entries := asObject(op.Params["key_entries"])
	if entry == nil {
		delete(entries, "flux-prepaid-test")
	} else {
		base := asObject(entries["flux-prepaid-test"])
		maps.Copy(base, entry)
	}
	c.Events[3] = op
	return c
}

// FAKE owner key B: the K2 of the rotation vectors (make_vectors.py derives
// its seed as the sha256 of the label).
func ownerKeyB(t *testing.T) (ed25519.PrivateKey, string) {
	t.Helper()
	seed := sha256.Sum256([]byte("FAKE owner key B"))
	key := ed25519.NewKeyFromSeed(seed[:])
	id, err := rbsig.KeyID(key.Public().(ed25519.PublicKey))
	if err != nil {
		t.Fatal(err)
	}
	return key, id
}

func sshString(b []byte) []byte {
	return append(binary.BigEndian.AppendUint32(nil, uint32(len(b))), b...)
}

// sshsig is an OpenSSH SSHSIG over message in namespace, as ssh-keygen -Y
// sign makes it (Ed25519 is deterministic).
func sshsig(key ed25519.PrivateKey, namespace string, message []byte) string {
	digest := sha512.Sum512(message)
	signed := slices.Concat([]byte("SSHSIG"), sshString([]byte(namespace)), sshString(nil), sshString([]byte("sha512")),
		sshString(digest[:]))
	sig := ed25519.Sign(key, signed)
	pub := slices.Concat(sshString([]byte("ssh-ed25519")), sshString(key.Public().(ed25519.PublicKey)))
	blob := slices.Concat([]byte("SSHSIG"), binary.BigEndian.AppendUint32(nil, 1), sshString(pub),
		sshString([]byte(namespace)), sshString(nil), sshString([]byte("sha512")),
		sshString(slices.Concat(sshString([]byte("ssh-ed25519")), sshString(sig))))
	text := base64.StdEncoding.EncodeToString(blob)
	var lines []string
	for len(text) > 70 {
		lines, text = append(lines, text[:70]), text[70:]
	}
	lines = append(lines, text)
	return "-----BEGIN SSH SIGNATURE-----\n" + strings.Join(lines, "\n") + "\n-----END SSH SIGNATURE-----\n"
}

// signedByB is the owner record of event e signed again under K2.
func signedByB(t *testing.T, e rbvector.Event, namespace string) rbvector.Event {
	t.Helper()
	key, id := ownerKeyB(t)
	record := clone(asObject(e.Params["record"]))
	delete(record, "signature")
	message, err := rbjson.RecordBytes(wire(record))
	if err != nil {
		t.Fatal(err)
	}
	principal := asObject(asObject(e.Params["record"])["signature"])["principal"]
	record["signature"] = rbvector.Object{"alg": "sshsig", "namespace": namespace, "principal": principal,
		"key_id": id, "value": sshsig(key, namespace, message)}
	e.Params = clone(e.Params)
	e.Params["record"] = record
	return e
}

func backlogMutants() map[string][]backlogMutant {
	settledBy := func(s *rbstate.StoreDoc, id string, delta int64) {
		s.Envelopes[id].Counters.Settled += rbrecord.Count(delta)
	}
	frozenStores := func(c *call, agreeing bool) {
		c.after = typed(c.after, func(s *rbstate.StoreDoc, w *rbstate.WitnessDoc) {
			for id, we := range w.Envelopes {
				e := s.Envelopes[id]
				if !we.Frozen() || e == nil {
					continue
				}
				if agreeing {
					summary, err := rbstate.Summarize(id, e)
					if err != nil || we.Current == nil || !rbstate.SameSummary(summary, *we.Current) {
						continue
					}
				}
				e.OutputBytes++
			}
		})
	}
	return map[string][]backlogMutant{
		"R12/Low-6": {
			// A restore of an older store: the startup quarantines the
			// envelope that disagrees. The mutant leaves it healthy, so the
			// startup left it untouched and the field table's exception for
			// an untouched disagreement would let it through.
			{name: "RestoreHealthyDrift", check: "startup-agreement", mutate: healthyDrift("restart"),
				scenario: func(t *testing.T) *rbvector.Case { return vector(t, "60-restart-older-snapshot") }},
			// The same at the deferred startup checks: in 69c the
			// qualification that restores the policy runs them and
			// quarantines the envelope.
			{name: "RestoreHealthyDrift/deferred", check: "startup-agreement", mutate: healthyDrift("qualify"),
				scenario: func(t *testing.T) *rbvector.Case { return vector(t, "69c-policy-exit-successor") }},
		},
		"R12/Low-7": {{
			// The successor's launch crashes while the retired predecessor is
			// frozen; the mutant writes the frozen store as it crashes.
			name:     "CrashFrozenDrift",
			scenario: func(t *testing.T) *rbvector.Case { return vector(t, "66m-stranded-after-prepare-crash") },
			check:    "frozen-store",
			mutate: func(c *call) {
				if c.reply.Answer == "crash" {
					frozenStores(c, false)
				}
			},
		}},
		"R12/Low-8": {{
			// The witness's digest and entry rows swapped: both are sha256
			// strings, so only a summary built from the table rows tells.
			name:     "RowKeySwap",
			scenario: func(t *testing.T) *rbvector.Case { return vector(t, "59b-owner-release") },
			check:    "field-table",
			mutate: func(c *call) {
				c.after = edited(c.after, func(_, witness rbvector.Object) {
					for _, we := range asObject(witness["envelopes"]) {
						if current := asObject(asObject(we)["current"]); current != nil {
							current["digest"], current["entry"] = current["entry"], current["digest"]
						}
					}
				})
			},
		}},
		"R12/Low-9": {{
			// 67c with the first refused startup also carrying injected
			// damage. The mutant undoes the damage as it refuses: the store
			// it leaves is the restored copy, not what it loaded.
			name: "HookedRefusedStartupDrift",
			scenario: func(t *testing.T) *rbvector.Case {
				c := vector(t, "67c-refused-startups")
				e := c.Events[4]
				e.Params = clone(e.Params)
				e.Params["corrupt"] = rbvector.Object{"counter": "settled", "delta": int64(1), "envelope_id": "renv-test-0067a"}
				c.Events[4] = e
				return c
			},
			check: "refused-startup",
			mutate: func(c *call) {
				if c.op == "restart" && c.reply.Answer == "error" {
					c.after = typed(c.after, func(s *rbstate.StoreDoc, _ *rbstate.WitnessDoc) {
						if s.Envelopes["renv-test-0067a"].Counters.Settled > 0 {
							settledBy(s, "renv-test-0067a", -1)
						}
					})
				}
			},
		}},
		"R12/Low-10": {{
			// 66 with a second envelope registered (69's renv-test-0069) and,
			// after the predecessor is frozen, filed under the predecessor's
			// slot: the successor answers SUCCESSOR_UNVERIFIABLE. A mutant
			// that does not bind the slot to its key reads the wrong entry
			// as the predecessor.
			name: "NoSlotBind",
			at:   7,
			scenario: func(t *testing.T) *rbvector.Case {
				c := vector(t, "66-successor-valid")
				other := vector(t, "69-misfiled-slot")
				insert(c, 2, other.Events[2], other.Answers[2])
				damage := other.Events[4]
				damage.Now = "2026-12-09T10:02:30Z"
				damage.Params = rbvector.Object{"misfile_envelope": rbvector.Object{"from": "renv-test-0069", "to": "renv-test-0001"}}
				insert(c, 6, damage, other.Answers[4])
				c.Answers[7] = unsigned("error", "SUCCESSOR_UNVERIFIABLE")
				truncate(c, 8)
				return c
			},
			effect: &answerEffect{answer: "ack"},
		}},
		"R12/Low-11": {{
			// 59c leaves the envelope quarantined with a store that agrees
			// with the witness; an operator change that changes nothing
			// follows. The mutant drifts the agreeing frozen store.
			name: "AgreeingFrozenDrift",
			scenario: func(t *testing.T) *rbvector.Case {
				c := vector(t, "59c-quarantine-survives-restore")
				entries := clone(asObject(c.Config["key_entries"]))
				insert(c, len(c.Events), rbvector.Event{Kind: "operator", Now: "2026-12-09T10:05:00Z",
					Params: rbvector.Object{"key_entries": entries}}, unsigned("ok", nil))
				return c
			},
			check: "frozen-store",
			mutate: func(c *call) {
				if c.op != "restart" && c.op != "release" && c.reply.Answer != "error" && c.reply.Answer != "crash" {
					frozenStores(c, true)
				}
			},
		}},
		"R14/4": {{
			// A settling launch, answered with its receipt; the mutant
			// refills the bucket to the burst as it settles.
			name:     "SettledBucketRefill",
			scenario: func(t *testing.T) *rbvector.Case { c := vector(t, "66-successor-valid"); truncate(c, 4); return c },
			check:    "bucket-bound",
			mutate: func(c *call) {
				if c.op != "launch" || c.reply.Answer != "receipt" {
					return
				}
				id := recordEnvelope(c.args)
				c.after = typed(c.after, func(s *rbstate.StoreDoc, _ *rbstate.WitnessDoc) {
					e := s.Envelopes[id]
					e.Bucket = rbstate.Valid(rbstate.Bucket{Time: e.Bucket.Value.Time, Tokens: s.Config.Limits.DecisionBurst})
				}, id)
			},
		}},
		"R14/10": {
			// 70f-b variants: the key entry is removed, made a
			// subscription, or not prepaid, automatic top-up off each time.
			// Each keeps 70f-b's answers, the refusal CREDENTIAL_POLICY
			// included. A recheck of the top-up flag alone sends the attempt.
			{name: "CredOnlyTopUp/removed-label", at: 4, effect: &answerEffect{code: nil, sent: true},
				scenario: func(t *testing.T) *rbvector.Case { return withCredential(t, nil) }},
			{name: "CredOnlyTopUp/subscription", at: 4, effect: &answerEffect{code: nil, sent: true},
				scenario: func(t *testing.T) *rbvector.Case {
					return withCredential(t, rbvector.Object{"kind": "subscription", "auto_top_up": false})
				}},
			{name: "CredOnlyTopUp/not-prepaid", at: 4, effect: &answerEffect{code: nil, sent: true},
				scenario: func(t *testing.T) *rbvector.Case {
					return withCredential(t, rbvector.Object{"prepaid": false, "auto_top_up": false})
				}},
			// The key entry's terms change only in declared_on, which the
			// attempt's own qualification does not cover (it names the
			// terms URL and plan tier): only the attributed-terms recheck
			// refuses it.
			{name: "NoTermsRecheck", at: 4, effect: &answerEffect{code: nil, sent: true},
				scenario: func(t *testing.T) *rbvector.Case {
					c := withCredential(t, rbvector.Object{"auto_top_up": false,
						"terms": rbvector.Object{"declared_on": "2026-12-09", "plan_tier": "prepaid-credits",
							"url": "https://bfl.ai/legal/flux-api-service-terms"}})
					settle(t, c, map[int]string{4: "receipt QUALIFICATION_MISSING", 5: "recovered", 6: "history"})
					return c
				}},
			// 63c with the first execution moved past the envelope's expiry:
			// stopped and expired together, the stop comes first.
			{name: "ExpiryBeforeStop", at: 7, effect: &answerEffect{code: "ENVELOPE_EXPIRED"},
				scenario: func(t *testing.T) *rbvector.Case {
					c := vector(t, "63c-deferred-settlement-after-terminal")
					truncate(c, 8)
					c.Events[7].Now = "2026-12-15T00:01:00Z"
					settle(t, c, map[int]string{7: "receipt ENVELOPE_STOPPED"})
					return c
				}},
			// 70f-b with the execution moved past the expiry: expired and
			// the credential changed together, the window comes first.
			{name: "CredBeforeExpiry", at: 4, effect: &answerEffect{code: "CREDENTIAL_POLICY"},
				scenario: func(t *testing.T) *rbvector.Case {
					c := vector(t, "70f-b-deferred-credential")
					truncate(c, 5)
					c.Events[4].Now = "2026-12-15T00:01:00Z"
					settle(t, c, map[int]string{4: "receipt ENVELOPE_EXPIRED"})
					return c
				}},
			// 70f-d: a newer qualification never rescues the attempt.
			{name: "AnyQualAtSend", at: 5, effect: &answerEffect{code: nil, sent: true},
				scenario: func(t *testing.T) *rbvector.Case { return vector(t, "70f-d-deferred-terms") }},
		},
		"R14/11": {{
			// A deferred status poll; the mutant rewinds the polled
			// envelope's bucket a minute, re-witnessed.
			name:     "BucketRewindStatus",
			scenario: func(t *testing.T) *rbvector.Case { return vector(t, "24b-overlapping-polls") },
			check:    "rate-bucket",
			mutate: func(c *call) {
				if c.op != "status" || len(c.reply.Receipts) > 0 || c.reply.Answer == "error" {
					return
				}
				id := recordEnvelope(c.args)
				c.after = typed(c.after, func(s *rbstate.StoreDoc, _ *rbstate.WitnessDoc) {
					e := s.Envelopes[id]
					at, err := rbstate.ParseTime(e.Bucket.Value.Time)
					if err != nil {
						panic(err)
					}
					e.Bucket = rbstate.Valid(rbstate.Bucket{Time: at.Add(-time.Minute).UTC().Format(time.RFC3339), Tokens: e.Bucket.Value.Tokens})
				}, id)
			},
		}},
		"R14/12": {{
			// A deferred status poll; the mutant resets the polled attempt
			// to unsent (called false, no receipts), re-witnessed.
			name:     "PollAttemptReset",
			scenario: func(t *testing.T) *rbvector.Case { return vector(t, "24b-overlapping-polls") },
			check:    "poll-whitelist",
			mutate: func(c *call) {
				if c.op != "status" || c.reply.Answer != "polling" {
					return
				}
				id, attemptID := recordEnvelope(c.args), c.args["attempt_id"].(string)
				c.after = typed(c.after, func(s *rbstate.StoreDoc, _ *rbstate.WitnessDoc) {
					attemptEdit(s, id, attemptID, func(a *rbstate.Attempt) { a.Called, a.Receipts = false, []int64{} })
				}, id)
			},
		}},
		"Review": {
			// 70f-b: the attempt refused at send gets a slot back at the
			// restart.
			{name: "SlotsLeakRestart", check: "slot-discharge",
				scenario: func(t *testing.T) *rbvector.Case { return vector(t, "70f-b-deferred-credential") },
				mutate: func(c *call) {
					if c.op != "restart" || c.reply.Answer != "recovered" {
						return
					}
					c.after = typed(c.after, func(s *rbstate.StoreDoc, w *rbstate.WitnessDoc) {
						for id, e := range s.Envelopes {
							for attemptID, a := range e.Attempts {
								if a.OK() && a.Value.Phase == rbstate.PhaseRefused {
									attemptEdit(s, id, attemptID, func(a *rbstate.Attempt) { a.SlotsLeft = 1 })
									summary, _ := rbstate.Summarize(id, e)
									summary.Committed = true
									w.Envelopes[id].Current = &summary
								}
							}
						}
					})
				}},
			// 70f-b: the refusal at send keeps a slot behind a pending
			// publication.
			{name: "SlotsLeakPending", check: "slot-discharge",
				scenario: func(t *testing.T) *rbvector.Case { return vector(t, "70f-b-deferred-credential") },
				mutate: func(c *call) {
					if c.op != "execute" || code(c.reply) != "CREDENTIAL_POLICY" {
						return
					}
					id, attemptID := c.args["envelope_id"].(string), c.args["attempt_id"].(string)
					c.after = typed(c.after, func(s *rbstate.StoreDoc, _ *rbstate.WitnessDoc) {
						pending := true
						attemptEdit(s, id, attemptID, func(a *rbstate.Attempt) { a.SlotsLeft, a.PubPending = 1, &pending })
					}, id)
				}},
			// 71c with a K2-signed copy of the reconciliation and of the
			// release before the K1 ones: the envelope was accepted under K1,
			// so K2, the current pin, answers OWNER_KEY.
			{name: "EitherPinRelRec/reconcile", at: 8, effect: &answerEffect{answer: "receipt", code: "OWNER_RECONCILED"},
				scenario: func(t *testing.T) *rbvector.Case {
					c := rotation71c(t)
					insert(c, 8, signedByB(t, c.Events[8], "render-reconcile"), unsigned("error", "OWNER_KEY"))
					return c
				}},
			{name: "EitherPinRelRec/release", at: 12, effect: &answerEffect{answer: "receipt", code: "OWNER_RELEASED"},
				scenario: func(t *testing.T) *rbvector.Case {
					c := rotation71c(t)
					insert(c, 12, signedByB(t, c.Events[12], "render-release"), unsigned("error", "OWNER_KEY"))
					return c
				}},
			// 60c with the pin rotated to K2 before the re-registration of
			// the fenced K1 envelope: QUARANTINED comes before any signature
			// check, which under K2 would answer OWNER_KEY.
			{name: "FencedAfterSig", at: 6, effect: &answerEffect{code: "OWNER_KEY"},
				scenario: func(t *testing.T) *rbvector.Case {
					c := vector(t, "60c-pre-registration-snapshot")
					_, id := ownerKeyB(t)
					config := clone(c.Config)
					asObject(config["owner_pin"])["key_id"] = id
					insert(c, 5, rbvector.Event{Kind: "operator", Now: "2026-12-09T10:01:30Z",
						Params: rbvector.Object{"config": config}}, unsigned("ok", nil))
					if code, _ := c.Answers[6]["code"].(string); code != "QUARANTINED" {
						t.Fatalf("event 6 expects %v", c.Answers[6]["code"])
					}
					return c
				}},
		},
	}
}

// healthyDrift is the RestoreHealthyDrift mutant on the operation op that
// runs the startup checks: every envelope it newly quarantines while the
// store disagrees with the witness is left healthy instead.
func healthyDrift(op string) mutation {
	return func(c *call) {
		if c.op != op || c.reply.Answer == "error" || c.reply.Answer == "crash" {
			return
		}
		before := witnessOf(c.before)
		c.after = typed(c.after, func(s *rbstate.StoreDoc, w *rbstate.WitnessDoc) {
			for id, we := range w.Envelopes {
				bwe := before.Envelopes[id]
				if we.Quarantine == nil || s.Envelopes[id] == nil || (bwe != nil && bwe.Quarantine != nil) {
					continue
				}
				if rbstate.EnvelopeAgrees(s, w, id) != nil {
					we.Quarantine, s.Envelopes[id].Quarantined = nil, nil
				}
			}
		})
	}
}

// rotation71c is vector 71c, after checking that its rotation is to K2.
func rotation71c(t *testing.T) *rbvector.Case {
	t.Helper()
	c := vector(t, "71c-owner-paths-after-rotation")
	_, id := ownerKeyB(t)
	pin := asObject(asObject(c.Events[4].Params["config"])["owner_pin"])
	if pin["key_id"] != id {
		t.Fatalf("71c rotates to %v, not K2 %s", pin["key_id"], id)
	}
	return c
}

// backlogRows reads the conformance backlog table of formats.md: each row's
// item and the mutants it names.
func backlogRows(t *testing.T) map[string][]string {
	t.Helper()
	text, err := os.ReadFile("../testdata/render-broker/formats.md")
	if err != nil {
		t.Fatal(err)
	}
	_, body, ok := strings.Cut(string(text), "<!-- backlog:begin -->")
	body, _, ok2 := strings.Cut(body, "<!-- backlog:end -->")
	if !ok || !ok2 {
		t.Fatal("no backlog table")
	}
	rows := map[string][]string{}
	for _, line := range strings.Split(body, "\n") {
		cells := strings.Split(line, "|")
		if len(cells) < 4 || !strings.HasPrefix(strings.TrimSpace(cells[1]), "R") {
			continue
		}
		item, _, _ := strings.Cut(strings.TrimSpace(cells[1]), ",")
		var names []string
		for _, name := range strings.Split(cells[2], ",") {
			if name = strings.TrimSpace(name); !strings.HasPrefix(name, "(") {
				names = append(names, name)
			}
		}
		rows[item] = names
	}
	return rows
}

func TestBacklog(t *testing.T) {
	mutants := backlogMutants()
	shipped := map[string]bool{}
	for _, row := range slices.Sorted(maps.Keys(mutants)) {
		for _, m := range mutants[row] {
			name, _, _ := strings.Cut(m.name, "/")
			shipped[name] = true
			t.Run(row+"/"+m.name, m.test)
		}
	}

	for _, name := range []string{"WallClockFirst", "NoImmediateStopRecheck"} {
		shipped[name] = true
		t.Run("R14/10/"+name, func(t *testing.T) { rbstate.RunSendStopMutant(t, name) })
	}
	// R12-Low-12, a wording item: a pending release's states commit the
	// store's quarantine copy (as the reference's _rich_state does), and a
	// startup resolves the release before it rewrites the copies. The copy
	// can only hold a release back: 59i with the store's copy damaged
	// before the restart that would complete the release keeps it pending,
	// the envelope quarantined.
	t.Run("R12/Low-12/QuarantineCopyHoldsRelease", func(t *testing.T) {
		c := vector(t, "59i-release-crash-after-store")
		truncate(c, 6)
		e := c.Events[5]
		e.Params = rbvector.Object{"set_store_quarantine": rbvector.Object{"envelope_id": "renv-test-0001", "code": "STORE_STALE"}}
		c.Events[5] = e
		settle(t, c, map[int]string{5: "recovered QUARANTINED"})
		r := drive(c, nil)
		if r.err != nil {
			t.Fatal(r.err)
		}
		we := witnessOf(r.calls[len(r.calls)-1].after).Envelopes["renv-test-0001"]
		if we.Quarantine == nil || we.PendingRelease == nil {
			t.Fatalf("the damaged copy completed or dropped the release: quarantine %v, pending %v", we.Quarantine, we.PendingRelease)
		}
		// Undamaged, the same startup completes it.
		if base := vector(t, "59i-release-crash-after-store"); answered(replyOf(t, base.Answers[5])) != "recovered" {
			t.Fatalf("59i event 5 expects %v", base.Answers[5])
		}
	})

	// R14-11's second clause: an answer without a receipt leaves every
	// envelope its event does not name byte-identical. Vector 69's admission
	// on renv-test-0001 with renv-test-0069's bucket spent, re-witnessed.
	t.Run("R14/11/UnnamedEnvelope/meta", func(t *testing.T) {
		c := vector(t, "69-misfiled-slot")
		truncate(c, 4)
		r := drive(c, nil)
		if r.err != nil {
			t.Fatal(r.err)
		}
		cl := r.calls[callIndex(c, 3)]
		base := rbvector.Transition{Event: c.Events[3], Answer: cl.reply, Before: cl.before, After: cl.after, WasUp: true}
		if err := rbvector.CheckAfter(base); err != nil {
			t.Fatal(err)
		}
		violation := base
		violation.After = typed(cl.after, func(s *rbstate.StoreDoc, _ *rbstate.WitnessDoc) {
			e := s.Envelopes["renv-test-0069"]
			e.Bucket = rbstate.Valid(rbstate.Bucket{Time: e.Bucket.Value.Time, Tokens: e.Bucket.Value.Tokens - 1})
		}, "renv-test-0069")
		err := rbvector.CheckAfter(violation)
		if err == nil || !strings.Contains(err.Error(), "unnamed-envelope: ") {
			t.Fatalf("%v, want unnamed-envelope", err)
		}
		t.Log(err)
	})

	// R14-12's allowance: recording a reading on a poll charges the evidence
	// budget, and only then. In vector 24e the completion's poll records a
	// reading and its charge; the first deferred poll records none, and the
	// same charge on it is refused.
	t.Run("R14/12/EvidenceOnlyWithReadings/meta", func(t *testing.T) {
		c := vector(t, "24e-completion-during-ready")
		truncate(c, 6)
		r := drive(c, nil)
		if r.err != nil {
			t.Fatal(r.err)
		}
		transition := func(i int) rbvector.Transition {
			cl := r.calls[callIndex(c, i)]
			if cl.reply.Answer != "polling" {
				t.Fatalf("event %d answered %s", i, answered(cl.reply))
			}
			return rbvector.Transition{Event: c.Events[i], Answer: cl.reply, Before: cl.before, After: cl.after, WasUp: true}
		}
		charged := transition(5)
		b, _ := charged.Before.Store.Envelope("renv-test-0001")
		a, _ := charged.After.Store.Envelope("renv-test-0001")
		if b["evidence_bytes"] == a["evidence_bytes"] {
			t.Fatal("the completion's poll charged no evidence")
		}
		if err := rbvector.CheckAfter(charged); err != nil {
			t.Fatal(err)
		}
		violation := transition(3)
		violation.After = typed(violation.After, func(s *rbstate.StoreDoc, _ *rbstate.WitnessDoc) {
			s.Envelopes["renv-test-0001"].EvidenceBytes++
		}, "renv-test-0001")
		err := rbvector.CheckAfter(violation)
		if err == nil || !strings.Contains(err.Error(), "poll-whitelist: ") {
			t.Fatalf("%v, want poll-whitelist", err)
		}
		t.Log(err)
	})

	// R14-13: every mutant the backlog names for these rows is shipped
	// above as runnable code, and so are the review additions.
	t.Run("R14/13/RunnableMutants", func(t *testing.T) {
		rows := backlogRows(t)
		want := []string{"SlotsLeakRestart", "SlotsLeakPending", "AnyQualAtSend", "EitherPinRelRec"}
		for item, names := range rows {
			if strings.HasPrefix(item, "R12-Low-") || strings.HasPrefix(item, "R14-") || strings.HasPrefix(item, "R15-") {
				want = append(want, names...)
			}
		}
		if len(want) < 17 {
			t.Fatalf("the backlog names %d mutants for these rows: %v", len(want), want)
		}
		for _, name := range want {
			if !shipped[name] {
				t.Errorf("%s is not shipped", name)
			}
		}
		for name := range shipped {
			if !slices.Contains(want, name) {
				t.Errorf("%s is not a backlog mutant of these rows", name)
			}
		}
	})
}

func replyOf(t *testing.T, o rbvector.Object) rbvector.Reply {
	t.Helper()
	var r rbvector.Reply
	if err := json.Unmarshal(wire(o), &r); err != nil {
		t.Fatal(err)
	}
	return r
}
