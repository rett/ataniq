//go:build linux && !ataniq_devlaunch

package main

import (
	"fmt"

	"ataniq/internal/activation"
	"ataniq/internal/leaddaemon"
)

// devLaunchBegin is the setter of the dev launch banner in a build with the dev
// launch tag (devlaunch_linux.go). In every other build, the release, canary
// and owner-channel builds among them, it does nothing: it touches nothing,
// writes nothing, never sleeps and returns a stop that does nothing, so no code
// of such a build builds the banner.
func devLaunchBegin(*leaddaemon.Config, activation.State) (stop func(), err error) {
	return func() {}, nil
}

// devLaunchCommand is the dev launch build's own command (devlaunch_linux.go).
// In every other build it knows the word only to say so: it reads nothing,
// dials nothing and ends with the usage code.
func (a *app) devLaunchCommand(args []string) (int, bool) {
	if len(args) == 0 || args[0] != "devlaunch" {
		return 0, false
	}
	fmt.Fprintln(a.stderr, "ataniqd devlaunch: a command of the dev launch build only")
	return leaddaemon.ExitUsage, true
}

// devAdminExplain has no word of the dev launch build to explain.
func devAdminExplain(string) string { return "" }

// managedComposes is false: no build but the dev launch build composes run
// --managed (dev R1); managedParse refuses it with managed-not-ready.
const managedComposes = false

// devManagedUsage is the dev launch build's paragraph of the usage: none here.
const devManagedUsage = ""

// devLaunchManaged is the dev launch build's part of run --managed
// (devlaunch_linux.go). It is never reached here, since managedComposes is
// false; it does nothing.
func (a *app) devLaunchManaged(*leaddaemon.ManagedConfig, activation.State) (stop func(), code int) {
	return func() {}, -1
}
