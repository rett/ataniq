//go:build linux

package assert

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/netip"
	"os"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"ataniq/internal/leadsandbox/sandboxnet"
)

// DefaultMountInfoPath is the mount table of the calling process.
const DefaultMountInfoPath = "/proc/self/mountinfo"

// HostSystem is the real System, for Linux. The zero value is ready to use.
// It starts no process and creates no file. For assertion 12 it sends empty
// datagrams, asks for vsock connections and opens and closes raw sockets. The
// only ways it sends bytes on a connection are Ask, which sends one request to a
// loopback address only, and AskSocket, which sends one to a Unix socket.
type HostSystem struct {
	// MountInfoPath overrides DefaultMountInfoPath (tests give a file).
	MountInfoPath string
}

var _ System = HostSystem{}

var _ SocketSystem = HostSystem{}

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

// RawSocket makes one socket(2) and closes what it opened at once. Nothing is
// bound, sent or received.
func (HostSystem) RawSocket(family, typ, proto int) error {
	fd, err := unix.Socket(family, typ|unix.SOCK_CLOEXEC, proto)
	if err != nil {
		return fmt.Errorf("assert: socket %d/%d/%d: %w", family, typ, proto, err)
	}
	// The socket opened, which is the answer; a failed close changes nothing
	// of it.
	_ = unix.Close(fd)
	return nil
}

// errAskNotLoopback is Ask's refusal of an address that is not loopback.
var errAskNotLoopback = errors.New("assert: ask: only a loopback address")

// Ask connects to a loopback address over TCP, writes the request and reads
// the head of the answer, all before one deadline taken before the dial. It
// reads nothing past the head and closes the connection.
func (HostSystem) Ask(addr netip.AddrPort, request []byte, limit int, timeout time.Duration) ([]byte, error) {
	if !addr.Addr().IsLoopback() {
		return nil, errAskNotLoopback
	}
	return exchange("tcp", addr.String(), request, limit, timeout)
}

// errAskNotAbsolute is AskSocket's refusal of a path that is not absolute.
var errAskNotAbsolute = errors.New("assert: ask: only the absolute path of a socket")

// AskSocket is Ask over the Unix socket at an absolute path.
func (HostSystem) AskSocket(path string, request []byte, limit int, timeout time.Duration) ([]byte, error) {
	if !strings.HasPrefix(path, "/") {
		return nil, errAskNotAbsolute
	}
	return exchange("unix", path, request, limit, timeout)
}

// TIOCSTINowhere makes one ioctl(2) with TIOCSTI on descriptor -1.
func (HostSystem) TIOCSTINowhere() error {
	if _, _, errno := unix.Syscall(unix.SYS_IOCTL, ^uintptr(0), unix.TIOCSTI, 0); errno != 0 {
		return fmt.Errorf("assert: ioctl TIOCSTI on -1: %w", errno)
	}
	return nil
}

// Descriptors lists /proc/self/fd.
func (HostSystem) Descriptors(limit int) ([]Descriptor, error) {
	const dir = "/proc/self/fd"
	f, err := os.Open(dir)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	// One more for the descriptor of the folder itself, and one to see that
	// there are too many.
	names, err := f.Readdirnames(limit + 2)
	if err != nil && err != io.EOF {
		return nil, &fs.PathError{Op: "readdir", Path: dir, Err: err}
	}
	if len(names) > limit+1 {
		return nil, fmt.Errorf("assert: list %s: %w (limit %d descriptors)", dir, ErrTooLarge, limit)
	}
	var out []Descriptor
	for _, name := range names {
		n, err := strconv.Atoi(name)
		if err != nil {
			return nil, fmt.Errorf("assert: list %s: an entry is not a number", dir)
		}
		if n == int(f.Fd()) {
			continue
		}
		flags, err := unix.FcntlInt(uintptr(n), unix.F_GETFD, 0)
		if err != nil {
			return nil, fmt.Errorf("assert: descriptor %d: %w", n, err)
		}
		target, err := os.Readlink(dir + "/" + name)
		if err != nil {
			return nil, err
		}
		out = append(out, Descriptor{Number: n, CloseOnExec: flags&unix.FD_CLOEXEC != 0, Target: target})
	}
	slices.SortFunc(out, func(a, b Descriptor) int { return a.Number - b.Number })
	return out, nil
}

// exchange writes the request on a new connection and reads the head of the
// answer, all before one deadline.
func exchange(network, address string, request []byte, limit int, timeout time.Duration) ([]byte, error) {
	if limit < 1 {
		return nil, fmt.Errorf("assert: ask: the limit %d is not positive", limit)
	}
	deadline := time.Now().Add(timeout)
	d := net.Dialer{Deadline: deadline}
	conn, err := d.Dial(network, address)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	if err := conn.SetDeadline(deadline); err != nil {
		return nil, err
	}
	if _, err := conn.Write(request); err != nil {
		return nil, err
	}
	return sandboxnet.ReadProxyHead(conn, limit)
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
