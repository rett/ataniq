package sandboxstart

import (
	"context"

	"ataniq/internal/leadholder/wire"
)

// releaseSupervision is the separate, one-shot authority without which a strict
// delivery is never released. It is neither the DeliveryBinder, which measures,
// nor the Releaser, which decides. Only the package's tests can install one: no
// build has an issuer.
//
// One value serves one attempt. Claim is asked at most once, before the
// measurement begins, and a value already claimed refuses. Claim and Confirm
// must return when ctx is done. Close is called once when the attempt ends,
// whether or not Claim was asked or succeeded.
//
// The limits of this model:
//   - A test's fake attests nothing about a host.
//   - The measurement covered is the delivery's, from BindDelivery on. The
//     probe's report line is read before the claim.
//   - One deadline, deliveryLimit from the claim, covers the measurement, the
//     outside checks, the judged answer, the release decision, the frame, the
//     gate's end and the confirmation. A slower start is refused.
//   - Nothing is atomic. Loss, expiry or cancellation can come after the last
//     look and before the write, or while bytes are leaving, and closing the
//     gate recalls none of them. So every refusal from the write on says that
//     a release may have been written (gate-unclosed or gate-noise), never
//     no-release, and nothing is written or asked again. An authority can also
//     be lost after its confirmation and before the phase released is set.
//   - A seam that ignores its context is waited for, not abandoned, and the
//     outside checks are not interrupted: the loss is seen when they return.
//   - From the write on the starter is not watched, as without supervision.
type releaseSupervision interface {
	// Claim takes the authority for as long as ctx lives and gives a channel
	// that is closed when the authority is lost or expires before that.
	Claim(ctx context.Context) (lost <-chan struct{}, err error)
	// Confirm says that the authority held over the whole release. It is asked
	// once, after the gate ended behind the whole frame.
	Confirm(ctx context.Context) error
	Close()
}

// supervised is the holder's side of one claimed authority.
type supervised struct {
	guard releaseSupervision
	lost  <-chan struct{}
	// ctx ends at the shared deadline, with the caller's cancellation and,
	// through one watcher, on loss. end cancels it and waits for the watcher.
	ctx context.Context
	end func()
}

// claimSupervision claims the authority under the context that the rest of the
// start shares. A peer that ends while the claim is pending cancels it.
func (h *holder) claimSupervision(guard releaseSupervision) error {
	ctx, cancel := context.WithTimeout(h.ctx, deliveryLimit)
	var lost <-chan struct{}
	err := h.withPeers(ctx, func(peers context.Context) error {
		defer context.AfterFunc(peers, cancel)()
		var err error
		lost, err = guard.Claim(ctx)
		return err
	})
	if peerErr := h.beforeJudgement(); peerErr != nil {
		cancel()
		return peerErr
	}
	if err != nil || lost == nil || expired(ctx) {
		cancel()
		return refused(wire.StartNoRelease, "the release supervision was not claimed")
	}
	watched := make(chan struct{})
	go func() {
		defer close(watched)
		select {
		case <-lost:
			cancel()
		case <-ctx.Done():
		}
	}()
	h.supervision = &supervised{guard: guard, lost: lost, ctx: ctx, end: func() {
		cancel()
		<-watched
	}}
	if !h.supervisionHolds() {
		return refused(wire.StartNoRelease, "the release supervision was lost when claimed")
	}
	return nil
}

// supervisionHolds is false once a claimed authority no longer covers the
// start: lost, past the shared deadline or cancelled. It looks at the loss
// channel itself, because the watcher may run late. Without a claim there is
// nothing to lose and it is true.
func (h *holder) supervisionHolds() bool {
	s := h.supervision
	if s == nil {
		return true
	}
	select {
	case <-s.lost:
		return false
	default:
		return !expired(s.ctx)
	}
}

// writeSupervised writes the one frame of a strict release and shuts the
// sending side. A LinkConn has no write deadline, so the end of the authority
// closes the gate, which ends a blocked write. Every refusal here is of a
// release that may have been written.
func (h *holder) writeSupervised(frame []byte) error {
	closed := make(chan struct{})
	stop := context.AfterFunc(h.supervision.ctx, func() {
		defer close(closed)
		h.gate.Close()
	})
	n, err := h.gate.Write(frame)
	whole := err == nil && n == len(frame)
	if whole {
		err = h.gate.CloseWrite()
	}
	if !stop() {
		<-closed
	}
	switch {
	case !h.supervisionHolds():
		return refused(wire.StartGateUnclosed, "the release supervision ended during the write, so the release is uncertain")
	case !whole:
		return refused(wire.StartGateUnclosed, "the release frame was not written whole, so the release is uncertain")
	case err != nil:
		return refused(wire.StartGateUnclosed, "the gate's sending side could not be shut")
	}
	return nil
}

// confirmRelease asks a claimed authority once to confirm the release, after
// the gate's end. A refused, lost or late confirmation leaves the release
// uncertain. Without supervision there is nothing to confirm.
func (h *holder) confirmRelease() error {
	s := h.supervision
	if s == nil {
		return nil
	}
	if !h.supervisionHolds() || s.guard.Confirm(s.ctx) != nil || !h.supervisionHolds() {
		return refused(wire.StartGateUnclosed, "the release was not confirmed under supervision, so it is uncertain")
	}
	return nil
}
