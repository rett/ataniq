package leadlifecycle

import (
	"context"
	"errors"
	"fmt"

	"ataniq/internal/leadregistry"
	"ataniq/internal/leadunit"
)

// ErrCrossMode means a controller was asked for with options of the other
// mode: a managed registry (version 3) is run through the launcher and a
// scratch registry (version 1 or 2) through a user-scope manager, and nothing
// mixes them. It wraps [leadregistry.ErrCrossMode].
var ErrCrossMode = fmt.Errorf("leadlifecycle: options of the other mode: %w", leadregistry.ErrCrossMode)

// ErrManagedNotBuilt means the operation is not built for a managed registry:
// a managed role is started by [Controller.StartBound] (a binding recorded
// first, then the launcher's start), which itself refuses with it on a
// controller built without a [Home], and Start, StartAt, SettleLaunch,
// MarkStalled and ClearStalled neither start nor settle one. It is returned
// before any registry write and any launcher call.
var ErrManagedNotBuilt = errors.New("leadlifecycle: this operation is not built for a managed registry")

// ErrHolderPreflight means the launched holder reported its final refusal
// before handoff. The role still needs a proven stop of this launch.
var ErrHolderPreflight = errors.New("leadlifecycle: holder refused before handoff")

// LaunchUnits is the daemon's handle on one launch of a managed role: the
// two units of one signed launch record, and nothing else. Every unit call of
// a managed controller goes through it, and a name that is not one of the
// launch's two is refused by the handle ([leadunit.ErrUnbound]) without a
// call. It is exactly the method set of the launcher client's per-launch
// handle (internal/launcher/client.Launch), which the composer adapts with
// [LauncherFuncs]; this package never imports the client.
//
// Start is the managed start, which the bound start of a managed role uses;
// the managed stop and reconcile of this package never call it. Observe
// writes the first sight of a unit once (N2 5.4), Fence takes away the
// condition under which a start request can still run the unit, and Signal
// and Empty are asked with the recorded invocation and control group.
type LaunchUnits interface {
	leadunit.Manager
	leadunit.Fencer
	// Observe asks the launcher to record the first sight of the unit's
	// invocation and control group, written once, and returns the state.
	Observe(ctx context.Context, unit string) (leadunit.State, error)
}

// Launcher is the launcher seam of a managed controller: how it reaches the
// root launcher, which is the only creator and signaller of managed units.
type Launcher interface {
	// Launch binds a handle to the launch of a signed record line, as the
	// registry holds it (the exact line, with its LF). It makes no call to the
	// launcher; it names the launch's two units.
	Launch(binding []byte) (LaunchUnits, error)
	// Consumed asks the launcher whether it consumed a unit name, whether a
	// start was sent for it, and the stage that closed it, or "" while it is
	// open (N1 case C6). It needs no record: any name may be asked.
	Consumed(ctx context.Context, name string) (consumed, sent bool, closed string, err error)
}

// LauncherFuncs is a [Launcher] made of its two functions, so that a composer
// can adapt the launcher client without this package importing it:
//
//	LauncherFuncs{
//		LaunchFunc: func(b []byte) (LaunchUnits, error) { return c.Launch(b) },
//		ConsumedFunc: func(ctx context.Context, n string) (bool, bool, string, error) { ... },
//	}
//
// (with a nil-safe wrapper where the client returns a typed nil with an
// error).
type LauncherFuncs struct {
	LaunchFunc   func(binding []byte) (LaunchUnits, error)
	ConsumedFunc func(ctx context.Context, name string) (consumed, sent bool, closed string, err error)
}

// Launch implements [Launcher].
func (f LauncherFuncs) Launch(binding []byte) (LaunchUnits, error) {
	if f.LaunchFunc == nil {
		return nil, errors.New("leadlifecycle: LauncherFuncs.LaunchFunc is not set")
	}
	return f.LaunchFunc(binding)
}

// Consumed implements [Launcher].
func (f LauncherFuncs) Consumed(ctx context.Context, name string) (consumed, sent bool, closed string, err error) {
	if f.ConsumedFunc == nil {
		return false, false, "", errors.New("leadlifecycle: LauncherFuncs.ConsumedFunc is not set")
	}
	return f.ConsumedFunc(ctx, name)
}

// checkMode refuses the options that mix the two modes. managed is the mode of
// the registry, which its header version picks: no flag does.
func checkMode(o Options) error {
	managed := o.Registry.Managed()
	switch {
	case managed && o.Launcher == nil:
		return fmt.Errorf("%w: a managed registry needs Options.Launcher", ErrCrossMode)
	case managed && o.Manager != nil:
		return fmt.Errorf("%w: a managed registry takes no Options.Manager: a managed daemon builds no user-scope manager", ErrCrossMode)
	case !managed && o.Launcher != nil:
		return fmt.Errorf("%w: a scratch registry takes no Options.Launcher", ErrCrossMode)
	case !managed && o.Home != nil:
		return fmt.Errorf("%w: a scratch registry takes no Options.Home: a scratch daemon builds no home client", ErrCrossMode)
	case !managed && o.Manager == nil:
		return errors.New("leadlifecycle: Options.Manager is required")
	}
	return nil
}

// notBuilt is the refusal of an operation that a managed registry does not
// have yet. It is made before anything is read or written.
func (c *Controller) notBuilt(op string) error {
	return fmt.Errorf("%w: %s", ErrManagedNotBuilt, op)
}
