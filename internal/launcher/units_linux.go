package launcher

import (
	"context"
	"syscall"

	"ataniq/internal/leadunit"
	"ataniq/internal/leadunit/systemdmgr"
)

// SystemUnits is the production [Units]: the system-scope manager of
// internal/leadunit/systemdmgr, whose every State (of Start after an accepted
// job and of Inspect) carries the system fields of its inspection, so that
// leadunit.MatchBound can judge it whole. Only this package and the command
// name the system scope.
type SystemUnits struct {
	m *systemdmgr.Manager
}

// NewSystemUnits wraps a manager made with systemdmgr.SystemScope().
func NewSystemUnits(m *systemdmgr.Manager) *SystemUnits { return &SystemUnits{m: m} }

// Start starts the unit of the spec. The State the manager returns after an
// accepted job carries the system fields of its own inspection, so that
// afterStart's leadunit.MatchBound judges it whole.
func (u *SystemUnits) Start(ctx context.Context, spec leadunit.Spec) (leadunit.State, error) {
	return u.m.Start(ctx, spec)
}

// Signal sends the signal to the control group of the invocation st names.
func (u *SystemUnits) Signal(ctx context.Context, st leadunit.State, sig syscall.Signal) error {
	return u.m.Signal(ctx, st, sig)
}

// Empty reports whether the recorded control group is proven empty.
func (u *SystemUnits) Empty(ctx context.Context, st leadunit.State) (bool, error) {
	return u.m.Empty(ctx, st)
}

// Inspect inspects the unit and returns its whole State. It asks
// InspectSystem, which refuses a manager of the user scope, whose State would
// carry no system fields.
func (u *SystemUnits) Inspect(ctx context.Context, unit string) (leadunit.State, error) {
	st, _, err := u.m.InspectSystem(ctx, unit)
	if err != nil {
		return leadunit.State{}, err
	}
	return st, nil
}

var _ Units = (*SystemUnits)(nil)
