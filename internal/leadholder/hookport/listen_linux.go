package hookport

import (
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path"
	"slices"

	"golang.org/x/sys/unix"
)

// The two sockets of a managed launch's hook folder.
const (
	HookSocket  = "hook.sock"
	StartSocket = "start.sock"
)

// launcherUID owns the parent of a managed hook folder. It is root; only
// tests replace it.
var launcherUID = 0

// Listen binds port in a fresh, private intent directory supplied by the
// holder. It refuses existing entries named port. The caller owns removal of
// the intent directory and socket after stopping the loop.
func Listen(dir string) (net.Listener, error) {
	d, err := unix.Open(dir, unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC|unix.O_RDONLY, 0)
	if err != nil {
		return nil, err
	}
	defer unix.Close(d)
	var st unix.Stat_t
	if err := unix.Fstat(d, &st); err != nil {
		return nil, err
	}
	if int(st.Uid) != os.Geteuid() || st.Mode&07777 != 0700 {
		return nil, errors.New("hookport: intent directory must be private and owned by the holder")
	}
	return bindSocket(d, "port", 0600, -1)
}

// bindSocket binds name in the open folder d, sets its mode and checks the
// entry (and its group, when gid is not negative), then listens. It unlinks
// its entry on any failure after the bind.
func bindSocket(d int, name string, mode uint32, gid int) (net.Listener, error) {
	var st unix.Stat_t
	fd, err := unix.Socket(unix.AF_UNIX, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		return nil, fmt.Errorf("socket: %w", err)
	}
	f := os.NewFile(uintptr(fd), name)
	defer f.Close()
	if err = unix.Bind(fd, &unix.SockaddrUnix{Name: fmt.Sprintf("/proc/self/fd/%d/%s", d, name)}); err != nil {
		return nil, fmt.Errorf("bind: %w", err)
	}
	ready := false
	defer func() {
		if !ready {
			_ = unix.Unlinkat(d, name, 0)
		}
	}()
	if err = unix.Fchmodat(d, name, mode, 0); err != nil {
		return nil, err
	}
	if err = unix.Fstatat(d, name, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return nil, err
	}
	if st.Mode&(unix.S_IFMT|07777) != unix.S_IFSOCK|mode || int(st.Uid) != os.Geteuid() || (gid >= 0 && int(st.Gid) != gid) {
		return nil, errors.New("hookport: unsafe socket entry")
	}
	if err = unix.Listen(fd, 0); err != nil {
		return nil, fmt.Errorf("listen: %w", err)
	}
	l, err := net.FileListener(f)
	if err != nil {
		return nil, err
	}
	ready = true
	return l, nil
}

// ListenManaged binds name (HookSocket or StartSocket) in the launcher's hook
// folder of this launch. The folder is inside a launcher-owned parent that
// others cannot write to, is named after the launch's stem, and is owned by
// the holder with the workload's group and mode 2750. It holds at most the
// two sockets. An existing entry is never replaced or removed. The socket is
// 0660 and, in the setgid folder, has the workload's group. Listen's folder
// is a different one and is refused here, as this one is refused there.
func ListenManaged(folder, name string, m Managed) (net.Listener, error) {
	if name != HookSocket && name != StartSocket {
		return nil, errors.New("hookport: unknown managed socket name")
	}
	if err := m.Validate(); err != nil {
		return nil, err
	}
	stem := m.Stem()
	if !path.IsAbs(folder) || path.Clean(folder) != folder || path.Base(folder) != stem {
		return nil, errors.New("hookport: hook folder is not this launch's")
	}
	const open = unix.O_DIRECTORY | unix.O_NOFOLLOW | unix.O_CLOEXEC | unix.O_RDONLY
	parent, err := unix.Open(path.Dir(folder), open, 0)
	if err != nil {
		return nil, err
	}
	defer unix.Close(parent)
	var st unix.Stat_t
	if err := unix.Fstat(parent, &st); err != nil {
		return nil, err
	}
	if int(st.Uid) != launcherUID || st.Mode&0o022 != 0 {
		return nil, errors.New("hookport: hook parent must be the launcher's and not writable by others")
	}
	d, err := unix.Openat(parent, stem, open, 0)
	if err != nil {
		return nil, err
	}
	defer unix.Close(d)
	if err := unix.Fstat(d, &st); err != nil {
		return nil, err
	}
	if int(st.Uid) != os.Geteuid() || st.Gid != m.GID || st.Mode&07777 != 02750 {
		return nil, errors.New("hookport: hook folder must be the holder's, in the workload's group, mode 2750")
	}
	// Read the folder through its own descriptor, so the entries listed are
	// those of the folder checked.
	l, err := unix.Openat(d, ".", open, 0)
	if err != nil {
		return nil, err
	}
	dir := os.NewFile(uintptr(l), "hook folder")
	names, err := dir.Readdirnames(3)
	_ = dir.Close()
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	other := StartSocket
	if name == StartSocket {
		other = HookSocket
	}
	if slices.ContainsFunc(names, func(n string) bool { return n != other }) {
		return nil, errors.New("hookport: hook folder holds an unexpected or existing entry")
	}
	return bindSocket(d, name, 0660, int(m.GID))
}
