package launcher

import (
	"os"

	"golang.org/x/sys/unix"
)

// handoff returns a duplicate of f's descriptor whose mode is non-blocking when
// nonblock is true and blocking otherwise, for the stdio of a unit's start.
//
// The mode belongs to the open file description, which the duplicate shares
// with f and, once the start is made, with the holder or the workload: setting
// it on the duplicate sets it for all of them. The descriptor is taken through
// f.SyscallConn, never f.Fd, which puts a pipe or an opened file back in
// blocking mode. The duplicate is wrapped only after its mode is set, and a
// file made by os.NewFile is never switched by Fd, which os/exec calls for
// every file it hands down: the mode stays as set whatever Config.PTY
// returned. The caller closes both files after the start call.
func handoff(f *os.File, nonblock bool) (*os.File, error) {
	rc, err := f.SyscallConn()
	if err != nil {
		return nil, err
	}
	nfd := -1
	var dupErr error
	if err := rc.Control(func(fd uintptr) {
		nfd, dupErr = unix.FcntlInt(fd, unix.F_DUPFD_CLOEXEC, 0)
	}); err != nil {
		if nfd >= 0 {
			unix.Close(nfd)
		}
		return nil, err
	}
	if dupErr != nil {
		return nil, dupErr
	}
	if err := unix.SetNonblock(nfd, nonblock); err != nil {
		unix.Close(nfd)
		return nil, err
	}
	return os.NewFile(uintptr(nfd), f.Name()), nil
}
