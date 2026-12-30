package launchcommit

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"ataniq/internal/leadholder/sandboxstart"
	"ataniq/internal/leadsandbox/deliverywire"
	"ataniq/internal/leadsandbox/evidencelink"
)

// The only issuer of deferred probes. It counts every resolver call.
func deferProbe(resolve func(context.Context) (*FinalProbePin, error)) (*DeferredProbe, *atomic.Int32) {
	calls := new(atomic.Int32)
	d := &DeferredProbe{pending: new(atomic.Pointer[deferredProbe])}
	d.pending.Store(&deferredProbe{resolve: func(ctx context.Context) (*FinalProbePin, error) {
		calls.Add(1)
		return resolve(ctx)
	}})
	return d, calls
}

// As in TestStrictAdmittedReservation, only an attempt that passes every
// earlier check reaches this empty rendezvous and returns ErrLink.
func emptyReservation() StrictGateReservation {
	r := StrictGateReservation{pending: new(atomic.Pointer[evidencelink.StrictGateReservation])}
	r.pending.Store(new(evidencelink.StrictGateReservation))
	return r
}

func testPipe(t *testing.T) (*os.File, *os.File) {
	t.Helper()
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { reader.Close(); writer.Close() })
	return reader, writer
}

// Nothing may ask supervision before the launch itself is established.
func TestDeferredProbeUnresolved(t *testing.T) {
	_, gate := testPipe(t)
	for _, mode := range []string{"close", "spent", "missing", "empty", "no resolver", "stale ACK", "stale payload", "no ACK", "waived ACK",
		"no gate", "no context", "cancelled", "expired", "facts", "candidate"} {
		t.Run(mode, func(t *testing.T) {
			x := newTrial(t)
			r := emptyReservation()
			late, calls := deferProbe(func(context.Context) (*FinalProbePin, error) {
				return nil, errors.New("resolved a refused attempt")
			})
			registered := late
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			ack := x.agreement()
			var conn syscall.Conn = gate
			var want error = deliverywire.ErrRefused
			switch mode {
			case "spent":
				alias := *late
				alias.Close()
			case "missing":
				registered = nil
			case "empty":
				registered = new(DeferredProbe)
			case "no resolver":
				late.pending.Store(new(deferredProbe))
			case "stale ACK":
				other := x
				other.f.Binding.Intent = strings.Repeat("a", 32)
				ack = other.agreement()
			case "stale payload":
				other := x
				other.derived.Payload = append(bytes.Clone(x.c.Payload), ' ')
				other.derived.Want.SpecDigest = sum(other.derived.Payload)
				ack = other.agreement()
			case "no ACK":
				ack = sandboxstart.LaunchEvidence{}
			case "waived ACK":
				g := sandboxstart.NewLaunchGate(x.f.Binding, sandboxstart.LaunchIntent{})
				g.WaivedProof()
				ack = g.Evidence()
			case "no gate":
				conn = nil
			case "no context":
				ctx = nil
			case "cancelled":
				cancel()
				want = context.Canceled
			case "expired":
				early, stop := context.WithTimeout(ctx, -time.Second)
				defer stop()
				ctx, want = early, context.DeadlineExceeded
			case "facts":
				x.f.ActualHelloSHA256 = sum(nil)
				want = ErrInvalid
			case "candidate":
				x.c.Payload = nil
				want = ErrInvalid
			}
			if strings.HasPrefix(mode, "stale") && (ack == (sandboxstart.LaunchEvidence{}) || ack == x.agreement()) {
				t.Fatal("need another valid ACK")
			}
			b := r.ForHolderDeferred(x.c, x.f, x.secret, registered)
			secret := b.(*strictHolder).pending.Load().secret
			if mode == "close" {
				b.Close()
			}
			if v, err := b.BindDelivery(ctx, ack, conn); v != nil || err != want {
				t.Fatal("unexpected bind result", err)
			}
			if r.take() != nil || registered.take() != nil || !bytes.Equal(secret, make([]byte, len(secret))) {
				t.Fatal("retained inputs after refusal")
			}
			if v, err := b.BindDelivery(t.Context(), x.agreement(), gate); v != nil || err != deliverywire.ErrRefused {
				t.Fatal("retried refused attempt", err)
			}
			b.Close()
			if calls.Load() != 0 {
				t.Fatal("asked supervision about a refused attempt")
			}
			if _, err := gate.Stat(); err != nil {
				t.Fatal("closed borrowed gate", err)
			}
		})
	}
}

// Every answer is final. A usable one must still pass the pin's own checks.
func TestDeferredProbeResolved(t *testing.T) {
	_, gate := testPipe(t)
	for _, mode := range []string{"transport", "error", "error with pin", "nil pin", "empty pin", "spent pin", "no observer",
		"stale launch", "connector", "cancelled", "close"} {
		t.Run(mode, func(t *testing.T) {
			x := newTrial(t)
			r := emptyReservation()
			l := syntheticLauncher(t, x.f, os.Getpid()+1)
			switch mode {
			case "stale launch":
				l.want.launch.holderNonce = sum(nil)
			case "connector":
				l.want.pid = l.want.connector
			}
			pin, owned := l.issue(t, gate)
			ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
			defer cancel()
			var want error = deliverywire.ErrRefused
			var answer error
			returned := pin
			switch mode {
			case "transport", "close":
				want = evidencelink.ErrLink
			case "error":
				returned, answer = nil, errors.New("lost supervision")
				pin.Close()
			case "error with pin":
				answer = errors.New("lost supervision")
			case "nil pin":
				returned = nil
				pin.Close()
			case "empty pin":
				returned = new(FinalProbePin)
				pin.Close()
			case "spent pin":
				alias := *pin
				alias.Close()
			case "no observer":
				pin.pending.Load().observe = nil
			case "cancelled":
				want = context.Canceled
			}
			var b sandboxstart.DeliveryBinder
			var late *DeferredProbe
			late, calls := deferProbe(func(observed context.Context) (*FinalProbePin, error) {
				got, ok := observed.Deadline()
				limit := time.Now().Add(evidencelink.MaxDuration)
				if !ok || got.After(limit) {
					t.Error("resolver escaped the attempt deadline")
				}
				switch mode {
				case "cancelled":
					cancel()
				case "close":
					// The winning bind already owns everything.
					b.Close()
					late.Close()
					r.Close()
				}
				return returned, answer
			})
			b = r.ForHolderDeferred(x.c, x.f, x.secret, late)
			defer b.Close()
			if v, err := b.BindDelivery(ctx, x.agreement(), gate); v != nil || err != want {
				t.Fatal("unexpected bind result", err)
			}
			if v, err := b.BindDelivery(t.Context(), x.agreement(), gate); v != nil || err != deliverywire.ErrRefused {
				t.Fatal("retried failed attempt", err)
			}
			again := emptyReservation()
			if v, err := again.ForHolderDeferred(x.c, x.f, x.secret, late).BindDelivery(t.Context(), x.agreement(), gate); v != nil || err != deliverywire.ErrRefused {
				t.Fatal("reused resolver with another reservation", err)
			}
			if calls.Load() != 1 || l.calls != 0 || r.take() != nil {
				t.Fatal("wrong resolver or observer calls, or retained inputs", calls.Load(), l.calls)
			}
			// After cancellation the resolver may still be returning its pin.
			// TestDeferredProbeLateReturn waits for that closure.
			if mode != "cancelled" {
				if pin.take() != nil {
					t.Fatal("refusal did not spend pin")
				}
				requireClosed(t, owned)
			}
			if _, err := gate.Stat(); err != nil {
				t.Fatal("closed borrowed gate", err)
			}
		})
	}
}

// Cancellation must not wait for a stubborn resolver. The pin duplicates the
// only pipe writer left open, so EOF proves the late answer was closed.
func TestDeferredProbeLateReturn(t *testing.T) {
	for _, mode := range []string{"pin", "pin with error"} {
		t.Run(mode, func(t *testing.T) {
			x := newTrial(t)
			reader, writer := testPipe(t)
			l := syntheticLauncher(t, x.f, os.Getpid()+1)
			pin, _ := l.issue(t, writer)
			writer.Close()
			_, gate := testPipe(t)
			entered, release := make(chan struct{}), make(chan struct{})
			var answer error
			if mode == "pin with error" {
				answer = errors.New("lost supervision")
			}
			late, calls := deferProbe(func(context.Context) (*FinalProbePin, error) {
				close(entered)
				<-release // ignores cancellation
				return pin, answer
			})
			r := emptyReservation()
			b := r.ForHolderDeferred(x.c, x.f, x.secret, late)
			defer b.Close()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			go func() {
				<-entered
				cancel()
			}()
			if v, err := b.BindDelivery(ctx, x.agreement(), gate); v != nil || err != context.Canceled {
				t.Fatal("expected prompt cancellation", err)
			}
			if pin.pending.Load() == nil {
				t.Fatal("claimed a pin that was never returned")
			}
			close(release)
			if err := reader.SetReadDeadline(time.Now().Add(10 * time.Second)); err != nil {
				t.Fatal(err)
			}
			expectGateEOF(t, reader)
			if calls.Load() != 1 || l.calls != 0 || pin.take() != nil || r.take() != nil {
				t.Fatal("late return reused or retained", calls.Load(), l.calls)
			}
		})
	}
}

func TestDeferredProbeDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		// No descriptor here. The late return test covers its closure.
		pin := &FinalProbePin{pending: new(atomic.Pointer[finalProbe])}
		pin.pending.Store(new(finalProbe))
		late, calls := deferProbe(func(context.Context) (*FinalProbePin, error) {
			time.Sleep(2 * time.Second)
			return pin, nil
		})
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		start := time.Now()
		d := late.take()
		if probe, err := d.await(ctx); probe != nil || err != context.DeadlineExceeded || time.Since(start) != time.Second {
			t.Fatal("accepted or waited for a late answer", err)
		}
		if probe, err := d.await(ctx); probe != nil || err != context.DeadlineExceeded || calls.Load() != 1 {
			t.Fatal("resolved after expiry", err)
		}
		time.Sleep(time.Second)
		synctest.Wait()
		if pin.take() != nil {
			t.Fatal("left a late pin unclaimed")
		}
	})
}

func TestDeferredProbeOwnership(t *testing.T) {
	for _, d := range []*DeferredProbe{nil, {}} {
		d.Close()
		if d.take() != nil {
			t.Fatal("empty deferred probe claimed")
		}
	}
	x := newTrial(t)
	_, gate := testPipe(t)
	ack := x.agreement()
	for _, raceClose := range []bool{false, true} {
		for range 32 {
			l := syntheticLauncher(t, x.f, os.Getpid()+1)
			pin, owned := l.issue(t, gate)
			late, calls := deferProbe(func(context.Context) (*FinalProbePin, error) { return pin, nil })
			r := emptyReservation()
			b := r.ForHolderDeferred(x.c, x.f, x.secret, late)
			var links atomic.Int32
			var wg sync.WaitGroup
			for i := range 8 {
				alias := *late
				wg.Go(func() {
					if raceClose && i%4 == 0 {
						b.Close()
						return
					}
					if raceClose && i%4 == 1 {
						alias.Close()
						return
					}
					v, err := b.BindDelivery(t.Context(), ack, gate)
					if err == evidencelink.ErrLink {
						links.Add(1)
					} else if err != deliverywire.ErrRefused {
						t.Error("unexpected race result", err)
					}
					if v != nil {
						t.Error("bound an empty rendezvous")
					}
				})
			}
			wg.Wait()
			if calls.Load() > 1 || calls.Load() != links.Load() || !raceClose && links.Load() != 1 {
				t.Fatal("resolver reused or lost", calls.Load(), links.Load())
			}
			if r.take() != nil || late.take() != nil || l.calls != 0 {
				t.Fatal("race retained inputs")
			}
			// An abandoned resolver never hands its pin over.
			if calls.Load() == 0 && pin.pending.Load() == nil {
				t.Fatal("took a pin without resolving it")
			}
			pin.Close()
			requireClosed(t, owned)
		}
	}
}

// Register before the child exists. Supervision alone names the child, so a
// gate held by another process cannot redirect the attempt.
func TestDeferredProbeProcess(t *testing.T) {
	if !unprivilegedPeer(t) {
		return
	}
	for _, mode := range []string{"admitted", "substitute"} {
		t.Run(mode, func(t *testing.T) {
			x := newTrial(t)
			m := x.matchInputs(t)
			r := reserveGate(t)
			launched := make(chan *FinalProbePin, 1)
			deadline := make(chan time.Time, 1)
			late, calls := deferProbe(func(ctx context.Context) (*FinalProbePin, error) {
				limit, _ := ctx.Deadline()
				deadline <- limit
				select {
				case pin := <-launched:
					return pin, nil
				case <-ctx.Done():
					return nil, ctx.Err()
				}
			})
			b := r.ForHolderDeferred(x.c, x.f, x.secret, late)
			defer b.Close()

			probe := startGateProbe(t, mode)
			expected := probe
			if mode == "substitute" {
				expected = startGateProbe(t, "idle")
			}
			l := peerLauncher(t, x.f, expected.pid())
			var observed []time.Time
			l.onRead = func(ctx context.Context) error {
				limit, _ := ctx.Deadline()
				observed = append(observed, limit)
				return nil
			}
			pin, owned := l.issue(t, expected.pin)
			launched <- pin
			line := make([]byte, len(processReport(mode)))
			if _, err := io.ReadFull(probe.gate, line); err != nil {
				t.Fatal("missing gate report", err)
			}
			if calls.Load() != 0 {
				t.Fatal("resolved before binding")
			}
			v, err := b.BindDelivery(t.Context(), x.agreement(), probe.gate)
			if err != nil {
				t.Fatal(err)
			}
			defer v.Close()
			requireClosed(t, owned)
			if !v.Matches(m.binding, m.approval, m.projection, m.profile, m.want) {
				t.Fatal("lost independent inputs")
			}
			var want error
			observations := 2
			if mode == "substitute" {
				want, observations = evidencelink.ErrLink, 1
			}
			if err := v.Exchange(t.Context(), line); err != want || l.calls != observations || calls.Load() != 1 {
				t.Fatal("unexpected exchange", err, l.calls, calls.Load())
			}
			limit := <-deadline
			for _, at := range observed {
				if limit.IsZero() || !at.Equal(limit) {
					t.Fatal("resolver and observations must share one deadline")
				}
			}
			probe.wait(t)
			if expected != probe {
				expected.wait(t)
			}
		})
	}
}
