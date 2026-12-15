package witnessd

import (
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// The witness socket is made by the system manager (the witness's socket
// unit) and passed in by name. The witness takes the descriptor, checks it
// and the folders above its path, and only then builds a listener on it.
const (
	// FDName is the FileDescriptorName= of the witness's socket unit.
	FDName = "ataniq-render-witness"
	// SocketName is the socket's name in the witness's socket folder.
	SocketName = "witness.sock"

	listenFDsStart = 3
	maxListenFDs   = 16
	maxSocketPath  = 107
	// socketFolderMode is the permission bits of the socket's folder:
	// root's, and the broker's group's to search.
	socketFolderMode = 0o750
)

// SocketPath is the path of the witness socket in the folder dir.
func SocketPath(dir string) string { return dir + "/" + SocketName }

// sys is the seam between the socket checks and the system; a test
// replaces it to report root ownership.
type sys interface {
	LookupEnv(key string) (string, bool)
	Getpid() int
	Fstat(fd int, st *syscall.Stat_t) error
	Lstat(path string, st *syscall.Stat_t) error
	SockInt(fd, opt int) (int, error)
	SockName(fd int) (string, error)
	Listener(fd int) (net.Listener, error)
}

type realSys struct{}

func (realSys) LookupEnv(key string) (string, bool)         { return os.LookupEnv(key) }
func (realSys) Getpid() int                                 { return os.Getpid() }
func (realSys) Fstat(fd int, st *syscall.Stat_t) error      { return syscall.Fstat(fd, st) }
func (realSys) Lstat(path string, st *syscall.Stat_t) error { return syscall.Lstat(path, st) }
func (realSys) SockInt(fd, opt int) (int, error) {
	return syscall.GetsockoptInt(fd, syscall.SOL_SOCKET, opt)
}

func (realSys) SockName(fd int) (string, error) {
	sa, err := syscall.Getsockname(fd)
	if err != nil {
		return "", err
	}
	un, ok := sa.(*syscall.SockaddrUnix)
	if !ok {
		return "", errors.New("not a Unix address")
	}
	return un.Name, nil
}

func (realSys) Listener(fd int) (net.Listener, error) {
	f := os.NewFile(uintptr(fd), FDName)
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

// Inherited takes the witness socket: the descriptor the system manager
// passed in as FDName. The descriptor must be a listening Unix stream
// socket whose own inode root owns, bound to exactly socketPath; the
// socket's folder must be a real folder of root and the broker's group
// (brokerGID) with mode 0750 (2750 too), and every folder above it a real
// folder of root that group and others cannot write. A refusal makes no
// listener and leaves the descriptor as it was.
func Inherited(socketPath string, brokerGID uint32) (net.Listener, error) {
	return inherited(realSys{}, socketPath, brokerGID)
}

func inherited(s sys, socketPath string, brokerGID uint32) (net.Listener, error) {
	if brokerGID == 0 {
		return nil, errors.New("witnessd: the broker's group is 0")
	}
	if !filepath.IsAbs(socketPath) || filepath.Clean(socketPath) != socketPath || socketPath == "/" {
		return nil, fmt.Errorf("witnessd: the socket path %q is not a clean absolute path", socketPath)
	}
	if len(socketPath) > maxSocketPath {
		return nil, errors.New("witnessd: the socket path is too long for a Unix address")
	}
	fd, err := inheritedFD(s)
	if err != nil {
		return nil, err
	}
	var st syscall.Stat_t
	if err := s.Fstat(fd, &st); err != nil {
		return nil, fmt.Errorf("witnessd: the inherited descriptor: %w", err)
	}
	switch {
	case st.Mode&syscall.S_IFMT != syscall.S_IFSOCK:
		return nil, errors.New("witnessd: the inherited descriptor is not a socket")
	case st.Uid != 0:
		return nil, errors.New("witnessd: the inherited socket was not made by root")
	}
	for _, want := range []struct {
		opt, val int
		what     string
	}{
		{syscall.SO_DOMAIN, syscall.AF_UNIX, "a Unix-domain socket"},
		{syscall.SO_TYPE, syscall.SOCK_STREAM, "a stream socket"},
		{syscall.SO_ACCEPTCONN, 1, "a listening socket"},
	} {
		got, err := s.SockInt(fd, want.opt)
		if err != nil {
			return nil, fmt.Errorf("witnessd: the inherited descriptor: %w", err)
		}
		if got != want.val {
			return nil, fmt.Errorf("witnessd: the inherited descriptor is not %s", want.what)
		}
	}
	if name, err := s.SockName(fd); err != nil || name != socketPath {
		return nil, errors.New("witnessd: the inherited socket is not bound to its path")
	}
	dir := filepath.Dir(socketPath)
	if err := s.Lstat(dir, &st); err != nil {
		return nil, fmt.Errorf("witnessd: %s: %w", dir, err)
	}
	switch {
	case st.Mode&syscall.S_IFMT != syscall.S_IFDIR:
		return nil, fmt.Errorf("witnessd: %s is not a real folder", dir)
	case st.Uid != 0:
		return nil, fmt.Errorf("witnessd: %s is not owned by root", dir)
	case st.Gid != brokerGID:
		return nil, fmt.Errorf("witnessd: %s is not in the broker's group", dir)
	case st.Mode&0o7777&^0o2000 != socketFolderMode:
		return nil, fmt.Errorf("witnessd: %s has mode %04o, not %04o", dir, st.Mode&0o7777, socketFolderMode)
	}
	for d := filepath.Dir(dir); ; d = filepath.Dir(d) {
		if err := s.Lstat(d, &st); err != nil {
			return nil, fmt.Errorf("witnessd: %s: %w", d, err)
		}
		switch {
		case st.Mode&syscall.S_IFMT != syscall.S_IFDIR:
			return nil, fmt.Errorf("witnessd: %s is not a real folder", d)
		case st.Uid != 0:
			return nil, fmt.Errorf("witnessd: %s is not owned by root", d)
		case st.Mode&0o022 != 0:
			return nil, fmt.Errorf("witnessd: %s is writable by group or others", d)
		}
		if d == "/" {
			break
		}
	}
	l, err := s.Listener(fd)
	if err != nil {
		return nil, fmt.Errorf("witnessd: the inherited descriptor is not a usable listener: %w", err)
	}
	return l, nil
}

// inheritedFD finds FDName in the activation variables: LISTEN_PID must be
// this process's, LISTEN_FDS a canonical decimal from 1 to 16, and
// LISTEN_FDNAMES exactly that many names, FDName once.
func inheritedFD(s sys) (int, error) {
	pidText, ok := s.LookupEnv("LISTEN_PID")
	if pid, okn := canonicalUint(pidText, 1, 1<<31-1); !ok || !okn || int(pid) != s.Getpid() {
		return 0, errors.New("witnessd: LISTEN_PID is not this process's ID")
	}
	fdsText, ok := s.LookupEnv("LISTEN_FDS")
	n, okn := canonicalUint(fdsText, 1, maxListenFDs)
	if !ok || !okn {
		return 0, fmt.Errorf("witnessd: LISTEN_FDS is not a canonical decimal from 1 to %d", maxListenFDs)
	}
	namesText, ok := s.LookupEnv("LISTEN_FDNAMES")
	names := strings.Split(namesText, ":")
	if !ok || uint64(len(names)) != n {
		return 0, errors.New("witnessd: LISTEN_FDNAMES does not hold one name per descriptor")
	}
	index := -1
	for i, got := range names {
		if got != FDName {
			continue
		}
		if index >= 0 {
			return 0, fmt.Errorf("witnessd: the descriptor name %q appears twice", FDName)
		}
		index = i
	}
	if index < 0 {
		return 0, fmt.Errorf("witnessd: no inherited descriptor is named %q", FDName)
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
