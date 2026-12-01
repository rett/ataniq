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

// dialTimeout bounds the connect to the daemon's socket, and greetingTimeout
// the wait for the daemon's greeting after it.
const dialTimeout = 5 * time.Second

var greetingTimeout = 5 * time.Second

// daemonGreeting is the daemon's first frame on the desk socket, which it
// sends with its own credentials (clientapi.DeskGreeting holds the same
// bytes).
const daemonGreeting = `{"protocol":"ataniq.client/2","greeting":"ataniq-desk"}` + "\n"

// dialUnix connects to the unix socket at path with SO_PASSCRED turned on
// before the connect, so that every byte the daemon sends arrives with its
// sender's credentials.
func dialUnix(path string) (net.Conn, error) {
	d := net.Dialer{Timeout: dialTimeout, Control: peercred.PassCredControl}
	return d.Dial("unix", path)
}

var (
	// errNotSystemSocket is returned when the socket's listener was not made
	// by root, as the system manager's socket unit makes it.
	errNotSystemSocket = errors.New("the desk socket was not made by the system manager (root)")
	// errNotDaemon is returned when the greeting was not sent by the
	// daemon's user.
	errNotDaemon = errors.New("the desk socket is not served by the daemon's user")
	// errNoGreeting is returned when the first bytes are not the greeting.
	errNoGreeting = errors.New("the daemon's first frame is not its greeting")
)

// connectDaemon dials the desk socket and authenticates both of its ends
// before it sends a byte. The socket's peer credentials, which the
// peer-credential leaf reads from the kernel, are those of the process that
// made the listener: they must be root's, the system manager's. They cannot
// name the daemon, which only inherited the socket, so the daemon proves
// itself by its first frame: the greeting, sent with its credentials
// (SCM_CREDENTIALS), which the kernel checks. The greeting's sender must be
// the daemon's user from the configuration, and its bytes exactly the
// greeting. A connection that fails any of this, including one that is not a
// unix one, one whose first frame came without credentials, and one where
// another byte came first, is closed unwritten.
func connectDaemon(dial func(string) (net.Conn, error), peers peercred.Reader, c conf) (net.Conn, error) {
	conn, err := dial(c.socket)
	if err != nil {
		return nil, fmt.Errorf("connect to the daemon: %w", err)
	}
	peer, err := peers.Read(conn)
	if err != nil {
		conn.Close()
		return nil, fmt.Errorf("the desk socket's credentials: %w", err)
	}
	uid := peer.UID()
	peer.Close()
	if uid != 0 {
		conn.Close()
		return nil, errNotSystemSocket
	}
	if err := awaitGreeting(conn, c.uid); err != nil {
		conn.Close()
		return nil, err
	}
	return conn, nil
}

// awaitGreeting reads the daemon's greeting, and nothing after it, within
// greetingTimeout, and checks that the daemon's user sent it.
func awaitGreeting(conn net.Conn, uid uint32) error {
	if err := conn.SetReadDeadline(time.Now().Add(greetingTimeout)); err != nil {
		return err
	}
	got, sender, err := peercred.ReadCredentialed(conn, len(daemonGreeting))
	switch {
	case err != nil:
		return fmt.Errorf("the daemon's greeting: %w", err)
	case sender.UID != uid:
		return errNotDaemon
	case string(got) != daemonGreeting:
		return errNoGreeting
	}
	return conn.SetReadDeadline(time.Time{})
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
