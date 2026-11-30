package main

import (
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"ataniq/internal/peercred"
)

// renderArg is the one argument that makes this binary a renderer.
const renderArg = "render"

// isRenderer reports whether the process was started as a renderer: its
// argument list is the program name and render, nothing else. The broker is
// started by sshd as a login shell, with -c and the client's command or with
// nothing, so a client cannot make a broker of itself a renderer; and a
// renderer started by hand refuses at once, because its descriptors are not
// pipes.
func isRenderer(args []string) bool {
	return len(args) == 2 && args[1] == renderArg
}

func main() {
	if isRenderer(os.Args) {
		os.Exit(renderMain())
	}
	if err := closeInheritedOnExec(); err != nil {
		fmt.Fprintln(os.Stderr, "ataniq-desk:", err)
		os.Exit(1)
	}
	os.Exit(run(os.Args, &deps{
		stdin:      os.Stdin,
		stdout:     os.Stdout,
		stderr:     os.Stderr,
		dumpable:   setNonDumpable,
		environ:    os.Environ,
		setEnv:     clearEnv,
		isTerminal: isTerminal,
		confPath:   confPath,
		confOwner:  0,
		dial:       dialUnix,
		peers:      peercred.New(),
		signals:    watchSignals,
	}))
}

// watchSignals asks for the signals that end a session: the hangup of the ssh
// connection or its terminal, and a request to terminate, and the terminal's
// change of size. It returns the
// channel and the function that gives the default handling back.
func watchSignals() (<-chan os.Signal, func()) {
	ch := make(chan os.Signal, 4)
	signal.Notify(ch, syscall.SIGHUP, syscall.SIGTERM, syscall.SIGINT, syscall.SIGWINCH)
	return ch, func() { signal.Stop(ch) }
}

// say writes one line of the broker's own message to the error stream, which
// the terminal shows. It never carries a string from the daemon.
func say(d *deps, format string, args ...any) {
	if d.stderr != nil {
		fmt.Fprintf(d.stderr, "ataniq-desk: "+format+"\n", args...)
	}
}
