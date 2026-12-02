package viewdrain

import (
	"context"
	"fmt"
	"slices"
)

// Drainer sends one holder its drain and returns its receipt.
type Drainer interface {
	// Drain fences t.DeskConns at the holder of t.Incarnation and returns the
	// holder's receipt. An error, or no answer before ctx ends, leaves the
	// target without a receipt.
	Drain(ctx context.Context, rev Revocation, t Target) (Receipt, error)
}

// StopLocal stops the caller's own senders of the revoked connections. It
// returns nil only when every one of them has returned.
type StopLocal func(ctx context.Context, rev Revocation) error

// Begin records a revocation and fences it. In order it validates rev and
// refuses a used ID or a revision that does not rise, with nothing appended;
// appends begun, and dispatches nothing if that fails; calls stop and, on nil,
// appends local-stopped; sends every target its drain concurrently, each under
// the log's timeout; appends each matching receipt as it arrives; and, when the
// local stop and every receipt are recorded, appends complete. It returns the
// revocation's status, which is pending until complete. A sink error ends the
// run and is returned.
func (l *Log) Begin(ctx context.Context, sink Sink, rev Revocation, stop StopLocal, d Drainer) (Status, error) {
	if sink == nil || stop == nil || d == nil {
		return Status{}, invalid("a sink, a local stop and a drainer are required")
	}
	if err := rev.Validate(); err != nil {
		return Status{}, err
	}
	l.run.Lock()
	defer l.run.Unlock()
	l.mu.Lock()
	used, last := l.byID[rev.ID] != nil, l.lastRev
	l.mu.Unlock()
	if used {
		return Status{}, ErrUsed
	}
	if rev.Revision <= last {
		return Status{}, fmt.Errorf("%w: %d after %d", ErrRevision, rev.Revision, last)
	}
	rev = cloneRevocation(rev)
	if err := sink.Append(Record{Kind: KindBegun, Revocation: &rev}); err != nil {
		return Status{}, err
	}
	l.mu.Lock()
	e := l.begin(rev)
	l.mu.Unlock()
	err := l.execute(ctx, sink, e, stop, d)
	return l.statusOf(e), err
}

// Redo runs the missing steps of every pending revocation again, by revision:
// the local stop when it is not recorded, then the drain of each target that
// has no receipt, with the record rules of Begin. It returns the status of each
// revocation it ran. A sink error ends it and is returned.
func (l *Log) Redo(ctx context.Context, sink Sink, stop StopLocal, d Drainer) ([]Status, error) {
	if sink == nil || stop == nil || d == nil {
		return nil, invalid("a sink, a local stop and a drainer are required")
	}
	l.run.Lock()
	defer l.run.Unlock()
	l.mu.Lock()
	var todo []*entry
	for _, e := range l.order {
		if !e.complete {
			todo = append(todo, e)
		}
	}
	l.mu.Unlock()
	var out []Status
	for _, e := range todo {
		err := l.execute(ctx, sink, e, stop, d)
		out = append(out, l.statusOf(e))
		if err != nil {
			return out, err
		}
	}
	return out, nil
}

func (l *Log) statusOf(e *entry) Status {
	l.mu.Lock()
	defer l.mu.Unlock()
	return e.status()
}

// apply appends r and then, once it is durable, changes the state with f.
func (l *Log) apply(sink Sink, r Record, f func()) error {
	if err := sink.Append(r); err != nil {
		return err
	}
	l.mu.Lock()
	f()
	l.mu.Unlock()
	return nil
}

type answer struct {
	target  Target
	receipt Receipt
	err     error
}

// execute sends the missing steps of e. The caller holds l.run.
func (l *Log) execute(ctx context.Context, sink Sink, e *entry, stop StopLocal, d Drainer) error {
	rev := cloneRevocation(e.rev)
	l.mu.Lock()
	stopped := e.stopped
	l.mu.Unlock()
	if !stopped {
		if err := stop(ctx, cloneRevocation(rev)); err == nil {
			if err := l.apply(sink, Record{Kind: KindLocalStopped, RevokeID: rev.ID, Revision: rev.Revision}, func() { e.stopped = true }); err != nil {
				return err
			}
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	missing := l.statusOf(e).missing
	answers := make(chan answer, len(missing))
	for _, t := range missing {
		go func(t Target) {
			// The drainer is asked under its own deadline, and a drainer that
			// ignores it is left behind: its answer lands in a buffered channel.
			tctx, cancel := context.WithTimeout(ctx, l.opts.DrainTimeout)
			defer cancel()
			got := make(chan answer, 1)
			go func() {
				r, err := d.Drain(tctx, cloneRevocation(rev), Target{Incarnation: t.Incarnation, DeskConns: slices.Clone(t.DeskConns)})
				got <- answer{target: t, receipt: r, err: err}
			}()
			select {
			case a := <-got:
				answers <- a
			case <-tctx.Done():
				answers <- answer{target: t, err: tctx.Err()}
			}
		}(t)
	}
	var failed error
	for range missing {
		a := <-answers
		if failed != nil || a.err != nil || !matches(rev, a.target, a.receipt) {
			continue
		}
		rec := a.receipt
		if err := l.apply(sink, Record{Kind: KindReceipt, Receipt: &rec}, func() { e.received[a.target.Incarnation] = true }); err != nil {
			failed = err
		}
	}
	// Every drain was sent, so the fence has been re-sent in this process, even
	// when a holder did not answer.
	l.mu.Lock()
	e.resent = true
	ready := e.ready()
	l.mu.Unlock()
	if failed != nil {
		return failed
	}
	if ready {
		return l.apply(sink, Record{Kind: KindComplete, RevokeID: rev.ID, Revision: rev.Revision}, func() { e.complete = true })
	}
	return nil
}

// matches reports whether r answers the drain of t for rev: the same ID,
// revision and incarnation, and a valid receipt.
func matches(rev Revocation, t Target, r Receipt) bool {
	return r.RevokeID == rev.ID && r.Revision == rev.Revision && r.Incarnation == t.Incarnation && r.Validate() == nil
}
