//go:build linux

package clientapi

import (
	"errors"
	"net"
	"os"
	"syscall"

	"golang.org/x/sys/unix"

	"ataniq/internal/peercred"
)

// statInfo is what the desk checks read of a file: the raw st_mode, so that
// the type and the set-id and sticky bits are all visible, and the owner.
type statInfo struct {
	Mode     uint32
	UID, GID uint32
}

func (s statInfo) isType(t uint32) bool { return s.Mode&unix.S_IFMT == t }

// perm is the permission bits with the set-id and sticky bits, which a check
// of an exact mode must see.
func (s statInfo) perm() uint32 { return s.Mode & 0o7777 }

// deskSys is the one seam between the desk checks and the system. The real
// one, [realSys], touches the file system and the process; a test replaces it
// to report root ownership for a file in a temporary folder. No exported field
// or option reaches it, so no caller can weaken the owner rules.
type deskSys interface {
	// OpenNoFollow opens path read-only without following a symbolic link at
	// its last element, and without blocking on a FIFO.
	OpenNoFollow(path string) (*os.File, error)
	// StatFile is fstat of an open file.
	StatFile(f *os.File) (statInfo, error)
	// Lstat is lstat of a path.
	Lstat(path string) (statInfo, error)

	// LookupEnv, Getpid and Geteuid are the process's environment, ID and
	// effective user, for the socket-activation variables.
	LookupEnv(key string) (string, bool)
	Getpid() int
	Geteuid() uint32
	// FstatFD is fstat of a descriptor.
	FstatFD(fd int) (statInfo, error)
	// SockInt is getsockopt of an integer option at SOL_SOCKET.
	SockInt(fd, opt int) (int, error)
	// SockName is getsockname of a Unix socket: the path of a pathname
	// address, an empty string for an unnamed one, and "@" and the name for an
	// abstract one.
	SockName(fd int) (string, error)
	// NewFile wraps an inherited descriptor in a file that the caller closes.
	NewFile(fd int, name string) *os.File
	// FileListener builds a listener on a duplicate of f's descriptor and
	// leaves f open. The listener must be a Unix listener, and closing it must
	// never unlink the socket's path.
	FileListener(f *os.File) (net.Listener, error)
	// SendGreeting writes b to an accepted connection as one message with
	// the process's own credentials (SCM_CREDENTIALS).
	SendGreeting(c net.Conn, b []byte) error
}

// realSys is the system itself.
type realSys struct{}

func (realSys) OpenNoFollow(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_CLOEXEC|syscall.O_NONBLOCK, 0)
}

func (realSys) StatFile(f *os.File) (statInfo, error) {
	fi, err := f.Stat()
	if err != nil {
		return statInfo{}, err
	}
	return statOf(fi.Sys())
}

func (realSys) Lstat(path string) (statInfo, error) {
	var st unix.Stat_t
	if err := unix.Lstat(path, &st); err != nil {
		return statInfo{}, &os.PathError{Op: "lstat", Path: path, Err: err}
	}
	return statInfo{Mode: uint32(st.Mode), UID: st.Uid, GID: st.Gid}, nil
}

func statOf(sys any) (statInfo, error) {
	st, ok := sys.(*syscall.Stat_t)
	if !ok {
		return statInfo{}, syscall.ENOTSUP
	}
	return statInfo{Mode: uint32(st.Mode), UID: st.Uid, GID: st.Gid}, nil
}

func (realSys) LookupEnv(key string) (string, bool) { return os.LookupEnv(key) }
func (realSys) Getpid() int                         { return os.Getpid() }
func (realSys) Geteuid() uint32                     { return uint32(os.Geteuid()) }

func (realSys) FstatFD(fd int) (statInfo, error) {
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		return statInfo{}, &os.PathError{Op: "fstat", Path: "descriptor", Err: err}
	}
	return statInfo{Mode: uint32(st.Mode), UID: st.Uid, GID: st.Gid}, nil
}

func (realSys) SockInt(fd, opt int) (int, error) {
	return unix.GetsockoptInt(fd, unix.SOL_SOCKET, opt)
}

func (realSys) SockName(fd int) (string, error) {
	sa, err := unix.Getsockname(fd)
	if err != nil {
		return "", err
	}
	un, ok := sa.(*unix.SockaddrUnix)
	if !ok {
		return "", errors.New("the socket's address is not a Unix address")
	}
	return un.Name, nil
}

func (realSys) NewFile(fd int, name string) *os.File { return os.NewFile(uintptr(fd), name) }

// FileListener makes the listener with net.FileListener, which duplicates the
// descriptor close-on-exec. A listener made from a file does not unlink its
// path when it closes, because the daemon did not make the path; the call
// that would change that is set to off here and is never set to on.
func (realSys) FileListener(f *os.File) (net.Listener, error) {
	l, err := net.FileListener(f)
	if err != nil {
		return nil, err
	}
	ul, ok := l.(*net.UnixListener)
	if !ok {
		l.Close()
		return nil, errors.New("the inherited descriptor is not a Unix listener")
	}
	ul.SetUnlinkOnClose(false)
	return ul, nil
}

// SendGreeting sends b with the credentials of this process, which the kernel
// checks, so that the desk broker learns which process serves it.
func (realSys) SendGreeting(c net.Conn, b []byte) error { return peercred.SendCredentials(c, b) }
