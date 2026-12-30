package sandboxstart

import (
	"bytes"
	"context"
	"errors"
	"io"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"ataniq/internal/leadholder/wire"
	"ataniq/internal/leadsandbox/assert"
)

// fakeSupervision is a one-shot authority that attests nothing. claim and
// confirm, when set, replace the answer of a first claim and of a confirmation.
type fakeSupervision struct {
	log                      *eventLog
	lost                     chan struct{}
	once                     sync.Once
	claim                    func(context.Context) (<-chan struct{}, error)
	confirm                  func(context.Context) error
	ctx                      context.Context
	claims, confirms, closes int
}

func (g *fakeSupervision) lose() { g.once.Do(func() { close(g.lost) }) }

func (g *fakeSupervision) Claim(ctx context.Context) (<-chan struct{}, error) {
	g.claims++
	g.log.add("claimed")
	if g.claims > 1 {
		return nil, errors.New("already claimed")
	}
	g.ctx = ctx
	if g.claim != nil {
		return g.claim(ctx)
	}
	return g.lost, nil
}

func (g *fakeSupervision) Confirm(ctx context.Context) error {
	g.confirms++
	g.log.add("confirmed")
	if ctx != g.ctx {
		return errors.New("not the claimed context")
	}
	if g.confirm != nil {
		return g.confirm(ctx)
	}
	return nil
}

func (g *fakeSupervision) Close() { g.closes++; g.log.add("closed") }

// shortLink's gate writes all but the last byte of a frame and reports no error.
type shortLink struct{ strictLink }

func (l shortLink) Accept(ctx context.Context) (LinkConn, error) {
	c, err := l.strictLink.Accept(ctx)
	if p, ok := c.(admittedPipe); ok {
		return shortPipe{p}, err
	}
	return c, err
}

type shortPipe struct{ admittedPipe }

func (p shortPipe) Write(b []byte) (int, error) {
	if len(b) > 1 {
		b = b[:len(b)-1]
	}
	return p.halfConn.Write(b)
}

// goneLink runs f inside Gone, the last step before the release is asked.
type goneLink struct {
	StartLink
	f func()
}

func (l goneLink) Gone() (bool, error) {
	l.f()
	return l.StartLink.Gone()
}

// noReleased is a status that does not take the phase released.
type noReleased struct{ *fakeStatus }

func (s noReleased) Set(st wire.StartStatus) error {
	if st.Phase == wire.StartReleased {
		return errors.New("private status")
	}
	return s.fakeStatus.Set(st)
}

type supervisedRig struct {
	*hRig
	guard  *fakeSupervision
	x      *fakeDelivery
	binder *fakeBinder
	cancel context.CancelFunc
}

// newSupervisedRig is a holder that can release a strict delivery. Unlike the
// refusal tests of strict delivery it has a real canary, so outside passes.
func newSupervisedRig(t *testing.T) *supervisedRig {
	r := &supervisedRig{hRig: newHRig(t)}
	r.guard = &fakeSupervision{log: r.log, lost: make(chan struct{})}
	r.x = r.hcfg.seams.delivery.(*fakeDelivery)
	r.binder = &fakeBinder{bind: func(context.Context, LaunchEvidence, syscall.Conn) (DeliveryVerifier, error) {
		return r.x, nil
	}}
	r.hcfg.Link = strictLink{r.link}
	r.hcfg.seams.delivery, r.hcfg.seams.strictDelivery = nil, r.binder
	r.hcfg.seams.supervision = r.guard
	return r
}

// decide replaces the release seam with one that counts its asks in r.rel.
func (r *supervisedRig) decide(fn func(context.Context) error) {
	r.hcfg.Release = &fakeReleaser{fn: func(ctx context.Context, _ ReleaseRequest) error {
		r.rel.asks++
		return fn(ctx)
	}}
}

// duringWrite runs end once the first byte of the release frame arrived and
// reads nothing more, so the holder's write stays blocked.
func (r *supervisedRig) duringWrite(end func()) {
	r.afterReport = func(g *halfConn) {
		if _, err := io.ReadFull(g, make([]byte, 1)); err != nil {
			r.t.Error("no release write:", err)
			return
		}
		end()
		<-r.ended
	}
}

func TestSupervisedRelease(t *testing.T) {
	const (
		unsent    = iota // refused, and no release frame was written
		attempted        // one write attempt, so the release is uncertain
	)
	lost := func(r *supervisedRig) { r.guard.lose() }
	cancelled := func(r *supervisedRig) { r.cancel() }
	for _, c := range []struct {
		name            string
		setup           func(r *supervisedRig)
		reason          wire.StartReason // "" is released
		wrote           int
		asks            int // of the release seam
		binds, confirms int
		wait            time.Duration // of the one shared deadline
	}{
		{name: "released in order", setup: func(*supervisedRig) {}, asks: 1, binds: 1, confirms: 1},
		{name: "no supervision", setup: func(r *supervisedRig) { r.hcfg.seams.supervision = nil },
			reason: wire.StartNoRelease, binds: 1},
		{name: "claim refused", setup: func(r *supervisedRig) { r.guard.claims = 1 },
			reason: wire.StartNoRelease},
		{name: "no loss channel", setup: func(r *supervisedRig) {
			r.guard.claim = func(context.Context) (<-chan struct{}, error) { return nil, nil }
		}, reason: wire.StartNoRelease},
		{name: "lost when claimed", setup: func(r *supervisedRig) { r.guard.lose() }, reason: wire.StartNoRelease},
		{name: "late claim", setup: func(r *supervisedRig) {
			r.guard.claim = func(ctx context.Context) (<-chan struct{}, error) { <-ctx.Done(); return r.guard.lost, nil }
		}, reason: wire.StartNoRelease, wait: deliveryLimit},
		{name: "gate byte during claim", setup: func(r *supervisedRig) {
			r.guard.claim = func(ctx context.Context) (<-chan struct{}, error) {
				go r.gatePeer.Write([]byte("x"))
				<-ctx.Done()
				return nil, ctx.Err()
			}
		}, reason: wire.StartGateNoise},
		{name: "lost during measurement", setup: func(r *supervisedRig) {
			r.x.reply = func(ctx context.Context) error { lost(r); <-ctx.Done(); return nil }
		}, reason: wire.StartNoRelease, binds: 1},
		{name: "cancelled during measurement", setup: func(r *supervisedRig) {
			r.x.reply = func(ctx context.Context) error { cancelled(r); <-ctx.Done(); return nil }
		}, reason: wire.StartNoRelease, binds: 1},
		{name: "lost before judgement", setup: func(r *supervisedRig) {
			r.hcfg.Host = &nowHook{HolderHost: r.hh, f: func() { lost(r) }}
		}, reason: wire.StartNoRelease, binds: 1},
		{name: "lost while judged pending", setup: func(r *supervisedRig) {
			r.status.served = func(ctx context.Context) error { lost(r); <-ctx.Done(); return ctx.Err() }
		}, reason: wire.StartNoRelease, binds: 1},
		{name: "expired while judged pending", setup: func(r *supervisedRig) {
			r.status.served = func(ctx context.Context) error { <-ctx.Done(); return ctx.Err() }
		}, reason: wire.StartNoRelease, binds: 1, wait: deliveryLimit},
		{name: "lost in Gone", setup: func(r *supervisedRig) {
			r.hcfg.Link = goneLink{strictLink{r.link}, func() { lost(r) }}
		}, reason: wire.StartNoRelease, binds: 1},
		{name: "cancelled in Gone", setup: func(r *supervisedRig) {
			r.hcfg.Link = goneLink{strictLink{r.link}, func() { cancelled(r) }}
		}, reason: wire.StartNoRelease, binds: 1},
		{name: "lost during decision", setup: func(r *supervisedRig) {
			r.decide(func(ctx context.Context) error { lost(r); <-ctx.Done(); return ctx.Err() })
		}, reason: wire.StartNoRelease, asks: 1, binds: 1},
		{name: "go after loss", setup: func(r *supervisedRig) {
			r.decide(func(context.Context) error { lost(r); return nil })
		}, reason: wire.StartNoRelease, asks: 1, binds: 1},
		{name: "cancelled during decision", setup: func(r *supervisedRig) {
			r.decide(func(ctx context.Context) error { cancelled(r); <-ctx.Done(); return nil })
		}, reason: wire.StartNoRelease, asks: 1, binds: 1},
		{name: "expired during decision", setup: func(r *supervisedRig) {
			r.decide(func(ctx context.Context) error { <-ctx.Done(); return nil })
		}, reason: wire.StartNoRelease, asks: 1, binds: 1, wait: deliveryLimit},
		{name: "lost at afterChecks", setup: func(r *supervisedRig) {
			r.hcfg.seams.afterChecks = func(<-chan struct{}) { lost(r) }
		}, reason: wire.StartNoRelease, asks: 1, binds: 1},
		{name: "cancelled at afterChecks", setup: func(r *supervisedRig) {
			r.hcfg.seams.afterChecks = func(<-chan struct{}) { cancelled(r) }
		}, reason: wire.StartNoRelease, asks: 1, binds: 1},
		{name: "gate end at afterChecks", setup: func(r *supervisedRig) {
			r.hcfg.seams.afterChecks = func(done <-chan struct{}) { r.gatePeer.CloseWrite(); <-done }
		}, reason: wire.StartGateNoise, asks: 1, binds: 1},
		{name: "lost during blocked write", setup: func(r *supervisedRig) { r.duringWrite(func() { lost(r) }) },
			reason: wire.StartGateUnclosed, wrote: attempted, asks: 1, binds: 1},
		{name: "cancelled during blocked write", setup: func(r *supervisedRig) { r.duringWrite(func() { cancelled(r) }) },
			reason: wire.StartGateUnclosed, wrote: attempted, asks: 1, binds: 1},
		{name: "expired during blocked write", setup: func(r *supervisedRig) { r.duringWrite(func() {}) },
			reason: wire.StartGateUnclosed, wrote: attempted, asks: 1, binds: 1, wait: deliveryLimit},
		{name: "short write", setup: func(r *supervisedRig) { r.hcfg.Link = shortLink{strictLink{r.link}} },
			reason: wire.StartGateUnclosed, wrote: attempted, asks: 1, binds: 1},
		{name: "shutdown failed", setup: func(r *supervisedRig) {
			r.gateShutErr = errors.New("sample")
			r.afterFrame = func(g *halfConn) { g.CloseWrite() }
		}, reason: wire.StartGateUnclosed, wrote: attempted, asks: 1, binds: 1},
		{name: "lost while gate open", setup: func(r *supervisedRig) { r.afterFrame = func(*halfConn) { lost(r) } },
			reason: wire.StartGateUnclosed, wrote: attempted, asks: 1, binds: 1},
		{name: "cancelled while gate open", setup: func(r *supervisedRig) { r.afterFrame = func(*halfConn) { cancelled(r) } },
			reason: wire.StartGateUnclosed, wrote: attempted, asks: 1, binds: 1},
		{name: "expired while gate open", setup: func(r *supervisedRig) { r.afterFrame = func(*halfConn) {} },
			reason: wire.StartGateUnclosed, wrote: attempted, asks: 1, binds: 1, wait: deliveryLimit},
		{name: "lost confirmation", setup: func(r *supervisedRig) {
			r.guard.confirm = func(context.Context) error { return errors.New("private confirmation") }
		}, reason: wire.StartGateUnclosed, wrote: attempted, asks: 1, binds: 1, confirms: 1},
		{name: "lost during confirmation", setup: func(r *supervisedRig) {
			r.guard.confirm = func(context.Context) error { lost(r); return nil }
		}, reason: wire.StartGateUnclosed, wrote: attempted, asks: 1, binds: 1, confirms: 1},
		{name: "cancelled during confirmation", setup: func(r *supervisedRig) {
			r.guard.confirm = func(context.Context) error { cancelled(r); return nil }
		}, reason: wire.StartGateUnclosed, wrote: attempted, asks: 1, binds: 1, confirms: 1},
		{name: "late confirmation", setup: func(r *supervisedRig) {
			r.guard.confirm = func(context.Context) error { time.Sleep(deliveryLimit); return nil }
		}, reason: wire.StartGateUnclosed, wrote: attempted, asks: 1, binds: 1, confirms: 1, wait: deliveryLimit},
		{name: "released phase not set", setup: func(r *supervisedRig) { r.hcfg.Status = noReleased{r.status} },
			reason: wire.StartGateUnclosed, wrote: attempted, asks: 1, binds: 1, confirms: 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				r := newSupervisedRig(t)
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				r.cancel = cancel
				c.setup(r)
				begin := time.Now()
				st, err := r.runContext(ctx)
				if got := time.Since(begin); got != c.wait {
					t.Errorf("waited %v, want %v", got, c.wait)
				}
				closes := 1
				if r.hcfg.seams.supervision == nil {
					closes = 0
				}
				if r.guard.closes != closes || r.guard.confirms != c.confirms || r.binder.calls != c.binds || r.binder.closes != 1 {
					t.Errorf("supervision closed %d, confirmed %d, binder %d calls %d closes",
						r.guard.closes, r.guard.confirms, r.binder.calls, r.binder.closes)
				}
				if r.guard.ctx != nil && r.guard.ctx.Err() == nil {
					t.Error("the claimed context outlived the start")
				}
				if r.rel.asks != c.asks {
					t.Errorf("%d asks, want %d", r.rel.asks, c.asks)
				}
				if c.reason == "" {
					r.releasedInOrder(st, err)
					return
				}
				r.refusedWith(err, c.reason, c.asks != 0)
				if slices.Contains(r.phases(), wire.StartReleased) {
					t.Error("released was set:", r.phases())
				}
				if strings.Contains(err.Error(), "private") {
					t.Error("the refusal carries a seam's text:", err)
				}
				if c.wrote == unsent {
					r.notReleased()
					if len(r.frame) != 0 {
						t.Errorf("frame %q", r.frame)
					}
					return
				}
				// The admission byte and one attempt: nothing is written again.
				if len(r.gate.writes) != 2 || r.gate.writes[1][0] != assert.ReleasePrefix[0] {
					t.Errorf("writes %q", r.gate.writes)
				}
			})
		})
	}
	t.Run("one use", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			first := newSupervisedRig(t)
			first.releasedInOrder(first.run())
			again := newSupervisedRig(t)
			again.hcfg.seams.supervision = first.guard
			_, err := again.run()
			again.refusedWith(err, wire.StartNoRelease, false)
			again.notReleased()
			if first.guard.claims != 2 || first.guard.confirms != 1 || first.guard.closes != 2 || again.binder.calls != 0 {
				t.Errorf("claims %d, confirms %d, closes %d, binds %d", first.guard.claims, first.guard.confirms, first.guard.closes, again.binder.calls)
			}
		})
	})
	t.Run("legacy delivery claims nothing", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			r := newHRig(t)
			guard := &fakeSupervision{log: r.log, lost: make(chan struct{})}
			guard.lose()
			r.hcfg.seams.supervision = guard
			st, err := r.run()
			r.released(st, err)
			if st.Starter != nil {
				st.Starter.Close()
			}
			if guard.claims != 0 || guard.confirms != 0 || guard.closes != 1 {
				t.Errorf("claims %d, confirms %d, closes %d", guard.claims, guard.confirms, guard.closes)
			}
		})
	})
}

// releasedInOrder checks a released start: the claim before the measurement,
// the confirmation after the one whole frame and the cleanup last.
func (r *supervisedRig) releasedInOrder(st HolderStarted, err error) {
	t := r.t
	t.Helper()
	r.released(st, err)
	if err != nil {
		return
	}
	var got []string
	for _, e := range r.log.list() {
		if e != "link closed" && (len(got) == 0 || got[len(got)-1] != e) {
			got = append(got, e)
		}
	}
	want := []string{"report read", "claimed", "delivery", "outside", "judged", "judged-served", "release asked", "release written", "confirmed", "closed"}
	if !slices.Equal(got, want) {
		t.Errorf("events %v, want %v", got, want)
	}
	digest := r.expected().Digest
	frame, ferr := assert.BoundReleaseFrame(assert.ReleaseBinding{RoleEpoch: r.tup.Launch.Epoch, Intent: r.tup.Launch.Intent, Digest: digest}, r.honestLine(digest))
	if ferr != nil || !bytes.Equal(r.frame, frame) || len(r.gate.writes) != 2 || !r.gate.shut {
		t.Errorf("frame %q, writes %q, shut %v (%v)", r.frame, r.gate.writes, r.gate.shut, ferr)
	}
	st.Starter.Close()
}
