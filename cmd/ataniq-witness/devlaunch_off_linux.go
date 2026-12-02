//go:build linux && !ataniq_devlaunch

package main

import "io"

// devStart is the start check of a dev build. A build without the dev launch
// tag, the release among them, has none: it returns nil, writes nothing and
// reads no file. The release witness runs on the authority host, where the
// production markers are present by design.
func devStart(hostRoot string, args []string, diag io.Writer) error { return nil }
