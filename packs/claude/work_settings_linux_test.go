//go:build linux

package claude_test

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"regexp"
	"strings"
	"testing"

	"ataniq/internal/leadholder/sandboxstart"
	"ataniq/internal/leadsandbox/sandboxnet"
	"ataniq/internal/managedprovision"
	"ataniq/internal/unitid"
)

const (
	agentKit        = "../../qualification/devlaunch/agent-kit.sh"
	agentKitSamples = "../../qualification/devlaunch/agent-kit-self-test/"
)

// TestWorkSettingsProfileDigests holds the two profile digests that the dev agent
// kit pins for the work settings to those the holder computes, as
// TestAgentKitGolden of sandboxstart does for the kit's other four. No golden has
// both options, so the second case is the golden of --tree-exclude with the
// SHA-256 of the work settings in the place of the test settings'.
func TestWorkSettingsProfileDigests(t *testing.T) {
	sum := func(name string) string {
		b, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		s := sha256.Sum256(b)
		return hex.EncodeToString(s[:])
	}
	test, work := sum(devProfile+"managed-settings.json"), sum(workSettings)
	script, err := os.ReadFile(agentKit)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ name, golden, settings, constant string }{
		{"Work", "golden-claude-work", work, "K_CLAUDE_WORK_PROFILE_DIGEST"},
		{"WorkExclude", "golden-update-tree-exclude", test, "K_CLAUDE_WORK_PROFILE_DIGEST_EXCLUDE"},
	} {
		t.Run(c.name, func(t *testing.T) {
			raw, err := os.ReadFile(agentKitSamples + c.golden + "/lead.json")
			if err != nil {
				t.Fatal(err)
			}
			m, err := managedprovision.Decode(raw)
			if err != nil {
				t.Fatal(err)
			}
			replace := func(old, new string) {
				t.Helper()
				if n := strings.Count(string(m.Inputs), old); n != 1 {
					t.Fatalf("the golden's inputs hold %d times %s, want once", n, old)
				}
				m.Inputs = []byte(strings.Replace(string(m.Inputs), old, new, 1))
			}
			const settings = `"managed_settings_sha256":"`
			replace(settings+c.settings+`"`, settings+work+`"`)
			// The sample's provider host is a reserved name. A policy that lists
			// its hosts takes one of these only, and the digest leaves it out.
			policy, err := sandboxnet.LookupPolicy(sandboxnet.ManagedPolicy)
			if err != nil {
				t.Fatal(err)
			}
			if policy.HasProxy() {
				const host = `"provider_host":"`
				replace(host+`provider.example.invalid"`, host+policy.TunnelHosts()[0]+`"`)
			}
			if raw, err = managedprovision.Encode(m); err != nil {
				t.Fatal(err)
			}
			in, err := sandboxstart.JudgeManaged(m, raw, unitid.Tuple{
				Authority: strings.Repeat("a1", 32), Incarnation: strings.Repeat("b2", 16),
				Role: m.Project + "/lead", Launch: unitid.Launch{Epoch: 3, Intent: strings.Repeat("c3", 16)},
			})
			if err != nil {
				t.Fatal(err)
			}
			want, err := sandboxstart.ProfileDigest(in.Inputs, 0, 0)
			if err != nil {
				t.Fatal(err)
			}
			pin := regexp.MustCompile(`(?m)^` + c.constant + `=([0-9a-f]{64})$`).FindSubmatch(script)
			if pin == nil || string(pin[1]) != want {
				t.Errorf("the kit's %s is %q, the holder computes %s (set it and render the goldens again)", c.constant, pin, want)
			}
			if c.settings == work && m.ProfileDigest != want {
				t.Errorf("the golden pins the profile digest %s, the holder computes %s", m.ProfileDigest, want)
			}
		})
	}
}
