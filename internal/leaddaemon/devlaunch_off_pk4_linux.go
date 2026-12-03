//go:build linux && !ataniq_devlaunch

package leaddaemon

import (
	"context"

	"ataniq/internal/activation"
	"ataniq/internal/leadholder/wire"
)

// This file is the counterpart of devlaunch_pk4_linux.go in every build
// without the dev launch tag: the release, canary and owner-channel builds. Such
// a build never proves a holder without the spec agreement. With no spec
// producer the drive stops here at spec-missing (N7 section 7).

// pk4ProveWaived always returns errPK4SpecMissing. It touches neither the
// holder nor the activation state: no nonce is drawn, nothing is dialled and
// no waiver member is read.
func (_ *pk4Holder) pk4ProveWaived(_ context.Context, _ activation.State) (wire.StartStatus, error) {
	return wire.StartStatus{}, errPK4SpecMissing
}

// Only the dev launch build has a judge. Every desk start request that
// reaches the policy check in this build is refused with policy-unavailable.
func (*managedDaemon) devDeskJudge(func() activation.State) func(StartPlan) error { return nil }
