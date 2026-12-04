package leaddaemon

import (
	"ataniq/internal/deskcontrol"
	"ataniq/internal/leadholder/wire"
	"ataniq/internal/leadrole"
)

// launchSupersedes says whether the reported launch replaces the one a window
// holds (deskcontrol.Config.LaunchSupersedes): the desk's form of a launch is
// "<role epoch>/<intent>", and the role epoch only rises, so a launch replaces
// a held one of a lower epoch, and the empty launch of a lead that was never
// launched. A launch of a higher epoch, or the very same launch, is never
// replaced by a notice. Two launches of one epoch with other intents are a
// history the registry never makes (it records each launch above the role's
// epoch), so such a notice replaces the held launch (fail closed), as does a
// held launch that does not read. Do not narrow this to the epoch alone: the
// window would then keep a target whose launch the registry contradicts.
func launchSupersedes(held, reported deskcontrol.LaunchID) bool {
	r, ok := parseDeskLaunch(reported)
	if !ok {
		return false
	}
	h, ok := parseDeskLaunch(held)
	return !ok || h.Epoch < r.Epoch || (h.Epoch == r.Epoch && h.Intent != r.Intent)
}

// launchChanged tells the desk that the registry's launch of role is no longer
// the one its windows hold, so every window that holds a target of the role at
// an older launch drops it (and closes when it has no target left).
//
// The launch it announces is the newest one known: the registry's, which is
// the one the directory rows carry and so the one a window opened now holds,
// and seen, the launch the caller bound or recorded, which counts when the
// registry cannot be read. The desk compares the announced launch with the
// one each window holds under its own lock, so a notice read before a newer
// launch, and delivered after a window opened on it, revokes nothing, and a
// notice of a launch the registry did not change revokes nothing. A start
// still running under a window keeps its target until it ends (see
// [deskcontrol.Desk.LaunchChanged]), so a notice caused by another start
// cannot close the window of the start that bound the launch.
//
// The desk's windows are walked by the role the targets name, not by the
// directory's rows, so a launch recorded for a row the latest snapshot does
// not show reaches the windows that hold it. A launch the registry bound
// counts even when the drive could not prove its outcome (seen empty) and
// even when the home client recorded it at a launch check, which no drive
// reports.
func (m *managedDaemon) launchChanged(role leadrole.Role, seen wire.LaunchID) {
	if m.desk == nil {
		return
	}
	if seen.Validate() != nil {
		seen = wire.LaunchID{}
	}
	if m.reg != nil {
		if e, err := m.reg.Get(role); err == nil {
			if l, ok := directoryLaunchOf(e.Intent); ok && l != nil && l.Epoch >= seen.Epoch {
				seen = wire.LaunchID{Epoch: l.Epoch, Intent: l.Intent}
			}
		}
	}
	if seen.Validate() != nil {
		return
	}
	m.desk.LeadLaunchChanged(role.String(), deskLaunchOf(seen.Epoch, seen.Intent))
}

// grantLaunchChanged is launchChanged for the lead a start grant names.
func (m *managedDaemon) grantLaunchChanged(g StartGrant, seen wire.LaunchID) {
	if role, err := leadrole.Parse(g.Project + "/" + g.Role); err == nil {
		m.launchChanged(role, seen)
	}
}

// registryLaunched is the registry port's notice of a launch-begin it wrote,
// with the launch the line names.
func (m *managedDaemon) registryLaunched(role leadrole.Role, launch wire.LaunchID) {
	m.launchChanged(role, launch)
}
