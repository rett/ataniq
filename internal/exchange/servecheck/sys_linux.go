//go:build linux

package servecheck

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// ErrSocket is the refusal of [ConnectedSocket].
var ErrSocket = errors.New("servecheck: not one connected Unix stream socket")

// ErrTimeout is the error of the reader of [NewReader] when the time is up.
var ErrTimeout = errors.New("servecheck: the bytes did not come in time")

// ownerUID returns the owning user of a file from the result of os.Lstat.
func ownerUID(fi fs.FileInfo) (uint32, bool) {
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, false
	}
	return st.Uid, true
}

// ConnectedSocket checks that in and out are one socket (same device and
// inode), a Unix stream socket that is connected and is not a listening
// socket.
func ConnectedSocket(in, out *os.File) error {
	var a, b unix.Stat_t
	if fstat(in, &a) != nil || fstat(out, &b) != nil {
		return ErrSocket
	}
	if a.Mode&unix.S_IFMT != unix.S_IFSOCK || b.Mode&unix.S_IFMT != unix.S_IFSOCK || a.Dev != b.Dev || a.Ino != b.Ino {
		return ErrSocket
	}
	rc, err := in.SyscallConn()
	if err != nil {
		return ErrSocket
	}
	ok := false
	if err := rc.Control(func(fd uintptr) {
		domain, err1 := unix.GetsockoptInt(int(fd), unix.SOL_SOCKET, unix.SO_DOMAIN)
		typ, err2 := unix.GetsockoptInt(int(fd), unix.SOL_SOCKET, unix.SO_TYPE)
		listening, err3 := unix.GetsockoptInt(int(fd), unix.SOL_SOCKET, unix.SO_ACCEPTCONN)
		_, err4 := unix.Getpeername(int(fd))
		ok = err1 == nil && err2 == nil && err3 == nil && err4 == nil &&
			domain == unix.AF_UNIX && typ == unix.SOCK_STREAM && listening == 0
	}); err != nil {
		return ErrSocket
	}
	if !ok {
		return ErrSocket
	}
	return nil
}

func fstat(f *os.File, st *unix.Stat_t) error {
	rc, err := f.SyscallConn()
	if err != nil {
		return err
	}
	var serr error
	if err := rc.Control(func(fd uintptr) { serr = unix.Fstat(int(fd), st) }); err != nil {
		return err
	}
	return serr
}

// reader reads the socket with poll and read, so that the deadline holds
// whether the descriptor is in blocking mode or not, and nothing is read
// before the bytes are there.
type reader struct {
	f        *os.File
	deadline time.Time
}

// NewReader returns a reader of f that fails with [ErrTimeout] once the
// deadline has passed. A unit hands a connection over in blocking mode, which
// takes no deadline of the file, so the reader polls the descriptor with the
// time left before each read.
func NewReader(f *os.File, deadline time.Time) io.Reader {
	return &reader{f: f, deadline: deadline}
}

func (r *reader) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	rc, err := r.f.SyscallConn()
	if err != nil {
		return 0, err
	}
	var (
		n    int
		rerr error
	)
	if err := rc.Control(func(fd uintptr) { n, rerr = r.read(int(fd), p) }); err != nil {
		return 0, err
	}
	return n, rerr
}

func (r *reader) read(fd int, p []byte) (int, error) {
	for {
		left := time.Until(r.deadline)
		if left <= 0 {
			return 0, ErrTimeout
		}
		ms := int((left + time.Millisecond - 1) / time.Millisecond)
		fds := []unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}}
		ready, err := unix.Poll(fds, ms)
		if err == unix.EINTR || (err == nil && ready == 0) {
			continue
		}
		if err != nil {
			return 0, err
		}
		n, err := unix.Read(fd, p)
		switch {
		case err == unix.EINTR || err == unix.EAGAIN:
			continue
		case err != nil:
			return 0, err
		case n == 0:
			return 0, io.EOF
		}
		return n, nil
	}
}
