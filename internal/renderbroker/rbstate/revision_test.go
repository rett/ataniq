package rbstate

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"ataniq/internal/renderbroker/rbrecord"
)

// The revision tests leave att-1 of renv-a uncertain with its job stored
// (a launch whose poll found the wall clock spent), then complete deferred
// polls of that job, as status starts them, through handles issued at the
// attempt's revision.

// timedOut launches att-1 on e: job is accepted and the first poll finds the
// wall clock spent, so receipt 1 leaves the attempt uncertain with its job.
func timedOut(t *testing.T, e *admitEnv, job string) {
	t.Helper()
	e.m.transport.script(submitted(job), step{err: ErrWallClock})
	e.provided(t, e.send(t, "att-1", "intent-1", nil, false), 1, rbrecord.ProviderTimeout, "uncertain", "open")
	if a := e.attempt(t, "att-1"); a.Phase != PhaseUncertain || a.JobID == nil || *a.JobID != job || a.SlotsLeft != 2 {
		t.Fatalf("attempt %+v", a)
	}
}

// pollHandle issues the handle of a deferred poll of att-1 at its current
// revision, as status does.
func (e *admitEnv) pollHandle(t *testing.T) string {
	t.Helper()
	a := e.attempt(t, "att-1")
	return e.b.Issue(Deferred{Envelope: "renv-a", Attempt: "att-1", Rev: a.Rev, Phase: a.Phase})
}

// reported requires an answer that appends nothing: kind with code (or
// none), returning exactly the receipts returned, in state.
func reported(t *testing.T, a Answer, kind string, c rbrecord.Code, state string, returned ...int64) {
	t.Helper()
	if a.Kind != kind || code(a) != c || a.EnvelopeState == nil || *a.EnvelopeState != state ||
		a.Receipts == nil || len(a.Receipts) != 0 || !slices.Equal(a.Returned, append([]int64{}, returned...)) {
		t.Fatalf("answer %s %q (%v) in %v returning %v, want %s %q in %s returning %v",
			a.Kind, code(a), a.Err, a.EnvelopeState, a.Returned, kind, c, state, returned)
	}
}

func TestStatusPollRepeatingTimeoutAfterHalt(t *testing.T) {
	e := newAdmitEnv(t, nil)
	timedOut(t, e, "job-1")
	other := e.sealed(t, e.k1, "renv-b", nil)
	e.m.transport.script(step{err: ErrWallClock, then: func() {
		e.m.fault = &fault{at: 1}
		want(t, e.b.Register(other), "error", rbrecord.BrokerDown)
		e.m.fault = nil
	}})
	want(t, e.status(t, "att-1", nil, false), "error", rbrecord.BrokerDown)
	sends(t, e.m.transport, "poll")
}

func TestConcurrentPollHandleCompletion(t *testing.T) {
	e := newAdmitEnv(t, nil)
	timedOut(t, e, "job-1")
	for range 32 {
		handle := e.pollHandle(t)
		e.m.transport.script(step{err: ErrWallClock})
		start := make(chan struct{})
		answers := make(chan Answer, 2)
		for range 2 {
			go func() {
				<-start
				answers <- e.b.Complete(handle)
			}()
		}
		close(start)
		first, second := <-answers, <-answers
		if code(first) == rbrecord.StaleOperation {
			first, second = second, first
		}
		reported(t, first, "stored", "", "open", 1)
		want(t, second, "error", rbrecord.StaleOperation)
		sends(t, e.m.transport, "poll")
	}
}

// unreadyUsage is a ready answer whose cost is present but invalid.
func unreadyUsage(job string) step {
	return answered(200, fmt.Sprintf(`{"id": %q, "status": "Ready", "result": {"samples": [%q]}, "cost": "3", "output_mp": 1.05}`, job, resultURL))
}

func TestRevision(t *testing.T) {
	t.Run("an unchanged poll outcome appends nothing", func(t *testing.T) {
		e := newAdmitEnv(t, nil)
		timedOut(t, e, "job-1")
		n := e.m.transport
		n.script(pending("job-1"), step{err: ErrWallClock})
		h := e.pollHandle(t)
		reported(t, e.unchanged(t, func() Answer { return e.b.Complete(h) }), "stored", "", "open", 1)
		sends(t, n, "poll", "poll")
		// The next poll that finds the job ready settles it once.
		n.script(ready("job-1", resultURL), fetched("image/png", outputPNG))
		r := e.provided(t, e.b.Complete(e.pollHandle(t)), 2, "", "settled", "open")
		sends(t, n, "poll", "fetch")
		if r.Units.Settled != 1 || r.Units.Reserved != 0 || *r.Delivery != "complete" {
			t.Fatalf("receipt %+v", r)
		}
		if a := e.attempt(t, "att-1"); a.Phase != PhaseSettled || a.SlotsLeft != 0 || !slices.Equal(a.Receipts, []int64{1, 2}) {
			t.Fatalf("attempt %+v", a)
		}
		// A handle completes once.
		n.script()
		want(t, e.unchanged(t, func() Answer { return e.b.Complete(h) }), "error", rbrecord.StaleOperation)
		sends(t, n)
	})

	t.Run("overlapping polls settle once", func(t *testing.T) {
		e := newAdmitEnv(t, nil)
		timedOut(t, e, "job-1")
		n := e.m.transport
		first, second := e.pollHandle(t), e.pollHandle(t)
		n.script(ready("job-1", resultURL), fetched("image/png", outputPNG))
		e.provided(t, e.b.Complete(first), 2, "", "settled", "open")
		// The second poll is still sent, then finds the revision changed.
		n.script(ready("job-1", resultURL))
		reported(t, e.unchanged(t, func() Answer { return e.b.Complete(second) }), "stored", rbrecord.AlreadySettled, "open", 2)
		sends(t, n, "poll")
		if entry := e.entry(t); entry.Counters != (rbrecord.Counters{Calls: 1, Settled: 1}) || len(entry.Receipts) != 2 {
			t.Fatalf("entry %+v", entry)
		}
	})

	t.Run("a winner that left the attempt unreadable supersedes", func(t *testing.T) {
		e := newAdmitEnv(t, nil)
		timedOut(t, e, "job-1")
		n := e.m.transport
		first, second := e.pollHandle(t), e.pollHandle(t)
		n.script(unreadyUsage("job-1"), fetched("image/png", outputPNG))
		r := e.provided(t, e.b.Complete(first), 2, rbrecord.UsageUnreadable, "uncertain", "stopped")
		if r.Units.Reserved != 1 {
			t.Fatalf("receipt %+v", r)
		}
		n.script(ready("job-1", resultURL))
		reported(t, e.unchanged(t, func() Answer { return e.b.Complete(second) }), "stored", rbrecord.Superseded, "stopped", 2)
		sends(t, n, "poll")
	})

	t.Run("a poll failure supersedes a poll bound to the old revision", func(t *testing.T) {
		e := newAdmitEnv(t, nil)
		timedOut(t, e, "job-1")
		n := e.m.transport
		first, second := e.pollHandle(t), e.pollHandle(t)
		n.script(answered(503, "{}"))
		r := e.provided(t, e.b.Complete(first), 2, rbrecord.PollFailed, "uncertain", "open")
		if *r.Provider.HTTPStatus != 503 || r.Units.Reserved != 1 {
			t.Fatalf("receipt %+v", r)
		}
		// A later uncertain receipt is general: the attempt keeps the slots
		// of its T-ready outcome and its reconciliation.
		if a := e.attempt(t, "att-1"); a.Phase != PhaseUncertain || a.SlotsLeft != 2 || !slices.Equal(a.Receipts, []int64{1, 2}) {
			t.Fatalf("attempt %+v", a)
		}
		n.script(ready("job-1", resultURL))
		reported(t, e.unchanged(t, func() Answer { return e.b.Complete(second) }), "stored", rbrecord.Superseded, "open", 2)
		sends(t, n, "poll")
	})

	t.Run("a completion while the winner is inside T-ready", func(t *testing.T) {
		e := newAdmitEnv(t, nil)
		timedOut(t, e, "job-1")
		n := e.m.transport
		first, second := e.pollHandle(t), e.pollHandle(t)
		n.script(ready("job-1", resultURL))
		n.suspend = true
		paused := e.b.Complete(first)
		if paused.Kind != "polling" || paused.Handle == nil || len(paused.Receipts) != 0 {
			t.Fatalf("answer %+v", paused)
		}
		n.script(ready("job-1", resultURL))
		reported(t, e.unchanged(t, func() Answer { return e.b.Complete(second) }), "pending", rbrecord.AttemptInFlight, "open", 1)
		sends(t, n, "poll")
		n.script(fetched("image/png", outputPNG))
		e.provided(t, e.b.Complete(*paused.Handle), 2, "", "settled", "open")
		sends(t, n, "fetch")
	})

	t.Run("a pause inside T-ready resumes only where it paused", func(t *testing.T) {
		e := newAdmitEnv(t, nil)
		n := e.m.transport
		n.script(submitted("job-1"), ready("job-1", resultURL))
		n.suspend = true
		paused := e.send(t, "att-1", "intent-1", withWallClock(120), false)
		if paused.Kind != "polling" || paused.Handle == nil {
			t.Fatalf("answer %+v", paused)
		}
		d, c := e.b.Handle(*paused.Handle)
		if start, _ := ParseTime("2026-12-09T10:00:00Z"); c != "" || !d.Deadline.Equal(start.Add(120*time.Second)) {
			t.Fatalf("handle %+v %q", d, c)
		}
		a := e.attempt(t, "att-1")
		stale := e.b.Issue(Deferred{Envelope: "renv-a", Attempt: "att-1", Rev: a.Rev - 1, Phase: PhaseReady})
		n.script()
		reported(t, e.unchanged(t, func() Answer { return e.b.Complete(stale) }), "pending", rbrecord.AttemptInFlight, "open")
		sends(t, n)
		late := e.b.Issue(Deferred{Envelope: "renv-a", Attempt: "att-1", Rev: a.Rev, Phase: PhaseReady})
		e.tick("2026-12-09T10:01:00Z")
		n.script(fetched("image/png", outputPNG))
		e.provided(t, e.b.Complete(*paused.Handle), 1, "", "settled", "open")
		// The resumption keeps what remains of the operation's wall clock.
		if sends(t, n, "fetch"); !n.sent[0].Deadline.Equal(e.b.deps.Monotonic().Add(time.Minute)) {
			t.Fatalf("deadline %v", n.sent[0].Deadline)
		}
		n.script()
		reported(t, e.unchanged(t, func() Answer { return e.b.Complete(late) }), "stored", rbrecord.AlreadySettled, "open", 1)
		sends(t, n)
	})

	t.Run("a stopping outcome is identical only while its stop is unresolved", func(t *testing.T) {
		e := newAdmitEnv(t, nil)
		n := e.m.transport
		n.script(submitted("job-1"), ready("job-other", resultURL))
		e.provided(t, e.send(t, "att-1", "intent-1", nil, false), 1, rbrecord.JobMismatch, "uncertain", "stopped")
		n.script(ready("job-other", resultURL))
		reported(t, e.unchanged(t, func() Answer { return e.b.Complete(e.pollHandle(t)) }), "stored", "", "stopped", 1)
		sends(t, n, "poll")
		e.stopped(t, rbrecord.JobMismatch)

		entry, a := e.entry(t), e.attempt(t, "att-1")
		if s, ok := Unchanged(entry, a, rbrecord.JobMismatch); !ok || s != 1 {
			t.Fatalf("unchanged %d %v", s, ok)
		}
		for _, c := range []rbrecord.Code{rbrecord.PollFailed, rbrecord.ProviderMalformed, rbrecord.ProviderTimeout} {
			if _, ok := Unchanged(entry, a, c); ok {
				t.Fatalf("%s is identical to JOB_MISMATCH", c)
			}
		}
		// Once an owner decision lifts the stop, the same contradiction is
		// new.
		lifted := *entry
		lifted.Stopped = nil
		if _, ok := Unchanged(&lifted, a, rbrecord.JobMismatch); ok {
			t.Fatal("a lifted stop is still identical")
		}
		// A stop of another sequence is not that receipt's.
		lifted.Stopped = []Stop{{Code: string(rbrecord.JobMismatch), Sequence: 2, By: "broker"}}
		if _, ok := Unchanged(&lifted, a, rbrecord.JobMismatch); ok {
			t.Fatal("another stop makes the outcome identical")
		}
		// An outcome that does not stop stays identical whatever the stops.
		timed := newAdmitEnv(t, nil)
		timedOut(t, timed, "job-1")
		entry, a = timed.entry(t), timed.attempt(t, "att-1")
		entry.Stopped = []Stop{{Code: "QARGI_STOP", Sequence: 1, By: "qargi"}}
		if s, ok := Unchanged(entry, a, rbrecord.ProviderTimeout); !ok || s != 1 {
			t.Fatalf("unchanged %d %v", s, ok)
		}
		// Only an uncertain or unreadable attempt has an outcome to repeat.
		a.Phase = PhaseSettled
		if _, ok := Unchanged(entry, a, rbrecord.ProviderTimeout); ok {
			t.Fatal("a settled attempt repeats an uncertain outcome")
		}
	})

	t.Run("a general receipt needs a general slot", func(t *testing.T) {
		e := newAdmitEnv(t, nil)
		// Room for one admission and the tail, nothing more.
		e.configure(t, func(c *Config) { c.Limits.MaxReceiptsPerEnvelope, c.Limits.ReceiptReserve = 5, 0 })
		timedOut(t, e, "job-1")
		n := e.m.transport
		before := e.attempt(t, "att-1")
		n.script(answered(503, "{}"))
		a := e.b.Complete(e.pollHandle(t))
		if a.Kind != "receipt" || code(a) != rbrecord.ReceiptCapReached || len(a.Receipts) != 1 || len(a.Returned) != 0 {
			t.Fatalf("answer %s %q (%v)", a.Kind, code(a), a.Err)
		}
		stop := verifiedBy[*rbrecord.Receipt](t, e.signer, a.Receipts[0])
		if stop.Kind != "stop" || stop.Sequence != 2 {
			t.Fatalf("receipt %+v", stop)
		}
		// The attempt is as it was: its outcome was never applied.
		if got := e.attempt(t, "att-1"); got.Rev != before.Rev || !equalPtr(got.HTTPStatus, before.HTTPStatus) ||
			got.SlotsLeft != 2 || !e.entry(t).Terminal {
			t.Fatalf("attempt %+v", got)
		}
		n.script(answered(503, "{}"))
		reported(t, e.unchanged(t, func() Answer { return e.b.Complete(e.pollHandle(t)) }), "stored", rbrecord.ReceiptLimit, "stopped", 1)
		// The T-ready outcome still has its reserved slot.
		n.script(ready("job-1", resultURL), fetched("image/png", outputPNG))
		e.provided(t, e.b.Complete(e.pollHandle(t)), 3, "", "settled", "stopped")
	})
}

func TestReadyCompletionRetriesAfterClockRollback(t *testing.T) {
	for _, atSend := range []bool{false, true} {
		t.Run(fmt.Sprintf("atSend=%t", atSend), func(t *testing.T) {
			e := newAdmitEnv(t, nil)
			start := time.Unix(5000, 0)
			mono := start
			e.b.deps.Monotonic = func() time.Time { return mono }
			n := e.m.transport
			n.script(submitted("job-1"), ready("job-1", resultURL))
			n.suspend = true
			a := e.send(t, "att-1", "intent-1", withWallClock(10), false)
			if a.Handle == nil {
				t.Fatal("ready attempt was not paused")
			}
			now := e.m.now
			mono = start.Add(8 * time.Second)
			readings := 0
			e.b.deps.Clock = clockFunc(func() string {
				readings++
				if atSend && readings == 1 {
					return now
				}
				return "2026-12-09T09:59:59Z"
			})
			n.script()
			want(t, e.unchanged(t, func() Answer { return e.b.Complete(*a.Handle) }), "error", rbrecord.ClockRollback)
			sends(t, n)
			d, code := e.b.Handle(*a.Handle)
			if code != "" || d.elapsedDeadline.Sub(d.latestMono) != 2*time.Second {
				t.Fatal("clock rollback lost the completion's remaining budget")
			}
			mono = start.Add(time.Second)
			e.b.deps.Clock = clockFunc(func() string { return now })
			n.script(fetched("image/png", outputPNG))
			e.provided(t, e.b.Complete(*a.Handle), 1, "", "settled", "open")
			want(t, e.b.Complete(*a.Handle), "error", rbrecord.StaleOperation)
			sends(t, n, "fetch")
			if got := n.sent[0].Deadline; !got.Equal(start.Add(10 * time.Second)) {
				t.Fatalf("retried fetch deadline = %v, want %v", got, start.Add(10*time.Second))
			}
		})
	}
}
