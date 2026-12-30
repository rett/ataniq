//go:build linux && ataniq_devlaunch

package launcher

import (
	"context"
	"errors"
	"net/netip"
	"testing"
	"time"

	"ataniq/internal/launcher/brokerwire"
	"ataniq/internal/leadunit"
)

// The dev build's own stop at the waiver's deadline needs neither the host's
// addresses nor the proof, and does not wait for a proof that runs.
func TestDevExpiryNeverNeedsTheNetworkLimit(t *testing.T) {
	refuses := func(context.Context, string, leadunit.Network) (NetworkProof, error) {
		return NetworkProof{}, errors.New("planted")
	}
	setup := func(t *testing.T) (*rig, *leadunit.FakeClock) {
		clk := leadunit.NewFakeClock(fixtureNotAfter.Add(-time.Second))
		return newRig(t, func(r *rig) { r.cfg.Clock = expiryClock{r.clock, clk} }), clk
	}
	gone := func(t *testing.T, rg *rig, l started) {
		t.Helper()
		for _, name := range []string{l.workload, l.holder} {
			if rg.fake.Loaded(name) {
				t.Errorf("after the expiry %s is loaded", name)
			}
		}
	}
	for _, passed := range []bool{true, false} {
		name := "after a good start"
		if !passed {
			name = "after a failed proof"
		}
		t.Run(name, func(t *testing.T) {
			rg, clk := setup(t)
			l := rg.startLead(1, 'a')
			if passed {
				rg.mustOK(rg.startWorkload(l.line))
			} else {
				rg.setProof(refuses)
				ok, ref := rg.startWorkload(l.line)
				rg.mustRefuse(ok, ref, brokerwire.CodeStartLost)
			}
			rg.setAddrs(func() ([]netip.Addr, error) { return nil, errors.New("planted") })
			rg.setProof(refuses)
			before := rg.seams()
			rg.start() // lose all process-local launch information
			serveExpiry(t, rg, clk)
			clk.Advance(time.Second)
			waitExpiryTick(t, clk)
			gone(t, rg, l)
			if got := rg.seams(); got != before {
				t.Errorf("address reads and proofs %v, before the expiry %v", got, before)
			}
		})
	}
	t.Run("while a proof runs", func(t *testing.T) {
		rg, clk := setup(t)
		entered, release := make(chan struct{}), make(chan struct{})
		rg.setProof(func(context.Context, string, leadunit.Network) (NetworkProof, error) {
			close(entered)
			<-release
			return NetworkProof{}, errors.New("the unit changed during the query")
		})
		l := rg.startLead(1, 'a')
		serveExpiry(t, rg, clk)
		req := &brokerwire.StartRequest{Seq: rg.next(), Line: l.line}
		var ok *brokerwire.OK
		var ref *brokerwire.Refused
		var err error
		done := make(chan struct{})
		go func() {
			defer close(done)
			ok, ref, err = rg.callErr(brokerwire.KindStartWorkload, req)
		}()
		select {
		case <-entered:
		case <-done:
			t.Fatalf("the start ended early: %+v %+v %v", ok, ref, err)
		}
		clk.Advance(time.Second)
		waitExpiryTick(t, clk)
		gone(t, rg, l)
		close(release)
		<-done
		if err != nil {
			t.Fatal(err)
		}
		rg.mustRefuse(ok, ref, brokerwire.CodeStartLost)
	})
}
