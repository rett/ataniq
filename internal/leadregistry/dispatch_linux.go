package leadregistry

import (
	"fmt"
	"sort"

	"ataniq/internal/assignment"
	"ataniq/internal/leadrole"
	"ataniq/internal/unitid"
)

// A role's entries of the dispatch index, in launch order, the holder's before
// the workload's. Memory holds every open entry and both entries of the role's
// current launch; a closed entry of an older launch stays in the journal only.
func (r *Registry) entriesOf(role leadrole.Role) []DispatchEntry { return r.disp[role] }

// indexLaunch opens the two entries of a launch, in stage bound, with its
// launch-begin.
func (r *Registry) indexLaunch(role leadrole.Role, p *beginPayload) {
	if r.disp == nil {
		r.disp = make(map[leadrole.Role][]DispatchEntry)
	}
	launch := assignment.LaunchID{Epoch: p.Epoch, Intent: p.IntentID}
	var parent *assignment.LaunchID
	if p.rec.Parent != nil {
		parent = &assignment.LaunchID{Epoch: p.rec.Parent.RoleEpoch, Intent: p.rec.Parent.LaunchIntent}
	}
	for _, e := range []struct {
		purpose unitid.Purpose
		name    string
	}{{unitid.Holder, p.UnitName}, {unitid.Workload, p.workload}} {
		r.disp[role] = append(r.disp[role], DispatchEntry{
			Role: role, Launch: launch, Parent: parent, LaunchSeq: p.rec.Sequence,
			Purpose: e.purpose, Name: e.name, Stage: StageBound, BootID: p.BootID, Binding: p.line,
		})
	}
	r.pruneDispatch(role, launch)
}

// pruneDispatch drops the closed entries of the role's older launches.
func (r *Registry) pruneDispatch(role leadrole.Role, current assignment.LaunchID) {
	kept := r.disp[role][:0]
	for _, e := range r.disp[role] {
		if e.Open() || e.Launch == current {
			kept = append(kept, e)
		}
	}
	for i := len(kept); i < len(r.disp[role]); i++ {
		r.disp[role][i] = DispatchEntry{}
	}
	r.disp[role] = kept
}

// admitDispatch checks a dispatch record against the index, for a record
// being written and for a replayed one, and returns the entry's position. The
// record's unit must be the entry's, and the move one the table admits.
func (r *Registry) admitDispatch(role leadrole.Role, p *dispatchPayload) (int, error) {
	if _, ok := r.roles[role]; !ok {
		return 0, fmt.Errorf("%w: %s", ErrNoRole, role)
	}
	for i, e := range r.disp[role] {
		if e.Launch != p.Launch || e.Purpose != p.Purpose {
			continue
		}
		if e.Name != p.Unit {
			return 0, fmt.Errorf("%w: the unit is not the entry's", ErrDispatchStage)
		}
		if !e.Stage.admits(p.Stage) {
			return 0, fmt.Errorf("%w: %s to %s", ErrDispatchStage, e.Stage, p.Stage)
		}
		if p.Stage == StageGone && p.InvocationID != e.InvocationID {
			return 0, fmt.Errorf("%w: gone names an invocation that is not the observed one", ErrDispatchStage)
		}
		return i, nil
	}
	return 0, fmt.Errorf("%w: no entry of launch %d of %s for the %s unit", ErrDispatchStage, p.Launch.Epoch, role, p.Purpose)
}

// applyDispatch moves the entry a record names and returns it as it is after
// the move (a closed entry of an older launch then leaves memory).
func (r *Registry) applyDispatch(role leadrole.Role, i int, p *dispatchPayload) DispatchEntry {
	e := &r.disp[role][i]
	e.Stage = p.Stage
	if p.Stage == StageObserved {
		e.InvocationID, e.ControlGroupPath, e.ControlGroupID = p.InvocationID, p.ControlGroupPath, p.ControlGroupID
	}
	moved := e.clone()
	if cur := r.roles[role].Intent; cur != nil {
		r.pruneDispatch(role, assignment.LaunchID{Epoch: cur.Epoch, Intent: cur.ID})
	}
	return moved
}

// RecordDispatch moves one entry of the dispatch index: the unit of purpose of
// the launch of role. It returns the entry after the move, and only after the
// record is synced, so a caller that writes StageRequested may send its start
// once the call returns. A move the table of DispatchStage does not admit
// is refused with ErrDispatchStage, writing nothing; so is an entry that does
// not exist, StageBound (written with the launch-begin only) and
// StageBootEnded (written when the registry is opened only), a second
// observation, a stop that names another invocation than the observed one and
// evidence the stage does not take. StageRequested is also refused, with
// ErrOtherBoot, unless the launch's binding was issued on the boot the
// registry was opened for: a binding of another boot can never reach the
// manager. A stage word that is not one is ErrInvalid. A registry of version
// 1 or 2 has no index and refuses every call with ErrCrossMode.
//
// Nothing here closes an entry but a closing stage: an outcome of the launch,
// a later launch of the role, a reopen in the same boot and the passing of
// time leave it open.
func (r *Registry) RecordDispatch(role leadrole.Role, launch assignment.LaunchID, purpose unitid.Purpose, c DispatchChange) (DispatchEntry, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.usable(); err != nil {
		return DispatchEntry{}, err
	}
	if !r.v3() {
		return DispatchEntry{}, fmt.Errorf("%w: the dispatch index is the managed registry's", ErrCrossMode)
	}
	if role.IsZero() {
		return DispatchEntry{}, invalid("zero role")
	}
	if err := c.Stage.validate(); err != nil {
		return DispatchEntry{}, err
	}
	if c.Stage == StageBound || c.Stage == StageBootEnded {
		return DispatchEntry{}, fmt.Errorf("%w: %s is not written by a caller", ErrDispatchStage, c.Stage)
	}
	body := &dispatchPayload{Launch: launch, Purpose: purpose, Stage: c.Stage,
		InvocationID: c.InvocationID, ControlGroupPath: c.ControlGroupPath, ControlGroupID: c.ControlGroupID}
	// The unit is the entry's: a caller names the launch and the purpose, never
	// a name.
	for _, e := range r.disp[role] {
		if e.Launch == launch && e.Purpose == purpose {
			body.Unit = e.Name
		}
	}
	if body.Unit == "" {
		if _, ok := r.roles[role]; !ok {
			return DispatchEntry{}, fmt.Errorf("%w: %s", ErrNoRole, role)
		}
		return DispatchEntry{}, fmt.Errorf("%w: no entry of launch %d of %s for the %s unit", ErrDispatchStage, launch.Epoch, role, purpose)
	}
	if err := body.validate(); err != nil {
		return DispatchEntry{}, err
	}
	rec, line, sum, err := r.prepare(kindDispatch, role, body)
	if err != nil {
		return DispatchEntry{}, err
	}
	i, err := r.admitDispatch(role, body)
	if err != nil {
		return DispatchEntry{}, err
	}
	if c.Stage == StageRequested && r.disp[role][i].BootID != r.pins.BootID {
		return DispatchEntry{}, fmt.Errorf("%w: the launch was bound on boot %s, this is boot %s", ErrOtherBoot, r.disp[role][i].BootID, r.pins.BootID)
	}
	if err := r.commit(rec, line, sum); err != nil {
		return DispatchEntry{}, err
	}
	return r.applyDispatch(role, i, body), nil
}

// endBoot closes, with a boot-ended record each, the open entries of a boot
// other than the registry's: the transient units of that boot are gone. It
// runs in OpenManaged after replay and the cut of an unfinished tail, writes
// without a sync (the open's one sync follows) and leaves the entries still
// in stage bound as they are.
func (r *Registry) endBoot() error {
	for _, role := range r.dispatchRoles() {
		for _, e := range append([]DispatchEntry(nil), r.disp[role]...) {
			if !e.Open() || e.BootID == r.pins.BootID {
				continue
			}
			body := &dispatchPayload{Launch: e.Launch, Purpose: e.Purpose, Stage: StageBootEnded, Unit: e.Name}
			rec, line, sum, err := r.prepare(kindDispatch, role, body)
			if err != nil {
				return err
			}
			i, err := r.admitDispatch(role, body)
			if err != nil {
				return err
			}
			if _, err := r.f.Write(line); err != nil {
				return fmt.Errorf("leadregistry: write boot-ended record: %w", err)
			}
			r.seq, r.prev = rec.seq, sum
			r.applyDispatch(role, i, body)
		}
	}
	return nil
}

func (r *Registry) dispatchRoles() []leadrole.Role {
	roles := make([]leadrole.Role, 0, len(r.disp))
	for role := range r.disp {
		roles = append(roles, role)
	}
	sort.Slice(roles, func(i, j int) bool { return roles[i].String() < roles[j].String() })
	return roles
}

// Dispatches returns the entries of the dispatch index that memory holds for
// a role, in launch order, the holder's unit before the workload's: every
// open entry, and both entries of the role's current launch. ErrNoRole for a
// role that is not defined and ErrCrossMode for a registry of version 1 or 2.
func (r *Registry) Dispatches(role leadrole.Role) ([]DispatchEntry, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return nil, ErrClosed
	}
	if !r.v3() {
		return nil, fmt.Errorf("%w: the dispatch index is the managed registry's", ErrCrossMode)
	}
	if _, err := r.existing(role); err != nil {
		return nil, err
	}
	out := make([]DispatchEntry, 0, len(r.disp[role]))
	for _, e := range r.entriesOf(role) {
		out = append(out, e.clone())
	}
	return out, nil
}

// OpenDispatches returns every open entry (requested or observed), by role
// and then in launch order: the units that may still exist.
func (r *Registry) OpenDispatches() ([]DispatchEntry, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return nil, ErrClosed
	}
	if !r.v3() {
		return nil, fmt.Errorf("%w: the dispatch index is the managed registry's", ErrCrossMode)
	}
	var out []DispatchEntry
	for _, role := range r.dispatchRoles() {
		for _, e := range r.disp[role] {
			if e.Open() {
				out = append(out, e.clone())
			}
		}
	}
	return out, nil
}
