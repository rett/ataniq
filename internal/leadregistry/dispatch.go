package leadregistry

import (
	"errors"
	"fmt"

	"ataniq/internal/assignment"
	"ataniq/internal/leadrole"
	"ataniq/internal/unitid"
)

// ErrDispatchStage means a change of the dispatch index that its table does
// not admit: an entry that does not exist, a move from one stage to a stage
// that does not follow it, a stage that only the registry's open writes, or
// evidence that is not the entry's. Nothing is written.
var ErrDispatchStage = errors.New("leadregistry: dispatch stage refused")

// ErrOtherBoot means the binding of a launch was issued on another boot than
// the registry's: it can never reach the unit manager, so it is never
// requested.
var ErrOtherBoot = errors.New("leadregistry: the binding was issued on another boot")

// DispatchStage is where one unit of a launch is, as far as the daemon's
// dispatch to the unit manager goes. A launch has two entries, one per
// purpose (unitid.Holder and unitid.Workload).
//
//	from         to                                 open after
//	bound        requested                          yes
//	requested    refused, never-sent, fenced        no
//	requested    observed (write-once)              yes
//	observed     gone (the observed invocation)     no
//	requested    boot-ended (at open only)          no
//	observed     boot-ended (at open only)          no
//
// Nothing else closes an entry: no outcome (abandoned included), no later
// launch of the role, no reopen in the same boot, no elapsed time and no
// inspection that finds nothing.
type DispatchStage string

// The dispatch stages.
const (
	// StageBound: recorded with the launch-begin, not yet asked of the
	// launcher. Not open.
	StageBound DispatchStage = "bound"
	// StageRequested: written before the daemon sends the start; the unit may
	// have reached the manager. Open.
	StageRequested DispatchStage = "requested"
	// StageRefused: the launcher refused before it consumed the name. Closed.
	StageRefused DispatchStage = "refused"
	// StageNeverSent: the launcher consumed the name and never sent, or never
	// consumed it. Closed.
	StageNeverSent DispatchStage = "never-sent"
	// StageObserved: the first invocation and control-group identity of the
	// unit, written once. Open.
	StageObserved DispatchStage = "observed"
	// StageFenced: the launcher fenced the name and nothing was loaded, so it
	// can never run. Closed.
	StageFenced DispatchStage = "fenced"
	// StageGone: the observed invocation ended, with the stop's proof.
	// Closed.
	StageGone DispatchStage = "gone"
	// StageBootEnded: the boot of the binding is over and transient units do
	// not survive it. Written by OpenManaged only. Closed.
	StageBootEnded DispatchStage = "boot-ended"
)

func (s DispatchStage) validate() error {
	switch s {
	case StageBound, StageRequested, StageRefused, StageNeverSent, StageObserved, StageFenced, StageGone, StageBootEnded:
		return nil
	}
	return invalid("dispatch stage %q", string(s))
}

// open reports whether an entry in the stage may still have a unit.
func (s DispatchStage) open() bool { return s == StageRequested || s == StageObserved }

// admits reports whether the table admits the move from s to next.
func (s DispatchStage) admits(next DispatchStage) bool {
	switch s {
	case StageBound:
		return next == StageRequested
	case StageRequested:
		switch next {
		case StageRefused, StageNeverSent, StageFenced, StageObserved, StageBootEnded:
			return true
		}
	case StageObserved:
		return next == StageGone || next == StageBootEnded
	}
	return false
}

// DispatchEntry is one unit of one launch in the dispatch index.
type DispatchEntry struct {
	// Role is the role of the launch.
	Role leadrole.Role
	// Launch names the launch: the role epoch and intent of its binding.
	Launch assignment.LaunchID
	// Parent is the lead launch a coordinator's launch lives under; nil for a
	// lead.
	Parent *assignment.LaunchID
	// LaunchSeq is the binding's sequence in the home's launch log.
	LaunchSeq uint64
	// Purpose says which of the launch's two units this is.
	Purpose unitid.Purpose
	// Name is the unit's name, as the binding derives it.
	Name string
	// Stage is where the entry is.
	Stage DispatchStage
	// InvocationID, ControlGroupPath and ControlGroupID are the unit's
	// identity, once it is observed.
	InvocationID     string
	ControlGroupPath string
	ControlGroupID   string
	// BootID is the boot the binding was issued on.
	BootID string
	// Binding is the launch's signed record, the exact line, with its LF, so
	// that the entry can be stopped with the record that started it.
	Binding []byte
}

// Open reports whether the entry may still have a unit: it is requested or
// observed.
func (e DispatchEntry) Open() bool { return e.Stage.open() }

func (e DispatchEntry) clone() DispatchEntry {
	e.Binding = append([]byte(nil), e.Binding...)
	if e.Parent != nil {
		p := *e.Parent
		e.Parent = &p
	}
	return e
}

// DispatchChange is one move of an entry. InvocationID, ControlGroupPath and
// ControlGroupID are the unit's identity for StageObserved (the invocation and
// at least one of the two control-group members) and the invocation of the
// stop for StageGone; every other stage takes none.
type DispatchChange struct {
	Stage            DispatchStage
	InvocationID     string
	ControlGroupPath string
	ControlGroupID   string
}

// dispatchPayload is the payload of a dispatch record: the entry it moves
// (its launch and purpose, and the entry's unit name as a check) and the
// stage it moves to.
type dispatchPayload struct {
	Launch  assignment.LaunchID `json:"launch"`
	Purpose unitid.Purpose      `json:"purpose"`
	Stage   DispatchStage       `json:"stage"`
	Unit    string              `json:"unit"`

	InvocationID     string `json:"invocation_id,omitempty"`
	ControlGroupPath string `json:"control_group_path,omitempty"`
	ControlGroupID   string `json:"control_group_id,omitempty"`
}

func (d *dispatchPayload) validate() error {
	if d.Launch.Epoch == 0 {
		return invalid("dispatch launch epoch 0")
	}
	if err := validIntentID(d.Launch.Intent); err != nil {
		return err
	}
	if !d.Purpose.Valid() {
		return invalid("dispatch purpose %q", string(d.Purpose))
	}
	if err := d.Stage.validate(); err != nil {
		return err
	}
	if _, purpose, err := unitid.ParseName(d.Unit); err != nil || purpose != d.Purpose {
		return invalid("dispatch unit is not a unit name of the purpose")
	}
	if err := (UnitEvidence{InvocationID: d.InvocationID, ControlGroupPath: d.ControlGroupPath, ControlGroupID: d.ControlGroupID}).validate(); err != nil {
		return err
	}
	cgroup := d.ControlGroupPath != "" || d.ControlGroupID != ""
	switch d.Stage {
	case StageObserved:
		if d.InvocationID == "" || !cgroup {
			return invalid("an observed unit needs its invocation and its control-group identity")
		}
	case StageGone:
		if d.InvocationID == "" || cgroup {
			return invalid("a unit that is gone is named by its invocation alone")
		}
	default:
		if d.InvocationID != "" || cgroup {
			return invalid("the stage %q takes no unit identity", string(d.Stage))
		}
	}
	return nil
}

// checkMode: only a managed registry has a dispatch index.
func (d *dispatchPayload) checkMode(v3 bool) error {
	if !v3 {
		return fmt.Errorf("a dispatch record in a journal of version 1 or 2")
	}
	return nil
}
