//go:build linux && !ataniq_devlaunch

package leaddaemon

import "ataniq/internal/leadlifecycle"

// The release, canary and owner-channel builds keep the refusing lifecycle
// preflight. It reads nothing.
func (*managedDaemon) lifecyclePreflight(*managedDrive) leadlifecycle.Preflight {
	return refusePreflight{}
}

// These builds compose no send: the desk's operations never list it, and
// lead.send answers as an unknown operation does.
func (*managedDaemon) sendPermit() func() error { return nil }

// These builds have no waiver check for an interrupt either, so they can
// compose none.
func (*managedDaemon) interruptPermit() func() error { return nil }
