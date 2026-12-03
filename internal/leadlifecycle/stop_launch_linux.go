package leadlifecycle

import (
	"context"
	"errors"
	"fmt"

	"ataniq/internal/assignment"
	"ataniq/internal/leadregistry"
	"ataniq/internal/leadrole"
)

// ErrLaunchMismatch means StopLaunch named a launch that is not the role's
// current one (another epoch, another intent, an older launch, or a role that
// was never launched). Nothing was written and the launcher was not asked.
var ErrLaunchMismatch = errors.New("leadlifecycle: the launch is not the role's current launch")

// StopLaunch stops a role of a managed registry named at its full launch ID,
// its role epoch and its launch intent, and returns the registry's entry
// afterwards. A scratch registry is refused with ErrCrossMode before anything
// is read. Under the role's lock the launch is compared with the registry's
// record only: the role's current intent must exist and its epoch and intent
// must both be the launch's, or the error wraps ErrLaunchMismatch and nothing
// is written or asked. Then it is exactly Stop's sequence for the role (for a
// lead, its coordinators first and the second listing after), a pending launch
// included, which the dispatch index closes.
//
// It needs no snapshot: it never asks the home, the live source or the
// admission boundary, and never calls Admit (N1 2.4, J-M4), so a home that is
// down or a live source that refuses does not keep a role from being stopped.
func (c *Controller) StopLaunch(ctx context.Context, role leadrole.Role, launch assignment.LaunchID) (leadregistry.Entry, error) {
	e, _, err := c.StopLaunchEffect(ctx, role, launch)
	return e, err
}

// StopLaunchEffect also reports a proved transition to rest, judged while
// holding the role lock. A repeated stop cannot extend a control window.
func (c *Controller) StopLaunchEffect(ctx context.Context, role leadrole.Role, launch assignment.LaunchID) (leadregistry.Entry, bool, error) {
	if !c.managed {
		return leadregistry.Entry{}, false, fmt.Errorf("%w: a stop by launch ID is the managed registry's", ErrCrossMode)
	}
	unlock, err := c.lock(ctx, role)
	if err != nil {
		return leadregistry.Entry{}, false, err
	}
	defer unlock()
	e, err := c.reg.Get(role)
	if err != nil {
		return e, false, fmt.Errorf("%w: %w", ErrLaunchMismatch, err)
	}
	if in := e.Intent; in == nil || launch.Intent == "" || in.Epoch != launch.Epoch || in.ID != launch.Intent {
		return e, false, fmt.Errorf("%w: %s, launch %d/%s", ErrLaunchMismatch, role, launch.Epoch, launch.Intent)
	}
	before := e.Shown.State
	e, err = c.stopLocked(ctx, role)
	return e, err == nil && !restingState(before) && restingState(e.Shown.State), err
}
