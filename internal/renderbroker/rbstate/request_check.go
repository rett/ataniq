package rbstate

import "ataniq/internal/renderbroker/rbstate/internal/vectorchallenge"

// Only the conformance test boundary implements this private protocol.
func (b *Broker) checkOwnerRequest() bool {
	boundary, ok := b.deps.Boundary.(interface {
		OmitOwnerRequestCheck(vectorchallenge.Challenge) bool
	})
	return !ok || !boundary.OmitOwnerRequestCheck(vectorchallenge.Challenge{})
}
