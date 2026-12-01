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
