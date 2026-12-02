//go:build linux

package sandboxstart

import (
	"errors"
	"path"
	"strings"
	"testing"

	"ataniq/internal/managedprovision"
)

func TestManagedInputsJudge(t *testing.T) {
	gm, _ := goldenManaged(t)
	tup := sampleTuple(gm.Project)

	refused := func(t *testing.T, m managedprovision.Managed, member string) {
		t.Helper()
		_, err := JudgeManaged(m, encodeManaged(t, m), tup)
		if !errors.Is(err, ErrManagedInputs) || !strings.Contains(err.Error(), ": "+member+": ") {
			t.Fatalf("JudgeManaged gave %v, want a refusal of %s", err, member)
		}
	}

	t.Run("CanaryTrueRefused", func(t *testing.T) {
		refused(t, editInner(t, gm, func(o map[string]any) { o["canary"] = true }), "inputs.canary")
	})
	t.Run("AgentOutsideInstallRefused", func(t *testing.T) {
		m := editInner(t, gm, func(map[string]any) {})
		m.Agent.HostPath = "/usr/lib/ataniq-agents/other/bin/agent"
		refused(t, m, "agent.host_path")
	})
	t.Run("AgentInWorkspaceRefused", func(t *testing.T) {
		// The holder cannot see the workspace, so it could not hash an agent
		// there, and the workload user could write it.
		m := editInner(t, gm, func(o map[string]any) { sub(o, "sources")["agent_install"] = gm.Workspace + "/agents" })
		m.Agent.HostPath = gm.Workspace + "/agents/bin/agent"
		refused(t, m, "sources.agent_install")
		m = editInner(t, gm, func(o map[string]any) { sub(o, "sources")["agent_install"] = gm.Workspace })
		m.Agent.HostPath = gm.Workspace + "/bin/agent"
		refused(t, m, "sources.agent_install")
		m = editInner(t, gm, func(o map[string]any) { sub(o, "sources")["agent_install"] = path.Dir(gm.Workspace) })
		m.Agent.HostPath = gm.Workspace + "/bin/agent"
		refused(t, m, "agent.host_path")
	})
	t.Run("AgentArgvNotTheHashedFileRefused", func(t *testing.T) {
		m := editInner(t, gm, func(map[string]any) {})
		m.Agent.Argv[0] = "/ataniq/agent/bin/other"
		refused(t, m, "agent.argv")
	})
	t.Run("RuntimeRootOutsideWorkspaceRefused", func(t *testing.T) {
		refused(t, editInner(t, gm, func(o map[string]any) { o["runtime_root"] = "/srv/sample/run" }), "inputs.runtime_root")
		refused(t, editInner(t, gm, func(o map[string]any) { o["state_root"] = "/srv/sample/ws/other" }), "inputs.state_root")
	})
	t.Run("InnerKeyNotOuterRefused", func(t *testing.T) {
		refused(t, editInner(t, gm, func(o map[string]any) { o["project"] = "other" }), "inputs.project")
		refused(t, editInner(t, gm, func(o map[string]any) { o["layout_role"] = "other" }), "inputs.layout_role")
		m := editInner(t, gm, func(map[string]any) {})
		if _, err := JudgeManaged(m, encodeManaged(t, m), sampleTuple("other")); !errors.Is(err, ErrManagedInputs) {
			t.Errorf("a tuple of another project: %v", err)
		}
		coord := sampleTuple(gm.Project)
		coord.Role = gm.Project + "/coord/f1"
		if _, err := JudgeManaged(m, encodeManaged(t, m), coord); !errors.Is(err, ErrManagedInputs) {
			t.Errorf("a coordinator's tuple: %v", err)
		}
	})
	t.Run("GoldenIsJudgedGood", func(t *testing.T) {
		m, raw := goldenManaged(t)
		mi, err := JudgeManaged(m, raw, tup)
		if err != nil {
			t.Fatal(err)
		}
		if mi.SHA256 != managedprovision.Digest(raw) || string(mi.Raw) != string(raw) {
			t.Errorf("SHA256 %s is not the digest of the file", mi.SHA256)
		}
		in := mi.Inputs
		if in.AuthorityTag != tup.Authority[:16] || in.ExpectedDigest != m.ProfileDigest || in.AgentArgv[0] != m.Agent.Argv[0] {
			t.Errorf("filled %q %q %q", in.AuthorityTag, in.ExpectedDigest, in.AgentArgv)
		}
		if len(in.AgentEnv) != 1 || in.AgentEnv[0].Name != "SAMPLE_MODE" || in.NoLeadHasRun || in.PreviousInstanceStopped {
			t.Errorf("env %v, statements %v %v", in.AgentEnv, in.NoLeadHasRun, in.PreviousInstanceStopped)
		}
		if mi.Workspace != m.Workspace || mi.AgentHostPath != m.Agent.HostPath || mi.AgentSHA256 != m.Agent.SHA256 {
			t.Errorf("agent %q %q", mi.AgentHostPath, mi.AgentSHA256)
		}
	})
	t.Run("OwnerIdentityRefused", func(t *testing.T) {
		refused(t, editInner(t, gm, func(o map[string]any) { o["identity"] = "owner"; o["owner_user"] = "someone" }), "inputs.identity")
	})
	t.Run("ErrorsCarryNoValue", func(t *testing.T) {
		const mark = "zqmark"
		base := editInner(t, gm, func(o map[string]any) {
			o["never_mounted"] = []any{"/srv/" + mark + "/checkout"}
			o["provider_host"] = mark + ".example.invalid"
		})
		cases := map[string]func(*managedprovision.Managed){
			"canary": func(m *managedprovision.Managed) {
				*m = editInner(t, *m, func(o map[string]any) { o["canary"] = true })
			},
			"project": func(m *managedprovision.Managed) {
				*m = editInner(t, *m, func(o map[string]any) { o["project"] = mark })
			},
			"role": func(m *managedprovision.Managed) {
				*m = editInner(t, *m, func(o map[string]any) { o["layout_role"] = mark })
			},
			"identity": func(m *managedprovision.Managed) {
				*m = editInner(t, *m, func(o map[string]any) { o["identity"] = mark })
			},
			"runtime": func(m *managedprovision.Managed) {
				*m = editInner(t, *m, func(o map[string]any) { o["runtime_root"] = "/srv/" + mark })
			},
			"state": func(m *managedprovision.Managed) {
				*m = editInner(t, *m, func(o map[string]any) { o["state_root"] = "/srv/" + mark })
			},
			"exe": func(m *managedprovision.Managed) {
				*m = editInner(t, *m, func(o map[string]any) { sub(o, "executables")["pasta"] = m.Workspace + "/" + mark })
			},
			"host path": func(m *managedprovision.Managed) { m.Agent.HostPath = "/srv/" + mark + "/agent" },
			"argv":      func(m *managedprovision.Managed) { m.Agent.Argv[0] = "/ataniq/agent/" + mark },
			"env":       func(m *managedprovision.Managed) { m.Agent.Env = []string{"LD_" + strings.ToUpper(mark) + "=" + mark} },
			"reserved":  func(m *managedprovision.Managed) { m.Agent.Env = []string{"TERM=" + mark} },
			"undecoded": func(m *managedprovision.Managed) { m.Inputs = []byte(`{"` + mark + `":1}`) },
		}
		for name, mod := range cases {
			m := editInner(t, base, func(map[string]any) {})
			mod(&m)
			_, err := JudgeManaged(m, []byte(mark), tup)
			if err == nil {
				t.Errorf("%s: not refused", name)
				continue
			}
			if strings.Contains(err.Error(), mark) {
				t.Errorf("%s: the refusal carries a value: %v", name, err)
			}
		}
	})
}
