//go:build linux && !ataniq_devlaunch

package main

import (
	"io"

	"ataniq/internal/activation"
	"ataniq/internal/leadholder/eventlog"
	"ataniq/internal/leadholder/session"
	"ataniq/internal/leadholder/wire"
)

// devLaunchStamp is the two facts a dev launch build puts on the state file and
// on every event line. A build without the dev launch tag has none: the zero
// stamp leaves both members out of both.
func devLaunchStamp(activation.Verified) eventlog.Stamp { return eventlog.Stamp{} }

// devStart is the start check of a dev launch build. A build without the dev
// launch tag, the release among them, has none: it returns nil, writes nothing
// and reads no file. The release holder runs on hosts where the production
// markers are present by design.
func devStart(hostRoot string, args []string, diag io.Writer) error { return nil }

// managedUsage is the help's paragraph of the managed command line in a build
// without the dev launch tag: the untagged build checks the line and refuses
// it as not ready, and the canary build (managedBuild false) refuses it before
// it reads anything.
func managedUsage() string {
	if managedBuild {
		return `--managed --launch-dir DIR is the command line the root launcher builds for a
holder unit, and nothing else may go with it. This build starts no managed lead:
the line is checked and refused with the code managed-not-ready, exit 2. It
starts nothing and writes nothing.
`
	}
	return `--managed --launch-dir DIR is the command line the root launcher builds for a
holder unit. This build refuses it before it reads anything, with the code
managed-tag, exit 2. It starts nothing and writes nothing.
`
}

type startRefusal struct{}

func (*startRefusal) install(*session.Config)            {}
func (*startRefusal) report(holderOut, wire.StartReason) {}

// devRefusedAt is the dev launch build's journal line of a refused start. A
// build without the dev launch tag has none.
func devRefusedAt(holderOut, error) {}
