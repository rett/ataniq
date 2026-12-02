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

// devStart is the start check of a dev launch build, run before the
// configuration is read. It writes the mark line to diag on every invocation,
// help and --help included (not to the standard output, which carries the
// lines that pins, status and activation show print and other tools and the
// owner read). Then, in this order, and stopping at the first refusal:
//
//  1. the executable's own path is read;
//  2. no production marker is present under hostRoot, and the executable does
//     not lie under the production folder (hostlayout.CheckHost);
//  3. the executable is a dev executable in the dev folder (hostlayout.CheckSelf);
//  4. its name is the home's (hostlayout.Current().HomeExe).
//
// On a refusal it writes the refusal's text, whose parts are fixed codes, fixed
// marker names and fixed details, as one more line to diag and returns it. It
// opens no configuration, state, seed, TLS folder, binding folder, gate folder
// or socket and starts nothing.
//
// Not here, on purpose:
//   - hostlayout.CheckSunset: serve --managed keeps serving after the sunset,
//     so that lookup-launch and snapshot still answer and stops can settle;
//     every bind-launch after it is refused by the activation reader, which
//     runs the sunset check at each read.
//   - The machine check: the reader does it at each bind, and the home has no
//     other use for it.
//   - A check of the waiver's build hash for the home against its own
//     executable: the home has no builds check, and the root launcher, which
//     does check them, never starts the home.
//   - Anything about the activation record: the home reads it only through
//     loadActivation, unchanged.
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
	if path.Base(exe) != hostlayout.Current().HomeExe {
		return &hostlayout.Refusal{Code: hostlayout.CodeOutsideTrustRoot, Marker: "own-path", Detail: "not the home executable"}
	}
	return nil
}

// devKeyCheck returns the key check of every command that opens the managed
// witness session (serve --managed and project enroll) in a dev launch build:
// it refuses a key whose OpenSSH fingerprint (the form ssh-keygen -l prints and
// pins prints as home_key_id=) is listed in the production pins file, and
// refuses when that file is absent, holds no pin or holds a malformed line
// (hostlayout.CheckPins). It reads nothing until the function is called, first
// in openManaged, after the preflight and before any listener. It reads the
// file as it is: its owner, its mode and its hash against the waiver's
// production_pins_sha256 are the reader's checks at each bind (activation.Load),
// not this one's.
func devKeyCheck(hostRoot string) func(keyIDs []string) error {
	return func(keyIDs []string) error {
		return hostlayout.CheckPins(os.DirFS(hostRoot), keyIDs)
	}
}
