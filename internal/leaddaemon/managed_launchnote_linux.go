package leaddaemon

import (
	"ataniq/internal/clientapi"
	"ataniq/internal/deskcontrol"
	"ataniq/internal/leadholder/wire"
	"ataniq/internal/leadrole"
)

// launchChanged tells the desk that the registry's launch of role is no longer
// the one its windows hold, so every window that holds the role's target at
// another launch drops it (and closes when it has no target left).
//
// The launch it announces is the one the registry shows, which is the one the
// directory rows carry and so the one a window opened now holds: a start's
// own result (seen) is announced only when it is newer by role epoch, so a
// completion that arrives late, after the role has moved on, cannot revoke a
// window that holds the newer launch. The read and the announcement are one
// step under launchNotes, so two notices reach the desk in the order of the
// registry's reads. A launch the registry bound counts even when the drive
// could not prove its outcome (res.Launch empty) and even when the home client
// recorded it at a launch check, which no drive reports.
//
// targets are the targets the caller knows; the directory's rows of the role
// are added, so a launch recorded without a drive reaches every desk too. The
// starter's own window is rebound before this is called (StartRebind).
func (m *managedDaemon) launchChanged(role leadrole.Role, seen wire.LaunchID, targets ...deskcontrol.Target) {
	if m.desk == nil || m.reg == nil {
		return
	}
	m.launchNotes.Lock()
	defer m.launchNotes.Unlock()
	if seen.Validate() != nil {
		seen = wire.LaunchID{}
	}
	if e, err := m.reg.Get(role); err == nil {
		if l, ok := directoryLaunchOf(e.Intent); ok && l != nil && l.Epoch >= seen.Epoch {
			seen = wire.LaunchID{Epoch: l.Epoch, Intent: l.Intent}
		}
	}
	if seen.Validate() != nil {
		return
	}
	launch := deskLaunchOf(seen.Epoch, seen.Intent)
	p := clientapi.Principal{Issuer: m.cfg.Instance.Authority, ClientID: "desk:any"}
	for _, r := range m.rowsOf(p) {
		if r.LeadRole == role.String() {
			targets = append(targets, deskcontrol.Target(r.Target))
		}
	}
	done := map[deskcontrol.Target]bool{}
	for _, t := range targets {
		if t != "" && !done[t] {
			done[t] = true
			m.desk.LaunchChanged(t, launch)
		}
	}
}

// grantLaunchChanged is launchChanged for the lead a start grant names.
func (m *managedDaemon) grantLaunchChanged(g StartGrant, seen wire.LaunchID) {
	if role, err := leadrole.Parse(g.Project + "/" + g.Role); err == nil {
		m.launchChanged(role, seen, g.Target)
	}
}

// registryLaunched is the registry port's notice of a launch-begin it wrote.
func (m *managedDaemon) registryLaunched(role leadrole.Role) {
	m.launchChanged(role, wire.LaunchID{})
}
