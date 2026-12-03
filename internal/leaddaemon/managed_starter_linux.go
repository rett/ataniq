package leaddaemon

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"ataniq/internal/approval/controlcard"
	"ataniq/internal/clientapi"
	"ataniq/internal/deskcontrol"
	"ataniq/internal/leadholder/wire"
	"ataniq/internal/leadlifecycle"
	"ataniq/internal/leadregistry"
	"ataniq/internal/leadrole"
)

// This file is the managed daemon's starter: what a decided start card calls
// (the dev request's DevStarter through the dev build's adapter now,
// managed-control-ops' lead.start later), the "target still held" recheck at
// that call (the gx-controlgate residual: a drop between the card service's
// read of the window and the decider's call is seen here), and three seams,
// each of which refuses while it is empty:
//
//   - the drive: what binds and starts a granted start, the composition's
//     managedDrive (managed_start_linux.go), which carries the root desk's
//     grants only; it is composed only with the instance's run folder. Empty:
//     every approval ends start-not-built, the card is void and nothing else
//     happens;
//   - the planner (ManagedConfig.Plan): what a start of a lead would be,
//     pk4-launch-spec's and managed-provision's (the card's definition,
//     sandbox, workspace and budget have no source yet). Nil: every plan is
//     ErrStartPlanNotBuilt, which the dev request answers plan-invalid, so no
//     start card is raised;
//   - the per-launch secret (ManagedConfig.Secret): launch-secret-handoff's and
//     managed-start-drive's table. Nil: no view has a holder, and every view
//     ends no-launch.
//
// Nothing here binds, starts or calls the launcher: the starter checks and
// hands on. A grant is spent under the desk's control mutex only by the drive
// (Desk.Admit, then Desk.RecheckStart before the bind (a) and after it (b), N4
// 2.6); the rechecks it needs are built here, so the drive only calls them.

// The refusal codes of the starter. A refusal is logged with its code, the
// project and role and the card id, never the code shown on the seat, a nonce
// or a connection id.
const (
	// startNotApproval: the grant's decision is not an approval of a start
	// card (a deny never reaches the starter).
	startNotApproval = "not-an-approval"
	// startScratchProject: a scratch or throwaway project is never a managed
	// lead (N6 section 8).
	startScratchProject = "scratch-project"
	// startTargetMoved: the window no longer holds the target at the grant's
	// epoch on its connection, or the registry's current launch of the role is
	// not the one the grant follows, or the role has a pending launch or an
	// open dispatch entry, or the start block names another lead or home.
	startTargetMoved = "target-moved"
	// startNotBuilt: no drive is wired; the card is void.
	startNotBuilt = "start-not-built"
	// AdminDevWaiverExpired is the original refusal word for a start after
	// the dev daemon's boot waiver has expired.
	AdminDevWaiverExpired = "waiver-expired"
)

// startRefusal is a refusal of [ManagedStarter.Begin]; its code is one of the
// constants above.
type startRefusal struct{ code string }

func (e *startRefusal) Error() string { return "managed start: " + e.code }

// StartRefusalCode returns the code of a refusal of [ManagedStarter.Begin], or
// "" for another error.
func StartRefusalCode(err error) string {
	var r *startRefusal
	if errors.As(err, &r) {
		return r.code
	}
	return ""
}

// ErrStartPlanNotBuilt is what the planner answers while no source of a start
// plan is wired: the dev request answers it plan-invalid.
var ErrStartPlanNotBuilt = errors.New("leaddaemon: no source of a start plan is built")

// StartPlan is a start of one lead as the planner sees it: the untagged twin of
// the dev build's DevStartPlan, which its adapter converts.
type StartPlan struct {
	Project string
	Role    string
	// Target is the lead as the desk's directory names it, and Launch the
	// launch it follows, "" for the role's first.
	Target deskcontrol.Target
	Launch deskcontrol.LaunchID
	// Start is the card's start block.
	Start controlcard.Start
}

// StartGrant is what a decided start card hands on.
type StartGrant struct {
	// Principal is the desk's principal, or the dev request's root desk's.
	// Root says it is the root desk, whose window lives only in the card
	// service's view.
	Principal deskcontrol.Principal
	Root      bool
	// Conn and Epoch are the control connection and the window epoch the card
	// was raised under.
	Conn  deskcontrol.ConnID
	Epoch uint64
	// Target is the lead, and Launch the launch it follows ("" for none).
	Target deskcontrol.Target
	Launch deskcontrol.LaunchID
	// Project and Role name the lead.
	Project string
	Role    string
	// Start is the card's start block.
	Start controlcard.Start
	// Approve is the owner's answer, and Decision the decision member the
	// launch record rests on.
	Approve  bool
	Decision controlcard.Decision
}

// StartRechecks are the rechecks of a granted start, built by the starter for
// the drive: For gives the drive the bound start's BeforeBind (a) and
// AfterBind (b) for the admission it got (nil for the root desk, which has no
// admission at the desk). A failure is a [leadlifecycle.RecheckFailure] with
// the reason of the abandoned outcome.
type StartRechecks struct {
	before  func(context.Context) error
	after   func(context.Context) error
	recheck func(ctx context.Context, adm *deskcontrol.Admission) error
}

// For returns recheck (a) and recheck (b) of the admission.
func (r StartRechecks) For(adm *deskcontrol.Admission) (beforeBind, afterBind func(context.Context) error) {
	check := func(ctx context.Context) error { return r.recheck(ctx, adm) }
	return func(ctx context.Context) error {
			if r.before != nil {
				if err := r.before(ctx); err != nil {
					return err
				}
			}
			return check(ctx)
		}, func(ctx context.Context) error {
			if r.after != nil {
				if err := r.after(ctx); err != nil {
					return err
				}
			}
			return check(ctx)
		}
}

// starterDesk is what the starter needs of the desk: the principal's state for
// the check at the call, and recheck (a) and (b) of an admitted start.
type starterDesk interface {
	State(p deskcontrol.Principal) deskcontrol.State
	RecheckStart(adm deskcontrol.Admission) error
}

var _ starterDesk = (*deskcontrol.Desk)(nil)

// ManagedStarter is the decider's callee. Make one with the composition's
// values; it holds no reference to the control cards and never calls into
// them.
type ManagedStarter struct {
	devExpiryConfig
	desk  starterDesk
	reg   *leadregistry.Registry
	drive func(ctx context.Context, g StartGrant, rechecks StartRechecks) error
	// home is the instance authority, which a grant's start block must name;
	// empty refuses every grant.
	home string
	// rootRecheck is the dev request's recheck of a root desk's grant
	// (ManagedConfig.RootRecheck); nil fails every root desk's recheck.
	rootRecheck func(ctx context.Context, g StartGrant) error
	// ctx is the daemon's serving context, which a drive runs under.
	ctx  context.Context
	logf func(format string, a ...any)
}

// Begin checks a decided start and hands it to the drive. In this order, any
// failure an error, so the card is void: the decision is an approval of a
// start card; the project is not a scratch or throwaway one; the start block
// names this home; the target is still held (for a desk principal its window
// is open at the grant's epoch on the grant's connection and lists the
// target, the desk not locked; for every
// principal the role's current launch in the registry is the grant's Launch,
// with no pending launch and no open dispatch entry); and a drive is wired. A
// drive gets the grant in its own goroutine and Begin returns at once.
func (s *ManagedStarter) Begin(g StartGrant) error {
	if !g.Approve || g.Decision.Kind != controlcard.DecisionKindSeatStart || g.Decision.CardID == "" || g.Decision.CardSHA256 == "" {
		return s.refuse(g, startNotApproval)
	}
	if strings.HasPrefix(g.Project, leadrole.ScratchPrefix) || strings.HasPrefix(g.Project, leadrole.ThrowawayPrefix) {
		return s.refuse(g, startScratchProject)
	}
	// The start block's key names this home: a card of another home's lead
	// starts nothing here. Both are fixed for the grant, so the rechecks need
	// not ask again.
	if s.home == "" || g.Start.Key.Home != s.home {
		return s.refuse(g, startTargetMoved)
	}
	if !g.Root && !windowHolds(s.desk.State(g.Principal), g) {
		return s.refuse(g, startTargetMoved)
	}
	if !s.registryHolds(g) {
		return s.refuse(g, startTargetMoved)
	}
	if code := s.startRefusal(); code != "" {
		return s.refuse(g, code)
	}
	if s.drive == nil {
		return s.refuse(g, startNotBuilt)
	}
	rechecks := s.startRechecks(g)
	ctx := s.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	go func() {
		if err := s.drive(ctx, g, rechecks); err != nil {
			s.logf("start of %s/%s, card %s: the drive ended: %s", SafeText(g.Project), SafeText(g.Role), SafeText(g.Decision.CardID), SafeText(err.Error()))
		}
	}()
	return nil
}

func (s *ManagedStarter) refuse(g StartGrant, code string) error {
	if s.logf != nil {
		s.logf("start of %s/%s, card %s: refused %s", SafeText(g.Project), SafeText(g.Role), SafeText(g.Decision.CardID), code)
	}
	return &startRefusal{code: code}
}

// windowHolds says whether the desk's state still has the grant's window: its
// connection live, the window at the grant's epoch on it, listing the target
// at the grant's launch, and the desk not locked.
func windowHolds(st deskcontrol.State, g StartGrant) bool {
	w := st.Window
	if st.Locked || !st.HasConn || st.Conn != g.Conn || w == nil || w.Epoch != g.Epoch || w.Conn != g.Conn || g.Epoch == 0 {
		return false
	}
	for _, t := range w.Targets {
		if t.Target == g.Target {
			return t.Launch == g.Launch
		}
	}
	return false
}

// registryHolds says whether the registry still has the role at the launch the
// grant follows, with no pending launch and no open dispatch entry. The
// grant's target and start block must name the grant's lead: nothing else ties
// the target the window holds to the project and role the registry is read
// for. The start block's key names the grant's project and role: the lead the
// card shows is the one started.
func (s *ManagedStarter) registryHolds(g StartGrant) bool {
	role, err := leadrole.Parse(g.Project + "/" + g.Role)
	if err != nil || role.Project() != g.Project || g.Start.Key.Project != g.Project || g.Start.Key.Role != g.Role {
		return false
	}
	if project, lead, ok := targetLead(g.Target); !ok || project != g.Project || lead != role.String() {
		return false
	}
	e, err := s.reg.Get(role)
	if err != nil {
		return false
	}
	switch in := e.Intent; {
	case in == nil:
		if g.Launch != "" {
			return false
		}
	case in.Outcome == leadregistry.OutcomePending || deskLaunchOf(in.Epoch, in.ID) != g.Launch:
		return false
	}
	entries, err := s.reg.Dispatches(role)
	if err != nil {
		return false
	}
	for _, d := range entries {
		if d.Open() {
			return false
		}
	}
	return true
}

// startRechecks builds recheck (a) and recheck (b) of a grant: for a desk
// principal the desk's RecheckStart of the drive's admission, then for every
// principal the registry's check of the target, then for the root desk the
// dev request's own recheck (rootRecheck; none fails, so no start of the root
// desk runs without it). A failure names its reason: the desk's (desk-locked,
// window-closed, launch-changed), launch-changed for the registry's, and none
// for the dev request's.
func (s *ManagedStarter) startRechecks(g StartGrant) StartRechecks {
	return StartRechecks{recheck: func(ctx context.Context, adm *deskcontrol.Admission) error {
		if s.startRefusal() != "" {
			return leadlifecycle.RecheckFailure{}
		}
		if !g.Root {
			if adm == nil {
				return leadlifecycle.RecheckFailure{Reason: leadregistry.OutcomeReasonWindowClosed}
			}
			if err := s.desk.RecheckStart(*adm); err != nil {
				var re *deskcontrol.RecheckError
				if errors.As(err, &re) {
					return leadlifecycle.RecheckFailure{Reason: leadregistry.OutcomeReason(re.Reason)}
				}
				return leadlifecycle.RecheckFailure{Reason: leadregistry.OutcomeReasonWindowClosed}
			}
		}
		if !s.registryHolds(g) {
			return leadlifecycle.RecheckFailure{Reason: leadregistry.OutcomeReasonLaunchChanged}
		}
		if g.Root && (s.rootRecheck == nil || s.rootRecheck(ctx, g) != nil) {
			return leadlifecycle.RecheckFailure{}
		}
		return nil
	}}
}

// targetLead reads the project and the lead role of a directory target
// (clientapi.DirectoryTarget.ID: "lead2/" and five fields, each its decimal
// byte length, a colon and its bytes).
func targetLead(t deskcontrol.Target) (project, lead string, ok bool) {
	rest, ok := strings.CutPrefix(string(t), "lead2/")
	if !ok {
		return "", "", false
	}
	var fields []string
	for len(fields) < 5 {
		n, after, found := strings.Cut(rest, ":")
		size, err := strconv.Atoi(n)
		if !found || err != nil || size < 0 || size > len(after) || strconv.Itoa(size) != n {
			return "", "", false
		}
		fields, rest = append(fields, after[:size]), after[size:]
	}
	if rest != "" {
		return "", "", false
	}
	return fields[1], fields[2], true
}

// deskLaunchOf is the desk's form of a full launch ID (an opaque value to the
// desk and the cards): the role epoch in decimal, a slash and the intent.
func deskLaunchOf(epoch uint64, intent string) deskcontrol.LaunchID {
	return deskcontrol.LaunchID(strconv.FormatUint(epoch, 10) + "/" + intent)
}

// parseDeskLaunch reads the desk's form of a full launch ID.
func parseDeskLaunch(l deskcontrol.LaunchID) (wire.LaunchID, bool) {
	e, intent, ok := strings.Cut(string(l), "/")
	if !ok {
		return wire.LaunchID{}, false
	}
	epoch, err := strconv.ParseUint(e, 10, 64)
	if err != nil || deskLaunchOf(epoch, intent) != l {
		return wire.LaunchID{}, false
	}
	id := wire.LaunchID{Epoch: epoch, Intent: intent}
	return id, id.Validate() == nil
}

// managedPlanner is the planner seam: the composition's ManagedConfig.Plan,
// or ErrStartPlanNotBuilt while none is wired. It reads nothing itself.
type managedPlanner struct {
	boundFacts func(project, role string) (StartPlan, error)
	plan       func(project, role string) (StartPlan, error)
}

// PlanStart returns the plan of a start of the lead, or ErrStartPlanNotBuilt.
func (p managedPlanner) PlanStart(project, role string) (StartPlan, error) {
	if p.plan == nil {
		return StartPlan{}, fmt.Errorf("%w: %s/%s", ErrStartPlanNotBuilt, SafeText(project), SafeText(role))
	}
	return p.plan(project, role)
}

// The refusals of the view holder source; the relay ends each view no-launch.
var (
	errViewNotARow       = errors.New("leaddaemon: the target is not a current row of the principal's directory")
	errViewNeverLaunched = errors.New("leaddaemon: the target has no launch")
	errViewNoSecret      = errors.New("leaddaemon: no per-launch secret is held for the target's launch")
	errViewNotBuilt      = errors.New("leaddaemon: the holder's view is not built in this daemon")
)

// managedViewHolders is the view relay's [ViewHolders]: the target's current
// launch from the desk's directory, then the launch's secret from the secret
// seam. With no secret there is no holder, and the relay ends the view
// no-launch with no ticket and no dial; it never makes a holder without one.
// It answers at once (it reads the directory and memory only), so the relay's
// HandshakeTimeout is the one bound a view needs, and the source sets none.
type managedViewHolders struct {
	launches deskcontrol.Directory
	secret   func(launch wire.LaunchID) ([]byte, bool)
}

var _ ViewHolders = managedViewHolders{}

// ViewHolder refuses every view of this row: a holder of a launch needs its
// secret and the holder's sockets, which managed-start-drive gives the
// composition.
func (h managedViewHolders) ViewHolder(_ context.Context, p clientapi.Principal, target string) (ViewHolder, error) {
	l, ok := h.launches.Launch(p, deskcontrol.Target(target))
	if !ok {
		return ViewHolder{}, errViewNotARow
	}
	launch, ok := parseDeskLaunch(l)
	if !ok {
		return ViewHolder{}, errViewNeverLaunched
	}
	if h.secret == nil {
		return ViewHolder{}, errViewNoSecret
	}
	if _, ok := h.secret(launch); !ok {
		return ViewHolder{}, errViewNoSecret
	}
	return ViewHolder{}, errViewNotBuilt
}
