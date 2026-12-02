//go:build linux && !ataniq_devlaunch

package main

import "io"

// devStart is the start check of a dev launch build. A build without the dev
// launch tag, the release among them, has none: it returns nil, writes nothing
// and reads no file. The release holder runs on hosts where the production
// markers are present by design.
func devStart(hostRoot string, args []string, diag io.Writer) error { return nil }
