//go:build linux && ataniq_devlaunch

package main

import (
	"fmt"
	"io"
	"os"
	"path"

	"ataniq/internal/hostlayout"
	"ataniq/internal/launcher"
)

// devOwnExe reads the path of the running executable. Only tests replace it.
var devOwnExe = func() (string, error) { return os.Readlink("/proc/self/exe") }

// printUses prints the waiver-uses record of the host. Only tests replace it.
var printUses = launcher.PrintWaiverUses

// devUsage is the one usage line of the dev command.
const devUsage = "usage: ataniq-launcher devlaunch uses"

// devStart is the start check of a dev build, run before the arguments are
// parsed and before the user is judged, for every command. It writes the mark
// line to diag on every invocation, and then, in this order and stopping at the
// first refusal: the executable's own path is read; no production marker is
// present under hostRoot and the executable does not lie under the production
// folder (hostlayout.CheckHost); the executable is a dev executable in the dev
// folder (hostlayout.CheckSelf); its name is the launcher's
// (hostlayout.Current().LauncherExe). On a refusal it writes the refusal's
// text, whose parts are fixed codes, fixed marker names and fixed details, as
// one more line to diag and returns it. It only reads /proc/self/exe and stats
// the fixed marker paths; it opens no record, no state and no socket and starts
// nothing. The launcher checks the markers again before each start (internal
// launcher, the waiver-uses record's check).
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
	if path.Base(exe) != hostlayout.Current().LauncherExe {
		return &hostlayout.Refusal{Code: hostlayout.CodeOutsideTrustRoot, Marker: "own-path", Detail: "not the launcher executable"}
	}
	return nil
}

// devCommand handles the one command only a dev build has: `devlaunch uses`,
// which prints the waiver-uses record. The root check comes first and the
// record is not read for another user. It returns handled false for any other
// command, which is run's. Any other `devlaunch ...` is a usage error.
func devCommand(hostRoot string, args []string, stdout, stderr io.Writer) (code int, handled bool) {
	if len(args) == 0 || args[0] != "devlaunch" {
		return 0, false
	}
	if len(args) != 2 || args[1] != "uses" {
		fmt.Fprintln(stderr, devUsage)
		return 2, true
	}
	if geteuid() != 0 {
		fmt.Fprintln(stderr, "ataniq-launcher: this command is for root")
		return 1, true
	}
	if err := printUses(hostRoot, hostlayout.Current(), stdout); err != nil {
		fmt.Fprintf(stderr, "ataniq-launcher: %v\n", err)
		return 1, true
	}
	return 0, true
}
