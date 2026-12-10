package rbstate

import (
	"fmt"
	"regexp"
	"strconv"
	"time"

	"ataniq/internal/renderbroker/rbrecord"
)

// Deferred-operation handles (formats.md section 7.4). Every handle is the
// string i<generation>-op<n>. A handle from another process is refused as
// STALE_OPERATION before any lookup, so it can never consume the new
// process's work (vector 24h); so is a handle this process never issued.

// Deferred is the volatile record of a deferred operation: the attempt it
// works on and the revision and phase it observed when it started, and the
// end of its wall clock. A zero Deadline starts a new wall clock when the
// operation completes (revision.go).
type Deferred struct {
	Envelope, Attempt string
	Rev               int64
	Phase             Phase
	Deadline          time.Time
	latest            time.Time
	elapsedDeadline   time.Time
}

type handles struct {
	next int64
	open map[string]Deferred
	// clocks holds the wall clock, in seconds, of each admission of this
	// process, deferred or immediate, that nothing has sent or decided yet,
	// by envelope and attempt id. Only this process may execute it, so the launch's
	// operation.wall_clock_seconds needs no durable field.
	clocks map[[2]string]int64
}

func (h *handles) reset() { *h = handles{open: map[string]Deferred{}, clocks: map[[2]string]int64{}} }

// keepWallClock keeps the wall clock of an admission for its operation and
// for Execute.
func (b *Broker) keepWallClock(envelopeID, attemptID string, seconds int64) {
	b.state.Lock()
	defer b.state.Unlock()
	b.handles.clocks[[2]string{envelopeID, attemptID}] = seconds
}

// heldWallClock returns the wall clock an admission of this process was
// launched with while this process still holds it: from its admission until
// its submit, an outcome or its refusal at send takes it (takeWallClock).
func (b *Broker) heldWallClock(envelopeID, attemptID string) (int64, bool) {
	b.state.Lock()
	defer b.state.Unlock()
	seconds, ok := b.handles.clocks[[2]string{envelopeID, attemptID}]
	return seconds, ok
}

// takeWallClock returns the wall clock an admission of this process was
// launched with, once.
func (b *Broker) takeWallClock(envelopeID, attemptID string) (int64, bool) {
	b.state.Lock()
	defer b.state.Unlock()
	key := [2]string{envelopeID, attemptID}
	seconds, ok := b.handles.clocks[key]
	delete(b.handles.clocks, key)
	return seconds, ok
}

var handlePattern = regexp.MustCompile(`^i([1-9][0-9]{0,17})-op([1-9][0-9]{0,17})$`)

// Issue records a deferred operation and returns its handle.
func (b *Broker) Issue(d Deferred) string {
	b.state.Lock()
	defer b.state.Unlock()
	b.handles.next++
	h := fmt.Sprintf("i%d-op%d", b.generation, b.handles.next)
	b.handles.open[h] = d
	return h
}

// Handle returns the deferred operation of a handle this process issued and
// has not closed. Any other handle answers STALE_OPERATION, a handle of
// another generation before any lookup.
func (b *Broker) Handle(handle string) (Deferred, rbrecord.Code) {
	return b.lookupHandle(handle, false)
}

// A completion consumes the handle in the same critical section as the
// successful lookup, before it waits for the envelope lock.
func (b *Broker) lookupHandle(handle string, consume bool) (Deferred, rbrecord.Code) {
	m := handlePattern.FindStringSubmatch(handle)
	if m == nil {
		return Deferred{}, rbrecord.StaleOperation
	}
	gen, err := strconv.ParseInt(m[1], 10, 64)
	b.state.Lock()
	defer b.state.Unlock()
	if err != nil || gen != b.generation {
		return Deferred{}, rbrecord.StaleOperation
	}
	d, ok := b.handles.open[handle]
	if !ok {
		return Deferred{}, rbrecord.StaleOperation
	}
	if consume {
		delete(b.handles.open, handle)
	}
	return d, ""
}

// Close ends a deferred operation; its handle is refused from then on.
func (b *Broker) Close(handle string) {
	b.state.Lock()
	defer b.state.Unlock()
	delete(b.handles.open, handle)
}

// Current tells whether an attempt was admitted by this process. A deferred
// admission from an earlier process is refused as STALE_OPERATION (vector
// 24g): restart recovery has already resolved it.
func (b *Broker) Current(a *Attempt) bool {
	b.state.Lock()
	defer b.state.Unlock()
	return a.Epoch != nil && *a.Epoch == b.generation
}
