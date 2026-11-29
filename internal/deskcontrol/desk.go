package deskcontrol

import (
	"encoding/hex"
	"io"
	"sync"
	"time"

	"ataniq/internal/clientapi"
)

// State is what the package holds of one principal, for a card or a banner.
type State struct {
	// Conn is the live control connection, valid when HasConn.
	Conn       ConnID
	HasConn    bool
	ConnOpened time.Time
	// Views is the number of view streams that opened under the connection.
	Views int
}

// Desk is the control state of the managed desk's principals. The zero Desk
// is not usable; make one with [New]. A Desk is safe for concurrent use, and
// every call is serialized by one mutex.
type Desk struct {
	now  func() time.Time
	rand io.Reader
	dir  Directory
	sink func(Event)
	lim  Limits

	mu    sync.Mutex
	pr    map[Principal]*principal
	after []func()
	seq   uint64
}

type principal struct {
	p    Principal
	conn *controlConn
}

type controlConn struct {
	id     ConnID
	opened time.Time
	// views are the view streams that opened, by their own ID.
	views map[ConnID]struct{}
	// tokens are the view tokens issued and not yet used.
	tokens map[string]Target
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
	}
	lim, err := cfg.Limits.withDefaults()
	if err != nil {
		return nil, err
	}
	return &Desk{
		now: cfg.Now, rand: cfg.Rand, dir: cfg.Directory, sink: cfg.Sink, lim: lim,
		pr: map[Principal]*principal{},
	}, nil
}

// lock takes the mutex.
func (d *Desk) lock() { d.mu.Lock() }

// unlock releases the mutex and then runs what the call queued, in the order
// it was queued.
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

// emit queues an event. Its number is taken now, under the lock, so it
// records the order in which things happened whatever order the sink hears
// them in.
func (d *Desk) emit(ev Event) {
	d.seq++
	ev.Seq = d.seq
	if d.sink == nil {
		return
	}
	ev.At = d.now()
	sink := d.sink
	d.post(func() { sink(ev) })
}

// state returns the record of p, made when absent.
func (d *Desk) state(p Principal) *principal {
	ps := d.pr[p]
	if ps == nil {
		ps = &principal{p: p}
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

// State returns what the package holds of p. A principal it never heard of
// has the zero State.
func (d *Desk) State(p Principal) State {
	d.lock()
	defer d.unlock()
	ps := d.pr[p]
	if ps == nil {
		return State{}
	}
	var st State
	if ps.conn != nil {
		st.Conn, st.HasConn, st.ConnOpened, st.Views = ps.conn.id, true, ps.conn.opened, len(ps.conn.views)
	}
	return st
}

var _ clientapi.ControlGate = (*Desk)(nil)
