package agentegress

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"syscall"

	"golang.org/x/sys/unix"
)

// SocketName is the name of an agent's socket in its folder.
const SocketName = "egress.sock"

// entry identifies a socket's name in the folder.
type entry struct{ dev, ino uint64 }

// openFolder opens an agent's folder, checks that it is this user's with mode
// exactly 0700, and locks it: one agent at a time serves in a folder, for as
// long as the file is open.
func openFolder(path string) (*os.File, error) {
	fd, err := unix.Open(path, unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC|unix.O_RDONLY, 0)
	if err != nil {
		return nil, fmt.Errorf("agentegress: the folder %s: %w", path, err)
	}
	f := os.NewFile(uintptr(fd), path)
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		f.Close()
		return nil, fmt.Errorf("agentegress: the folder %s: %w", path, err)
	}
	if int(st.Uid) != os.Geteuid() || st.Mode&07777 != 0o700 {
		f.Close()
		return nil, fmt.Errorf("agentegress: the folder %s is not this user's own with mode 0700", path)
	}
	if err := unix.Flock(fd, unix.LOCK_EX|unix.LOCK_NB); err != nil {
		f.Close()
		return nil, fmt.Errorf("agentegress: the folder %s is in use: %w", path, err)
	}
	return f, nil
}

// socketPath names the socket through the open folder, so that it is made in
// the folder that was checked and a long path fits a socket address.
func socketPath(folder *os.File) string {
	return fmt.Sprintf("/proc/self/fd/%d/%s", folder.Fd(), SocketName)
}

// listenIn listens on the socket in folder with mode 0600.
func listenIn(folder *os.File) (net.Listener, entry, error) {
	if err := removeStale(folder); err != nil {
		return nil, entry{}, err
	}
	// The name takes its mode from the socket at the bind. A change by name
	// afterwards could reach another file, put there by the agent.
	lc := net.ListenConfig{Control: func(_, _ string, raw syscall.RawConn) error {
		var err error
		if cerr := raw.Control(func(fd uintptr) { err = unix.Fchmod(int(fd), 0o600) }); cerr != nil {
			return cerr
		}
		return err
	}}
	l, err := lc.Listen(context.Background(), "unix", socketPath(folder))
	if err != nil {
		return nil, entry{}, fmt.Errorf("agentegress: %w", err)
	}
	// Only removeOwn removes the name: it looks at what is there.
	l.(*net.UnixListener).SetUnlinkOnClose(false)
	var st unix.Stat_t
	err = unix.Fstatat(int(folder.Fd()), SocketName, &st, unix.AT_SYMLINK_NOFOLLOW)
	if err == nil && (st.Mode != unix.S_IFSOCK|0o600 || int(st.Uid) != os.Geteuid()) {
		err = errors.New("the new socket is not this user's own with mode 0600")
	}
	if err != nil {
		l.Close()
		return nil, entry{}, fmt.Errorf("agentegress: %w", err)
	}
	return l, entry{uint64(st.Dev), uint64(st.Ino)}, nil
}

// removeStale removes this user's socket that no process listens on any more,
// left by an agent that did not stop cleanly. It refuses anything else in the
// socket's place and leaves it there.
func removeStale(folder *os.File) error {
	var st unix.Stat_t
	err := unix.Fstatat(int(folder.Fd()), SocketName, &st, unix.AT_SYMLINK_NOFOLLOW)
	if errors.Is(err, unix.ENOENT) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("agentegress: %s: %w", SocketName, err)
	}
	if st.Mode&unix.S_IFMT != unix.S_IFSOCK || int(st.Uid) != os.Geteuid() {
		return fmt.Errorf("agentegress: %s in the folder is not this user's socket; it is left there", SocketName)
	}
	c, err := net.Dial("unix", socketPath(folder))
	if err == nil {
		c.Close()
		return fmt.Errorf("agentegress: another process listens on %s", SocketName)
	}
	if !errors.Is(err, unix.ECONNREFUSED) {
		return fmt.Errorf("agentegress: %s cannot be shown to be stale; it is left there: %w", SocketName, err)
	}
	if err := unix.Unlinkat(int(folder.Fd()), SocketName, 0); err != nil {
		return fmt.Errorf("agentegress: removing the stale %s: %w", SocketName, err)
	}
	return nil
}

// removeOwn removes the socket when its name still stands for id. A missing
// name is no error; anything else there is left.
func removeOwn(folder *os.File, id entry) error {
	var st unix.Stat_t
	err := unix.Fstatat(int(folder.Fd()), SocketName, &st, unix.AT_SYMLINK_NOFOLLOW)
	if errors.Is(err, unix.ENOENT) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("agentegress: %s: %w", SocketName, err)
	}
	if (entry{uint64(st.Dev), uint64(st.Ino)}) != id {
		return fmt.Errorf("agentegress: %s was replaced while the agent ran; it is left there", SocketName)
	}
	if err := unix.Unlinkat(int(folder.Fd()), SocketName, 0); err != nil {
		return fmt.Errorf("agentegress: removing %s: %w", SocketName, err)
	}
	return nil
}

// peerUID is the user of the process that made the connection c.
func peerUID(c net.Conn) (uint32, error) {
	uc, ok := c.(*net.UnixConn)
	if !ok {
		return 0, errors.New("agentegress: not a Unix connection")
	}
	raw, err := uc.SyscallConn()
	if err != nil {
		return 0, err
	}
	var cred *unix.Ucred
	if cerr := raw.Control(func(fd uintptr) { cred, err = unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED) }); cerr != nil {
		return 0, cerr
	}
	if err != nil {
		return 0, err
	}
	return cred.Uid, nil
}
