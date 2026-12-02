// Command ataniq-launcher is the root launcher of managed leads: the one
// process that creates and signals the system units of a managed launch, and
// the root-only command that settles its consumed names after a restore. Its
// behaviour is in internal/launcher; this command only reads its environment,
// builds the system-scope manager and serves.
//
//	ataniq-launcher serve
//	ataniq-launcher settle --instance INST16
//
// serve is root's service. It prints the dev launch banner when this is a dev
// launch build, checks that its own executable is not a canary, owner-channel
// or dev launch build (a release launcher refuses to run if it is) and hashes
// that same executable, takes the one socket the system manager hands it under
// the name ataniq-broker, builds the system-scope manager and serves the daemon
// until SIGTERM. It binds no socket, reads no flag and no file that names a
// path, a key, a policy or the activation: everything it trusts is root's
// files, read by internal/launcher. Every start reads the installed managed
// activation record through activation.Load, which verifies it against the
// root-owned pin, and no unit starts without it (activation-off while none is
// installed); stops never read it.
//
// settle closes the open names of an old incarnation or home log of one
// instance after root has stopped the units. It is busy while serve runs.
//
// Nothing builds, installs or runs this command yet: the install is the
// service-install kit and the build target is the managed build target.
package main

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
)

// usage is the whole usage text.
const usage = `usage: ataniq-launcher serve
       ataniq-launcher settle --instance INST16

serve   serves the broker socket the system manager passes in. Root only.
settle  closes the open names of an old incarnation of one instance after root
        has stopped its units. Root only. Stop the launcher's socket and
        service first: settle refuses while serve runs.
`

// brokerName is the name of the one inherited descriptor
// (FileDescriptorName= of the socket unit).
const brokerName = "ataniq-broker"

// listenFDsStart is SD_LISTEN_FDS_START, the first inherited descriptor.
const listenFDsStart = 3

// request is a parsed command line.
type request struct {
	serve    bool
	instance string
}

// parseArgs reads the command line: exactly "serve", or "settle --instance X"
// (or "--instance=X") with X sixteen lower-case hex digits. Nothing else is a
// command.
func parseArgs(args []string) (request, bool) {
	switch {
	case len(args) == 1 && args[0] == "serve":
		return request{serve: true}, true
	case len(args) == 3 && args[0] == "settle" && args[1] == "--instance":
		return settleOf(args[2])
	case len(args) == 2 && args[0] == "settle" && strings.HasPrefix(args[1], "--instance="):
		return settleOf(strings.TrimPrefix(args[1], "--instance="))
	}
	return request{}, false
}

func settleOf(inst string) (request, bool) {
	if len(inst) != 16 || strings.Trim(inst, "0123456789abcdef") != "" {
		return request{}, false
	}
	return request{instance: inst}, true
}

// checkInherited is the rule for the socket-activation environment, as a pure
// function of a lookup, the process's own id and the path the descriptor is
// bound to: LISTEN_PID is this process's id and canonical, LISTEN_FDS is exactly
// 1, LISTEN_FDNAMES is exactly ataniq-broker, and the socket's path is want.
// The caller reads the path from the descriptor.
func checkInherited(lookup func(string) (string, bool), pid int, got, want string) error {
	pidText, ok := lookup("LISTEN_PID")
	if !ok {
		return errors.New("LISTEN_PID is not set")
	}
	if n, err := strconv.Atoi(pidText); err != nil || strconv.Itoa(n) != pidText || n != pid {
		return errors.New("LISTEN_PID is not this process's id")
	}
	if fds, ok := lookup("LISTEN_FDS"); !ok || fds != "1" {
		return errors.New("LISTEN_FDS is not 1: the launcher takes exactly one descriptor")
	}
	if names, ok := lookup("LISTEN_FDNAMES"); !ok || names != brokerName {
		return fmt.Errorf("LISTEN_FDNAMES is not %s", brokerName)
	}
	if want == "" || got != want {
		return errors.New("the inherited socket is not bound to the broker path")
	}
	return nil
}

func main() { os.Exit(entry("/", os.Args[1:], os.Stdout, os.Stderr)) }
