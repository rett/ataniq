//go:build linux

package managedprovision_test

import (
	"bytes"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"ataniq/internal/managedprovision"
)

// agentKitGolden is the managed inputs file the dev agent kit renders for its
// sample project (qualification/devlaunch/agent-kit.sh). This package reads it
// as the code that reads root's file on the host does: the kit's output must be
// a version 2 file in the form this package writes.
const agentKitGolden = "../../qualification/devlaunch/agent-kit-self-test/golden/lead.json"

func readAgentKitGolden(t *testing.T) []byte {
	t.Helper()
	raw, err := os.ReadFile(agentKitGolden)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestAgentKitGolden(t *testing.T) {
	t.Run("IsVersionTwo", func(t *testing.T) {
		raw := readAgentKitGolden(t)
		m, err := managedprovision.Decode(raw)
		if err != nil {
			t.Fatal(err)
		}
		if m.Card == nil {
			t.Fatal("the golden has no card: it is not a version 2 file")
		}
		if !bytes.HasPrefix(raw, []byte(`{"version":2,`)) {
			t.Errorf("the golden does not start with version 2")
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

	t.Run("IsTheDraftOfItsValues", func(t *testing.T) {
		raw := readAgentKitGolden(t)
		m, err := managedprovision.Decode(raw)
		if err != nil {
			t.Fatal(err)
		}
		if m.Card == nil {
			t.Fatal("no card")
		}
		draft, err := managedprovision.DraftCard(m.Project, m.Workspace, m.Inputs, m.Agent, m.ProfileDigest, *m.Card)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(draft, raw) {
			t.Errorf("DraftCard of the golden's own values is not the golden")
		}
	})

	t.Run("AgentIsTheHashedInstallFile", func(t *testing.T) {
		raw := readAgentKitGolden(t)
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
