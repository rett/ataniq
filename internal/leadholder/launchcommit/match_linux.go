package launchcommit

import (
	"encoding/json"

	"ataniq/internal/leadholder/wire"
	"ataniq/internal/managedprovision"
)

// Matches checks an unused exchange against independent holder facts before
// Exchange. Approval covers the complete v4 wrapper. The managed plan uses
// its exact v3 projection, including the trailing LF. A match is only an
// observation. Another copy can still close or consume the exchange.
func (x *DeliveryExchange) Matches(binding wire.LaunchBinding, approval string, projection []byte, profile string, want wire.LaunchRequirements) bool {
	if x == nil || x.state == nil || x.state.closed.Load() || x.state.used.Load() {
		return false
	}
	s := x.state
	c := s.expected
	if want != s.want || binding.Validate() != nil {
		return false
	}
	raw, err := json.Marshal(binding)
	if err != nil || c.BindingSHA256 != managedprovision.Digest(raw) || c.WrapperSHA256 != approval ||
		c.SandboxProfileSHA256 != profile || c.SpecSHA256 != want.SpecDigest {
		return false
	}
	wrapper, err := managedprovision.EncodeCommitted(projection, c.ManifestSHA256)
	return err == nil && managedprovision.Digest(wrapper) == approval && !s.closed.Load() && !s.used.Load() &&
		(s.bound == nil || contextError(s.bound) == nil)
}
