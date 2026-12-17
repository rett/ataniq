package deskcontrol

import (
	"encoding/hex"
	"io"
	"slices"
	"sync"
	"time"

	"ataniq/internal/approval/controlcard"
	"ataniq/internal/clientapi"
)

// Window is a control window as the package holds it. The slices of a
// Window returned by a method are copies.
type Window struct {
	// Request is the seat-approved request that opened this epoch.
	Request   RequestID
	Principal Principal
	// Conn is the control connection the window belongs to.
	Conn ConnID
	// Epoch is the window epoch.
	Epoch uint64
	// Targets are the targets of the window, each at its launch ID, in the
	// order the request named them.
	Targets []TargetRef
	// Ops are the operations the window allows.
	Ops              []Op
	OpenedAt         time.Time
	IdleDeadline     time.Time
	AbsoluteDeadline time.Time
	// Effects counts the operations that had an effect on a lead.
	Effects int
	// BreakGlass says root opened the window with [Desk.BreakGlass]; no
	// owner's card did.
	BreakGlass bool
}

// RequestInfo is a request that waits for a decision, with what a card is
// built from.
type RequestInfo struct {
	ID        RequestID
	Kind      RequestKind
	Principal Principal
	Conn      ConnID
	// ConnHash is [HashConn] of Conn.
	ConnHash string
	// ConnOpened is when the control connection opened.
	ConnOpened time.Time
	Nonce      string
	// Code is the short code of the card. It is for the card and the
	// console's frame only; it is in no [Event].
	Code    string
	Targets []TargetRef
	Ops     []Op
	// Epoch is the window epoch a renewal is bound to; zero for a window.
	Epoch                    uint64
	Requested                time.Time
	ExpiresAt                time.Time
	AbsoluteDeadline         time.Time // closes_by on the seat card, to the second
	IdleLimit, AbsoluteLimit time.Duration
}

// Closed says when the last window of a principal closed, and why.
type Closed struct {
	At     time.Time
	Reason CloseReason
}

// State is what the package holds of one principal, for a card or a banner.
type State struct {
	Locked   bool
	LockedBy string
	BrakeOff bool
	// LockGen names the lock the desk is under, while it is locked or
	// without its brake: it rises each time a desk that is not locked is
	// locked (its brake off or not) and each time a desk that is neither
	// locked nor without its brake loses it, and [Desk.UnlockAt] lifts only
	// the lock it names.
	LockGen uint64
	// LockedAt is when the instance LockGen began: the clock reading of the
	// lock or brake-off that raised it. It is zero when the desk is neither
	// locked nor without its brake.
	LockedAt time.Time
	// BrakeOffBy is [controlcard.LockedBySeat] when the seat switched the
	// brake off and empty when root did; it is empty while the brake is on.
	// The first brake-off names it, until the unlock.
	BrakeOffBy string
	// Conn is the live control connection, valid when HasConn.
	Conn       ConnID
	HasConn    bool
	ConnOpened time.Time
	// Views is the number of view streams that opened under the connection.
	Views      int
	Window     *Window
	Pending    *RequestInfo
	LastClosed *Closed
}

// Desk is the control state of the managed desk's principals. The zero Desk
// is not usable; make one with [New]. A Desk is safe for concurrent use, and
// every call is serialized by one mutex.
type Desk struct {
	now         func() time.Time
	rand        io.Reader
	dir         Directory
	sends       Sends
	sink        func(Event)
	appendEvent func(Event) error
	endConn     func(Principal, ConnID)
	home        Home
	admissions  AdmissionLog
	ops         []Op
	lim         Limits
	coder       *controlcard.Coder
	supersedes  func(held, reported LaunchID) bool

	mu    sync.Mutex
	pr    map[Principal]*principal
	after []func()
	seq   uint64
	// startLast and interruptLast are the last start request and the last
	// admitted interrupt of each target, across every principal.
	startLast, interruptLast map[Target]time.Time
	startResume              time.Time
	startSpent               func() error
}

type principal struct {
	p               Principal
	locked          bool
	lockedBy        string
	brakeOff        bool
	brakeUnrecorded bool
	// lockGen is the last lock instance drawn for the principal: it rises
	// when a desk that is not locked is locked and when a desk neither locked
	// nor without its brake loses it. lockedAt is when it began, and
	// brakeOffBy names who switched the brake off first.
	lockGen    uint64
	lockedAt   time.Time
	brakeOffBy string

	conn *controlConn
	// epoch is the last window epoch drawn for the principal. It only rises.
	epoch   uint64
	window  *window
	pending *request
	last    *Closed

	requests  []time.Time // accepted window and renewal requests in the rolling hour
	brakes    []time.Time // brake stops, for the hourly cap
	brakeLast map[Target]time.Time

	// ended says why each of the principal's last windows ended, by epoch, for
	// the dispatch gate.
	ended endedEpochs

	stops []time.Time // admitted stops, for the per-minute cap
	// cmds are the command IDs admitted for the principal, kept in memory.
	cmds commands
}

type controlConn struct {
	id     ConnID
	opened time.Time
	// views are the view streams that opened, by their own ID.
	views map[ConnID]struct{}
	// tokens are the view tokens issued and not yet used.
	tokens map[string]viewToken
}

type window struct {
	request  RequestID
	conn     ConnID
	epoch    uint64
	targets  []TargetRef
	ops      []Op
	opened   time.Time
	idle     time.Time
	absolute time.Time
	closesBy time.Time // signed wall time; zero for break-glass
	effects  int
	// refusals are the times of the principal's counted refusals under this
	// window, within the refusal span. A renewal carries them to the window
	// that replaces this one; a close drops them with the window.
	refusals []time.Time
	// dropped says why each target that left the window left it, for the
	// dispatch gate.
	dropped map[Target]HoldReason
	// starts are the starts admitted under this window that have not ended,
	// by admission ID, with their targets (see [Desk.EndStart]).
	starts map[string]Target
	// moved are the launches reported for a target while a start admitted
	// under this window for it had not ended (see [Desk.LaunchChanged]).
	moved map[Target]LaunchID
	// breakGlass marks a window root opened with [Desk.BreakGlass]: it is
	// never renewed.
	breakGlass bool
}

type request struct {
	id        RequestID
	kind      RequestKind
	conn      ConnID
	nonce     string
	code      string
	targets   []TargetRef
	ops       []Op
	epoch     uint64
	requested time.Time
	expires   time.Time
	absolute  time.Time
	closesBy  time.Time // signed wall time
}

// New makes a Desk. It fails when a required field of cfg is missing or a
// limit is negative.
func New(cfg Config) (*Desk, error) {
	switch {
	case cfg.Now == nil:
		return nil, errNilClock
	case cfg.Rand == nil:
		return nil, errNilRandom
	case cfg.Directory == nil:
		return nil, errNilDirectory
	case cfg.EndConn == nil:
		return nil, errNilEndConn
	case cfg.Home == nil:
		return nil, errNilHome
	case cfg.Admissions == nil:
		return nil, errNilAdmissions
	}
	lim, err := cfg.Limits.withDefaults()
	if err != nil {
		return nil, err
	}
	ops := slices.Clone(cfg.Ops)
	if len(ops) == 0 {
		ops = []Op{OpStop, OpStart}
	}
	d := &Desk{
		now: cfg.Now, rand: cfg.Rand, dir: cfg.Directory, sends: cfg.Sends, sink: cfg.Sink, appendEvent: cfg.AppendEvent,
		endConn: cfg.EndConn, home: cfg.Home, admissions: cfg.Admissions, ops: ops, lim: lim, coder: controlcard.NewCoder(cfg.Rand),
		pr: map[Principal]*principal{}, startLast: map[Target]time.Time{}, interruptLast: map[Target]time.Time{},
		supersedes: cfg.LaunchSupersedes, startSpent: cfg.StartSpent,
	}
	if cfg.Recover != nil {
		now := d.now()
		if err := cfg.Recover(func(r Restriction) error { return d.restore(r, now) }); err != nil {
			return nil, err
		}
	}
	return d, nil
}

// lock takes the mutex.
func (d *Desk) lock() { d.mu.Lock() }

// unlock releases the mutex and then runs what the call queued: the events,
// the holds and the connection ends, in the order they were queued.
func (d *Desk) unlock() {
	posted := d.after
	d.after = nil
	d.mu.Unlock()
	for _, f := range posted {
		f()
	}
}

// post queues f to run after the lock is released.
func (d *Desk) post(f func()) { d.after = append(d.after, f) }

// emit queues an event.
func (d *Desk) emit(ev Event) {
	ev = d.number(ev)
	d.post(func() {
		if d.appendEvent != nil {
			_ = d.appendEvent(ev)
		}
		if d.sink != nil {
			d.sink(ev)
		}
	})
}

func (d *Desk) number(ev Event) Event {
	d.seq++
	ev.Seq, ev.At = d.seq, d.now()
	return ev
}

// commitDecision syncs the decision before another goroutine can observe a
// new epoch. Observers still hear the event after the state change.
func (d *Desk) commitDecision(ev Event) error {
	ev = d.number(ev)
	if d.appendEvent != nil {
		if err := d.appendEvent(ev); err != nil {
			return err
		}
	}
	if d.sink != nil {
		d.post(func() { d.sink(ev) })
	}
	return nil
}

// hold queues a hold of the sends of one epoch.
func (d *Desk) hold(p Principal, epoch uint64, t Target, why HoldReason) {
	if d.sends == nil {
		return
	}
	s := d.sends
	d.post(func() { s.Hold(p, epoch, t, why) })
}

// state returns the record of p, made when absent.
func (d *Desk) state(p Principal) *principal {
	ps := d.pr[p]
	if ps == nil {
		ps = &principal{p: p, brakeLast: map[Target]time.Time{}}
		d.pr[p] = ps
	}
	return ps
}

// random returns n random bytes as hex.
func (d *Desk) random(n int) (string, error) {
	b := make([]byte, n)
	if _, err := io.ReadFull(d.rand, b); err != nil {
		return "", ErrRandomness
	}
	return hex.EncodeToString(b), nil
}

// expire closes what has passed its deadline. It runs at the start of every
// call that reads or changes a principal, so a deadline is kept even when no
// timer ran.
func (d *Desk) expire(ps *principal) {
	d.expireAt(ps, d.now())
}

func (d *Desk) expireAt(ps *principal, now time.Time) {
	if ps.pending != nil && !now.Before(ps.pending.expires) {
		d.withdraw(ps, "expired")
	}
	if w := ps.window; w != nil {
		switch {
		case !now.Before(w.absolute) || (!w.closesBy.IsZero() && !now.Before(w.closesBy)):
			d.closeWindow(ps, CloseAbsolute)
		case !now.Before(w.idle):
			d.closeWindow(ps, CloseIdle)
		}
	}
}

// closeWindow closes the window of ps, if one is open, and withdraws the
// request that waits on it (a renewal; a window request has no window to
// outlive). The epoch advances first. The queued sends of the epoch become
// held, for connection-ended with that reason and for window-closed
// otherwise.
func (d *Desk) closeWindow(ps *principal, why CloseReason) bool {
	actor := "daemon"
	if why == CloseConsole || why == CloseSeat {
		actor = string(why)
	}
	return d.closeWindowBy(ps, why, actor)
}

func (d *Desk) closeWindowBy(ps *principal, why CloseReason, actor string) bool {
	w := ps.window
	if w == nil {
		return false
	}
	ps.window = nil
	ps.epoch++
	ps.last = &Closed{At: d.now(), Reason: why}
	if ps.pending != nil && ps.pending.kind == KindRenew {
		d.withdraw(ps, string(why))
	}
	held := HoldWindowClosed
	if why == CloseConnection {
		held = HoldConnectionEnded
	}
	ps.ended.put(w.epoch, held)
	d.hold(ps.p, w.epoch, "", held)
	d.emit(Event{Kind: EventClosed, Principal: ps.p, Conn: w.conn, Request: w.request, Epoch: w.epoch, Actor: actor, Reason: string(why)})
	return true
}

// withdraw drops the pending request of ps, if any.
func (d *Desk) withdraw(ps *principal, why string) {
	r := ps.pending
	if r == nil {
		return
	}
	ps.pending = nil
	d.emit(Event{Kind: EventWithdrawn, Principal: ps.p, Conn: r.conn, Request: r.id, Epoch: r.epoch, Reason: why})
}

// snapshot copies the window of ps.
func (d *Desk) snapshot(ps *principal) *Window {
	if ps.window == nil {
		return nil
	}
	return copyWindow(ps.p, ps.window)
}

// copyWindow copies w, a window of p.
func copyWindow(p Principal, w *window) *Window {
	return &Window{
		Principal: p, Conn: w.conn, Epoch: w.epoch, Request: w.request, Targets: slices.Clone(w.targets), Ops: slices.Clone(w.ops),
		OpenedAt: w.opened, IdleDeadline: w.idle, AbsoluteDeadline: w.absolute, Effects: w.effects, BreakGlass: w.breakGlass,
	}
}

// info copies a pending request of ps.
func (d *Desk) info(ps *principal, r *request) *RequestInfo {
	var opened time.Time
	if ps.conn != nil {
		opened = ps.conn.opened
	}
	return &RequestInfo{
		ID: r.id, Kind: r.kind, Principal: ps.p, Conn: r.conn, ConnHash: HashConn(r.conn), ConnOpened: opened,
		Nonce: r.nonce, Code: r.code, Targets: slices.Clone(r.targets), Ops: slices.Clone(r.ops),
		Epoch: r.epoch, Requested: r.requested, ExpiresAt: r.expires, AbsoluteDeadline: r.closesBy,
		IdleLimit: d.lim.IdleTimeout, AbsoluteLimit: d.lim.AbsoluteTimeout,
	}
}

// State returns what the package holds of p. A principal it never heard of
// has the zero State.
func (d *Desk) State(p Principal) State {
	d.lock()
	defer d.unlock()
	ps := d.pr[p]
	if ps == nil {
		return State{}
	}
	d.expire(ps)
	st := State{
		Locked: ps.locked, LockedBy: ps.lockedBy, BrakeOff: ps.brakeOff, BrakeOffBy: ps.brakeOffBy,
		LockGen: ps.lockGen, LockedAt: ps.lockedAt, Window: d.snapshot(ps),
	}
	if ps.conn != nil {
		st.Conn, st.HasConn, st.ConnOpened, st.Views = ps.conn.id, true, ps.conn.opened, len(ps.conn.views)
	}
	if ps.pending != nil {
		st.Pending = d.info(ps, ps.pending)
	}
	if ps.last != nil {
		c := *ps.last
		st.LastClosed = &c
	}
	return st
}

// Sweep closes every window and withdraws every request that is past its
// deadline. The daemon calls it when [Desk.NextWake] comes.
func (d *Desk) Sweep() {
	d.lock()
	defer d.unlock()
	for _, ps := range d.pr {
		d.expire(ps)
	}
}

// NextWake returns the earliest deadline of any window or request, and false
// when there is none. It is when the daemon next calls [Desk.Sweep].
func (d *Desk) NextWake() (time.Time, bool) {
	d.lock()
	defer d.unlock()
	var next time.Time
	found := false
	note := func(t time.Time) {
		if !found || t.Before(next) {
			next, found = t, true
		}
	}
	for _, ps := range d.pr {
		if w := ps.window; w != nil {
			note(w.idle)
			note(w.absolute)
			if !w.closesBy.IsZero() {
				now := d.now()
				note(now.Add(w.closesBy.Sub(now)))
			}
		}
		if ps.pending != nil {
			note(ps.pending.expires)
		}
	}
	return next, found
}

var _ clientapi.ControlGate = (*Desk)(nil)
