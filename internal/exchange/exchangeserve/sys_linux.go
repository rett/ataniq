//go:build linux

package exchangeserve

import (
	"os"

	"golang.org/x/sys/unix"
)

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
