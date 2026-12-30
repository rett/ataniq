//go:build linux

package sandboxstart

import (
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"

	"ataniq/internal/leadsandbox/profile"
	"ataniq/internal/leadsandbox/sandboxnet"
	"ataniq/internal/managedprovision"
	"ataniq/internal/unitid"
)

// ErrManagedInputs is wrapped by every refusal of JudgeManaged. Its text names
// the member that was refused and never a value or a path of the file: the
// file is root's, but the words of a refusal travel further than the file.
var ErrManagedInputs = errors.New("sandboxstart: managed inputs refused")

// ManagedInputs are root's managed inputs file of one lead, judged: the inner
// inputs as the sequence reads them, with the launch values the holder fills on
// a scratch start filled from the file and the tuple, and the file's exact
// bytes and their SHA-256 (start.inputs_sha256).
type ManagedInputs struct {
	Inputs        Inputs
	Raw           []byte
	SHA256        string
	Workspace     string
	AgentHostPath string
	AgentSHA256   string
}

func managedErr(member, reason string) error {
	return fmt.Errorf("%w: %s: %s", ErrManagedInputs, member, reason)
}

// JudgeManaged judges the managed inputs m, read from the exact bytes raw by
// managedprovision.Read, for the launch t. It reads no file. In order: the
// tuple is a lead's; the inner inputs decode strictly; the inner canary is
// false; the inner project and layout role are the outer ones, which are the
// tuple's <project>/<layout_role>; the identity is root's and no owner user is
// named (the owner identity takes the caller's ids, which differ across the
// UID line, so the two plans of a managed start could not agree); the state
// root is <workspace>/state and the runtime root <workspace>/run; every
// executable lies outside the workspace; sources.agent_install and
// agent.host_path lie outside the workspace (the holder hashes the agent and
// cannot see the workspace); agent.host_path lies below
// sources.agent_install and agent.argv[0] is its image under the agent-install
// bind (the file that is hashed is the file that runs); the agent's
// environment passes the profile's name rule; the card's egress text and
// egress revision are the network policy's; under a policy with an egress
// proxy, the provider host is one of the proxy's tunnel hosts. It fills the network policy of a
// managed start (managedPolicy), which no member chooses, the agent's command
// line and environment, the pinned digest (profile_digest) and the authority
// tag, the first 16 hex digits of the tuple's authority. Every refusal wraps
// ErrManagedInputs and names the member.
func JudgeManaged(m managedprovision.Managed, raw []byte, t unitid.Tuple) (ManagedInputs, error) {
	if t.Validate() != nil {
		return ManagedInputs{}, managedErr("launch", "the tuple is not a valid launch tuple")
	}
	if k, err := unitid.ClassifyRole(t.Role); err != nil || k != unitid.RoleLead {
		return ManagedInputs{}, managedErr("launch", "the role is not a project's lead (stage 1 starts leads only)")
	}
	mi, err := judgeManaged(m, raw, t.Role)
	if err != nil {
		return ManagedInputs{}, err
	}
	tag, err := profile.ShortAuthorityTag(t.Authority)
	if err != nil {
		return ManagedInputs{}, managedErr("launch", "the authority gives no tag")
	}
	mi.Inputs.AuthorityTag = tag
	return mi, nil
}

// managedPolicy is the network policy of every managed start. It follows the
// managed policy: the switch of managed starts to another policy changes
// sandboxnet.ManagedPolicy alone, and this line with it.
const managedPolicy = sandboxnet.ManagedPolicy

// checkEgress holds what the start card says of the network to the policy: the
// owner approves those words, so they must be true of the start. The other
// values of the card stay root's statement. A file without a card says nothing
// (the daemon plans no start card from it).
func checkEgress(c *managedprovision.Card) error {
	p, err := sandboxnet.LookupPolicy(managedPolicy)
	switch {
	case err != nil:
		return managedErr("inputs", "the network policy of a managed start is unknown")
	case c == nil:
		return nil
	case c.Sandbox.Egress != p.CardText():
		return managedErr("card.sandbox.egress", "is not the text of the network policy of a managed start")
	case c.Sandbox.EgressRevision != p.CardEgressRevision():
		return managedErr("card.sandbox.egress_revision", "is not the revision of the network policy of a managed start")
	}
	return nil
}

// checkProviderHost holds the provider host of a managed start to the
// policy p: under a policy with an egress proxy it must be exactly one of the
// proxy's tunnel hosts, or the proxy would refuse every request of the lead,
// and only after the owner's approval. A policy without a proxy takes any
// host. The refusal never quotes the host.
func checkProviderHost(p sandboxnet.Policy, host string) error {
	if !p.HasProxy() || slices.Contains(p.TunnelHosts(), host) {
		return nil
	}
	return managedErr("provider_host", "is not a host of the network policy of a managed start")
}

// judgeManaged is JudgeManaged for a role given as its key, <project>/lead: the
// prepare mode has no tuple, so the epoch and the intent are not judged there.
func judgeManaged(m managedprovision.Managed, raw []byte, role string) (ManagedInputs, error) {
	in, err := parseInputs(m.Inputs)
	if err != nil {
		return ManagedInputs{}, managedErr("inputs", "the inner inputs do not decode as the sequence's inputs")
	}
	ws := m.Workspace
	within := func(p string) bool { return p == ws || below(p, ws) }
	switch {
	case in.Canary:
		return ManagedInputs{}, managedErr("inputs.canary", "is true; a managed start is never a canary")
	case in.Project != m.Project:
		return ManagedInputs{}, managedErr("inputs.project", "is not the file's project")
	case in.LayoutRole != m.LayoutRole:
		return ManagedInputs{}, managedErr("inputs.layout_role", "is not the file's layout role")
	case m.Project+"/"+m.LayoutRole != role:
		return ManagedInputs{}, managedErr("project", "the file's key is not the launch's role")
	case in.Identity != "" && in.Identity != string(profile.IdentityRoot) && in.Identity != string(profile.IdentityUser):
		return ManagedInputs{}, managedErr("inputs.identity", "is neither root nor user; the owner identity takes the caller's ids, which differ on the two sides")
	case in.OwnerUser != "":
		return ManagedInputs{}, managedErr("inputs.owner_user", "is given")
	case in.StateRoot != path.Join(ws, "state"):
		return ManagedInputs{}, managedErr("inputs.state_root", "is not the workspace's state folder")
	case in.RuntimeRoot != path.Join(ws, "run"):
		return ManagedInputs{}, managedErr("inputs.runtime_root", "is not the workspace's run folder")
	}
	for _, e := range []struct{ member, p string }{
		{"inputs.executables.pasta", in.Executables.Pasta}, {"inputs.executables.bwrap", in.Executables.Bwrap}, {"inputs.executables.probe", in.Executables.Probe},
	} {
		if profile.CheckPath(e.member, e.p) != nil || within(e.p) {
			return ManagedInputs{}, managedErr(e.member, "is not an absolute, clean path outside the workspace")
		}
	}
	// The holder hashes the agent and cannot see the workspace, and the
	// workload user can write there: an agent in it would run unhashed.
	a := m.Agent
	install := in.Sources.AgentInstall
	if within(install) {
		return ManagedInputs{}, managedErr("sources.agent_install", "lies in the workspace, where the holder cannot hash the agent")
	}
	if m.Skills != nil && (within(in.Sources.LeadSkills) || within(in.Sources.InstructionFile)) {
		return ManagedInputs{}, managedErr("sources.lead_skills", "pinned skills and instructions must lie outside the workspace")
	}
	if d := in.Sources.GitInfoDir; d != "" && within(d) {
		return ManagedInputs{}, managedErr("sources.git_info_dir", "lies in the workspace, where the holder cannot check the file")
	}
	if within(a.HostPath) {
		return ManagedInputs{}, managedErr("agent.host_path", "lies in the workspace, where the holder cannot hash the agent")
	}
	if !below(a.HostPath, install) {
		return ManagedInputs{}, managedErr("agent.host_path", "does not lie below sources.agent_install")
	}
	if len(a.Argv) == 0 || a.Argv[0] != profile.AgentInside+strings.TrimPrefix(a.HostPath, install) {
		return ManagedInputs{}, managedErr("agent.argv", "its first entry is not the inside image of agent.host_path under the agent-install bind")
	}
	env := AgentEnvOf(a.Env)
	for _, e := range env {
		if profile.CheckEnvName(e.Name) != nil {
			return ManagedInputs{}, managedErr("agent.env", "names a variable the profile refuses")
		}
	}
	if err := checkEgress(m.Card); err != nil {
		return ManagedInputs{}, err
	}
	// checkEgress has refused a policy that is unknown.
	policy, _ := sandboxnet.LookupPolicy(managedPolicy)
	if err := checkProviderHost(policy, in.ProviderHost); err != nil {
		return ManagedInputs{}, err
	}
	in.Network = managedPolicy
	in.AgentArgv = append([]string(nil), a.Argv...)
	in.AgentEnv = env
	in.ExpectedDigest = m.ProfileDigest
	in.NoLeadHasRun, in.PreviousInstanceStopped = false, false
	// The profile's own check of the environment (reserved and repeated
	// names) and of every other value, as a scratch start's validate step
	// makes it. It reads no file; the ids do not count for the two identities
	// of a managed start.
	if _, err := in.checkedProfileInputs(0, 0); err != nil {
		member := "inputs"
		var r *profile.Refusal
		if errors.As(err, &r) && strings.HasPrefix(r.Field, "environment") {
			member = "agent.env"
		}
		return ManagedInputs{}, managedErr(member, "the profile refuses the inputs")
	}
	return ManagedInputs{
		Inputs: in, Raw: append([]byte(nil), raw...), SHA256: managedprovision.Digest(raw),
		Workspace: ws, AgentHostPath: a.HostPath, AgentSHA256: a.SHA256,
	}, nil
}
