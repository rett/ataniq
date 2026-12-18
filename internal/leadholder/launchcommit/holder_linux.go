package launchcommit

import (
	"context"

	"ataniq/internal/leadholder/sandboxstart"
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
