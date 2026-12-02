package homeclient

import (
	"context"
	"errors"
	"net"
	"sync"
	"testing"
	"time"

	"ataniq/internal/homegate"
	"ataniq/internal/peercred"
)

// rig is a client over fake ports. Its Dial counts every call, so a test can
// say that a check dialed nothing.
type rig struct {
	t        *testing.T
	clock    *fakeClock
	reg      *fakeRegistry
	units    *fakeUnits
	consumed *fakeConsumed
	witness  *fakeWitness
	notices  *fakeNotices
	peers    *peercred.Fake
	home     *homeRig // set by attachHome
	cfg      Config
	c        *Client

	mu      sync.Mutex
	dials   int
	dialErr error
	dialFn  func(context.Context) (net.Conn, error)
}

func newRig(t *testing.T) *rig {
	t.Helper()
	r := &rig{
		t: t, clock: newClock(), reg: newRegistry(),
		units:    &fakeUnits{present: map[string]bool{}},
		consumed: &fakeConsumed{used: map[string]bool{}},
		notices:  &fakeNotices{},
		peers:    &peercred.Fake{Cred: peercred.Cred{UID: tHomeUID}},
	}
	r.witness = &fakeWitness{session: func() WitnessSession {
		return WitnessSession{SessionKeyID: sessionID(1), Fence: 7}
	}}
	r.cfg = Config{
		Gate: homegate.ClientConfig{
			Identity: homegate.Identity{Authority: tAuthority, Incarnation: tIncarnation, Store: "ataniqd", PublicKey: pubOf(tDaemonKey)},
			Signer:   homegate.KeySigner(tDaemonKey),
			Home: homegate.HomePin{PublicKey: pubOf(tHomeKey), LogID: tLogID,
				Ledger: homegate.Ledger{Authority: tAuthority, Store: tStore, Incarnation: tLedgerIncarnation, LedgerID: tLedgerID}},
		},
		HomeUID:      tHomeUID,
		WitnessKeyID: "SHA256:witness-test",
		BootID:       tBoot,
		Peers:        r.peers,
		Registry:     r.reg,
		Units:        r.units,
		Consumed:     r.consumed,
		Witness:      r.witness,
		Clock:        r.clock,
		Notices:      r.notices,
		Activation:   LocalActivation{State: ActivationValid, Digest: hex64("44556677")},
		RetryWaits:   []time.Duration{time.Millisecond, time.Millisecond},
		FreshFor:     DefaultFreshFor,
		Dial:         r.dial,
	}
	return r
}

func (r *rig) dial(ctx context.Context) (net.Conn, error) {
	r.mu.Lock()
	r.dials++
	fn, err := r.dialFn, r.dialErr
	r.mu.Unlock()
	if err != nil {
		return nil, err
	}
	if fn == nil {
		return nil, errors.New("no home here")
	}
	return fn(ctx)
}

func (r *rig) dialCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.dials
}

func (r *rig) setDialErr(err error) {
	r.mu.Lock()
	r.dialErr = err
	r.mu.Unlock()
}

// start builds the client from the rig's configuration.
func (r *rig) start() *Client {
	r.t.Helper()
	c, err := New(r.cfg)
	if err != nil {
		r.t.Fatalf("New: %v", err)
	}
	r.c = c
	r.t.Cleanup(func() { c.Close() })
	return c
}

// serve builds the client and passes its serve check.
func (r *rig) serve() *Client {
	r.t.Helper()
	c := r.start()
	if err := c.ServeCheck(context.Background()); err != nil {
		r.t.Fatalf("ServeCheck: %v", err)
	}
	return c
}

func wantReason(t *testing.T, err error, sentinel error) *Error {
	t.Helper()
	if !errors.Is(err, sentinel) {
		t.Fatalf("got %v, want %v", err, sentinel)
	}
	var e *Error
	if !errors.As(err, &e) {
		t.Fatalf("%v is not an *Error", err)
	}
	if len(e.Detail) > MaxDetail {
		t.Fatalf("detail of %d bytes over %d", len(e.Detail), MaxDetail)
	}
	return e
}
