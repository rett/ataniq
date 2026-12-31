//go:build linux

package sandboxstart

import (
	"testing"

	"ataniq/internal/leadsandbox/plan"
	"ataniq/internal/leadsandbox/profile"
	"ataniq/internal/leadsandbox/sandboxnet"
)

// TestTrialWithoutANetworkDevice shows that the trial takes inputs under the
// policy without a network device, whose spec must list the open descriptors,
// and still refuses them without the folder of the egress socket.
func TestTrialWithoutANetworkDevice(t *testing.T) {
	w := newWorld(t)
	in := w.in
	policy, err := sandboxnet.LookupPolicy(sandboxnet.PolicyProviderSocket)
	if err != nil {
		t.Fatal(err)
	}
	in.Network, in.Identity = policy.Name(), string(profile.IdentityUser)
	in.ProviderHost = policy.TunnelHosts()[0]
	in.Sources.Seccomp = &Seccomp{File: w.base + "/owned/filter.bpf", SHA256: plan.FilterSHA256, ReviewedBPF: true}
	if err := TrialValidate(in, 1, 1); err == nil {
		t.Error("the trial took inputs without an egress folder")
	}
	in.EgressSocketDir = w.base + "/egress"
	if err := TrialValidate(in, 1, 1); err != nil {
		t.Errorf("the trial refused: %v", err)
	}
}
