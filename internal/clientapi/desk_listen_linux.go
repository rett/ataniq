package clientapi

import (
	"errors"
	"fmt"
	"net"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
)

// The desk's local socket is made by the system manager, not by the daemon:
// the daemon takes the descriptor that systemd passes in under the name
// "ataniq-desk", checks the socket and its folder, and only then serves it.
// Nothing here binds, listens, creates, changes the mode or owner of, or
// removes a file.

const (
	// deskFDName is the name of the inherited descriptor
	// (FileDescriptorName= of the socket unit).
	deskFDName = "ataniq-desk"
	// listenFDsStart is SD_LISTEN_FDS_START, the first inherited descriptor.
	listenFDsStart = 3
	// maxListenFDs bounds LISTEN_FDS.
	maxListenFDs = 16

	// deskSocketMode and deskFolderMode are the exact permission bits of the
	// root-made socket and of its folder.
	deskSocketMode = 0o660
	deskFolderMode = 0o750
)

// inheritedFD finds the descriptor of the given name in the socket-activation
// environment of the process: LISTEN_PID must be the process's own, LISTEN_FDS
// a canonical decimal from 1 to 16, and LISTEN_FDNAMES must hold exactly that
// many colon-separated names, the wanted name once. The descriptor is 3 and
// the name's index. It changes nothing: the environment stays as it was, for
// the caller that takes more than one descriptor and then unsets the
// variables. The name is a parameter so that the admin socket can reuse it.
func inheritedFD(sys deskSys, name string) (int, error) {
	pidText, ok := sys.LookupEnv("LISTEN_PID")
	if !ok {
		return 0, errors.New("clientapi: LISTEN_PID is not set")
	}
	if pid, ok := parseCanonicalUint(pidText, 1, 1<<31-1); !ok || int(pid) != sys.Getpid() {
		return 0, errors.New("clientapi: LISTEN_PID is not this process's ID")
	}
	fdsText, ok := sys.LookupEnv("LISTEN_FDS")
	if !ok {
		return 0, errors.New("clientapi: LISTEN_FDS is not set")
	}
	n, ok := parseCanonicalUint(fdsText, 1, maxListenFDs)
	if !ok {
		return 0, fmt.Errorf("clientapi: LISTEN_FDS is not a canonical decimal from 1 to %d", maxListenFDs)
	}
	namesText, ok := sys.LookupEnv("LISTEN_FDNAMES")
	if !ok {
		return 0, errors.New("clientapi: LISTEN_FDNAMES is not set")
	}
	names := strings.Split(namesText, ":")
	if uint64(len(names)) != n {
		return 0, errors.New("clientapi: LISTEN_FDNAMES does not hold one name per descriptor")
	}
	index := -1
	for i, got := range names {
		if got != name {
			continue
		}
		if index >= 0 {
			return 0, fmt.Errorf("clientapi: the descriptor name %q appears twice", name)
		}
		index = i
	}
	if index < 0 {
		return 0, fmt.Errorf("clientapi: no inherited descriptor is named %q", name)
	}
	return listenFDsStart + index, nil
}

// checkDeskSocket checks the inherited descriptor and the root-made path it is
// bound to, all through the seam and before any accept: the descriptor is a
// listening Unix stream socket whose address is the pathname socketPath; the
// path is a socket owned by root, in group deskGID, with mode exactly 0660
// (the descriptor's own mode is not the path's mode); its folder is a real
// folder owned by root, in group deskGID, with mode exactly 0750; and every
// folder above that is a real folder owned by root that group and others
// cannot write.
func checkDeskSocket(sys deskSys, fd int, socketPath string, deskGID uint32) error {
	if deskGID == 0 {
		return errors.New("clientapi: the desk group is 0")
	}
	if !filepath.IsAbs(socketPath) || filepath.Clean(socketPath) != socketPath || socketPath == "/" {
		return fmt.Errorf("clientapi: the desk socket path %q is not a clean absolute path", socketPath)
	}
	if err := checkPathLen(socketPath); err != nil {
		return err
	}
	st, err := sys.FstatFD(fd)
	if err != nil {
		return err
	}
	if !st.isType(unix.S_IFSOCK) {
		return errors.New("clientapi: the inherited descriptor is not a socket")
	}
	for _, want := range []struct {
		opt  int
		val  int
		what string
	}{
		{unix.SO_DOMAIN, unix.AF_UNIX, "a Unix-domain socket"},
		{unix.SO_TYPE, unix.SOCK_STREAM, "a stream socket"},
		{unix.SO_ACCEPTCONN, 1, "a listening socket"},
	} {
		got, err := sys.SockInt(fd, want.opt)
		if err != nil {
			return err
		}
		if got != want.val {
			return fmt.Errorf("clientapi: the inherited descriptor is not %s", want.what)
		}
	}
	name, err := sys.SockName(fd)
	switch {
	case err != nil:
		return err
	case name == "":
		return errors.New("clientapi: the inherited socket has no address")
	case !strings.HasPrefix(name, "/"):
		return errors.New("clientapi: the inherited socket has an abstract address")
	case len(name) > maxSocketPath:
		return errors.New("clientapi: the inherited socket's address is too long")
	case name != socketPath:
		return errors.New("clientapi: the inherited socket is not bound to the desk socket path")
	}
	path, err := sys.Lstat(socketPath)
	switch {
	case err != nil:
		return err
	case !path.isType(unix.S_IFSOCK):
		return fmt.Errorf("clientapi: %s is not a socket", socketPath)
	case path.UID != 0:
		return fmt.Errorf("clientapi: %s is not owned by root", socketPath)
	case path.GID != deskGID:
		return fmt.Errorf("clientapi: %s is not in the desk group", socketPath)
	case path.perm() != deskSocketMode:
		return fmt.Errorf("clientapi: %s has mode %04o, not %04o", socketPath, path.perm(), deskSocketMode)
	}
	dir := filepath.Dir(socketPath)
	folder, err := sys.Lstat(dir)
	switch {
	case err != nil:
		return err
	case !folder.isType(unix.S_IFDIR):
		return fmt.Errorf("clientapi: %s is not a real folder", dir)
	case folder.UID != 0:
		return fmt.Errorf("clientapi: %s is not owned by root", dir)
	case folder.GID != deskGID:
		return fmt.Errorf("clientapi: %s is not in the desk group", dir)
	case folder.perm() != deskFolderMode:
		return fmt.Errorf("clientapi: %s has mode %04o, not %04o", dir, folder.perm(), deskFolderMode)
	}
	if dir == "/" {
		return nil
	}
	return checkRootAncestors(sys, filepath.Dir(dir))
}

// takeDeskSocket takes the descriptor named name from the environment,
// checks it as [checkDeskSocket] does, and only then builds the listener on a
// duplicate of it and closes the original. A refusal leaves the descriptor as
// it was and makes no listener. The returned listener never unlinks the
// root-made path.
func takeDeskSocket(sys deskSys, name, socketPath string, deskGID uint32) (net.Listener, error) {
	fd, err := inheritedFD(sys, name)
	if err != nil {
		return nil, err
	}
	if err := checkDeskSocket(sys, fd, socketPath, deskGID); err != nil {
		return nil, err
	}
	f := sys.NewFile(fd, name)
	if f == nil {
		return nil, errors.New("clientapi: the inherited descriptor cannot be taken")
	}
	l, err := sys.FileListener(f)
	f.Close()
	if err != nil {
		return nil, fmt.Errorf("clientapi: the inherited descriptor is not a usable listener: %w", err)
	}
	return l, nil
}
