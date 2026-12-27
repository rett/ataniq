//go:build linux

package mailboxconnect

import (
	"errors"
	"os"

	"golang.org/x/sys/unix"
)

// errFile is the refusal of [openPlain].
var errFile = errors.New("mailboxconnect: not a plain file of this account")

// openPlain opens a plain file of the calling account. A link at the last name
// is not followed, and the open does not wait for a FIFO.
func openPlain(path string) (*os.File, error) {
	fd, err := -1, error(unix.EINTR)
	for err == unix.EINTR {
		fd, err = unix.Open(path, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_NOCTTY|unix.O_CLOEXEC, 0)
	}
	if err != nil {
		return nil, errFile
	}
	var st unix.Stat_t
	if unix.Fstat(fd, &st) != nil || st.Mode&unix.S_IFMT != unix.S_IFREG || int64(st.Uid) != int64(os.Geteuid()) {
		unix.Close(fd)
		return nil, errFile
	}
	return os.NewFile(uintptr(fd), path), nil
}
