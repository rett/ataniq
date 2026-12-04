package main

import (
	"errors"
	"flag"
	"fmt"
	"path/filepath"
	"strings"

	"ataniq/internal/leaddaemon"
)

// This file is the parse step (S0) of run --managed: the flag, and the
// refusals that come before any file is read. A build with the ataniq_canary
// or the ataniq_ownerchannel tag refuses the flag outright (canaryBuild and
// ownerChannelBuild, one constant in each half of each tag). Then one constant
// decides (dev R1): managedComposes is true in the dev launch build alone
// (devlaunch_linux.go), which goes on to managed_run_linux.go and composes the
// managed daemon on the scratch machine; it is false in every other build, the
// release among them (devlaunch_off_linux.go), which refuses with
// managed-not-ready, since no release runs managed leads until the qualified
// go rows. Nothing here reads a file, makes a folder or calls a seam of app.

// notReadyLine is the refusal of run --managed in a build that has no managed
// composition.
const notReadyLine = "ataniqd run: managed-not-ready: this build does not run managed leads yet; nothing was read"

// managedFlag is --managed CONFIG of run. It is registered in every build, so
// that a tagged build can refuse it by name rather than as an unknown flag.
type managedFlag struct {
	set  bool
	path string
}

var errManagedTwice = errors.New("--managed is given more than once")

func (m *managedFlag) define(fs *flag.FlagSet) {
	fs.Func("managed", "managed configuration file (refused in this build: managed-not-ready)", func(s string) error {
		if m.set {
			return errManagedTwice
		}
		m.set, m.path = true, s
		return nil
	})
}

// managedRefusingTags lists the tags of this build that exclude managed mode,
// in a fixed order.
func managedRefusingTags() []string {
	var tags []string
	if canaryBuild {
		tags = append(tags, "ataniq_canary")
	}
	if ownerChannelBuild {
		tags = append(tags, "ataniq_ownerchannel")
	}
	return tags
}

// managedConfigPath reports whether path can name the managed configuration:
// a clean absolute path, not the root, without a NUL.
func managedConfigPath(path string) bool {
	return path != "" && filepath.IsAbs(path) && filepath.Clean(path) == path && path != "/" &&
		!strings.ContainsRune(path, 0)
}

// managedParse is S0 of run --managed, after the flag set fs has parsed the
// command line. It returns the code to end with, never -1.
func (a *app) managedParse(fs *flag.FlagSet, config string) int {
	if tags := managedRefusingTags(); len(tags) > 0 {
		what := "the tag " + tags[0]
		if len(tags) > 1 {
			what = "the tags " + strings.Join(tags, " and ")
		}
		fmt.Fprintf(a.stderr, "ataniqd run: a build with %s never runs managed; nothing was read\n", what)
		return leaddaemon.ExitUsage
	}
	var other string
	fs.Visit(func(f *flag.Flag) {
		if other == "" && f.Name != "managed" {
			other = f.Name
		}
	})
	if other != "" {
		fmt.Fprintf(a.stderr, "ataniqd run: --%s is refused with --managed: the roots and the mode are the config's\n", other)
		return leaddaemon.ExitUsage
	}
	if !managedConfigPath(config) {
		fmt.Fprintln(a.stderr, "ataniqd run: --managed: CONFIG must be a clean absolute path, not the root")
		return leaddaemon.ExitUsage
	}
	if managedComposes {
		return a.managedRun(config)
	}
	fmt.Fprintln(a.stderr, notReadyLine)
	return leaddaemon.ExitConfig
}
