//go:build linux && !ataniq_devlaunch

package main

import (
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

// managedComposes is false: no build but the dev launch build composes run
// --managed (dev R1); managedParse refuses it with managed-not-ready.
const managedComposes = false

// devManagedUsage is the dev launch build's paragraph of the usage: none here.
const devManagedUsage = ""

// devCommand knows no command: a word of the dev launch build is an unknown one
// here and gets the usage.
func (*app) devCommand([]string) (int, bool) { return 0, false }

func (*app) devAdmin([]string) (int, bool) { return 0, false }

// devLaunchManaged is the dev launch build's part of run --managed
// (devlaunch_linux.go). It is never reached here, since managedComposes is
// false; it does nothing.
func (a *app) devLaunchManaged(*leaddaemon.ManagedConfig, activation.State) (stop func(), code int) {
	return func() {}, -1
}

// refusedStart does nothing: no other build writes a lead handover file.
func (a *app) refusedStart(managedConfig) {}
