//go:build linux

package assert

import (
	"context"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/netip"
	"os"
	"sort"
	"time"

	"golang.org/x/sys/unix"
)

// DefaultMountInfoPath is the mount table of the calling process.
const DefaultMountInfoPath = "/proc/self/mountinfo"

// HostSystem is the real System, for Linux. The zero value is ready to use.
// It starts no process, creates no file and sends no byte on a connection. For
// assertion 12 it sends empty datagrams and asks for vsock connections.
type HostSystem struct {
	// MountInfoPath overrides DefaultMountInfoPath (tests give a file).
	MountInfoPath string
}

var _ System = HostSystem{}

// Lstat reports on the path without following a link.
func (HostSystem) Lstat(path string) (FileInfo, error) {
	fi, err := os.Lstat(path)
	if err != nil {
		return FileInfo{}, err
	}
	return FileInfo{Mode: fi.Mode(), Size: fi.Size()}, nil
}

// ReadFile opens the path without following a link and without blocking,
// refuses anything but a regular file, and reads at most limit bytes: a file
// that has more is refused with ErrTooLarge, not truncated.
func (HostSystem) ReadFile(path string, limit int) ([]byte, error) {
	if limit <= 0 {
		return nil, fmt.Errorf("assert: read %s: the limit must be positive", path)
	}
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		if err == unix.ELOOP {
			return nil, fmt.Errorf("assert: read %s: %w", path, ErrNotRegular)
		}
		return nil, &fs.PathError{Op: "open", Path: path, Err: err}
	}
	f := os.NewFile(uintptr(fd), path)
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("assert: read %s: %w", path, ErrNotRegular)
	}
	data, err := io.ReadAll(io.LimitReader(f, int64(limit)+1))
	if err != nil {
		return nil, &fs.PathError{Op: "read", Path: path, Err: err}
	}
	if len(data) > limit {
		return nil, fmt.Errorf("assert: read %s: %w (limit %d)", path, ErrTooLarge, limit)
	}
	return data, nil
}

// MountID asks statx for the mount ID of the path, without following a link.
// The ID is the one of the mount table (STATX_MNT_ID, Linux 5.8): a kernel
// that does not set it in the result gets ErrNoMountID.
func (HostSystem) MountID(path string) (int, error) {
	var stx unix.Statx_t
	err := unix.Statx(unix.AT_FDCWD, path, unix.AT_SYMLINK_NOFOLLOW|unix.AT_NO_AUTOMOUNT, unix.STATX_MNT_ID, &stx)
	switch {
	case err == unix.ENOSYS:
		return 0, fmt.Errorf("assert: statx %s: %w", path, ErrNoMountID)
	case err != nil:
		return 0, &fs.PathError{Op: "statx", Path: path, Err: err}
	case stx.Mask&unix.STATX_MNT_ID == 0:
		return 0, fmt.Errorf("assert: statx %s: %w", path, ErrNoMountID)
	}
	return int(stx.Mnt_id), nil
}

// Identity is the device and inode of lstat: the path itself, not what a link
// at its end points to.
func (HostSystem) Identity(path string) (FileIdentity, error) {
	var st unix.Stat_t
	if err := unix.Lstat(path, &st); err != nil {
		return FileIdentity{}, &fs.PathError{Op: "lstat", Path: path, Err: err}
	}
	return FileIdentity{Device: uint64(st.Dev), Inode: uint64(st.Ino)}, nil
}

// DirEmpty opens the folder without following a link and reads one entry.
func (HostSystem) DirEmpty(path string) (bool, error) {
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return false, &fs.PathError{Op: "open", Path: path, Err: err}
	}
	f := os.NewFile(uintptr(fd), path)
	defer f.Close()
	names, err := f.Readdirnames(1)
	switch {
	case err == io.EOF:
		return true, nil
	case err != nil:
		return false, &fs.PathError{Op: "readdir", Path: path, Err: err}
	}
	return len(names) == 0, nil
}

// DirNames opens the folder without following a link and reads at most limit
// names and one more: a folder that has the one more is refused with
// ErrTooLarge, not cut short.
func (HostSystem) DirNames(path string, limit int) ([]string, error) {
	if limit <= 0 {
		return nil, fmt.Errorf("assert: list %s: the limit must be positive", path)
	}
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, &fs.PathError{Op: "open", Path: path, Err: err}
	}
	f := os.NewFile(uintptr(fd), path)
	defer f.Close()
	names, err := f.Readdirnames(limit + 1)
	if err != nil && err != io.EOF {
		return nil, &fs.PathError{Op: "readdir", Path: path, Err: err}
	}
	if len(names) > limit {
		return nil, fmt.Errorf("assert: list %s: %w (limit %d entries)", path, ErrTooLarge, limit)
	}
	sort.Strings(names)
	return names, nil
}

// Mounts reads and parses the mount table, at most MaxMountTableBytes of it.
func (h HostSystem) Mounts() ([]Mount, error) {
	path := h.MountInfoPath
	if path == "" {
		path = DefaultMountInfoPath
	}
	data, err := h.ReadFile(path, MaxMountTableBytes)
	if err != nil {
		return nil, err
	}
	return ParseMountInfo(data)
}

// Environ returns the environment of the process.
func (HostSystem) Environ() []string { return os.Environ() }

// Dial connects with the timeout and closes the connection at once. Only the
// networks "tcp" and "unix" are allowed.
func (HostSystem) Dial(network, address string, timeout time.Duration) error {
	if network != "tcp" && network != "unix" {
		return fmt.Errorf("assert: dial: network %q is not allowed", network)
	}
	d := net.Dialer{Timeout: timeout}
	c, err := d.Dial(network, address)
	if err != nil {
		return err
	}
	return c.Close()
}

// SendDatagram makes one sendto(2) with an empty payload on a new UDP socket.
// It does not go through the net package, which sets SO_BROADCAST on a UDP
// socket and whose connected socket can report the ICMP error of an earlier
// datagram as its own. The error of the send does not repeat the address, which
// the caller has: a detail has room for few words.
func (HostSystem) SendDatagram(addr netip.AddrPort) error {
	var (
		family int
		to     unix.Sockaddr
	)
	switch a := addr.Addr(); {
	case a.Is4():
		family, to = unix.AF_INET, &unix.SockaddrInet4{Port: int(addr.Port()), Addr: a.As4()}
	case a.Is6() && !a.Is4In6() && a.Zone() == "":
		family, to = unix.AF_INET6, &unix.SockaddrInet6{Port: int(addr.Port()), Addr: a.As16()}
	default:
		return fmt.Errorf("assert: send to %s: not a plain IPv4 or IPv6 address", addr)
	}
	fd, err := unix.Socket(family, unix.SOCK_DGRAM|unix.SOCK_NONBLOCK|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		return noSocket("UDP", err)
	}
	defer unix.Close(fd)
	return callError("send", retryEINTR(func() error { return unix.Sendto(fd, nil, 0, to) }))
}

// VsockConnect makes one connect(2) on a new, non-blocking vsock socket.
func (HostSystem) VsockConnect(cid, port uint32) error {
	fd, err := unix.Socket(unix.AF_VSOCK, unix.SOCK_STREAM|unix.SOCK_NONBLOCK|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		return noSocket("vsock", err)
	}
	defer unix.Close(fd)
	to := &unix.SockaddrVM{CID: cid, Port: port}
	return callError(fmt.Sprintf("vsock connect to %d:%d", cid, port), retryEINTR(func() error { return unix.Connect(fd, to) }))
}

// noSocket is the error of a socket(2) that failed: ErrNoSocket with the cause
// as text only, so that errors.Is never finds the cause's errno.
func noSocket(kind string, cause error) error {
	name := ""
	if errno, ok := cause.(unix.Errno); ok {
		name = unix.ErrnoName(errno) + ", "
	}
	return fmt.Errorf("%w: %s: %s%v", ErrNoSocket, kind, name, cause)
}

// callError wraps the errno of a send or a connect, for errors.Is; nil stays
// nil.
func callError(what string, err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("assert: %s: %w", what, err)
}

// retryEINTR makes the call again for as long as a signal interrupts it.
func retryEINTR(call func() error) error {
	for {
		if err := call(); err != unix.EINTR {
			return err
		}
	}
}

// LookupHost resolves the name with the process's resolver within the timeout.
func (HostSystem) LookupHost(host string, timeout time.Duration) ([]string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	return net.DefaultResolver.LookupHost(ctx, host)
}

// Writable asks access(2) with W_OK. A refusal for permission, a read-only
// file system, an immutable file or a busy executable is false and no error.
func (HostSystem) Writable(path string) (bool, error) {
	switch err := unix.Access(path, unix.W_OK); err {
	case nil:
		return true, nil
	case unix.EACCES, unix.EROFS, unix.EPERM, unix.ETXTBSY:
		return false, nil
	default:
		return false, &fs.PathError{Op: "access", Path: path, Err: err}
	}
}
