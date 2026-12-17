package launchcommit

import (
	"crypto/sha256"
	"encoding/json"

	"ataniq/internal/leadholder/wire"
	"ataniq/internal/leadsandbox/deliverywire"
	"ataniq/internal/managedprovision"
)

// Matches checks an unused exchange against independent holder facts before
// Exchange. Approval covers the complete v4 wrapper. The managed plan uses
// its exact v3 projection, including the trailing LF.
func (x *DeliveryExchange) Matches(binding wire.LaunchBinding, approval string, projection []byte, profile, spec string) bool {
	if x == nil || x.state == nil || !x.state.used.CompareAndSwap(false, true) {
		return false
	}
	s := x.state
	// Reserve the bootstrap while reading it. Exchange and Close can both
	// erase it through another copy. Finish any Close that saw it reserved.
	defer func() {
		s.used.Store(false)
		if s.closed.Load() {
			x.Close()
		}
	}()

	// prepareExchange writes canonical context JSON followed by the key.
	// Decode only the context, never the key or a peer's request.
	var c deliverywire.Context
	n := len(s.bootstrap) - sha256.Size
	if n <= 0 || json.Unmarshal(s.bootstrap[:n], &c) != nil || binding.Validate() != nil {
		return false
	}
	raw, err := json.Marshal(binding)
	if err != nil || c.BindingSHA256 != managedprovision.Digest(raw) || c.WrapperSHA256 != approval ||
		c.SandboxProfileSHA256 != profile || c.SpecSHA256 != spec {
		return false
	}
	wrapper, err := managedprovision.EncodeCommitted(projection, c.ManifestSHA256)
	return err == nil && managedprovision.Digest(wrapper) == approval && !s.closed.Load()
}
