package sandboxstart

import (
	"context"
	"time"

	"ataniq/internal/leadholder/wire"
	"ataniq/internal/leadsandbox/assert"
	"ataniq/internal/leadsandbox/delivery"
	"ataniq/internal/leadsandbox/deliverywire"
	"ataniq/internal/leadsandbox/evidencelink"
)

// Only the package's fake starter can substitute an exchange. HolderConfig
// requires the concrete, single-use launchcommit verifier.
type deliveryExchange interface {
	Matches(wire.LaunchBinding, string, []byte, string, wire.LaunchRequirements) bool
	Exchange(context.Context, []byte) (delivery.Evidence, error)
}

func (h *holder) verifyDelivery() error {
	if !deliverywire.ValidLine(h.pl.Digest, h.line) {
		for _, r := range h.results {
			if r.Status == assert.StatusFailed {
				return refused(wire.StartInsideFailed, "an inside check failed")
			}
		}
		return refused(wire.StartNoRelease, "delivery requires a canonical all-OK report")
	}
	if err := h.beforeJudgement(); err != nil {
		return err
	}
	x := h.cfg.seams.delivery
	if x == nil {
		x = h.cfg.Delivery
	}
	// checkLaunch verified the binding, projection hash and spec bytes.
	// verifyManaged matched the plan to the managed sandbox profile.
	if !x.Matches(h.cfg.Binding, h.cfg.ApprovedWrapperSHA256, h.mi.Raw, h.pl.Digest, h.cfg.Intent.Want) {
		return refused(wire.StartNoRelease, "no matching delivery exchange")
	}
	ctx, cancel := context.WithTimeout(h.ctx, evidencelink.MaxDuration)
	defer cancel()
	err := h.withPeers(ctx, func(ctx context.Context) error {
		_, err := x.Exchange(ctx, h.line)
		return err
	})
	if peerErr := h.beforeJudgement(); peerErr != nil {
		return peerErr
	}
	if err != nil || expired(ctx) {
		return refused(wire.StartNoRelease, "delivery verification failed")
	}
	return nil
}

// Recheck even on success. A response can race either reader, cancellation
// or the deadline, and the timer callback may run late.
func (h *holder) beforeJudgement() error {
	select {
	case <-h.gateDone:
		return h.gateBeforeRelease()
	default:
	}
	if err := h.starterCheck(); err != nil {
		return err
	}
	if expired(h.ctx) {
		return refused(wire.StartNoRelease, "the start was cancelled before judgement")
	}
	return nil
}

func expired(ctx context.Context) bool {
	deadline, ok := ctx.Deadline()
	return ctx.Err() != nil || ok && !time.Now().Before(deadline)
}
