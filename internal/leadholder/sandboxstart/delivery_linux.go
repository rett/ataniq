package sandboxstart

import (
	"bytes"
	"context"
	"time"

	"ataniq/internal/leadholder/wire"
	"ataniq/internal/leadsandbox/assert"
)

// DeliveryVerifier describes one attempt for the offline candidate adapter.
// Only the package's tests can install one. Neither this interface nor a
// successful exchange supplies the independent pre-host policy check.
type DeliveryVerifier interface {
	Matches(wire.LaunchBinding, string, []byte, string, wire.LaunchRequirements) bool
	Exchange(context.Context, []byte) error
	Close()
}

const deliveryLimit = 30 * time.Second

// readReport has already required assert.ParseProbeLine on this exact line.
// Delivery also requires the plan digest, canonical encoding and all OK,
// even for a check the ordinary judgement would allow the probe to skip.
func checkDeliveryReport(profile string, line []byte, rep assert.Report) error {
	allOK := true
	for _, r := range rep.Results {
		if r.Status == assert.StatusFailed {
			return refused(wire.StartInsideFailed, "an inside check failed")
		}
		if r.Status != assert.StatusOK {
			allOK = false
		}
	}
	if !allOK || rep.Digest != profile || !bytes.Equal(line, assert.EncodeLine(rep)) {
		return refused(wire.StartNoRelease, "delivery requires a canonical all-OK report")
	}
	return nil
}

func (h *holder) verifyDelivery(rep assert.Report) error {
	if err := checkDeliveryReport(h.pl.Digest, h.line, rep); err != nil {
		return err
	}
	if err := h.beforeJudgement(); err != nil {
		return err
	}
	x := h.cfg.seams.delivery
	// checkLaunch verified the binding, projection hash and spec bytes.
	// verifyManaged matched the plan to the managed sandbox profile.
	if x == nil || !x.Matches(h.cfg.Binding, h.cfg.ApprovedWrapperSHA256, h.mi.Raw, h.pl.Digest, h.cfg.Intent.Want) {
		return refused(wire.StartNoRelease, "no matching delivery exchange")
	}
	ctx, cancel := context.WithTimeout(h.ctx, deliveryLimit)
	defer cancel()
	err := h.withPeers(ctx, func(ctx context.Context) error {
		return x.Exchange(ctx, h.line)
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
