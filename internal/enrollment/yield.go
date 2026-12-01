package enrollment

import (
	"context"
	"errors"
	"time"

	"ataniq/internal/checkpoint"
)

// yieldTimeout bounds the yield of a stopping home: the unit allows 30 s to
// stop, and the home keeps its link up for the receipt for at most 20 s.
const yieldTimeout = 20 * time.Second

// Shutdown is the clean stop of the home (path Y of the N1 note), in this
// order: it stops issuing, it yields the witness session, it closes the store.
//
//  1. Stop issuing. It takes the store's lock, which waits for an advance in
//     flight to finish its sync, and from then on AppendAndAdvance and Ledger
//     report the store closed. It then takes the witness-call lane, which waits
//     for a read of the home's own in flight (its deadline bounds the wait), and
//     holds it to the end, so the yield is the only call at the witness.
//  2. A pending stage means no yield. The home retries the staged advance in
//     this process, which still holds the session key; whether or not that
//     settles it, it then closes without yielding, so the witness still shows
//     the old session and the next process either resumes the stage (if the
//     retry failed) or reclaims after the lease.
//  3. Otherwise it yields: a witness mutation signed by the home key and the
//     current session key, over the exact current state and the launch-log head.
//     It waits for the signed receipt for at most 20 s.
//  4. It closes the store, which zeroes the session key and releases the lock.
//
// A yield that does not get through (no network, a refusal, a lost reply) leaves
// the session at the witness, and the next process falls back to the reclaim
// path; the error says why, and the store is closed all the same. yielded
// is true only when the witness's signed receipt for the yield was verified.
func (s *Store) Shutdown(ctx context.Context, launch checkpoint.LaunchHead) (yielded bool, err error) {
	s.lock()
	defer s.unlock()
	if s.files == nil {
		return false, nil
	}
	s.stopped = true
	defer func() { err = errors.Join(err, s.closeLocked()) }()
	// The lane is held to the end, as an advance holds it: a read of the
	// home's own in flight finishes first, and the yield is the only call.
	if err := s.enterLane(ctx); err != nil {
		return false, err
	}
	defer s.leaveLane()

	stage, serr := s.files.stage()
	if serr != nil {
		return false, serr
	}
	if s.pending != nil || stage != nil {
		if s.pending == nil {
			return false, refuse(Interrupted, errors.New("a staged advance is not settled"))
		}
		_, rerr := s.retryLocked(ctx)
		return false, rerr
	}
	if s.launch != nil {
		// With a launch log the yield names the log's own head: a zero head
		// means it, and no other is accepted.
		if s.launch.broken {
			return false, refuse(Interrupted, errors.New("the launch log write was not completed"))
		}
		head := s.launchHead()
		if launch != (checkpoint.LaunchHead{}) && launch != head {
			return false, refuse(InvalidRestart, errors.New("launch log head is not the log's"))
		}
		launch = head
	}
	if !launchOK(launch) {
		return false, refuse(InvalidRestart, errors.New("launch log head"))
	}
	sc, ok := s.client.(checkpoint.SessionClient)
	if !ok {
		return false, refuse(Unknown, errors.New("witness client cannot yield"))
	}
	ctx, cancel := context.WithTimeout(ctx, yieldTimeout)
	defer cancel()
	v, err := s.read(ctx, checkpoint.ID{})
	if err != nil {
		return false, err
	}
	if v.Current != s.state {
		// The challenged read proves this session has lost its fence. There is
		// nothing of ours to hand back.
		return false, refuse(Occupied, checkpoint.ErrStale)
	}
	q := checkpoint.Yield{Mutation: checkpoint.Mutation{ID: id(), Expected: s.state}, Launch: launch}
	r, err := sc.Yield(ctx, q)
	if err != nil {
		return false, witnessError(err)
	}
	if _, err := s.confirm(ctx, "yield", q, r); err != nil {
		return false, err
	}
	return true, nil
}
