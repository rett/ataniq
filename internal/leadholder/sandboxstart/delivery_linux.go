package sandboxstart

import (
	"bytes"
	"context"
	"syscall"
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

// DeliveryBinder owns one offline reservation until BindDelivery or Close.
// BindDelivery borrows the admitted report gate and receives the authenticated
// ACK snapshot. The holder owns any returned verifier. Both operations must
// honor the same context through Exchange. Only tests can install a binder.
type DeliveryBinder interface {
	BindDelivery(context.Context, LaunchEvidence, syscall.Conn) (DeliveryVerifier, error)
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
	ctx, cancel := context.WithTimeout(h.ctx, deliveryLimit)
	defer cancel()
	// A supervised strict delivery measures under the claim's context instead:
	// it outlives this step and its one deadline also bounds the release.
	if guard := h.cfg.seams.supervision; guard != nil && h.cfg.seams.strictDelivery != nil {
		if err := h.claimSupervision(guard); err != nil {
			return err
		}
		ctx = h.supervision.ctx
	}
	err := h.withPeers(ctx, h.exchangeDelivery)
	if peerErr := h.beforeJudgement(); peerErr != nil {
		return peerErr
	}
	if err != nil {
		return err
	}
	if expired(ctx) {
		return refused(wire.StartNoRelease, "delivery verification failed")
	}
	return nil
}

// Never substitute a previously prepared exchange for a failed strict bind.
// The report gate is the one admitted after launch, still watched for noise.
func (h *holder) exchangeDelivery(ctx context.Context) error {
	// Neither the binder nor the verifier supplies diagnostic text.
	x := h.cfg.seams.delivery
	if pending := h.cfg.seams.strictDelivery; pending != nil {
		gate, ok := h.gate.(syscall.Conn)
		if !ok || x != nil || expired(ctx) {
			return refused(wire.StartNoRelease, "no exclusive delivery gate")
		}
		var err error
		x, err = pending.BindDelivery(ctx, h.cfg.Evidence, gate)
		if x != nil {
			defer x.Close()
		}
		if err != nil {
			return refused(wire.StartNoRelease, "delivery binding failed")
		}
	}
	// checkLaunch verified the binding, projection hash and spec bytes.
	// verifyManaged matched the plan to the managed sandbox profile.
	if x == nil || expired(ctx) ||
		!x.Matches(h.cfg.Binding, h.cfg.ApprovedWrapperSHA256, h.mi.Raw, h.pl.Digest, h.cfg.Intent.Want) {
		return refused(wire.StartNoRelease, "no matching delivery exchange")
	}
	if err := h.beforeJudgement(); err != nil {
		return err
	}
	if expired(ctx) || x.Exchange(ctx, h.line) != nil {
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
	if !h.supervisionHolds() {
		return refused(wire.StartNoRelease, "the release supervision ended before the release")
	}
	return nil
}

func expired(ctx context.Context) bool {
	deadline, ok := ctx.Deadline()
	return ctx.Err() != nil || ok && !time.Now().Before(deadline)
}
