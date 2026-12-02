//go:build linux

package serve

import (
	"errors"
	"fmt"
	"net"
	"os"

	"golang.org/x/sys/unix"
)

// openRuntimeDir opens the runtime folder and checks it on the descriptor, so
// that what was checked is what the sockets are made in: a directory (a
// symlink is refused), owned by this user, with mode exactly 0700. The caller
// closes the descriptor.
func openRuntimeDir(dir string) (int, error) {
	fd, err := unix.Open(dir, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		switch {
		case errors.Is(err, unix.ELOOP) || errors.Is(err, unix.ENOTDIR):
			return -1, fmt.Errorf("serve: the runtime folder %s is a symlink or not a directory", dir)
		case errors.Is(err, unix.ENOENT):
			return -1, fmt.Errorf("serve: the runtime folder %s does not exist", dir)
		}
		return -1, fmt.Errorf("serve: open the runtime folder %s: %w", dir, err)
	}
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		unix.Close(fd)
		return -1, fmt.Errorf("serve: stat the runtime folder %s: %w", dir, err)
	}
	if st.Mode&unix.S_IFMT != unix.S_IFDIR || int(st.Uid) != os.Geteuid() {
		unix.Close(fd)
		return -1, fmt.Errorf("serve: the runtime folder %s is not a directory of this user", dir)
	}
	if perm := st.Mode & 0o7777; perm != 0o700 {
		unix.Close(fd)
		return -1, fmt.Errorf("serve: the runtime folder %s has mode %04o, want 0700", dir, perm)
	}
	return fd, nil
}

// listenIn makes the socket name in the folder dirfd with mode 0600 and
// returns its listener. A stale socket of this user is removed first; anything
// else of that name is an error. The socket is bound, set to 0600 and only
// then made to listen, so that no connection is possible while its mode is the
// umask's; the folder is 0700 besides. The path is made through
// /proc/self/fd, which keeps it short (a socket path has about 100 bytes) and
// ties it to the folder that was checked.
func listenIn(dirfd int, name string) (*net.UnixListener, error) {
	var st unix.Stat_t
	switch err := unix.Fstatat(dirfd, name, &st, unix.AT_SYMLINK_NOFOLLOW); {
	case err == nil:
		if st.Mode&unix.S_IFMT != unix.S_IFSOCK || int(st.Uid) != os.Geteuid() {
			return nil, fmt.Errorf("serve: %s exists and is not a socket of this user", name)
		}
		if err := unix.Unlinkat(dirfd, name, 0); err != nil {
			return nil, fmt.Errorf("serve: remove the stale socket %s: %w", name, err)
		}
	case errors.Is(err, unix.ENOENT):
	default:
		return nil, fmt.Errorf("serve: stat %s: %w", name, err)
	}
	return bindListen(dirfd, name, 0o600, nil)
}

// listenEnrolled makes the socket name in ctl/ (dirfd) for a managed holder:
// mode 0660, owned by this user, in the group gid that the setgid folder gives
// it. ctl/ was empty when it was opened, so the name is not removed first: a
// name that exists is an error of the bind. As with listenIn, nothing listens
// until the socket has been set to its mode and checked.
func listenEnrolled(dirfd int, name string, gid uint32) (*net.UnixListener, error) {
	return bindListen(dirfd, name, 0o660, func(st *unix.Stat_t) error {
		if st.Mode&unix.S_IFMT != unix.S_IFSOCK || int(st.Uid) != os.Geteuid() || st.Gid != gid {
			return fmt.Errorf("serve: the socket %s is not a socket of this user in the daemon's group", name)
		}
		return nil
	})
}

// bindListen binds the socket name below dirfd through /proc/self/fd, sets it
// to mode, checks its fstatat (and, when extra is not nil, with extra), and
// only then listens. The socket file is unlinked on any failure after the
// bind.
func bindListen(dirfd int, name string, mode uint32, extra func(*unix.Stat_t) error) (*net.UnixListener, error) {
	var st unix.Stat_t
	fd, err := unix.Socket(unix.AF_UNIX, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		return nil, fmt.Errorf("serve: socket: %w", err)
	}
	fail := func(err error) (*net.UnixListener, error) {
		unix.Close(fd)
		_ = unix.Unlinkat(dirfd, name, 0)
		return nil, err
	}
	if err := unix.Bind(fd, &unix.SockaddrUnix{Name: fmt.Sprintf("/proc/self/fd/%d/%s", dirfd, name)}); err != nil {
		unix.Close(fd)
		return nil, fmt.Errorf("serve: bind %s: %w", name, err)
	}
	if err := unix.Fchmodat(dirfd, name, mode, 0); err != nil {
		return fail(fmt.Errorf("serve: chmod %s: %w", name, err))
	}
	if err := unix.Fstatat(dirfd, name, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil || st.Mode&0o7777 != mode {
		return fail(fmt.Errorf("serve: the socket %s does not have mode %04o", name, mode))
	}
	if extra != nil {
		if err := extra(&st); err != nil {
			return fail(err)
		}
	}
	if err := unix.Listen(fd, 16); err != nil {
		return fail(fmt.Errorf("serve: listen %s: %w", name, err))
	}
	f := os.NewFile(uintptr(fd), name)
	ln, err := net.FileListener(f)
	f.Close()
	if err != nil {
		_ = unix.Unlinkat(dirfd, name, 0)
		return nil, fmt.Errorf("serve: listen %s: %w", name, err)
	}
	ul, isUnix := ln.(*net.UnixListener)
	if !isUnix {
		ln.Close()
		_ = unix.Unlinkat(dirfd, name, 0)
		return nil, fmt.Errorf("serve: %s is not a unix listener", name)
	}
	ul.SetUnlinkOnClose(false)
	return ul, nil
}
