package rbvector

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"ataniq/internal/renderbroker/rbjson"
	"ataniq/internal/renderbroker/rbstate"
	"ataniq/internal/renderbroker/rbstate/vectortest"
	"ataniq/internal/renderbroker/witnessd"
	"crypto/ed25519"
)

// The rbstate core is the broker under test. These adapters give it the
// simulated process: the domains in Fakes.Domains, the fake clock, the
// vector signer and the crash boundaries of the fake transport. A domain the
// core saves must read back as the harness's closed schema, or the save
// fails.

type storeDomain struct{ f *Fakes }

func (d storeDomain) LoadStore() ([]byte, error) { return d.f.Domains.Store.Bytes(), nil }

func (d storeDomain) SaveStore(wire []byte) error {
	s, err := ParseStore(wire)
	if err != nil {
		return err
	}
	d.f.Domains.Store = s
	return nil
}

type witnessDomain struct{ f *Fakes }

func (d witnessDomain) LoadWitness() ([]byte, error) { return d.f.Domains.Witness.Bytes(), nil }

func (d witnessDomain) SaveWitness(wire []byte, ev rbstate.Evidence) error {
	if ev.Registration != nil || len(ev.OwnerRecords) != 0 {
		d.f.witnessJudged = true
	}

	if err := judgePrepare(d.f.Domains.Witness.Bytes(), wire, ev); err != nil {
		return err
	}
	w, err := ParseWitness(wire)
	if err != nil {
		return err
	}
	d.f.Domains.Witness = w
	return nil
}

func vectorBoundary(f *Fakes) vectortest.Boundary {
	return vectortest.Boundary{CheckpointFunc: process{f}.Checkpoint, OmitForEvent: func() bool { return f.omitOwnerCheck }}
}

func judgePrepare(cur, next []byte, ev rbstate.Evidence) error {
	before, err := rbstate.ParseWitness(cur)
	if err != nil {
		return err
	}
	after, err := rbstate.ParseWitness(next)
	if err != nil {
		return err
	}
	key := VectorSigner().(signer).key.Public().(ed25519.PublicKey)
	return witnessd.CheckPrepare(before, after, key, ev)
}

type process struct{ f *Fakes }

// Only a scripted pre-dial expiry advances elapsed time. The first
// monotonic reading starts the budget. At the next reading even the
// maximum permitted wall_clock_seconds (3600) has elapsed.
func (p process) monotonic() time.Time {
	t := &p.f.Transport
	if t.clockStarted && len(t.steps) > 0 && t.steps[0].Op == "submit" && t.steps[0].Event == "wall-clock-exceeded" {
		p.f.elapsed += time.Hour
		t.steps = t.steps[1:]
	}
	t.clockStarted = true
	return time.Unix(0, 0).Add(p.f.elapsed)
}

func (p process) Now() string             { return p.f.Clock.Now() }
func (p process) Checkpoint(point string) { p.f.Transport.Checkpoint(point) }

// transport is the core's Transport over the fake transport of the
// current event: it hands over the exact outgoing request and reads the
// scripted answer, a provider event becoming the core's transport error.
type transport struct{ f *Fakes }

func (t transport) Send(r rbstate.Request) (rbstate.Response, error) {
	step, event, err := t.f.Transport.Send(Request{Op: r.Op, Method: r.Method, URL: r.URL,
		AuthHeader: r.AuthHeader, ContentType: r.ContentType, Body: r.Body})
	switch {
	case err != nil:
		return rbstate.Response{}, err
	case event == "wall-clock-exceeded":
		return rbstate.Response{}, rbstate.ErrWallClock
	case event == "refused-before-connect":
		return rbstate.Response{}, rbstate.ErrTransportRefused
	case event == "connection-lost-after-send" || event == "no-answer":
		return rbstate.Response{}, rbstate.ErrConnectionLost
	}
	status, _ := step["status"].(int64)
	resp := rbstate.Response{Status: int(status)}
	if r.Op == "fetch" {
		resp.MediaType, _ = step["media_type"].(string)
		b64, _ := step["body_b64"].(string)
		if resp.Body, err = base64.StdEncoding.DecodeString(b64); err != nil {
			t.f.Transport.fault = fmt.Errorf("fetch body_b64: %w", err)
			return rbstate.Response{}, t.f.Transport.fault
		}
		return resp, nil
	}
	text, _ := step["body_text"].(string)
	resp.Body = []byte(text)
	return resp, nil
}

func (t transport) SuspendBeforeFetch() bool { return t.f.Transport.SuspendBeforeFetch() }

type stateBroker struct{ b *rbstate.Broker }

// newStateBroker is the Factory of the core. The configuration is the one
// the store holds; the pack directories are read from the vectors.
func newStateBroker(_ Object, packDirs []string, f *Fakes) Broker {
	return stateBroker{rbstate.New(stateDeps(packDirs, f))}
}

func stateDeps(packDirs []string, f *Fakes) rbstate.Deps {
	packs := map[string]fs.FS{}
	for _, dir := range packDirs {
		packs[dir] = os.DirFS(filepath.Join(vectors, "flux-3-1", dir))
	}
	return rbstate.Deps{
		Store: storeDomain{f}, Witness: witnessDomain{f}, Clock: process{f}, Signer: f.Signer,
		Monotonic: process{f}.monotonic, Boundary: vectorBoundary(f), Packs: packs, Transport: transport{f},
	}
}

func wire(o Object) []byte {
	b, err := json.Marshal(o)
	if err != nil {
		panic(err)
	}
	return b
}

// object decodes a part of an answer. Bytes that do not parse are the
// core's fault: they stay visible in the comparison, never a harness panic.
func object(raw json.RawMessage) Object {
	if len(raw) == 0 {
		return nil
	}
	o, err := rbjson.Parse(raw)
	if err != nil {
		return Object{"unreadable": err.Error()}
	}
	return o
}

func objects(raws []json.RawMessage) []Object {
	out := make([]Object, 0, len(raws))
	for _, r := range raws {
		out = append(out, object(r))
	}
	return out
}

func reply(a rbstate.Answer) Reply {
	r := Reply{Answer: a.Kind, Handle: a.Handle, EnvelopeState: a.EnvelopeState, NextSequence: a.NextSequence,
		Ack: object(a.Ack), Output: object(a.Output), Lookup: object(a.Lookup), Receipts: objects(a.Receipts),
		Returned: append([]int64{}, a.Returned...)}
	if a.Code != nil {
		code := string(*a.Code)
		r.Code = &code
	}
	if a.History != nil {
		r.History = objects(a.History)
	}
	return r
}

func (s stateBroker) Qualify(record Object) Reply  { return reply(s.b.Qualify(wire(record))) }
func (s stateBroker) Register(record Object) Reply { return reply(s.b.Register(wire(record))) }
func (s stateBroker) Launch(record Object, deferred bool) Reply {
	return reply(s.b.Launch(wire(record), deferred))
}
func (s stateBroker) Execute(envelopeID, attemptID string) Reply {
	return reply(s.b.Execute(envelopeID, attemptID))
}
func (s stateBroker) Status(record Object, deferred bool) Reply {
	return reply(s.b.Status(wire(record), deferred))
}
func (s stateBroker) Complete(opID string) Reply    { return reply(s.b.Complete(opID)) }
func (s stateBroker) Receipts(record Object) Reply  { return reply(s.b.Receipts(wire(record))) }
func (s stateBroker) Output(record Object) Reply    { return reply(s.b.Output(wire(record))) }
func (s stateBroker) Stop(record Object) Reply      { return reply(s.b.Stop(wire(record))) }
func (s stateBroker) Reconcile(record Object) Reply { return reply(s.b.Reconcile(wire(record))) }
func (s stateBroker) Lookup(record Object) Reply    { return reply(s.b.JobLookup(wire(record))) }
func (s stateBroker) Operator(change Object) Reply  { return reply(s.b.Operator(wire(change))) }
func (s stateBroker) Restart() Reply                { return reply(s.b.Restart()) }
func (s stateBroker) Release(record Object) Reply   { return reply(s.b.Release(wire(record))) }
func (s stateBroker) Crash()                        { s.b.Crash() }
func (s stateBroker) Import(envelopeID string, receipts []Object) Reply {
	raws := make([][]byte, 0, len(receipts))
	for _, r := range receipts {
		raws = append(raws, wire(r))
	}
	return reply(s.b.Import(envelopeID, raws))
}

// The harness's domains read into the core's types and back byte for byte,
// damage included: a value of another type is kept and refused.
func TestStateDomainsHarnessBytes(t *testing.T) {
	d := sampleDomains(t)
	s, err := rbstate.ParseStore(d.Store.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	w, err := rbstate.ParseWitness(d.Witness.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	sw, err := s.Encode()
	if err != nil || !bytes.Equal(sw, d.Store.Bytes()) {
		t.Fatalf("store does not read back: %v", err)
	}
	ww, err := w.Encode()
	if err != nil || !bytes.Equal(ww, d.Witness.Bytes()) {
		t.Fatalf("witness does not read back: %v", err)
	}
	// The sample's attempts hold placeholder request, packs and shape
	// objects, which do not type-check: the core refuses them.
	if bad := s.Envelopes["renv-e"].Damaged(); len(bad) != 2 {
		t.Fatalf("damaged %v, want both sample attempts", bad)
	}
	for _, member := range DamageMembers() {
		for _, v := range damageVariants(t, d)[member] {
			if v.want == nil {
				continue
			}
			arg := mustParse(t, `{"x": `+v.arg+`}`)["x"]
			damaged, err := Inject(d, member, arg)
			if err != nil {
				t.Fatalf("%s %s: %v", member, v.arg, err)
			}
			s, err := rbstate.ParseStore(damaged.Store.Bytes())
			if err != nil {
				t.Fatalf("%s %s: the core refused the whole store: %v", member, v.arg, err)
			}
			if sw, err := s.Encode(); err != nil || !bytes.Equal(sw, damaged.Store.Bytes()) {
				t.Fatalf("%s %s: damaged store does not read back: %v", member, v.arg, err)
			}
			if _, err := rbstate.ParseWitness(damaged.Witness.Bytes()); err != nil {
				t.Fatalf("%s %s: %v", member, v.arg, err)
			}
		}
	}
}

// The core's summary, entry digest, head and policy are the checker's,
// computed independently from the table rows (checks.go).
func TestStateSummaryMatchesChecker(t *testing.T) {
	config := vectorConfig(t)
	d, err := NewDomains(config)
	if err != nil {
		t.Fatal(err)
	}
	s, err := rbstate.ParseStore(d.Store.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	w, err := rbstate.ParseWitness(d.Witness.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	if !rbstate.PolicyAgrees(s, w) {
		t.Fatal("the core reads the harness's new domains as disagreeing")
	}
	sample := sampleDomains(t)
	entry, _ := sample.Store.Envelope("renv-e")
	attempt := mustParse(t, `{"attempt_id": "a", "intent_id": "intent-1", "launch_sha256": "sha256:launch",
		"request": {"sha256": "sha256:b", "declared_sha256": "sha256:b", "launch_sha256": "sha256:launch"},
		"packs": {"generator": {"name": "flux-3-1", "sha256": "sha256:p"}, "medium": {"name": "image", "sha256": "sha256:m", "spec_sha256": "sha256:s"}},
		"model": "flux", "slots": ["out"], "slot_types": {"out": ["image/png"]}, "declared": 2, "derived": 2, "reserved": 0,
		"called": true, "origin": "https://api.test.invalid", "body_b64": "e30=",
		"shape": {"images": 1, "width": 1024, "height": 1024, "tier": 1, "derived": 2, "references": 0, "format": "png"},
		"qualification": null, "snapshot": {"key_label": "k", "terms": {"url": "u", "plan_tier": "p", "source": "owner-declared", "declared_on": "2026-12-08"}},
		"epoch": 1, "phase": "settled", "rev": 3, "job_id": "job-1", "http_status": 200, "ready_at": "2026-12-09T10:00:00Z",
		"result_urls": ["https://download.test.invalid/1"], "readings": [{"path": "cost", "unit": "credits", "value": "3.0", "valid": true, "phase": "ready"}],
		"evidence_exhausted": false, "outputs": {"out": {"body_b64": "Qg==", "media_type": "image/png", "size": 1, "sha256": "sha256:out"}},
		"receipts": [1], "slots_left": 0, "pub_pending": true, "repeat_intent": false}`)
	entry["attempts"] = Object{"a": attempt}
	store := d.Store.Object()
	store["envelopes"] = Object{"renv-e": entry}
	typed, err := EncodeStore(store)
	if err != nil {
		t.Fatal(err)
	}
	s, err = rbstate.ParseStore(typed.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	e := s.Envelopes["renv-e"]
	if bad := e.Damaged(); len(bad) > 0 {
		t.Fatalf("a fully typed attempt is refused: %v", bad)
	}
	got, err := rbstate.Summarize("renv-e", e)
	if err != nil {
		t.Fatal(err)
	}
	want, err := summaryOf("renv-e", entry)
	if err != nil {
		t.Fatal(err)
	}
	gotWire, _ := json.Marshal(got)
	gotObject := mustParse(t, string(gotWire))
	delete(gotObject, "committed")
	if err := compareObjects(want, gotObject); err != nil {
		t.Fatalf("summary: %v", err)
	}
	// Another slot key is another entry digest.
	other, _ := rbstate.Summarize("renv-f", e)
	if other.Entry == got.Entry {
		t.Fatal("the slot key is not committed")
	}

	// What the core writes, every nullable witness member set, reads back
	// in the harness's closed schema.
	sw, err := s.Encode()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ParseStore(sw); err != nil {
		t.Fatalf("the harness refuses the core's store: %v", err)
	}
	got.Committed = true
	previous := got
	w.Envelopes["renv-e"] = &rbstate.WitnessEntry{OwnerPin: &e.OwnerPin, Current: &got, Previous: &previous,
		Quarantine: ptr("STORE_STALE"), Retired: ptr("renv-f"), PendingRelease: &rbstate.PendingRelease{
			OwnerRecord: "sha256:rec", PlanDigest: "sha256:plan", Final: json.RawMessage(`{"a":1}`), Frozen: json.RawMessage(`{}`)}}
	ww, err := w.Encode()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ParseWitness(ww); err != nil {
		t.Fatalf("the harness refuses the core's witness: %v", err)
	}
	back, err := rbstate.ParseWitness(ww)
	if err != nil {
		t.Fatal(err)
	}
	if again, _ := back.Encode(); !bytes.Equal(again, ww) {
		t.Fatal("the core's witness does not read back")
	}
}

func ptr[T any](v T) *T { return &v }

// A startup of the core passes the after-event checks: a refused startup
// changes only the generation, a sound one rewrites the copies and fenced,
// and a policy disagreement is reported without adopting the store's policy.
func TestStateStartupAfterChecks(t *testing.T) {
	config := vectorConfig(t)
	d, err := NewDomains(config)
	if err != nil {
		t.Fatal(err)
	}
	w := d.Witness.Object()
	w["last_time"] = "2026-12-09T10:00:00Z"
	if d.Witness, err = EncodeWitness(w); err != nil {
		t.Fatal(err)
	}
	f := &Fakes{Signer: VectorSigner(), Domains: &d}
	b := newStateBroker(config, nil, f)
	up := true
	run := func(kind, now string, want string) {
		t.Helper()
		e := Event{Kind: kind, Now: now, Params: Object{}}
		f.begin(e)
		before := *f.Domains
		reply := dispatch(b, e)
		if got := reply.Answer + " " + deref(reply.Code); got != want {
			t.Fatalf("%s at %s: %s, want %s", kind, now, got, want)
		}
		tr := Transition{Event: e, Answer: reply, Before: before, After: *f.Domains, WasUp: up}
		up = tr.Up()
		if err := CheckAfter(tr); err != nil {
			t.Fatalf("%s at %s: %v", kind, now, err)
		}
	}
	run("restart", "2026-12-09T09:00:00Z", "error CLOCK_ROLLBACK")
	run("restart", "2026-12-09T09:01:00Z", "error CLOCK_ROLLBACK")
	run("qualify", "2026-12-09T09:02:00Z", "error BROKER_DOWN")
	run("restart", "2026-12-09T10:00:00Z", "recovered ")
	if f.Domains.Witness.Generation() != 4 {
		t.Fatalf("generation %d after three startups", f.Domains.Witness.Generation())
	}
	// Up again, it serves: a qualification without a record is refused
	// unsigned and changes nothing.
	run("qualify", "2026-12-09T10:01:00Z", "error MALFORMED")

	store := f.Domains.Store.Object()
	store["config"].(Object)["version"] = "restored-older"
	if f.Domains.Store, err = EncodeStore(store); err != nil {
		t.Fatal(err)
	}
	run("restart", "2026-12-09T10:02:00Z", "recovered STORE_STALE")
	run("rebuild", "2026-12-09T10:03:00Z", "recovered STORE_STALE")
}

// jsonMembers lists the member names encoding/json writes for a struct type.
func jsonMembers(t reflect.Type) []string {
	var names []string
	for f := range t.Fields() {
		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

// The core's types hold exactly the durable-field table's members, level by
// level, in both domains.
func TestStateDomainsFieldTable(t *testing.T) {
	for _, level := range []struct {
		domain domainName
		parent string
		typ    any
	}{
		{inStore, "", rbstate.StoreDoc{}},
		{inStore, "envelopes.*", rbstate.Entry{}},
		{inStore, "envelopes.*.stopped[]", rbstate.Stop{}},
		{inStore, "envelopes.*.release_plans.*", rbstate.Plan{}},
		{inStore, "envelopes.*.attempts.*", rbstate.Attempt{}},
		{inStore, "envelopes.*.attempts.*.outputs.*", rbstate.StoredOutput{}},
		{inWitness, "", rbstate.WitnessDoc{}},
		{inWitness, "policy", rbstate.Policy{}},
		{inWitness, "envelopes.*", rbstate.WitnessEntry{}},
		{inWitness, "envelopes.*.current", rbstate.Summary{}},
		{inWitness, "envelopes.*.previous", rbstate.Summary{}},
		{inWitness, "envelopes.*.pending_release", rbstate.PendingRelease{}},
	} {
		rows := slices.Sorted(maps.Keys(childFields(level.domain, level.parent)))
		if got := jsonMembers(reflect.TypeOf(level.typ)); !slices.Equal(got, rows) {
			t.Errorf("%s %q: members %v, table %v", level.domain, level.parent, got, rows)
		}
	}
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
