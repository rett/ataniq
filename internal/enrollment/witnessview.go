package enrollment

import (
	"context"
	"errors"
	"slices"

	"ataniq/internal/checkpoint"
)

// Clock reads the two kernel clocks a launch record carries, in nanoseconds:
// CLOCK_BOOTTIME and CLOCK_REALTIME. A nil Clock means the kernel's.
type Clock interface {
	Boottime() uint64
	Realtime() uint64
}

// WitnessRead is a verified challenged read of the slot that the home made
// with its session key, and the instants it was sent. The home measures the
// age of the view from SentBoottimeNS, the clock reading taken before the
// challenge was sent, never from the reply: a witness that answers late has not
// made the view any younger.
type WitnessRead struct {
	View               checkpoint.View
	Challenge          checkpoint.ID
	SentBoottimeNS     uint64
	SentRealtimeNS     uint64
	FreshReceiptDigest string
}

func (w WitnessRead) clone() WitnessRead {
	w.View.Fresh = checkpoint.Receipt{Body: slices.Clone(w.View.Fresh.Body), Signature: slices.Clone(w.View.Fresh.Signature)}
	if p := w.View.Prior; p != nil {
		w.View.Prior = &checkpoint.Receipt{Body: slices.Clone(p.Body), Signature: slices.Clone(p.Signature)}
	}
	return w
}

// boottime reads CLOCK_BOOTTIME from the store's Clock or the kernel's.
func (s *Store) boottime() uint64 {
	if s.clock != nil {
		return s.clock.Boottime()
	}
	return kernelBoottime()
}

// readClock reads boot time, then real time, from the store's Clock or the
// kernel's.
func (s *Store) readClock() (boot, real uint64) {
	if s.clock != nil {
		boot = s.clock.Boottime()
		real = s.clock.Realtime()
		return boot, real
	}
	boot = kernelBoottime()
	real = kernelRealtime()
	return boot, real
}

// WitnessView makes one challenged session read of the slot (a zero challenge
// means draw one) and installs it as the store's view. The read renews the
// witness's lease for this session. It takes only the witness-call lane for its
// network I/O, with a deadline of two seconds that covers the wait for the
// lane, and then the store lock, for an instant, to install the view: it never
// holds both. When the lane is not free before its context or the deadline
// ends, it answers Busy and has called nothing.
//
// A view that shows another session, or a higher fence, than the store's
// stops the store: WitnessView answers WitnessFenced, every later BindLaunch
// does too, and the caller closes the store and exits. A read that finds the
// slot retired stops the store the same way before it answers Retired: it
// waits for the store lock without a deadline, so a bind that holds the lock
// commits before the retirement is decided and every bind after it is refused
// (N1 section 2.4). Every path that learns of the retirement fences the store:
// AppendAndAdvance and RetryAdvance do the same under the lock they hold. The
// store judges no age and compares no clock: the view's freshness is the
// caller's.
func (s *Store) WitnessView(ctx context.Context, challenge checkpoint.ID) (WitnessRead, error) {
	if s.shut.Load() {
		return WitnessRead{}, refuse(Closed, nil)
	}
	if _, ok := s.client.(checkpoint.SessionClient); !ok {
		return WitnessRead{}, refuse(Unknown, errors.New("witness client cannot make a session read"))
	}
	if challenge == (checkpoint.ID{}) {
		challenge = id()
	}
	rctx, cancel := context.WithTimeout(ctx, witnessReadDeadline)
	defer cancel()
	read, err := s.readView(rctx, challenge)
	if err != nil {
		if isReason(err, Retired) {
			s.latchRetired()
		}
		return WitnessRead{}, err
	}
	// Only now the store lock, for as long as the caller's context allows.
	if err := s.mu.acquire(ctx); err != nil {
		return WitnessRead{}, refuse(Busy, err)
	}
	defer s.unlock()
	if s.files == nil {
		return WitnessRead{}, refuse(Closed, nil)
	}
	if s.fencedBy(read.View.Current) {
		s.stopped, s.fenced = true, true
		return WitnessRead{}, refuse(WitnessFenced, errors.New("the witness shows another session or a higher fence"))
	}
	installed := read.clone()
	s.view = &installed
	return read, nil
}

// latchRetired stops the store for a read that found the slot retired. It
// takes the store lock whatever the caller's context: the retirement is
// decided only under the lock, after the commit of a bind that holds it, and
// is never skipped.
func (s *Store) latchRetired() {
	s.lock()
	defer s.unlock()
	s.latchRetiredLocked()
}

// latchRetiredLocked is latchRetired for a caller that holds the store lock:
// the advance paths, which learn of the retirement under it. Never call
// latchRetired there; the store lock is not reentrant.
func (s *Store) latchRetiredLocked() {
	if s.files != nil {
		s.stopped, s.fenced = true, true
	}
}

// isReason reports whether err is a refusal of the store for reason r.
func isReason(err error, r Reason) bool {
	var e *Error
	return errors.As(err, &e) && e.Reason == r
}

// readView is the lane part of WitnessView.
func (s *Store) readView(ctx context.Context, challenge checkpoint.ID) (WitnessRead, error) {
	if err := s.lane.acquire(ctx); err != nil {
		return WitnessRead{}, refuse(Busy, err)
	}
	defer s.leaveLane()
	// The instants come before the challenge is sent, boot time first.
	boot, real := s.readClock()
	_, v, err := s.sessionRead(ctx, checkpoint.ReadRequest{Slot: s.b.Slot, Challenge: challenge})
	if err != nil {
		return WitnessRead{}, err
	}
	return WitnessRead{View: v, Challenge: challenge, SentBoottimeNS: boot, SentRealtimeNS: real,
		FreshReceiptDigest: checkpoint.ReceiptDigest(v.Fresh)}.clone(), nil
}

// fencedBy reports whether a witness state shows a session other than the
// store's, or a fence above the store's. It runs with the store lock held.
func (s *Store) fencedBy(current checkpoint.State) bool {
	return current.SessionKeyID != s.state.SessionKeyID || current.Fence > s.state.Fence
}

// LastWitnessView returns the view WitnessView installed last, if any.
func (s *Store) LastWitnessView() (WitnessRead, bool) {
	s.lock()
	defer s.unlock()
	if s.files == nil || s.view == nil {
		return WitnessRead{}, false
	}
	return s.view.clone(), true
}
