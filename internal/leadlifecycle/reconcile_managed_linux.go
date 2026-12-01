package leadlifecycle

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"ataniq/internal/leadregistry"
	"ataniq/internal/leadrole"
	"ataniq/internal/leadunit"
)

// The managed reconcile (N2 5.3 and 5.4): for a managed registry (version 3) it
// reports and does nothing else. For each role it makes one line of the report;
// a role that holds an open entry of the dispatch index lists each name, its
// stage and what an inspection through the entry's own launcher handle shows:
// not loaded, loaded and matching what the entry recorded, or unbound.
//
// It never signals, fences, observes or starts, asks the launcher no
// consumed question, writes nothing to the registry (so its revision is
// unchanged), acknowledges no cut of the journal and reads no unit
// description: what is open is for an explicit Stop to close, and the launcher
// keeps refusing a start while it is. A launcher that does not answer gives
// ActionUnavailable for the role. A unit that no entry names is not looked for
// (the launcher has no operation that lists the instance's units), so it is
// neither found nor reported here; it gets no signal in any case.

// Reasons of a managed report line.
const (
	reasonNoOpenDispatch = "no-open-dispatch"
	reasonOpenDispatch   = "open-dispatch"
	reasonLauncherAway   = "launcher-unavailable"
)

// reconcileManaged is Reconcile for a managed registry.
func (c *Controller) reconcileManaged(ctx context.Context) (Report, error) {
	entries, err := c.reg.List()
	if err != nil {
		return Report{}, err
	}
	var rep Report
	for _, e := range entries {
		rr, err := c.reconcileManagedRole(ctx, e.Role)
		rep.Roles = append(rep.Roles, rr)
		if err != nil {
			return rep, err
		}
	}
	return rep, nil
}

// reconcileManagedRole reports one role under its lock.
func (c *Controller) reconcileManagedRole(ctx context.Context, role leadrole.Role) (RoleReport, error) {
	rr := RoleReport{Role: role, Kind: role.Kind(), Feature: role.Feature(), Parent: role.Parent(), Action: ActionUnchanged}
	unlock, err := c.lock(ctx, role)
	if err != nil {
		return rr, err
	}
	defer unlock()
	e, err := c.reg.Get(role)
	if err != nil {
		return rr, err
	}
	rr.Manager, rr.Epoch, rr.Before, rr.After = e.Manager, e.Epoch, e.Shown.State, e.Shown.State
	if e.Manager != leadregistry.ManagerAtaniq {
		rr.Action, rr.Reason, rr.Detail = ActionNotManaged, "not-managed", "the role is run by "+string(e.Manager)+" and was not touched"
		return rr, nil
	}
	all, err := c.reg.Dispatches(role)
	if err != nil {
		return rr, fmt.Errorf("leadlifecycle: reconcile %s: %w", role, err)
	}
	var lines []string
	unbound, away := false, false
	for _, ent := range all {
		if !ent.Open() {
			continue
		}
		line, kind, err := c.lookAt(ctx, ent)
		if err != nil {
			return rr, err
		}
		unbound = unbound || kind == lookUnbound
		away = away || kind == lookAway
		lines = append(lines, line)
	}
	switch {
	case len(lines) == 0:
		rr.Reason, rr.Detail = reasonNoOpenDispatch, "the role holds no open entry of the dispatch index"
	case away:
		rr.Action, rr.Reason = ActionUnavailable, reasonLauncherAway
	case unbound:
		rr.Reason = codeUnbound
	default:
		rr.Reason = reasonOpenDispatch
	}
	if len(lines) > 0 {
		rr.Detail = strings.Join(lines, "; ")
	}
	return rr, nil
}

// What an inspection of one open entry showed.
type lookKind int

const (
	lookGone lookKind = iota
	lookMatches
	lookUnbound
	lookAway
)

// lookAt inspects one open entry through its own handle, once, and says what
// it shows. Only the context's end is an error.
func (c *Controller) lookAt(ctx context.Context, ent leadregistry.DispatchEntry) (string, lookKind, error) {
	head := fmt.Sprintf("%s (epoch %d %s, %s)", ent.Name, ent.Launch.Epoch, ent.Purpose, ent.Stage)
	h, err := c.launch.Launch(ent.Binding)
	if err != nil {
		return head + ": the launch record cannot be bound: " + err.Error(), lookAway, nil
	}
	st, err := h.Inspect(ctx, ent.Name)
	switch {
	case err != nil && ctx.Err() != nil:
		return "", lookAway, err
	case err != nil && refused(err):
		return head + ": unbound: " + err.Error(), lookUnbound, nil
	case err != nil && errors.Is(err, leadunit.ErrUnavailable):
		return head + ": the launcher did not answer: " + err.Error(), lookAway, nil
	case err != nil:
		return head + ": the inspection failed: " + err.Error(), lookAway, nil
	case !st.Loaded:
		return head + ": not loaded", lookGone, nil
	}
	if ent.Stage == leadregistry.StageObserved {
		if err := checkLoaded(st, ent, true); err != nil {
			return head + ": unbound: " + err.Error(), lookUnbound, nil
		}
		return fmt.Sprintf("%s: loaded and matches the recorded invocation %s", head, ent.InvocationID), lookMatches, nil
	}
	if err := checkLoaded(st, ent, false); err != nil {
		return head + ": unbound: " + err.Error(), lookUnbound, nil
	}
	return fmt.Sprintf("%s: loaded under invocation %s, none recorded yet", head, st.InvocationID), lookMatches, nil
}
