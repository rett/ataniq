package viewdrain

import (
	"fmt"
	"slices"
	"strconv"
	"sync"
	"time"
)

// DefaultDrainTimeout bounds each drain when Options.DrainTimeout is zero.
const DefaultDrainTimeout = 10 * time.Second

// Options configures a log.
type Options struct {
	// DrainTimeout bounds each drain. Zero means DefaultDrainTimeout.
	DrainTimeout time.Duration
}

// Status is the state of one revocation.
type Status struct {
	ID       string
	Revision uint64
	Subject  string
	// LocalStopped is true once local-stopped is recorded.
	LocalStopped bool
	// Complete is true once complete is recorded. Until then the revocation is
	// pending.
	Complete bool
	missing  []Target
}

// Missing lists the targets that have no recorded receipt, with their desk
// connections.
func (s Status) Missing() []Target {
	out := make([]Target, len(s.missing))
	for i, t := range s.missing {
		out[i] = Target{Incarnation: t.Incarnation, DeskConns: slices.Clone(t.DeskConns)}
	}
	return out
}

// String leaves every desk connection hash out.
func (s Status) String() string {
	return "status{id=" + s.ID + " rev=" + strconv.FormatUint(s.Revision, 10) + " subject=" + strconv.Quote(s.Subject) +
		" local-stopped=" + strconv.FormatBool(s.LocalStopped) + " complete=" + strconv.FormatBool(s.Complete) +
		" missing=" + strconv.Itoa(len(s.missing)) + "}"
}

// GoString is String.
func (s Status) GoString() string { return s.String() }

type entry struct {
	rev      Revocation
	stopped  bool
	complete bool
	received map[string]bool // by incarnation
	resent   bool
}

func (e *entry) status() Status {
	s := Status{ID: e.rev.ID, Revision: e.rev.Revision, Subject: e.rev.Subject, LocalStopped: e.stopped, Complete: e.complete}
	for _, t := range e.rev.Targets {
		if !e.received[t.Incarnation] {
			s.missing = append(s.missing, t)
		}
	}
	return s
}

func (e *entry) ready() bool { return e.stopped && len(e.received) == len(e.rev.Targets) }

// Log is the state of every revocation of a desk. The zero value is not
// usable: make one with Replay.
type Log struct {
	opts Options
	run  sync.Mutex // serializes Begin and Redo

	mu      sync.Mutex // guards what the readers see
	byID    map[string]*entry
	order   []*entry
	lastRev uint64
	subject map[string]bool
}

func cloneRevocation(r Revocation) Revocation {
	out := r
	out.Targets = make([]Target, len(r.Targets))
	for i, t := range r.Targets {
		out.Targets[i] = Target{Incarnation: t.Incarnation, DeskConns: slices.Clone(t.DeskConns)}
	}
	return out
}

func corrupt(format string, args ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{ErrCorrupt}, args...)...)
}

func newLog(opts Options) (*Log, error) {
	if opts.DrainTimeout < 0 {
		return nil, invalid("negative drain timeout")
	}
	if opts.DrainTimeout == 0 {
		opts.DrainTimeout = DefaultDrainTimeout
	}
	return &Log{opts: opts, byID: make(map[string]*entry), subject: make(map[string]bool)}, nil
}

func (l *Log) begin(rev Revocation) *entry {
	e := &entry{rev: cloneRevocation(rev), received: make(map[string]bool)}
	l.byID[rev.ID] = e
	l.order = append(l.order, e)
	l.lastRev = rev.Revision
	l.subject[rev.Subject] = true
	return e
}

// Replay rebuilds a log from the records of a sink, in order. It refuses the
// whole replay, wrapping ErrCorrupt, when a begun reuses an ID or does not
// raise the revision, when any other record names an unknown ID or another
// revision, when a receipt names a holder that is not a target, when a complete
// comes before the local stop and every receipt, and when anything follows a
// complete of its revocation. A local-stopped or a receipt written twice is
// tolerated, since a redo after a crash may write one again.
//
// A revocation that is not complete after the replay is pending, and its steps
// have not been sent in this process.
func Replay(records []Record, opts Options) (*Log, error) {
	l, err := newLog(opts)
	if err != nil {
		return nil, err
	}
	for i, r := range records {
		if err := r.Validate(); err != nil {
			return nil, corrupt("record %d: %v", i+1, err)
		}
		if r.Kind == KindBegun {
			if l.byID[r.Revocation.ID] != nil {
				return nil, corrupt("record %d: revocation ID used twice", i+1)
			}
			if r.Revocation.Revision <= l.lastRev {
				return nil, corrupt("record %d: revision does not rise", i+1)
			}
			l.begin(*r.Revocation)
			continue
		}
		id, rev := r.RevokeID, r.Revision
		if r.Kind == KindReceipt {
			id, rev = r.Receipt.RevokeID, r.Receipt.Revision
		}
		e := l.byID[id]
		if e == nil {
			return nil, corrupt("record %d: unknown revocation", i+1)
		}
		if rev != e.rev.Revision {
			return nil, corrupt("record %d: another revision of the revocation", i+1)
		}
		if e.complete {
			return nil, corrupt("record %d: follows the complete record", i+1)
		}
		switch r.Kind {
		case KindLocalStopped:
			e.stopped = true
		case KindReceipt:
			if !slices.ContainsFunc(e.rev.Targets, func(t Target) bool { return t.Incarnation == r.Receipt.Incarnation }) {
				return nil, corrupt("record %d: a receipt of a holder that is not a target", i+1)
			}
			e.received[r.Receipt.Incarnation] = true
		case KindComplete:
			if !e.ready() {
				return nil, corrupt("record %d: complete before the local stop and every receipt", i+1)
			}
			e.complete = true
		}
	}
	return l, nil
}

// Revoked reports whether a begun record for subject exists, complete or
// pending. It is the tombstone the caller checks before it admits or enrolls
// that subject.
func (l *Log) Revoked(subject string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.subject[subject]
}

// Pending lists the revocations that are not complete, by revision.
func (l *Log) Pending() []Status {
	l.mu.Lock()
	defer l.mu.Unlock()
	var out []Status
	for _, e := range l.order {
		if !e.complete {
			out = append(out, e.status())
		}
	}
	return out
}

// ReadyToListen is true when every pending revocation has had its steps sent
// at least once in this process, by Begin or Redo, since the replay. A
// revocation that stays pending after that stays pending and visible.
func (l *Log) ReadyToListen() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, e := range l.order {
		if !e.complete && !e.resent {
			return false
		}
	}
	return true
}
