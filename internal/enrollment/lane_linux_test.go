package enrollment

import (
	"bytes"
	"context"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"

	"ataniq/internal/assignment/launchrec"
	cp "ataniq/internal/checkpoint"
)

// launchLogCase is one named case of TestLaunchLog. The files of the launch
// log's cases register theirs in an init function, and TestLaunchLog runs the
// table.
type launchLogCase struct {
	name string
	run  func(*testing.T)
}

var launchLogCases []launchLogCase

func addLaunchLogCases(cases ...launchLogCase) { launchLogCases = append(launchLogCases, cases...) }

func init() {
	addLaunchLogCases(
		launchLogCase{"RefreshDuringAdvance", testRefreshDuringAdvance},
		launchLogCase{"WitnessViewInstalled", testWitnessViewInstalled},
		launchLogCase{"WitnessViewFencedStops", testWitnessViewFencedStops},
		launchLogCase{"WitnessViewRetiredStops", testWitnessViewRetiredStops},
	)
}

// probe wraps the witness client of a test. It records every call in order, in
// the same list as the fake clock's reads, and holds the next call of a kind
// until the test lets it go.
type probe struct {
	cp.SessionClient
	mu     sync.Mutex
	events []string
	holds  map[string]*hold
}

type hold struct{ entered, release chan struct{} }

func newProbe(t *testing.T, f *fixture) *probe {
	t.Helper()
	sc, ok := f.client.(cp.SessionClient)
	if !ok {
		t.Fatalf("%T is not a session client", f.client)
	}
	p := &probe{SessionClient: sc, holds: map[string]*hold{}}
	f.client = p
	return p
}

// rekey gives the fixture a new session key, as a new process has, and makes
// the probe wrap its new client.
func (p *probe) rekey(t *testing.T, f *fixture) {
	t.Helper()
	f.session = key(t)
	f.connect(t)
	sc, ok := f.client.(cp.SessionClient)
	if !ok {
		t.Fatalf("%T is not a session client", f.client)
	}
	p.SessionClient = sc
	f.client = p
}

func (p *probe) log(event string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.events = append(p.events, event)
}

// holdNext makes the next call of that kind stop inside the client, after it
// is recorded, until release is closed. entered is closed when it stops.
func (p *probe) holdNext(call string) *hold {
	h := &hold{make(chan struct{}), make(chan struct{})}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.holds[call] = h
	return h
}

func (p *probe) note(call string) {
	p.mu.Lock()
	p.events = append(p.events, call)
	h := p.holds[call]
	delete(p.holds, call)
	p.mu.Unlock()
	if h != nil {
		close(h.entered)
		<-h.release
	}
}

func (p *probe) seen() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.events)
}

func (p *probe) count(call string) int {
	n := 0
	for _, e := range p.seen() {
		if e == call {
			n++
		}
	}
	return n
}

func (p *probe) Read(ctx context.Context, q cp.ReadRequest) (cp.View, error) {
	p.note("read")
	return p.SessionClient.Read(ctx, q)
}

func (p *probe) Claim(ctx context.Context, q cp.Claim) (cp.Receipt, error) {
	p.note("claim")
	return p.SessionClient.Claim(ctx, q)
}

func (p *probe) Advance(ctx context.Context, q cp.Advance) (cp.Receipt, error) {
	p.note("advance")
	return p.SessionClient.Advance(ctx, q)
}

func (p *probe) Yield(ctx context.Context, q cp.Yield) (cp.Receipt, error) {
	p.note("yield")
	return p.SessionClient.Yield(ctx, q)
}

func (p *probe) Reclaim(ctx context.Context, q cp.Reclaim) (cp.Receipt, error) {
	p.note("reclaim")
	return p.SessionClient.Reclaim(ctx, q)
}

func (p *probe) SessionRead(ctx context.Context, q cp.ReadRequest) (cp.View, error) {
	p.note("session-read")
	return p.SessionClient.SessionRead(ctx, q)
}

// fakeClock is a Clock that stands still until the test moves it, and records
// its reads in the probe's list.
type fakeClock struct {
	mu         sync.Mutex
	boot, real uint64
	note       func(string)
}

const (
	fakeBoot = 5_000_000_000_000
	fakeReal = 1_800_000_000_000_000_000
)

func newFakeClock(p *probe) *fakeClock {
	c := &fakeClock{boot: fakeBoot, real: fakeReal, note: func(string) {}}
	if p != nil {
		c.note = p.log
	}
	return c
}

func (c *fakeClock) Boottime() uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.note("boottime")
	return c.boot
}

func (c *fakeClock) Realtime() uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.note("realtime")
	return c.real
}

func (c *fakeClock) advance(boot uint64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.boot += boot
	c.real += boot
}

// yield lets the other goroutines of a test run until they stop on a barrier
// or a lock. There is no sleep: a goroutine that could still run has had a
// great many turns.
func yield() {
	for range 2000 {
		runtime.Gosched()
	}
}

// waitFor yields until cond holds.
func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for i := 0; i < 1_000_000; i++ {
		if cond() {
			return
		}
		runtime.Gosched()
	}
	t.Fatal("never became true:", what)
}

func wait(t *testing.T, done <-chan error) error {
	t.Helper()
	return <-done
}

// witnessCalls is the list of events without the clock's.
func witnessCalls(events []string) []string {
	var out []string
	for _, e := range events {
		if e != "boottime" && e != "realtime" {
			out = append(out, e)
		}
	}
	return out
}

func testRefreshDuringAdvance(t *testing.T) {
	// The link admits one call at a time. A read of the home's own that is in
	// flight when an advance starts must finish first, and the advance must
	// not be interrupted by it.
	t.Run("an advance waits for a read in flight", func(t *testing.T) {
		f := enrolled(t)
		p := newProbe(t, f)
		s := f.open(t, nil)
		s.clock = newFakeClock(p)
		e := f.seed(t, s, "project")

		start := len(p.seen())
		h := p.holdNext("session-read")
		viewDone := make(chan error, 1)
		go func() { _, err := s.WitnessView(f.ctx, cp.ID{}); viewDone <- err }()
		<-h.entered

		advDone := make(chan error, 1)
		go func() { advDone <- appendOnly(f.ctx, s, e) }()
		waitFor(t, "the advance holds the store lock", s.mu.held)
		yield()
		if got := witnessCalls(p.seen()[start:]); !slices.Equal(got, []string{"session-read"}) {
			t.Fatalf("witness calls while the read was in flight: %q", got)
		}
		p.log("read-released")
		close(h.release)
		check(t, wait(t, viewDone))
		check(t, wait(t, advDone))

		calls := witnessCalls(p.seen()[start:])
		if len(calls) < 4 || calls[0] != "session-read" || calls[1] != "read-released" || calls[2] != "session-read" || calls[3] != "advance" {
			t.Fatalf("calls %q: the advance did not start after the read", calls)
		}
		if f.state(t).Head.Sequence != 1 {
			t.Fatal("the advance did not commit")
		}
		if _, err := s.Ledger(); err != nil {
			t.Fatal("the read stopped the store", err)
		}
		if _, ok := s.LastWitnessView(); !ok {
			t.Fatal("the view was not installed after the advance")
		}
	})

	// The other way round: the advance holds the lane, so the read has no way
	// through. It answers Busy when its context ends, and it has made no call.
	t.Run("a read waits for an advance and gives up", func(t *testing.T) {
		f := enrolled(t)
		p := newProbe(t, f)
		s := f.open(t, nil)
		s.clock = newFakeClock(p)
		e := f.seed(t, s, "project")

		h := p.holdNext("advance")
		advDone := make(chan error, 1)
		go func() { advDone <- appendOnly(f.ctx, s, e) }()
		<-h.entered
		before := p.seen()

		ctx, cancel := context.WithCancel(f.ctx)
		cancel()
		_, err := s.WitnessView(ctx, cp.ID{})
		want(t, err, Busy)
		if got := p.seen(); !slices.Equal(got, before) {
			t.Fatalf("a refused read made calls: %q after %q", got, before)
		}
		close(h.release)
		check(t, wait(t, advDone))
		if f.state(t).Head.Sequence != 1 {
			t.Fatal("the advance did not commit")
		}
		if _, ok := s.LastWitnessView(); ok {
			t.Fatal("a refused read installed a view")
		}
	})
}

func testWitnessViewInstalled(t *testing.T) {
	f := enrolled(t)
	p := newProbe(t, f)
	s := f.open(t, nil)
	clock := newFakeClock(p)
	s.clock = clock
	if _, ok := s.LastWitnessView(); ok {
		t.Fatal("a view before any read")
	}

	challenge := id()
	got, err := s.WitnessView(f.ctx, challenge)
	check(t, err)
	// Boot time, then real time, then the call: the instants are taken before
	// the challenge is sent.
	if ev := p.seen(); !slices.Equal(ev[len(ev)-3:], []string{"boottime", "realtime", "session-read"}) {
		t.Fatalf("order of events %q", ev)
	}
	if got.Challenge != challenge || got.SentBoottimeNS != fakeBoot || got.SentRealtimeNS != fakeReal {
		t.Fatalf("view %+v does not carry the challenge and the instants", got)
	}
	if got.FreshReceiptDigest != cp.ReceiptDigest(got.View.Fresh) || got.FreshReceiptDigest == "" {
		t.Fatal("receipt digest")
	}
	q := cp.ReadRequest{Slot: f.slot, Challenge: challenge}
	if _, err := cp.VerifySlotView(pub(f.witness), cp.OpSessionRead, q, got.View); err != nil {
		t.Fatal("the returned view does not verify", err)
	}
	last, ok := s.LastWitnessView()
	if !ok || last.Challenge != challenge || last.FreshReceiptDigest != got.FreshReceiptDigest || last.SentBoottimeNS != fakeBoot {
		t.Fatalf("installed view %+v, %v", last, ok)
	}
	// The returned copy is the caller's: changing it changes nothing installed.
	got.View.Fresh.Body[0] ^= 1
	if again, _ := s.LastWitnessView(); again.FreshReceiptDigest != last.FreshReceiptDigest || again.View.Fresh.Body[0] == got.View.Fresh.Body[0] {
		t.Fatal("the installed view shares memory with the returned one")
	}

	// A zero challenge draws one, and the next read replaces the view.
	clock.advance(7)
	next, err := s.WitnessView(f.ctx, cp.ID{})
	check(t, err)
	if next.Challenge == (cp.ID{}) || next.Challenge == challenge || next.SentBoottimeNS != fakeBoot+7 {
		t.Fatalf("second read %+v", next)
	}
	if last, _ := s.LastWitnessView(); last.Challenge != next.Challenge {
		t.Fatal("the second view was not installed")
	}

	// A session read is no mutation.
	if f.state(t).Head.Sequence != 0 {
		t.Fatal("a read changed the witness")
	}

	// The next launch record is issued on the installed view.
	l := newLfix(t)
	ls := l.readyOpen(t, nil)
	view, err := ls.WitnessView(l.ctx, cp.ID{})
	check(t, err)
	r := l.bindOK(t, ls, reqID(1), "project")
	if r.WitnessView != (launchrec.WitnessView{FreshReceiptDigest: view.FreshReceiptDigest, SentBoottimeNS: fakeBoot, SentRealtimeNS: fakeReal}) ||
		r.Session.WitnessRevision != view.View.Current.Revision {
		t.Fatalf("record %+v %+v is not issued on the view", r.WitnessView, r.Session)
	}
	// The view the issuing code is shown is the installed one.
	var shown WitnessRead
	inner := l.issuer("other", nil)
	_, err = ls.BindLaunch(l.ctx, LaunchRequest{ID: reqID(2), Body: l.body(reqID(2))}, func(v IssueView) (launchrec.Record, error) {
		shown = v.Witness
		return inner(v)
	})
	check(t, err)
	if shown.Challenge != view.Challenge || shown.FreshReceiptDigest != view.FreshReceiptDigest {
		t.Fatal("the issuing code saw another view")
	}
}

func testWitnessViewFencedStops(t *testing.T) {
	l := newLfix(t)
	p := newProbe(t, l.fixture)
	s := l.readyOpen(t, nil)
	e := l.seed(t, s, "second")
	line := l.bindOK(t, s, reqID(1), "project").Line

	// The owner releases the session and another key claims it.
	old := l.session
	l.release(t)
	if l.session.Equal(old) {
		t.Fatal("the fixture did not change the session key")
	}
	v, err := l.client.Read(l.ctx, cp.ReadRequest{Slot: l.slot, Challenge: id()})
	check(t, err)
	_, err = l.client.Claim(l.ctx, cp.Claim{Mutation: cp.Mutation{ID: id(), Expected: v.Current}, NewSessionPublicKey: pub(l.session)})
	check(t, err)
	_ = p

	_, err = s.WitnessView(l.ctx, cp.ID{})
	want(t, err, WitnessFenced)
	// The store is stopped. A bind answers the fence, with no record and no
	// call for a draft, even for a request it has no record of.
	calls := 0
	_, err = l.tryBind(s, reqID(2), "project", &calls)
	want(t, err, WitnessFenced)
	if calls != 0 || l.records(t) != 1 {
		t.Fatal("a fenced store issued")
	}
	_, err = s.Ledger()
	want(t, err, Closed)
	want(t, appendOnly(l.ctx, s, e), Closed)
	// What it recorded is still its own, signed and readable.
	if got, _, found, err := s.LookupLaunch(l.ctx, reqID(1)); err != nil || !found || !bytes.Equal(got, line) {
		t.Fatal("lookup on a fenced store", err)
	}
}

// testWitnessViewRetiredStops: a read that finds the slot retired stops the
// store before it answers, though the installed view is still the old active
// one: no bind reaches the issuing code after it (N1 section 2.4).
func testWitnessViewRetiredStops(t *testing.T) {
	l := newLfix(t)
	s := l.readyOpen(t, nil)
	line := l.bindOK(t, s, reqID(1), "project").Line
	m := cp.Mutation{ID: id(), Expected: l.state(t)}
	_, err := l.w.Administration().Retire(l.ctx, cp.Retirement{Mutation: m, DispositionDigest: strings.Repeat("b", 64)})
	check(t, err)

	_, err = s.WitnessView(l.ctx, cp.ID{})
	want(t, err, Retired)
	if _, ok := s.LastWitnessView(); !ok {
		t.Fatal("the case needs the old view still installed")
	}
	calls := 0
	_, err = l.tryBind(s, reqID(2), "project", &calls)
	want(t, err, WitnessFenced)
	if calls != 0 || l.records(t) != 1 {
		t.Fatal("a retired store issued")
	}
	if got, _, found, err := s.LookupLaunch(l.ctx, reqID(1)); err != nil || !found || !bytes.Equal(got, line) {
		t.Fatal("lookup on a retired store", err)
	}
}
