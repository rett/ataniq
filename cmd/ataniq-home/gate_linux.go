package main

import (
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"

	"ataniq/internal/homegate"
	"ataniq/internal/hostlayout"
	"golang.org/x/sys/unix"
)

// gateSocketName is the home gate's socket in the build's gate folder, the
// name the daemon dials.
const gateSocketName = "gate.sock"

// gateSocketPath is the gate socket of this build: the gate folder of the
// layout table (fixed in code, never named by a config) and the socket name.
func gateSocketPath() string {
	return filepath.Join(hostlayout.Current().HomeGate, gateSocketName)
}

// prepareGate checks the gate folder through a pinned descriptor before the
// home listens: a real folder under trusted parents, owned by the home
// account, setgid and without any permission for others (tmpfiles.d makes it
// 2750 for the home account and the gate group; the home never creates it).
// A non-socket at the socket's name is refused and a stale socket of the home
// account is removed.
func prepareGate(path string) error {
	d, err := directory(filepath.Dir(path), false)
	if err != nil {
		return fmt.Errorf("gate folder: %w", err)
	}
	defer d.Close()
	fd := int(d.Fd())
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		return fmt.Errorf("gate folder: %w", err)
	}
	if st.Uid != uint32(os.Geteuid()) || st.Mode&unix.S_ISGID == 0 || st.Mode&0o007 != 0 {
		return errors.New("gate folder: expected the home account's setgid folder with no access for others (2750, from tmpfiles.d)")
	}
	name := filepath.Base(path)
	err = unix.Fstatat(fd, name, &st, unix.AT_SYMLINK_NOFOLLOW)
	switch {
	case errors.Is(err, unix.ENOENT):
		return nil
	case err != nil:
		return fmt.Errorf("%s: %w", gateSocketName, err)
	case st.Mode&unix.S_IFMT != unix.S_IFSOCK || st.Uid != uint32(os.Geteuid()):
		return fmt.Errorf("%s: something that is not a socket of the home account is in its place", gateSocketName)
	}
	if err := unix.Unlinkat(fd, name, 0); err != nil {
		return fmt.Errorf("%s: remove the stale socket: %w", gateSocketName, err)
	}
	return nil
}

// listenGate is the production gate listener: the folder checks, then a Unix
// socket that is removed when it closes, mode 0660 for the gate group.
func listenGate(path string) (homegate.Listener, error) {
	if err := prepareGate(path); err != nil {
		return nil, err
	}
	l, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	l.(*net.UnixListener).SetUnlinkOnClose(true)
	if err := os.Chmod(path, 0660); err != nil {
		return nil, errors.Join(err, l.Close())
	}
	return l, nil
}
