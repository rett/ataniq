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

// afterBind, when set, runs in bindSocket between the bind and the checks
// that follow it, with the folder's descriptor and the name just bound. It is
// nil in production; only tests set it, to change the folder there.
var afterBind func(dir int, name string)

// entry identifies the socket entry a listener proved its own: the device and
// inode of the name at the time of the identity check.
type entry struct{ dev, ino uint64 }

// notProven ends the message of a refusal after the bind that leaves the
// entry where it is.
const notProven = "the entry is left where it is: it was not proven the holder's"

// Listen binds port in a fresh, private intent directory supplied by the
// holder (L5). The directory must be the holder's, mode exactly 0700, and
// empty: any entry (a file, a folder, a link, a stale socket, a port of any
// kind) is refused before the bind. After the bind an identity check proves
// that the socket at port is this listener's (see bindSocket), and then the
// directory must hold exactly that one entry. A refusal after the bind
// unlinks port only when the identity check proved it the holder's; anything
// else is left and the error says so. The directory is never removed: the
// caller owns removal of the intent directory and socket after stopping the
// loop.
//
// Listen makes a socket (the listener and the probe), so it must be called
// before InstallFilter, which denies socket and connect.
func Listen(dir string) (net.Listener, error) {
	d, err := openIntent(dir)
	if err != nil {
		return nil, err
	}
	defer unix.Close(d)
	l, _, err := listenIn(d)
	return l, err
}

// openIntent opens the intent directory and checks that it is the holder's,
// with mode exactly 0700. The caller closes the descriptor.
func openIntent(dir string) (int, error) {
	d, err := unix.Open(dir, unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC|unix.O_RDONLY, 0)
	if err != nil {
		return -1, err
	}
	var st unix.Stat_t
	if err := unix.Fstat(d, &st); err != nil {
		unix.Close(d)
		return -1, err
	}
	if int(st.Uid) != os.Geteuid() || st.Mode&07777 != 0700 {
		unix.Close(d)
		return -1, errors.New("hookport: intent directory must be private and owned by the holder")
	}
	return d, nil
}

// listenIn is Listen in the open intent directory d: empty before the bind,
// holding only port after it.
func listenIn(d int) (net.Listener, entry, error) {
	names, err := folderNames(d, 1)
	if err != nil {
		return nil, entry{}, err
	}
	if len(names) != 0 {
		return nil, entry{}, errors.New("hookport: intent directory is not empty: nothing was bound")
	}
	l, id, err := bindSocket(d, "port", 0600, -1)
	if err != nil {
		return nil, entry{}, err
	}
	names, err = folderNames(d, 2)
	if err == nil && slices.Equal(names, []string{"port"}) {
		return l, id, nil
	}
	_ = l.Close()
	if err == nil {
		err = errors.New("hookport: intent directory holds an entry besides port; the other entries are left")
	}
	if rerr := removeOwn(d, "port", id); rerr != nil {
		return nil, entry{}, errors.Join(err, rerr)
	}
	return nil, entry{}, err
}

// folderNames lists at most n names of the open folder d, read through a
// descriptor of its own so that the entries listed are those of the folder
// checked.
func folderNames(d, n int) ([]string, error) {
	const open = unix.O_DIRECTORY | unix.O_NOFOLLOW | unix.O_CLOEXEC | unix.O_RDONLY
	l, err := unix.Openat(d, ".", open, 0)
	if err != nil {
		return nil, err
	}
	dir := os.NewFile(uintptr(l), "hook folder")
	defer dir.Close()
	names, err := dir.Readdirnames(n)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	slices.Sort(names)
	return names, nil
}

// removeOwn unlinks name in d only when it is still the socket entry id. A
// missing entry is not an error; any other entry is left and named in the
// error.
func removeOwn(d int, name string, id entry) error {
	var st unix.Stat_t
	if err := unix.Fstatat(d, name, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		if errors.Is(err, unix.ENOENT) {
			return nil
		}
		return fmt.Errorf("hookport: cannot examine %s, so it is left: %w", name, err)
	}
	if st.Mode&unix.S_IFMT != unix.S_IFSOCK || uint64(st.Dev) != id.dev || uint64(st.Ino) != id.ino {
		return fmt.Errorf("hookport: the entry at %s is no longer the holder's socket: it is left", name)
	}
	if err := unix.Unlinkat(d, name, 0); err != nil && !errors.Is(err, unix.ENOENT) {
		return fmt.Errorf("hookport: cannot remove the holder's socket %s: %w", name, err)
	}
	return nil
}

// bindSocket binds name in the open folder d, listens, and proves the entry
// its own: a probe connects through the folder's descriptor, and an accept
// that does not wait must find a connection from this process. That
// connection and anything else queued is closed before bindSocket returns, so
// a server never sees the probe. Only then does it set the entry's mode, and
// only on the entry the proof named, and check the entry (and its group, when
// gid is not negative). A refusal after the bind unlinks the entry only once
// the identity check proved it this listener's; an entry that was not proven
// is left as it was, mode included, and the error says so. It makes two sockets, so it runs before
// the holder's filter.
func bindSocket(d int, name string, mode uint32, gid int) (net.Listener, entry, error) {
	var st unix.Stat_t
	fd, err := unix.Socket(unix.AF_UNIX, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		return nil, entry{}, fmt.Errorf("socket: %w", err)
	}
	f := os.NewFile(uintptr(fd), name)
	defer f.Close()
	if err = unix.Bind(fd, &unix.SockaddrUnix{Name: procPath(d, name)}); err != nil {
		return nil, entry{}, fmt.Errorf("bind: %w", err)
	}
	if afterBind != nil {
		afterBind(d, name)
	}
	unproven := func(err error) (net.Listener, entry, error) {
		return nil, entry{}, fmt.Errorf("%w; %s: %s", err, name, notProven)
	}
	if err = unix.Listen(fd, 0); err != nil {
		return unproven(fmt.Errorf("listen: %w", err))
	}
	id, err := identify(fd, d, name)
	if err != nil {
		return unproven(err)
	}
	// The entry is this listener's, proven; from here a refusal removes it,
	// and only while it is still that entry.
	proven := func(err error) (net.Listener, entry, error) {
		if rerr := removeOwn(d, name, id); rerr != nil {
			return nil, entry{}, errors.Join(err, rerr)
		}
		return nil, entry{}, err
	}
	if err = chmodSocketEntry(d, name, mode, id); err != nil {
		return proven(err)
	}
	if err = unix.Fstatat(d, name, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return proven(err)
	}
	if st.Mode&(unix.S_IFMT|07777) != unix.S_IFSOCK|mode || int(st.Uid) != os.Geteuid() || (gid >= 0 && int(st.Gid) != gid) ||
		uint64(st.Dev) != id.dev || uint64(st.Ino) != id.ino {
		return proven(errors.New("hookport: unsafe socket entry"))
	}
	l, err := net.FileListener(f)
	if err != nil {
		return proven(err)
	}
	return l, id, nil
}

// chmodSocketEntry sets the mode of the entry name in d only after pinning the
// object the name denotes: the entry is opened without following a link, and
// must be a socket of this process's user and the very entry id that the
// identity check proved the holder's listener; the mode is then set through
// that descriptor, so a name swapped for a link or another socket after the
// proof is refused and the file it points at is left as it was.
func chmodSocketEntry(d int, name string, mode uint32, id entry) error {
	pin, err := unix.Openat(d, name, unix.O_PATH|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	defer unix.Close(pin)
	var st unix.Stat_t
	if err := unix.Fstat(pin, &st); err != nil {
		return err
	}
	if st.Mode&unix.S_IFMT != unix.S_IFSOCK || int(st.Uid) != os.Geteuid() || uint64(st.Dev) != id.dev || uint64(st.Ino) != id.ino {
		return errors.New("hookport: unsafe socket entry")
	}
	return unix.Chmod(fmt.Sprintf("/proc/self/fd/%d", pin), mode)
}

// procPath names an entry of the open folder d through the process's own
// descriptor table, so that a long folder path does not exceed the socket
// address limit and the name is resolved in the folder that was checked.
func procPath(d int, name string) string { return fmt.Sprintf("/proc/self/fd/%d/%s", d, name) }

// maxQueued bounds the connections the identity check drains.
const maxQueued = 64

// identify proves that the socket entry name in d is the listening socket fd:
// a probe connects to the name and an accept on fd, without waiting, must find
// a connection whose peer is this process. Every connection queued on fd is
// closed. The entry must be the same before and after the probe; its identity
// is returned.
func identify(fd, d int, name string) (entry, error) {
	var before, after unix.Stat_t
	if err := unix.Fstatat(d, name, &before, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return entry{}, err
	}
	if err := unix.SetNonblock(fd, true); err != nil {
		return entry{}, err
	}
	probe, err := unix.Socket(unix.AF_UNIX, unix.SOCK_STREAM|unix.SOCK_CLOEXEC|unix.SOCK_NONBLOCK, 0)
	if err != nil {
		return entry{}, fmt.Errorf("probe socket: %w", err)
	}
	defer unix.Close(probe)
	if err := unix.Connect(probe, &unix.SockaddrUnix{Name: procPath(d, name)}); err != nil {
		return entry{}, fmt.Errorf("hookport: the identity probe cannot connect to %s: %w", name, err)
	}
	found := false
	for drained := 0; ; drained++ {
		if drained == maxQueued {
			return entry{}, errors.New("hookport: too many connections queued during the identity check")
		}
		c, _, err := unix.Accept4(fd, unix.SOCK_CLOEXEC)
		if errors.Is(err, unix.EINTR) {
			continue
		}
		if errors.Is(err, unix.EAGAIN) {
			break
		}
		if err != nil {
			return entry{}, fmt.Errorf("hookport: the identity check's accept: %w", err)
		}
		cred, err := unix.GetsockoptUcred(c, unix.SOL_SOCKET, unix.SO_PEERCRED)
		unix.Close(c)
		if err == nil && cred.Pid == int32(os.Getpid()) && cred.Uid == uint32(os.Geteuid()) {
			found = true
		}
	}
	if !found {
		return entry{}, fmt.Errorf("hookport: the socket at %s is not the holder's: the identity probe did not reach its listener", name)
	}
	if err := unix.Fstatat(d, name, &after, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return entry{}, err
	}
	if before.Mode&unix.S_IFMT != unix.S_IFSOCK || before.Dev != after.Dev || before.Ino != after.Ino {
		return entry{}, fmt.Errorf("hookport: the entry at %s changed during the identity check", name)
	}
	return entry{dev: uint64(before.Dev), ino: uint64(before.Ino)}, nil
}

// ListenManaged binds name (HookSocket or StartSocket) in the launcher's hook
// folder of this launch. The folder is inside a launcher-owned parent that
// others cannot write to, is named after the launch's stem, and is owned by
// the holder with the workload's group and mode 2750. It holds at most the
// two sockets. An existing entry is never replaced or removed. The socket is
// 0660 and, in the setgid folder, has the workload's group. Listen's folder
// is a different one and is refused here, as this one is refused there. The
// socket gets bindSocket's identity check. ListenManaged makes a socket, so
// it must be called before InstallFilter.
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
	names, err := folderNames(d, 3)
	if err != nil {
		return nil, err
	}
	other := StartSocket
	if name == StartSocket {
		other = HookSocket
	}
	if slices.ContainsFunc(names, func(n string) bool { return n != other }) {
		return nil, errors.New("hookport: hook folder holds an unexpected or existing entry")
	}
	l, _, err := bindSocket(d, name, 0660, int(m.GID))
	return l, err
}
