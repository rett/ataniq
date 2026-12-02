package leadlifecycle

import (
	"context"
	"errors"
	"fmt"

	"ataniq/internal/assignment"
	"ataniq/internal/leadregistry"
	"ataniq/internal/leadrole"
	"ataniq/internal/leadunit"
	"ataniq/internal/unitid"
)

// Named errors of the workload's start. Test with errors.Is.
var (
	// ErrNotLaunched means the role's current launch did not end launched:
	// the holder was not started and observed by the bound start.
	ErrNotLaunched = errors.New("leadlifecycle: the launch did not end launched")
	// ErrHolderNotObserved means the launch's holder entry is not observed.
	ErrHolderNotObserved = errors.New("leadlifecycle: the launch's holder is not observed")
	// ErrWorkloadNotBound means the launch's workload entry is not bound: it
	// was asked of the launcher already, so it is never asked again.
	ErrWorkloadNotBound = errors.New("leadlifecycle: the launch's workload was asked of the launcher already")
)

// StartWorkload starts the workload unit of a role's current launch, once
// (N7 section 7, D3 and D4), and returns the registry's entry afterwards. A
// scratch registry is refused with ErrCrossMode before anything is read.
// Under the role's lock, in this order:
//
//  1. Before any write or launcher call: the role's current intent is the
//     launch (ErrLaunchMismatch), its outcome is launched (ErrNotLaunched), the
//     launch's holder entry is observed (ErrHolderNotObserved) and its
//     workload entry is bound (ErrWorkloadNotBound). A second call for one
//     launch is refused here, so the start is sent at most once.
//  2. The workload's entry is written requested (synced), then the launcher is
//     asked once to start the workload unit through the handle of the
//     launch's own record line, never again for this launch.
//  3. A loaded workload is observed and its entry written observed with the
//     invocation and the control group. A state that is not the workload's, or
//     an observation that fails or does not match, leaves the entry requested
//     and the role unknown, ErrLaunchUncertain.
//  4. A lost reply leaves the entry requested and the role unknown,
//     ErrLaunchUncertain. Nothing is called again.
//  5. A refusal asks the launcher's consumed record of the name, as the
//     holder's refused start does: never consumed or closed refused is the
//     entry refused, consumed and never sent never-sent, and the error wraps
//     ErrStartFailed and the launcher's error (with %w, so that the caller can
//     read the launcher's code); anything else is uncertain.
//
// It writes no outcome: the launch's outcome is launched already, and the
// caller closes the launch after a failure (CloseLaunch). It never asks the
// home, never calls Admit and never reads a secret. The registry's writes carry
// stage names and fixed words only, never a launcher's text.
func (c *Controller) StartWorkload(ctx context.Context, role leadrole.Role, launch assignment.LaunchID) (leadregistry.Entry, error) {
	if !c.managed {
		return leadregistry.Entry{}, fmt.Errorf("%w: the workload's start is the managed registry's", ErrCrossMode)
	}
	unlock, err := c.lock(ctx, role)
	if err != nil {
		return leadregistry.Entry{}, err
	}
	defer unlock()
	e, wl, err := c.workloadPreChecks(role, launch)
	if err != nil {
		return e, err
	}
	ent, err := c.reg.RecordDispatch(role, launch, unitid.Workload, leadregistry.DispatchChange{Stage: leadregistry.StageRequested})
	if err != nil {
		return e, fmt.Errorf("leadlifecycle: the workload's requested stage was not written: %w", err)
	}
	h, err := c.launch.Launch(wl.Binding)
	if err != nil {
		return c.workloadRefused(ctx, role, ent, err)
	}
	st, err := h.Start(ctx, leadunit.Spec{Unit: ent.Name})
	switch {
	case err == nil:
		return c.workloadObserved(ctx, role, h, ent, st)
	case errors.Is(err, leadunit.ErrReplyLost):
		return c.launchUnknown(role, "launch-reply-lost",
			"the workload's start reply was lost; it may still start, and the stop resolves it by fence", err)
	default:
		return c.workloadRefused(ctx, role, ent, err)
	}
}

// workloadPreChecks are the checks of step 1. It returns the role's entry and
// the launch's workload entry.
func (c *Controller) workloadPreChecks(role leadrole.Role, launch assignment.LaunchID) (leadregistry.Entry, leadregistry.DispatchEntry, error) {
	e, err := c.reg.Get(role)
	if err != nil {
		return e, leadregistry.DispatchEntry{}, fmt.Errorf("%w: %w", ErrLaunchMismatch, err)
	}
	in := e.Intent
	if in == nil || launch.Intent == "" || in.Epoch != launch.Epoch || in.ID != launch.Intent {
		return e, leadregistry.DispatchEntry{}, fmt.Errorf("%w: %s, launch %d/%s", ErrLaunchMismatch, role, launch.Epoch, launch.Intent)
	}
	if in.Outcome != leadregistry.OutcomeLaunched {
		return e, leadregistry.DispatchEntry{}, fmt.Errorf("%w: the outcome is %q", ErrNotLaunched, in.Outcome)
	}
	holder, wl, err := c.launchEntries(role, launch)
	if err != nil {
		return e, wl, err
	}
	if holder.Stage != leadregistry.StageObserved {
		return e, wl, fmt.Errorf("%w: it is %s", ErrHolderNotObserved, holder.Stage)
	}
	if wl.Stage != leadregistry.StageBound {
		return e, wl, fmt.Errorf("%w: it is %s", ErrWorkloadNotBound, wl.Stage)
	}
	return e, wl, nil
}

// readDispatches is the read of a role's dispatch entries that launchEntries
// makes. Only this package's tests replace it, to show an index that lacks an
// entry of a launch: the registry indexes both entries of a launch with its
// launch-begin and no call removes one, so a real registry cannot be brought to
// hold such an index.
var readDispatches = (*leadregistry.Registry).Dispatches

// launchEntries returns the holder's and the workload's dispatch entries of
// one launch of the role.
func (c *Controller) launchEntries(role leadrole.Role, launch assignment.LaunchID) (holder, workload leadregistry.DispatchEntry, err error) {
	all, err := readDispatches(c.reg, role)
	if err != nil {
		return holder, workload, fmt.Errorf("leadlifecycle: %w", err)
	}
	var found int
	for _, d := range all {
		if d.Launch != launch {
			continue
		}
		switch d.Purpose {
		case unitid.Holder:
			holder, found = d, found|1
		case unitid.Workload:
			workload, found = d, found|2
		}
	}
	if found != 3 {
		return holder, workload, fmt.Errorf("%w: the dispatch index does not hold both entries of launch %d/%s", ErrLaunchMismatch, launch.Epoch, launch.Intent)
	}
	return holder, workload, nil
}

// workloadObserved observes a workload the launcher said it started and
// writes the observed stage.
func (c *Controller) workloadObserved(ctx context.Context, role leadrole.Role, h LaunchUnits, ent leadregistry.DispatchEntry, st leadunit.State) (leadregistry.Entry, error) {
	if !st.Loaded || st.Unit != ent.Name {
		return c.launchUnknown(role, "launch-state-mismatch", "the start answer is not a loaded state of the workload", nil)
	}
	obs, err := retry(settleCtx(ctx), c, func(ctx context.Context) (leadunit.State, error) { return h.Observe(ctx, ent.Name) })
	if err != nil {
		return c.launchUnknown(role, "launch-observe-failed", "the workload could not be observed: "+words(err), err)
	}
	if !obs.Loaded || checkLoaded(obs, ent, false) != nil || obs.InvocationID == "" || (obs.ControlGroup == "" && obs.ControlGroupID == "") {
		return c.launchUnknown(role, "launch-state-mismatch", "the observation is not a loaded workload with an invocation and a control group", nil)
	}
	if _, err := c.reg.RecordDispatch(role, ent.Launch, unitid.Workload, leadregistry.DispatchChange{
		Stage: leadregistry.StageObserved, InvocationID: obs.InvocationID, ControlGroupPath: obs.ControlGroup, ControlGroupID: obs.ControlGroupID,
	}); err != nil {
		e, _ := c.reg.Get(role)
		return e, fmt.Errorf("%w: the observation of the workload was not written: %w", ErrLaunchUncertain, err)
	}
	return c.reg.Get(role)
}

// workloadRefused asks the launcher's consumed record of a workload whose
// start was refused, as startRefused does for the holder. The launcher's
// error is wrapped as it is, so its code stays readable; it is never written.
func (c *Controller) workloadRefused(ctx context.Context, role leadrole.Role, ent leadregistry.DispatchEntry, cause error) (leadregistry.Entry, error) {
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
		return c.launchUnknown(role, "launch-unproven", "the workload's start was refused and the launcher was not asked what it consumed: "+words(err), cause)
	case a.closed == "refused" || (a.closed == "" && !a.consumed):
		stage, how = leadregistry.StageRefused, "the launcher refused the workload's start"
	case a.consumed && !a.sent && (a.closed == "never-sent" || a.closed == ""):
		stage, how = leadregistry.StageNeverSent, "the launcher never sent the workload's start"
	default:
		return c.launchUnknown(role, "launch-unproven",
			fmt.Sprintf("the workload's start was refused but the launcher's record of the name is consumed %t, sent %t, closed %q", a.consumed, a.sent, clip(a.closed, 32)), cause)
	}
	out := fmt.Errorf("%w: %s: %w", ErrStartFailed, how, cause)
	if _, err := c.reg.RecordDispatch(role, ent.Launch, unitid.Workload, leadregistry.DispatchChange{Stage: stage}); err != nil {
		e, _ := c.reg.Get(role)
		return e, errors.Join(out, err)
	}
	e, err := c.reg.Get(role)
	if err != nil {
		return e, errors.Join(out, err)
	}
	return e, out
}
