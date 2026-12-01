package leadunit

import "context"

// Fencer fences the one-use unit of a managed launch: it takes away the
// condition under which a start request for the unit's name can still run it.
//
// A bound unit starts only while its go-file exists ([Spec.GoFile], the
// ConditionPathExists of [ManagedProperties]). Fence removes that file, then
// inspects the unit. On a nil error the go-file is gone, so no start job of
// that name that runs later can run the unit: its condition fails. The State
// is an inspection made after the removal, and it says what is left to
// know:
//
//   - not loaded: the name can never run. A start request that was lost on its
//     way, or one that a dependency pulls in later, finds no go-file and ends
//     without a process.
//   - loaded: a unit already ran or is running. The caller observes it, and
//     stops it by the usual path ([Manager.Signal] after [MatchBound]).
//
// Fence never signals and never stops a unit. An error that wraps
// [ErrUnavailable] says nothing about the go-file, which may or may not be
// gone: the caller asks again. The daemon's implementation is the launcher's
// client; this package holds the interface and the fake's.
type Fencer interface {
	// Fence removes the go-file of unit, then inspects it and returns the
	// inspection: see [Fencer].
	Fence(ctx context.Context, unit string) (State, error)
}
