//go:build linux

package managedprovision_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"ataniq/internal/managedprovision"
)

// agentKitGoldens are the folders of the managed inputs files the dev agent kit
// renders for its sample project (qualification/devlaunch/agent-kit.sh), one
// for each agent, the second agent's with --settings work and the update mode's
// --start continue, whose arguments the first mode's lack, with the number of skill packs of each. This package reads
// them as the code that reads root's file on the host does: the kit's output
// must be a version 3 file in the form this package writes.
var agentKitGoldens = []struct {
	name, dir string
	packs     int
}{
	{"StandIn", "../../qualification/devlaunch/agent-kit-self-test/golden", 1},
	{"Claude", "../../qualification/devlaunch/agent-kit-self-test/golden-claude", 0},
	{"ClaudeWork", "../../qualification/devlaunch/agent-kit-self-test/golden-claude-work", 0},
	{"UpdateContinue", "../../qualification/devlaunch/agent-kit-self-test/golden-update-continue", 0},
}

func TestAgentKitGolden(t *testing.T) {
	for _, g := range agentKitGoldens {
		t.Run(g.name, func(t *testing.T) { testAgentKitGolden(t, g.dir, g.packs) })
	}
}

func testAgentKitGolden(t *testing.T, dir string, packs int) {
	read := func(t *testing.T, name string) []byte {
		t.Helper()
		b, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	t.Run("IsVersionThree", func(t *testing.T) {
		raw := read(t, "lead.json")
		m, err := managedprovision.Decode(raw)
		if err != nil {
			t.Fatal(err)
		}
		if m.Card == nil || m.Skills == nil {
			t.Fatal("expected a card and skills pins")
		}
		if !bytes.HasPrefix(raw, []byte(`{"version":3,`)) {
			t.Errorf("the golden does not start with version 3")
		}
		var c bytes.Buffer
		if len(m.Inputs) == 0 || m.Inputs[0] != '{' || json.Compact(&c, m.Inputs) != nil || !bytes.Equal(c.Bytes(), m.Inputs) {
			t.Errorf("the inner inputs are not a compact object")
		}
		back, err := managedprovision.Encode(m)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(back, raw) {
			t.Errorf("Encode of the decoded golden is not the golden")
		}
	})

	t.Run("PinsRenderedBytes", func(t *testing.T) {
		m, err := managedprovision.Decode(read(t, "lead.json"))
		if err != nil || m.Skills == nil || len(m.Skills.Packs) != packs {
			t.Fatalf("expected %d pinned packs: %+v, %v", packs, m.Skills, err)
		}
		pins := m.Skills
		raw := read(t, "lead.skills.json")
		if got := managedprovision.Digest(raw); got != pins.ManifestSHA256 {
			t.Fatalf("manifest SHA-256 = %s, pinned %s", got, pins.ManifestSHA256)
		}
		if got := managedprovision.Digest(read(t, "instructions.md")); got != pins.InstructionSHA256 {
			t.Errorf("instruction SHA-256 = %s, pinned %s", got, pins.InstructionSHA256)
		}

		if packs == 0 {
			manifest, err := managedprovision.EncodeManifest(managedprovision.SkillManifest{Packs: []managedprovision.ManifestPack{}})
			if err != nil || !bytes.Equal(manifest, raw) {
				t.Fatalf("Go computed the empty manifest %s, kit rendered %s: %v", manifest, raw, err)
			}
			return
		}

		// Derive both pins from the actual skill bytes using the Go writers.
		skill := read(t, filepath.Join("skills/sets", pins.ManifestSHA256, "standin/SKILL.md"))
		digests := func(content []byte) (managedprovision.SkillPack, []byte) {
			t.Helper()
			files := []managedprovision.SkillFile{{Path: "SKILL.md", SHA256: managedprovision.Digest(content), Size: int64(len(content))}}
			digest, err := managedprovision.PackDigest(files)
			if err != nil {
				t.Fatal(err)
			}
			pack := managedprovision.ManifestPack{Name: "standin", Files: files}
			manifest, err := managedprovision.EncodeManifest(managedprovision.SkillManifest{Packs: []managedprovision.ManifestPack{pack}})
			if err != nil {
				t.Fatal(err)
			}
			return managedprovision.SkillPack{Name: pack.Name, SHA256: digest, Files: 1}, manifest
		}
		pack, manifest := digests(skill)
		const standinDigest = "0a64f59e5e0ea89368d78ec444454a87db14a1ee34da0423eb9ff3fabd3a0917"
		if pack.SHA256 != standinDigest {
			t.Errorf("stand-in pack digest = %s, want %s", pack.SHA256, standinDigest)
		}
		if pack != pins.Packs[0] || !bytes.Equal(manifest, raw) {
			t.Fatalf("Go computed pack %+v and manifest %s, kit rendered %+v and %s", pack, manifest, pins.Packs[0], raw)
		}
		if len(skill) == 0 {
			t.Fatal("expected a non-empty skill file")
		}
		skill[0] ^= 1
		changedPack, changedManifest := digests(skill)
		if changedPack.SHA256 == pins.Packs[0].SHA256 || managedprovision.Digest(changedManifest) == pins.ManifestSHA256 {
			t.Error("changing one skill byte must change both the pack and manifest hashes")
		}
	})

	t.Run("AgentIsTheHashedInstallFile", func(t *testing.T) {
		raw := read(t, "lead.json")
		m, err := managedprovision.Decode(raw)
		if err != nil {
			t.Fatal(err)
		}
		var inner struct {
			Sources map[string]any `json:"sources"`
		}
		if err := json.Unmarshal(m.Inputs, &inner); err != nil {
			t.Fatal(err)
		}
		install, _ := inner.Sources["agent_install"].(string)
		if install == "" || !strings.HasPrefix(m.Agent.HostPath, install+"/") {
			t.Fatalf("agent.host_path does not lie below sources.agent_install")
		}
		const agentInside = "/ataniq/agent"
		if len(m.Agent.Argv) == 0 || m.Agent.Argv[0] != agentInside+strings.TrimPrefix(m.Agent.HostPath, install) {
			t.Errorf("argv[0] is not the inside image of the hashed file: %q", m.Agent.Argv)
		}
		var outer map[string]json.RawMessage
		if err := json.Unmarshal(raw, &outer); err != nil {
			t.Fatal(err)
		}
		var agent struct {
			HostPath string `json:"host_path"`
		}
		if err := json.Unmarshal(outer["agent"], &agent); err != nil || agent.HostPath != m.Agent.HostPath {
			t.Errorf("the decoded agent is not the file's: %v", err)
		}
	})
}
