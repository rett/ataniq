//go:build linux

package sandboxstart

import (
	"errors"
	"os"
	"path"
	"strings"
	"testing"

	"ataniq/internal/leadsandbox/sandboxnet"
	"ataniq/internal/leadsandbox/startwire"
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
	// policyCard is the golden with a card whose egress is the policy's.
	policy, err := sandboxnet.LookupPolicy(sandboxnet.ManagedPolicy)
	if err != nil {
		t.Fatal(err)
	}
	policyCard := func() managedprovision.Managed {
		m := editInner(t, gm, func(map[string]any) {})
		m.Card = &managedprovision.Card{
			Definition: managedprovision.CardDefinition{Revision: "1"},
			Provider:   managedprovision.CardProvider{Name: "sample", Build: "sample-build", PermissionMode: "none", Class: "sample", RemoteControlOff: true, WorkspaceHooksOff: true, HookSettingsReadOnly: true},
			Sandbox: managedprovision.CardSandbox{Profile: "sample-profile", Revision: "1",
				Egress: policy.CardText(), EgressRevision: policy.CardEgressRevision()},
			Budget: "sample-budget",
		}
		return m
	}
	t.Run("NetworkIsThePolicyOfManagedStarts", func(t *testing.T) {
		if gm.Card != nil {
			t.Fatal("the golden has a card: this case needs a version 1 file")
		}
		// With a card and without one (a version 1 file, which says nothing
		// of the network).
		for name, m := range map[string]managedprovision.Managed{"with a card": policyCard(), "version 1": gm} {
			mi, err := JudgeManaged(m, encodeManaged(t, m), tup)
			if err != nil {
				t.Errorf("%s: %v", name, err)
				continue
			}
			if mi.Inputs.Network != sandboxnet.ManagedPolicy {
				t.Errorf("%s: the network policy is %q", name, mi.Inputs.Network)
			}
			// Both halves take the profile from managedPin, which knows no
			// other policy.
			pin, err := managedPin(mi.Inputs)
			if err != nil || pin.Network != sandboxnet.ManagedPolicy {
				t.Errorf("%s: managedPin gives %q, %v", name, pin.Network, err)
			}
			for _, other := range []sandboxnet.PolicyName{"", sandboxnet.PolicyOpen, sandboxnet.PolicyDropLocal, sandboxnet.PolicyProviderOnly1, "drop-local/2"} {
				in := mi.Inputs
				in.Network = other
				if _, err := managedPin(in); err == nil {
					t.Errorf("%s: managedPin takes the policy %q", name, other)
				}
			}
		}
	})
	t.Run("CardOfAnotherNetworkRefused", func(t *testing.T) {
		const mark = "zqmark"
		// The card text of provider-only/1 is the managed policy's, so only
		// the revision tells a card of that policy.
		first, err := sandboxnet.LookupPolicy(sandboxnet.PolicyProviderOnly1)
		if err != nil {
			t.Fatal(err)
		}
		if first.CardText() != policy.CardText() || first.CardEgressRevision() == policy.CardEgressRevision() {
			t.Fatalf("%s and %s do not differ in the card's revision alone", first.Name(), policy.Name())
		}
		for _, c := range []struct {
			name, member string
			edit         func(s *managedprovision.CardSandbox)
		}{
			{"text", "card.sandbox.egress", func(s *managedprovision.CardSandbox) { s.Egress = mark }},
			{"text with one more word", "card.sandbox.egress", func(s *managedprovision.CardSandbox) { s.Egress += " " + mark }},
			{"revision", "card.sandbox.egress_revision", func(s *managedprovision.CardSandbox) { s.EgressRevision = "918273" }},
			{"the card of provider-only/1", "card.sandbox.egress_revision", func(s *managedprovision.CardSandbox) {
				s.Egress, s.EgressRevision = first.CardText(), first.CardEgressRevision()
			}},
		} {
			m := policyCard()
			c.edit(&m.Card.Sandbox)
			refused(t, m, c.member)
			_, err := JudgeManaged(m, encodeManaged(t, m), tup)
			if s := err.Error(); strings.Contains(s, mark) || strings.Contains(s, "918273") || strings.Contains(s, policy.CardText()) {
				t.Errorf("%s: the refusal carries a value: %v", c.name, err)
			}
		}
		// The other values of the card stay root's statement.
		m := policyCard()
		m.Card.Sandbox.Profile, m.Card.Sandbox.Revision, m.Card.Budget = "other", "77", "other"
		if _, err := JudgeManaged(m, encodeManaged(t, m), tup); err != nil {
			t.Errorf("another value of the card is judged: %v", err)
		}
	})
	t.Run("PrepareRefusesTheOldCard", func(t *testing.T) {
		r, cfg, h := newPRig(t, true)
		r.m.Card = policyCard().Card
		r.m.Card.Sandbox.Egress = "sample-egress"
		writeFile(t, r.root+rigInputs, encodeManaged(t, r.m), 0o644)
		prepareRefused(t, cfg, startwire.CodeInputsRefused)
		if len(h.calls) != 0 {
			t.Errorf("the host was asked %v", h.calls)
		}
		r.m.Card.Sandbox.Egress = policy.CardText()
		writeFile(t, r.root+rigInputs, encodeManaged(t, r.m), 0o644)
		if code, err := PrepareWorkspace(cfg); code != "" || err != nil {
			t.Errorf("the policy's card is refused: %q %v", code, err)
		}
	})
	t.Run("NoFileNamesThePolicy", func(t *testing.T) {
		for _, key := range []string{"network", "Network", "network_policy", "policy"} {
			m := editInner(t, gm, func(o map[string]any) { o[key] = string(sandboxnet.ManagedPolicy) })
			refused(t, m, "inputs")
			if _, err := parseInputs(m.Inputs); err == nil || !strings.Contains(err.Error(), "unknown key") {
				t.Errorf("%s: %v, want an unknown key", key, err)
			}
		}
	})
	t.Run("OwnerIdentityRefused", func(t *testing.T) {
		refused(t, editInner(t, gm, func(o map[string]any) { o["identity"] = "owner"; o["owner_user"] = "someone" }), "inputs.identity")
	})
	t.Run("RecordsAboveATemporaryFolderRefused", func(t *testing.T) {
		records := func(inside string) managedprovision.Managed {
			return editInner(t, gm, func(o map[string]any) {
				o["identity"] = "user"
				sub(o, "sources")["qargi_records_inside"] = inside
			})
		}
		for _, inside := range []string{"/var", "/run"} {
			refused(t, records(inside), "inputs")
		}
		for _, inside := range []string{"/var/lib/q", "/run/q"} {
			m := records(inside)
			if _, err := JudgeManaged(m, encodeManaged(t, m), tup); err != nil {
				t.Errorf("records at %s: %v", inside, err)
			}
		}
	})
	t.Run("ErrorsCarryNoValue", func(t *testing.T) {
		const mark = "zqmark"
		base := editInner(t, gm, func(o map[string]any) {
			o["never_mounted"] = []any{"/srv/" + mark + "/checkout"}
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
			// The last check of all, which nothing earlier may hide.
			if name == "reserved" && !strings.Contains(err.Error(), ": agent.env: the profile refuses the inputs") {
				t.Errorf("%s: %v, want the profile's refusal of agent.env", name, err)
			}
		}
		// Only a policy with an egress proxy holds the provider host to a list.
		if policy.HasProxy() {
			host := mark + ".example.invalid"
			m := editInner(t, base, func(o map[string]any) { o["provider_host"] = host })
			_, err := JudgeManaged(m, []byte(mark), tup)
			providerHostRefused(t, err, host)
			if err != nil && strings.Contains(err.Error(), mark) {
				t.Errorf("provider host: the refusal carries a value: %v", err)
			}
		}
	})
}

// providerHostRefused fails the test unless err is the judge's refusal of the
// provider host, without the host in its words.
func providerHostRefused(t *testing.T, err error, host string) {
	t.Helper()
	if !errors.Is(err, ErrManagedInputs) || !strings.Contains(err.Error(), ": provider_host: ") {
		t.Errorf("%q: %v, want a refusal of provider_host", host, err)
		return
	}
	if strings.Contains(strings.ToLower(err.Error()), strings.ToLower(strings.TrimSuffix(host, "."))) {
		t.Errorf("%q: the refusal carries the host: %v", host, err)
	}
}

// TestCheckProviderHost shows that a policy without an egress proxy takes any
// provider host, and that one with a proxy takes exactly one of its tunnel
// hosts. The hosts come from the policy, which need not be ready.
func TestCheckProviderHost(t *testing.T) {
	for _, name := range []sandboxnet.PolicyName{sandboxnet.PolicyDropLocal, sandboxnet.PolicyOpen} {
		p, err := sandboxnet.LookupPolicy(name)
		if err != nil {
			t.Fatal(err)
		}
		for _, host := range []string{"other.test", "provider.example.invalid"} {
			if err := checkProviderHost(p, host); err != nil {
				t.Errorf("%s: %q refused: %v", name, host, err)
			}
		}
	}
	p, err := sandboxnet.LookupPolicy(sandboxnet.PolicyProviderOnly)
	if err != nil {
		t.Fatal(err)
	}
	hosts := p.TunnelHosts()
	if !p.HasProxy() || len(hosts) == 0 {
		t.Fatalf("%s has no proxy or no tunnel host", sandboxnet.PolicyProviderOnly)
	}
	for _, host := range hosts {
		if err := checkProviderHost(p, host); err != nil {
			t.Errorf("a tunnel host is refused: %v", err)
		}
	}
	for _, host := range []string{"other.test", strings.ToUpper(hosts[0]), hosts[0] + "."} {
		providerHostRefused(t, checkProviderHost(p, host), host)
	}
}

// TestJudgeManagedChecksTheProviderHost judges the kit's golden, whose
// provider host is a placeholder under .invalid, under the managed policy,
// whatever it names: without an egress proxy the golden is accepted; with one
// it is refused at provider_host, and a copy whose provider host is the
// policy's first tunnel host is accepted.
func TestJudgeManagedChecksTheProviderHost(t *testing.T) {
	p, err := sandboxnet.LookupPolicy(sandboxnet.ManagedPolicy)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(agentKitGoldens[0].file)
	if err != nil {
		t.Fatal(err)
	}
	gm, err := managedprovision.Decode(raw)
	if err != nil {
		t.Fatal(err)
	}
	in, err := parseInputs(gm.Inputs)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(in.ProviderHost, ".invalid") {
		t.Fatal("the golden's provider host is not under .invalid: this test proves nothing")
	}
	tup := sampleTuple(gm.Project)
	if !p.HasProxy() {
		if _, err := JudgeManaged(gm, raw, tup); err != nil {
			t.Errorf("the golden is refused under %s: %v", sandboxnet.ManagedPolicy, err)
		}
		return
	}
	// The card says what the policy's card says, as the kit writes it for
	// the managed policy, so that the provider host is the one value judged
	// here.
	withHost := func(host string) managedprovision.Managed {
		m := editInner(t, gm, func(o map[string]any) {
			if host != "" {
				o["provider_host"] = host
			}
		})
		if m.Card != nil {
			c := *m.Card
			c.Sandbox.Egress, c.Sandbox.EgressRevision = p.CardText(), p.CardEgressRevision()
			m.Card = &c
		}
		return m
	}
	m := withHost("")
	_, err = JudgeManaged(m, encodeManaged(t, m), tup)
	providerHostRefused(t, err, in.ProviderHost)
	m = withHost(p.TunnelHosts()[0])
	if _, err := JudgeManaged(m, encodeManaged(t, m), tup); err != nil {
		t.Errorf("a tunnel host of %s is refused: %v", sandboxnet.ManagedPolicy, err)
	}
}
