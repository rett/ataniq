//go:build linux && !ataniq_devlaunch

package main

import "io"

// devStart is the start check of a dev launch build. A build without the dev
// launch tag, the release among them, has none: it returns nil, writes nothing
// and reads no file. The release home runs on hosts where the production
// markers are present by design.
func devStart(hostRoot string, args []string, diag io.Writer) error { return nil }

// devKeyCheck is the key check of every command that opens the managed witness
// session (serve --managed and project enroll) in a dev launch build. A
// build without the tag has none: it returns nil, so entry leaves the check
// unset, and the release home reads no host file for it.
func devKeyCheck(hostRoot string) func(keyIDs []string) error { return nil }
