package leadregistry

import (
	"fmt"
	"slices"

	"ataniq/internal/assignment"
	"ataniq/internal/leadrole"
)

// LateStarts returns the launches of a role of a scratch registry (version 1
// or 2) whose start may still land late: every recorded launch of the role,
// the current one included, whose outcome is pending or abandoned, in launch
// order. A pending launch may have reached the manager before its outcome was
// recorded, and an abandoned one was given up after its start request was
// sent, so a unit with that epoch and intent can appear at any later time
// (a late landing has no time bound). A launch that ended launched, adopted
// or failed is not in the list: a launched unit holds its role's name until
// it is proven gone, and a failed start sent nothing.
//
// A unit of an older epoch is ended by a stop only when its epoch and intent
// are in this list. The list is kept in memory by the one hook through which
// a live write and a replay alike change state, so it is the same after a
// reopen; it adds no record and changes no format. It only grows by one
// entry per lost or abandoned launch of the role (an outcome of launched,
// adopted or failed takes the launch out again), which is bounded by the
// role's launches, not by time.
//
// A managed registry (version 3) refuses it with ErrCrossMode: its
// launches are in the dispatch index. A role that is not defined is
// ErrNoRole.
func (r *Registry) LateStarts(role leadrole.Role) ([]assignment.LaunchID, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return nil, ErrClosed
	}
	if r.v3() {
		return nil, fmt.Errorf("%w: the late-start list is the scratch registry's", ErrCrossMode)
	}
	if _, err := r.existing(role); err != nil {
		return nil, err
	}
	return slices.Clone(r.late[role]), nil
}

// trackLate keeps the late-start list of a scratch registry current for the
// record just installed: a launch-begin adds its launch, and an outcome that
// is neither pending nor abandoned takes the launch out. Called by install
// for a registry of version 1 or 2.
func (r *Registry) trackLate(rec record, next Entry) {
	if (rec.kind != kindLaunchBegin && rec.kind != kindLaunchOutcome) || next.Intent == nil {
		return
	}
	id := assignment.LaunchID{Epoch: next.Intent.Epoch, Intent: next.Intent.ID}
	if r.late == nil {
		r.late = make(map[leadrole.Role][]assignment.LaunchID)
	}
	switch next.Intent.Outcome {
	case OutcomePending, OutcomeAbandoned:
		if !slices.Contains(r.late[rec.role], id) {
			r.late[rec.role] = append(r.late[rec.role], id)
		}
	default:
		r.late[rec.role] = slices.DeleteFunc(r.late[rec.role], func(l assignment.LaunchID) bool { return l == id })
	}
}
