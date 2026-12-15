// Package peeradmit admits the process at the other end of a Unix stream
// connection on Linux by its kernel evidence, before a byte is read: its
// uid, the pidfd the kernel recorded at connect, the leader's live state,
// its thread count, and the control group of the leader and of every thread.
//
// [Walk] is the one admission. It refuses a process whose main thread has
// exited, even when other threads remain alive, and a process with more than
// [MaxThreads] threads, which bounds the task walk per connection. The pidfd
// spans the numeric PID lookup, all task reads and the final liveness poll.
// A later migration, inheritance or transfer of the connection is invisible:
// any admitted process can pass its connection on. The cgroup path is read
// in the reader's cgroup namespace.
//
// The holder's hook port and the render broker's gate socket share it, so
// both reach a decision the same way. [Reader] supplies the evidence:
// [Kernel] reads it from the kernel, [Fake] answers from fields for tests.
package peeradmit

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

const (
	procLimit = 4096
	// The Groups line in status can contain 65,536 decimal gids of up to
	// ten digits plus a separator each. Leave room for the other fields.
	statusLimit = 1 << 20
	// Bound the work one peer can demand on a serial port (the hook port).
	maxPeerThreads = 4096

	// MaxThreads is the most threads an admitted peer may have.
	MaxThreads = maxPeerThreads
)

// ErrRefused is the refusal of a peer whose evidence does not meet the rule
// or cannot be judged. ErrLeaderState, which wraps it, is the refusal of a
// peer whose leader is not live (exited, a zombie or dead).
var ErrRefused = errors.New("peeradmit: peer refused")
var ErrLeaderState = fmt.Errorf("%w: leader state", ErrRefused)

var errPeer = ErrRefused
var errLeaderState = ErrLeaderState

// Reader supplies kernel evidence. PIDFD transfers ownership to the caller.
// Proc records are complete or return an error on overflow.
type Reader interface {
	Credentials(net.Conn) (*unix.Ucred, error)
	PIDFD(net.Conn) (int, error)
	FDInfo(fd int) ([]byte, error)
	Stat(pid int) ([]byte, error)
	Status(pid int) ([]byte, error)
	Threads(pid int) ([]string, error)
	Cgroup(pid int, tid string) ([]byte, error)
	Alive(fd int) (bool, error)
	CloseFD(fd int) error
}

// Kernel is the [Reader] of the running kernel: SO_PEERCRED, SO_PEERPIDFD,
// the pidfd's fdinfo and the peer's proc records.
type Kernel struct{}

func socketOption[T any](c net.Conn, read func(int) (T, error)) (v T, err error) {
	u, ok := c.(*net.UnixConn)
	if !ok {
		return v, errPeer
	}
	rc, err := u.SyscallConn()
	if err != nil {
		return v, err
	}
	var opErr error
	if err = rc.Control(func(fd uintptr) { v, opErr = read(int(fd)) }); err != nil {
		return v, err
	}
	return v, opErr
}

func (Kernel) Credentials(c net.Conn) (*unix.Ucred, error) {
	return socketOption(c, func(fd int) (*unix.Ucred, error) { return unix.GetsockoptUcred(fd, unix.SOL_SOCKET, unix.SO_PEERCRED) })
}

func (Kernel) PIDFD(c net.Conn) (int, error) {
	return socketOption(c, func(fd int) (int, error) { return unix.GetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_PEERPIDFD) })
}

func readProc(name string, limit int) ([]byte, error) {
	f, err := os.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, int64(limit)+1))
	if len(b) > limit {
		return nil, errPeer
	}
	return b, err
}

func (Kernel) FDInfo(fd int) ([]byte, error) {
	return readProc("/proc/self/fdinfo/"+strconv.Itoa(fd), procLimit)
}

func (Kernel) Stat(pid int) ([]byte, error) {
	return readProc("/proc/"+strconv.Itoa(pid)+"/stat", procLimit)
}

func (Kernel) Status(pid int) ([]byte, error) {
	return readProc("/proc/"+strconv.Itoa(pid)+"/status", statusLimit)
}

func (Kernel) Threads(pid int) ([]string, error) {
	dir, err := os.Open("/proc/" + strconv.Itoa(pid) + "/task")
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	// Threads can be created since the status read. One extra name
	// lets admit detect overflow without reading the rest of the list.
	return dir.Readdirnames(maxPeerThreads + 1)
}

func (Kernel) Cgroup(pid int, tid string) ([]byte, error) {
	return readProc("/proc/"+strconv.Itoa(pid)+"/task/"+tid+"/cgroup", procLimit)
}

func (Kernel) Alive(fd int) (bool, error) { return aliveWith(fd, unix.Poll) }

// aliveWith is Alive with the poll call supplied, so a test can make it fail
// with EINTR. A signal that interrupts the poll says nothing about the peer,
// so the poll is repeated.
func aliveWith(fd int, pollFn func([]unix.PollFd, int) (int, error)) (bool, error) {
	poll := []unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}}
	for {
		n, err := pollFn(poll, 0)
		if errors.Is(err, unix.EINTR) {
			continue
		}
		return n == 0 && err == nil, err
	}
}

func (Kernel) CloseFD(fd int) error { return unix.Close(fd) }

func validGroup(s string) bool {
	if len(s) > procLimit || !strings.HasPrefix(s, "/") || path.Clean(s) != s {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] == 0x7f {
			return false
		}
	}
	return true
}

// ValidGroup reports whether s is an absolute, clean cgroup path of at most
// 4096 bytes without ASCII control bytes (0x00–0x1f and 0x7f). "/" is valid
// here, but no rule admits it as a reference.
func ValidGroup(s string) bool { return validGroup(s) }

// ControlGroup extracts the path from exactly one bounded unified-hierarchy record.
func ControlGroup(record []byte) (string, error) {
	line := strings.TrimSuffix(string(record), "\n")
	group, ok := strings.CutPrefix(line, "0::")
	if len(record) > procLimit || !ok || !validGroup(group) {
		return "", errPeer
	}
	return group, nil
}

func withinGroup(ref, group string) bool {
	return validGroup(ref) && ref != "/" && validGroup(group) && (group == ref || strings.HasPrefix(group, ref+"/"))
}

// WithinGroup reports whether group is ref or below it, ref being a valid
// group other than "/".
func WithinGroup(ref, group string) bool { return withinGroup(ref, group) }

// Rule is what one admission requires of a peer: its uid and its cgroup,
// which is the reference itself (Exact) or the reference and below it.
type Rule struct {
	UID   uint32
	Ref   string
	Exact bool
}

// Allows reports whether a task in group meets the rule's cgroup.
func (r Rule) Allows(group string) bool {
	if r.Exact {
		return validGroup(r.Ref) && r.Ref != "/" && validGroup(group) && group == r.Ref
	}
	return withinGroup(r.Ref, group)
}

func checkTaskGroup(p Reader, pid int, tid string, r Rule) error {
	record, err := p.Cgroup(pid, tid)
	if err != nil {
		return err
	}
	group, err := ControlGroup(record)
	if err != nil || !r.Allows(group) {
		return errPeer
	}
	return nil
}

func allowedThreadCount(status []byte) bool {
	if len(status) > statusLimit {
		return false
	}
	found := false
	for line := range bytes.SplitSeq(status, []byte{'\n'}) {
		value, ok := bytes.CutPrefix(line, []byte("Threads:"))
		if !ok {
			continue
		}
		n, err := strconv.ParseUint(string(bytes.TrimSpace(value)), 10, 32)
		if found || err != nil || n == 0 || n > maxPeerThreads {
			return false
		}
		found = true
	}
	return found
}

// Field 2 of proc stat is a parenthesized comm which can itself contain
// spaces, newlines and closing parentheses. Field 3 follows the last ')'.
func liveLeader(pid int, stat []byte) bool {
	if len(stat) > procLimit {
		return false
	}
	pidText, rest, ok := strings.Cut(string(stat), " (")
	if !ok || pidText != strconv.Itoa(pid) {
		return false
	}
	end := strings.LastIndexByte(rest, ')')
	if end < 0 {
		return false
	}
	state := rest[end+1:]
	return len(state) >= 3 && state[0] == ' ' && state[2] == ' ' && strings.IndexByte("RSDTtPI", state[1]) >= 0
}

// Walk checks the connecting process of c against r at admission, before
// any read, through p: the uid, the pidfd's PID, the leader's live state and
// cgroup, the thread count, every thread's cgroup (a thread that exits during
// the walk is skipped) and the pidfd's liveness after the reads. It reads
// nothing from c and does not close it. A refusal is an error; one that
// judges the evidence wraps [ErrRefused], and a failed read is returned as
// it is.
func Walk(c net.Conn, p Reader, r Rule) error {
	cred, err := p.Credentials(c)
	if err != nil {
		return err
	}
	if cred == nil || cred.Uid != r.UID || cred.Pid <= 0 {
		return errPeer
	}
	fd, err := p.PIDFD(c)
	if err != nil {
		return err
	}
	defer p.CloseFD(fd)
	info, err := p.FDInfo(fd)
	if err != nil {
		return err
	}
	if len(info) > procLimit {
		return errPeer
	}
	pid := 0
	for line := range strings.SplitSeq(string(info), "\n") {
		if value, found := strings.CutPrefix(line, "Pid:"); found {
			n, err := strconv.Atoi(strings.TrimSpace(value))
			if err != nil || n != int(cred.Pid) || pid != 0 {
				return errPeer
			}
			pid = n
		}
	}
	if pid == 0 {
		return errPeer
	}
	// An exited leader can keep reporting its former cgroup while the
	// remaining threads keep the pidfd alive.
	stat, err := p.Stat(pid)
	if err != nil {
		return err
	}
	if !liveLeader(pid, stat) {
		return errLeaderState
	}
	leader := strconv.Itoa(pid)
	if err := checkTaskGroup(p, pid, leader, r); err != nil {
		return err
	}
	status, err := p.Status(pid)
	if err != nil {
		return err
	}
	if !allowedThreadCount(status) {
		return errPeer
	}
	threads, err := p.Threads(pid)
	if err != nil {
		return err
	}
	if len(threads) > maxPeerThreads {
		return errPeer
	}
	leaderSeen := false
	for _, tid := range threads {
		if tid == leader {
			leaderSeen = true
			continue
		}
		if err := checkTaskGroup(p, pid, tid, r); err != nil {
			// The task directory is scoped to this process. A worker
			// can exit between enumeration and opening or reading cgroup.
			if errors.Is(err, unix.ENOENT) || errors.Is(err, unix.ESRCH) {
				continue
			}
			return err
		}
	}
	if !leaderSeen {
		return errPeer
	}
	alive, err := p.Alive(fd)
	if err != nil {
		return fmt.Errorf("pidfd poll: %w", err)
	}
	if !alive {
		return errPeer
	}
	return nil
}
