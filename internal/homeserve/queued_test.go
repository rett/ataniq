package homeserve

import (
	"context"
	"crypto/rand"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"ataniq/internal/activation"
	"ataniq/internal/assignment/launchrec"
	"ataniq/internal/checkpoint"
	"ataniq/internal/enrollment"
	"ataniq/internal/homegate"
)

func init() {
	addCases(
		homeCase{"RetiredStopsIssuing", testRetiredStopsIssuing},
		homeCase{"RetiredStopsQueuedBind", testRetiredStopsQueuedBind},
		homeCase{"RetiredDuringIssue", testRetiredDuringIssue},
		homeCase{"ActivationReadUnderStoreLock", testActivationReadUnderStoreLock},
	)
}

// queuedStore is the rig's store with a hook that runs when a bind reaches
// the store, after the backend's own checks and before the store lock: what
// happens there happens while the bind waits for that lock.
type queuedStore struct {
	Store
	waiting func()
}

func (q *queuedStore) BindLaunch(ctx context.Context, req enrollment.LaunchRequest, issue enrollment.IssueFunc) ([]byte, error) {
	if q.waiting != nil {
		q.waiting()
	}
	return q.Store.BindLaunch(ctx, req, issue)
}

// queued returns a second backend over the rig's store whose binds run
// waiting while they wait for the store lock.
func (r *rig) queued(waiting func()) *Backend {
	r.t.Helper()
	be, err := New(Config{Store: &queuedStore{Store: r.spy, waiting: waiting}, Binding: r.b, Daemon: r.pin, BootID: testBoot,
		Clock: r.clock, Activation: r.readActivation, Epochs: r.epochs, Ticks: r.tickSource})
	must(r.t, err)
	r.t.Cleanup(func() { be.Close() })
	return be
}

// retire has the owner retire the home's witness slot: the session is
// cleared and the fence raised.
func (r *rig) retire() {
	r.t.Helper()
	q := checkpoint.ReadRequest{Slot: r.b.Slot}
	rand.Read(q.Challenge[:])
	v, err := r.w.Administration().Read(r.ctx, q)
	must(r.t, err)
	m := checkpoint.Mutation{Expected: v.Current}
	rand.Read(m.ID[:])
	_, err = r.w.Administration().Retire(r.ctx, checkpoint.Retirement{Mutation: m, DispositionDigest: strings.Repeat("b", 64)})
	must(r.t, err)
}

// testRetiredStopsIssuing: a refresh that learns the slot was retired ends
// the home's authority at once, though the installed view is still young
// and active (N1 section 2.4).
func testRetiredStopsIssuing(t *testing.T) {
	r := newRig(t)
	before := r.logState()
	// The store stops on the retirement and shows its ledger no more.
	body := r.body(reqID(1), "alpha")
	r.retire()
	if err := r.be.Refresh(r.ctx); !errors.Is(err, ErrFenced) {
		t.Fatalf("the refresh after the retirement: %v", err)
	}
	select {
	case <-r.be.Fenced():
	default:
		t.Fatal("Fenced is not closed")
	}
	if _, ok := r.store.LastWitnessView(); !ok {
		t.Fatal("the case needs the old view still installed")
	}
	_, err := r.bind(body)
	if ref := refused(t, err, homegate.CodeWitnessFenced); ref.Retry {
		t.Fatal("witness-fenced with retry")
	}
	if err := r.be.Run(r.ctx); !errors.Is(err, ErrFenced) {
		t.Fatalf("Run of a retired home: %v", err)
	}
	r.unchanged(before)
}

// testRetiredStopsQueuedBind: a bind that passed the backend's first check
// and waits for the store lock while a refresh learns of the retirement
// issues nothing.
func testRetiredStopsQueuedBind(t *testing.T) {
	r := newRig(t)
	before := r.logState()
	var (
		be         *Backend
		refreshErr error
	)
	be = r.queued(func() {
		r.retire()
		refreshErr = be.Refresh(r.ctx)
	})
	_, err := be.BindLaunch(r.ctx, r.session(), r.body(reqID(1), "alpha"))
	if !errors.Is(refreshErr, ErrFenced) {
		t.Fatalf("the refresh after the retirement: %v", refreshErr)
	}
	if ref := refused(t, err, homegate.CodeWitnessFenced); ref.Retry {
		t.Fatal("witness-fenced with retry")
	}
	r.unchanged(before)
}

// pausingEpochs is the rig's seen epoch with a hook that runs on the first
// read: a bind reads it inside the issue function, under the store lock.
type pausingEpochs struct {
	*memEpochs
	once  sync.Once
	pause func()
}

func (p *pausingEpochs) Seen() (activation.Seen, error) {
	p.once.Do(p.pause)
	return p.memEpochs.Seen()
}

// issuePause is how long a bind paused in the issue function waits for a
// concurrent refresh to decide the retirement. A refresh that decides it
// without the store lock does so at once; one that waits for the lock never
// does while the bind holds it.
const issuePause = 300 * time.Millisecond

// testRetiredDuringIssue: a refresh that reads the retirement while a bind is
// already inside the issue function decides it only after that bind's
// commit, under the store lock. No record is sealed once Fenced is closed,
// and from then the store itself refuses to issue (N1 section 2.4).
func testRetiredDuringIssue(t *testing.T) {
	r := newRig(t)
	var (
		be            *Backend
		fencedInIssue bool
		refreshed     = make(chan error, 1)
	)
	epochs := &pausingEpochs{memEpochs: r.epochs, pause: func() {
		r.retire()
		go func() { refreshed <- be.Refresh(r.ctx) }()
		select {
		case <-be.Fenced():
		case <-time.After(issuePause):
		}
		fencedInIssue = be.isFenced()
	}}
	be, err := New(Config{Store: r.spy, Binding: r.b, Daemon: r.pin, BootID: testBoot,
		Clock: r.clock, Activation: r.readActivation, Epochs: epochs, Ticks: r.tickSource})
	must(t, err)
	t.Cleanup(func() { be.Close() })
	before := r.logState()
	// The store stops on the retirement and shows its ledger no more.
	late := raw(t, r.body(reqID(2), "alpha"))
	_, err = be.BindLaunch(r.ctx, r.session(), r.body(reqID(1), "alpha"))
	if fencedInIssue && err == nil {
		t.Fatal("a record was sealed after the home closed Fenced on the retirement")
	}
	if err != nil {
		t.Fatalf("the bind that held the store lock before the retirement was decided: %v", err)
	}
	if err := <-refreshed; !errors.Is(err, ErrFenced) {
		t.Fatalf("the refresh after the retirement: %v", err)
	}
	// The store latched the retirement: a bind that reaches it past the
	// backend's own checks issues nothing.
	after := r.logState()
	if after.seq != before.seq+1 {
		t.Fatalf("launch sequence %d, want %d", after.seq, before.seq+1)
	}
	_, err = r.store.BindLaunch(r.ctx, enrollment.LaunchRequest{ID: reqID(2), Body: late},
		func(enrollment.IssueView) (launchrec.Record, error) {
			t.Fatal("the issue function ran on a retired store")
			return launchrec.Record{}, nil
		})
	var e *enrollment.Error
	if !errors.As(err, &e) || e.Reason != enrollment.WitnessFenced {
		t.Fatalf("a bind at the store after the retirement: %v", err)
	}
	r.unchanged(after)
}

// testActivationReadUnderStoreLock: the activation record is read when the
// store asks for a new record, not before the bind waits for the store lock.
// A record removed, or a waiver that expired, while a bind waits issues
// nothing (N1 section 1.3 condition 5); a known request ID reads no record.
func testActivationReadUnderStoreLock(t *testing.T) {
	r := newRig(t)
	for n, gone := range []activation.State{offState(), invalidState()} {
		before := r.logState()
		r.setRecord(r.record)
		be := r.queued(func() { r.setState(gone) })
		_, err := be.BindLaunch(r.ctx, r.session(), r.body(reqID(n+1), "alpha"))
		if ref := refused(t, err, homegate.CodeActivationOff); ref.Retry {
			t.Fatal("activation-off with retry")
		}
		r.unchanged(before)
	}
	r.setRecord(r.record)
	b := r.body(reqID(10), "alpha")
	line, err := r.bind(b)
	must(t, err)
	r.setState(offState())
	calls := r.activationCalls()
	again, err := r.bind(b)
	must(t, err)
	if string(again) != string(line) || r.activationCalls() != calls {
		t.Fatal("a known request ID read the activation record or lost its stored record")
	}
}
