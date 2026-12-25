package main

import (
	"io"
	"net"
	"os"

	"ataniq/internal/peercred"
)

// Exit codes of the broker.
const (
	exitOK       = 0
	exitFailed   = 1
	exitRefused  = 2
	exitNotReady = 3
)

// deps are what run uses from the world, so that a test can give it a fake
// daemon, a terminal made by a test and a record of the order of its steps.
type deps struct {
	stdin, stdout *os.File
	stderr        io.Writer
	// dumpable makes the process non-dumpable, environ lists the variables it
	// was started with and setEnv replaces them with TERM alone.
	dumpable   func() error
	environ    func() []string
	setEnv     func(term string) error
	isTerminal func(*os.File) bool
	confPath   string
	confOwner  uint32
	dial       func(string) (net.Conn, error)
	peers      peercred.Reader
	signals    func() (<-chan os.Signal, func())
	// trace, when set, is told each step as it starts.
	trace func(step string)
}

func (d *deps) step(name string) {
	if d.trace != nil {
		d.trace(name)
	}
}

// run is the broker. args is the process's argument list, which the broker
// never reads: sshd runs a forced command as the login shell with -c and the
// command, and the client chooses that text. The steps are in this order and
// a refusal at one stops before the next:
//
//  1. make the process non-dumpable;
//  2. clear the environment, keep only a checked TERM (SSH_ORIGINAL_COMMAND
//     and every other variable go);
//  3. refuse unless stdin and stdout are terminals, so that su, a subsystem
//     request or a request without a pty runs nothing;
//  4. read the root-owned configuration;
//  5. connect to the desk socket, check that root (the system manager) made
//     it and that the daemon's user sent its greeting, before a byte is sent;
//  6. run the session until the terminal ends or the owner quits, checking
//     every new parent or viewer connection through the same dial.
func run(args []string, d *deps) int {
	_ = args
	d.step("dumpable")
	if err := d.dumpable(); err != nil {
		say(d, "cannot make the process non-dumpable: %v", err)
		return exitFailed
	}
	d.step("env")
	if err := d.setEnv(checkedTerm(d.environ())); err != nil {
		say(d, "cannot set the environment: %v", err)
		return exitFailed
	}
	d.step("terminal")
	if !d.isTerminal(d.stdin) || !d.isTerminal(d.stdout) {
		say(d, "a terminal is required")
		return exitRefused
	}
	d.step("config")
	c, err := readConf(d.confPath, d.confOwner)
	if err != nil {
		say(d, "%v", err)
		return exitNotReady
	}
	d.step("connect")
	dial := func() (net.Conn, error) { return connectDaemon(d.dial, d.peers, c) }
	conn, err := dial()
	if err != nil {
		say(d, "%v", err)
		return exitNotReady
	}
	defer conn.Close()
	d.step("session")
	if err := new(deskTerminal).session(d, conn, dial, viewsFor(c, d.confOwner)); err != nil {
		say(d, "%v", err)
		return exitFailed
	}
	return exitOK
}

// viewsFor is the session's renderers manager. With the key recordings the desk
// also reads the recording state of the selected lead from that folder, which
// owner (root, as for desk.conf) must own; without it nothing is read. Only with
// the key playback too does it play that lead's recording when the user asks.
func viewsFor(c conf, owner uint32) *Views {
	views := NewViews()
	if c.recordings != "" {
		views.recordings = newRecordings(c.recordings, owner)
		views.recordings.playback = c.playback
	}
	return views
}
