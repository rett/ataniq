//go:build linux

package clientapi

import (
	"fmt"
	"net"
	"path/filepath"

	"golang.org/x/sys/unix"
)

// The daemon's root admin socket is made by the system manager, as the desk's
// is: the daemon takes the descriptor that systemd passes in under the name
// "ataniq-admin", checks the descriptor, the socket's path and its folders,
// and only then hands a listener to the admin service. Unlike the desk's, the
// path is looked up: its folder is root's and searchable (0755), and the
// socket itself is root's with mode 0600, so that only root can connect.
// Nothing here binds, listens, creates, changes the mode or owner of, or
// removes a file.

const (
	// adminFDName is the name of the inherited descriptor of the admin
	// socket (FileDescriptorName= of its socket unit).
	adminFDName = "ataniq-admin"
	// adminSocketMode is the exact permission bits of the admin socket's
	// path: root alone reads and writes it.
	adminSocketMode = 0o600
)

// ListenAdminSocket takes the root admin socket: the descriptor that the
// system manager passed in under the name "ataniq-admin". The descriptor must
// be a listening Unix stream socket whose inode root owns, bound to exactly
// socketPath; the path must pass [CheckAdminSocketPath]. Only then is a
// listener made, on a duplicate of the descriptor, and the original closed.
// The first check that fails refuses, makes no listener and leaves the
// descriptor as it was. It never binds, creates, changes or removes a file,
// and it leaves the activation variables in the environment, for the caller
// that takes the desk's descriptor too and then unsets them. Closing the
// listener leaves the socket's path in place.
func ListenAdminSocket(socketPath string) (net.Listener, error) {
	return listenAdminSocket(realSys{}, socketPath)
}

func listenAdminSocket(sys deskSys, socketPath string) (net.Listener, error) {
	return takeInherited(sys, adminFDName, func(fd int) error {
		if err := checkInheritedSocket(sys, fd, socketPath, "admin"); err != nil {
			return err
		}
		return checkAdminSocketPath(sys, socketPath)
	})
}

// CheckAdminSocketPath checks the path of the root admin socket and its
// folders: the path is clean, absolute and fits a Unix socket address; it is
// a socket (not a symbolic link to one) owned by UID 0 and GID 0 with
// permission bits exactly 0600; its folder is a real folder owned by UID 0
// and GID 0 that group and others cannot write; and every folder above that is
// a real folder owned by UID 0 that group and others cannot write. The daemon
// runs it on the inherited socket's path, and root's client runs it before it
// dials. It is the one copy of the rule. When nothing is at the path, the
// error wraps [io/fs.ErrNotExist].
func CheckAdminSocketPath(path string) error {
	return checkAdminSocketPath(realSys{}, path)
}

func checkAdminSocketPath(sys deskSys, path string) error {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path || path == "/" {
		return fmt.Errorf("clientapi: the admin socket path %q is not a clean absolute path", path)
	}
	if err := checkPathLen(path); err != nil {
		return err
	}
	st, err := sys.Lstat(path)
	switch {
	case err != nil:
		return err
	case !st.isType(unix.S_IFSOCK):
		return fmt.Errorf("clientapi: %s is not a socket", path)
	case st.UID != 0:
		return fmt.Errorf("clientapi: %s is not owned by root", path)
	case st.GID != 0:
		return fmt.Errorf("clientapi: %s is not in group 0", path)
	case st.perm() != adminSocketMode:
		return fmt.Errorf("clientapi: %s has mode %04o, not %04o", path, st.perm(), adminSocketMode)
	}
	dir := filepath.Dir(path)
	folder, err := sys.Lstat(dir)
	switch {
	case err != nil:
		return err
	case !folder.isType(unix.S_IFDIR):
		return fmt.Errorf("clientapi: %s is not a real folder", dir)
	case folder.UID != 0:
		return fmt.Errorf("clientapi: %s is not owned by root", dir)
	case folder.GID != 0:
		return fmt.Errorf("clientapi: %s is not in group 0", dir)
	case folder.Mode&0o022 != 0:
		return fmt.Errorf("clientapi: %s is writable by group or others", dir)
	}
	if dir == "/" {
		return nil
	}
	return checkRootAncestors(sys, filepath.Dir(dir))
}
