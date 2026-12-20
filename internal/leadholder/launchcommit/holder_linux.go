package launchcommit

import (
	"bytes"
	"context"
	"sync/atomic"
	"syscall"

	"ataniq/internal/leadholder/sandboxstart"
	"ataniq/internal/leadsandbox/deliverywire"
)

// ForHolder snapshots the attempt for the offline holder protocol. Replacing
// the caller's exchange cannot redirect matching, verification or cleanup.
// All copies still share consumption and cancellation. This does not install
// a verifier in RunHolder or grant permission to start.
func (x *DeliveryExchange) ForHolder() sandboxstart.DeliveryVerifier {
	var attempt DeliveryExchange
	if x != nil {
		attempt = *x
	}
	return holderDelivery{&attempt}
}

type holderDelivery struct{ *DeliveryExchange }

var _ sandboxstart.DeliveryVerifier = holderDelivery{}

// The holder needs only the verification verdict, never the evidence counts.
func (h holderDelivery) Exchange(ctx context.Context, line []byte) error {
	_, err := h.DeliveryExchange.Exchange(ctx, line)
	return err
}

// ForHolder prepares a strict offline attempt without choosing a gate or
// supplying an ACK. Keep c and the independent f stable until BindDelivery
// or Close returns. The adapter owns its secret copy and shares consumption
// of the original reservation and pin, even if the caller replaces either
// handle. Defer Close immediately. Bind's trust and supervision rules apply.
func (r *StrictGateReservation) ForHolder(c Candidate, f Facts, secret []byte, pin *FinalProbePin) sandboxstart.DeliveryBinder {
	in := &strictInputs{candidate: c, facts: f, secret: bytes.Clone(secret)}
	if r != nil {
		in.reservation = *r
	}
	if pin != nil {
		in.pin = *pin
	}
	h := new(strictHolder)
	h.pending.Store(in)
	return h
}

type strictInputs struct {
	reservation StrictGateReservation
	pin         FinalProbePin
	candidate   Candidate
	facts       Facts
	secret      []byte
}

type strictHolder struct {
	pending atomic.Pointer[strictInputs]
}

func (h *strictHolder) Close() {
	if in := h.pending.Swap(nil); in != nil {
		clear(in.secret)
		in.reservation.Close()
		in.pin.Close()
	}
}

func (h *strictHolder) BindDelivery(ctx context.Context, ack sandboxstart.LaunchEvidence, gate syscall.Conn) (sandboxstart.DeliveryVerifier, error) {
	in := h.pending.Swap(nil)
	if in == nil {
		return nil, deliverywire.ErrRefused
	}
	defer clear(in.secret)
	x, err := in.reservation.Bind(ctx, ack, in.candidate, in.facts, in.secret, gate, &in.pin)
	if err != nil {
		return nil, err
	}
	return x.ForHolder(), nil
}
