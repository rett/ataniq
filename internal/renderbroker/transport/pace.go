package transport

import (
	"context"
	"time"

	"ataniq/internal/renderbroker/rbstate"
)

// Poll pacing. The core polls a pending job again at once (rbstate's poll
// loop), so the transport spaces the polls of one job: no poll goes out
// sooner than the poll interval after the previous poll of the same job. A
// job is known by its poll URL, which holds the origin, the poll path and
// the job id. Overlapping polls of one job queue behind each other.
//
// generator-rules/1 declares no poll interval and its schema is closed, so
// the interval is Options.PollInterval, not a reading of the pack.

// pace waits until the poll of the job at address may go out. A wait that
// would use up the remaining wall clock sends nothing: rbstate.ErrWallClockBeforeDial.
func (t *Transport) pace(ctx context.Context, address string, remaining time.Duration) error {
	t.pacing.Lock()
	now := t.h.now()
	for job, at := range t.polled {
		if !now.Before(at.Add(t.interval)) {
			delete(t.polled, job)
		}
	}
	next := now
	if last, ok := t.polled[address]; ok {
		next = last.Add(t.interval)
	}
	wait := next.Sub(now)
	if wait >= remaining {
		t.pacing.Unlock()
		return rbstate.ErrWallClockBeforeDial
	}
	t.polled[address] = next
	t.pacing.Unlock()
	if err := t.h.sleep(ctx, wait); err != nil {
		return rbstate.ErrWallClockBeforeDial
	}
	return nil
}
