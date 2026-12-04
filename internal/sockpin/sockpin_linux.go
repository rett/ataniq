//go:build linux

package sockpin

import (
	"fmt"
	"strconv"
	"strings"
	"sync"

	"golang.org/x/sys/unix"
)

// Pin is an O_PATH descriptor on one socket entry, with the identity that was
// read from it. It is safe for concurrent use.
type Pin struct {
	mu sync.RWMutex
	fd int // -1 once closed
	id ID
}

// Open pins the entry name beneath the open folder dirfd. The folder is the
// caller's: it was opened and judged by the caller. The name must be one plain
// entry name (ErrName otherwise, and nothing is opened). The entry is opened
// with O_PATH and without following a link, and its type is read from the new
// descriptor: a link is ErrLink, anything but a socket is ErrNotSocket, a
// missing entry is ErrNotExist. Every refusal closes the descriptor.
func Open(dirfd int, name string) (*Pin, error) {
	if !plainName(name) {
		return nil, ErrName
	}
	var fd int
	var err error
	for {
		fd, err = unix.Openat(dirfd, name, unix.O_PATH|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		if err != unix.EINTR {
			break
		}
	}
	switch err {
	case nil:
	case unix.ENOENT:
		return nil, ErrNotExist
	case unix.ELOOP:
		return nil, ErrLink
	default:
		return nil, fmt.Errorf("sockpin: openat: %w", err)
	}
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		unix.Close(fd)
		return nil, fmt.Errorf("sockpin: fstat: %w", err)
	}
	switch st.Mode & unix.S_IFMT {
	case unix.S_IFSOCK:
	case unix.S_IFLNK:
		unix.Close(fd)
		return nil, ErrLink
	default:
		unix.Close(fd)
		return nil, ErrNotSocket
	}
	return &Pin{fd: fd, id: ID{Dev: uint64(st.Dev), Ino: uint64(st.Ino)}}, nil
}

// OpenExpect is Open, then ErrOtherInode unless the pinned entry's ID is want.
// The pin is closed on that refusal.
func OpenExpect(dirfd int, name string, want ID) (*Pin, error) {
	p, err := Open(dirfd, name)
	if err != nil {
		return nil, err
	}
	if p.id != want {
		p.Close()
		return nil, ErrOtherInode
	}
	return p, nil
}

// ID returns the device and inode of the pinned entry.
func (p *Pin) ID() ID { return p.id }

// Close closes the pin's descriptor. A second Close is no error and closes
// nothing twice.
func (p *Pin) Close() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.fd < 0 {
		return nil
	}
	fd := p.fd
	p.fd = -1
	return unix.Close(fd)
}

// Connect connects a new stream socket to the pinned socket, through the pin
// (as /proc/self/fd/N), and returns it: a connected, blocking, close-on-exec
// descriptor that the caller owns. It never waits: a full queue is ErrBusy, at
// once, and the caller retries under its own deadline. Nothing listening is
// ErrRefused; a closed pin is ErrClosed. Every failure closes the new socket
// and returns -1. One pin serves any number of connects. It never falls back
// to a path.
func (p *Pin) Connect() (int, error) {
	p.mu.RLock()
	defer p.mu.RUnlock()
	if p.fd < 0 {
		return -1, ErrClosed
	}
	s, err := unix.Socket(unix.AF_UNIX, unix.SOCK_STREAM|unix.SOCK_CLOEXEC|unix.SOCK_NONBLOCK, 0)
	if err != nil {
		return -1, fmt.Errorf("sockpin: socket: %w", err)
	}
	addr := &unix.SockaddrUnix{Name: "/proc/self/fd/" + strconv.Itoa(p.fd)}
	for {
		err = unix.Connect(s, addr)
		if err != unix.EINTR {
			break
		}
	}
	switch err {
	case nil:
	case unix.EAGAIN:
		unix.Close(s)
		return -1, ErrBusy
	case unix.ECONNREFUSED:
		unix.Close(s)
		return -1, ErrRefused
	default:
		unix.Close(s)
		return -1, fmt.Errorf("sockpin: connect: %w", err)
	}
	if err := unix.SetNonblock(s, false); err != nil {
		unix.Close(s)
		return -1, fmt.Errorf("sockpin: blocking mode: %w", err)
	}
	return s, nil
}

// plainName reports whether name is one entry name: not empty, not "." or "..",
// no slash and no NUL byte.
func plainName(name string) bool {
	return name != "" && name != "." && name != ".." && !strings.ContainsAny(name, "/\x00")
}
