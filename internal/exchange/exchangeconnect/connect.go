package exchangeconnect

import (
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"sync/atomic"
	"time"

	"ataniq/internal/exchange/exchangewire"
	"ataniq/internal/peercred"
)

// maxSocketPath is the longest socket path: a Unix socket address holds 108
// bytes with the closing NUL.
const maxSocketPath = 107

// Limits are the time limits of one Run. A zero field is its default.
type Limits struct {
	// Dial bounds the connect; the default is 5 seconds.
	Dial time.Duration
	// Answer bounds the hello and the answer line; the default is 15
	// seconds.
	Answer time.Duration
	// Idle is the longest time without a byte in either direction of the
	// relay; the default is 120 seconds.
	Idle time.Duration
}

func (l Limits) withDefaults() Limits {
	if l.Dial <= 0 {
		l.Dial = 5 * time.Second
	}
	if l.Answer <= 0 {
		l.Answer = 15 * time.Second
	}
	if l.Idle <= 0 {
		l.Idle = 120 * time.Second
	}
	return l
}

// Config is the configuration of one Run. Socket, Project, Role and Measure
// are the command's; the other fields are for tests only (see the package
// documentation), and their zero value is the production value.
type Config struct {
	// Socket is the path of the serving side's socket.
	Socket string
	// Project and Role are the lead's names, sent in the hello.
	Project, Role string
	// Measure asks for the size instead of git's stream.
	Measure bool

	// WantFolderOwner is the user that must own the socket's folder. Test
	// only; zero means root.
	WantFolderOwner uint32
	// WantListener is the user that the listener must run as. Test only;
	// zero means root.
	WantListener uint32
	// Peer reads the listener's account. Test only; nil means the
	// system's reader (peercred.New).
	Peer peercred.Reader
	// Limits are the time limits. Test only; zero means the defaults.
	Limits Limits
}

// Run is the launcher: see the package documentation. stdin and stdout are
// git's stream in pack mode; stdout gets the number in measure mode.
func Run(cfg Config, stdin io.Reader, stdout, stderr io.Writer) int {
	if stderr == nil {
		stderr = io.Discard
	}
	mode := exchangewire.Pack
	if cfg.Measure {
		mode = exchangewire.Measure
	}
	hello, err := exchangewire.FormatHello(exchangewire.Hello{Mode: mode, Project: cfg.Project, Role: cfg.Role})
	if err != nil || stdout == nil || (!cfg.Measure && stdin == nil) {
		fmt.Fprintln(stderr, "ataniq-intake connect: usage: the project and the role must be names, and the streams set")
		return 2
	}
	refuse := func(code exchangewire.Code) int {
		fmt.Fprintf(stderr, "ataniq-intake connect: refused: %s\n", code)
		return 1
	}
	lim := cfg.Limits.withDefaults()

	if checkSocket(cfg.Socket, cfg.WantFolderOwner) != nil {
		return refuse(exchangewire.CodeSocket)
	}
	c, err := net.DialTimeout("unix", cfg.Socket, lim.Dial)
	if err != nil {
		return refuse(exchangewire.CodeConnect)
	}
	conn, ok := c.(*net.UnixConn)
	if !ok {
		c.Close()
		return refuse(exchangewire.CodeConnect)
	}
	defer conn.Close()
	reader := cfg.Peer
	if reader == nil {
		reader = systemPeer()
	}
	if !listenerIs(reader, conn, cfg.WantListener) {
		return refuse(exchangewire.CodePeer)
	}

	conn.SetDeadline(time.Now().Add(lim.Answer))
	// A failed write is not judged here: a serving side that refused
	// before it read the hello may have closed already, and its answer is
	// still there to read.
	conn.Write(hello)
	line, err := exchangewire.ReadLine(conn)
	if len(line) == 0 {
		return refuse(exchangewire.CodeNoAnswer)
	}
	if err != nil {
		return refuse(exchangewire.CodeReply)
	}
	a, err := exchangewire.ParseAnswer(line)
	switch {
	case err != nil:
		return refuse(exchangewire.CodeReply)
	case a.Kind == exchangewire.KindRefused:
		// ParseAnswer gives a code of the closed list only.
		return refuse(a.Code)
	case cfg.Measure && a.Kind == exchangewire.KindSize:
		if _, err := fmt.Fprintf(stdout, "%d\n", a.Size); err != nil {
			return 1
		}
		return 0
	case cfg.Measure || a.Kind != exchangewire.KindOK:
		return refuse(exchangewire.CodeReply)
	}
	conn.SetDeadline(time.Time{})
	switch relay(conn, stdin, stdout, lim.Idle) {
	case errIdle:
		return refuse(exchangewire.CodeIdle)
	case nil:
		return 0
	}
	return 1
}

// listenerIs reports whether the listener of conn runs as uid.
func listenerIs(r peercred.Reader, conn net.Conn, uid uint32) bool {
	p, err := r.Read(conn)
	if err != nil {
		return false
	}
	defer p.Close()
	return p.UID() == uid
}

var errSocket = errors.New("exchangeconnect: the socket is not the expected one")

// checkSocket checks the socket's path, its folder and its last name.
func checkSocket(path string, owner uint32) error {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path || len(path) > maxSocketPath {
		return errSocket
	}
	dir, err := os.Lstat(filepath.Dir(path))
	if err != nil || !dir.IsDir() || dir.Mode().Perm()&0o022 != 0 {
		return errSocket
	}
	if uid, ok := ownerUID(dir); !ok || uid != owner {
		return errSocket
	}
	fi, err := os.Lstat(path)
	if err != nil || fi.Mode().Type() != os.ModeSocket {
		return errSocket
	}
	return nil
}

var errIdle = errors.New("exchangeconnect: idle")

// relay copies stdin to conn and conn to stdout. The end of stdin closes the
// write side of conn. relay returns when the copy from conn has ended, after
// it closed stdout, without waiting for stdin: nil after a clean end, errIdle
// when no byte moved for idle, and the error of a copy that broke.
func relay(conn *net.UnixConn, stdin io.Reader, stdout io.Writer, idle time.Duration) error {
	var last atomic.Int64
	touch := func() { last.Store(time.Now().UnixNano()) }
	touch()

	down := make(chan error, 1)
	go func() {
		buf := make([]byte, 32<<10)
		for {
			n, err := conn.Read(buf)
			if n > 0 {
				touch()
				if _, werr := stdout.Write(buf[:n]); werr != nil {
					down <- werr
					return
				}
				touch()
			}
			if errors.Is(err, io.EOF) {
				down <- nil
				return
			}
			if err != nil {
				down <- err
				return
			}
		}
	}()
	go func() {
		buf := make([]byte, 32<<10)
		for {
			n, err := stdin.Read(buf)
			if n > 0 {
				touch()
				if _, werr := conn.Write(buf[:n]); werr != nil {
					return
				}
				touch()
			}
			if err != nil {
				conn.CloseWrite()
				return
			}
		}
	}()

	tick := min(idle/4, time.Second)
	if tick <= 0 {
		tick = time.Millisecond
	}
	ticker := time.NewTicker(tick)
	defer ticker.Stop()
	for {
		select {
		case err := <-down:
			closeWrite(stdout)
			conn.Close()
			return err
		case <-ticker.C:
			if time.Since(time.Unix(0, last.Load())) > idle {
				conn.Close()
				closeWrite(stdout)
				return errIdle
			}
		}
	}
}

// closeWrite closes the write side of w when w has one, or w itself.
func closeWrite(w io.Writer) {
	switch c := w.(type) {
	case interface{ CloseWrite() error }:
		c.CloseWrite()
	case io.Closer:
		c.Close()
	}
}
