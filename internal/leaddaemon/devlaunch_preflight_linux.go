//go:build linux && ataniq_devlaunch

package leaddaemon

import (
	"bufio"
	"context"
	"errors"
	"io"
	"os/user"
	"slices"
	"strconv"
	"strings"

	"ataniq/internal/activation"
	"ataniq/internal/hostlayout"
	"ataniq/internal/leadlifecycle"
	"ataniq/internal/leadregistry"
	"ataniq/internal/leadrole"
	"ataniq/internal/managedprovision"

	"golang.org/x/sys/unix"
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
	if (r.Phase != 1 && r.Phase != 2) || r.CheckPhase(activation.OpStart) != nil {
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

// sendPermit is the dev launch build's check that the installed, verified
// waiver permits send: valid for this instance and of phase 2
// (activation.Record.CheckPhase of activation.OpSend). The composition reads
// it once, and puts send among the desk's operations only when it passes; the
// handler calls it again before it admits each send. Without a drive there is
// no waiver to read and no send.
func (m *managedDaemon) sendPermit() func() error {
	return m.waiverPermit(activation.OpSend, errSendNotPermitted)
}

// interruptPermit is the same check for an interrupt
// (activation.OpInterrupt), which also needs phase 2. The composition reads it
// once, and the handler calls it again before it admits each interrupt.
func (m *managedDaemon) interruptPermit() func() error {
	return m.waiverPermit(activation.OpInterrupt, errInterruptNotPermitted)
}

// waiverPermit is the check that the installed, verified waiver is valid for
// this instance and that its phase allows op. It reads the waiver at each
// call and answers refused when it does not permit op. Without a drive it is
// nil.
func (m *managedDaemon) waiverPermit(op activation.Op, refused error) func() error {
	d := m.drive
	if d == nil || d.readActivation == nil {
		return nil
	}
	read, authority, incarnation := d.readActivation, m.cfg.Instance.Authority, m.cfg.Instance.Incarnation
	return func() error {
		state := read()
		if state.Status != activation.Valid || state.Verified == nil {
			return refused
		}
		r := state.Verified.Record
		if r.CheckInstance(authority, incarnation) != nil || r.CheckPhase(op) != nil {
			return refused
		}
		return nil
	}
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

// devPasswdRule is the trust rule of the passwd file the daemon's and the
// home's accounts are read from: the real host's, unless a test gives a
// temporary root.
var devPasswdRule = managedprovision.RootRule

var devAccountID = func(group bool, name string) (uint32, error) {
	if !group {
		return devPasswdID(devPasswdRule(), name)
	}
	g, err := user.LookupGroup(name)
	if err != nil {
		return 0, err
	}
	return devNumericAccountID(g.Gid)
}

// user.Lookup can return a cached Current for the daemon itself. Open the
// local account database anew and judge the descriptor on each check.
func devPasswdID(rule managedprovision.Rule, name string) (uint32, error) {
	f, err := managedprovision.OpenTrusted(rule, "/etc/passwd")
	if err != nil {
		return 0, err
	}
	defer f.Close()
	var st unix.Stat_t
	if err := unix.Fstat(int(f.Fd()), &st); err != nil {
		return 0, err
	}
	if st.Mode&unix.S_IFMT != unix.S_IFREG || st.Uid != rule.Owner || st.Mode&0022 != 0 {
		return 0, errors.New("untrusted passwd file")
	}
	const maxBytes = 4 << 20
	input := &io.LimitedReader{R: f, N: maxBytes + 1}
	scan := bufio.NewScanner(input)
	ids := make(map[string]uint32)
	used := make(map[uint32]bool)
	for scan.Scan() {
		line := scan.Text()
		if strings.Trim(line, " \t") == "" || strings.HasPrefix(line, "#") {
			continue
		}
		row := strings.Split(line, ":")
		if len(row) != 7 || row[0] == "" || strings.ContainsAny(line, "\x00\r") ||
			strings.IndexFunc(row[0]+row[6], func(r rune) bool { return r < '!' || r > '~' }) >= 0 {
			return 0, errors.New("invalid passwd row")
		}
		uid, err := devNumericAccountID(row[2])
		if err != nil {
			return 0, err
		}
		if _, err := devNumericAccountID(row[3]); err != nil {
			return 0, err
		}
		if _, exists := ids[row[0]]; exists || used[uid] {
			return 0, errors.New("ambiguous passwd mapping")
		}
		ids[row[0]], used[uid] = uid, true
	}
	if err := scan.Err(); err != nil {
		return 0, err
	}
	if input.N == 0 {
		return 0, errors.New("passwd file too large")
	}
	id, ok := ids[name]
	if !ok {
		return 0, user.UnknownUserError(name)
	}
	return id, nil
}

func devNumericAccountID(id string) (uint32, error) {
	n, err := strconv.ParseUint(id, 10, 32)
	return uint32(n), err
}
