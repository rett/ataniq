package main

import (
	"errors"
	"fmt"
	"net"
	"os"
	"strings"
	"time"

	"ataniq/internal/peercred"

	"golang.org/x/sys/unix"
)

// allowedTerms are the TERM values the broker keeps. Any other value is
// dropped and the default stands in: the broker draws with plain cursor
// moves and colours, so nothing in TERM can widen what it writes.
var allowedTerms = []string{
	"xterm", "xterm-256color", "xterm-direct", "xterm-kitty", "xterm-ghostty",
	"tmux", "tmux-256color", "screen", "screen-256color",
	"alacritty", "foot", "wezterm", "rxvt-unicode-256color", "linux", "vt100",
}

const defaultTerm = "xterm-256color"

// checkedTerm returns the TERM value in environ if it is on the list, and the
// default otherwise.
func checkedTerm(environ []string) string {
	for _, kv := range environ {
		if v, ok := strings.CutPrefix(kv, "TERM="); ok {
			for _, t := range allowedTerms {
				if v == t {
					return v
				}
			}
		}
	}
	return defaultTerm
}

// clearEnv removes every variable of the process and sets TERM to term.
func clearEnv(term string) error {
	os.Clearenv()
	return os.Setenv("TERM", term)
}

// setNonDumpable is the first thing the broker does: a process of the same
// user can then neither read its memory through /proc nor attach to it
// without privilege, and the kernel makes /proc/PID/* of it root's.
func setNonDumpable() error {
	if err := unix.Prctl(unix.PR_SET_DUMPABLE, 0, 0, 0, 0); err != nil {
		return err
	}
	v, err := unix.PrctlRetInt(unix.PR_GET_DUMPABLE, 0, 0, 0, 0)
	if err != nil {
		return err
	}
	if v != 0 {
		return fmt.Errorf("dumpable is %d after clearing it", v)
	}
	return nil
}

// isTerminal reports whether f is a terminal.
func isTerminal(f *os.File) bool {
	if f == nil {
		return false
	}
	_, err := unix.IoctlGetTermios(int(f.Fd()), unix.TCGETS)
	return err == nil
}

// dialTimeout bounds the connect to the daemon's socket.
const dialTimeout = 5 * time.Second

// dialUnix connects to the unix socket at path.
func dialUnix(path string) (net.Conn, error) {
	return net.DialTimeout("unix", path, dialTimeout)
}

// errNotDaemon is returned when the socket's peer is not the daemon's user.
var errNotDaemon = errors.New("the desk socket is not served by the daemon's user")

// connectDaemon dials the desk socket and checks, before it sends a byte, that
// the peer is the daemon's user, which the peer-credential leaf reads from the
// kernel's record of the connection. A peer that is not, or whose credentials
// cannot be read (including a connection that is not a unix one), gets
// nothing: the connection is closed unwritten.
func connectDaemon(dial func(string) (net.Conn, error), peers peercred.Reader, c conf) (net.Conn, error) {
	conn, err := dial(c.socket)
	if err != nil {
		return nil, fmt.Errorf("connect to the daemon: %w", err)
	}
	peer, err := peers.Read(conn)
	if err != nil {
		conn.Close()
		return nil, fmt.Errorf("the daemon's credentials: %w", err)
	}
	uid := peer.UID()
	peer.Close()
	if uid != c.uid {
		conn.Close()
		return nil, errNotDaemon
	}
	return conn, nil
}

// closeInheritedOnExec marks every descriptor above stderr close-on-exec.
// Descriptors the broker opens itself are close-on-exec already, but the
// process that started it (sshd, a login manager, a CI runner) can leave
// others open without the flag, and Go keeps those across exec. A renderer
// that inherited one refuses to start, so the broker clears them first, before
// it starts any renderer.
func closeInheritedOnExec() error {
	if err := unix.CloseRange(3, ^uint(0), unix.CLOSE_RANGE_CLOEXEC); err != nil {
		return fmt.Errorf("mark inherited descriptors close-on-exec: %w", err)
	}
	return nil
}
