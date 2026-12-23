package assert

import (
	"slices"
	"strings"
	"testing"

	"ataniq/internal/leadsandbox/profile"
	"ataniq/internal/leadsandbox/sandboxnet"
)

// testSpec is a valid spec for a runtime, with the network policy open. Every
// path is an invented example.
func testSpec(rt profile.Runtime) Spec {
	s := Spec{
		Version: SpecVersion,
		Digest:  strings.Repeat("ab", 32),
		Runtime: rt,
		Env: []EnvEntry{
			{"HOME", "/home/lead"}, {"PATH", "/usr/bin:/bin"}, {"TERM", "xterm-256color"},
		},
		HolderPaths:         []string{"/run/example/holder.sock", "/run/example/control.sock", "/var/lib/example/holder"},
		MountSubstrings:     []string{"/run/example", "/home/owner"},
		ForbiddenIdentities: []FileIdentity{{Device: 7, Inode: 70}, {Device: 7, Inode: 71}},
		OwnerPaths: []string{
			"/home/owner/.claude", "/home/owner/.claude.json", "/home/owner/.codex",
			"/home/owner/.ssh", "/home/owner/work/ataniq",
		},
		OtherConfigDir:        profile.ConfigInside(rt.Other()),
		CoordinatorPaths:      []string{"/var/lib/example/state/coords", "/var/lib/example/state/coord-login"},
		CoordinatorIdentities: []FileIdentity{{Device: 9, Inode: 90}, {Device: 9, Inode: 91}},
		LoopbackTCP:           "127.0.0.1:40123",
		AbstractSocket:        "example-canary-1",
		NetworkPolicy:         sandboxnet.PolicyOpen,
		ProviderHost:          "api.example.org",
		Tree:                  "/work/ataniq",
		GitReadOnly:           []string{"/work/ataniq/.git/config", "/work/ataniq/.git/hooks", "/work/ataniq/.git/info"},
		ManagedSettings:       profile.ClaudeManagedInside,
		ManagedMarker:         "example-guard-hook",
	}
	if rt == profile.Codex {
		s.ManagedSettings = "/etc/codex/managed-config.toml"
		s.ManagedMarker = ""
	}
	return s
}

// limitedSpec is testSpec with the policy of managed starts and its sentinels,
// written out: the tests do not take the addresses from the code under test.
func limitedSpec() Spec {
	s := testSpec(profile.Claude)
	s.NetworkPolicy = sandboxnet.PolicyDropLocal
	s.NetworkDenied = []string{
		"10.0.0.9", "100.64.0.9", "169.254.0.9", "172.16.0.9", "192.0.0.19", "192.168.0.9", "198.18.0.9", "168.63.129.16",
		"2001:db8::9",
	}
	s.NetworkAllowed = "192.0.2.1"
	return s
}

// withoutNumber returns the results but the inside one of assertion n.
func withoutNumber(results []Result, n int) []Result {
	return slices.DeleteFunc(slices.Clone(results), func(r Result) bool { return r.ID == idOf(n) })
}

func refusalOf(t *testing.T, err error) *Refusal {
	t.Helper()
	r, ok := err.(*Refusal)
	if !ok {
		t.Fatalf("got %T %v, want a *Refusal", err, err)
	}
	return r
}
