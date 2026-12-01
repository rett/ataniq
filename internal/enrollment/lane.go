package enrollment

import (
	"context"
	"errors"
	"time"
)

const (
	// lockWait is how long a launch call waits for the store lock before it
	// answers Busy. An advance holds the lock across its witness call, and
	// the home's reply to a bind-launch is due within five seconds.
	lockWait = 3 * time.Second
	// witnessReadDeadline bounds the home's own session-renewing read, wait
	// for the lane included.
	witnessReadDeadline = 2 * time.Second
)

// latch is a one-slot channel lock. Unlike a sync.Mutex it can be waited for
// with a timer or a context. The store keeps two: the store lock, which
// serializes the ledger append and the launch log append, and the lane, which
// lets one witness call at a time through. The order is always the store lock,
// then the lane. A caller that holds only the lane never waits for the store
// lock while it holds it.
type latch chan struct{}

func newLatch() latch { return make(latch, 1) }

func (l latch) held() bool { return len(l) == 1 }

func (l latch) release() { <-l }

// acquire waits for the latch until ctx ends.
func (l latch) acquire(ctx context.Context) error {
	select {
	case l <- struct{}{}:
		return nil
	default:
	}
	select {
	case l <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// lock takes the store lock for a path that must wait for it: an advance, a
// close and the plain reads of the store's own state.
func (s *Store) lock() { s.mu <- struct{}{} }

func (s *Store) unlock() { s.mu.release() }

// lockTimed takes the store lock for a launch call. It waits lockWait, asked
// of the store's timer, and answers Busy when the wait ends or ctx does. It has
// called nothing and written nothing then.
func (s *Store) lockTimed(ctx context.Context) error {
	select {
	case s.mu <- struct{}{}:
		return nil
	default:
	}
	wait := s.timer(lockWait)
	select {
	case s.mu <- struct{}{}:
		return nil
	case <-wait:
		return refuse(Busy, errors.New("the store lock was not free in time"))
	case <-ctx.Done():
		return refuse(Busy, ctx.Err())
	}
}

// enterLane waits for the witness-call lane while the caller holds the store
// lock. An in-flight read is bounded by its own deadline, so the wait is too.
func (s *Store) enterLane(ctx context.Context) error {
	if err := s.lane.acquire(ctx); err != nil {
		return refuse(Unreachable, err)
	}
	return nil
}

func (s *Store) leaveLane() { s.lane.release() }

// needLane refuses a witness call made outside the lane. Every call site holds
// the lane across the whole of its calls; this makes the rule checkable.
func (s *Store) needLane() error {
	if !s.lane.held() {
		return refuse(Unknown, errors.New("witness call outside the lane"))
	}
	return nil
}
