package homeserve

import (
	"context"
	"crypto/rand"
	"errors"
	"strings"
	"testing"

	"ataniq/internal/activation"
	"ataniq/internal/checkpoint"
	"ataniq/internal/enrollment"
	"ataniq/internal/homegate"
)

func init() {
	addCases(
		homeCase{"RetiredStopsIssuing", testRetiredStopsIssuing},
		homeCase{"RetiredStopsQueuedBind", testRetiredStopsQueuedBind},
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
	_, err := r.bind(r.body(reqID(1), "alpha"))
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
