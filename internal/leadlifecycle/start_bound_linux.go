package leadlifecycle

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"

	"ataniq/internal/assignment"
	"ataniq/internal/assignment/launchrec"
	"ataniq/internal/dispatch"
	"ataniq/internal/dispatch/admission"
	"ataniq/internal/homeclient"
	"ataniq/internal/leadregistry"
	"ataniq/internal/leadrole"
	"ataniq/internal/leadunit"
	"ataniq/internal/unitid"
)

// Home is what the bound start needs of the home client: the bind of a launch,
// the check just before the launcher, and the live source of the admission
// boundary. [*homeclient.Client] is one; a scratch daemon never builds one, and
// [New] refuses a Home for a scratch registry. The stops never use it.
type Home interface {
	// Bind asks the home for the signed record of a launch and returns it
	// verified, kept pending in the client until the registry holds its
	// sequence. It writes nothing, except for a record that came back past
	// its start window: then it writes the launch-begin and the outcome
	// expired-unsent itself and returns homeclient.ErrExpiredUnsent.
	Bind(ctx context.Context, req homeclient.BindRequest) (launchrec.Verified, error)
	// StillValid says whether the record may still start: its window is
	// open and the home's session is the one it names.
	StillValid(v launchrec.Verified) error
	// LiveSource is the admission's live source over the latest snapshot.
	LiveSource() admission.LiveSource
}

var _ Home = (*homeclient.Client)(nil)

// Named errors of the bound start. Test with errors.Is.
var (
	// ErrPredecessorOpen means the role holds an open entry of the dispatch
	// index (requested or observed): the launcher refuses a start while a
	// predecessor is open, so no record is bound. A Stop closes it.
	ErrPredecessorOpen = errors.New("leadlifecycle: the role holds an open dispatch entry")
	// ErrHolderMismatch means the holder binding of the start is not this
	// daemon's managed binding of the role's row, or not the holder the home's
	// record names.
	ErrHolderMismatch = errors.New("leadlifecycle: the holder binding is not the role's")
	// ErrRecheck means a recheck of the caller refused the start: before the
	// bind (nothing was asked or written) or after it (the launch was closed
	// abandoned). It wraps the caller's error.
	ErrRecheck = errors.New("leadlifecycle: a recheck refused the start")
	// ErrAdmission means the admission boundary refused the start before the
	// launcher was asked: it was sealed, the context was done, the live source
	// did not answer, or assignment.Admit refused.
	ErrAdmission = errors.New("leadlifecycle: the admission boundary refused the start")
)

// RecheckFailure is what a recheck returns to name the reason of the
// abandoned outcome: desk-locked, window-closed or launch-changed. Any other
// reason, and any other error of a recheck after the bind, abandons the launch
// with no reason.
type RecheckFailure struct {
	Reason leadregistry.OutcomeReason
}

func (f RecheckFailure) Error() string {
	if f.Reason == "" {
		return "leadlifecycle: the recheck failed"
	}
	return "leadlifecycle: the recheck failed: " + string(f.Reason)
}

// BoundStart is one managed start: what the caller names. Everything the home
// is asked for besides the request ID and the decision comes from the
// registry.
type BoundStart struct {
	Role leadrole.Role
	// RequestID is 32 lower-case hex digits: the request_id of the bind
	// (N1 1.2), derived by the caller.
	RequestID string
	// Decision is the seat-start object; null or empty for a coordinator.
	Decision json.RawMessage
	// Holder is the row's holder: this daemon's managed binding, its
	// conversation included, which the admission compares whole.
	Holder assignment.Binding
	// BeforeBind is recheck (a), run after the pre-checks and before the
	// bind; nil is none.
	BeforeBind func(context.Context) error
	// CheckBind compares the exact request with the caller's approved tuple.
	CheckBind func(homeclient.BindRequest) bool
	// AfterBind is recheck (b), run after the bind and before anything else;
	// nil is none.
	AfterBind func(context.Context) error
}

// The members of the dispatch intent a bound start crosses the admission
// boundary with. Kind is opaque to the boundary; the intent is never journaled
// by internal/journal and carries no secret.
const (
	boundCommand = "lead.start"
	boundAction  = "start-holder"
	boundKind    = "launch"
)

// StartBound starts a role of a managed registry from the home's signed launch
// record and returns the registry's entry afterwards. Under the role's lock,
// in this order:
//
//  1. A scratch registry is refused with ErrCrossMode, a controller without a
//     [Home] with ErrManagedNotBuilt, a request ID that is not 32 lower-case
//     hex digits and a zero role with an error, all before anything is read.
//  2. The pre-checks, before any home call and with no registry write: the
//     role is defined and run by ataniq (ErrNotManaged), has a define with an
//     assignment, has no pending intent (leadregistry.ErrLaunchPending), is
//     shown desired, stopped or ended (leadregistry.ErrLaunchState), holds no
//     open dispatch entry (ErrPredecessorOpen), its profile is launchable; a
//     coordinator's lead is live and its launch ended launched or adopted
//     (ErrParentNotLive), and a lead has no coordinator that is not proven
//     stopped or that holds an open entry (ErrCoordinatorNotStopped); the
//     holder is this daemon's managed binding of the define's row, with no
//     launch members (ErrHolderMismatch); the preflight passes (ErrPreflight).
//  3. Recheck (a), BeforeBind: a failure wraps ErrRecheck, and nothing was
//     asked or written.
//  4. The bind, with a request built from the registry: the define's key,
//     head and public digest, the role, a coordinator's lead launch, the
//     profile digest, and the caller's request ID and decision. A refusal is
//     returned wrapped, and this package writes nothing for it, except that a
//     record the home client closed expired-unsent shows the role stopped with
//     the proof that no unit of it was requested.
//  5. From here the record is in hand. Recheck (b), AfterBind; then, when it
//     passed, the desired state running; then the record's launch-begin, in
//     both branches. A registry that refuses the record leaves nothing
//     requested, and the desired state is put back.
//  6. A failed recheck (b) closes the launch abandoned (with the reason of a
//     [RecheckFailure] when it is desk-locked, window-closed or
//     launch-changed) and shows the role stopped with the proof that no unit
//     was requested; the error wraps ErrRecheck and ErrStartFailed.
//  7. The holder against the record (authority, incarnation, store, binding
//     ID): a mismatch is abandoned, ErrHolderMismatch.
//  8. [Home].StillValid: a record past its window is expired-unsent, a
//     replaced session abandoned; the error wraps the home client's and
//     ErrStartFailed.
//  9. The admission boundary, with the record's head, public digest,
//     session, launch and the home route, and the caller's holder. A denial
//     before the launcher is abandoned, ErrAdmission and ErrStartFailed.
//  10. Only after the admission: the holder's dispatch entry is written
//     requested (synced), and the launcher is asked once to start the holder
//     unit, never again for this launch. A loaded holder is observed, written
//     observed and the outcome launched (shown starting). A lost reply, a
//     failed observation or a state that is not the holder's leaves the entry
//     requested, the outcome pending and the role unknown, ErrLaunchUncertain.
//     A refusal is asked of the launcher's consumed record: never consumed or
//     closed refused is the entry refused, consumed and never sent
//     never-sent, then the outcome failed and the role stopped,
//     ErrStartFailed; anything else is uncertain.
//
// The workload unit is not started here: its entry stays bound. Every registry
// write after the bind is made whatever became of ctx, so a context that ends
// after the bind never leaves the record without its launch-begin and its
// outcome.
func (c *Controller) StartBound(ctx context.Context, req BoundStart) (leadregistry.Entry, error) {
	switch {
	case !c.managed:
		return leadregistry.Entry{}, fmt.Errorf("%w: the bound start is the managed registry's", ErrCrossMode)
	case c.home == nil:
		return leadregistry.Entry{}, c.notBuilt("bound start without a home")
	case !isRequestID(req.RequestID):
		return leadregistry.Entry{}, errors.New("leadlifecycle: the request ID is not 32 lower-case hex digits")
	case req.Role.IsZero():
		return leadregistry.Entry{}, errors.New("leadlifecycle: the bound start names no role")
	}
	unlock, err := c.lock(ctx, req.Role)
	if err != nil {
		return leadregistry.Entry{}, err
	}
	defer unlock()

	e, parent, err := c.boundPreChecks(ctx, req)
	if err != nil {
		return e, err
	}
	bind := bindRequestOf(e, parent, req)
	if req.CheckBind != nil && !req.CheckBind(bind) {
		return e, fmt.Errorf("%w: %w", ErrRecheck, RecheckFailure{Reason: leadregistry.OutcomeReasonLaunchChanged})
	}
	if req.BeforeBind != nil {
		if err := req.BeforeBind(ctx); err != nil {
			return e, fmt.Errorf("%w: before the bind: %w", ErrRecheck, err)
		}
	}
	v, err := c.home.Bind(ctx, bind)
	if err != nil {
		return c.bindRefused(e, err)
	}
	return c.startRecord(ctx, e, req, v)
}

func isRequestID(s string) bool {
	if len(s) != 32 {
		return false
	}
	for i := 0; i < len(s); i++ {
		if !(s[i] >= '0' && s[i] <= '9' || s[i] >= 'a' && s[i] <= 'f') {
			return false
		}
	}
	return true
}

// boundPreChecks are the checks of step 2. It returns the role's entry and,
// for a coordinator, the lead's current launch.
func (c *Controller) boundPreChecks(ctx context.Context, req BoundStart) (leadregistry.Entry, *assignment.LaunchID, error) {
	role := req.Role
	e, err := c.load(role)
	if err != nil {
		return e, nil, err
	}
	if e.Assignment == nil {
		return e, nil, fmt.Errorf("leadlifecycle: %s has no define with an assignment", role)
	}
	if e.Intent != nil && e.Intent.Outcome == leadregistry.OutcomePending {
		return e, nil, fmt.Errorf("leadlifecycle: %w", leadregistry.ErrLaunchPending)
	}
	switch e.Shown.State {
	case leadregistry.StateDesired, leadregistry.StateStopped, leadregistry.StateEnded:
	default:
		return e, nil, fmt.Errorf("leadlifecycle: %w (shown state is %s)", leadregistry.ErrLaunchState, e.Shown.State)
	}
	entries, err := c.reg.Dispatches(role)
	if err != nil {
		return e, nil, fmt.Errorf("leadlifecycle: %w", err)
	}
	if i := slices.IndexFunc(entries, leadregistry.DispatchEntry.Open); i >= 0 {
		return e, nil, fmt.Errorf("%w: %s is %s", ErrPredecessorOpen, entries[i].Name, entries[i].Stage)
	}
	if err := e.ProfileLaunchable(); err != nil {
		return e, nil, fmt.Errorf("leadlifecycle: %w", err)
	}
	parent, err := c.admitBoundParent(e)
	if err != nil {
		return e, nil, err
	}
	if err := checkHolder(req.Holder, e); err != nil {
		return e, nil, err
	}
	if err := c.pre.Check(ctx, role, e); err != nil {
		return e, nil, fmt.Errorf("%w: %w", ErrPreflight, err)
	}
	return e, parent, nil
}

// admitBoundParent is admitUnderParent with the rules a managed launch adds: a
// coordinator's lead launch ended launched or adopted, which is the parent the
// record names, and no coordinator of a lead holds an open entry.
func (c *Controller) admitBoundParent(e leadregistry.Entry) (*assignment.LaunchID, error) {
	parent, err := c.admitUnderParent(e)
	if err != nil {
		return nil, err
	}
	switch e.Role.Kind() {
	case leadrole.KindCoordinator:
		pe, err := c.reg.Get(parent)
		if err != nil {
			return nil, fmt.Errorf("leadlifecycle: %w", err)
		}
		in := pe.Intent
		if in == nil || (in.Outcome != leadregistry.OutcomeLaunched && in.Outcome != leadregistry.OutcomeAdopted) {
			return nil, fmt.Errorf("%w: %s: its launch did not end launched or adopted: %w", ErrParentNotLive, parent, leadregistry.ErrLaunchParentState)
		}
		return &assignment.LaunchID{Epoch: in.Epoch, Intent: in.ID}, nil
	case leadrole.KindLead:
		open, err := c.reg.OpenDispatches()
		if err != nil {
			return nil, fmt.Errorf("leadlifecycle: %w", err)
		}
		for _, d := range open {
			if d.Role.Kind() == leadrole.KindCoordinator && d.Role.Parent() == e.Role {
				return nil, fmt.Errorf("%w: %s holds the open entry %s: %w", ErrCoordinatorNotStopped, d.Role, d.Name, leadregistry.ErrLaunchCoordinator)
			}
		}
	}
	return nil, nil
}

// checkHolder checks the caller's holder against the define: this daemon's
// managed binding of the row, with no launch members. The authority and the
// incarnation are compared with the record after the bind.
func checkHolder(h assignment.Binding, e leadregistry.Entry) error {
	var why string
	switch {
	case h.Kind != "managed":
		why = "the binding is not managed"
	case h.Store != launchrec.DaemonStore:
		why = "the binding's store is not the daemon's"
	case h.ID != e.Assignment.Head.BindingID:
		why = "the binding ID is not the define's"
	case h.RoleEpoch != 0 || h.LaunchIntent != "":
		why = "the binding carries launch members"
	case h.Authority == "" || h.Incarnation == "" || h.Conversation == "":
		why = "the binding lacks its authority, incarnation or conversation"
	default:
		return nil
	}
	return fmt.Errorf("%w: %s", ErrHolderMismatch, why)
}

// sameHolder checks the caller's holder against the record's.
func sameHolder(h assignment.Binding, v launchrec.Verified) error {
	r := v.Holder
	if h.Authority != r.Authority || h.Incarnation != r.Incarnation || h.Store != r.Store || h.ID != r.BindingID {
		return fmt.Errorf("%w: the record names another holder", ErrHolderMismatch)
	}
	return nil
}

// bindRequestOf builds the bind from the registry: only the request ID and the
// decision are the caller's.
func bindRequestOf(e leadregistry.Entry, parent *assignment.LaunchID, req BoundStart) homeclient.BindRequest {
	a := e.Assignment
	return homeclient.BindRequest{
		RequestID: req.RequestID, Key: a.Head.Key, Head: a.Head, PublicDigest: a.PublicDigest,
		Role: e.Role.String(), Parent: parent, Decision: slices.Clone(req.Decision),
		ProfileDigest: e.Requested.Digest(),
	}
}

// bindRefused returns the home's refusal. For a record that came back past its
// window the home client wrote the launch-begin and the outcome expired-unsent;
// nothing is written again, and the role is shown stopped when the registry
// holds that launch with both entries bound.
func (c *Controller) bindRefused(e leadregistry.Entry, err error) (leadregistry.Entry, error) {
	out := fmt.Errorf("leadlifecycle: the home did not bind %s: %w", e.Role, err)
	if !errors.Is(err, homeclient.ErrExpiredUnsent) {
		return e, out
	}
	out = fmt.Errorf("%w: %w", ErrStartFailed, out)
	cur, gerr := c.reg.Get(e.Role)
	if gerr != nil {
		return e, errors.Join(out, gerr)
	}
	in := cur.Intent
	if in == nil || in.Outcome != leadregistry.OutcomeExpiredUnsent || (e.Intent != nil && in.Epoch == e.Intent.Epoch && in.ID == e.Intent.ID) {
		return cur, out
	}
	return c.showUnsent(cur, assignment.LaunchID{Epoch: in.Epoch, Intent: in.ID}, "launch-expired",
		"the home's record came back after its start window", out)
}

// startRecord runs steps 5 to 9 with the record in hand.
func (c *Controller) startRecord(ctx context.Context, e leadregistry.Entry, req BoundStart, v launchrec.Verified) (leadregistry.Entry, error) {
	role := e.Role
	var recheck error
	if req.AfterBind != nil {
		recheck = req.AfterBind(ctx)
	}
	// The desired state is recorded before the launch intent of a start that
	// goes on, as every intent is recorded before its action; a start that
	// the recheck stopped records only its launch and its outcome.
	wasDesired := e.Desired
	if recheck == nil && e.Desired != leadregistry.DesiredRunning {
		if _, err := c.reg.SetDesired(role, leadregistry.DesiredRunning); err != nil {
			return e, err
		}
	}
	if _, err := c.reg.BeginLaunchBound(role, v.Line); err != nil {
		err = fmt.Errorf("leadlifecycle: the registry refused the launch record: %w", err)
		if recheck != nil {
			return e, errors.Join(fmt.Errorf("%w: after the bind: %w", ErrRecheck, recheck), err)
		}
		return c.refuseLaunch(e, wasDesired, err)
	}
	cur, err := c.reg.Get(role)
	if err != nil {
		return e, err
	}
	launch := v.LaunchID
	if recheck != nil {
		out := fmt.Errorf("%w: %w: after the bind: %w", ErrStartFailed, ErrRecheck, recheck)
		return c.abandon(cur, launch, leadregistry.OutcomeAbandoned, recheckReason(recheck), "recheck-failed",
			"the recheck after the bind refused the start", out)
	}
	if err := sameHolder(req.Holder, v); err != nil {
		return c.abandon(cur, launch, leadregistry.OutcomeAbandoned, "", "holder-mismatch",
			"the record names another holder than the start", fmt.Errorf("%w: %w", ErrStartFailed, err))
	}
	if err := c.home.StillValid(v); err != nil {
		outcome, code, detail := leadregistry.OutcomeAbandoned, "session-replaced", "the home's session changed since the bind"
		if errors.Is(err, homeclient.ErrExpired) {
			outcome, code, detail = leadregistry.OutcomeExpiredUnsent, "launch-expired", "the record's start window is over"
		}
		return c.abandon(cur, launch, outcome, "", code, detail, fmt.Errorf("%w: %w", ErrStartFailed, err))
	}
	return c.admitStart(ctx, cur, req, v)
}

// recheckReason is the outcome reason a failed recheck names: one of the three
// of a desk start, or none.
func recheckReason(err error) leadregistry.OutcomeReason {
	var r leadregistry.OutcomeReason
	var f RecheckFailure
	var p *RecheckFailure
	switch {
	case errors.As(err, &f):
		r = f.Reason
	case errors.As(err, &p) && p != nil:
		r = p.Reason
	}
	switch r {
	case leadregistry.OutcomeReasonDeskLocked, leadregistry.OutcomeReasonWindowClosed, leadregistry.OutcomeReasonLaunchChanged:
		return r
	}
	return ""
}

// abandon records the outcome of a launch whose holder was never requested and
// shows the role stopped with that proof.
func (c *Controller) abandon(e leadregistry.Entry, launch assignment.LaunchID, outcome leadregistry.Outcome, reason leadregistry.OutcomeReason, code, detail string, out error) (leadregistry.Entry, error) {
	next, err := c.reg.RecordOutcomeWith(e.Role, launch.Intent, launch.Epoch, outcome, leadregistry.UnitEvidence{}, leadregistry.OutcomeOptions{Reason: reason})
	if err != nil {
		return e, errors.Join(out, err)
	}
	return c.showUnsent(next, launch, code, detail, out)
}

// showUnsent shows the role stopped with the proof that no unit of the launch
// was requested: both of its dispatch entries are bound. An entry in any other
// stage leaves the role unknown.
func (c *Controller) showUnsent(e leadregistry.Entry, launch assignment.LaunchID, code, detail string, out error) (leadregistry.Entry, error) {
	entries, err := c.reg.Dispatches(e.Role)
	if err != nil {
		return e, errors.Join(out, fmt.Errorf("leadlifecycle: %w", err))
	}
	bound := 0
	for _, d := range entries {
		if d.Launch == launch && d.Stage == leadregistry.StageBound {
			bound++
		}
	}
	if bound != 2 {
		next, serr := c.setUnknown(e, code+"-unproven", detail+"; the dispatch index does not show both units of the launch unrequested")
		if serr != nil {
			return next, errors.Join(out, serr)
		}
		return next, out
	}
	next, err := c.setProven(e, leadregistry.StateStopped, code,
		fmt.Sprintf("launch epoch %d intent %s: %s", launch.Epoch, launch.Intent, detail),
		fmt.Sprintf("launch epoch %d intent %s requested no unit: both of its dispatch entries are bound, never asked of the launcher", launch.Epoch, launch.Intent))
	if err != nil {
		return next, errors.Join(out, err)
	}
	return next, out
}

// boundRun is one crossing of the admission boundary: the launch the inner
// boundary starts and what came of it.
type boundRun struct {
	role    leadrole.Role
	v       launchrec.Verified
	entered bool
	entry   leadregistry.Entry
	err     error
}

type boundRunKey struct{}

// spellLaunch is the intent epoch of a managed launch: "<role epoch>/<intent>".
func spellLaunch(l assignment.LaunchID) string {
	return strconv.FormatUint(l.Epoch, 10) + "/" + l.Intent
}

// admitStart crosses the admission boundary (step 9); the inner boundary does
// the rest.
func (c *Controller) admitStart(ctx context.Context, e leadregistry.Entry, req BoundStart, v launchrec.Verified) (leadregistry.Entry, error) {
	launch := v.LaunchID
	epoch := spellLaunch(launch)
	areq := admission.Request{
		Expected: v.Head, Holder: req.Holder, PublicDigest: v.PublicDigest,
		Session: homeclient.SessionText(homeclient.RecordSession(v)),
		Routes:  []string{homeclient.RouteHome}, Authority: v.Holder.Authority, Epoch: epoch, Launch: launch,
	}
	run := &boundRun{role: e.Role, v: v}
	actx := admission.WithRequest(ctx, areq)
	actx = homeclient.WithTarget(actx, homeclient.TargetOf(v))
	actx = context.WithValue(actx, boundRunKey{}, run)
	in := dispatch.Intent{
		Authority: areq.Authority, Project: e.Role.Project(), Command: boundCommand, ID: req.RequestID,
		Attempt: launch.Intent, Epoch: epoch, Action: boundAction, Kind: boundKind,
	}
	_, detail, err := c.boundary.Start(actx, in)
	if !run.entered {
		out := fmt.Errorf("%w: %w: %s", ErrStartFailed, ErrAdmission, detail)
		if err != nil {
			out = fmt.Errorf("%w: %w", out, err)
		}
		return c.abandon(e, launch, leadregistry.OutcomeAbandoned, "", "admission-refused", clip(detail, 200), out)
	}
	return run.entry, run.err
}

// launchBoundary is the inner boundary of a managed launch: it runs only after
// the admission boundary admitted the start, and it is where the holder unit is
// requested and started. The launch comes from the context of the crossing.
type launchBoundary struct{ c *Controller }

var _ dispatch.Boundary = launchBoundary{}

// Start implements dispatch.Boundary.
func (b launchBoundary) Start(ctx context.Context, in dispatch.Intent) (dispatch.StartStatus, string, error) {
	run, ok := ctx.Value(boundRunKey{}).(*boundRun)
	if !ok || run == nil || run.entered || in.Kind != boundKind || in.Attempt != run.v.LaunchIntent {
		return dispatch.StartDenied, "no launch of a bound start in the context", nil
	}
	run.entered = true
	status := b.c.startHolder(ctx, run)
	return status, "", nil
}

// startHolder is step 10: the requested stage, synced, then one start of the
// holder unit.
func (c *Controller) startHolder(ctx context.Context, run *boundRun) dispatch.StartStatus {
	role, v := run.role, run.v
	ent, err := c.reg.RecordDispatch(role, v.LaunchID, unitid.Holder, leadregistry.DispatchChange{Stage: leadregistry.StageRequested})
	if err != nil {
		out := fmt.Errorf("%w: the holder's requested stage was not written: %w", ErrStartFailed, err)
		e, gerr := c.reg.Get(role)
		if gerr != nil {
			run.entry, run.err = e, errors.Join(out, gerr)
			return dispatch.StartDenied
		}
		run.entry, run.err = c.abandon(e, v.LaunchID, leadregistry.OutcomeAbandoned, leadregistry.OutcomeReasonNeverSent,
			"launch-not-requested", "the holder's requested stage was not written", out)
		return dispatch.StartDenied
	}
	h, err := c.launch.Launch(v.Line)
	if err != nil {
		return c.startRefused(ctx, run, ent, err)
	}
	st, err := h.Start(ctx, leadunit.Spec{Unit: v.HolderUnit})
	switch {
	case err == nil:
		return c.startObserved(ctx, run, h, ent, st)
	case errors.Is(err, ErrHolderPreflight):
		run.entry, run.err = c.launchUnknown(role, "holder-preflight-refused",
			"the holder reported a preflight refusal; close the launch to prove it stopped", nil)
		run.err = errors.Join(run.err, ErrHolderPreflight)
		return dispatch.StartUnknown
	case errors.Is(err, leadunit.ErrReplyLost):
		// Unknown is stored before the reply: nothing is called again.
		run.entry, run.err = c.launchUnknown(role, "launch-reply-lost",
			"the start reply was lost; the holder may still start, and the stop resolves it by fence", err)
		return dispatch.StartUnknown
	default:
		return c.startRefused(ctx, run, ent, err)
	}
}

// startObserved observes a holder the launcher said it started, writes the
// observed stage and the outcome launched.
func (c *Controller) startObserved(ctx context.Context, run *boundRun, h LaunchUnits, ent leadregistry.DispatchEntry, st leadunit.State) dispatch.StartStatus {
	role, v := run.role, run.v
	if !st.Loaded || st.Unit != ent.Name {
		run.entry, run.err = c.launchUnknown(role, "launch-state-mismatch", "the start answer is not a loaded state of the holder", nil)
		return dispatch.StartUnknown
	}
	obs, err := retry(settleCtx(ctx), c, func(ctx context.Context) (leadunit.State, error) { return h.Observe(ctx, ent.Name) })
	if err != nil {
		run.entry, run.err = c.launchUnknown(role, "launch-observe-failed", "the holder could not be observed: "+words(err), err)
		return dispatch.StartUnknown
	}
	if !obs.Loaded || checkLoaded(obs, ent, false) != nil || obs.InvocationID == "" || (obs.ControlGroup == "" && obs.ControlGroupID == "") {
		run.entry, run.err = c.launchUnknown(role, "launch-state-mismatch", "the observation is not a loaded holder with an invocation and a control group", nil)
		return dispatch.StartUnknown
	}
	if _, err := c.reg.RecordDispatch(role, v.LaunchID, unitid.Holder, leadregistry.DispatchChange{
		Stage: leadregistry.StageObserved, InvocationID: obs.InvocationID, ControlGroupPath: obs.ControlGroup, ControlGroupID: obs.ControlGroupID,
	}); err != nil {
		e, _ := c.reg.Get(role)
		run.entry, run.err = e, fmt.Errorf("%w: the observation of the holder was not written: %w", ErrLaunchUncertain, err)
		return dispatch.StartUnknown
	}
	boot := obs.BootID
	if boot == "" {
		boot = v.BootID
	}
	e, err := c.reg.RecordOutcomeWith(role, v.LaunchIntent, v.RoleEpoch, leadregistry.OutcomeLaunched, leadregistry.UnitEvidence{
		InvocationID: obs.InvocationID, ControlGroupPath: obs.ControlGroup, ControlGroupID: obs.ControlGroupID, BootID: boot,
	}, leadregistry.OutcomeOptions{})
	if err != nil {
		cur, _ := c.reg.Get(role)
		run.entry, run.err = cur, fmt.Errorf("%w: the outcome launched was not written: %w", ErrLaunchUncertain, err)
		return dispatch.StartUnknown
	}
	run.entry = e
	return dispatch.StartAcknowledged
}

// startRefused asks the launcher's consumed record of a holder whose start was
// refused. A name that was never consumed, or closed refused, is the entry
// refused; consumed and never sent is never-sent (a name the launcher closed
// never-sent is never sent, so a reply of sent and never-sent contradicts the
// launcher's own ledger and proves nothing); either way the outcome is failed
// and the role stopped. Anything else is uncertain.
func (c *Controller) startRefused(ctx context.Context, run *boundRun, ent leadregistry.DispatchEntry, cause error) dispatch.StartStatus {
	role, v := run.role, run.v
	type answer struct {
		consumed, sent bool
		closed         string
	}
	a, err := retry(settleCtx(ctx), c, func(ctx context.Context) (answer, error) {
		consumed, sent, closed, err := c.launch.Consumed(ctx, ent.Name)
		return answer{consumed, sent, closed}, err
	})
	var stage leadregistry.DispatchStage
	var how string
	switch {
	case err != nil:
		run.entry, run.err = c.launchUnknown(role, "launch-unproven", "the start was refused and the launcher was not asked what it consumed: "+words(err), cause)
		return dispatch.StartUnknown
	case a.closed == "refused" || (a.closed == "" && !a.consumed):
		stage, how = leadregistry.StageRefused, "the launcher refused the start before it consumed the name"
	case a.consumed && !a.sent && (a.closed == "never-sent" || a.closed == ""):
		stage, how = leadregistry.StageNeverSent, "the launcher consumed the name and never sent its start"
	default:
		run.entry, run.err = c.launchUnknown(role, "launch-unproven",
			fmt.Sprintf("the start was refused but the launcher's record of the name is consumed %t, sent %t, closed %q", a.consumed, a.sent, a.closed), cause)
		return dispatch.StartUnknown
	}
	out := fmt.Errorf("%w: %s: %w", ErrStartFailed, how, sealed(cause))
	if _, err := c.reg.RecordDispatch(role, v.LaunchID, unitid.Holder, leadregistry.DispatchChange{Stage: stage}); err != nil {
		e, _ := c.reg.Get(role)
		run.entry, run.err = e, errors.Join(out, err)
		return dispatch.StartDenied
	}
	e, err := c.reg.RecordOutcomeWith(role, v.LaunchIntent, v.RoleEpoch, leadregistry.OutcomeFailed, leadregistry.UnitEvidence{BootID: v.BootID}, leadregistry.OutcomeOptions{})
	if err != nil {
		run.entry, run.err = e, errors.Join(out, err)
		return dispatch.StartDenied
	}
	e, err = c.setProven(e, leadregistry.StateStopped, "launch-failed",
		fmt.Sprintf("launch epoch %d intent %s: %s", v.RoleEpoch, v.LaunchIntent, how),
		fmt.Sprintf("launch epoch %d intent %s started no unit: %s (%s closed %s), and the workload was never asked of the launcher",
			v.RoleEpoch, v.LaunchIntent, how, ent.Name, stage))
	if err != nil {
		run.entry, run.err = e, errors.Join(out, err)
		return dispatch.StartDenied
	}
	run.entry, run.err = e, out
	return dispatch.StartDenied
}

// launchUnknown leaves the launch pending and its holder requested, and shows
// the role unknown: the stop resolves it through the dispatch index.
func (c *Controller) launchUnknown(role leadrole.Role, code, detail string, cause error) (leadregistry.Entry, error) {
	out := fmt.Errorf("%w: %s", ErrLaunchUncertain, detail)
	if cause != nil {
		out = fmt.Errorf("%w: %s: %w", ErrLaunchUncertain, detail, sealed(cause))
	}
	e, err := c.reg.Get(role)
	if err == nil {
		e, err = c.setUnknown(e, code, detail)
	}
	if err != nil {
		return e, errors.Join(out, err)
	}
	return e, out
}
