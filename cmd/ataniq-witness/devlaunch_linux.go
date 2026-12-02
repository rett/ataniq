//go:build linux && ataniq_devlaunch

package main

import (
	"fmt"
	"io"
	"os"
	"path"

	"ataniq/internal/hostlayout"
)

// devOwnExe reads the path of the running executable. Only tests replace it.
var devOwnExe = func() (string, error) { return os.Readlink("/proc/self/exe") }

// devStart is the start check of a dev build, run before the configuration is
// read. It writes the mark line to diag on every invocation, --help included
// (not to the standard output, which carries the slot and status data other
// tools read). Then, in this order, and stopping at the first refusal:
//
//  1. the executable's own path is read;
//  2. no production marker is present under hostRoot, and the executable does
//     not lie under the production folder (hostlayout.CheckHost);
//  3. the executable is a dev executable in the dev folder (hostlayout.CheckSelf);
//  4. its name is the witness's (hostlayout.Current().WitnessExe).
//
// On a refusal it writes the refusal's text, whose parts are fixed codes, fixed
// marker names and fixed details, as one more line to diag and returns it. It
// opens no configuration, state, seed, TLS folder, guard folder or socket and
// starts nothing.
//
// Not here, on purpose: hostlayout.CheckSunset, because the witness starts and
// stops no lead (the sunset refuses starts at the checkers of a start, and a
// witness that stopped answering would also block the settle calls of stops);
// hostlayout.CheckPins over the witness's keys, because no agreed mapping of a
// raw key or a TLS pin to the pins file's form exists yet; and the machine
// check, because the witness reads no waiver.
func devStart(hostRoot string, args []string, diag io.Writer) error {
	fmt.Fprintln(diag, hostlayout.StartLine())
	op := ""
	if len(args) > 0 {
		op = args[0]
	}
	err := devCheck(hostRoot, op)
	if err != nil {
		fmt.Fprintln(diag, err)
	}
	return err
}

func devCheck(hostRoot, op string) error {
	exe, err := devOwnExe()
	if err != nil {
		return &hostlayout.Refusal{Code: hostlayout.CodeOutsideTrustRoot, Marker: "own-path", Detail: "unreadable"}
	}
	if !path.IsAbs(exe) || path.Clean(exe) != exe {
		return &hostlayout.Refusal{Code: hostlayout.CodeOutsideTrustRoot, Marker: "own-path", Detail: "not absolute and clean"}
	}
	if err := hostlayout.CheckHost(os.DirFS(hostRoot), exe); err != nil {
		return err
	}
	if err := hostlayout.CheckSelf(exe, op); err != nil {
		return err
	}
	if path.Base(exe) != hostlayout.Current().WitnessExe {
		return &hostlayout.Refusal{Code: hostlayout.CodeOutsideTrustRoot, Marker: "own-path", Detail: "not the witness executable"}
	}
	return nil
}
