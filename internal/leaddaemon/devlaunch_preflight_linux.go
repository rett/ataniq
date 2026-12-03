//go:build linux && ataniq_devlaunch

package leaddaemon

import (
	"context"
	"errors"
	"os/user"
	"slices"
	"strconv"

	"ataniq/internal/activation"
	"ataniq/internal/hostlayout"
	"ataniq/internal/leadlifecycle"
	"ataniq/internal/leadregistry"
	"ataniq/internal/leadrole"
)

// This lifecycle preflight is a logic difference of the dev launch build (R11).
// devlaunch-remove removes it, or the record-store and provider-facts rows
// replace it as the production checks become available.
func (m *managedDaemon) lifecyclePreflight(d *managedDrive) leadlifecycle.Preflight {
	return &devPreflight{
		drive: d, recheck: m.cfg.DeskRecheck, euid: m.EUID, logf: m.logf,
		authority: m.cfg.Instance.Authority, incarnation: m.cfg.Instance.Incarnation,
	}
}

type devPreflight struct {
	drive       *managedDrive
	recheck     func(context.Context, StartGrant) error
	authority   string
	incarnation string
	euid        func() int
	logf        func(string, ...any)
}

// devPreflightExcused names the missing checks a waiver must acknowledge.
// When the profile removes a word, this step refuses until its check replaces it.
var devPreflightExcused = []string{
	"assertion-10",      // the sandbox's qualification assertion was not checked
	"s3-provider-facts", // no provider facts about the daemon and login
	"s6-qualification",  // no current qualification record
}

type preflightCode string

const (
	preflightNotComposed preflightCode = "preflight-not-composed"
	preflightRole        preflightCode = "role-not-lead"
	preflightEntry       preflightCode = "entry-mismatch"
	preflightUnavailable preflightCode = "waiver-unavailable"
	preflightMissingWord preflightCode = "waiver-check-missing"
	preflightInstance    preflightCode = "waiver-instance"
	preflightPhase       preflightCode = "waiver-phase"
	preflightScope       preflightCode = "waiver-scope"
	preflightMissing     preflightCode = "account-missing"
	preflightUnknown     preflightCode = "account-unknown"
	preflightDaemon      preflightCode = "daemon-account"
	preflightRecheck     preflightCode = "dev-recheck"
)

type devPreflightError struct{ code preflightCode }

func (e *devPreflightError) Error() string { return "dev preflight: " + string(e.code) }

func (p *devPreflight) Check(ctx context.Context, role leadrole.Role, e leadregistry.Entry) error {
	if code := p.check(ctx, role, e); code != "" {
		p.logf("managed start of %s: lifecycle preflight refused: %s", SafeText(role.String()), code)
		return &devPreflightError{code}
	}
	return nil
}

func (p *devPreflight) check(ctx context.Context, role leadrole.Role, e leadregistry.Entry) preflightCode {
	if p.drive == nil || p.drive.readActivation == nil || p.recheck == nil || p.euid == nil || p.authority == "" || p.incarnation == "" {
		return preflightNotComposed
	}
	project := role.Project()
	if _, reserved := leadrole.ReservedOf(project); role.Kind() != leadrole.KindLead || reserved {
		return preflightRole
	}
	if e.Role != role || e.Manager != leadregistry.ManagerAtaniq || e.Assignment == nil {
		return preflightEntry
	}
	key := e.Assignment.Head.Key
	if key.Home != p.authority || key.Project != project || key.Role != planRoleWord {
		return preflightEntry
	}
	state := p.drive.readActivation()
	if state.Status != activation.Valid || state.Verified == nil {
		return preflightUnavailable
	}
	r := state.Verified.Record
	for _, word := range devPreflightExcused {
		if !slices.Contains(r.Waiver.AbsentChecks, word) {
			return preflightMissingWord
		}
	}
	if r.CheckInstance(p.authority, p.incarnation) != nil {
		return preflightInstance
	}
	if r.Phase != 1 || r.CheckPhase(activation.OpStart) != nil {
		return preflightPhase
	}
	if r.CheckScope(key.Home, project) != nil {
		return preflightScope
	}
	if code := p.checkAccounts(); code != "" {
		return code
	}
	g := StartGrant{Project: project, Role: planRoleWord}
	g.Start.Key.Home, g.Start.Key.Project, g.Start.Key.Role = key.Home, key.Project, key.Role
	if p.recheck(ctx, g) != nil {
		return preflightRecheck
	}
	return ""
}

func (p *devPreflight) checkAccounts() preflightCode {
	layout := hostlayout.Current()
	for _, account := range []struct {
		group bool
		name  string
	}{{false, layout.DaemonUser}, {false, layout.HomeUser}, {true, layout.LaunchGroup}, {true, layout.HomeGateGroup}} {
		id, err := devAccountID(account.group, account.name)
		if err != nil {
			var u user.UnknownUserError
			var g user.UnknownGroupError
			if errors.As(err, &u) || errors.As(err, &g) {
				return preflightMissing
			}
			return preflightUnknown
		}
		if account.name == layout.DaemonUser && int64(id) != int64(p.euid()) {
			return preflightDaemon
		}
	}
	return ""
}

var devAccountID = func(group bool, name string) (uint32, error) {
	var id string
	if group {
		g, err := user.LookupGroup(name)
		if err != nil {
			return 0, err
		}
		id = g.Gid
	} else {
		u, err := user.Lookup(name)
		if err != nil {
			return 0, err
		}
		id = u.Uid
	}
	return devNumericAccountID(id)
}

func devNumericAccountID(id string) (uint32, error) {
	n, err := strconv.ParseUint(id, 10, 32)
	return uint32(n), err
}
