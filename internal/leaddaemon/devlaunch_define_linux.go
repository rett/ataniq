//go:build linux && ataniq_devlaunch

package leaddaemon

import (
	"context"
	"errors"
	"strings"

	"ataniq/internal/assignment"
	"ataniq/internal/assignment/launchrec"
	"ataniq/internal/homeclient"
	"ataniq/internal/homegate"
	"ataniq/internal/hostlayout"
	"ataniq/internal/leadregistry"
	"ataniq/internal/leadrole"
	"ataniq/internal/managedprovision"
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

// The dev stand-in has no provider. Its actual executable is root's input.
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
	if _, _, err := managedprovision.Read(rule, path); err != nil {
		return "", errors.New(inputsErrorCode(err))
	}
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
		a := leadregistry.Assignment{Head: h, PublicDigest: row.PublicDigest, Ledger: leadregistry.LedgerRef{
			LedgerID: m.cfg.Pins.LedgerID, Sequence: uint64(checkpoint.Sequence), Digest: checkpoint.Digest}}
		outcome, err = m.publishDefinition(role, a)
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
func (m *managedDaemon) publishDefinition(role leadrole.Role, a leadregistry.Assignment) (string, error) {
	var outcome string
	requested := devStandInRequested()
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
		if a.Ledger.Sequence < old.Ledger.Sequence || a.Head.Revision < old.Head.Revision ||
			(a.Ledger.Sequence == old.Ledger.Sequence && a.Ledger.Digest != old.Ledger.Digest) {
			return "", errors.New("stale-ledger")
		}
		sameRow := a.Head == old.Head && a.PublicDigest == old.PublicDigest
		if !sameRow && (a.Head.Revision == old.Head.Revision || a.Ledger.Sequence == old.Ledger.Sequence) {
			return "", errors.New("stale-ledger")
		}
		if sameRow && e.Manager == leadregistry.ManagerAtaniq && e.Requested == requested {
			return "unchanged", nil
		}
		outcome = "updated"
	}
	_, err = m.reg.DefineBound(role, leadregistry.ManagerAtaniq, requested, a)
	switch {
	case err == nil:
		return outcome, nil
	case errors.Is(err, leadregistry.ErrTooManyRoles):
		return "", errors.New("registry-full")
	case errors.Is(err, leadregistry.ErrStaleRevision):
		return "", errors.New("stale-ledger")
	default:
		return "", errors.New("registry-refused")
	}
}

func defineDigest(s string) bool { return len(s) == 64 && strings.Trim(s, "0123456789abcdef") == "" }
