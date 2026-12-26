package leadlifecycle

import (
	"context"
	"errors"
	"fmt"

	"ataniq/internal/assignment"
	"ataniq/internal/leadregistry"
	"ataniq/internal/leadrole"
	"ataniq/internal/leadunit"
)

// ErrUnitDiffers means the launcher answered and a unit of the launch is not
// the one the registry recorded: it is gone, it runs under another invocation,
// or its control group is another one.
var ErrUnitDiffers = errors.New("leadlifecycle: a unit of the launch is not the recorded one")

// RecordedUnits reports whether both units of the launch, the holder and the
// workload, are loaded now exactly as the dispatch index recorded them when
// they were first observed: the same name, invocation and control group. Each
// unit is inspected once, through the handle of its own launch record. The
// answer is nil only when both are.
//
// An error that wraps [ErrUnitDiffers] is an answer: a unit is not as
// recorded, or the index holds no observed entry for it. Any other error means
// that the question was not answered (the launcher is away, the context
// ended). RecordedUnits writes nothing, tries nothing twice and does not take
// the role's lock, so the answer describes the moment of the inspections only.
// A scratch registry is refused with [ErrCrossMode].
func (c *Controller) RecordedUnits(ctx context.Context, role leadrole.Role, launch assignment.LaunchID) error {
	if !c.managed {
		return fmt.Errorf("%w: the recorded units of a launch are the managed registry's", ErrCrossMode)
	}
	holder, workload, err := c.launchEntries(role, launch)
	if errors.Is(err, ErrLaunchMismatch) {
		return fmt.Errorf("%w: %w", ErrUnitDiffers, err)
	}
	if err != nil {
		return err
	}
	for _, ent := range []leadregistry.DispatchEntry{holder, workload} {
		if err := c.asRecorded(ctx, ent); err != nil {
			return err
		}
	}
	return nil
}

// asRecorded inspects the unit of one entry once and compares it with what the
// entry recorded.
func (c *Controller) asRecorded(ctx context.Context, ent leadregistry.DispatchEntry) error {
	if ent.Stage != leadregistry.StageObserved || ent.InvocationID == "" || ent.ControlGroupPath == "" {
		return fmt.Errorf("%w: the %s has no observation on record", ErrUnitDiffers, ent.Purpose)
	}
	h, err := c.launch.Launch(ent.Binding)
	if err != nil {
		return fmt.Errorf("leadlifecycle: the launch record of the %s cannot be bound: %w", ent.Purpose, err)
	}
	st, err := h.Inspect(ctx, ent.Name)
	switch {
	case err != nil && (refused(err) || errors.Is(err, leadunit.ErrNotLoaded)):
		return fmt.Errorf("%w: the %s: %w", ErrUnitDiffers, ent.Purpose, err)
	case err != nil:
		return fmt.Errorf("leadlifecycle: the inspection of the %s: %w", ent.Purpose, err)
	case !st.Loaded:
		return fmt.Errorf("%w: the %s is not loaded", ErrUnitDiffers, ent.Purpose)
	}
	if err := checkLoaded(st, ent, true); err != nil {
		return fmt.Errorf("%w: the %s: %w", ErrUnitDiffers, ent.Purpose, err)
	}
	// checkLoaded passes over a control group identity that one side does not
	// have, which is right for a stop: a stop must not be refused for it. Here
	// a pass leaves the unit running, so the path must be equal too, and an
	// identity on record must be shown.
	if st.ControlGroup != ent.ControlGroupPath || (ent.ControlGroupID != "" && st.ControlGroupID != ent.ControlGroupID) {
		return fmt.Errorf("%w: the %s: %w", ErrUnitDiffers, ent.Purpose, leadunit.ErrControlGroupMismatch)
	}
	return nil
}

// WithRole runs f while it holds the role's lock, which every start, stop,
// close and reconcile of the role takes: none of them runs during f. f must be
// short and must not call the controller for the same role. The error is f's,
// or the context's when it ended before the lock was free; f did not run then.
func (c *Controller) WithRole(ctx context.Context, role leadrole.Role, f func() error) error {
	unlock, err := c.lock(ctx, role)
	if err != nil {
		return err
	}
	defer unlock()
	return f()
}
