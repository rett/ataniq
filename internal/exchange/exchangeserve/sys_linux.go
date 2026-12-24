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

	"ataniq/internal/exchange/safefs"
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

// plainObjects walks clone/.git/objects by descriptors, never through a
// symlink, and returns [errNotPlain] for the first entry that is neither a
// regular file nor a real folder, or for folders nested deeper than
// [safefs.MaxDepth]. Any other error is the walk's own (a lead that changes
// the folder during the walk). It runs after the size walk has bounded the
// number of entries.
func plainObjects(clone string) error {
	fd, err := openDir(unix.AT_FDCWD, clone+"/.git/objects")
	if err != nil {
		if err == unix.ELOOP || err == unix.ENOTDIR {
			return errNotPlain
		}
		return err
	}
	return walkPlain(fd, 0)
}

func openDir(dirfd int, name string) (int, error) {
	for {
		fd, err := unix.Openat(dirfd, name, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		if err != unix.EINTR {
			return fd, err
		}
	}
}

// walkPlain checks the folder fd, which it closes, and the folders below it.
func walkPlain(fd, depth int) error {
	dir := os.NewFile(uintptr(fd), "objects")
	defer dir.Close()
	for {
		names, rerr := dir.Readdirnames(256)
		for _, n := range names {
			var st unix.Stat_t
			if err := unix.Fstatat(fd, n, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil {
				return err
			}
			switch st.Mode & unix.S_IFMT {
			case unix.S_IFREG:
			case unix.S_IFDIR:
				if depth+1 >= safefs.MaxDepth {
					return errNotPlain
				}
				cfd, err := openDir(fd, n)
				if err == unix.ELOOP || err == unix.ENOTDIR {
					return errNotPlain // swapped for a link or a file since the stat
				}
				if err != nil {
					return err
				}
				if err := walkPlain(cfd, depth+1); err != nil {
					return err
				}
			default:
				return errNotPlain
			}
		}
		if rerr == io.EOF {
			return nil
		}
		if rerr != nil {
			return rerr
		}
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
// 1 and /dev/null on 2, in blocking mode and inherited, marks every
// descriptor from 3 up close-on-exec, and replaces the process. It returns
// only when that fails, and then the caller's error stream is back on
// descriptor 2, so that the refusal reaches the journal.
func execFinal(argv, env []string, socket *os.File) error {
	fd := int(socket.Fd()) // also puts the descriptor in blocking mode
	sock, err := unix.FcntlInt(uintptr(fd), unix.F_DUPFD_CLOEXEC, 3)
	if err != nil {
		return err
	}
	defer unix.Close(sock)
	null, err := unix.Open("/dev/null", unix.O_WRONLY|unix.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	high, err := unix.FcntlInt(uintptr(null), unix.F_DUPFD_CLOEXEC, 3)
	unix.Close(null)
	if err != nil {
		return err
	}
	defer unix.Close(high)
	// The caller's error stream, kept close-on-exec for a failed start.
	saved, err := unix.FcntlInt(2, unix.F_DUPFD_CLOEXEC, 3)
	if err != nil {
		return err
	}
	defer unix.Close(saved)
	restore := func(err error) error {
		unix.Dup3(saved, 2, 0)
		return err
	}
	for _, d := range [][2]int{{sock, 0}, {sock, 1}, {high, 2}} {
		if err := unix.Dup3(d[0], d[1], 0); err != nil {
			return restore(err)
		}
	}
	cloexecFrom3()
	return restore(unix.Exec(argv[0], argv, env))
}

// maxScan bounds the fallback of [cloexecFrom3].
const maxScan = 1 << 16

// cloexecFrom3 marks every descriptor from 3 up close-on-exec, so that git
// inherits nothing but 0, 1 and 2: close_range with CLOSE_RANGE_CLOEXEC
// (Linux 5.11), else every open descriptor below the limit of open files,
// at most [maxScan].
func cloexecFrom3() {
	if unix.CloseRange(3, ^uint(0), unix.CLOSE_RANGE_CLOEXEC) == nil {
		return
	}
	top := uint64(maxScan)
	var rl unix.Rlimit
	if unix.Getrlimit(unix.RLIMIT_NOFILE, &rl) == nil && rl.Cur < top {
		top = rl.Cur
	}
	for fd := 3; uint64(fd) < top; fd++ {
		if flags, err := unix.FcntlInt(uintptr(fd), unix.F_GETFD, 0); err == nil && flags&unix.FD_CLOEXEC == 0 {
			unix.FcntlInt(uintptr(fd), unix.F_SETFD, flags|unix.FD_CLOEXEC)
		}
	}
}
