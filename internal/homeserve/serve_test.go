package homeserve

import (
	"crypto/rand"
	"testing"

	"ataniq/internal/checkpoint"
	"ataniq/internal/enrollment"
	"ataniq/internal/homegate"
)

func init() {
	addCases(
		homeCase{"FreshnessBounds", testFreshnessBounds},
		homeCase{"ReadyServesSessionAndView", testReadyServesSessionAndView},
	)
}

// testFreshnessBounds checks the judge at the edges of its rule.
func testFreshnessBounds(t *testing.T) {
	r := newRig(t)
	view, ok := r.store.LastWitnessView()
	if !ok {
		t.Fatal("no view")
	}
	at := r.ledger().Checkpoint()
	sb, sr := view.SentBoottimeNS, view.SentRealtimeNS
	f, skew := uint64(F), uint64(ClockSkewLimit)
	for _, c := range []struct {
		name       string
		boot, real uint64
		fresh      bool
	}{
		{"at the send", sb, sr, true},
		{"age F", sb + f, sr + f, true},
		{"age F plus 1 ns", sb + f + 1, sr + f + 1, false},
		{"boot before the send", sb - 1, sr, false},
		{"real ahead by the limit", sb + 10e9, sr + 10e9 + skew, true},
		{"real ahead by the limit plus 1 ns", sb + 10e9, sr + 10e9 + skew + 1, false},
		{"real behind by the limit", sb + 10e9, sr + 10e9 - skew, true},
		{"real behind by the limit plus 1 ns", sb + 10e9, sr + 10e9 - skew - 1, false},
		{"real back by the limit", sb, sr - skew, true},
		{"real back by the limit plus 1 ns", sb, sr - skew - 1, false},
	} {
		if got := staleAt(view, at, c.boot, c.real) == ""; got != c.fresh {
			t.Errorf("%s: fresh %v, want %v (%s)", c.name, got, c.fresh, staleAt(view, at, c.boot, c.real))
		}
	}
	retired := view
	retired.View.Current.Status = checkpoint.Retired
	if staleAt(retired, at, sb, sr) == "" {
		t.Error("a retired view is fresh")
	}
	behind := at
	behind.Sequence++
	if staleAt(view, behind, sb, sr) == "" {
		t.Error("a view behind the ledger is fresh")
	}
}

func testReadyServesSessionAndView(t *testing.T) {
	r := newRig(t)
	rb, err := r.be.Ready(r.ctx, r.session())
	must(t, err)
	view, _ := r.store.LastWitnessView()
	cur := view.View.Current
	if rb.SessionKeyID != cur.SessionKeyID || uint64(rb.Fence) != cur.Fence || rb.SessionKeyID == "" {
		t.Fatalf("ready names session %q fence %d, the store %q %d", rb.SessionKeyID, rb.Fence, cur.SessionKeyID, cur.Fence)
	}
	w := rb.Witness
	if w.BootID != testBoot || w.NonceBound || w.State != checkpoint.Active || uint64(w.SentBoottimeNS) != view.SentBoottimeNS ||
		w.FreshReceipt != FormatReceipt(view.View.Fresh) {
		t.Fatalf("ready's view %+v", w)
	}
	if n := r.witness.reads.Load(); n != 1 {
		t.Fatalf("ready made %d witness reads, want 1", n)
	}
	// Empty the bucket: five more reads, then none.
	for range ReadBudget - 1 {
		_, err := r.be.Ready(r.ctx, r.session())
		must(t, err)
	}
	if n := r.witness.reads.Load(); n != ReadBudget {
		t.Fatalf("%d reads, want %d", n, ReadBudget)
	}
	installed, _ := r.store.LastWitnessView()
	rb, err = r.be.Ready(r.ctx, r.session())
	must(t, err)
	if n := r.witness.reads.Load(); n != ReadBudget {
		t.Fatalf("ready with an empty bucket read the witness: %d reads", n)
	}
	if uint64(rb.Witness.SentBoottimeNS) != installed.SentBoottimeNS || rb.Witness.FreshReceipt != FormatReceipt(installed.View.Fresh) ||
		rb.Witness.NonceBound {
		t.Fatal("ready with an empty bucket did not serve the installed view")
	}

	// No view at all and no token: witness-stale, retry.
	bare := newRigWithoutView(t)
	bare.be.bucket = bucket{started: true, tokens: 0, stamp: bare.clock.Boottime()}
	_, err = bare.be.Ready(bare.ctx, bare.session())
	if ref := refused(t, err, homegate.CodeWitnessStale); !ref.Retry {
		t.Fatal("witness-stale without retry")
	}
	if bare.witness.reads.Load() != 0 {
		t.Fatal("ready without a token read the witness")
	}
}

// newRigWithoutView is a rig whose backend has refreshed nothing.
func newRigWithoutView(t *testing.T) *rig {
	t.Helper()
	r := newRig(t)
	// A store started again has no view: close this one, let the owner
	// release the session and start with a new one.
	r.restart()
	return r
}

// restart closes the store, lets the owner release its witness session and
// starts it again with a new session key, with a new backend over it. Nothing
// is refreshed.
func (r *rig) restart() {
	t := r.t
	t.Helper()
	r.be.Close()
	must(t, r.store.Close())
	q := checkpoint.ReadRequest{Slot: r.b.Slot}
	rand.Read(q.Challenge[:])
	admin := r.w.Administration()
	v, err := admin.Read(r.ctx, q)
	must(t, err)
	m := checkpoint.Mutation{Expected: v.Current}
	rand.Read(m.ID[:])
	_, err = admin.Release(r.ctx, m)
	must(t, err)
	session := newKey(t)
	c, err := r.w.Connect(r.b.Slot, r.home, session, pubOf(r.witKey))
	must(t, err)
	r.witness = &countingWitness{SessionClient: c.(checkpoint.SessionClient)}
	r.store, err = enrollment.StartWithLaunchLog(r.ctx, enrollment.FileRoot{Path: r.root}, r.b, r.witness, session, nil, nil,
		enrollment.LaunchLog{BindingDir: r.bindDir, HomeKey: r.home, Clock: r.clock})
	must(t, err)
	t.Cleanup(func() { r.store.Close() })
	r.spy = &spyStore{Store: r.store, refreshed: make(chan struct{}, 1)}
	cfg := r.be.cfg
	cfg.Store = r.spy
	r.be, err = New(cfg)
	must(t, err)
	t.Cleanup(func() { r.be.Close() })
	r.witness.reads.Store(0)
}
