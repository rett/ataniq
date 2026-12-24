package leaddaemon

import (
	"errors"
	"fmt"
	"net/netip"
	"strconv"

	"ataniq/internal/approval/controlcard"
	"ataniq/internal/assignment"
	"ataniq/internal/clientapi"
	"ataniq/internal/deskcontrol"
	"ataniq/internal/homeclient"
	"ataniq/internal/hostlayout"
	"ataniq/internal/leadregistry"
	"ataniq/internal/leadrole"
	"ataniq/internal/leadsandbox/sandboxnet"
	"ataniq/internal/managedprovision"
)

// This file is the planner behind the seam of managed_starter_linux.go
// (ManagedConfig.Plan): what a start of one managed lead would be, as the
// start card shows it. It fills the card's start block from three sources
// and nothing else: the registry (the requested provider profile and current launch),
// the home's ledger row as the home client last verified it (the head, and
// whether the home allows a start), and root's managed inputs file of version
// 2 (the workspace, the definition hash and the four groups of the card).
//
// Root's words. The provider, sandbox, egress, definition revision and budget
// of the card are root's words in the inputs file. checkRecord holds a provider
// lead's name, build and permission mode to the rest of the file and to the
// lead's record, and refuses a class that is not ask, plan or accept-edits. For
// the class stand-in it checks the stand-in's shape instead. The holder and the
// starter refuse a start whose egress text or egress revision differs from the
// network policy of managed starts, and so does the planner, on every read of
// the plan, so a stale file is refused at the request before any card is
// raised. Under a policy with an egress proxy the request alone
// (planRequestEgress) also asks the proxy, as its last check before the card
// is raised. Nobody checks the rest, which stays root's
// statement: that a provider's name and build are the executable's, that the
// class is that of the mode, the three launch rules, the definition's revision,
// the sandbox profile and its revision, and the budget. The owner accepted that
// for the dev launch build (ruling O-pk4 (b)): the card shows them bound by the
// file's digest, which is the definition's digest, so the seat signs the SHA-256
// of the exact bytes the planner read. A start of a release build needs the design row
// pk4-launch-spec (N7 10.1), which builds the provider block from the launch
// policy's verdict and checks the rest; until then every build but the dev
// launch build refuses to plan, before it reads anything.
//
// The planner reads and writes nothing of its own: it opens no file except
// through the inputs reader it is given, binds nothing, starts nothing,
// dials nothing and calls no launcher. Only planRequestEgress, which the
// request runs and no read of the plan does, reads a kernel value and dials
// the egress proxy. The planner keeps nothing between plans, so two
// plans over unchanged sources are equal values, which the dev request's
// decider compares at the decision (plan-changed on any difference).

// The refusals of the planner. The dev build's adapter maps the first
// three to the request's words of the same names and every other error to
// plan-invalid; a refusal carries no path, no value of the file and no text
// of a peer.
var (
	// ErrStartFactsUnchecked: this build does not take root's words for a
	// start card; only the dev launch build does.
	ErrStartFactsUnchecked = errors.New("leaddaemon: the start facts are root's words, taken only by the dev launch build")
	// ErrPlanLeadUnknown: no managed lead of this name is known to the
	// registry and the ledger of this daemon.
	ErrPlanLeadUnknown = errors.New("leaddaemon: the lead is not known")
	// ErrPlanLeadRunning: the lead has a launch pending or a dispatch open.
	ErrPlanLeadRunning = errors.New("leaddaemon: the lead is running")
	// ErrPlanLaunchGate: the home client or the home's snapshot does not allow
	// a start now.
	ErrPlanLaunchGate = errors.New("leaddaemon: the launch gate refuses the start")
	// ErrPlanInvalid: the sources do not make a plan: the registry moved, or
	// the inputs file is absent, refused, of version 1, for another project or
	// for another network policy, or the request's egress step refuses.
	ErrPlanInvalid = errors.New("leaddaemon: the start plan is not valid")
	// ErrPlanRecord is an ErrPlanInvalid: the registry's record of the lead is
	// not the one define makes of the inputs file as it is now.
	ErrPlanRecord = fmt.Errorf("%w: the lead's record differs from the inputs file, run define again", ErrPlanInvalid)
)

// The log codes of the planner (one per refusal; the project and role are
// logged beside them through SafeText).
const (
	planFactsUnchecked   = "start-facts-unchecked"
	planFactsAbsent      = "start-facts-absent"
	planLeadUnknown      = "lead-unknown"
	planLeadRunning      = "lead-running"
	planLaunchGate       = "launch-gate"
	planRegistryMoved    = "registry-moved"
	planRegistryUnread   = "registry-unreadable"
	planInputsRule       = "inputs-rule"
	planInputsKey        = "inputs-key"
	planInputsRole       = "inputs-role"
	planInputsInvalid    = "inputs-invalid"
	planInputsUnreadable = "inputs-unreadable"
	planRecordDiffers    = "record-differs, run define again"
	planEgressWords      = "egress-words, render the inputs again"
	planEgressNotReady   = "egress-not-ready"
	planEgressUnanswered = "egress-unanswered"
	planEgressPortFloor  = "egress-port-floor"

	// planRoleWord is the one role word of stage 1 (N7 4.1: lead roles only).
	planRoleWord = "lead"
)

// planRegistry is what the planner reads of the registry.
type planRegistry interface {
	Get(role leadrole.Role) (leadregistry.Entry, error)
	Dispatches(role leadrole.Role) ([]leadregistry.DispatchEntry, error)
}

var _ planRegistry = (*leadregistry.Registry)(nil)

// planDirectory is what the planner reads of the directory: one snapshot of
// the home's ledger and the rows read from it, as the desk's directory reads
// them. *DirectoryHandler is one.
type planDirectory interface {
	snapshot() directoryView
	readRows(scope DirectoryScope, snap directoryView) ([]clientapi.DirectoryRow, error)
}

var _ planDirectory = (*DirectoryHandler)(nil)

// planRecordCheck compares the registry's profile of a lead with the inputs
// file. It is ErrPlanRecord for a difference, or an error whose text is a log
// code. Only the dev launch build sets it, beside its define step; it is nil
// in every other build, which plans nothing.
var planRecordCheck func(recorded leadregistry.Requested, file managedprovision.Managed) error

// planNetwork is what the planner reads of the network policy of managed
// starts. sandboxnet.Policy is one.
type planNetwork interface {
	CardText() string
	CardEgressRevision() string
	HasProxy() bool
	Ready() bool
	ProxyHostAddr() netip.AddrPort
	ProxyHostPort() uint16
	RefusalProbe() string
	EgressSignature() string
}

var _ planNetwork = sandboxnet.Policy{}

// startPlanner makes the plan of a start. Every port is a field a test
// replaces.
type startPlanner struct {
	reg          planRegistry
	startAllowed func(key assignment.Key) error
	dir          planDirectory
	// readInputs reads the inputs file of the lead's project through root's
	// rule: the decoded file and the exact bytes read.
	readInputs func(role leadrole.Role) (managedprovision.Managed, []byte, error)
	authority  string
	logf       func(format string, a ...any)
	// rootWords says whether this build takes root's words for a start card.
	rootWords bool
	// checkRecord is planRecordCheck.
	checkRecord func(leadregistry.Requested, managedprovision.Managed) error
	// network is the network policy of managed starts, whose card words the
	// inputs file has to state. A nil network refuses every plan.
	network planNetwork
}

// newManagedPlanner makes the planner of a composition. It reads nothing when
// it is made. Only the dev launch build, by its build constant, takes root's
// words; a release start needs the design row pk4-launch-spec. The network is
// sandboxnet.ManagedPolicy, a constant of the program, so an error of its
// lookup is a wrong constant.
func newManagedPlanner(reg planRegistry, startAllowed func(assignment.Key) error, dir planDirectory,
	readInputs func(leadrole.Role) (managedprovision.Managed, []byte, error), authority string, logf func(string, ...any)) *startPlanner {
	network, err := sandboxnet.LookupPolicy(sandboxnet.ManagedPolicy)
	if err != nil {
		panic(err)
	}
	return &startPlanner{reg: reg, startAllowed: startAllowed, dir: dir, readInputs: readInputs, authority: authority, logf: logf,
		rootWords: hostlayout.Mode == "devlaunch", checkRecord: planRecordCheck, network: network}
}

// readInputs reads the project's trusted inputs file: the path of
// the project's file below the layout's folder, read by root's rule (owner 0,
// mode 0644 or stricter, no link anywhere).
func (cfg *ManagedConfig) readInputs(role leadrole.Role) (managedprovision.Managed, []byte, error) {
	path, err := managedprovision.PathFor(cfg.SandboxInputs, role)
	if err != nil {
		return managedprovision.Managed{}, nil, err
	}
	return managedprovision.Read(cfg.provisionRule(), path)
}

func (cfg *ManagedConfig) provisionRule() managedprovision.Rule {
	if cfg.inputsRule != nil {
		return *cfg.inputsRule
	}
	return managedprovision.RootRule()
}

// refuse logs the refusal's code and returns err.
func (p *startPlanner) refuse(project, role, code string, err error) (StartPlan, error) {
	logPlanRefusal(p.logf, project, role, code)
	return StartPlan{}, err
}

// logPlanRefusal writes the one log line of a refusal of the planner: the
// project and the role through SafeText, and the code.
func logPlanRefusal(logf func(format string, a ...any), project, role, code string) {
	if logf != nil {
		logf("start plan of %s/%s: refused %s", SafeText(project), SafeText(role), code)
	}
}

// plan is ManagedConfig.Plan: the plan of a start of the role of the project.
// In this order, the first failure answers and nothing after it runs.
func (p *startPlanner) plan(project, role string) (StartPlan, error) {
	return p.readPlan(project, role, true)
}

// boundFacts rereads the signed inputs while the home's bound launch awaits
// registry insertion. StartAllowed is the admission gate for a new bind.
func (p *startPlanner) boundFacts(project, role string) (StartPlan, error) {
	return p.readPlan(project, role, false)
}

// planRequestEgress is the egress step of a start request, its last check
// before the card is raised. Under a network policy of managed starts with an
// egress proxy, the policy has to be ready and the proxy has to answer its
// refusal probe signed (planEgressCheck). A policy without a proxy passes
// and nothing is called. Only the request runs it: the reads of the plan when
// the approval is taken and before the bind do not, so a proxy that stops
// after the owner's yes does not end the start, and the probe inside the
// sandbox stays the binding check. A refusal logs one line that names only
// its code, and its error wraps ErrPlanInvalid.
func planRequestEgress(project, role string, logf func(format string, a ...any)) error {
	refuse := func(code string) error {
		logPlanRefusal(logf, project, role, code)
		return fmt.Errorf("%w: the egress step refuses the start", ErrPlanInvalid)
	}
	n, err := planEgressNetwork()
	if err != nil || n == nil {
		return refuse(planEgressNotReady)
	}
	if !n.HasProxy() {
		return nil
	}
	if !n.Ready() {
		return refuse(planEgressNotReady)
	}
	if planEgressCheck == nil {
		return refuse(planEgressUnanswered)
	}
	if err := planEgressCheck(n); err != nil {
		return refuse(egressRefusalCode(err))
	}
	return nil
}

func (p *startPlanner) readPlan(project, role string, beforeBind bool) (StartPlan, error) {
	if !p.rootWords {
		return p.refuse(project, role, planFactsUnchecked, ErrStartFactsUnchecked)
	}
	lead, err := leadrole.Lead(project)
	if role != planRoleWord || !leadrole.ValidProject(project) || err != nil {
		return p.refuse(project, role, planLeadUnknown, ErrPlanLeadUnknown)
	}
	e, err := p.reg.Get(lead)
	switch {
	case errors.Is(err, leadregistry.ErrNoRole) || (err == nil && e.Assignment == nil):
		return p.refuse(project, role, planLeadUnknown, ErrPlanLeadUnknown)
	case err != nil:
		return p.refuse(project, role, planRegistryUnread, ErrPlanInvalid)
	}
	key := e.Assignment.Head.Key
	if key.Home != p.authority || key.Project != project || key.Role != planRoleWord {
		return p.refuse(project, role, planLeadUnknown, ErrPlanLeadUnknown)
	}
	if e.ProfileLaunchable() != nil {
		return p.refuse(project, role, "profile-foreign", ErrPlanInvalid)
	}
	if e.Intent != nil && e.Intent.Outcome == leadregistry.OutcomePending {
		return p.refuse(project, role, planLeadRunning, ErrPlanLeadRunning)
	}
	entries, err := p.reg.Dispatches(lead)
	if err != nil {
		return p.refuse(project, role, planRegistryUnread, ErrPlanInvalid)
	}
	for _, d := range entries {
		if d.Open() {
			return p.refuse(project, role, planLeadRunning, ErrPlanLeadRunning)
		}
	}
	if beforeBind {
		if err := p.startAllowed(key); err != nil {
			reason := "refused"
			var he *homeclient.Error
			if errors.As(err, &he) && directoryWord(he.Reason) {
				reason = he.Reason
			}
			return p.refuse(project, role, planLaunchGate+" "+reason, ErrPlanLaunchGate)
		}
	}
	snap := p.dir.snapshot()
	if !snap.present || snap.stale {
		return p.refuse(project, role, planLaunchGate+" snapshot", ErrPlanLaunchGate)
	}
	rows, err := p.dir.readRows(DirectoryScope{project: ""}, snap)
	if err != nil {
		return p.refuse(project, role, planRegistryUnread, ErrPlanInvalid)
	}
	var row *clientapi.DirectoryRow
	for i := range rows {
		if rows[i].LeadRole == lead.String() {
			row = &rows[i]
		}
	}
	if row == nil {
		return p.refuse(project, role, planLeadUnknown, ErrPlanLeadUnknown)
	}
	if !sameLaunch(row.Launch, e.Intent) {
		return p.refuse(project, role, planRegistryMoved, ErrPlanInvalid)
	}
	m, raw, err := p.readInputs(lead)
	switch {
	case err != nil:
		return p.refuse(project, role, inputsErrorCode(err), ErrPlanInvalid)
	case m.Project != project:
		return p.refuse(project, role, planInputsKey, ErrPlanInvalid)
	case m.Card == nil:
		return p.refuse(project, role, planFactsAbsent, ErrPlanInvalid)
	}
	if p.checkRecord != nil {
		switch err := p.checkRecord(e.Requested, m); {
		case errors.Is(err, ErrPlanRecord):
			return p.refuse(project, role, planRecordDiffers, ErrPlanRecord)
		case err != nil:
			return p.refuse(project, role, err.Error(), ErrPlanInvalid)
		}
	}
	c := m.Card
	// The card has to state the network policy of managed starts: a file
	// rendered for another policy is refused here, before any card is raised,
	// rather than by the holder after the owner's yes.
	if n := p.network; n == nil || c.Sandbox.Egress != n.CardText() || c.Sandbox.EgressRevision != n.CardEgressRevision() {
		return p.refuse(project, role, planEgressWords, ErrPlanInvalid)
	}
	start := controlcard.Start{
		Key:           controlcard.Key{Home: key.Home, Project: key.Project, Role: key.Role},
		Head:          controlcard.Head{BindingID: row.BindingID, Generation: strconv.FormatUint(row.Generation, 10)},
		Role:          lead.String(),
		ProfileDigest: e.Requested.Digest(),
		Definition:    controlcard.Definition{Revision: c.Definition.Revision, SHA256: managedprovision.Digest(raw)},
		Provider: controlcard.Provider{Name: c.Provider.Name, Build: c.Provider.Build, PermissionMode: c.Provider.PermissionMode,
			Class: c.Provider.Class, RemoteControlOff: c.Provider.RemoteControlOff, WorkspaceHooksOff: c.Provider.WorkspaceHooksOff,
			HookSettingsReadOnly: c.Provider.HookSettingsReadOnly},
		Sandbox:   controlcard.Sandbox{Profile: c.Sandbox.Profile, Revision: c.Sandbox.Revision, Egress: c.Sandbox.Egress, EgressRevision: c.Sandbox.EgressRevision},
		Workspace: m.Workspace,
		Budget:    c.Budget,
	}
	if m.Skills != nil {
		skills := &controlcard.Skills{InstructionSHA256: m.Skills.InstructionSHA256, Packs: make([]controlcard.SkillPack, 0)}
		for i, pack := range m.Skills.Packs {
			if i == controlcard.MaxSkillRows {
				skills.More = len(m.Skills.Packs) - i
				break
			}
			skills.Packs = append(skills.Packs, controlcard.SkillPack{Name: pack.Name, SHA256: pack.SHA256})
		}
		start.Skills = skills
	}
	if in := e.Intent; in != nil {
		start.Supersedes = &controlcard.Supersedes{RoleEpoch: strconv.FormatUint(in.Epoch, 10), Intent: in.ID, Outcome: string(in.Outcome)}
	}
	// The launch is the desk's form of the row's, which the starter compares
	// with the registry's current launch and the window's listing.
	return StartPlan{Project: project, Role: role, Target: deskcontrol.Target(row.Target), Launch: rowLaunch(*row), Start: start}, nil
}

func inputsErrorCode(err error) string {
	switch {
	case errors.Is(err, managedprovision.ErrRule):
		return planInputsRule
	case errors.Is(err, managedprovision.ErrKey):
		return planInputsKey
	case errors.Is(err, managedprovision.ErrRole):
		return planInputsRole
	case errors.Is(err, managedprovision.ErrInvalid):
		return planInputsInvalid
	default:
		return planInputsUnreadable
	}
}

// sameLaunch reports whether the directory row's launch is the registry
// entry's current one: both absent, or the same epoch and intent.
func sameLaunch(l *clientapi.DirectoryLaunch, in *leadregistry.Intent) bool {
	if l == nil || in == nil {
		return l == nil && in == nil
	}
	return l.Epoch == in.Epoch && l.Intent == in.ID
}
