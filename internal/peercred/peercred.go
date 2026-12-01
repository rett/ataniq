package peercred

import (
	"errors"
	"net"
	"strings"
)

var (
	// ErrNotUnix means the connection is not a Unix-domain connection, so it
	// has no peer credentials.
	ErrNotUnix = errors.New("peercred: not a Unix connection")
	// ErrNoPidfd means the kernel gave no pidfd for the peer (SO_PEERPIDFD,
	// Linux 6.5), or the platform has none.
	ErrNoPidfd = errors.New("peercred: no pidfd for the peer")
	// ErrGone means the peer's process has exited, so its control group is
	// not known.
	ErrGone = errors.New("peercred: the peer process is gone")
	// ErrOtherNamespace means the peer's process is alive but is not visible
	// in the reader's pid namespace, so it has no process id there and its
	// control group cannot be read through /proc.
	ErrOtherNamespace = errors.New("peercred: the peer process is in another pid namespace")
	// ErrNoCgroup means the peer's control group could not be read as a
	// unified (version 2) path.
	ErrNoCgroup = errors.New("peercred: no unified control group path for the peer")
	// ErrNoSenderCredentials means data arrived without its sender's
	// credentials (SCM_CREDENTIALS), or with the kernel's empty answer for
	// data that was sent before the receiver asked for them.
	ErrNoSenderCredentials = errors.New("peercred: the data came without its sender's credentials")
)

// Sender is who wrote a message, as the kernel checked it when the message
// was sent: the sender's process ID (in the receiver's pid namespace), user
// and group. Unlike a [Peer], it names the process that wrote, not the one
// that made the connection or the listening socket.
type Sender struct {
	PID      int
	UID, GID uint32
}

// Peer is the other end of one connection, as the kernel recorded it when the
// connection was made.
type Peer interface {
	// UID is the peer's effective user id at that moment.
	UID() uint32
	// GID is the peer's effective group id at that moment.
	GID() uint32
	// PID is the peer's process id in the reader's pid namespace, as the
	// kernel recorded it when the connection was made. A pidfd keeps the
	// process record alive, not the number: once the process has exited and
	// been reaped the number can go to another process. So the number names
	// the peer only while the pidfd shows the process alive; callers must go
	// through the pidfd (as Cgroup does), and must not use the number alone
	// to signal or inspect the peer.
	PID() int
	// Pidfd is a descriptor for the peer's process, valid until Close. The
	// caller may duplicate it and must not close it. A fake without one
	// gives -1.
	Pidfd() int
	// Cgroup is the path of the peer's control group, read through the
	// pidfd, such as "/system.slice/example.service". It is an error that
	// matches [ErrGone] when the peer has exited and one that matches
	// [ErrOtherNamespace] when it is not visible in the reader's pid
	// namespace.
	Cgroup() (string, error)
	// Close releases the pidfd. It is safe to call more than once.
	Close() error
}

// Reader reads the peer of a connection.
type Reader interface {
	// Read returns the peer of c. It reads nothing from the connection and
	// refuses a closed or non-Unix connection. The caller closes the Peer.
	Read(c net.Conn) (Peer, error)
}

// Cred is the injected answer of a [Fake].
type Cred struct {
	UID, GID uint32
	PID      int
	// Cgroup is what the fake's Cgroup returns, unless CgroupErr is set.
	Cgroup    string
	CgroupErr error
}

// Fake is a [Reader] that ignores the connection and answers what it was
// given, for tests over net.Pipe. It is not safe for concurrent changes of
// its fields while it is read.
type Fake struct {
	// Cred is the peer every Read returns.
	Cred Cred
	// Err, when set, is what Read returns instead of a peer.
	Err error
	// ByConn answers for a particular connection before Cred does.
	ByConn map[net.Conn]Cred
}

// Read returns the injected peer, or Err.
func (f *Fake) Read(c net.Conn) (Peer, error) {
	if f.Err != nil {
		return nil, f.Err
	}
	if cred, ok := f.ByConn[c]; ok {
		return fakePeer{cred}, nil
	}
	return fakePeer{f.Cred}, nil
}

type fakePeer struct{ c Cred }

func (p fakePeer) UID() uint32             { return p.c.UID }
func (p fakePeer) GID() uint32             { return p.c.GID }
func (p fakePeer) PID() int                { return p.c.PID }
func (p fakePeer) Pidfd() int              { return -1 }
func (p fakePeer) Cgroup() (string, error) { return p.c.Cgroup, p.c.CgroupErr }
func (p fakePeer) Close() error            { return nil }

// ParseCgroup returns the unified (version 2) path in the text of a
// /proc/PID/cgroup file: the line that starts "0::". A path the kernel marks
// as deleted, and a file without such a line, give [ErrNoCgroup].
func ParseCgroup(text string) (string, error) {
	for _, line := range strings.Split(text, "\n") {
		path, ok := strings.CutPrefix(line, "0::")
		if !ok {
			continue
		}
		if !strings.HasPrefix(path, "/") || strings.HasSuffix(path, " (deleted)") {
			return "", ErrNoCgroup
		}
		return path, nil
	}
	return "", ErrNoCgroup
}
