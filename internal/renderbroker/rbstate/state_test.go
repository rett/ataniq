package rbstate

import (
	"bytes"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"ataniq/internal/renderbroker/rbjson"
	"ataniq/internal/renderbroker/rbpack"
	"ataniq/internal/renderbroker/rbrecord"
	"ataniq/internal/renderbroker/rbsig"
)

// memory is an in-memory process environment: both domains, the clock and
// the crash boundaries, with a log of every save and boundary in order.
type memory struct {
	store, witness []byte
	now            string
	crashAt        string
	log            []string
	evidence       []Evidence
	// transport is the provider the broker reaches, nil for none.
	transport *scripted
	// onCheckpoint, when set, is told every boundary after it is logged.
	onCheckpoint func(point string)
	// fault, when set, fails one save (halt_test.go).
	fault *fault
	// loadErr, when set, fails every load of the store.
	loadErr error
	// judge, when set, takes every witness save the memory applies first,
	// as the witness process does, and refused lists what it refused.
	judge   Witness
	refused []error
}

type crash struct{}

func (m *memory) LoadStore() ([]byte, error) {
	if m.loadErr != nil {
		return nil, m.loadErr
	}
	return bytes.Clone(m.store), nil
}
func (m *memory) LoadWitness() ([]byte, error) { return bytes.Clone(m.witness), nil }
func (m *memory) SaveStore(wire []byte) error {
	if _, err := ParseStore(wire); err != nil {
		return err
	}
	apply, err := m.fault.decide()
	if !apply {
		return err
	}
	m.store = bytes.Clone(wire)
	m.log = append(m.log, "store")
	return err
}

func (m *memory) SaveWitness(wire []byte, ev Evidence) error {
	m.evidence = append(m.evidence, ev)
	if _, err := ParseWitness(wire); err != nil {
		return err
	}
	apply, err := m.fault.decide()
	if !apply {
		return err
	}
	if m.judge != nil {
		if refused := m.judge.SaveWitness(wire, ev); refused != nil {
			m.refused = append(m.refused, refused)
			return refused
		}
	}
	m.witness = bytes.Clone(wire)
	m.log = append(m.log, "witness")
	return err
}

func (m *memory) Now() string { return m.now }

func (m *memory) Checkpoint(point string) {
	m.log = append(m.log, point)
	if m.onCheckpoint != nil {
		m.onCheckpoint(point)
	}
	if point == m.crashAt {
		m.crashAt = ""
		panic(crash{})
	}
}

func (m *memory) deps() Deps {
	d := Deps{Store: m, Witness: m, Clock: m, Boundary: m, Monotonic: func() time.Time { return time.Unix(0, 0) }}
	if m.transport != nil {
		d.Transport = m.transport
	}
	return d
}

func (m *memory) docs(t *testing.T) (*StoreDoc, *WitnessDoc) {
	t.Helper()
	s, err := ParseStore(m.store)
	if err != nil {
		t.Fatal(err)
	}
	w, err := ParseWitness(m.witness)
	if err != nil {
		t.Fatal(err)
	}
	return s, w
}

func (m *memory) set(t *testing.T, s *StoreDoc, w *WitnessDoc) {
	t.Helper()
	var err error
	if s != nil {
		if m.store, err = s.Encode(); err != nil {
			t.Fatal(err)
		}
	}
	if w != nil {
		if m.witness, err = w.Encode(); err != nil {
			t.Fatal(err)
		}
	}
}

func testConfig() Config {
	terms := Terms{URL: "https://terms.test.invalid", PlanTier: "prepaid-credits", DeclaredOn: "2026-12-08"}
	return Config{
		OwnerPin:       rbsig.OwnerPin{Principal: "owner@test.invalid", KeyID: "SHA256:pin"},
		Version:        "0.0.0-test",
		InstalledPacks: map[string]string{"flux-3-1": "sha256:pack"},
		KeyEntries:     map[string]KeyEntry{"flux-prepaid-test": {Kind: "api-key", Prepaid: true, Terms: terms}},
		Limits:         Limits{DecisionBurst: 10, DecisionsPerMinute: 60, HistoryPage: 100, MaxReceiptsPerEnvelope: 4096},
	}
}

// held runs write under the write lock, as an operation runs its writes
// (clocked), at the time write itself names.
func (b *Broker) held(write func() error) error {
	b.domains.Lock()
	defer b.domains.Unlock()
	return write()
}

// envelopeAt is CommitEnvelope at now, under the write lock.
func (b *Broker) envelopeAt(id, now string, change Change) error {
	return b.held(func() error { return b.CommitEnvelope(id, now, change) })
}

// globalAt is CommitGlobal at now, under the write lock.
func (b *Broker) globalAt(now string, change Change) error {
	return b.held(func() error { return b.CommitGlobal(now, change) })
}

// newMemory holds the domains of a broker that has written nothing.
func newMemory(t *testing.T) *memory {
	t.Helper()
	s, w, err := NewDomains(testConfig())
	if err != nil {
		t.Fatal(err)
	}
	m := &memory{now: "2026-12-09T10:00:00Z"}
	m.set(t, s, w)
	return m
}

func ptr[T any](v T) *T { return &v }

func testAttempt(id string, epoch int64) Attempt {
	return Attempt{
		AttemptID: id, IntentID: "intent-1", LaunchSHA256: "sha256:launch",
		Request: rbrecord.ReceiptRequest{SHA256: "sha256:body", DeclaredSHA256: "sha256:body", LaunchSHA256: "sha256:launch"},
		Packs: rbrecord.ReceiptPacks{Generator: rbrecord.PackRef{Name: "flux-3-1", SHA256: "sha256:pack"},
			Medium: rbrecord.Medium{Name: "image", SHA256: "sha256:medium", SpecSHA256: "sha256:spec"}},
		Model: "flux-2-pro", Slots: []string{"out"}, SlotTypes: map[string][]string{"out": {"image/png"}},
		Declared: 1, Derived: 1, Reserved: 1, Called: true, Origin: "https://api.test.invalid", BodyB64: "e30=",
		Shape: Shape{Images: 1, Width: 1024, Height: 1024, Tier: 1, Derived: 1, Format: "png"}, Qualification: ptr("sha256:qual"),
		Snapshot: Snapshot{KeyLabel: "flux-prepaid-test", Terms: rbrecord.ReceiptTerms{URL: "https://terms.test.invalid",
			PlanTier: "prepaid-credits", Source: "owner-declared", DeclaredOn: "2026-12-08"}},
		Epoch: ptr(epoch), Phase: PhaseAdmitted, ResultURLs: []string{}, Readings: []rbpack.Reading{}, Outputs: map[string]StoredOutput{},
		Receipts: []int64{}, SlotsLeft: 3,
	}
}

func testEntry(id string) *Entry {
	return &Entry{
		Envelope:     json.RawMessage(`{"format":"render-envelope/1","id":"` + id + `"}`),
		OwnerPin:     rbsig.OwnerPin{Principal: "owner@test.invalid", KeyID: "SHA256:pin"},
		Digest:       ptr("sha256:env-" + id),
		RegisteredAt: "2026-12-09T09:00:00Z",
		Receipts:     []json.RawMessage{json.RawMessage(`{"format":"render-receipt/1","sequence":1,"signature":{"value":"x"}}`)},
		Counters:     rbrecord.Counters{Calls: 1, ReservedOpen: 1},
		Stopped:      []Stop{{Code: "QARGI_STOP", Sequence: 1, By: "qargi"}},
		StopNotices:  map[string]int64{"sha256:notice": 1},
		OwnerRecords: map[string]json.RawMessage{},
		Reconciles:   map[string]Checked[int64]{"sha256:rec": Valid(int64(1))},
		ReleasePlans: map[string]Plan{"sha256:rec": {OwnerRecord: "sha256:rec", Attempts: []json.RawMessage{},
			Release: Pair{2, "sha256:r2"}, Receipts: []Pair{{1, "sha256:r1"}}, Digest: "sha256:plan"}},
		Conflicts:   map[string]int64{},
		Intents:     map[string][]string{"intent-1": {"att-1"}},
		Bucket:      Valid(Bucket{Time: "2026-12-09T09:00:00Z", Tokens: 10}),
		Attempts:    map[string]Checked[Attempt]{"att-1": Valid(testAttempt("att-1", 1))},
		Quarantined: nil, Retired: nil,
	}
}

// register files envelope id through the three-step write.
func register(t *testing.T, b *Broker, id string) {
	t.Helper()
	err := b.envelopeAt(id, b.now(), func(s *StoreDoc, _ *WitnessDoc) error {
		s.Envelopes[id] = testEntry(id)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestStateDomainsRoundTrip(t *testing.T) {
	m := newMemory(t)
	b := New(m.deps())
	register(t, b, "renv-a")
	s, w := m.docs(t)
	for name, doc := range map[string]interface{ Encode() ([]byte, error) }{"store": s, "witness": w} {
		wire, err := doc.Encode()
		if err != nil {
			t.Fatal(err)
		}
		want := map[string][]byte{"store": m.store, "witness": m.witness}[name]
		if !bytes.Equal(wire, want) {
			t.Fatalf("%s does not read back byte for byte", name)
		}
	}
	e := s.Envelopes["renv-a"]
	if bad := e.Damaged(); len(bad) > 0 {
		t.Fatalf("a written entry reads back damaged: %v", bad)
	}
	a, ok, err := e.Attempt("att-1")
	if !ok || err != nil || a.Phase != PhaseAdmitted || *a.Epoch != 1 {
		t.Fatalf("attempt: %v %v %+v", ok, err, a)
	}
	if err := EnvelopeAgrees(s, w, "renv-a"); err != nil {
		t.Fatal(err)
	}
	if !PolicyAgrees(s, w) {
		t.Fatal("new domains: policy disagrees")
	}
	if bytes.Contains(m.store, []byte(`"pub_pending"`)) {
		t.Error("pub_pending is written before a refetch sets it")
	}
}

// edit decodes the store, applies f to its object form and re-encodes it
// canonically, as injected damage does.
func edit(t *testing.T, wire []byte, f func(store map[string]any)) []byte {
	t.Helper()
	o, err := rbjson.Parse(wire)
	if err != nil {
		t.Fatal(err)
	}
	f(o)
	raw, err := json.Marshal(o)
	if err != nil {
		t.Fatal(err)
	}
	c, err := rbjson.Canonicalize(raw)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func at(o map[string]any, path ...string) map[string]any {
	for _, k := range path {
		o = o[k].(map[string]any)
	}
	return o
}

func TestStateDomainsDamage(t *testing.T) {
	m := newMemory(t)
	b := New(m.deps())
	register(t, b, "renv-a")
	attempt := func(o map[string]any) map[string]any { return at(o, "envelopes", "renv-a", "attempts", "att-1") }
	for _, c := range []struct {
		name, member string
		damage       func(o map[string]any)
	}{
		{"receipt link of another type", "attempts.att-1", func(o map[string]any) { attempt(o)["receipts"] = "x" }},
		{"receipt link of another element type", "attempts.att-1", func(o map[string]any) { attempt(o)["receipts"] = []any{"1"} }},
		{"null epoch", "attempts.att-1", func(o map[string]any) { attempt(o)["epoch"] = nil }},
		{"unknown phase", "attempts.att-1", func(o map[string]any) { attempt(o)["phase"] = "finished" }},
		{"numeric job id", "attempts.att-1", func(o map[string]any) { attempt(o)["job_id"] = int64(7) }},
		{"null result addresses", "attempts.att-1", func(o map[string]any) { attempt(o)["result_urls"] = nil }},
		{"missing revision", "attempts.att-1", func(o map[string]any) { delete(attempt(o), "rev") }},
		{"member in another case", "attempts.att-1", func(o map[string]any) { attempt(o)["Phase"] = "ready" }},
		{"unknown attempt member", "attempts.att-1", func(o map[string]any) { attempt(o)["extra"] = true }},
		{"output of another shape", "attempts.att-1", func(o map[string]any) {
			attempt(o)["outputs"] = map[string]any{"out": map[string]any{"size": "1"}}
		}},
		{"attempt that is not an object", "attempts.att-1", func(o map[string]any) { at(o, "envelopes", "renv-a", "attempts")["att-1"] = int64(1) }},
		{"boolean index", "reconciles.sha256:rec", func(o map[string]any) { at(o, "envelopes", "renv-a", "reconciles")["sha256:rec"] = true }},
		{"bucket of another shape", "bucket", func(o map[string]any) { at(o, "envelopes", "renv-a")["bucket"] = map[string]any{"tokens": int64(5)} }},
	} {
		t.Run(c.name, func(t *testing.T) {
			damaged := edit(t, m.store, c.damage)
			s, err := ParseStore(damaged)
			if err != nil {
				t.Fatalf("a damaged value must be kept, not refused whole: %v", err)
			}
			wire, err := s.Encode()
			if err != nil || !bytes.Equal(wire, damaged) {
				t.Fatalf("damaged store does not read back byte for byte: %v", err)
			}
			bad := s.Envelopes["renv-a"].Damaged()
			if len(bad) != 1 || !strings.HasPrefix(bad[0], c.member+": ") {
				t.Fatalf("damaged members %v, want %s", bad, c.member)
			}
			_, w := m.docs(t)
			if EnvelopeAgrees(s, w, "renv-a") == nil {
				t.Fatal("a damaged entry agrees with the witness")
			}
			if code := Gate(s, w, "renv-a", m.now); code != rbrecord.StoreStale {
				t.Fatalf("gate %q, want STORE_STALE", code)
			}
		})
	}
}

func TestStateDomainsRefused(t *testing.T) {
	m := newMemory(t)
	register(t, New(m.deps()), "renv-a")
	entry := func(o map[string]any) map[string]any { return at(o, "envelopes", "renv-a") }
	for name, damage := range map[string]func(o map[string]any){
		"unknown member":          func(o map[string]any) { o["extra"] = true },
		"missing member":          func(o map[string]any) { delete(o, "fenced") },
		"null collection":         func(o map[string]any) { o["envelopes"] = nil },
		"null entry":              func(o map[string]any) { at(o, "envelopes")["renv-a"] = nil },
		"counter of another type": func(o map[string]any) { at(entry(o), "counters")["calls"] = "1" },
		"null digest":             func(o map[string]any) { entry(o)["digest"] = nil },
		"retired copy shape":      func(o map[string]any) { entry(o)["retired"] = "renv-b" },
		"limit missing":           func(o map[string]any) { delete(at(o, "config", "limits"), "history_page") },
	} {
		if _, err := ParseStore(edit(t, m.store, damage)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if _, err := ParseStore(append([]byte(" "), m.store...)); err == nil {
		t.Error("accepted bytes that are not canonical")
	}
	if _, err := ParseWitness(edit(t, m.witness, func(o map[string]any) { o["extra"] = int64(1) })); err == nil {
		t.Error("witness: accepted an unknown member")
	}
	if _, err := ParseWitness(edit(t, m.witness, func(o map[string]any) {
		at(o, "envelopes", "renv-a", "current")["stops"] = []any{[]any{int64(1)}}
	})); err == nil {
		t.Error("witness: accepted a stop that is not a pair")
	}
	// A dropped digest is damage the schema allows; the entry then has no
	// summary.
	s, err := ParseStore(edit(t, m.store, func(o map[string]any) { delete(entry(o), "digest") }))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Summarize("renv-a", s.Envelopes["renv-a"]); err == nil {
		t.Error("summarized an entry without its digest")
	}
}

func TestStateThreeStepWrite(t *testing.T) {
	m := newMemory(t)
	b := New(m.deps())
	register(t, b, "renv-a")
	if want := []string{"witness", AfterPrepare, "store", AfterStore, "witness"}; !slices.Equal(m.log, want) {
		t.Fatalf("write order %v, want %v", m.log, want)
	}
	s, w := m.docs(t)
	we := w.Envelopes["renv-a"]
	if we.Current == nil || !we.Current.Committed || we.Previous != nil {
		t.Fatalf("registration summary: %+v", we)
	}
	if *w.LastTime != m.now || *s.LastTime != m.now {
		t.Fatal("a witnessed write did not raise the clock floor and its copy")
	}
	first := *we.Current

	// A crash at the prepare boundary leaves the prepared summary and the
	// store as it was.
	storeBefore := m.store
	m.now, m.crashAt, m.log = "2026-12-09T10:01:00Z", AfterPrepare, nil
	bump := func(s *StoreDoc, _ *WitnessDoc) error {
		s.Envelopes["renv-a"].Counters.Calls++
		return nil
	}
	func() {
		defer func() {
			if _, ok := recover().(crash); !ok {
				t.Fatal("no crash at the prepare boundary")
			}
		}()
		_ = b.envelopeAt("renv-a", m.now, bump)
	}()
	if !bytes.Equal(m.store, storeBefore) {
		t.Fatal("the store changed before its commit")
	}
	_, w = m.docs(t)
	we = w.Envelopes["renv-a"]
	if we.Current.Committed || we.Current.Counters.Calls != 2 || !SameSummary(*we.Previous, first) || *w.LastTime != m.now {
		t.Fatalf("prepared entry: %+v, previous %+v", we.Current, we.Previous)
	}

	// A crash at the store boundary leaves the store committed and the
	// summary prepared: it is then equal to the store.
	m.now, m.crashAt = "2026-12-09T10:02:00Z", AfterStore
	m.set(t, nil, func() *WitnessDoc { // restore the committed witness
		_, w := m.docs(t)
		w.Envelopes["renv-a"].Current, w.Envelopes["renv-a"].Previous = &first, nil
		return w
	}())
	func() {
		defer func() { recover() }()
		_ = b.envelopeAt("renv-a", m.now, bump)
	}()
	s, w = m.docs(t)
	if w.Envelopes["renv-a"].Current.Committed || s.Envelopes["renv-a"].Counters.Calls != 2 {
		t.Fatal("after the store commit: want the store committed and the summary prepared")
	}
	summary, _ := Summarize("renv-a", s.Envelopes["renv-a"])
	if !SameSummary(summary, *w.Envelopes["renv-a"].Current) {
		t.Fatal("the prepared summary is not the post-commit summary")
	}

	// A refused change writes nothing.
	m.log = nil
	refuse := errors.New("refused")
	if err := b.envelopeAt("renv-a", m.now, func(*StoreDoc, *WitnessDoc) error { return refuse }); !errors.Is(err, refuse) || len(m.log) > 0 {
		t.Fatalf("refused change: %v, wrote %v", err, m.log)
	}
	// So does a change that leaves the entry without a summary.
	if err := b.envelopeAt("renv-a", m.now, func(s *StoreDoc, _ *WitnessDoc) error {
		s.Envelopes["renv-a"].Digest = nil
		return nil
	}); err == nil || len(m.log) > 0 {
		t.Fatalf("unsummarizable change: %v, wrote %v", err, m.log)
	}
}

func TestStateClockFloor(t *testing.T) {
	m := newMemory(t)
	b := New(m.deps())
	register(t, b, "renv-a")
	m.log = nil
	err := b.envelopeAt("renv-a", "2026-12-09T09:59:59Z", func(*StoreDoc, *WitnessDoc) error { return nil })
	if !errors.Is(err, ErrClockRollback) || len(m.log) > 0 {
		t.Fatalf("write behind the floor: %v, wrote %v", err, m.log)
	}
	if err := b.globalAt("2026-12-09T09:59:59Z", func(*StoreDoc, *WitnessDoc) error { return nil }); !errors.Is(err, ErrClockRollback) {
		t.Fatalf("global write behind the floor: %v", err)
	}
	// The floor is the witness's last_time alone: the store's copy decides
	// nothing.
	s, w := m.docs(t)
	s.LastTime = ptr("2030-01-01T00:00:00Z")
	if Behind(w, m.now) || Gate(s, w, "renv-a", m.now) != "" {
		t.Fatal("the store's last_time decided the floor")
	}
	w.LastTime = ptr("2026-12-09T10:00:01Z")
	if !Behind(w, m.now) || Gate(s, w, "renv-a", m.now) != rbrecord.ClockRollback {
		t.Fatal("the witnessed floor did not decide")
	}
	if Behind(w, "2026-12-09T10:00:01Z") {
		t.Fatal("a clock at the floor is behind it")
	}
	if !Behind(&WitnessDoc{}, "not a time") || Behind(&WitnessDoc{}, m.now) {
		t.Fatal("no floor: only an unreadable clock is behind")
	}
}

func TestStateCommitGlobal(t *testing.T) {
	m := newMemory(t)
	b := New(m.deps())
	addQual := func(s *StoreDoc, _ *WitnessDoc) error {
		s.Qualifications["sha256:q1"] = json.RawMessage(`{"format":"render-qualify/1"}`)
		return nil
	}
	if err := b.globalAt(m.now, addQual); err != nil {
		t.Fatal(err)
	}
	s, w := m.docs(t)
	if !PolicyAgrees(s, w) || len(w.Policy.Qualifications) != 1 {
		t.Fatal("an agreeing global write did not carry the policy to the witness")
	}
	// Under a disagreement a change of the policy is refused unless it
	// restores agreement, and never changes the witnessed policy.
	s.Config.Version = "restored-older"
	m.set(t, s, nil)
	witnessed := w.Policy
	if err := b.globalAt(m.now, addQual); err != nil {
		t.Fatalf("a change that leaves the policy as it was: %v", err)
	}
	if err := b.globalAt(m.now, func(s *StoreDoc, _ *WitnessDoc) error {
		delete(s.Qualifications, "sha256:q1")
		return nil
	}); !errors.Is(err, ErrPolicyStale) {
		t.Fatalf("a step away from the witness: %v", err)
	}
	if err := b.globalAt(m.now, func(s *StoreDoc, _ *WitnessDoc) error {
		s.Config = testConfig()
		return nil
	}); err != nil {
		t.Fatalf("a step that restores agreement: %v", err)
	}
	s, w = m.docs(t)
	if !PolicyAgrees(s, w) || !samePolicy(w.Policy, witnessed) {
		t.Fatal("the restoring step changed the witnessed policy")
	}
}

func code(a Answer) rbrecord.Code {
	if a.Code == nil {
		return ""
	}
	return *a.Code
}

func TestStateStartup(t *testing.T) {
	m := newMemory(t)
	b := New(m.deps())
	if b.Generation() != 1 || b.Down() {
		t.Fatal("the first process runs up on the witness's first generation")
	}
	if err := b.globalAt(m.now, func(*StoreDoc, *WitnessDoc) error { return nil }); err != nil {
		t.Fatal(err)
	}

	// Behind the witnessed floor: CLOCK_ROLLBACK, down, and nothing but the
	// generation changes. A second refused startup takes another.
	storeBefore, witnessBefore := m.store, m.witness
	m.now = "2026-12-09T09:30:00Z"
	for want := int64(2); want <= 3; want++ {
		a := b.Restart()
		if a.Kind != "error" || code(a) != rbrecord.ClockRollback || !b.Down() || b.Generation() != want {
			t.Fatalf("refused startup: %+v, down %v, generation %d", a, b.Down(), b.Generation())
		}
		if !bytes.Equal(m.store, storeBefore) {
			t.Fatal("a refused startup changed the store")
		}
		_, w := m.docs(t)
		w.Generation = 1
		if got, _ := w.Encode(); !bytes.Equal(got, witnessBefore) {
			t.Fatal("a refused startup changed the witness beyond the generation")
		}
	}
	for name, a := range map[string]Answer{
		"qualify": b.Qualify(nil), "execute": b.Execute("renv-a", "att-1"), "complete": b.Complete("i3-op1"),
	} {
		if code(a) != rbrecord.BrokerDown {
			t.Errorf("down broker answered %s with %q", name, code(a))
		}
	}

	// A sound clock starts it up.
	m.now = "2026-12-09T10:05:00Z"
	if a := b.Restart(); a.Kind != "recovered" || a.Code != nil || b.Down() || b.Generation() != 4 {
		t.Fatalf("startup: %+v", a)
	}

	// A policy disagreement: recovered STORE_STALE, the per-envelope checks
	// deferred, the copies rewritten and fenced recomputed.
	register(t, b, "renv-a")
	register(t, b, "renv-b")
	s, w := m.docs(t)
	w.Envelopes["renv-a"].Quarantine = ptr("STORE_STALE")
	s.Envelopes["renv-a"].Quarantined = ptr("FORGED")
	s.Envelopes["renv-a"].Retired = &RetiredCopy{By: "renv-x"}
	delete(s.Envelopes, "renv-b")
	s.Fenced["renv-junk"] = ""
	s.Config.Version = "restored-older"
	m.set(t, s, w)
	a := b.Restart()
	if a.Kind != "recovered" || code(a) != rbrecord.StoreStale || b.Down() || !b.Deferred() {
		t.Fatalf("policy-stale startup: %+v, deferred %v", a, b.Deferred())
	}
	s, w = m.docs(t)
	if e := s.Envelopes["renv-a"]; !CopiesAgree(e, w.Envelopes["renv-a"]) {
		t.Fatalf("copies not rewritten: %v %v", e.Quarantined, e.Retired)
	}
	if len(s.Fenced) != 1 || s.Fenced["renv-b"] != "sha256:env-renv-b" {
		t.Fatalf("fenced %v, want the witnessed id without a store entry", s.Fenced)
	}
	if code := Gate(s, w, "renv-a", m.now); code != rbrecord.Quarantined {
		t.Fatalf("gate %q: the witnessed quarantine decides", code)
	}

	// Once the policy agrees, the per-envelope checks run: the witnessed
	// quarantine of renv-a holds and renv-b stays fenced.
	s.Config = testConfig()
	m.set(t, s, nil)
	a = b.Restart()
	if a.Kind != "recovered" || code(a) != rbrecord.Quarantined || b.Down() || b.Deferred() {
		t.Fatalf("startup with envelopes: %+v", a)
	}
	s, w = m.docs(t)
	if q := w.Envelopes["renv-a"].Quarantine; q == nil || *q != "STORE_STALE" || len(s.Fenced) != 1 {
		t.Fatalf("quarantine %v, fenced %v", q, s.Fenced)
	}
}

func TestStateHandles(t *testing.T) {
	m := newMemory(t)
	b := New(m.deps())
	d := Deferred{Envelope: "renv-a", Attempt: "att-1", Rev: 1, Phase: PhaseUncertain}
	h1, h2 := b.Issue(d), b.Issue(d)
	if h1 != "i1-op1" || h2 != "i1-op2" {
		t.Fatalf("handles %s %s", h1, h2)
	}
	if got, c := b.Handle(h1); c != "" || got != d {
		t.Fatalf("own handle: %v %q", got, c)
	}
	for _, h := range []string{"i2-op1", "i1-op3", "i1-op0", "i01-op1", "x1-op1", "i1-op1 ", ""} {
		if _, c := b.Handle(h); c != rbrecord.StaleOperation {
			t.Errorf("%q: %q, want STALE_OPERATION", h, c)
		}
	}
	b.Close(h1)
	if _, c := b.Handle(h1); c != rbrecord.StaleOperation {
		t.Error("a closed handle is still served")
	}
	if a := b.Restart(); a.Kind != "recovered" {
		t.Fatal(a)
	}
	if _, c := b.Handle(h2); c != rbrecord.StaleOperation {
		t.Error("a handle from the process before the restart is served")
	}
	if h := b.Issue(d); h != "i2-op1" {
		t.Fatalf("new process handle %s", h)
	}
	// A new process built from the domains alone starts at its own
	// generation and serves no handle of another.
	c := New(m.deps())
	if a := c.Restart(); a.Kind != "recovered" || c.Generation() != 3 {
		t.Fatal(a)
	}
	if _, code := c.Handle("i2-op1"); code != rbrecord.StaleOperation {
		t.Error("a fresh process served another's handle")
	}
	b.Crash()
	if a := b.Complete("i2-op1"); code(a) != rbrecord.BrokerDown {
		t.Errorf("a crashed process answered %q", code(a))
	}
}

func TestStateLookupSlot(t *testing.T) {
	m := newMemory(t)
	b := New(m.deps())
	register(t, b, "renv-a")
	register(t, b, "renv-b")
	s, w := m.docs(t)
	s.Envelopes["renv-b"] = s.Envelopes["renv-a"] // misfile_envelope
	delete(s.Envelopes, "renv-a")                 // a fenced id
	s.Envelopes["renv-c"] = testEntry("renv-c")   // stored, never witnessed
	for id, want := range map[string]SlotResult{"renv-a": SlotFenced, "renv-b": SlotMisfiled, "renv-c": SlotFound, "renv-z": SlotUnknown} {
		e, got := LookupSlot(s, w, id)
		if got != want || (got == SlotFound) != (e != nil) {
			t.Errorf("%s: %v, want %v", id, got, want)
		}
	}
	if SlotMisfiled.Code() != rbrecord.StoreStale || SlotFenced.Code() != rbrecord.StoreStale ||
		SlotUnknown.Code() != rbrecord.EnvelopeUnknown || SlotFound.Code() != "" {
		t.Error("slot codes")
	}
	// The unwitnessed entry is found but disagrees with the witness.
	if Gate(s, w, "renv-c", m.now) != rbrecord.StoreStale {
		t.Error("an unwitnessed entry passed the gate")
	}
}

func TestStateGate(t *testing.T) {
	m := newMemory(t)
	b := New(m.deps())
	register(t, b, "renv-a")
	s, w := m.docs(t)
	if c := Gate(s, w, "renv-a", m.now); c != "" {
		t.Fatalf("agreeing envelope: %q", c)
	}
	we := w.Envelopes["renv-a"]
	behind := "2026-12-09T09:00:00Z"
	steps := []struct {
		apply func()
		want  rbrecord.Code
	}{
		{func() { s.Config.Version = "other" }, rbrecord.StoreStale},
		{func() { s.Config = testConfig(); s.Envelopes["renv-a"].Counters.Settled = 5 }, rbrecord.StoreStale},
		{func() {
			s.Envelopes["renv-a"].Counters.Settled = 0
			s.Envelopes["renv-a"].Quarantined = ptr("STORE_STALE")
		}, rbrecord.StoreStale},
		{func() { s.Envelopes["renv-a"].Quarantined = nil; we.PendingRelease = &PendingRelease{} }, rbrecord.Quarantined},
		{func() { we.PendingRelease = nil; we.Quarantine = ptr("STORE_STALE") }, rbrecord.Quarantined},
		{func() { m.now = behind }, rbrecord.ClockRollback},
		{func() { we.Retired = ptr("renv-b") }, rbrecord.Retired},
	}
	for i, step := range steps {
		step.apply()
		if c := Gate(s, w, "renv-a", m.now); c != step.want {
			t.Fatalf("step %d: %q, want %q", i, c, step.want)
		}
	}
}

func TestStateExecute(t *testing.T) {
	m := newMemory(t)
	b := New(m.deps())
	register(t, b, "renv-a")
	register(t, b, "renv-b")
	// The test attempt is a deferred admission of this process, which holds
	// its wall clock.
	b.keepWallClock("renv-a", "att-1", 60)
	// The test entry's stored envelope is no envelope record, so the
	// send-time recheck cannot read it: damage. TestExecute runs real
	// admissions.
	if a := b.Execute("renv-a", "att-1"); code(a) != rbrecord.StoreStale {
		t.Fatalf("current admission: %+v", a)
	}
	if a := b.Execute("renv-a", "att-2"); code(a) != rbrecord.AttemptUnknown {
		t.Fatalf("unknown attempt: %+v", a)
	}
	if a := b.Execute("renv-z", "att-1"); code(a) != rbrecord.EnvelopeUnknown {
		t.Fatalf("unknown envelope: %+v", a)
	}
	s, _ := m.docs(t)
	s.Envelopes["renv-b"] = s.Envelopes["renv-a"]
	m.set(t, s, nil)
	if a := b.Execute("renv-b", "att-1"); code(a) != rbrecord.StoreStale {
		t.Fatalf("misfiled slot: %+v", a)
	}
	m.now = "2026-12-09T09:00:00Z"
	if a := b.Execute("renv-a", "att-1"); code(a) != rbrecord.ClockRollback {
		t.Fatalf("behind the floor: %+v", a)
	}
	m.now = "2026-12-09T10:10:00Z"
	// A process of a later generation refuses the earlier admission. (A
	// startup would freeze the test entries, whose stored envelope is no
	// record, so the process is built on generation 2 directly.)
	_, w := m.docs(t)
	w.Generation = 2
	m.set(t, nil, w)
	b = New(m.deps())
	if b.Generation() != 2 {
		t.Fatalf("generation %d", b.Generation())
	}
	if a := b.Execute("renv-a", "att-1"); code(a) != rbrecord.StaleOperation {
		t.Fatalf("admission of an earlier process: %+v", a)
	}
	m.store = edit(t, m.store, func(o map[string]any) {
		at(o, "envelopes", "renv-a", "attempts", "att-1")["epoch"] = "2"
	})
	if a := b.Execute("renv-a", "att-1"); code(a) != rbrecord.StoreStale {
		t.Fatalf("damaged attempt: %+v", a)
	}
}

func TestStateComplete(t *testing.T) {
	m := newMemory(t)
	b := New(m.deps())
	register(t, b, "renv-a")
	h := b.Issue(Deferred{Envelope: "renv-a", Attempt: "att-1", Rev: 0, Phase: PhaseAdmitted})
	// A handle of a phase no operation continues completes nothing.
	if a := b.Complete(h); code(a) != rbrecord.StaleOperation {
		t.Fatalf("own handle: %+v", a)
	}
	// A handle completes once.
	if a := b.Complete(h); code(a) != rbrecord.StaleOperation {
		t.Fatalf("completed handle: %+v", a)
	}
	m.now = "2026-12-09T09:00:00Z"
	h = b.Issue(Deferred{Envelope: "renv-a", Attempt: "att-1", Rev: 0, Phase: PhaseUncertain})
	if a := b.Complete(h); code(a) != rbrecord.ClockRollback {
		t.Fatalf("behind the floor: %+v", a)
	}
	if a := b.Complete("i9-op1"); code(a) != rbrecord.StaleOperation {
		t.Fatalf("foreign handle: %+v", a)
	}
	gone := b.Issue(Deferred{Envelope: "renv-a", Attempt: "att-9"})
	if a := b.Complete(gone); code(a) != rbrecord.StoreStale {
		t.Fatalf("handle whose attempt is gone: %+v", a)
	}
}

// What a later row builds answers NOT_IMPLEMENTED: an unsigned error that is
// not a section 10 code, so no vector answer can match it.
func TestStateNotImplemented(t *testing.T) {
	a := notImplemented("startup checks")
	if a.Kind != "error" || code(a) != NotImplemented || !errors.Is(a.Err, ErrNotImplemented) ||
		!strings.Contains(a.Err.Error(), "startup checks") {
		t.Errorf("%+v", a)
	}
	if a.Receipts == nil || a.Returned == nil || len(a.Receipts)+len(a.Returned) > 0 {
		t.Error("an unsigned answer carries empty receipts and returned")
	}
	if NotImplemented.Listed() {
		t.Fatal("NOT_IMPLEMENTED is a section 10 code")
	}
}

func TestStateSerialize(t *testing.T) {
	b := New(newMemory(t).deps())
	var wg sync.WaitGroup
	var mu sync.Mutex
	inside, most := 0, 0
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer b.Serialize("renv-a")()
			mu.Lock()
			inside++
			most = max(most, inside)
			mu.Unlock()
			mu.Lock()
			inside--
			mu.Unlock()
		}()
	}
	wg.Wait()
	if most != 1 {
		t.Fatalf("%d operations on one envelope ran together", most)
	}
}
