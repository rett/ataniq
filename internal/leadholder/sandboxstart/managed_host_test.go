//go:build linux

package sandboxstart

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"testing"

	"ataniq/internal/managedprovision"
)

// hostTree makes, below a rule root of the test's own, every source the
// golden inputs name outside the workspace, and returns the judged inputs of a
// file whose digests are those of the files made, and the rule.
func hostTree(t *testing.T) (ManagedInputs, managedprovision.Rule, string) {
	t.Helper()
	r := newWRig(t, nil)
	in := func() Inputs { mi, _ := JudgeManaged(r.m, r.raw, r.tup); return mi.Inputs }()
	s := in.Sources
	for _, d := range []string{s.AgentInstall, s.LeadSkills, s.GitIdentityDir, s.QargiInstall, s.AssignmentDir, s.ProjectionDir} {
		mkdir(t, r.root+d, 0o755)
	}
	settings, agent := []byte("{\"sample\":true}\n"), []byte("sample agent\n")
	writeFile(t, r.root+s.ManagedSettings, settings, 0o644)
	writeFile(t, r.root+s.InstructionFile, []byte("sample\n"), 0o644)
	writeFile(t, r.root+r.m.Agent.HostPath, agent, 0o755)
	sum := func(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }
	r.m = editInner(t, r.m, func(o map[string]any) { sub(o, "sources")["managed_settings_sha256"] = sum(settings) })
	r.m.Agent.SHA256 = sum(agent)
	r.m.ProfileDigest = func() string { r.raw = encodeManaged(t, r.m); p, _ := r.pin(); d, _ := p.Digest(); return d }()
	mi, err := JudgeManaged(r.m, encodeManaged(t, r.m), r.tup)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(r.ws, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(r.ws, 0o700) })
	return mi, r.cfg.Rule, r.root
}

func TestManagedHolderHost(t *testing.T) {
	t.Run("ReadsNothingUnderTheWorkspace", func(t *testing.T) {
		mi, rule, _ := hostTree(t)
		h := NewHolderHost(rule)
		exes, err := h.CheckSources(mi.Inputs, mi.AgentHostPath, mi.AgentSHA256)
		if err != nil || len(exes) != 4 {
			t.Fatalf("CheckSources: %v, %d executables", err, len(exes))
		}
		pin, err := managedPin(mi.Inputs)
		if err != nil {
			t.Fatal(err)
		}
		sources, present, err := h.HostRows(pin)
		if err != nil || len(sources) == 0 {
			t.Fatalf("HostRows: %v, %v %v", err, sources, present)
		}
		for inside, real := range sources {
			if real == "" || below(real, pin.StateRoot) {
				t.Errorf("%s resolves to %q", inside, real)
			}
		}
	})
	t.Run("RootRuleOnEverySource", func(t *testing.T) {
		mi, rule, root := hostTree(t)
		if err := os.Chmod(root+mi.Inputs.Sources.LeadSkills, 0o775); err != nil {
			t.Fatal(err)
		}
		if _, err := NewHolderHost(rule).CheckSources(mi.Inputs, mi.AgentHostPath, mi.AgentSHA256); err == nil {
			t.Error("a source its group can write was taken")
		}
		mi, rule, _ = hostTree(t)
		rule.Owner++
		if _, err := NewHolderHost(rule).CheckSources(mi.Inputs, mi.AgentHostPath, mi.AgentSHA256); err == nil {
			t.Error("sources of another owner were taken")
		}
	})
	t.Run("AgentHashed", func(t *testing.T) {
		mi, rule, root := hostTree(t)
		writeFile(t, root+mi.AgentHostPath, []byte("another agent\n"), 0o755)
		_, err := NewHolderHost(rule).CheckSources(mi.Inputs, mi.AgentHostPath, mi.AgentSHA256)
		if !errors.Is(err, ErrAgentDigest) {
			t.Errorf("CheckSources gave %v", err)
		}
		if _, err := NewHolderHost(rule).CheckSources(mi.Inputs, mi.AgentHostPath, ""); !errors.Is(err, ErrAgentDigest) {
			t.Errorf("an empty agent digest: CheckSources gave %v", err)
		}
		// An agent at or below the workspace is never skipped: the judge
		// refuses such inputs, and the host fails closed on them too.
		// The file is made where the read rule finds the workspace's path.
		mi, rule, root = hostTree(t)
		agent := mi.Workspace + "/agents/bin/agent"
		writeFile(t, root+agent, []byte("another agent\n"), 0o755)
		if _, err := NewHolderHost(rule).CheckSources(mi.Inputs, agent, mi.AgentSHA256); !errors.Is(err, ErrAgentDigest) {
			t.Errorf("an agent in the workspace with another digest: CheckSources gave %v", err)
		}
		if _, err := NewHolderHost(rule).CheckSources(mi.Inputs, mi.Workspace, mi.AgentSHA256); err == nil {
			t.Error("an agent path that is the workspace was skipped")
		}
	})
}
