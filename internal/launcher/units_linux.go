package launcher

import (
	"context"
	"syscall"

	"ataniq/internal/leadunit"
	"ataniq/internal/leadunit/systemdmgr"
)

// SystemUnits is the production [Units]: the system-scope manager of
// internal/leadunit/systemdmgr, with an Inspect that carries the system fields
// into the State, so that leadunit.MatchBound can judge it whole. Only this
// package and the command name the system scope.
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

// Inspect inspects the unit and returns its whole State.
func (u *SystemUnits) Inspect(ctx context.Context, unit string) (leadunit.State, error) {
	st, f, err := u.m.InspectSystem(ctx, unit)
	if err != nil {
		return leadunit.State{}, err
	}
	return StateWithFields(st, f), nil
}

// StateWithFields copies the system fields of an inspection into the State: the
// names, the transient mark, the fragment and source paths, the drop-ins, the
// slice and the user. It is pure.
func StateWithFields(st leadunit.State, f systemdmgr.SystemFields) leadunit.State {
	st.Names = append([]string(nil), f.Names...)
	st.Transient = f.Transient
	st.FragmentPath = f.FragmentPath
	st.SourcePath = f.SourcePath
	st.DropInPaths = append([]string(nil), f.DropInPaths...)
	st.Slice = f.Slice
	st.User = f.User
	return st
}

var _ Units = (*SystemUnits)(nil)
