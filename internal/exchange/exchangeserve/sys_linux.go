//go:build linux

package exchangeserve

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// errSocket is the refusal of the socket test.
var errSocket = errors.New("exchangeserve: not one connected Unix stream socket")

// errTimeout is the error of the hello reader when the time is up.
var errTimeout = errors.New("exchangeserve: the hello did not come in time")

// ownerUID returns the owning user of a file from the result of os.Lstat.
func ownerUID(fi fs.FileInfo) (uint32, bool) {
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, false
	}
	return st.Uid, true
}

// checkSocket is the real socket test: in and out are one socket (same
// device and inode), a Unix stream socket that is connected and is not a
// listening socket.
func checkSocket(in, out *os.File) error {
	var a, b unix.Stat_t
	if fstat(in, &a) != nil || fstat(out, &b) != nil {
		return errSocket
	}
	if a.Mode&unix.S_IFMT != unix.S_IFSOCK || b.Mode&unix.S_IFMT != unix.S_IFSOCK || a.Dev != b.Dev || a.Ino != b.Ino {
		return errSocket
	}
	rc, err := in.SyscallConn()
	if err != nil {
		return errSocket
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
		return errSocket
	}
	if !ok {
		return errSocket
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

// mountReadOnly reports whether the mount of path has the read-only flag.
func mountReadOnly(path string) (bool, error) {
	var st unix.Statfs_t
	for {
		err := unix.Statfs(path, &st)
		if err == unix.EINTR {
			continue
		}
		if err != nil {
			return false, err
		}
		return st.Flags&unix.ST_RDONLY != 0, nil
	}
}

// helloReader reads the socket with poll and read, so that the deadline
// holds whether the descriptor is in blocking mode or not, and nothing is
// read before the bytes are there.
type helloReader struct {
	f        *os.File
	deadline time.Time
}

func newHelloReader(f *os.File, deadline time.Time) io.Reader {
	return &helloReader{f: f, deadline: deadline}
}

func (r *helloReader) Read(p []byte) (int, error) {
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

func (r *helloReader) read(fd int, p []byte) (int, error) {
	for {
		left := time.Until(r.deadline)
		if left <= 0 {
			return 0, errTimeout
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

// executable reports whether the program at path is there and may be
// executed by this process.
func executable(path string) error {
	for {
		err := unix.Access(path, unix.X_OK)
		if err != unix.EINTR {
			return err
		}
	}
}

// execFinal is the real final step. It puts the socket on descriptors 0 and
// 1 and /dev/null on 2, in blocking mode and inherited, and replaces the
// process. It returns only when that fails.
func execFinal(argv, env []string, socket *os.File) error {
	fd := int(socket.Fd()) // also puts the descriptor in blocking mode
	sock, err := unix.FcntlInt(uintptr(fd), unix.F_DUPFD_CLOEXEC, 3)
	if err != nil {
		return err
	}
	null, err := unix.Open("/dev/null", unix.O_WRONLY|unix.O_CLOEXEC, 0)
	if err != nil {
		unix.Close(sock)
		return err
	}
	high, err := unix.FcntlInt(uintptr(null), unix.F_DUPFD_CLOEXEC, 3)
	unix.Close(null)
	if err != nil {
		unix.Close(sock)
		return err
	}
	for _, d := range [][2]int{{sock, 0}, {sock, 1}, {high, 2}} {
		if err := unix.Dup3(d[0], d[1], 0); err != nil {
			unix.Close(sock)
			unix.Close(high)
			return err
		}
	}
	unix.Close(sock)
	unix.Close(high)
	return unix.Exec(argv[0], argv, env)
}
