package rbstate

import (
	"bytes"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"ataniq/internal/renderbroker/rbrecord"
)

// errLoad is the failure an injected load answers.
var errLoad = errors.New("injected load failure")

// downAfterSend requires the answer of an operation whose write failed
// after its send: BROKER_DOWN with the broker down, the store still holding
// attempt admitted with no receipt, its reservation open.
func (e *admitEnv) downAfterSend(t *testing.T, a Answer, attempt string) {
	t.Helper()
	if code(a) != rbrecord.BrokerDown || !e.b.Down() {
		t.Fatalf("the failed write after the send answered %s %q (%v) with the broker down %v, want BROKER_DOWN and down",
			a.Kind, code(a), a.Err, e.b.Down())
	}
	got := e.attempt(t, attempt)
	if got.Phase != PhaseAdmitted || len(got.Receipts) != 0 || got.Reserved != 1 ||
		e.entry(t).Counters.ReservedOpen != 1 {
		t.Fatalf("attempt after the failed write %+v", got)
	}
}

// restartUnknown restarts the broker and requires the attempt's recovery
// receipt: uncertain RESTART_OUTCOME_UNKNOWN with the reservation kept
// (section 7.3), never a release.
func (e *admitEnv) restartUnknown(t *testing.T, attempt string) {
	t.Helper()
	r := e.b.Restart()
	if r.Kind != "recovered" || len(r.Receipts) != 1 || e.b.Down() {
		t.Fatalf("the restart answered %s %q with %d receipts (%v)", r.Kind, code(r), len(r.Receipts), r.Err)
	}
	receipt := verifiedBy[*rbrecord.Receipt](t, e.signer, r.Receipts[0])
	if receipt.Code == nil || *receipt.Code != rbrecord.RestartOutcomeUnknown || receipt.Status == nil ||
		*receipt.Status != "uncertain" || receipt.Units == nil || receipt.Units.Reserved != 1 ||
		receipt.Cumulative.ReservedOpen != 1 {
		t.Fatalf("recovery receipt %+v", receipt)
	}
	if got := e.attempt(t, attempt); got.Phase != PhaseUncertain || got.Reserved != 1 {
		t.Fatalf("attempt after the restart %+v", got)
	}
}

// Finding 2 of the 2026-12-10 review: once the operation gave the Transport
// its submit, any write of it that fails takes the broker down, whatever
// failed, so nothing but a startup decides an attempt the provider may have
// received. Before, a load failure or a clock behind the floor at T-accept
// or at the first outcome answered with the broker still serving, and a
// later stop and execution released the units of a sent request.
func TestWriteFailureAfterSendTakesBrokerDown(t *testing.T) {
	t.Run("a clock behind the floor at T-accept", func(t *testing.T) {
		e := newAdmitEnv(t, nil)
		e.admitted(t, e.send(t, "att-1", "intent-1", nil, true))
		e.tick("2026-12-09T10:01:00Z")
		// The clock steps back while the submit is out.
		accepted := submitted("job-1")
		accepted.at = "2026-12-09T09:30:00Z"
		e.m.transport.script(accepted)
		e.downAfterSend(t, e.execute("att-1"), "att-1")
		sends(t, e.m.transport, "submit")
		// Down, the broker takes no stop and executes nothing.
		e.tick("2026-12-09T10:02:00Z")
		want(t, e.unchanged(t, func() Answer { return e.b.Stop(e.notification(t, "OUTPUT_MISMATCH", nil, nil)) }),
			"error", rbrecord.BrokerDown)
		want(t, e.unchanged(t, func() Answer { return e.execute("att-1") }), "error", rbrecord.BrokerDown)
		e.restartUnknown(t, "att-1")
	})

	t.Run("a store that cannot be loaded at the first outcome", func(t *testing.T) {
		e := newAdmitEnv(t, nil)
		e.tick("2026-12-09T10:01:00Z")
		// An immediate launch whose connection is lost, and whose outcome
		// write then cannot read the store.
		e.m.transport.script(step{err: ErrConnectionLost, then: func() { e.m.loadErr = errLoad }})
		a := e.send(t, "att-1", "intent-1", nil, false)
		e.m.loadErr = nil
		if !errors.Is(a.Err, errLoad) {
			t.Fatalf("the answer carries %v, want the load failure", a.Err)
		}
		e.downAfterSend(t, a, "att-1")
		e.restartUnknown(t, "att-1")
	})

	t.Run("a failure before the send changes nothing and keeps serving", func(t *testing.T) {
		e := newAdmitEnv(t, nil)
		e.admitted(t, e.send(t, "att-1", "intent-1", nil, true))
		e.tick("2026-12-09T10:01:00Z")
		e.m.loadErr = errLoad
		a := e.execute("att-1")
		e.m.loadErr = nil
		if code(a) != rbrecord.BrokerDown || e.b.Down() {
			t.Fatalf("a load failure before the send answered %s %q with the broker down %v", a.Kind, code(a), e.b.Down())
		}
		// The admission is still this process's to send.
		e.reachesSend(t, "att-1", 1)
	})
}

// Finding 2, its second half: an execution that went as far as the
// Transport took the launch's wall clock. A later execution of the same
// admission is STALE_OPERATION before the send-time recheck, even while the
// store still shows it admitted with no receipt, so a stop or expiry never
// releases the units of a request the provider may have received.
func TestExecuteAfterTheWallClockWasTaken(t *testing.T) {
	for _, tc := range []struct {
		name  string
		after func(t *testing.T, e *admitEnv)
	}{
		{"a stop", func(t *testing.T, e *admitEnv) {
			e.appended(t, e.b.Stop(e.notification(t, "OUTPUT_MISMATCH", nil, nil)), 1, rbrecord.QargiStop, nil, "stopped")
		}},
		{"expiry", func(t *testing.T, e *admitEnv) { e.tick("2026-12-15T00:00:00Z") }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newAdmitEnv(t, nil)
			e.admitted(t, e.send(t, "att-1", "intent-1", nil, true))
			e.tick("2026-12-09T10:01:00Z")
			// An execution that sent and whose writes all failed leaves
			// this: the store shows the admission, the clock is gone.
			if _, held := e.b.takeWallClock("renv-a", "att-1"); !held {
				t.Fatal("the deferred admission holds no wall clock")
			}
			tc.after(t, e)
			want(t, e.unchanged(t, func() Answer { return e.execute("att-1") }), "error", rbrecord.StaleOperation)
			sends(t, e.m.transport)
			if got := e.attempt(t, "att-1"); got.Phase != PhaseAdmitted || got.Reserved != 1 {
				t.Fatalf("attempt %+v", got)
			}
		})
	}

	t.Run("a refusal at send takes the clock", func(t *testing.T) {
		e := newAdmitEnv(t, nil)
		e.admitted(t, e.send(t, "att-1", "intent-1", nil, true))
		e.tick("2026-12-15T00:00:00Z")
		e.refusedAtSend(t, "att-1", 1, rbrecord.EnvelopeExpired, "refused", "open")
		if _, held := e.b.heldWallClock("renv-a", "att-1"); held {
			t.Fatal("the refused admission still holds its wall clock")
		}
	})
}

// clockFunc is a Clock that answers what its function does.
type clockFunc func() string

func (c clockFunc) Now() string { return c() }

// Finding 1 of the second-model review: begin checks the down state once, at
// the start of an operation, so an execution past that check reached the
// Transport after another operation had halted the broker. Send checks it
// again as the last step before the Transport: an execution paused at its
// first clock reading while a halt comes sends nothing, writes nothing and
// answers BROKER_DOWN.
func TestNoSendAfterConcurrentHalt(t *testing.T) {
	e := newAdmitEnv(t, nil)
	e.admitted(t, e.send(t, "att-1", "intent-1", nil, true))
	e.tick("2026-12-09T10:01:00Z")
	entered, proceed := make(chan struct{}), make(chan struct{})
	var first sync.Once
	e.b.deps.Clock = clockFunc(func() string {
		first.Do(func() {
			close(entered)
			<-proceed
		})
		return e.m.now
	})
	e.m.transport.script(submitted("job-1"))
	before := e.domains()
	done := make(chan Answer, 1)
	go func() { done <- e.execute("att-1") }()
	<-entered
	e.b.halt(errLoad)
	close(proceed)
	a := <-done
	if code(a) != rbrecord.BrokerDown || !errors.Is(a.Err, errDown) || !e.b.Down() {
		t.Fatalf("the execution answered %s %q (%v) with the broker down %v, want BROKER_DOWN, nothing sent",
			a.Kind, code(a), a.Err, e.b.Down())
	}
	if len(e.m.transport.sent) != 0 {
		t.Fatalf("%d requests reached the Transport after the halt", len(e.m.transport.sent))
	}
	if !bytes.Equal(before, e.domains()) {
		t.Fatal("the execution wrote after the halt")
	}
}

// Finding 2 of the second-model review: Execute checked its clock reading
// against the witnessed floor, and the send read the clock again and sent at
// that second reading unchecked. Every request now reads the clock afresh
// and checks it against the witnessed floor: a submit behind it is
// CLOCK_ROLLBACK before anything is sent or written, and the admission stays
// this process's to send; once a request went out, one behind it takes the
// broker down.
func TestNoSendBehindTheFloor(t *testing.T) {
	t.Run("the submit", func(t *testing.T) {
		e := newAdmitEnv(t, nil)
		e.tick("2026-12-09T10:02:00Z")
		e.admitted(t, e.send(t, "att-1", "intent-1", nil, true))
		reads := 0
		e.b.deps.Clock = clockFunc(func() string {
			reads++
			if reads == 1 {
				return "2026-12-09T10:02:01Z"
			}
			return "2026-12-09T10:01:59Z"
		})
		e.m.transport.script()
		a := e.unchanged(t, func() Answer { return e.execute("att-1") })
		want(t, a, "error", rbrecord.ClockRollback)
		sends(t, e.m.transport)
		if e.b.Down() {
			t.Fatal("a refusal before the send took the broker down")
		}
		// The clock back past the floor, the same admission is sent.
		e.b.deps.Clock = e.m
		e.tick("2026-12-09T10:02:05Z")
		e.reachesSend(t, "att-1", 1)
	})

	t.Run("a poll after T-accept", func(t *testing.T) {
		e := newAdmitEnv(t, nil)
		e.admitted(t, e.send(t, "att-1", "intent-1", nil, true))
		e.tick("2026-12-09T10:01:00Z")
		// T-accept is written at 10:03; the clock then reads 10:02:30
		// for the poll.
		accepted := submitted("job-1")
		accepted.at = "2026-12-09T10:03:00Z"
		e.m.transport.script(accepted)
		e.m.onCheckpoint = func(point string) {
			if point == AfterRecord {
				e.m.now = "2026-12-09T10:02:30Z"
			}
		}
		a := e.execute("att-1")
		if code(a) != rbrecord.BrokerDown || !errors.Is(a.Err, ErrClockRollback) || !e.b.Down() {
			t.Fatalf("the poll behind the floor answered %s %q (%v) with the broker down %v, want BROKER_DOWN and down",
				a.Kind, code(a), a.Err, e.b.Down())
		}
		sends(t, e.m.transport, "submit")
		if got := e.attempt(t, "att-1"); got.Phase != PhaseAccepted || got.Reserved != 1 {
			t.Fatalf("attempt after the refused poll %+v", got)
		}
	})
}

// Finding 3 of the second-model review: when the Transport answered that no
// key is on file, the refusal at send it wrote bypassed the operation's
// failed path, so a write that failed answered BROKER_DOWN with the broker
// still serving, and a later execution could act on the attempt. That write
// follows a request given to the Transport, so it takes the broker down as
// every other write of the operation does; a startup decides the attempt.
func TestFailedMissingKeyRefusalTakesBrokerDown(t *testing.T) {
	e := newAdmitEnv(t, nil)
	e.admitted(t, e.send(t, "att-1", "intent-1", nil, true))
	e.tick("2026-12-09T10:01:00Z")
	e.m.transport.script(step{err: fmt.Errorf("transport refusal: %w", ErrNoKey), then: func() { e.m.loadErr = errLoad }})
	a := e.execute("att-1")
	e.m.loadErr = nil
	if !errors.Is(a.Err, errLoad) {
		t.Fatalf("the answer carries %v, want the load failure", a.Err)
	}
	e.downAfterSend(t, a, "att-1")
	sends(t, e.m.transport, "submit")
	// Down, the broker executes nothing more.
	want(t, e.unchanged(t, func() Answer { return e.execute("att-1") }), "error", rbrecord.BrokerDown)
	e.restartUnknown(t, "att-1")
}

// slowKeyCheck is a scripted Transport whose key check takes time: it runs
// elapse before it answers.
type slowKeyCheck struct {
	*scripted
	elapse func()
}

func (s slowKeyCheck) HoldsKey(label string) bool {
	s.elapse()
	return s.scripted.HoldsKey(label)
}

func TestExecuteRetainsAdmissionBudget(t *testing.T) {
	for _, tc := range []struct {
		name        string
		retryAtGate bool
		left        time.Duration
	}{
		{"after key check", false, 2 * time.Second},
		{"after another refused execute", true, time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newAdmitEnv(t, nil)
			e.admitted(t, e.send(t, "att-1", "intent-1", withWallClock(10), true))
			base := time.Unix(1000, 0)
			mono, wall := base, e.m.now
			e.b.deps.Monotonic = func() time.Time { return mono }
			e.m.transport.script()
			e.b.deps.Transport = slowKeyCheck{e.m.transport, func() {
				mono = base.Add(8 * time.Second)
				e.tick("2026-12-09T09:59:59Z")
			}}
			want(t, e.execute("att-1"), "error", rbrecord.ClockRollback)
			sends(t, e.m.transport)

			// A second refusal at the gate observes another second spent.
			if tc.retryAtGate {
				mono = base.Add(9 * time.Second)
				want(t, e.execute("att-1"), "error", rbrecord.ClockRollback)
				sends(t, e.m.transport)
			}
			budget, ok := e.b.heldWallClock("renv-a", "att-1")
			if !ok || budget.elapsedDeadline.Sub(budget.latestMono) != tc.left {
				t.Fatalf("refused execution did not retain %v of its budget", tc.left)
			}
			// Neither clock correction may extend the original deadline.
			e.tick(wall)
			mono = base.Add(3 * time.Second)
			e.b.deps.Transport = e.m.transport
			e.reachesSend(t, "att-1", 1)
			if got := e.m.transport.sent[0].Deadline; !got.Equal(base.Add(10 * time.Second)) {
				t.Fatalf("submit deadline %v, want %v", got, base.Add(10*time.Second))
			}
		})
	}
}

// advancing is a Clock that starts at from and moves one second forward at
// every reading.
func advancing(t *testing.T, from string) Clock {
	t.Helper()
	at, err := ParseTime(from)
	if err != nil {
		t.Fatal(err)
	}
	return clockFunc(func() string {
		now := at
		at = at.Add(time.Second)
		return now.UTC().Format(time.RFC3339)
	})
}

// Finding 1 of the third review: the send compared its reading with a floor
// the operation saved, not with the witnessed one. Another envelope's write
// could raise the witnessed floor while the operation ran, and a poll then
// went out below it; and a reading the operation took but never wrote, or a
// reservation it wrote at a later reading than the one it saved, refused a
// request the witness allows. Every request now reads the clock afresh, just
// before it is sent, and checks it against the witnessed floor alone (items
// 1, 2 and 5: the timeout of the submit is what remains at that reading).
func TestEveryRequestTakesTheWitnessedFloor(t *testing.T) {
	t.Run("a poll after another envelope raised the floor", func(t *testing.T) {
		e := newAdmitEnv(t, nil)
		e.admitted(t, e.send(t, "att-1", "intent-1", nil, true))
		e.tick("2026-12-09T10:01:00Z")
		// While the first poll is out, a registration at 10:03 raises the
		// witnessed floor; the clock then reads 10:02 for the next poll.
		first := pending("job-1")
		first.then = func() {
			e.tick("2026-12-09T10:03:00Z")
			e.ackOf(t, e.b.Register(e.sealed(t, e.k1, "renv-b", nil)), "open")
			e.tick("2026-12-09T10:02:00Z")
		}
		e.m.transport.script(submitted("job-1"), first)
		a := e.execute("att-1")
		if code(a) != rbrecord.BrokerDown || !errors.Is(a.Err, ErrClockRollback) || !e.b.Down() {
			t.Fatalf("the poll behind the witnessed floor answered %s %q (%v) with the broker down %v, want BROKER_DOWN and down",
				a.Kind, code(a), a.Err, e.b.Down())
		}
		sends(t, e.m.transport, "submit", "poll")
		if got := e.attempt(t, "att-1"); got.Phase != PhaseAccepted || got.Reserved != 1 {
			t.Fatalf("attempt after the refused poll %+v", got)
		}
	})

	t.Run("a reading the operation took is not the floor", func(t *testing.T) {
		e := newAdmitEnv(t, nil)
		e.admitted(t, e.send(t, "att-1", "intent-1", nil, true))
		// Execute reads 10:03 and writes nothing at it; every later reading
		// is 10:02, past the witnessed floor of 10:00.
		reads := 0
		e.b.deps.Clock = clockFunc(func() string {
			reads++
			if reads == 1 {
				return "2026-12-09T10:03:00Z"
			}
			return "2026-12-09T10:02:00Z"
		})
		e.m.transport.script(step{err: ErrConnectionLost})
		e.provided(t, e.execute("att-1"), 1, rbrecord.ProviderNoAnswer, "uncertain", "open")
		sends(t, e.m.transport, "submit")
	})

	t.Run("a refetch whose reservation raised the floor", func(t *testing.T) {
		e := newAdmitEnv(t, nil)
		fetchFailed(t, e)
		e.tick("2026-12-09T10:05:00Z")
		// The status reads the clock, writes the publication slot at a
		// later reading, and fetches at a later one still.
		e.b.deps.Clock = advancing(t, e.m.now)
		e.m.transport.script(fetched("image/png", outputPNG))
		r := e.appended(t, e.status(t, "att-1", nil, false), 2, "", []int64{1}, "open")
		sends(t, e.m.transport, "fetch")
		if *r.Status != "settled" || *r.Delivery != "complete" {
			t.Fatalf("receipt %+v", r)
		}
	})

	t.Run("the submit's timeout is what remains at its own reading", func(t *testing.T) {
		e := newAdmitEnv(t, nil)
		e.admitted(t, e.send(t, "att-1", "intent-1", nil, true))
		e.tick("2026-12-09T10:01:00Z")
		// The recheck starts the 300 s wall clock at 10:01; its key check
		// takes four minutes.
		e.b.deps.Transport = slowKeyCheck{e.m.transport, func() { e.tick("2026-12-09T10:05:00Z") }}
		e.m.transport.script(step{err: ErrConnectionLost})
		e.provided(t, e.execute("att-1"), 1, rbrecord.ProviderNoAnswer, "uncertain", "open")
		sends(t, e.m.transport, "submit")
		if got := e.m.transport.sent[0].Deadline.Sub(e.b.deps.Monotonic()); got != time.Minute {
			t.Fatalf("the submit went out with a timeout of %v, want the 1m0s that remained", got)
		}
	})
}

// Finding 2 of the third review: the send-time recheck judged the validity
// window at a reading taken before its slow steps, and the submit went out
// at that reading after the envelope had expired. The submit now judges the
// window again at its own reading: an expiry crossed while the recheck ran
// is the refusal at send of A7, ENVELOPE_EXPIRED, at that reading, and
// nothing is sent.
func TestExpiryCrossedDuringTheRecheck(t *testing.T) {
	e := newAdmitEnv(t, func(r map[string]any) { r["expires_at"] = "2026-12-09T10:03:00Z" })
	e.admitted(t, e.send(t, "att-1", "intent-1", nil, true))
	e.tick("2026-12-09T10:01:00Z")
	// The recheck finds the window open at 10:01; its key check ends at
	// the expiry, inside the operation's wall clock.
	e.b.deps.Transport = slowKeyCheck{e.m.transport, func() { e.tick("2026-12-09T10:03:00Z") }}
	e.m.transport.script()
	e.refusedAtSendAnswer(t, e.execute("att-1"), "att-1", 1, rbrecord.EnvelopeExpired)
	sends(t, e.m.transport)
	if _, w := e.m.docs(t); w.LastTime == nil || *w.LastTime != "2026-12-09T10:03:00Z" {
		t.Fatalf("the refusal was not written at the submit's reading: floor %v", w.LastTime)
	}
	if _, held := e.b.heldWallClock("renv-a", "att-1"); held {
		t.Fatal("the refused admission still holds its wall clock")
	}
}

// Finding 3 of the third review: a halt stopped the requests of other
// operations but not their writes. An operation whose submit was out when
// the halt came signed and committed a receipt for what came back, with the
// broker down. Every write at run time now checks the down state just before
// its first save: the operation writes nothing, answers BROKER_DOWN, and the
// next startup books the attempt RESTART_OUTCOME_UNKNOWN.
func TestHaltFencesWrites(t *testing.T) {
	t.Run("a halt while the submit is out", func(t *testing.T) {
		e := newAdmitEnv(t, nil)
		e.admitted(t, e.send(t, "att-1", "intent-1", nil, true))
		e.tick("2026-12-09T10:01:00Z")
		var before []byte
		e.m.transport.script(step{err: ErrConnectionLost, then: func() {
			before = e.domains()
			e.b.halt(errLoad)
		}})
		a := e.execute("att-1")
		sends(t, e.m.transport, "submit")
		if !bytes.Equal(before, e.domains()) {
			t.Fatal("the operation wrote after the halt")
		}
		e.downAfterSend(t, a, "att-1")
		e.restartUnknown(t, "att-1")
	})

	t.Run("a halt before the submit", func(t *testing.T) {
		e := newAdmitEnv(t, nil)
		e.admitted(t, e.send(t, "att-1", "intent-1", nil, true))
		e.tick("2026-12-09T10:01:00Z")
		e.b.deps.Transport = slowKeyCheck{e.m.transport, func() { e.b.halt(errLoad) }}
		e.m.transport.script()
		a := e.unchanged(t, func() Answer { return e.execute("att-1") })
		if code(a) != rbrecord.BrokerDown || !e.b.Down() {
			t.Fatalf("the execution answered %s %q (%v) with the broker down %v, want BROKER_DOWN, nothing sent",
				a.Kind, code(a), a.Err, e.b.Down())
		}
		sends(t, e.m.transport)
		e.restartUnknown(t, "att-1")
	})

	t.Run("each write refuses once the broker is down", func(t *testing.T) {
		e := newAdmitEnv(t, nil)
		e.b.halt(errLoad)
		before := e.domains()
		if err := e.b.envelopeAt("renv-a", e.m.now, func(s *StoreDoc, _ *WitnessDoc) error {
			s.Envelopes["renv-a"].EvidenceBytes++
			return nil
		}); !errors.Is(err, errFenced) || code(refusedBy(err)) != rbrecord.BrokerDown {
			t.Fatalf("an envelope write after the halt answered %v", err)
		}
		if err := e.b.globalAt(e.m.now, func(*StoreDoc, *WitnessDoc) error { return nil }); !errors.Is(err, errFenced) {
			t.Fatalf("a global write after the halt answered %v", err)
		}
		if !bytes.Equal(before, e.domains()) {
			t.Fatal("a write went through after the halt")
		}
	})
}

// Finding 4 of the third review: an immediate launch kept no wall clock. When
// the clock stepped back just after its admission committed, the submit was
// refused CLOCK_ROLLBACK with nothing sent, and the admission stayed in the
// store with its reservation, which no Execute could take up
// (STALE_OPERATION) until a restart booked it possibly sent. The immediate
// path now keeps the launch's wall clock as the deferred one does, so once
// the clock recovers an Execute sends it.
func TestImmediateAdmissionAfterClockRollback(t *testing.T) {
	e := newAdmitEnv(t, nil)
	e.tick("2026-12-09T10:01:00Z")
	// The admission commits at 10:01; the clock then reads 10:00:59.
	e.m.onCheckpoint = func(point string) {
		if point == AfterStore {
			e.tick("2026-12-09T10:00:59Z")
		}
	}
	e.m.transport.script()
	want(t, e.send(t, "att-1", "intent-1", nil, false), "admitted", rbrecord.ClockRollback)
	e.m.onCheckpoint = nil
	sends(t, e.m.transport)
	if a := e.attempt(t, "att-1"); a.Phase != PhaseAdmitted || len(a.Receipts) != 0 || a.Reserved != 1 || e.b.Down() {
		t.Fatalf("attempt after the refused submit %+v, broker down %v", a, e.b.Down())
	}
	// While the clock is still behind, Execute refuses and changes nothing.
	want(t, e.unchanged(t, func() Answer { return e.execute("att-1") }), "error", rbrecord.ClockRollback)
	sends(t, e.m.transport)
	// The clock recovered, the same admission is sent once.
	e.tick("2026-12-09T10:01:01Z")
	e.reachesSend(t, "att-1", 1)
}

// Item 5 of the third review: a write on a down broker judged the clock
// before the down state, so a write behind the floor answered CLOCK_ROLLBACK
// while the broker served nothing. Each of the four run-time writes (an
// envelope, a global change, a release and a successor) now checks the down
// state first: it answers BROKER_DOWN, reads nothing and writes nothing,
// whatever else it would refuse.
func TestDownWriteAnswersBrokerDown(t *testing.T) {
	behind := "2026-12-09T09:59:59Z"
	noChange := func(*StoreDoc, *WitnessDoc) error { return nil }
	writes := map[string]func(b *Broker) error{
		"envelope": func(b *Broker) error { return b.envelopeAt("renv-a", behind, noChange) },
		"global":   func(b *Broker) error { return b.globalAt(behind, noChange) },
		"release": func(b *Broker) error {
			return b.held(func() error { return b.commitRelease("renv-a", behind, nil, nil, nil) })
		},
		"successor": func(b *Broker) error {
			return b.held(func() error { return b.commitSuccessor("renv-b", &handover{predecessor: "renv-a"}, nil, behind) })
		},
	}
	for name, write := range writes {
		t.Run(name, func(t *testing.T) {
			e := newAdmitEnv(t, nil)
			e.b.halt(errLoad)
			before := e.domains()
			err := write(e.b)
			if !errors.Is(err, errFenced) || code(refusedBy(err)) != rbrecord.BrokerDown {
				t.Fatalf("the %s write on a down broker answered %v (%s), want BROKER_DOWN", name, err, code(refusedBy(err)))
			}
			if !bytes.Equal(before, e.domains()) {
				t.Fatalf("the %s write on a down broker changed a domain", name)
			}
		})
	}
}

// writeAhead makes the clock's next reading let another envelope's write,
// other, land at the later time later, and answers a function that waits for
// that write's answer. The reading itself answers the time before later.
//
// A reading taken outside the lock that orders witnessed writes lets the
// other write land at once, between the reading and the write or the gate
// that uses it, as the old order allowed. A reading taken under that lock
// cannot be overtaken: the other write then waits for the lock in its own
// goroutine and lands after the reader's write.
func (e *admitEnv) writeAhead(later string, other func() Answer) func() Answer {
	result := make(chan Answer, 1)
	e.b.deps.Clock = clockFunc(func() string {
		reading := e.m.now
		e.b.deps.Clock = e.m
		e.tick(later)
		if e.b.domains.TryLock() {
			e.b.domains.Unlock()
			result <- other()
		} else {
			go func() { result <- other() }()
		}
		return reading
	})
	return func() Answer { return <-result }
}

// Item 1 of the third review: a write read its time before it took the lock
// that orders witnessed writes, so another envelope's write could raise the
// floor in between with a later time. A clock moving forward then looked
// behind the floor: T-accept answered CLOCK_ROLLBACK and halted the broker
// with an accepted job unrecorded, and a status refused its refetch at the
// gate. Each write and each gate that checks the floor before writing now
// reads its time under that lock (run with -race).
func TestAdvancingClockIsNeverBehindTheFloor(t *testing.T) {
	t.Run("T-accept while another envelope registers", func(t *testing.T) {
		e := newAdmitEnv(t, nil)
		e.admitted(t, e.send(t, "att-1", "intent-1", nil, true))
		e.tick("2026-12-09T10:01:00Z")
		second := e.sealed(t, e.k1, "renv-b", nil)
		var registered func() Answer
		accepted := submitted("job-1")
		accepted.then = func() {
			// The next reading is T-accept's.
			registered = e.writeAhead("2026-12-09T10:01:01Z", func() Answer { return e.b.Register(second) })
		}
		e.m.transport.script(accepted, step{err: ErrConnectionLost})
		a := e.execute("att-1")
		other := registered()
		if e.b.Down() || code(a) == rbrecord.ClockRollback || code(a) == rbrecord.BrokerDown {
			t.Fatalf("an advancing clock answered %s %q (%v) with the broker down %v", a.Kind, code(a), a.Err, e.b.Down())
		}
		e.ackOf(t, other, "open")
		if r := verifiedBy[*rbrecord.Receipt](t, e.signer, a.Receipts[0]); r.Status == nil || *r.Status != "uncertain" {
			t.Fatalf("receipt %+v", r)
		}
		sends(t, e.m.transport, "submit", "poll")
		if got := e.attempt(t, "att-1"); got.JobID == nil || *got.JobID != "job-1" {
			t.Fatalf("the accepted job was not recorded: %+v", got)
		}
	})

	t.Run("a refetch's gate while another envelope registers", func(t *testing.T) {
		e := newAdmitEnv(t, nil)
		fetchFailed(t, e)
		e.tick("2026-12-09T10:05:00Z")
		second := e.sealed(t, e.k1, "renv-b", nil)
		e.m.transport.script(fetched("image/png", outputPNG))
		registered := e.writeAhead("2026-12-09T10:05:01Z", func() Answer { return e.b.Register(second) })
		a := e.status(t, "att-1", nil, false)
		other := registered()
		if e.b.Down() || code(a) == rbrecord.ClockRollback {
			t.Fatalf("an advancing clock answered %s %q (%v) with the broker down %v", a.Kind, code(a), a.Err, e.b.Down())
		}
		e.ackOf(t, other, "open")
		r := e.appended(t, a, 2, "", []int64{1}, "open")
		sends(t, e.m.transport, "fetch")
		if *r.Status != "settled" || *r.Delivery != "complete" {
			t.Fatalf("receipt %+v", r)
		}
	})
}

// Item 2 of the third review: the timeout of a request was the deadline less
// that request's own reading. When the clock was corrected back between the
// recheck and the submit (a legal reading, above the floor), a 60 s launch
// handed the transport 180 s. The deadline is fixed once from the
// operation's first reading. Each request carries the elapsed deadline,
// which a wall-clock correction can only tighten.
func TestClockCorrectionNeverLengthensTheWallClock(t *testing.T) {
	e := newAdmitEnv(t, nil)
	e.admitted(t, e.send(t, "att-1", "intent-1", withWallClock(60), true))
	// The recheck starts the 60 s wall clock at 10:04; during its key check
	// the clock is corrected back to 10:02, past the floor of 10:00.
	e.tick("2026-12-09T10:04:00Z")
	e.b.deps.Transport = slowKeyCheck{e.m.transport, func() { e.tick("2026-12-09T10:02:00Z") }}
	e.m.transport.script(step{err: ErrConnectionLost})
	e.provided(t, e.execute("att-1"), 1, rbrecord.ProviderNoAnswer, "uncertain", "open")
	sends(t, e.m.transport, "submit")
	if got := e.m.transport.sent[0].Deadline.Sub(e.b.deps.Monotonic()); got != time.Minute {
		t.Fatalf("the submit went out with a timeout of %v, want the 1m0s the launch allows", got)
	}
}
