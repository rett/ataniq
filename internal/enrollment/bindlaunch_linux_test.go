package enrollment

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"ataniq/internal/assignment/launchrec"
	cp "ataniq/internal/checkpoint"
)

func init() {
	addLaunchLogCases(
		launchLogCase{"CutBeforeAppend", testCutBeforeAppend},
		launchLogCase{"LostReplySameRecord", testLostReplySameRecord},
		launchLogCase{"ConflictingRetry", testConflictingRetry},
		launchLogCase{"ConflictingDecision", testConflictingDecision},
		launchLogCase{"SerializedWithAppendAndAdvance", testSerializedWithAppendAndAdvance},
		launchLogCase{"StoppedStoreIssuesNothing", testStoppedStoreIssuesNothing},
		launchLogCase{"BusyAfterThreeSeconds", testBusyAfterThreeSeconds},
		launchLogCase{"StoreFillsRecord", testStoreFillsRecord},
		launchLogCase{"LookupAndSince", testLookupAndSince},
		launchLogCase{"LogReplacedStops", testLogReplacedStops},
	)
}

// armedCut is a cut that is off until the test arms it, so that the setup of a
// case, which visits the same boundaries, is not cut.
type armedCut struct {
	point string
	armed bool
}

func (c *armedCut) After(point string) error {
	if c.armed && point == c.point {
		return errCut
	}
	return nil
}

// never is a timer that does not fire.
func never(time.Duration) <-chan time.Time { return nil }

// body is a bind-launch request body: the ID, the members the digest covers,
// and a seq the digest leaves out. A modifier changes a member or drops one.
func (l *lfix) body(id string, mods ...func(map[string]any)) []byte {
	m := map[string]any{
		"request_id":     id,
		"profile_digest": hexOf("b0b1b2b3", 64),
		"decision": map[string]any{"card_id": "cc-20261128-0001", "card_sha256": hexOf("5c1d9e07", 64),
			"decided_at": "2026-11-28T10:45:01Z", "kind": "seat-start"},
		"seq": "9",
	}
	for _, mod := range mods {
		mod(m)
	}
	raw, err := json.Marshal(m)
	if err != nil {
		panic(err)
	}
	return raw
}

// issuer is an IssueFunc that counts its calls and returns the fixture's draft
// for a project's lead, naming the lead's previous launch in supersedes as the
// home service does.
func (l *lfix) issuer(project string, calls *int) IssueFunc {
	return func(v IssueView) (launchrec.Record, error) {
		if calls != nil {
			*calls++
		}
		d := l.draft(project)
		if prev, ok := v.Launches.Latest(d.Key, d.Role); ok {
			d.Supersedes = &launchrec.Supersedes{LaunchIntent: prev.LaunchIntent, Outcome: "stopped", RoleEpoch: prev.RoleEpoch}
		}
		return d, nil
	}
}

// ready gives the store one ledger event, if it has none, and a witness view.
func (l *lfix) ready(t *testing.T, s *Store) {
	t.Helper()
	led, err := s.Ledger()
	check(t, err)
	if led.Checkpoint().Sequence == 0 {
		check(t, appendOnly(l.ctx, s, l.seed(t, s, "project")))
	}
	_, err = s.WitnessView(l.ctx, cp.ID{})
	check(t, err)
}

// readyOpen opens a store, with a fault, and makes it ready.
func (l *lfix) readyOpen(t *testing.T, fault Fault) *Store {
	t.Helper()
	s := l.open(t, fault)
	l.ready(t, s)
	return s
}

func (l *lfix) tryBind(s *Store, id, project string, calls *int, mods ...func(map[string]any)) ([]byte, error) {
	return s.BindLaunch(l.ctx, LaunchRequest{ID: id, Body: l.body(id, mods...)}, l.issuer(project, calls))
}

// bindOK binds and checks the record the store returns.
func (l *lfix) bindOK(t *testing.T, s *Store, id, project string, mods ...func(map[string]any)) launchrec.Verified {
	t.Helper()
	line, err := l.tryBind(s, id, project, nil, mods...)
	check(t, err)
	return l.verify(t, line)
}

// verify is what the launcher does with a line it is handed: the record must
// pass VerifyForStop under the pinned home key.
func (l *lfix) verify(t *testing.T, line []byte) launchrec.Verified {
	t.Helper()
	lg, _ := l.readLog(t)
	v, err := launchrec.VerifyForStop(line, launchrec.Expect{HomeKey: pub(l.home), LogID: lg.Header().LogID,
		Authority: testHolderAuth, Incarnation: testHolderInc, BootID: testBoot})
	check(t, err)
	return v
}

func (l *lfix) records(t *testing.T) int {
	t.Helper()
	lg, _ := l.readLog(t)
	n, _ := lg.Head()
	return int(n)
}

func (l *lfix) headFile(t *testing.T) cp.LaunchHead {
	t.Helper()
	h, ok := parseLaunchHead(contents(t, l.headPath()))
	if !ok {
		t.Fatal("the head file does not parse")
	}
	return h
}

func testCutBeforeAppend(t *testing.T) {
	l := newLfix(t)
	fault := &armedCut{point: "launch.sealed"}
	s := l.readyOpen(t, fault)
	fault.armed = true
	header := contents(t, l.logPath())
	h0 := l.headFile(t)
	id := reqID(1)
	calls := 0
	_, err := l.tryBind(s, id, "project", &calls)
	want(t, err, Interrupted)
	if !errors.Is(err, errCut) || calls != 1 {
		t.Fatal("missed the boundary", err, calls)
	}
	// The store is stopped, and the log is the header only.
	_, err = l.tryBind(s, reqID(2), "project", &calls)
	want(t, err, Closed)
	if calls != 1 {
		t.Fatal("a stopped store asked for a draft")
	}
	if !bytes.Equal(contents(t, l.logPath()), header) || l.headFile(t) != h0 || h0.Sequence != 0 {
		t.Fatal("a cut at the seal changed the files")
	}
	_, _, _, err = s.LookupLaunch(l.ctx, id)
	want(t, err, Closed)

	// After a restart the same request ID is the first record.
	s = l.reopen(t, s)
	l.ready(t, s)
	v := l.bindOK(t, s, id, "project")
	if v.Sequence != 1 || l.records(t) != 1 {
		t.Fatalf("sequence %d", v.Sequence)
	}
}

func testLostReplySameRecord(t *testing.T) {
	l := newLfix(t)
	fault := &armedCut{point: "launch-head.rename-synced"}
	s := l.readyOpen(t, fault)
	fault.armed = true
	id := reqID(1)
	_, err := l.tryBind(s, id, "project", nil)
	want(t, err, Interrupted)
	// Both files are on disk: only the reply was lost.
	stored := bytes.SplitAfter(contents(t, l.logPath()), []byte("\n"))[1]
	if l.records(t) != 1 || l.headFile(t).Sequence != 1 {
		t.Fatal("the record and the head file were not both written")
	}

	s = l.reopen(t, s)
	calls := 0
	// No view is installed after a restart: a known ID is answered first.
	line, err := l.tryBind(s, id, "project", &calls)
	check(t, err)
	if !bytes.Equal(line, stored) || calls != 0 || l.records(t) != 1 {
		t.Fatal("the retry did not return the stored record without issuing", calls)
	}

	// In one process, with no cut, a repeat does the same, also after another
	// record was issued in between.
	l.ready(t, s)
	other := l.bindOK(t, s, reqID(2), "other")
	again, err := l.tryBind(s, id, "project", &calls)
	check(t, err)
	if !bytes.Equal(again, stored) || calls != 0 {
		t.Fatal("a repeat after another record differs")
	}
	if l.records(t) != 2 || other.Sequence != 2 {
		t.Fatal("records", l.records(t), other.Sequence)
	}
	// Whatever has changed since: the view is gone, the store is fenced off the
	// row's phase; the stored record is the answer.
	s.view = nil
	again, err = l.tryBind(s, id, "project", &calls)
	check(t, err)
	if !bytes.Equal(again, stored) || calls != 0 {
		t.Fatal("a repeat without a view differs")
	}
}

func testConflictingRetry(t *testing.T) {
	l := newLfix(t)
	s := l.readyOpen(t, nil)
	id := reqID(1)
	first := l.bindOK(t, s, id, "project")
	calls := 0
	_, err := l.tryBind(s, id, "project", &calls, func(m map[string]any) { m["profile_digest"] = hexOf("c0c1c2c3", 64) })
	want(t, err, RequestConflict)
	if calls != 0 || l.records(t) != 1 {
		t.Fatal("a conflicting retry issued", calls)
	}
	// A seq is not covered: the same request with another seq is the same.
	line, err := l.tryBind(s, id, "project", &calls, func(m map[string]any) { m["seq"] = "10" })
	check(t, err)
	if !bytes.Equal(line, first.Line) || calls != 0 {
		t.Fatal("seq changed the digest")
	}
}

func testConflictingDecision(t *testing.T) {
	l := newLfix(t)
	s := l.readyOpen(t, nil)
	id := reqID(1)
	l.bindOK(t, s, id, "project")
	for name, mod := range map[string]func(map[string]any){
		"another card hash": func(m map[string]any) { m["decision"].(map[string]any)["card_sha256"] = hexOf("6d2eaf18", 64) },
		"null":              func(m map[string]any) { m["decision"] = nil },
		"no decision":       func(m map[string]any) { delete(m, "decision") },
	} {
		calls := 0
		_, err := l.tryBind(s, id, "project", &calls, mod)
		want(t, err, RequestConflict)
		if calls != 0 || l.records(t) != 1 {
			t.Fatal(name, "issued", calls)
		}
	}
}

func testSerializedWithAppendAndAdvance(t *testing.T) {
	// (a) An advance holds the store lock across its witness call. A bind that
	// arrives meanwhile issues only after the advance, on the advanced ledger.
	t.Run("the advance first", func(t *testing.T) {
		l := newLfix(t)
		p := newProbe(t, l.fixture)
		s := l.readyOpen(t, nil)
		s.timer = never
		e := l.seed(t, s, "second")
		h := p.holdNext("advance")
		advDone := make(chan error, 1)
		go func() { advDone <- appendOnly(l.ctx, s, e) }()
		<-h.entered

		var line []byte
		bindDone := make(chan error, 1)
		go func() {
			var err error
			line, err = s.BindLaunch(l.ctx, LaunchRequest{ID: reqID(1), Body: l.body(reqID(1))}, func(v IssueView) (launchrec.Record, error) {
				p.log("issue")
				return l.draft("project"), nil
			})
			bindDone <- err
		}()
		yield()
		if p.count("issue") != 0 {
			t.Fatal("issued while the advance was in flight")
		}
		p.log("advance-released")
		close(h.release)
		check(t, <-advDone)
		check(t, <-bindDone)
		ev := p.seen()
		if slices.Index(ev, "advance-released") > slices.Index(ev, "issue") || slices.Index(ev, "issue") < 0 {
			t.Fatalf("order %q", ev)
		}
		v := l.verify(t, line)
		at := l.state(t).Head
		if at.Sequence != 2 || v.Ledger.Sequence != 2 || v.Ledger.Digest != at.Digest {
			t.Fatalf("the record names ledger %+v, the advanced one is %+v", v.Ledger, at)
		}
	})

	// (b) A bind inside issue holds the store lock. An advance that arrives
	// meanwhile calls nothing at the witness until it is over, and the record
	// names the earlier checkpoint.
	t.Run("the bind first", func(t *testing.T) {
		l := newLfix(t)
		p := newProbe(t, l.fixture)
		s := l.readyOpen(t, nil)
		e := l.seed(t, s, "second")
		before := p.seen()
		entered, gate := make(chan struct{}), make(chan struct{})
		var line []byte
		bindDone := make(chan error, 1)
		go func() {
			var err error
			line, err = s.BindLaunch(l.ctx, LaunchRequest{ID: reqID(1), Body: l.body(reqID(1))}, func(v IssueView) (launchrec.Record, error) {
				close(entered)
				<-gate
				return l.draft("project"), nil
			})
			bindDone <- err
		}()
		<-entered
		advDone := make(chan error, 1)
		go func() { advDone <- appendOnly(l.ctx, s, e) }()
		yield()
		if got := p.seen(); !slices.Equal(got, before) {
			t.Fatalf("the advance called the witness during the bind: %q", got[len(before):])
		}
		close(gate)
		check(t, <-bindDone)
		check(t, <-advDone)
		v := l.verify(t, line)
		if v.Ledger.Sequence != 1 {
			t.Fatalf("the record names ledger sequence %d, the earlier checkpoint is 1", v.Ledger.Sequence)
		}
		if l.state(t).Head.Sequence != 2 {
			t.Fatal("the advance did not commit")
		}
	})
}

func testStoppedStoreIssuesNothing(t *testing.T) {
	l := newLfix(t)
	fault := &armedCut{point: "append.dir-synced"}
	s := l.readyOpen(t, fault)
	first := l.bindOK(t, s, reqID(1), "project")
	head, err := s.LaunchHead()
	check(t, err)
	fault.armed = true

	// The advance is interrupted after its record was appended: the store stops.
	want(t, appendOnly(l.ctx, s, l.seed(t, s, "second")), Interrupted)
	calls := 0
	_, err = l.tryBind(s, reqID(2), "project", &calls)
	want(t, err, Closed)
	if calls != 0 || l.records(t) != 1 {
		t.Fatal("a stopped store issued", calls)
	}
	if got, err := s.LaunchHead(); err != nil || got != head || l.headFile(t) != head {
		t.Fatal("the head moved", got, err)
	}

	// Reads answer: the records are the home's own signed ones.
	line, got, found, err := s.LookupLaunch(l.ctx, reqID(1))
	check(t, err)
	if !found || !bytes.Equal(line, first.Line) || got != head {
		t.Fatal("lookup on a stopped store")
	}
	lines, got, err := s.LaunchesSince(l.ctx, 0, 10)
	check(t, err)
	if len(lines) != 1 || got != head {
		t.Fatal("since on a stopped store")
	}
	lines, _, err = s.LatestLaunches(l.ctx)
	check(t, err)
	if len(lines) != 1 {
		t.Fatal("latest on a stopped store")
	}

	check(t, s.Close())
	_, _, _, err = s.LookupLaunch(l.ctx, reqID(1))
	want(t, err, Closed)
	_, _, err = s.LaunchesSince(l.ctx, 0, 10)
	want(t, err, Closed)
	_, _, err = s.LatestLaunches(l.ctx)
	want(t, err, Closed)
	_, err = s.LaunchHead()
	want(t, err, Closed)
	_, err = l.tryBind(s, reqID(3), "project", nil)
	want(t, err, Closed)
}

// timers is a seam for the store's timer that records what it is asked for and
// fires when the test says.
type timers struct {
	mu   sync.Mutex
	asks []time.Duration
	fire []chan time.Time
}

func (ts *timers) after(d time.Duration) <-chan time.Time {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	ts.asks = append(ts.asks, d)
	ch := make(chan time.Time)
	ts.fire = append(ts.fire, ch)
	return ch
}

func (ts *timers) count() int {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	return len(ts.asks)
}

func testBusyAfterThreeSeconds(t *testing.T) {
	l := newLfix(t)
	p := newProbe(t, l.fixture)
	s := l.readyOpen(t, nil)
	l.bindOK(t, s, reqID(1), "project")
	ts := new(timers)
	s.timer = ts.after
	e := l.seed(t, s, "second")

	// An advance holds the store lock.
	h := p.holdNext("advance")
	advDone := make(chan error, 1)
	go func() { advDone <- appendOnly(l.ctx, s, e) }()
	<-h.entered
	events, log, head := p.seen(), contents(t, l.logPath()), contents(t, l.headPath())

	calls := 0
	for i, call := range []func() error{
		func() error { _, err := l.tryBind(s, reqID(2), "project", &calls); return err },
		func() error { _, _, _, err := s.LookupLaunch(l.ctx, reqID(1)); return err },
		func() error { _, _, err := s.LaunchesSince(l.ctx, 0, 1); return err },
		func() error { _, _, err := s.LatestLaunches(l.ctx); return err },
	} {
		done := make(chan error, 1)
		go func() { done <- call() }()
		waitFor(t, "the call asks for its timer", func() bool { return ts.count() == i+1 })
		yield()
		select {
		case err := <-done:
			t.Fatal("answered before the timer fired", err)
		default:
		}
		ts.mu.Lock()
		ask, fire := ts.asks[i], ts.fire[i]
		ts.mu.Unlock()
		if ask != 3*time.Second {
			t.Fatalf("the wait is %v, want 3s", ask)
		}
		close(fire)
		want(t, <-done, Busy)
	}
	if calls != 0 || !slices.Equal(p.seen(), events) || !bytes.Equal(contents(t, l.logPath()), log) || !bytes.Equal(contents(t, l.headPath()), head) {
		t.Fatal("a busy call called or wrote something")
	}

	// A call that finds the lock free asks for no timer and goes on.
	s.timer = never
	close(h.release)
	check(t, <-advDone)
	l.ready(t, s)
	if v := l.bindOK(t, s, reqID(2), "project"); v.Sequence != 2 {
		t.Fatal("the bind after the advance")
	}
}

func testStoreFillsRecord(t *testing.T) {
	l := newLfix(t)
	s := l.readyOpen(t, nil)
	view, ok := s.LastWitnessView()
	if !ok {
		t.Fatal("no view")
	}
	led, err := s.Ledger()
	check(t, err)
	cpt := led.Checkpoint()
	lg, data := l.readLog(t)
	headerHash := launchrec.HeaderHash(data[:bytes.IndexByte(data, '\n')+1])
	sid, err := cp.KeyID(pub(l.session))
	check(t, err)

	body := l.body(reqID(1))
	digest, err := launchrec.RequestDigest(body)
	check(t, err)
	r1 := l.bindOK(t, s, reqID(1), "project")
	if r1.Schema != 1 || r1.Sequence != 1 || r1.PreviousHash != headerHash || r1.LogID != lg.Header().LogID {
		t.Fatalf("chain members %+v", r1.Record)
	}
	if r1.Ledger.Digest != cpt.Digest || r1.Ledger.LedgerID != l.b.Header.LedgerID || r1.Ledger.Sequence != cpt.Sequence || cpt.Sequence == 0 {
		t.Fatalf("ledger %+v, checkpoint %+v", r1.Ledger, cpt)
	}
	if r1.RoleEpoch != 1 || len(r1.LaunchIntent) != 32 {
		t.Fatalf("epoch %d, intent %q", r1.RoleEpoch, r1.LaunchIntent)
	}
	unit, err := launchrec.DeriveUnit(r1.Record)
	check(t, err)
	if r1.Unit != unit {
		t.Fatal("unit")
	}
	if r1.IssuedBoottimeNS != fakeBoot || r1.NotAfterBoottimeNS != r1.IssuedBoottimeNS+launchrec.StartWindowNS {
		t.Fatalf("times %d %d", r1.IssuedBoottimeNS, r1.NotAfterBoottimeNS)
	}
	if r1.Session != (launchrec.Session{SessionKeyID: sid, Fence: l.state(t).Fence, WitnessRevision: view.View.Current.Revision}) {
		t.Fatalf("session %+v", r1.Session)
	}
	if r1.WitnessView != (launchrec.WitnessView{FreshReceiptDigest: view.FreshReceiptDigest, SentBoottimeNS: view.SentBoottimeNS, SentRealtimeNS: view.SentRealtimeNS}) {
		t.Fatalf("witness view %+v", r1.WitnessView)
	}
	if r1.RequestID != reqID(1) || r1.RequestDigest != digest {
		t.Fatal("request members")
	}
	// What the draft carried is what the record has.
	d := l.draft("project")
	if r1.Key != d.Key || r1.Role != d.Role || r1.ActivationDigest != d.ActivationDigest || r1.ProfileDigest != d.ProfileDigest || *r1.Decision != *d.Decision || r1.BootID != d.BootID {
		t.Fatal("the draft's members were not copied")
	}

	// The next record chains to the first, and the role's epochs count up.
	r2 := l.bindOK(t, s, reqID(2), "project")
	if r2.Sequence != 2 || r2.PreviousHash != launchrec.ChainHash(r1.Line) || r2.RoleEpoch != 2 || r2.LaunchIntent == r1.LaunchIntent {
		t.Fatalf("second record %+v", r2.Record)
	}

	// A coordinator's epochs count apart from its lead's.
	coord := func(v IssueView) (launchrec.Record, error) {
		d := l.draft("project")
		d.Role = "project/coord/feature-x"
		d.Decision = nil
		d.Parent = &launchrec.Parent{LaunchIntent: r2.LaunchIntent, RoleEpoch: r2.RoleEpoch}
		return d, nil
	}
	line, err := s.BindLaunch(l.ctx, LaunchRequest{ID: reqID(3), Body: l.body(reqID(3))}, coord)
	check(t, err)
	if c := l.verify(t, line); c.RoleEpoch != 1 || c.Sequence != 3 {
		t.Fatalf("coordinator epoch %d", c.RoleEpoch)
	}

	// Refusals write nothing and leave the store as it was.
	issuing := func(mod func(*launchrec.Record)) IssueFunc {
		return func(v IssueView) (launchrec.Record, error) {
			d := l.draft("project")
			d.Supersedes = &launchrec.Supersedes{LaunchIntent: r2.LaunchIntent, Outcome: "stopped", RoleEpoch: r2.RoleEpoch}
			mod(&d)
			return d, nil
		}
	}
	for name, mod := range map[string]func(*launchrec.Record){
		"sequence":       func(d *launchrec.Record) { d.Sequence = 9 },
		"previous_hash":  func(d *launchrec.Record) { d.PreviousHash = hexOf("aa", 64) },
		"role_epoch":     func(d *launchrec.Record) { d.RoleEpoch = 7 },
		"launch_intent":  func(d *launchrec.Record) { d.LaunchIntent = hexOf("ab", 32) },
		"unit":           func(d *launchrec.Record) { d.Unit = launchrec.Unit{Name: "x"} },
		"issued":         func(d *launchrec.Record) { d.IssuedBoottimeNS = 1 },
		"session":        func(d *launchrec.Record) { d.Session.Fence = 1 },
		"witness_view":   func(d *launchrec.Record) { d.WitnessView.SentBoottimeNS = 1 },
		"request_id":     func(d *launchrec.Record) { d.RequestID = reqID(4) },
		"request_digest": func(d *launchrec.Record) { d.RequestDigest = hexOf("cc", 64) },
		"signature":      func(d *launchrec.Record) { d.Signature = "x" },
		"ledger":         func(d *launchrec.Record) { d.Ledger.Sequence = 1 },
		"schema":         func(d *launchrec.Record) { d.Schema = 1 },
		"log_id":         func(d *launchrec.Record) { d.LogID = hexOf("ab", 32) },
	} {
		_, err := s.BindLaunch(l.ctx, LaunchRequest{ID: reqID(4), Body: l.body(reqID(4))}, issuing(mod))
		want(t, err, InvalidLaunch)
		if !strings.Contains(err.Error(), "the store fills") {
			t.Fatal(name, err)
		}
	}
	// A draft the log itself refuses (supersedes of another launch), a draft
	// that does not encode, and a body whose request_id is not the ID.
	_, err = s.BindLaunch(l.ctx, LaunchRequest{ID: reqID(4), Body: l.body(reqID(4))}, issuing(func(d *launchrec.Record) { d.Supersedes.RoleEpoch = 1 }))
	want(t, err, InvalidLaunch)
	_, err = s.BindLaunch(l.ctx, LaunchRequest{ID: reqID(4), Body: l.body(reqID(4))}, issuing(func(d *launchrec.Record) { d.ProfileDigest = "x" }))
	want(t, err, InvalidLaunch)
	for name, req := range map[string]LaunchRequest{
		"other request_id": {ID: reqID(4), Body: l.body(reqID(5))},
		"short ID":         {ID: "ab", Body: l.body("ab")},
		"upper-case ID":    {ID: strings.Repeat("AB", 16), Body: l.body(strings.Repeat("AB", 16))},
		"not JSON":         {ID: reqID(4), Body: []byte("{")},
		"not an object":    {ID: reqID(4), Body: []byte("[]")},
		"no request_id":    {ID: reqID(4), Body: []byte(`{"seq":"1"}`)},
		"numeric ID":       {ID: reqID(4), Body: []byte(`{"request_id":4}`)},
	} {
		_, err := s.BindLaunch(l.ctx, req, issuing(func(*launchrec.Record) {}))
		if want(t, err, InvalidLaunch); name == "" {
			t.Fatal("unnamed case")
		}
	}
	if l.records(t) != 3 {
		t.Fatal("a refusal wrote a record")
	}
	// The store went on: the next record is the fourth.
	if r := l.bindOK(t, s, reqID(6), "project"); r.Sequence != 4 || r.RoleEpoch != 3 {
		t.Fatalf("after the refusals %+v", r.Record)
	}

	// With no installed view the store does not issue.
	s.view = nil
	calls := 0
	_, err = l.tryBind(s, reqID(7), "project", &calls)
	want(t, err, WitnessStale)
	if calls != 0 {
		t.Fatal("issued without a view")
	}

	// A refusal of the issuing code is returned unchanged.
	sentinel := errors.New("a condition of the home service")
	s.view = &view
	_, err = s.BindLaunch(l.ctx, LaunchRequest{ID: reqID(7), Body: l.body(reqID(7))}, func(IssueView) (launchrec.Record, error) { return launchrec.Record{}, sentinel })
	if err != sentinel {
		t.Fatal("the refusal was changed", err)
	}
}

func testLookupAndSince(t *testing.T) {
	l := newLfix(t)
	s := l.readyOpen(t, nil)
	if _, _, _, err := s.LookupLaunch(l.ctx, reqID(1)); err != nil {
		t.Fatal(err)
	}
	var lines [][]byte
	for i := 1; i <= 5; i++ {
		project := "project"
		if i%2 == 0 {
			project = "other"
		}
		lines = append(lines, l.bindOK(t, s, reqID(i), project).Line)
	}
	head, err := s.LaunchHead()
	check(t, err)
	if head.Sequence != 5 {
		t.Fatal(head)
	}

	line, got, found, err := s.LookupLaunch(l.ctx, reqID(3))
	check(t, err)
	if !found || !bytes.Equal(line, lines[2]) || got != head {
		t.Fatal("lookup of the third")
	}
	line[0] ^= 1
	if again, _, _, _ := s.LookupLaunch(l.ctx, reqID(3)); !bytes.Equal(again, lines[2]) {
		t.Fatal("the store's copy was reachable from a reply")
	}
	if line, got, found, err := s.LookupLaunch(l.ctx, reqID(9)); err != nil || found || line != nil || got != head {
		t.Fatal("an unknown ID", found, err)
	}

	for _, tc := range []struct {
		seq   uint64
		limit int
		want  [][]byte
	}{
		{0, 1, lines[:1]}, {0, 64, lines}, {2, 2, lines[2:4]}, {4, 64, lines[4:]}, {5, 3, nil}, {99, 3, nil},
	} {
		got, h, err := s.LaunchesSince(l.ctx, tc.seq, tc.limit)
		check(t, err)
		if len(got) != len(tc.want) || h != head {
			t.Fatalf("since %d limit %d: %d lines", tc.seq, tc.limit, len(got))
		}
		for i := range got {
			if !bytes.Equal(got[i], tc.want[i]) {
				t.Fatalf("since %d limit %d: line %d", tc.seq, tc.limit, i)
			}
		}
	}
	for _, limit := range []int{0, -1, 65} {
		_, _, err := s.LaunchesSince(l.ctx, 0, limit)
		want(t, err, InvalidLaunch)
	}

	// The latest launch of each (key, role), in log order: project's fifth
	// record and other's fourth.
	latest, h, err := s.LatestLaunches(l.ctx)
	check(t, err)
	if len(latest) != 2 || !bytes.Equal(latest[0], lines[3]) || !bytes.Equal(latest[1], lines[4]) || h != head {
		t.Fatalf("latest: %d lines", len(latest))
	}

	// A restart rebuilds the same answers from the file.
	s = l.reopen(t, s)
	again, _, err := s.LatestLaunches(l.ctx)
	check(t, err)
	if len(again) != 2 || !bytes.Equal(again[0], lines[3]) || !bytes.Equal(again[1], lines[4]) {
		t.Fatal("latest after a restart")
	}

	// A store without a launch log has no launch methods.
	f := enrolled(t)
	plain := f.open(t, nil)
	_, err = plain.BindLaunch(f.ctx, LaunchRequest{ID: reqID(1), Body: nil}, nil)
	want(t, err, Unknown)
	_, _, _, err = plain.LookupLaunch(f.ctx, reqID(1))
	want(t, err, Unknown)
	_, err = plain.LaunchHead()
	want(t, err, Unknown)
}

func testLogReplacedStops(t *testing.T) {
	// The log is replaced under its name by a file of the same bytes.
	l := newLfix(t)
	s := l.readyOpen(t, nil)
	l.bindOK(t, s, reqID(1), "project")
	data := contents(t, l.logPath())
	put(t, l.logPath()+".copy", data)
	check(t, os.Rename(l.logPath()+".copy", l.logPath()))
	head := l.headFile(t)
	calls := 0
	_, err := l.tryBind(s, reqID(2), "project", &calls)
	want(t, err, IdentityMismatch)
	if !bytes.Equal(contents(t, l.logPath()), data) || l.headFile(t) != head {
		t.Fatal("a bind wrote to a log that is not the pinned file")
	}
	_, err = l.tryBind(s, reqID(3), "project", &calls)
	want(t, err, Closed)
	if calls != 1 {
		t.Fatalf("the store asked for %d drafts", calls)
	}

	// The log is appended to from outside.
	l = newLfix(t)
	s = l.readyOpen(t, nil)
	l.bindOK(t, s, reqID(1), "project")
	f, err := os.OpenFile(l.logPath(), os.O_APPEND|os.O_WRONLY, 0)
	check(t, err)
	_, err = f.Write([]byte("x"))
	check(t, errors.Join(err, f.Close()))
	data, head = contents(t, l.logPath()), l.headFile(t)
	_, err = l.tryBind(s, reqID(2), "project", nil)
	want(t, err, IdentityMismatch)
	if !bytes.Equal(contents(t, l.logPath()), data) || l.headFile(t) != head {
		t.Fatal("a bind wrote after an outside append")
	}
	_, err = l.tryBind(s, reqID(3), "project", nil)
	want(t, err, Closed)
}
