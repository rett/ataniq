package ownsocket

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"sync"
	"syscall"

	"golang.org/x/sys/unix"
)

// entry identifies a socket's name in the folder.
type entry struct{ dev, ino uint64 }

// Socket is a listening socket and its folder.
type Socket struct {
	net.Listener
	folder *os.File
	name   string
	id     entry

	closing  sync.Once
	closeErr error
}

// Listen listens on the socket name in the existing folder at path, and locks
// the folder until Close: a second Listen there fails with EWOULDBLOCK. It
// removes this user's socket that no process listens on any more, and refuses
// anything else in the socket's place.
func Listen(path, name string) (*Socket, error) {
	folder, err := openFolder(path)
	if err != nil {
		return nil, err
	}
	s := &Socket{folder: folder, name: name}
	if err = unix.Flock(int(folder.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		err = fmt.Errorf("the folder %s is in use: %w", path, err)
	} else {
		err = s.listen()
	}
	if err != nil {
		folder.Close()
		return nil, err
	}
	return s, nil
}

// Close stops listening, removes the socket and gives the folder free. It
// leaves what another put in the socket's place, and says so.
func (s *Socket) Close() error {
	s.closing.Do(func() {
		s.Listener.Close()
		s.closeErr = s.removeOwn()
		s.folder.Close()
	})
	return s.closeErr
}

// Dial connects to the socket name in the folder at path. Without a listener
// the error is ENOENT or ECONNREFUSED.
func Dial(ctx context.Context, path, name string) (*net.UnixConn, error) {
	folder, err := openFolder(path)
	if err != nil {
		return nil, err
	}
	defer folder.Close()
	if _, err := ownSocket(folder, name); err != nil {
		return nil, err
	}
	var d net.Dialer
	c, err := d.DialContext(ctx, "unix", socketPath(folder, name))
	if err != nil {
		return nil, err
	}
	return c.(*net.UnixConn), nil
}

// openFolder opens a folder and checks that it is this user's with mode
// exactly 0700.
func openFolder(path string) (*os.File, error) {
	fd, err := unix.Openat2(unix.AT_FDCWD, path, &unix.OpenHow{
		Flags:   unix.O_RDONLY | unix.O_DIRECTORY | unix.O_CLOEXEC,
		Resolve: unix.RESOLVE_NO_SYMLINKS,
	})
	if err != nil {
		return nil, fmt.Errorf("the folder %s: %w", path, err)
	}
	f := os.NewFile(uintptr(fd), path)
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		f.Close()
		return nil, fmt.Errorf("the folder %s: %w", path, err)
	}
	if int(st.Uid) != os.Geteuid() || st.Mode&07777 != 0o700 {
		f.Close()
		return nil, fmt.Errorf("the folder %s is not this user's own with mode 0700", path)
	}
	return f, nil
}

// socketPath names the socket through the open folder, so that it is the one in
// the folder that was checked and a long path fits a socket address.
func socketPath(folder *os.File, name string) string {
	return fmt.Sprintf("/proc/self/fd/%d/%s", folder.Fd(), name)
}

// ownSocket checks that name is this user's socket with mode 0600.
func ownSocket(folder *os.File, name string) (entry, error) {
	var st unix.Stat_t
	if err := unix.Fstatat(int(folder.Fd()), name, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return entry{}, fmt.Errorf("%s: %w", name, err)
	}
	if st.Mode != unix.S_IFSOCK|0o600 || int(st.Uid) != os.Geteuid() {
		return entry{}, fmt.Errorf("%s is not this user's own socket with mode 0600", name)
	}
	return entry{uint64(st.Dev), uint64(st.Ino)}, nil
}

func (s *Socket) listen() error {
	if err := s.removeStale(); err != nil {
		return err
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
	l, err := lc.Listen(context.Background(), "unix", socketPath(s.folder, s.name))
	if err != nil {
		return err
	}
	// Only removeOwn removes the name: it looks at what is there.
	l.(*net.UnixListener).SetUnlinkOnClose(false)
	if s.id, err = ownSocket(s.folder, s.name); err != nil {
		l.Close()
		return err
	}
	s.Listener = l
	return nil
}

// removeStale removes this user's socket that no process listens on any more,
// left by a process that did not stop cleanly. It refuses anything else in the
// socket's place and leaves it there.
func (s *Socket) removeStale() error {
	var st unix.Stat_t
	err := unix.Fstatat(int(s.folder.Fd()), s.name, &st, unix.AT_SYMLINK_NOFOLLOW)
	if errors.Is(err, unix.ENOENT) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("%s: %w", s.name, err)
	}
	if st.Mode&unix.S_IFMT != unix.S_IFSOCK || int(st.Uid) != os.Geteuid() {
		return fmt.Errorf("%s in the folder is not this user's socket; it is left there", s.name)
	}
	c, err := net.Dial("unix", socketPath(s.folder, s.name))
	if err == nil {
		c.Close()
		return fmt.Errorf("another process listens on %s", s.name)
	}
	if !errors.Is(err, unix.ECONNREFUSED) {
		return fmt.Errorf("%s cannot be shown to be stale; it is left there: %w", s.name, err)
	}
	if err := unix.Unlinkat(int(s.folder.Fd()), s.name, 0); err != nil {
		return fmt.Errorf("removing the stale %s: %w", s.name, err)
	}
	return nil
}

// removeOwn removes the socket when its name still stands for it. A missing
// name is no error; anything else there is left.
func (s *Socket) removeOwn() error {
	var st unix.Stat_t
	err := unix.Fstatat(int(s.folder.Fd()), s.name, &st, unix.AT_SYMLINK_NOFOLLOW)
	if errors.Is(err, unix.ENOENT) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("%s: %w", s.name, err)
	}
	if (entry{uint64(st.Dev), uint64(st.Ino)}) != s.id {
		return fmt.Errorf("%s was replaced in the meantime; it is left there", s.name)
	}
	if err := unix.Unlinkat(int(s.folder.Fd()), s.name, 0); err != nil {
		return fmt.Errorf("removing %s: %w", s.name, err)
	}
	return nil
}

// PeerUID is the user of the process at the other end of c: the one that
// connected, or for the connecting side the one that listens.
func PeerUID(c net.Conn) (uint32, error) {
	uc, ok := c.(*net.UnixConn)
	if !ok {
		return 0, errors.New("not a Unix connection")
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
