package sandboxforward

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"strconv"
	"syscall"

	"golang.org/x/sys/unix"
)

// passedOn are the signals Run passes on to the command. The job control
// signals keep their own effect.
var passedOn = []os.Signal{
	syscall.SIGHUP, syscall.SIGINT, syscall.SIGQUIT, syscall.SIGTERM,
	syscall.SIGUSR1, syscall.SIGUSR2, syscall.SIGWINCH, syscall.SIGCONT,
}

// Run listens on 127.0.0.1 at port for connections to the socket at path,
// then runs argv as a child with this process's environment, folder and
// descriptors 0, 1 and 2, and nothing else. It answers the status to exit
// with: the command's own, or 128 plus the number of the signal that ended
// it. An error means that there is no such status.
//
// Run takes the process over, so call it once, in a program that does nothing
// else, and exit when it returns:
//   - it reaps every child of the process, also those it did not start, as
//     the first process of a pid namespace must;
//   - it marks every descriptor from 3 on close-on-exec;
//   - it leaves its process group, and the command stays in it, so that the
//     terminal's keys and size changes reach the command directly and not a
//     second time through here. The leader of a group cannot leave it: while
//     its group is the terminal's foreground group, it does not pass on the
//     signals the terminal sends.
//
// The connections still open when the command ends are cut.
func Run(port int, path string, argv []string) (int, error) {
	if len(argv) == 0 {
		return 0, errors.New("sandboxforward: no command")
	}
	if port == 0 {
		return 0, errors.New("sandboxforward: the command needs a known port")
	}
	// A closed one would be taken by the listener and handed to the command.
	for fd := range 3 {
		if _, err := unix.FcntlInt(uintptr(fd), unix.F_GETFD, 0); err != nil {
			return 0, fmt.Errorf("sandboxforward: descriptor %d is not open: %w", fd, err)
		}
	}
	name, err := exec.LookPath(argv[0])
	if err != nil {
		return 0, fmt.Errorf("sandboxforward: %w", err)
	}
	f, err := Listen(port, path)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	go f.Serve()

	// Asked for before the start, so that no signal and no end is lost.
	ended := make(chan os.Signal, 1)
	signal.Notify(ended, syscall.SIGCHLD)
	defer signal.Stop(ended)
	received := make(chan os.Signal, 32)
	for _, s := range passedOn {
		// Catching an ignored signal would un-ignore it for the command.
		if !signal.Ignored(s) {
			signal.Notify(received, s)
		}
	}
	defer signal.Stop(received)

	if err := closeOnExec(); err != nil {
		return 0, fmt.Errorf("sandboxforward: %w", err)
	}
	// Not os/exec: its Wait and the reaping below would race for the child.
	pid, err := syscall.ForkExec(name, argv, &syscall.ProcAttr{Env: os.Environ(), Files: []uintptr{0, 1, 2}})
	if err != nil {
		return 0, fmt.Errorf("sandboxforward: start %s: %w", name, err)
	}
	leader := unix.Getpgrp() == os.Getpid()
	if !leader {
		_ = unix.Setpgid(0, 0)
	}

	// One goroutine reaps and signals, so no signal goes to a reaped pid.
	for {
		for {
			var ws syscall.WaitStatus
			child, err := syscall.Wait4(-1, &ws, syscall.WNOHANG, nil)
			if err == syscall.EINTR {
				continue
			}
			if err != nil {
				return 0, fmt.Errorf("sandboxforward: wait: %w", err)
			}
			if child <= 0 {
				break
			}
			if child != pid {
				continue
			}
			if ws.Signaled() {
				return 128 + int(ws.Signal()), nil
			}
			return ws.ExitStatus(), nil
		}
		select {
		case <-ended:
		case s := <-received:
			if leader && fromTerminal(s) {
				continue // the command got it from the terminal
			}
			_ = syscall.Kill(pid, s.(syscall.Signal))
		}
	}
}

// fromTerminal reports whether the terminal can have sent s to this process's
// whole group: s is one that it sends, and the group is its foreground group.
func fromTerminal(s os.Signal) bool {
	if s != syscall.SIGINT && s != syscall.SIGQUIT && s != syscall.SIGWINCH {
		return false
	}
	group, err := unix.IoctlGetInt(0, unix.TIOCGPGRP)
	return err == nil && group == unix.Getpgrp()
}

// closeOnExec marks every open descriptor from 3 on close-on-exec: those this
// process was started with may lack the mark. close_range has the flag since
// Linux 5.11; before that the descriptors are read from /proc.
func closeOnExec() error {
	if unix.CloseRange(3, ^uint(0), unix.CLOSE_RANGE_CLOEXEC) == nil {
		return nil
	}
	entries, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		return err
	}
	for _, e := range entries {
		if fd, err := strconv.Atoi(e.Name()); err == nil && fd > 2 {
			unix.CloseOnExec(fd)
		}
	}
	return nil
}
