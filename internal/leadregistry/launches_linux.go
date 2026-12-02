package leadregistry

import (
	"bytes"
	"fmt"

	"ataniq/internal/leadrole"
)

// BoundLaunch is one launch-begin of a managed registry, as the home client's
// serve check replays it: the role, the exact signed line of the home's
// launch log that the record embeds (with its LF), and the outcome and reason
// recorded for it, "" while it is pending.
type BoundLaunch struct {
	Role    leadrole.Role
	Line    []byte
	Outcome Outcome
	Reason  OutcomeReason
}

// launchKey names one launch of a role in the list.
type launchKey struct {
	role   leadrole.Role
	intent string
}

// BoundLaunches returns every launch-begin of a managed registry in journal
// order, with the outcome of each, as fresh copies. The list is built when the
// journal is replayed and kept up to date by every later launch-begin and
// outcome. A closed registry is ErrClosed; a registry of version 1 or 2 is
// ErrCrossMode, before anything is read.
func (r *Registry) BoundLaunches() ([]BoundLaunch, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return nil, ErrClosed
	}
	if !r.v3() {
		return nil, fmt.Errorf("%w: the bound launches are the managed registry's", ErrCrossMode)
	}
	out := make([]BoundLaunch, len(r.launches))
	for i, l := range r.launches {
		l.Line = bytes.Clone(l.Line)
		out[i] = l
	}
	return out, nil
}

// trackLaunch keeps the list of launch-begins of a managed registry after a
// role's record was applied, live or on replay: a launch-begin adds its line,
// and the role's current intent gives its launch the outcome and reason it
// has now. Called with r.mu held, or by Open.
func (r *Registry) trackLaunch(rec record, next Entry) {
	if !r.v3() {
		return
	}
	if p, ok := rec.payload.(*beginPayload); ok && p.line != nil {
		if r.launchAt == nil {
			r.launchAt = map[launchKey]int{}
		}
		r.launchAt[launchKey{rec.role, p.IntentID}] = len(r.launches)
		r.launches = append(r.launches, BoundLaunch{Role: rec.role, Line: bytes.Clone(p.line)})
	}
	in := next.Intent
	if in == nil {
		return
	}
	i, ok := r.launchAt[launchKey{rec.role, in.ID}]
	if !ok {
		return
	}
	outcome := in.Outcome
	if outcome == OutcomePending {
		outcome = ""
	}
	r.launches[i].Outcome, r.launches[i].Reason = outcome, in.OutcomeReason
}
