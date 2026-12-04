package deskcontrol

import (
	"math/rand/v2"
	"slices"
	"sync"
	"testing"
	"time"
)

// The cases of TestN4 are registered by the files of the package, so that a
// slice of the work brings its own cases and the one test name stays.
type n4Case struct {
	name string
	run  func(*testing.T)
}

var n4Cases []n4Case

func n4(name string, run func(*testing.T)) { n4Cases = append(n4Cases, n4Case{name, run}) }

func TestN4(t *testing.T) {
	for _, c := range n4Cases {
		t.Run(c.name, c.run)
	}
}

var (
	deskP  = Principal{Issuer: "instance", ClientID: "desk:owner"}
	otherP = Principal{Issuer: "instance", ClientID: "desk:other"}
)

const nonce = "0123456789abcdef0123"

// clock is a fake monotonic clock.
type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *clock) advance(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

// rows is a fake directory.
type rows struct {
	mu sync.Mutex
	m  map[Principal]map[Target]LaunchID
}

// delayedDirectory advances the clock while a directory lookup is in progress.
type delayedDirectory struct {
	Directory
	advance func()
}

func (d delayedDirectory) Launch(p Principal, t Target) (LaunchID, bool) {
	d.advance()
	return d.Directory.Launch(p, t)
}

func (r *rows) Launch(p Principal, t Target) (LaunchID, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	l, ok := r.m[p][t]
	return l, ok
}

func (r *rows) set(p Principal, t Target, l LaunchID) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.m == nil {
		r.m = map[Principal]map[Target]LaunchID{}
	}
	if r.m[p] == nil {
		r.m[p] = map[Target]LaunchID{}
	}
	r.m[p][t] = l
}

func (r *rows) del(p Principal, t Target) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.m[p], t)
}

type hold struct {
	P      Principal
	Epoch  uint64
	Target Target
	Reason HoldReason
}

// fakeHome is a fake of the daemon's cached view of the home.
type fakeHome struct {
	mu   sync.Mutex
	v    HomeView
	hook func()
	n    int
}

func (h *fakeHome) Current() HomeView {
	h.mu.Lock()
	v, hook := h.v, h.hook
	h.n++
	h.mu.Unlock()
	if hook != nil {
		hook()
	}
	return v
}

func (h *fakeHome) set(v HomeView) {
	h.mu.Lock()
	h.v = v
	h.mu.Unlock()
}

// fakeLog is a fake of the admission log: it records, and fails on demand.
type fakeLog struct {
	mu   sync.Mutex
	recs []AdmittedRecord
	fail error
	hook func(AdmittedRecord)
}

func (l *fakeLog) AppendAdmitted(rec AdmittedRecord) error {
	l.mu.Lock()
	fail, hook := l.fail, l.hook
	l.mu.Unlock()
	if hook != nil {
		hook(rec)
	}
	if fail != nil {
		return fail
	}
	l.mu.Lock()
	l.recs = append(l.recs, rec)
	l.mu.Unlock()
	return nil
}

func (l *fakeLog) setFail(err error) {
	l.mu.Lock()
	l.fail = err
	l.mu.Unlock()
}

func (l *fakeLog) records() []AdmittedRecord {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.recs)
}

// rig is a Desk with fakes around it.
type rig struct {
	t     *testing.T
	d     *Desk
	clk   *clock
	rows  *rows
	home  *fakeHome
	log   *fakeLog
	mu    sync.Mutex
	evs   []Event
	holds []hold
	ended []ConnID
	next  byte
}

func (r *rig) Hold(p Principal, epoch uint64, t Target, why HoldReason) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.holds = append(r.holds, hold{p, epoch, t, why})
}

func newRig(t *testing.T, mod ...func(*Config)) *rig {
	t.Helper()
	r := &rig{t: t, clk: &clock{t: time.Unix(1_800_000_000, 0)}, rows: &rows{}, log: &fakeLog{},
		home: &fakeHome{v: HomeView{Session: "S1", ViewFresh: true}}}
	cfg := Config{
		Now: r.clk.now, Rand: rand.NewChaCha8([32]byte{1, 2, 3}), Directory: r.rows, Sends: r,
		Home: r.home, Admissions: r.log,
		Sink: func(e Event) {
			r.mu.Lock()
			r.evs = append(r.evs, e)
			r.mu.Unlock()
		},
		EndConn: func(_ Principal, id ConnID) {
			r.mu.Lock()
			r.ended = append(r.ended, id)
			r.mu.Unlock()
		},
	}
	for _, m := range mod {
		m(&cfg)
	}
	d, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	r.d = d
	return r
}

// connect opens a control connection of p and returns its ID.
func (r *rig) connect(p Principal) ConnID {
	r.t.Helper()
	r.next++
	id := ConnID{r.next}
	if err := r.d.openControl(p, id); err != nil {
		r.t.Fatalf("openControl: %v", err)
	}
	return id
}

func (r *rig) events() []Event {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.evs)
}

func (r *rig) kinds() []EventKind {
	var out []EventKind
	for _, e := range r.events() {
		out = append(out, e.Kind)
	}
	return out
}

func (r *rig) holdList() []hold {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.holds)
}

func (r *rig) endedList() []ConnID {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.ended)
}

// mark returns how many events and holds there are now; noneSince fails the
// test when more came after.
func (r *rig) mark() (events, holds int) { return len(r.events()), len(r.holdList()) }

func (r *rig) noneSince(ev, h int) {
	r.t.Helper()
	if got := r.events()[ev:]; len(got) != 0 {
		r.t.Fatalf("events since the mark: %v", got)
	}
	if got := r.holdList()[h:]; len(got) != 0 {
		r.t.Fatalf("holds since the mark: %v", got)
	}
}
