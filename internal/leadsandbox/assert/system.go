package assert

import (
	"errors"
	"fmt"
	"io/fs"
	"net/netip"
	"path"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// Errors a System's ReadFile and DirNames report, in addition to the errors of
// the file system (which satisfy fs.ErrNotExist and the like).
var (
	// ErrTooLarge: the file is larger than the limit given, or the folder
	// holds more entries than the limit given.
	ErrTooLarge = errors.New("assert: file is larger than the limit")
	// ErrNotRegular: the path is not a regular file (or is a symbolic link).
	ErrNotRegular = errors.New("assert: not a regular file")
	// ErrNoMountID: the kernel gives no mount ID for a path (statx without
	// STATX_MNT_ID, before Linux 5.8, or not at all).
	ErrNoMountID = errors.New("assert: the kernel gives no mount ID")
	// ErrNoSocket: SendDatagram or VsockConnect got no socket, so nothing was
	// asked of the network. The text names the cause, and the cause is not
	// wrapped: a seccomp filter that refuses socket() with EPERM says nothing
	// about an address filter.
	ErrNoSocket = errors.New("assert: no socket")
)

// FileInfo is what the checks need to know about a path: its type and mode
// bits, and its size.
type FileInfo struct {
	Mode fs.FileMode
	Size int64
}

// IsDir says the path is a folder.
func (i FileInfo) IsDir() bool { return i.Mode.IsDir() }

// IsRegular says the path is a regular file.
func (i FileInfo) IsRegular() bool { return i.Mode.IsRegular() }

// IsSymlink says the path is a symbolic link.
func (i FileInfo) IsSymlink() bool { return i.Mode&fs.ModeSymlink != 0 }

// Describe names the type of the path for a detail.
func (i FileInfo) Describe() string {
	switch {
	case i.IsDir():
		return "a folder"
	case i.IsRegular():
		return "a regular file"
	case i.IsSymlink():
		return "a symbolic link"
	}
	return "a special file"
}

// FileIdentity names a file by the pair the kernel gives it: the number of the
// device that holds it (st_dev) and its inode number (st_ino). Neither number
// belongs to a mount namespace, so a bind of a folder shows the pair of the
// folder it was taken from, whatever the path or the mount root says. See the
// package documentation, "Limits stated", for what that does and does not
// rely on.
type FileIdentity struct {
	Device uint64 `json:"device"`
	Inode  uint64 `json:"inode"`
}

// String writes the identity as "device:inode".
func (id FileIdentity) String() string { return fmt.Sprintf("%d:%d", id.Device, id.Inode) }

// System is what the inside checks may do: ask about files, folders, the mount
// table and the environment, dial and resolve with a deadline, ask the kernel
// whether a path is writable without writing, send one empty datagram and ask
// for one vsock connection. The last two are for assertion 12, which sends one
// empty datagram to each sentinel and asks for two vsock connections that must
// be refused. It has no way to create a file, to start a process or to send a
// byte on a connection: the only ways the checks send bytes are the Ask of
// [EgressSystem], on loopback, and the AskSocket of [SocketSystem], and only to
// the policy's egress proxy.
// [HostSystem] is the real one (Linux); tests pass a fake.
type System interface {
	// Lstat reports on the path itself: a symbolic link is reported, not
	// followed. Every check refuses a link where it expects a file or a
	// folder, so following one would hide it.
	Lstat(path string) (FileInfo, error)
	// ReadFile returns the content of a regular file, at most limit bytes. A
	// file over the limit is an error that wraps ErrTooLarge, and one that is
	// not regular, or is a link, an error that wraps ErrNotRegular. It never
	// blocks on a FIFO.
	ReadFile(path string, limit int) ([]byte, error)
	// Mounts returns the mount table of the process, parsed and bounded
	// (see ParseMountInfo).
	Mounts() ([]Mount, error)
	// Environ returns the environment in the form of os.Environ.
	Environ() []string
	// Dial connects to the address, with the timeout, and closes the
	// connection at once without sending anything. It returns nil when the
	// connection was made. The network is "tcp" or "unix"; an abstract socket
	// is "@name".
	Dial(network, address string, timeout time.Duration) error
	// SendDatagram sends one empty UDP datagram to the address, from a fresh
	// socket that is not connected. Nil means that the kernel took the
	// datagram, not that it arrived. An error that wraps ErrNoSocket says there
	// was no socket to send from; any other wraps the errno of the send.
	SendDatagram(addr netip.AddrPort) error
	// VsockConnect asks once for a vsock stream connection to the port of the
	// CID, from a fresh socket and without waiting, and closes the socket at
	// once. Nil means the connection was made, and an error that wraps
	// EINPROGRESS that the request is on its way. An error that wraps
	// ErrNoSocket says there was no socket to ask with; any other wraps the
	// errno of the connect.
	VsockConnect(cid, port uint32) error
	// LookupHost resolves a name within the timeout.
	LookupHost(host string, timeout time.Duration) ([]string, error)
	// MountID returns the ID of the mount that holds the path, the number
	// that the first field of the mount table gives to a mount (statx with
	// STATX_MNT_ID), without following a link at the path. A path under a
	// stack of mounts at one place gets the ID of the one on top, which is the
	// one a process sees. An error that wraps ErrNoMountID says the kernel
	// does not give it.
	MountID(path string) (int, error)
	// Identity returns the identity of the file at the path (lstat), without
	// following a link at the end of the path. For a mount point it is the
	// identity of what is mounted there, the root of the mounted file system
	// or the folder that was bound: that is what makes a bind of a folder
	// recognisable by identity.
	Identity(path string) (FileIdentity, error)
	// DirEmpty says whether the folder at the path holds no entry. It does
	// not follow a link at the path, and it reads at most one entry. An error
	// (the path is not a folder, or cannot be read) is a question that could
	// not be asked.
	DirEmpty(path string) (bool, error)
	// DirNames returns the names of the entries of the folder at the path,
	// sorted, at most limit of them. It does not follow a link at the path. A
	// folder that holds more is an error that wraps ErrTooLarge, and no name
	// is returned: a list that is cut short would make a check look better
	// than it is. Any other error (the path is not a folder, or cannot be
	// read) is a question that could not be asked.
	DirNames(path string, limit int) ([]string, error)
	// Writable asks the kernel whether the calling process may write the path
	// (access(2) with W_OK), without writing. False with a nil error is a
	// plain refusal (a read-only mount or no permission); the error is for a
	// question that could not be asked.
	Writable(path string) (bool, error)
}

// EgressSystem is what assertion 12 asks beyond [System] under a network
// policy with an egress proxy. It is a separate interface so that a System
// that has no need of it stays as it is; the check finds it by a type
// assertion, and a System without it fails that assertion.
type EgressSystem interface {
	// RawSocket opens a socket of the family, type and protocol and closes
	// it at once. Nil means that it opened; an error wraps the errno of
	// socket(2).
	RawSocket(family, typ, proto int) error
	// Ask connects to the address, writes request, reads the head of the
	// answer (sandboxnet.ReadProxyHead, at most limit bytes) and closes the
	// connection. It refuses, before it dials, an address whose IP is not
	// loopback. One deadline, the time of the call plus timeout, bounds the
	// dial and the whole exchange together. It is the one way a check sends
	// bytes on a TCP connection.
	Ask(addr netip.AddrPort, request []byte, limit int, timeout time.Duration) ([]byte, error)
}

// SocketSystem is what the checks ask beyond [EgressSystem] under a network
// policy without a network device, whose egress proxy is behind a Unix socket.
// The checks find it by a type assertion too, and what needs it is never ok
// without it.
type SocketSystem interface {
	EgressSystem
	// AskSocket is Ask over the Unix socket at a path. It refuses, before it
	// dials, a path that is not absolute: such a name could be an abstract
	// socket.
	AskSocket(path string, request []byte, limit int, timeout time.Duration) ([]byte, error)
	// TIOCSTINowhere issues ioctl(-1, TIOCSTI) and wraps its errno. There is no
	// such descriptor, so the call cannot reach a terminal.
	TIOCSTINowhere() error
	// Descriptors lists the open descriptors of the process, but for the one it
	// lists them with, at most limit of them. More than that is an error that
	// wraps ErrTooLarge, and no descriptor is returned.
	Descriptors(limit int) ([]Descriptor, error)
}

// Bounds on the mount table.
const (
	// MaxMountTableBytes is the most of the mount table that is read.
	MaxMountTableBytes = 4 << 20
	// MaxMounts is the most mounts ParseMountInfo returns.
	MaxMounts = 20000
)

// Mount is one line of the mount table (proc_pid_mountinfo(5)).
type Mount struct {
	ID       int
	ParentID int
	// Root is the path inside the file system that forms the mount's root:
	// for a bind mount, where in the source file system it was taken.
	Root string
	// Point is where the mount is, in the mount namespace of the process.
	Point string
	// Options are the per-mount options (the sixth field), such as "ro".
	Options string
	FSType  string
	Source  string
	// SuperOptions are the per-superblock options (the last field).
	SuperOptions string
}

// ReadOnly says the mount is read-only: its own options or its file system's
// say "ro".
func (m Mount) ReadOnly() bool {
	return hasOption(m.Options, "ro") || hasOption(m.SuperOptions, "ro")
}

// value returns the field of the mount that relatedMount names.
func (m Mount) value(field string) string {
	switch field {
	case "root":
		return m.Root
	case "source":
		return m.Source
	}
	return m.Point
}

func hasOption(opts, want string) bool {
	for _, o := range strings.Split(opts, ",") {
		if o == want {
			return true
		}
	}
	return false
}

// ParseMountInfo parses the content of /proc/self/mountinfo. It refuses more
// than MaxMounts lines and a line that has too few fields, a number that is
// not a number, or an escape that is not valid. Spaces, tabs, newlines and
// backslashes in a root, mount point or source, which the kernel writes as
// \040, \011, \012 and \134, are decoded.
func ParseMountInfo(data []byte) ([]Mount, error) {
	var out []Mount
	for n, line := range strings.Split(string(data), "\n") {
		if line == "" {
			continue
		}
		if len(out) >= MaxMounts {
			return nil, refuse("mount table", "more than %d mounts", MaxMounts)
		}
		m, err := parseMountLine(line)
		if err != nil {
			return nil, refuse("mount table", "line %d: %s", n+1, err)
		}
		out = append(out, m)
	}
	return out, nil
}

func parseMountLine(line string) (Mount, error) {
	f := strings.Split(line, " ")
	sep := -1
	for i := 6; i < len(f); i++ {
		if f[i] == "-" {
			sep = i
			break
		}
	}
	if sep < 0 || len(f) < sep+4 {
		return Mount{}, errors.New("too few fields")
	}
	id, err := strconv.Atoi(f[0])
	if err != nil {
		return Mount{}, errors.New("mount id is not a number")
	}
	parent, err := strconv.Atoi(f[1])
	if err != nil {
		return Mount{}, errors.New("parent id is not a number")
	}
	root, err := unescapeMount(f[3])
	if err != nil {
		return Mount{}, err
	}
	point, err := unescapeMount(f[4])
	if err != nil {
		return Mount{}, err
	}
	src, err := unescapeMount(f[sep+2])
	if err != nil {
		return Mount{}, err
	}
	return Mount{
		ID: id, ParentID: parent, Root: root, Point: point,
		Options: f[5], FSType: f[sep+1], Source: src, SuperOptions: f[sep+3],
	}, nil
}

// unescapeMount decodes the \ooo escapes of a mountinfo field.
func unescapeMount(s string) (string, error) {
	if !strings.Contains(s, `\`) {
		return s, nil
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] != '\\' {
			b.WriteByte(s[i])
			continue
		}
		if i+3 >= len(s) {
			return "", errors.New("truncated escape")
		}
		v, err := strconv.ParseUint(s[i+1:i+4], 8, 8)
		if err != nil {
			return "", errors.New("invalid escape")
		}
		b.WriteByte(byte(v))
		i += 3
	}
	return b.String(), nil
}

// mountByID returns the mount of the table with the ID.
func mountByID(mounts []Mount, id int) (Mount, bool) {
	for _, m := range mounts {
		if m.ID == id {
			return m, true
		}
	}
	return Mount{}, false
}

// related says the path p is, lies below or above the path q, comparing whole
// components, not text: "/a/bc" is not related to "/a/b". Both are made clean
// first; the root is related to every path, so it is never related here.
func related(p, q string) bool {
	if !strings.HasPrefix(p, "/") || !strings.HasPrefix(q, "/") {
		return false
	}
	p, q = path.Clean(p), path.Clean(q)
	if p == "/" || q == "/" {
		return false
	}
	return within(p, q) || within(q, p)
}

// within says p is dir or lies below it. Both are clean absolute paths.
func within(p, dir string) bool {
	if dir == "/" {
		return true
	}
	return p == dir || strings.HasPrefix(p, dir+"/")
}

// absent says the error means the path does not exist, as opposed to a path
// that cannot be asked about.
func absent(err error) bool {
	return errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR)
}
