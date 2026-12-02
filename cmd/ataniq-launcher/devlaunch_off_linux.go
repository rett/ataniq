//go:build linux && !ataniq_devlaunch

package main

import "io"

// devStart is the start check of a dev build. A build without the dev launch
// tag, the release among them, has none: it returns nil, writes nothing and
// reads no file. The release launcher runs on hosts where the production
// markers are present by design.
func devStart(hostRoot string, args []string, diag io.Writer) error { return nil }

// devCommand is the dev build's own command, `devlaunch uses`. A release build
// has none: it handles nothing and reads nothing, so the word reaches run and is
// the release usage.
func devCommand(hostRoot string, args []string, stdout, stderr io.Writer) (code int, handled bool) {
	return 0, false
}
