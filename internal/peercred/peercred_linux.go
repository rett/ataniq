package peercred

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strconv"
	"sync"

	"golang.org/x/sys/unix"
)

// soPeerPidfd is SO_PEERPIDFD (Linux 6.5). golang.org/x/sys/unix names it for
// some architectures only; the number is the same on all.
const soPeerPidfd = 77

// maxProc bounds what is read from one /proc file.
const maxProc = 64 << 10

// New returns the Reader of the kernel: SO_PEERCRED and SO_PEERPIDFD of a
// *net.UnixConn.
func New() Reader { return system{} }

type system struct{}

// Read implements [Reader].
func (system) Read(c net.Conn) (Peer, error) {
	uc, ok := c.(*net.UnixConn)
	if !ok {
		return nil, ErrNotUnix
	}
	rc, err := uc.SyscallConn()
	if err != nil {
		return nil, err
	}
	var (
		cred  *unix.Ucred
		pidfd = -1
		cerr  error
		perr  error
	)
	if err := rc.Control(func(fd uintptr) {
		cred, cerr = unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED)
		if cerr != nil {
			return
		}
		pidfd, perr = unix.GetsockoptInt(int(fd), unix.SOL_SOCKET, soPeerPidfd)
	}); err != nil {
		return nil, err
	}
	if cerr != nil {
		return nil, fmt.Errorf("peercred: SO_PEERCRED: %w", cerr)
	}
	if perr != nil {
		return nil, fmt.Errorf("%w: SO_PEERPIDFD: %v", ErrNoPidfd, perr)
	}
	p := &peer{uid: cred.Uid, gid: cred.Gid, pid: int(cred.Pid), pidfd: pidfd}
	// The pidfd and the credentials name the same process. A peer that has
	// already exited shows no pid, and is accepted with the credentials the
	// kernel recorded; one that is alive but outside this pid namespace is
	// refused.
	switch got, err := pidfdPID(pidfd); {
	case errors.Is(err, ErrGone):
	case err != nil:
		p.Close()
		return nil, err
	case got != p.pid:
		p.Close()
		return nil, fmt.Errorf("peercred: the pidfd names process %d, the credentials %d", got, p.pid)
	}
	return p, nil
}

type peer struct {
	uid, gid uint32
	pid      int
	mu       sync.Mutex
	pidfd    int // -1 after Close
}

func (p *peer) UID() uint32 { return p.uid }
func (p *peer) GID() uint32 { return p.gid }
func (p *peer) PID() int    { return p.pid }

// pidfdPID is PidfdPID, replaceable in tests.
var pidfdPID = PidfdPID

func (p *peer) Pidfd() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.pidfd
}

func (p *peer) Close() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.pidfd < 0 {
		return nil
	}
	fd := p.pidfd
	p.pidfd = -1
	return unix.Close(fd)
}

// Cgroup reads /proc/PID/cgroup for the pid the pidfd names, and checks again
// afterwards that the pidfd names the same process and that it has not
// exited, so the path is the one of the peer and not of a process that took
// its pid. It holds the lock for all of it, so a concurrent Close cannot let
// the descriptor number be reused by another descriptor while it is read.
func (p *peer) Cgroup() (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	fd := p.pidfd
	if fd < 0 {
		return "", os.ErrClosed
	}
	if exited(fd) {
		return "", ErrGone
	}
	pid, err := pidfdPID(fd)
	if err != nil {
		return "", err
	}
	text, err := readProc("/proc/" + strconv.Itoa(pid) + "/cgroup")
	if err != nil {
		return "", err
	}
	if again, err := pidfdPID(fd); err != nil || again != pid || exited(fd) {
		return "", ErrGone
	}
	return ParseCgroup(text)
}

// exited reports whether the process of a pidfd has exited: the descriptor is
// then readable.
func exited(fd int) bool {
	fds := []unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}}
	for {
		n, err := unix.Poll(fds, 0)
		if errors.Is(err, unix.EINTR) {
			continue
		}
		return err != nil || n > 0
	}
}

// PidfdPID returns the process id, in the caller's pid namespace, that a pidfd
// names, read from the "Pid:" line of /proc/self/fdinfo. A process that has
// been reaped shows -1, which is [ErrGone]; one that is alive but not visible
// in this pid namespace shows 0, which is [ErrOtherNamespace].
func PidfdPID(fd int) (int, error) {
	b, err := readProc("/proc/self/fdinfo/" + strconv.Itoa(fd))
	if err != nil {
		return 0, err
	}
	return parseFdinfoPid(b)
}

// parseFdinfoPid returns the "Pid:" of the text of a pidfd's fdinfo file.
func parseFdinfoPid(text string) (int, error) {
	for _, line := range bytes.Split([]byte(text), []byte("\n")) {
		rest, ok := bytes.CutPrefix(line, []byte("Pid:"))
		if !ok {
			continue
		}
		n, err := strconv.Atoi(string(bytes.TrimSpace(rest)))
		switch {
		case err != nil:
			return 0, errors.New("peercred: unreadable Pid line in the fdinfo of the pidfd")
		case n == 0:
			return 0, ErrOtherNamespace
		case n < 0:
			return 0, ErrGone
		}
		return n, nil
	}
	return 0, errors.New("peercred: no Pid line in the fdinfo of the pidfd")
}

func readProc(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxProc))
	return string(b), err
}
