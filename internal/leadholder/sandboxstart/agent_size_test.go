//go:build linux

package sandboxstart

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"

	"ataniq/internal/managedprovision"
)

// sparse makes the file at p exactly size bytes long without writing them: it
// reads as zeros, but a refusal for size never reads them.
func sparse(t *testing.T, p string, size int64) {
	t.Helper()
	if err := os.Truncate(p, size); err != nil {
		t.Fatal(err)
	}
}

// sizeOf is the size of the file at p.
func sizeOf(t *testing.T, p string) int64 {
	t.Helper()
	st, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	return st.Size()
}

// sizeRefusal is the text of a refusal for size, as the holder's check words it.
func sizeRefusal(max int64) string { return fmt.Sprintf("is larger than %d bytes", max) }

// The real bounds, by value: the tools stay at 256 MiB, and the agent, which is
// a provider's one large executable, has 512 MiB, the bound the launcher puts on
// any executable it hashes. The holder's host takes them when no bound is set.
func TestExecutableBoundsByValue(t *testing.T) {
	if maxExecutableBytes != 268435456 {
		t.Errorf("the bound of pasta, bwrap and the probe is %d, want 268435456", maxExecutableBytes)
	}
	if maxAgentBytes != 536870912 {
		t.Errorf("the bound of the agent is %d, want 536870912", maxAgentBytes)
	}
	tool, agent := holderHost{}.bounds()
	if tool != maxExecutableBytes || agent != maxAgentBytes {
		t.Errorf("a holder host with no bounds set takes %d and %d", tool, agent)
	}
	tool, agent = NewHolderHost(managedprovision.Rule{}).(holderHost).bounds()
	if tool != maxExecutableBytes || agent != maxAgentBytes {
		t.Errorf("the real holder host takes %d and %d", tool, agent)
	}
}

// The real bounds, at their edges, in the holder's own check. A file one byte
// over is refused for its size before any byte is read, so the sparse files
// cost nothing here: the agent has 512 MiB and every tool has 256 MiB.
func TestHolderHostRealBoundsRefuseOneByteOver(t *testing.T) {
	mi, rule, root := hostTree(t)
	h := NewHolderHost(rule)
	for _, c := range []struct {
		field, path string
		max         int64
	}{
		{"pasta", mi.Inputs.Executables.Pasta, 256 << 20},
		{"bwrap", mi.Inputs.Executables.Bwrap, 256 << 20},
		{"probe", mi.Inputs.Executables.Probe, 256 << 20},
		{"agent", mi.AgentHostPath, 512 << 20},
	} {
		t.Run(c.field, func(t *testing.T) {
			f := root + c.path
			defer sparse(t, f, sizeOf(t, f))
			sparse(t, f, c.max+1)
			_, err := h.CheckSources(mi.Inputs, mi.AgentHostPath, mi.AgentSHA256)
			if err == nil || errors.Is(err, ErrAgentDigest) || !strings.Contains(err.Error(), sizeRefusal(c.max)) || !strings.Contains(err.Error(), c.field) {
				t.Errorf("%s of %d bytes: CheckSources gave %v, want a refusal %q", c.field, c.max+1, err, sizeRefusal(c.max))
			}
		})
	}
}

// The edges of the agent's bound and the tools' bound, with both lowered so
// that a file at the edge is small enough to hash in a test: the agent's file is
// hashed at its bound and refused one byte over; a tool is the same at the
// tools' bound; and the tools' bound does not limit the agent, nor the agent's
// the tools.
func TestHolderHostBoundsEdges(t *testing.T) {
	const toolMax, agentMax = 1 << 20, 3 << 20
	mi, rule, root := hostTree(t)
	h := holderHost{rule: rule, toolMax: toolMax, agentMax: agentMax}
	agent := root + mi.AgentHostPath
	smallAgent := sizeOf(t, agent)

	t.Run("AgentAtItsBoundHashed", func(t *testing.T) {
		defer sparse(t, agent, smallAgent)
		sparse(t, agent, agentMax)
		sum, n, err := h.check(hostSource{field: "agent", path: mi.AgentHostPath, hash: true, exe: true, max: agentMax})
		if err != nil || n != agentMax || len(sum) != 64 {
			t.Fatalf("an agent of %d bytes: %q, %d, %v", int64(agentMax), sum, n, err)
		}
		// The same file, as CheckSources reads it, is hashed in full and refused
		// for its digest (the pin is the small file's), not for its size.
		if _, err := h.CheckSources(mi.Inputs, mi.AgentHostPath, mi.AgentSHA256); !errors.Is(err, ErrAgentDigest) {
			t.Errorf("an agent at its bound with another digest: CheckSources gave %v", err)
		}
		exes, err := h.CheckSources(mi.Inputs, mi.AgentHostPath, sum)
		if err != nil {
			t.Fatalf("an agent at its bound with its own digest: CheckSources gave %v", err)
		}
		if last := exes[len(exes)-1]; last.Name != "agent" || last.Size != agentMax || last.SHA256 != sum {
			t.Errorf("the agent's record is %+v", last)
		}
	})
	t.Run("AgentOneByteOverRefused", func(t *testing.T) {
		defer sparse(t, agent, smallAgent)
		sparse(t, agent, agentMax+1)
		_, err := h.CheckSources(mi.Inputs, mi.AgentHostPath, mi.AgentSHA256)
		if err == nil || errors.Is(err, ErrAgentDigest) || !strings.Contains(err.Error(), sizeRefusal(agentMax)) {
			t.Errorf("an agent one byte over its bound: CheckSources gave %v, want a refusal %q", err, sizeRefusal(agentMax))
		}
	})
	t.Run("ToolBoundDoesNotLimitTheAgent", func(t *testing.T) {
		defer sparse(t, agent, smallAgent)
		sparse(t, agent, toolMax+1)
		if _, err := h.CheckSources(mi.Inputs, mi.AgentHostPath, mi.AgentSHA256); !errors.Is(err, ErrAgentDigest) {
			t.Errorf("an agent one byte over the tools' bound: CheckSources gave %v", err)
		}
	})
	for _, tool := range []struct{ field, path string }{
		{"pasta", mi.Inputs.Executables.Pasta},
		{"bwrap", mi.Inputs.Executables.Bwrap},
		{"probe", mi.Inputs.Executables.Probe},
	} {
		t.Run(tool.field+"AtItsBoundHashed", func(t *testing.T) {
			f := root + tool.path
			defer sparse(t, f, sizeOf(t, f))
			sparse(t, f, toolMax)
			exes, err := h.CheckSources(mi.Inputs, mi.AgentHostPath, mi.AgentSHA256)
			if err != nil {
				t.Fatalf("%s at its bound: CheckSources gave %v", tool.field, err)
			}
			for _, e := range exes {
				if e.Name == tool.field && e.Size != toolMax {
					t.Errorf("%s: the record's size is %d, want %d", tool.field, e.Size, int64(toolMax))
				}
			}
		})
		t.Run(tool.field+"OneByteOverRefused", func(t *testing.T) {
			f := root + tool.path
			defer sparse(t, f, sizeOf(t, f))
			sparse(t, f, toolMax+1)
			_, err := h.CheckSources(mi.Inputs, mi.AgentHostPath, mi.AgentSHA256)
			if err == nil || !strings.Contains(err.Error(), sizeRefusal(toolMax)) || !strings.Contains(err.Error(), tool.field) {
				t.Errorf("%s one byte over its bound: CheckSources gave %v, want a refusal %q", tool.field, err, sizeRefusal(toolMax))
			}
		})
		t.Run(tool.field+"ToolAtTheAgentsBoundRefused", func(t *testing.T) {
			// The agent's larger bound is the agent's alone: a tool of the
			// agent's size is refused.
			f := root + tool.path
			defer sparse(t, f, sizeOf(t, f))
			sparse(t, f, agentMax)
			if _, err := h.CheckSources(mi.Inputs, mi.AgentHostPath, mi.AgentSHA256); err == nil || !strings.Contains(err.Error(), sizeRefusal(toolMax)) {
				t.Errorf("%s of the agent's bound: CheckSources gave %v", tool.field, err)
			}
		})
	}
}
