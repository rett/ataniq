//go:build linux

package sandboxstart

import (
	"os"
	"path"
	"strconv"
	"strings"
	"testing"

	"ataniq/internal/leadsandbox/profile"
	"ataniq/internal/leadsandbox/sandboxnet"
	"ataniq/internal/managedprovision"
)

// agentKitGoldens are the managed inputs files the dev agent kit renders for its
// sample project (qualification/devlaunch/agent-kit.sh), one for each agent,
// with the runtime version of each, the kit's constant that pins its profile
// digest, and whether it opts in to the render gate where the managed policy
// takes one: a policy with an egress proxy binds no gate. The code that reads
// root's file on the host judges them here, and the profile digest the kit pins
// is the one the holder computes. The next two are the same two with the kit's
// --tree-exclude, whose row of .git/info has another source, and the last is the
// second agent with --settings work.
var agentKitGoldens = []struct {
	name, file, version, constant string
	gate                          bool
}{
	{"StandIn", "../../../qualification/devlaunch/agent-kit-self-test/golden/lead.json", "2.1.325", "K_PROFILE_DIGEST", true},
	{"Claude", "../../../qualification/devlaunch/agent-kit-self-test/golden-claude/lead.json", "2.1.351", "K_CLAUDE_PROFILE_DIGEST", false},
	{"StandInExclude", "../../../qualification/devlaunch/agent-kit-self-test/golden-tree-exclude/lead.json", "2.1.325", "K_PROFILE_DIGEST_EXCLUDE", true},
	{"ClaudeExclude", "../../../qualification/devlaunch/agent-kit-self-test/golden-update-tree-exclude/lead.json", "2.1.351", "K_CLAUDE_PROFILE_DIGEST_EXCLUDE", false},
	{"ClaudeWork", "../../../qualification/devlaunch/agent-kit-self-test/golden-claude-work/lead.json", "2.1.351", "K_CLAUDE_WORK_PROFILE_DIGEST", false},
}

func TestAgentKitGolden(t *testing.T) {
	for _, g := range agentKitGoldens {
		t.Run(g.name, func(t *testing.T) { testAgentKitGolden(t, g.file, g.version, g.constant, g.gate) })
	}
}

// TestAgentKitWorkExcludeDigest holds the digest that the kit pins for both options
// together, for which there is no golden: it is that of the golden of --tree-exclude
// with the SHA-256 of the work settings in the place of the test settings'.
func TestAgentKitWorkExcludeDigest(t *testing.T) {
	const kit = "../../../qualification/devlaunch/agent-kit"
	read := func(file string) (managedprovision.Managed, []byte) {
		t.Helper()
		raw, err := os.ReadFile(kit + "-self-test/" + file)
		if err != nil {
			t.Fatal(err)
		}
		m, err := managedprovision.Decode(raw)
		if err != nil {
			t.Fatal(err)
		}
		return withPolicyHost(t, m, raw)
	}
	settings := func(m managedprovision.Managed) string {
		t.Helper()
		in, err := parseInputs(m.Inputs)
		if err != nil {
			t.Fatal(err)
		}
		return `"managed_settings_sha256":"` + in.Sources.ManagedSettingsSHA256 + `"`
	}
	work, _ := read("golden-claude-work/lead.json")
	m, _ := read("golden-update-tree-exclude/lead.json")
	from, to := settings(m), settings(work)
	if from == to || strings.Count(string(m.Inputs), from) != 1 {
		t.Fatalf("the golden's inputs do not hold %s once, or it is that of the work settings", from)
	}
	m.Inputs = []byte(strings.Replace(string(m.Inputs), from, to, 1))
	raw, err := managedprovision.Encode(m)
	if err != nil {
		t.Fatal(err)
	}
	mi, err := JudgeManaged(m, raw, sampleTuple(m.Project))
	if err != nil {
		t.Fatal(err)
	}
	want, err := ProfileDigest(mi.Inputs, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	script, err := os.ReadFile(kit + ".sh")
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(script), "\nK_CLAUDE_WORK_PROFILE_DIGEST_EXCLUDE="+want+"\n"); n != 1 {
		t.Errorf("the kit does not set K_CLAUDE_WORK_PROFILE_DIGEST_EXCLUDE to %s, which the holder computes", want)
	}
}

func testAgentKitGolden(t *testing.T, file, version, constant string, gate bool) {
	readAgentKitGolden := func(t *testing.T) (managedprovision.Managed, []byte) {
		t.Helper()
		raw, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		m, err := managedprovision.Decode(raw)
		if err != nil {
			t.Fatal(err)
		}
		return m, raw
	}
	// readJudged is the golden as the judge takes it: its provider host is one
	// of the managed policy's when that policy lists its hosts.
	readJudged := func(t *testing.T) (managedprovision.Managed, []byte) {
		t.Helper()
		m, raw := readAgentKitGolden(t)
		return withPolicyHost(t, m, raw)
	}
	t.Run("InnerInputsParse", func(t *testing.T) {
		m, _ := readAgentKitGolden(t)
		in, err := parseInputs(m.Inputs)
		if err != nil {
			t.Fatal(err)
		}
		if in.Canary {
			t.Errorf("the inner inputs are a canary's")
		}
		if in.StateRoot != m.Workspace+"/state" || in.RuntimeRoot != m.Workspace+"/run" {
			t.Errorf("roots %q %q are not the workspace's state and run folders", in.StateRoot, in.RuntimeRoot)
		}
		dir := "/etc/ataniq-devlaunch/sandbox-inputs/" + m.Project
		if m.Skills == nil {
			t.Fatal("missing skills")
		}
		gen := path.Join(dir, "lead.d/skills", m.Skills.InstructionSHA256, "sets", m.Skills.ManifestSHA256)
		if m.Skills.ManifestPath != path.Join(gen, "lead.skills.json") {
			t.Fatal("manifest outside generation")
		}
		if got, want := in.Sources.LeadSkills, path.Join(gen, "packs"); got != want {
			t.Errorf("lead_skills = %q, want %q", got, want)
		}
		if got, want := in.Sources.InstructionFile, path.Join(gen, "instructions.md"); got != want {
			t.Errorf("instruction_file = %q, want %q", got, want)
		}
		e := in.Executables
		if e.Pasta == e.Bwrap || e.Pasta == e.Probe || e.Bwrap == e.Probe || e.Pasta == "" || e.Bwrap == "" || e.Probe == "" {
			t.Errorf("the three executables are not three different paths: %+v", e)
		}
		if want := gate && !managedPolicyOf(t).HasProxy(); (in.Sources.RenderGateDir != "") != want {
			t.Errorf("the render gate folder is %q, want one: %v", in.Sources.RenderGateDir, want)
		}
	})

	t.Run("JudgedGood", func(t *testing.T) {
		m, raw := readJudged(t)
		mi, err := JudgeManaged(m, raw, sampleTuple(m.Project))
		if err != nil {
			t.Fatal(err)
		}
		if mi.SHA256 != managedprovision.Digest(raw) || mi.Workspace != m.Workspace || mi.AgentHostPath != m.Agent.HostPath || mi.AgentSHA256 != m.Agent.SHA256 {
			t.Errorf("the judged file is not the golden's: %q %q", mi.SHA256, mi.AgentHostPath)
		}
	})

	t.Run("ProfileDigestIsTheGoldens", func(t *testing.T) {
		m, raw := readJudged(t)
		mi, err := JudgeManaged(m, raw, sampleTuple(m.Project))
		if err != nil {
			t.Fatal(err)
		}
		d, err := ProfileDigest(mi.Inputs, 0, 0)
		if err != nil {
			t.Fatal(err)
		}
		if d != m.ProfileDigest {
			t.Errorf("the profile digest is %s, the golden pins %s (set %s of the kit and render the golden again)", d, m.ProfileDigest, constant)
		}
	})

	t.Run("DigestIgnoresHostValues", func(t *testing.T) {
		m, raw := readJudged(t)
		mi, err := JudgeManaged(m, raw, sampleTuple(m.Project))
		if err != nil {
			t.Fatal(err)
		}
		digestOf := func(inner string) string {
			t.Helper()
			in, err := parseInputs([]byte(inner))
			if err != nil {
				t.Fatalf("the changed inputs do not parse: %v", err)
			}
			// What JudgeManaged fills and the digest covers.
			in.Network, in.AgentArgv, in.AgentEnv = mi.Inputs.Network, mi.Inputs.AgentArgv, mi.Inputs.AgentEnv
			d, err := ProfileDigest(in, 0, 0)
			if err != nil {
				t.Fatalf("the changed inputs have no digest: %v", err)
			}
			return d
		}
		inner := string(m.Inputs)
		base := digestOf(inner)
		if base != m.ProfileDigest {
			t.Fatalf("the unchanged inner inputs give %s, not the golden's %s", base, m.ProfileDigest)
		}
		// The provider host, and another that the managed policy takes too.
		host, other := mi.Inputs.ProviderHost, "api.second.example.invalid"
		if p := managedPolicyOf(t); p.HasProxy() {
			hosts := p.TunnelHosts()
			if len(hosts) < 2 {
				t.Fatalf("the policy %s lists %d hosts: this case needs two", p.Name(), len(hosts))
			}
			other = hosts[1]
		}
		swap := func(s string, pairs ...string) string {
			t.Helper()
			for i := 0; i < len(pairs); i += 2 {
				if !strings.Contains(s, pairs[i]) {
					t.Fatalf("the golden does not hold %q", pairs[i])
				}
				s = strings.ReplaceAll(s, pairs[i], pairs[i+1])
			}
			return s
		}
		for name, changed := range map[string]string{
			"the project and the layout paths of it": swap(inner, "/etc/ataniq-devlaunch/sandbox-inputs/sample/", "/etc/other-inputs/second/", `"project":"sample"`, `"project":"second"`),
			"the workspace":                          swap(inner, "/srv/ataniq-dev/sample", "/srv/elsewhere/second-workspace"),
			"the provider host":                      swap(inner, host, other),
			"the agents folder":                      swap(inner, "/usr/lib/ataniq-devlaunch-agents/", "/opt/other-agents/"),
			"the sandbox inputs folder":              swap(inner, "/etc/ataniq-devlaunch/sandbox-inputs", "/etc/other-inputs"),
			"all of them": swap(inner, "/etc/ataniq-devlaunch/sandbox-inputs/sample/", "/etc/other-inputs/second/", `"project":"sample"`, `"project":"second"`,
				"/srv/ataniq-dev/sample", "/srv/elsewhere/second-workspace", host, other,
				"/usr/lib/ataniq-devlaunch-agents/", "/opt/other-agents/"),
		} {
			if got := digestOf(changed); got != base {
				t.Errorf("%s changes the profile digest: %s, not %s (one constant would not serve every project)", name, got, base)
			}
		}
		for name, changed := range map[string]string{
			"the runtime version":           swap(inner, `"runtime_version":"`+version+`"`, `"runtime_version":"2.1.326"`),
			"the managed settings' SHA-256": swapFirstDigit(inner),
		} {
			if got := digestOf(changed); got == base {
				t.Errorf("%s does not change the profile digest", name)
			}
		}
	})

	t.Run("SandboxRevisionIsTheProfileVersion", func(t *testing.T) {
		m, _ := readAgentKitGolden(t)
		if m.Card == nil || m.Card.Sandbox.Revision != strconv.Itoa(profile.Version) {
			t.Errorf("the card's sandbox revision is not the profile version %d", profile.Version)
		}
	})

	t.Run("CardEgressIsTheNetworkPolicys", func(t *testing.T) {
		m, raw := readJudged(t)
		mi, err := JudgeManaged(m, raw, sampleTuple(m.Project))
		if err != nil {
			t.Fatal(err)
		}
		p, err := sandboxnet.LookupPolicy(mi.Inputs.Network)
		if err != nil {
			t.Fatal(err)
		}
		if m.Card == nil || m.Card.Sandbox.Egress != p.CardText() || m.Card.Sandbox.EgressRevision != p.CardEgressRevision() {
			t.Errorf("the card's egress is not the text %q and the revision %q of the network policy (set K_EGRESS and K_EGRESS_REVISION of the kit)", p.CardText(), p.CardEgressRevision())
		}
	})
}

// swapFirstDigit changes the first hex digit of managed_settings_sha256 and
// leaves its length alone.
func swapFirstDigit(inner string) string {
	const key = `"managed_settings_sha256":"`
	i := strings.Index(inner, key)
	if i < 0 {
		return inner
	}
	i += len(key)
	c := byte('0')
	if inner[i] == '0' {
		c = '1'
	}
	return inner[:i] + string(c) + inner[i+1:]
}
