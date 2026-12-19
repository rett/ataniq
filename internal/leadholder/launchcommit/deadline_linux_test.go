package launchcommit

import (
	"bytes"
	"context"
	"io"
	"os"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"ataniq/internal/leadsandbox/delivery"
	"ataniq/internal/leadsandbox/deliverywire"
	"ataniq/internal/leadsandbox/evidencelink"
)

func TestProbeDeadlineBeforeBind(t *testing.T) {
	x := newTrial(t)
	source, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer source.Close()
	defer writer.Close()
	for _, mode := range []string{"nil", "cancelled", "expired"} {
		t.Run(mode, func(t *testing.T) {
			// A non-nil reservation with no sockets must never reach the link.
			r := StrictGateReservation{pending: new(atomic.Pointer[evidencelink.StrictGateReservation])}
			r.pending.Store(new(evidencelink.StrictGateReservation))
			l := syntheticLauncher(t, x.f, os.Getpid()+1)
			pin, owned := l.issue(t, source)
			var ctx context.Context
			var want error = deliverywire.ErrRefused
			switch mode {
			case "cancelled":
				c, cancel := context.WithCancel(t.Context())
				cancel()
				ctx, want = c, context.Canceled
			case "expired":
				c, cancel := context.WithTimeout(t.Context(), -time.Second)
				defer cancel()
				ctx, want = c, context.DeadlineExceeded
			}
			h, err := r.Bind(ctx, x.agreement(), x.c, x.f, x.secret, writer, pin)
			if h != nil || err != want || l.calls != 0 || r.take() != nil || pin.take() != nil {
				h.Close()
				t.Fatal("bind did not refuse and consume both inputs", err)
			}
			requireClosed(t, owned)
			if _, err := writer.Stat(); err != nil {
				t.Fatal("closed borrowed gate", err)
			}
		})
	}
}

func TestProbeDeadlineDelayedObservation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := syntheticLauncher(t, newTrial(t).f, os.Getpid()+1)
		p := finalProbe{want: l.want, observe: l.observe}
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		finished := make(chan struct{})
		l.onRead = func(context.Context) error {
			time.Sleep(2 * time.Second)
			close(finished)
			return nil // matching result after the deadline
		}
		start := time.Now()
		if p.check(ctx) || time.Since(start) != time.Second {
			t.Fatal("accepted or waited for a late result")
		}
		<-finished
		if p.check(ctx) || l.calls != 1 {
			t.Fatal("started another observation after expiry")
		}
	})
}

func TestProbeDeadlineExchange(t *testing.T) {
	for _, mode := range []string{"expire", "cancel", "shorten", "in flight", "alias close"} {
		t.Run(mode, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				x := newTrial(t)
				s := prepared(t, x)
				s.bound, s.cancel = context.WithTimeout(t.Context(), evidencelink.MaxDuration)
				h := &DeliveryExchange{state: s}
				defer h.Close()
				m := x.matchInputs(t)
				time.Sleep(evidencelink.MaxDuration - time.Second)
				ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
				defer cancel()
				want := context.DeadlineExceeded
				switch mode {
				case "expire":
					time.Sleep(time.Second)
				case "cancel":
					s.cancel()
					want = context.Canceled
				case "shorten":
					early, stop := context.WithTimeout(ctx, time.Millisecond)
					defer stop()
					combined, release := s.exchangeContext(early)
					defer release()
					<-combined.Done()
					if combined.Err() != want || contextError(s.bound) != nil {
						t.Fatal("lost earlier exchange deadline")
					}
					return
				case "alias close":
					// Model Exchange owning the buffers while a copy closes.
					s.used.Store(true)
					combined, release := s.exchangeContext(ctx)
					defer release()
					bootstrap, request := bytes.Clone(s.bootstrap), bytes.Clone(s.request)
					alias := *h
					alias.Close()
					synctest.Wait()
					if s.bound.Err() != context.Canceled || combined.Err() != context.Canceled || ctx.Err() != nil {
						t.Fatal("alias close did not promptly cancel only the attempt")
					}
					if !bytes.Equal(s.bootstrap, bootstrap) || !bytes.Equal(s.request, request) {
						t.Fatal("alias erased buffers owned by Exchange")
					}
					return
				case "in flight":
					combined, release := s.exchangeContext(ctx)
					defer release()
					s.cancel()
					<-combined.Done()
					if combined.Err() != context.Canceled || ctx.Err() != nil {
						t.Fatal("lost bind cancellation or cancelled caller")
					}
					want = context.Canceled
				}
				if m.matches(h) {
					t.Fatal("matched an expired attempt")
				}
				line := probeReport("original")
				got, err := h.Exchange(ctx, line)
				if got != (delivery.Evidence{}) || err != want {
					t.Fatal("fresh caller extended expired attempt", err)
				}
				if _, err := h.Exchange(ctx, line); err != deliverywire.ErrRefused ||
					!bytes.Equal(s.bootstrap, make([]byte, len(s.bootstrap))) ||
					!bytes.Equal(s.request, make([]byte, len(s.request))) {
					t.Fatal("attempt retained or reusable")
				}
			})
		})
	}
}

func TestProbeDeadlineAliasClose(t *testing.T) {
	if !unprivilegedPeer(t) {
		return
	}
	x := newTrial(t)
	child := startGateProbe(t, "recheck")
	l := peerLauncher(t, x.f, child.pid())
	pin, owned := l.issue(t, child.pin)
	h, err := reserveGate(t).Bind(t.Context(), x.agreement(), x.c, x.f, x.secret, child.gate, pin)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	requireClosed(t, owned)
	line := make([]byte, len(processReport("recheck")))
	if _, err := io.ReadFull(child.gate, line); err != nil {
		t.Fatal(err)
	}

	// The second observation has no socket read for transport closure to wake.
	entered := make(chan struct{})
	observed := make(chan error, 1)
	l.onRead = func(ctx context.Context) error {
		close(entered)
		<-ctx.Done()
		observed <- ctx.Err()
		return nil // even a matching observation must now fail
	}
	done := make(chan struct{})
	var got delivery.Evidence
	go func() {
		got, err = h.Exchange(t.Context(), line)
		close(done)
	}()
	select {
	case <-entered:
	case <-done:
		t.Fatal("exchange ended before recheck", err)
	case <-time.After(5 * time.Second):
		t.Fatal("missing recheck")
	}
	alias := *h
	closed := make(chan struct{})
	go func() {
		alias.Close()
		close(closed)
	}()
	timeout := time.After(2 * time.Second)
	for _, finished := range []chan struct{}{closed, done} {
		select {
		case <-finished:
		case <-timeout:
			t.Fatal("close or exchange stalled during recheck")
		}
	}
	select {
	case cause := <-observed:
		if cause != context.Canceled {
			t.Fatal("observer missed cancellation", cause)
		}
	case <-timeout:
		t.Fatal("observer still waiting after close")
	}
	if err != context.Canceled || got != (delivery.Evidence{}) || l.calls != 2 {
		t.Fatal("expected cancellation at recheck", err, l.calls)
	}
	if !bytes.Equal(h.state.bootstrap, make([]byte, len(h.state.bootstrap))) ||
		!bytes.Equal(h.state.request, make([]byte, len(h.state.request))) {
		t.Fatal("exchange retained private buffers")
	}
	if _, err := alias.Exchange(t.Context(), line); err != deliverywire.ErrRefused {
		t.Fatal("reused cancelled exchange", err)
	}
	child.wait(t) // EOF before any bootstrap byte
}

// Exercise the real reservation, pidfd and private return on a socket-capable runner.
func TestProbeDeadlineGate(t *testing.T) {
	t.Run("initial cancellation", func(t *testing.T) {
		x := newTrial(t)
		child := startGateProbe(t, "idle")
		l := syntheticLauncher(t, x.f, child.pid())
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		l.onRead = func(observed context.Context) error {
			got, ok := observed.Deadline()
			want, _ := ctx.Deadline()
			if !ok || !got.Equal(want) {
				t.Error("initial observation missed caller deadline")
			}
			cancel()
			return nil
		}
		pin, owned := l.issue(t, child.pin)
		r := reserveGate(t)
		h, err := r.Bind(ctx, x.agreement(), x.c, x.f, x.secret, child.gate, pin)
		if h != nil || err != context.Canceled || l.calls != 1 || r.take() != nil || pin.take() != nil {
			h.Close()
			t.Fatal("accepted cancelled observation or retained inputs", err)
		}
		requireClosed(t, owned)
		child.wait(t)
	})
	t.Run("shared deadline", func(t *testing.T) {
		if !unprivilegedPeer(t) {
			return
		}
		x := newTrial(t)
		child := startGateProbe(t, "recheck")
		l := peerLauncher(t, x.f, child.pid())
		pin, owned := l.issue(t, child.pin)
		r := reserveGate(t)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		var first time.Time
		l.onRead = func(observed context.Context) error {
			deadline, ok := observed.Deadline()
			if !ok || time.Until(deadline) > evidencelink.MaxDuration {
				t.Error("unbounded probe observation")
			}
			if l.calls == 1 {
				first = deadline
			} else {
				if !deadline.Equal(first) {
					t.Error("exchange reset the bind deadline")
				}
				cancel()
			}
			return nil
		}
		h, err := r.Bind(ctx, x.agreement(), x.c, x.f, x.secret, child.gate, pin)
		if err != nil {
			t.Fatal(err)
		}
		defer h.Close()
		requireClosed(t, owned)
		line := make([]byte, len(processReport("recheck")))
		if _, err := io.ReadFull(child.gate, line); err != nil {
			t.Fatal(err)
		}
		got, err := h.Exchange(t.Context(), line)
		if got != (delivery.Evidence{}) || err != context.Canceled || l.calls != 2 {
			t.Fatal("lost bind cancellation at recheck", err)
		}
		child.wait(t) // EOF before any bootstrap byte
	})
}
