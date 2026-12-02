//go:build linux

package sandboxstart

import (
	"context"
	"errors"
	"io"
	"strings"

	"ataniq/internal/leadsandbox/assert"
	"ataniq/internal/leadsandbox/startwire"
	"ataniq/internal/unitid"
)

// errNotALead refuses a tuple or a launch whose role is not a project's lead:
// stage 1 starts leads only, so a parent, a coordinator and the supervisor
// cross neither way.
var errNotALead = errors.New("sandboxstart: the role is not a project's lead")

// holderSuffix is what the holder unit's name has after the stem.
const holderSuffix = "-" + string(unitid.Holder) + ".service"

// StemOf is the stem of the launch t: its holder unit's name without
// "-holder.service", "ataniq-m2-" and 32 hex digits. It is the last element of
// the launch's hook folder and of its launch folder. A tuple unitid refuses,
// and one whose role is not a lead, are refused.
func StemOf(t unitid.Tuple) (string, error) {
	if k, err := unitid.ClassifyRole(t.Role); err != nil || k != unitid.RoleLead {
		return "", errNotALead
	}
	name, err := t.UnitName(unitid.Holder)
	if err != nil {
		return "", err
	}
	stem, ok := strings.CutSuffix(name, holderSuffix)
	if !ok {
		return "", errors.New("sandboxstart: the holder unit name has no holder suffix")
	}
	return stem, nil
}

// WireLaunch is the tuple as the start frame carries it. A tuple unitid
// refuses, and one whose role is not a lead (or that has a parent), are
// refused.
func WireLaunch(t unitid.Tuple) (startwire.Launch, error) { return launchWire(t) }

func launchWire(t unitid.Tuple) (startwire.Launch, error) {
	if err := t.Validate(); err != nil {
		return startwire.Launch{}, err
	}
	if k, _ := unitid.ClassifyRole(t.Role); k != unitid.RoleLead || t.Parent != nil {
		return startwire.Launch{}, errNotALead
	}
	return startwire.Launch{Authority: t.Authority, Incarnation: t.Incarnation, Role: t.Role, RoleEpoch: t.Launch.Epoch, Intent: t.Launch.Intent}, nil
}

// TupleOf is the tuple of a start frame's launch, validated by unitid. A role
// that is not a lead is refused.
func TupleOf(l startwire.Launch) (unitid.Tuple, error) {
	t := unitid.Tuple{Authority: l.Authority, Incarnation: l.Incarnation, Role: l.Role, Launch: unitid.Launch{Epoch: l.RoleEpoch, Intent: l.Intent}}
	if err := t.Validate(); err != nil {
		return unitid.Tuple{}, err
	}
	if k, _ := unitid.ClassifyRole(t.Role); k != unitid.RoleLead {
		return unitid.Tuple{}, errNotALead
	}
	return t, nil
}

// wireWalk is the walk as ready carries it: whether it was made and how many
// problems it found. Its first path, its detail and the previous instance are
// never the starter's to say.
func wireWalk(w assert.StartWalk) startwire.Walk {
	return startwire.Walk{Made: w.Made, Problems: w.Problems}
}

// walkFromWire is the holder's fact of the starter's walk: previousStopped is
// the holder's own word (N7 3, row 7), and detail its own fixed text.
func walkFromWire(w startwire.Walk, previousStopped bool, detail string) assert.StartWalk {
	return assert.StartWalk{Made: w.Made, Problems: w.Problems, PreviousStopped: previousStopped, Detail: detail}
}

func wireIDs(ids []assert.FileIdentity) []startwire.FileID {
	out := make([]startwire.FileID, len(ids))
	for i, id := range ids {
		out[i] = startwire.FileID{Dev: id.Device, Ino: id.Inode}
	}
	return out
}

func idsFromWire(ids []startwire.FileID) []assert.FileIdentity {
	out := make([]assert.FileIdentity, len(ids))
	for i, id := range ids {
		out[i] = assert.FileIdentity{Device: id.Dev, Inode: id.Ino}
	}
	return out
}

// wireSteps are the step records as ready carries them: the name and the
// status. The error text of a record never crosses.
func wireSteps(rs []StepRecord) []startwire.Step {
	out := make([]startwire.Step, len(rs))
	for i, r := range rs {
		out[i] = startwire.Step{Name: r.Name, Status: string(r.Status)}
	}
	return out
}

func stepsFromWire(ss []startwire.Step) []StepRecord {
	out := make([]StepRecord, len(ss))
	for i, s := range ss {
		out[i] = StepRecord{Name: s.Name, Status: StepStatus(s.Status)}
	}
	return out
}

// StartLink is the holder's start.sock. The holder's command implements it
// over its hook port (holder-managed-serve); this package binds, dials and
// accepts nothing itself, and imports neither net nor the hook port.
type StartLink interface {
	// Accept waits for the next connection. It returns when ctx is done.
	Accept(ctx context.Context) (LinkConn, error)
	// Gate is the device and inode of the socket as the holder bound it.
	Gate() startwire.FileID
	// Close closes the listener and unlinks start.sock through the hook
	// folder's descriptor, after checking that the entry is still the socket
	// the holder made. It is safe to call twice.
	Close() error
	// Gone says start.sock is not in the hook folder, by a stat through the
	// folder's descriptor.
	Gone() (bool, error)
}

// LinkConn is one accepted connection of start.sock, or the starter's dialed
// one. Nothing is read or written on an accepted connection before Admit
// returned nil.
type LinkConn interface {
	io.Reader
	io.Writer
	// Admit is the peer check: the workload UID and exactly this launch's
	// workload cgroup (the hook port's managed admission). The starter's side
	// passes its dialed connection with an Admit that does nothing: the probe
	// checked the listener before the first byte.
	Admit() error
	// CloseWrite shuts down the sending side.
	CloseWrite() error
	Close() error
}
