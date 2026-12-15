package ipc

import (
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
)

// The sockets of the broker are made by the system manager, which passes
// them in by name (FileDescriptorName= of the socket units). The broker takes
// each descriptor, checks it and the folders above its path, and only then
// builds a listener on a duplicate of it. Nothing here binds, listens on a
// path, creates, changes the mode or owner of, or removes a file but Listen,
// which is for tests.
const (
	// GateFDName is the name of the gate socket's descriptor, the
	// FileDescriptorName= of the broker's socket unit.
	GateFDName = "ataniq-render"
	// OperatorFDName is the name of the operator socket's descriptor.
	OperatorFDName = "ataniq-render-operator"

	// listenFDsStart is SD_LISTEN_FDS_START, the first inherited descriptor.
	listenFDsStart = 3
	// maxListenFDs bounds LISTEN_FDS.
	maxListenFDs = 16
	// maxSocketPath is the longest path a Unix socket address holds.
	maxSocketPath = 107

	// gateFolderMode is the permission bits of the gate socket's folder,
	// root's and the gate group's; the set-group-ID bit is allowed beside
	// them. The socket in it is 0660 (the system manager's SocketMode=).
	gateFolderMode = 0o750
	// operatorSocketMode is the exact permission bits of the operator
	// socket: root alone reads and writes it.
	operatorSocketMode = 0o600
)

// statInfo is what the checks read of a file: the raw st_mode and the owner.
type statInfo struct {
	Mode     uint32
	UID, GID uint32
}

func (s statInfo) isType(t uint32) bool { return s.Mode&unix.S_IFMT == t }
func (s statInfo) perm() uint32         { return s.Mode & 0o7777 }

// sys is the one seam between the socket checks and the system. A test
// replaces it to report root ownership; no exported option reaches it.
type sys interface {
	LookupEnv(key string) (string, bool)
	Getpid() int
	// FstatFD is fstat of a descriptor; Lstat is lstat of a path.
	FstatFD(fd int) (statInfo, error)
	Lstat(path string) (statInfo, error)
	// SockInt is getsockopt of an integer option at SOL_SOCKET.
	SockInt(fd, opt int) (int, error)
	// SockName is the path of a pathname address, "" for an unnamed one and
	// "@" and the name for an abstract one.
	SockName(fd int) (string, error)
	// Listener builds a Unix listener on a duplicate of fd, closes fd, and
	// never unlinks the socket's path when the listener closes.
	Listener(fd int, name string) (net.Listener, error)
}

type realSys struct{}

func (realSys) LookupEnv(key string) (string, bool) { return os.LookupEnv(key) }
func (realSys) Getpid() int                         { return os.Getpid() }

func (realSys) FstatFD(fd int) (statInfo, error) {
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		return statInfo{}, &os.PathError{Op: "fstat", Path: "descriptor", Err: err}
	}
	return statInfo{Mode: st.Mode, UID: st.Uid, GID: st.Gid}, nil
}

func (realSys) Lstat(path string) (statInfo, error) {
	var st unix.Stat_t
	if err := unix.Lstat(path, &st); err != nil {
		return statInfo{}, &os.PathError{Op: "lstat", Path: path, Err: err}
	}
	return statInfo{Mode: st.Mode, UID: st.Uid, GID: st.Gid}, nil
}

func (realSys) SockInt(fd, opt int) (int, error) { return unix.GetsockoptInt(fd, unix.SOL_SOCKET, opt) }

func (realSys) SockName(fd int) (string, error) {
	sa, err := unix.Getsockname(fd)
	if err != nil {
		return "", err
	}
	un, ok := sa.(*unix.SockaddrUnix)
	if !ok {
		return "", errors.New("the socket's address is not a Unix address")
	}
	return un.Name, nil
}

func (realSys) Listener(fd int, name string) (net.Listener, error) {
	f := os.NewFile(uintptr(fd), name)
	if f == nil {
		return nil, errors.New("the descriptor cannot be taken")
	}
	defer f.Close()
	l, err := net.FileListener(f)
	if err != nil {
		return nil, err
	}
	ul, ok := l.(*net.UnixListener)
	if !ok {
		l.Close()
		return nil, errors.New("the descriptor is not a Unix listener")
	}
	ul.SetUnlinkOnClose(false)
	return ul, nil
}

// InheritedGate takes the gate socket: the descriptor the system manager
// passed in as GateFDName. The descriptor must be a listening Unix stream
// socket whose inode root owns, bound to exactly socketPath; the socket's
// folder must be a real folder of root and the gate group with mode 0750
// (2750 too), and every folder above it a real folder of root that group and
// others cannot write. The socket's path itself is never looked up: the
// broker is not in the gate group and cannot search the folder. A refusal
// makes no listener and leaves the descriptor as it was. The activation
// variables stay in the environment, for the caller that takes both sockets
// and then unsets them.
func InheritedGate(socketPath string, gateGID uint32) (net.Listener, error) {
	return inheritedGate(realSys{}, socketPath, gateGID)
}

func inheritedGate(s sys, socketPath string, gateGID uint32) (net.Listener, error) {
	return takeInherited(s, GateFDName, func(fd int) error {
		if gateGID == 0 {
			return errors.New("ipc: the gate group is 0")
		}
		if err := checkInheritedSocket(s, fd, socketPath); err != nil {
			return err
		}
		dir := filepath.Dir(socketPath)
		folder, err := s.Lstat(dir)
		switch {
		case err != nil:
			return err
		case !folder.isType(unix.S_IFDIR):
			return fmt.Errorf("ipc: %s is not a real folder", dir)
		case folder.UID != 0:
			return fmt.Errorf("ipc: %s is not owned by root", dir)
		case folder.GID != gateGID:
			return fmt.Errorf("ipc: %s is not in the gate group", dir)
		case folder.perm()&^0o2000 != gateFolderMode:
			return fmt.Errorf("ipc: %s has mode %04o, not %04o", dir, folder.perm(), gateFolderMode)
		}
		return checkRootAncestors(s, filepath.Dir(dir))
	})
}

// InheritedOperator takes root's operator socket: the descriptor the system
// manager passed in as OperatorFDName, checked as InheritedGate checks the
// gate's, and its path: a socket (not a link to one) of root and group 0
// with mode exactly 0600, in a real folder of root and group 0 that group
// and others cannot write, every folder above it a real folder of root that
// group and others cannot write.
func InheritedOperator(socketPath string) (net.Listener, error) {
	return inheritedOperator(realSys{}, socketPath)
}

func inheritedOperator(s sys, socketPath string) (net.Listener, error) {
	return takeInherited(s, OperatorFDName, func(fd int) error {
		if err := checkInheritedSocket(s, fd, socketPath); err != nil {
			return err
		}
		st, err := s.Lstat(socketPath)
		switch {
		case err != nil:
			return err
		case !st.isType(unix.S_IFSOCK):
			return fmt.Errorf("ipc: %s is not a socket", socketPath)
		case st.UID != 0 || st.GID != 0:
			return fmt.Errorf("ipc: %s is not root's", socketPath)
		case st.perm() != operatorSocketMode:
			return fmt.Errorf("ipc: %s has mode %04o, not %04o", socketPath, st.perm(), operatorSocketMode)
		}
		dir := filepath.Dir(socketPath)
		folder, err := s.Lstat(dir)
		switch {
		case err != nil:
			return err
		case !folder.isType(unix.S_IFDIR):
			return fmt.Errorf("ipc: %s is not a real folder", dir)
		case folder.UID != 0 || folder.GID != 0:
			return fmt.Errorf("ipc: %s is not root's", dir)
		case folder.Mode&0o022 != 0:
			return fmt.Errorf("ipc: %s is writable by group or others", dir)
		}
		return checkRootAncestors(s, filepath.Dir(dir))
	})
}

// takeInherited finds the descriptor named name, runs check on it, and only
// then builds the listener.
func takeInherited(s sys, name string, check func(fd int) error) (net.Listener, error) {
	fd, err := inheritedFD(s, name)
	if err != nil {
		return nil, err
	}
	if err := check(fd); err != nil {
		return nil, err
	}
	l, err := s.Listener(fd, name)
	if err != nil {
		return nil, fmt.Errorf("ipc: the inherited descriptor is not a usable listener: %w", err)
	}
	return l, nil
}

// inheritedFD finds the descriptor named name in the activation variables:
// LISTEN_PID must be this process's, LISTEN_FDS a canonical decimal from 1
// to 16, and LISTEN_FDNAMES exactly that many names, name once.
func inheritedFD(s sys, name string) (int, error) {
	pidText, ok := s.LookupEnv("LISTEN_PID")
	if !ok {
		return 0, errors.New("ipc: LISTEN_PID is not set")
	}
	if pid, ok := canonicalUint(pidText, 1, 1<<31-1); !ok || int(pid) != s.Getpid() {
		return 0, errors.New("ipc: LISTEN_PID is not this process's ID")
	}
	fdsText, ok := s.LookupEnv("LISTEN_FDS")
	if !ok {
		return 0, errors.New("ipc: LISTEN_FDS is not set")
	}
	n, ok := canonicalUint(fdsText, 1, maxListenFDs)
	if !ok {
		return 0, fmt.Errorf("ipc: LISTEN_FDS is not a canonical decimal from 1 to %d", maxListenFDs)
	}
	namesText, ok := s.LookupEnv("LISTEN_FDNAMES")
	if !ok {
		return 0, errors.New("ipc: LISTEN_FDNAMES is not set")
	}
	names := strings.Split(namesText, ":")
	if uint64(len(names)) != n {
		return 0, errors.New("ipc: LISTEN_FDNAMES does not hold one name per descriptor")
	}
	index := -1
	for i, got := range names {
		if got != name {
			continue
		}
		if index >= 0 {
			return 0, fmt.Errorf("ipc: the descriptor name %q appears twice", name)
		}
		index = i
	}
	if index < 0 {
		return 0, fmt.Errorf("ipc: no inherited descriptor is named %q", name)
	}
	return listenFDsStart + index, nil
}

// canonicalUint reads a decimal with no sign and no leading zero within
// [lo, hi].
func canonicalUint(s string, lo, hi uint64) (uint64, bool) {
	if s == "" || len(s) > 10 || (len(s) > 1 && s[0] == '0') {
		return 0, false
	}
	var n uint64
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, false
		}
		n = n*10 + uint64(s[i]-'0')
	}
	return n, n >= lo && n <= hi
}

// cleanSocketPath checks that path is clean, absolute and fits a Unix
// socket address.
func cleanSocketPath(path string) error {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path || path == "/" {
		return fmt.Errorf("ipc: the socket path %q is not a clean absolute path", path)
	}
	if len(path) > maxSocketPath {
		return fmt.Errorf("ipc: the socket path is %d bytes, over the %d a Unix socket address holds", len(path), maxSocketPath)
	}
	return nil
}

// checkInheritedSocket checks an inherited descriptor: a socket whose own
// inode root owns (the system manager made it), a listening Unix stream
// socket, bound to exactly socketPath.
func checkInheritedSocket(s sys, fd int, socketPath string) error {
	if err := cleanSocketPath(socketPath); err != nil {
		return err
	}
	st, err := s.FstatFD(fd)
	switch {
	case err != nil:
		return err
	case !st.isType(unix.S_IFSOCK):
		return errors.New("ipc: the inherited descriptor is not a socket")
	case st.UID != 0:
		return errors.New("ipc: the inherited socket was not made by root")
	}
	for _, want := range []struct {
		opt, val int
		what     string
	}{
		{unix.SO_DOMAIN, unix.AF_UNIX, "a Unix-domain socket"},
		{unix.SO_TYPE, unix.SOCK_STREAM, "a stream socket"},
		{unix.SO_ACCEPTCONN, 1, "a listening socket"},
	} {
		got, err := s.SockInt(fd, want.opt)
		if err != nil {
			return err
		}
		if got != want.val {
			return fmt.Errorf("ipc: the inherited descriptor is not %s", want.what)
		}
	}
	name, err := s.SockName(fd)
	switch {
	case err != nil:
		return err
	case name != socketPath:
		return errors.New("ipc: the inherited socket is not bound to its path")
	}
	return nil
}

// checkRootAncestors checks dir and every folder above it: a real folder of
// root that group and others cannot write.
func checkRootAncestors(s sys, dir string) error {
	for d := dir; ; d = filepath.Dir(d) {
		st, err := s.Lstat(d)
		switch {
		case err != nil:
			return err
		case !st.isType(unix.S_IFDIR):
			return fmt.Errorf("ipc: %s is not a real folder", d)
		case st.UID != 0:
			return fmt.Errorf("ipc: %s is not owned by root", d)
		case st.Mode&0o022 != 0:
			return fmt.Errorf("ipc: %s is writable by group or others", d)
		}
		if d == "/" || d == filepath.Dir(d) {
			return nil
		}
	}
}

// Listen binds a new socket at path with mode (0600 or 0660) and listens: a
// socket on a path, for tests and a development run, never the managed
// path's. The folder must be a real folder of this process's user that group
// and others cannot write, so no one else can replace the entry; an existing
// entry at path is refused, never replaced. Closing the listener removes the
// socket.
func Listen(path string, mode os.FileMode) (net.Listener, error) {
	if mode != 0o600 && mode != 0o660 {
		return nil, errors.New("ipc: the socket mode is not 0600 or 0660")
	}
	if err := cleanSocketPath(path); err != nil {
		return nil, err
	}
	dir := filepath.Dir(path)
	var st unix.Stat_t
	if err := unix.Lstat(dir, &st); err != nil {
		return nil, &os.PathError{Op: "lstat", Path: dir, Err: err}
	}
	if st.Mode&unix.S_IFMT != unix.S_IFDIR || int(st.Uid) != os.Geteuid() || st.Mode&0o022 != 0 {
		return nil, fmt.Errorf("ipc: %s is not a real folder of this user that only it can write", dir)
	}
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(path, mode); err != nil {
		l.Close()
		return nil, err
	}
	if err := unix.Lstat(path, &st); err != nil || st.Mode&unix.S_IFMT != unix.S_IFSOCK || st.Mode&0o7777 != uint32(mode) ||
		int(st.Uid) != os.Geteuid() {
		l.Close()
		return nil, fmt.Errorf("ipc: the socket at %s is not the one bound", path)
	}
	return l, nil
}
