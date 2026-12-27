package pushrequest

import (
	"errors"
	"io/fs"
	"syscall"

	"golang.org/x/sys/unix"
)

// oNoFollow makes an open refuse a link.
const oNoFollow = unix.O_NOFOLLOW

// ownerUID returns the owner of a file from the result of a Stat.
func ownerUID(fi fs.FileInfo) (uint32, bool) {
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, false
	}
	return st.Uid, true
}

// lockFile takes the lock of the file at path without waiting and returns the
// function that gives it back. The file is made when it is missing and never
// removed. The kernel gives the lock back when the process ends in any way.
// errBusy means that somebody else holds it.
func lockFile(path string) (func(), error) {
	fd, err := unix.Open(path, unix.O_RDWR|unix.O_CREAT|unix.O_NOFOLLOW|unix.O_CLOEXEC|unix.O_NONBLOCK, 0o600)
	if err != nil {
		return nil, err
	}
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		unix.Close(fd)
		return nil, err
	}
	if st.Mode&unix.S_IFMT != unix.S_IFREG || int(st.Uid) != unix.Geteuid() {
		unix.Close(fd)
		return nil, errors.New("the lock is not a plain file of the running user")
	}
	for {
		err = unix.Flock(fd, unix.LOCK_EX|unix.LOCK_NB)
		if err != unix.EINTR {
			break
		}
	}
	if err != nil {
		unix.Close(fd)
		if err == unix.EWOULDBLOCK {
			return nil, errBusy
		}
		return nil, err
	}
	return func() { unix.Close(fd) }, nil
}
