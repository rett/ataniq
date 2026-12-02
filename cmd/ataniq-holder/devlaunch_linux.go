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

// devStart is the start check of a dev launch build, run by entry before the
// command line is parsed. It writes the mark line to diag on every invocation,
// --version and --help included. Then, in this order, and stopping at the
// first refusal:
//
//  1. the executable's own path is read, and must be absolute and clean;
//  2. no production marker is present under hostRoot, and the executable does
//     not lie under the production folder (hostlayout.CheckHost);
//  3. the executable is a dev executable in the dev folder
//     (hostlayout.CheckSelf; --version is exempt from this rule only);
//  4. its name is the holder's (hostlayout.Current().HolderExe).
//
// On a refusal it writes the refusal's text, whose parts are fixed codes, fixed
// marker names and fixed details, as one more line to diag and returns it. It
// opens nothing else and starts nothing.
//
// Not here, on purpose: the sunset and the machine. The activation reader
// checks both at each read, and the managed holder reads the waiver at its
// check 2 and again at the release.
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
	if path.Base(exe) != hostlayout.Current().HolderExe {
		return &hostlayout.Refusal{Code: hostlayout.CodeOutsideTrustRoot, Marker: "own-path", Detail: "not the holder executable"}
	}
	return nil
}
