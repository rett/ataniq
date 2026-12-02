//go:build linux && !ataniq_devlaunch

package main

import (
	"fmt"

	"ataniq/internal/leaddaemon"
)

// activationSetBuilds is the counterpart of the dev launch build's command of
// the same name (devlaunch_waiver_linux.go). The release, canary and
// owner-channel builds have no such command: it reads nothing and refuses.
func (a *app) activationSetBuilds([]string) int {
	fmt.Fprintln(a.stderr, "ataniqd activation set-builds: a command of the dev launch build only")
	return leaddaemon.ExitUsage
}
