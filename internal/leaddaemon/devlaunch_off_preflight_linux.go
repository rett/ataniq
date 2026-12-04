//go:build linux && !ataniq_devlaunch

package leaddaemon

import "ataniq/internal/leadlifecycle"

// The release, canary and owner-channel builds keep the refusing lifecycle
// preflight. It reads nothing.
func (*managedDaemon) lifecyclePreflight(*managedDrive) leadlifecycle.Preflight {
	return refusePreflight{}
}
