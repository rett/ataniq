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

// lockWorkDir takes the lock of the folder at path without waiting and returns
// the function that gives it back. The kernel gives it back when the process
// ends in any way. errBusy means that a start that lives holds it, and
// fs.ErrNotExist that another start removed the folder meanwhile.
func lockWorkDir(path string) (func(), error) {
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	fail := func(err error) (func(), error) {
		unix.Close(fd)
		return nil, err
	}
	if err := flock(fd); err != nil {
		return fail(err)
	}
	var open, there unix.Stat_t
	if err := unix.Fstat(fd, &open); err != nil {
		return fail(err)
	}
	if err := unix.Lstat(path, &there); err != nil {
		return fail(err)
	}
	if open.Dev != there.Dev || open.Ino != there.Ino {
		return fail(fs.ErrNotExist)
	}
	return func() { release(fd) }, nil
}

// flock locks an open file without waiting. errBusy means that somebody else
// holds the lock.
func flock(fd int) error {
	for {
		switch err := unix.Flock(fd, unix.LOCK_EX|unix.LOCK_NB); err {
		case unix.EINTR:
		case unix.EWOULDBLOCK:
			return errBusy
		default:
			return err
		}
	}
}

// release gives a lock back and closes its file. Closing alone is not enough:
// a process that is just being started holds a copy of the open file until its
// own program begins, and the lock would last as long as that copy.
func release(fd int) {
	_ = unix.Flock(fd, unix.LOCK_UN)
	unix.Close(fd)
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
	if err := flock(fd); err != nil {
		unix.Close(fd)
		return nil, err
	}
	return func() { release(fd) }, nil
}
