//go:build linux && (ataniq_canary || ataniq_devlaunch)

package main

// A build with a tag has no local mode: its checks can be looser than those of
// a release.

const (
	localUsageText = ""
	localHint      = ""
)

type localDeps struct{}

func parseLocal([]string, bool) (config, error) {
	return config{}, localRefusal("this is a test build of Ataniq, and only the release build starts an agent with --local")
}

// loadLocal is never reached: parseLocal refuses every line.
func loadLocal(*config, deps, holderOut) (holderMode, int) { return nil, exitRefuse }
