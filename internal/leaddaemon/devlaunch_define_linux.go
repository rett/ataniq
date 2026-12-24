//go:build linux && ataniq_devlaunch

package leaddaemon

import (
	"context"
	"encoding/json"
	"errors"
	"path"
	"slices"
	"strings"

	"ataniq/internal/assignment"
	"ataniq/internal/assignment/launchrec"
	"ataniq/internal/homeclient"
	"ataniq/internal/homegate"
	"ataniq/internal/hostlayout"
	"ataniq/internal/leadregistry"
	"ataniq/internal/leadrole"
	"ataniq/internal/managedprovision"
	"ataniq/internal/pack"
)

// AdminDefine lets root define the held lead once. The row grants nothing.
// After define, the desk opens a window and every start needs seat card approval.
const AdminDefine AdminOp = "devlaunch.define"

var devAdminKinds = []adminKind{{AdminDefine, 0x41}}
var devAdminWords = []string{"define-refused"}

type AdminDefineParams struct {
	Project string `json:"project"`
}
type AdminDefined struct {
	Outcome string `json:"outcome"`
}

type devAdminConfig struct {
	define func(context.Context, string) (string, error)
}

func (m *managedDaemon) devAdminConfig() devAdminConfig {
	return devAdminConfig{define: m.defineManaged}
}

func (s *Admin) devOperation(ctx context.Context, op AdminOp, decode func(any) error) (any, error) {
	if op != AdminDefine || s.cfg.define == nil {
		return nil, refuse(AdminUnknownOp)
	}
	var p AdminDefineParams
	if err := decode(&p); err != nil {
		s.logf("managed define: refused malformed")
		return nil, err
	}
	outcome, err := s.cfg.define(ctx, p.Project)
	if err != nil {
		// Log only locally chosen codes. The request can contain arbitrary text.
		s.logf("managed define: refused %s", err.Error())
		return nil, refuse("define-refused")
	}
	s.logf("managed define of %s/lead: %s", p.Project, outcome)
	return AdminDefined{Outcome: outcome}, nil
}

// devClassStandIn is the one class of root's card that is not a class of the
// launch policy. devInDefinition is the word define records where the value is
// only in the definition: the model and the effort of a provider are words of
// the agent's command line, whose grammar is the provider pack's.
const (
	devClassStandIn = "stand-in"
	devInDefinition = "in-definition"
)

// The define codes of an inputs file that gives no profile. A version 1 file
// has no card and gives the planner's planFactsAbsent.
const (
	defineCardClass    = "card-class"
	defineCardProvider = "card-provider"
	defineCardMode     = "card-mode"
	defineRuntime      = "inputs-runtime"
	defineProvider     = "provider-refused"
	defineProfile      = "profile-refused"
)

// devRequested is the profile the registry records for the lead of root's
// inputs file, or an error whose text is a define code. The card's class alone
// chooses the form. The registry judges the values when they are recorded.
//
// The owner approves a start by the card, so a provider lead's card has the
// words of the launch policy. The rules hold root's file to itself and no more.
// The name and the build are the runtime and the version that the inputs state,
// not what the executable is. The mode is a word of the agent's arguments, but
// the other arguments are not judged and can contradict it. Whether the class
// is that mode's stays root's statement until the launch policy judges the
// arguments. The approval binds the executable's hash through the definition's
// digest, and a provider lead's card does not show that hash.
func devRequested(m managedprovision.Managed) (leadregistry.Requested, error) {
	if m.Card == nil {
		return leadregistry.Requested{}, errors.New(planFactsAbsent)
	}
	card := m.Card.Provider
	switch pack.ModeClass(card.Class) {
	case devClassStandIn:
		if !devStandInShape(card, m.Agent) {
			return leadregistry.Requested{}, errors.New(defineCardProvider)
		}
		return devStandInRequested(), nil
	case pack.Ask, pack.Plan, pack.AcceptEdits:
	default:
		// The policy's other classes, no-prompt and bypass, are refused with
		// the unknown words: a dev lead without prompts is not offered here.
		return leadregistry.Requested{}, errors.New(defineCardClass)
	}
	// A map keeps the member names exact. The holder refuses unknown and
	// repeated members before a start.
	var in map[string]json.RawMessage
	var runtime, version *string
	if json.Unmarshal(m.Inputs, &in) != nil || json.Unmarshal(in["runtime"], &runtime) != nil ||
		json.Unmarshal(in["runtime_version"], &version) != nil || runtime == nil || version == nil {
		return leadregistry.Requested{}, errors.New(defineRuntime)
	}
	p := leadregistry.Provider(*runtime)
	if p != leadregistry.ProviderClaude && p != leadregistry.ProviderCodex {
		return leadregistry.Requested{}, errors.New(defineProvider)
	}
	if card.Name != *runtime || card.Build != *version {
		return leadregistry.Requested{}, errors.New(defineCardProvider)
	}
	if !devModeInArgv(card.PermissionMode, m.Agent.Argv) {
		return leadregistry.Requested{}, errors.New(defineCardMode)
	}
	return leadregistry.Requested{Provider: p, Version: *version, Model: devInDefinition, Effort: devInDefinition,
		PermissionMode: card.PermissionMode, AccessMode: "workspace"}, nil
}

// devModeInArgv reports whether an argument of the agent is the mode or ends in
// "=" and the mode. It needs no grammar of a provider, so it does not know
// which option the word belongs to.
func devModeInArgv(mode string, argv []string) bool {
	return len(argv) > 1 && slices.ContainsFunc(argv[1:], func(w string) bool { return w == mode || strings.HasSuffix(w, "="+mode) })
}

// devStandInShape reports whether the file is a stand-in as the agent kit
// (qualification/devlaunch/agent-kit.sh) writes it. The class comes from the
// file the rules limit, so without this the one word would switch them off. The
// agent has no argument and no environment, and the card's build names its file
// and its hash.
func devStandInShape(card managedprovision.CardProvider, agent managedprovision.Agent) bool {
	return card.Name == "standin" && card.PermissionMode == "none" && len(agent.Argv) == 1 && len(agent.Env) == 0 &&
		card.Build == path.Base(agent.Argv[0])+" sha256:"+agent.SHA256
}

// The dev stand-in has no provider. Its actual executable is root's input.
// The words are fixed: leads are registered with this profile's digest.
func devStandInRequested() leadregistry.Requested {
	return leadregistry.Requested{Provider: leadregistry.ProviderClaude, Version: "standin", Model: "standin",
		Effort: "none", PermissionMode: "none", AccessMode: "workspace"}
}

func (m *managedDaemon) defineManaged(ctx context.Context, project string) (string, error) {
	role, err := leadrole.Lead(project)
	if _, reserved := leadrole.ReservedOf(project); hostlayout.Mode != "devlaunch" || err != nil || reserved {
		return "", errors.New("key-refused")
	}
	// Check root's provisioning even for a repeated request. Do the file I/O
	// before selecting the snapshot so a concurrent reassignment is observed.
	path, err := managedprovision.PathFor(m.cfg.SandboxInputs, role)
	if err != nil {
		return "", errors.New(planInputsRole)
	}
	rule := m.cfg.provisionRule()
	inputs, _, err := managedprovision.Read(rule, path)
	if err != nil {
		return "", errors.New(inputsErrorCode(err))
	}
	m.removed.clear(project) // an inputs file that was read: not removed
	stamp, err := managedprovision.StampPath(path)
	if err != nil {
		return "", errors.New(planInputsRole)
	}
	present, err := managedprovision.CheckStamp(rule, stamp)
	if err != nil {
		return "", errors.New("stamp-rule")
	}
	if !present {
		return "", errors.New("stamp-absent")
	}
	requested, err := devRequested(inputs)
	if err != nil {
		return "", err
	}

	var outcome string
	err = m.home.WithFreshHeldLedger(ctx, func(checkpoint homegate.LedgerHead, rows map[assignment.Key]assignment.Row) error {
		key := assignment.Key{Home: m.cfg.Instance.Authority, Project: project, Role: planRoleWord}
		row, ok := rows[key]
		if !ok {
			return errors.New("key-refused")
		}
		h, b := row.Head, row.Holder
		if b.Kind != "managed" || b.Authority != key.Home || b.Store != launchrec.DaemonStore ||
			b.Incarnation == "" || b.Incarnation != m.cfg.Instance.Incarnation || b.ID == "" || b.ID != h.BindingID ||
			b.Conversation != "managed/"+project || b.RoleEpoch != 0 || b.LaunchIntent != "" {
			return errors.New("holder-refused")
		}
		if h.Generation == 0 || h.Revision == 0 || !defineDigest(row.PublicDigest) {
			return errors.New("head-refused")
		}
		if checkpoint.Sequence == 0 || !defineDigest(checkpoint.Digest) {
			return errors.New("ledger-refused")
		}
		ledger, err := m.reg.SnapshotCheckpoint(uint64(checkpoint.Sequence), checkpoint.Digest, rows)
		if err != nil {
			return defineRegistryError(err)
		}
		a := leadregistry.Assignment{Head: h, PublicDigest: row.PublicDigest, Ledger: ledger}
		outcome, err = m.publishDefinition(role, requested, a)
		return err
	})
	var gate *homeclient.Error
	if errors.As(err, &gate) {
		return "", errors.New(gate.Reason)
	}
	return outcome, err
}

// publishDefinition runs inside WithHeldLedger, serialized with other defines
// and with publication of a new home snapshot.
func (m *managedDaemon) publishDefinition(role leadrole.Role, requested leadregistry.Requested, a leadregistry.Assignment) (string, error) {
	var outcome string
	e, err := m.reg.Get(role)
	switch {
	case errors.Is(err, leadregistry.ErrNoRole):
		outcome = "defined"
	case err != nil || e.Assignment == nil:
		return "", errors.New("registry-refused")
	default:
		if e.ProfileLaunchable() != nil {
			return "", errors.New("profile-foreign")
		}
		old := e.Assignment
		sameRow := a.Head == old.Head && a.PublicDigest == old.PublicDigest
		if sameRow && e.Manager == leadregistry.ManagerAtaniq && e.Requested == requested {
			outcome = "unchanged"
		} else {
			outcome = "updated"
		}
	}
	if outcome == "unchanged" {
		err = m.reg.ConfirmBound(role, a)
	} else {
		_, err = m.reg.DefineBound(role, leadregistry.ManagerAtaniq, requested, a)
		if errors.Is(err, leadregistry.ErrInvalid) && requested != devStandInRequested() {
			// The head, the ledger and the provider passed their checks above:
			// the registry's rules refuse the version or the mode.
			return "", errors.New(defineProfile)
		}
	}
	if err != nil {
		return "", defineRegistryError(err)
	}
	return outcome, nil
}

func init() { planRecordCheck = devRecordCheck }

// devRecordCheck is the planner's comparison of a lead's record with root's
// inputs file: the record must be the one define makes of the file now. It
// runs at the start card and at each recheck, so a file changed after define
// is refused there with define's own codes.
func devRecordCheck(recorded leadregistry.Requested, file managedprovision.Managed) error {
	want, err := devRequested(file)
	if err != nil {
		return err
	}
	if recorded != want {
		return ErrPlanRecord
	}
	return nil
}

func defineRegistryError(err error) error {
	switch {
	case errors.Is(err, leadregistry.ErrTooManyRoles):
		return errors.New("registry-full")
	case errors.Is(err, leadregistry.ErrStaleRevision):
		return errors.New("stale-ledger")
	default:
		return errors.New("registry-refused")
	}
}

func defineDigest(s string) bool { return len(s) == 64 && strings.Trim(s, "0123456789abcdef") == "" }
