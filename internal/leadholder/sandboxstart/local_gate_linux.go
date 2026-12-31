//go:build linux && !ataniq_canary && !ataniq_devlaunch

package sandboxstart

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"time"

	"golang.org/x/sys/unix"

	"ataniq/internal/leadsandbox/assert"
	"ataniq/internal/leadsandbox/startwire"
)

var (
	errLocalTimeout = errors.New("nothing came in time")
	errLocalExited  = errors.New("the sandbox ended")
	errLocalPeer    = errors.New("another program connected to the start socket")
	errLocalNoise   = errors.New("the sandbox did not wait for the release")
)

// localGate is the listening socket of one start: start.sock in the runtime
// folder of the role, which the plan's pass-through step connects to.
type localGate struct {
	dir int
	ln  *os.File
	id  assert.FileIdentity
}

// listenLocalGate opens the socket. A socket of that name is the leftover of a
// holder that was killed, since the role lock is held, and is removed.
func listenLocalGate(runtimeDir string) (_ *localGate, err error) {
	dir, err := openRuntimeFolder(runtimeDir)
	if err != nil {
		return nil, err
	}
	g := &localGate{dir: dir}
	defer func() {
		if err != nil {
			err = errors.Join(err, g.close())
		}
	}()
	switch _, err := g.entry(); {
	case err == nil:
		if err := unlink(dir, startSockName, false); err != nil {
			return nil, err
		}
	case !errors.Is(err, unix.ENOENT):
		return nil, err
	}
	fd, err := unix.Socket(unix.AF_UNIX, unix.SOCK_STREAM|unix.SOCK_CLOEXEC|unix.SOCK_NONBLOCK, 0)
	if err != nil {
		return nil, fmt.Errorf("make the start socket: %w", err)
	}
	g.ln = os.NewFile(uintptr(fd), startSockName)
	// The path of a socket has room for 107 bytes: the folder's descriptor is
	// shorter than its name.
	if err := unix.Bind(fd, &unix.SockaddrUnix{Name: "/proc/self/fd/" + strconv.Itoa(dir) + "/" + startSockName}); err != nil {
		return nil, fmt.Errorf("bind the start socket: %w", err)
	}
	if g.id, err = g.entry(); err != nil {
		return nil, err
	}
	if err := unix.Fchmodat(dir, startSockName, 0o600, 0); err != nil {
		return nil, fmt.Errorf("protect the start socket: %w", err)
	}
	if err := unix.Listen(fd, 1); err != nil {
		return nil, fmt.Errorf("listen on the start socket: %w", err)
	}
	return g, nil
}

// entry is the identity of the socket in the folder. Anything else of its name
// is refused.
func (g *localGate) entry() (assert.FileIdentity, error) {
	var st unix.Stat_t
	if err := unix.Fstatat(g.dir, startSockName, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return assert.FileIdentity{}, fmt.Errorf("look at the start socket: %w", err)
	}
	if st.Mode&unix.S_IFMT != unix.S_IFSOCK || st.Uid != uint32(unix.Geteuid()) {
		return assert.FileIdentity{}, fmt.Errorf("the entry %s of the runtime folder is not a socket of the calling user", startSockName)
	}
	return assert.FileIdentity{Device: st.Dev, Inode: st.Ino}, nil
}

// close closes the socket and removes its own entry, once.
func (g *localGate) close() error {
	if g.dir < 0 {
		return nil
	}
	var errs []error
	if g.ln != nil {
		errs = append(errs, g.ln.Close())
	}
	if g.id != (assert.FileIdentity{}) {
		switch id, err := g.entry(); {
		case errors.Is(err, unix.ENOENT):
		case err != nil:
			errs = append(errs, err)
		case id != g.id:
			errs = append(errs, errors.New("the start socket was replaced by another one"))
		default:
			errs = append(errs, unlink(g.dir, startSockName, false))
		}
	}
	errs = append(errs, unix.Close(g.dir))
	g.dir = -1
	return errors.Join(errs...)
}

// admit takes the one connection of the process pid of the user uid, closes the
// socket and tells the peer to go on. The first connection of anyone else, and
// a second one, refuse the start.
func (g *localGate) admit(ctx context.Context, limit time.Duration, exited <-chan struct{}, pid int, uid uint32) (*os.File, error) {
	fd := -1
	err := localWait(ctx, limit, exited, g.ln, func() (err error) {
		fd, err = g.accept(true)
		return err
	})
	if err != nil {
		if fd >= 0 {
			unix.Close(fd)
		}
		return nil, err
	}
	conn := os.NewFile(uintptr(fd), "gate")
	if err = checkLocalPeer(fd, pid, uid); err == nil {
		if second, aerr := g.accept(false); aerr == nil {
			unix.Close(second)
			err = errLocalPeer
		}
	}
	err = errors.Join(err, g.close())
	if err == nil {
		err = localWait(ctx, limit, exited, conn, func() error {
			_, err := conn.Write([]byte{startwire.GateAdmit})
			return err
		})
	}
	if err != nil {
		conn.Close()
		return nil, err
	}
	return conn, nil
}

// accept takes the next connection. Without wait it takes only one that is
// there already.
func (g *localGate) accept(wait bool) (fd int, err error) {
	fd = -1
	raw, err := g.ln.SyscallConn()
	if err != nil {
		return fd, err
	}
	var aerr error
	try := func(s uintptr) {
		for {
			fd, _, aerr = unix.Accept4(int(s), unix.SOCK_CLOEXEC|unix.SOCK_NONBLOCK)
			if aerr != unix.EINTR && aerr != unix.ECONNABORTED {
				return
			}
		}
	}
	if wait {
		err = raw.Read(func(s uintptr) bool { try(s); return aerr != unix.EAGAIN })
	} else {
		err = raw.Control(try)
	}
	return fd, errors.Join(err, aerr)
}

// checkLocalPeer refuses a peer that is not the process pid of the user uid. The
// number is read from the descriptor of the process that connected, so a later
// process with the same number does not count as it.
func checkLocalPeer(fd, pid int, uid uint32) error {
	cred, err := unix.GetsockoptUcred(fd, unix.SOL_SOCKET, unix.SO_PEERCRED)
	if err != nil {
		return fmt.Errorf("ask who connected: %w", err)
	}
	pidfd, err := unix.GetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_PEERPIDFD)
	if err != nil {
		return fmt.Errorf("ask which process connected: %w", err)
	}
	defer unix.Close(pidfd)
	info, err := os.ReadFile("/proc/self/fdinfo/" + strconv.Itoa(pidfd))
	if err != nil {
		return fmt.Errorf("ask which process connected: %w", err)
	}
	if pid <= 0 || cred.Uid != uid || !bytes.Contains(append([]byte("\n"), info...), []byte("\nPid:\t"+strconv.Itoa(pid)+"\n")) {
		return errLocalPeer
	}
	return nil
}

// localWait runs op, which reads or writes f, and ends it when the limit is
// over, the start is cancelled or the sandbox ends.
func localWait(ctx context.Context, limit time.Duration, exited <-chan struct{}, f *os.File, op func() error) error {
	if err := f.SetDeadline(time.Now().Add(limit)); err != nil {
		return err
	}
	var why error
	done, idle := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(idle)
		select {
		case <-ctx.Done():
			why = fmt.Errorf("interrupted: %w", ctx.Err())
		case <-exited:
			why = errLocalExited
		case <-done:
			return
		}
		f.SetDeadline(time.Unix(1, 0))
	}()
	err := op()
	close(done)
	<-idle
	switch {
	case why != nil:
		return why
	case errors.Is(err, os.ErrDeadlineExceeded):
		return fmt.Errorf("%w: the limit is %s", errLocalTimeout, limit)
	}
	return err
}

// readLocalReport reads the one report line and no byte after it.
func readLocalReport(conn io.Reader) ([]byte, error) {
	line := make([]byte, 0, 512)
	var b [1]byte
	for len(line) < assert.MaxReportLineBytes {
		if _, err := io.ReadFull(conn, b[:]); err != nil {
			return nil, err
		}
		if line = append(line, b[0]); b[0] == '\n' {
			return line, nil
		}
	}
	return nil, errors.New("the report line is too long")
}

// localQuiet refuses a peer that wrote or closed its end before the release.
func localQuiet(conn *os.File) error {
	raw, err := conn.SyscallConn()
	if err != nil {
		return err
	}
	var rerr error
	err = raw.Control(func(fd uintptr) {
		var b [1]byte
		_, _, rerr = unix.Recvfrom(int(fd), b[:], unix.MSG_PEEK|unix.MSG_DONTWAIT)
	})
	switch {
	case err != nil:
		return err
	case rerr == nil:
		return errLocalNoise
	case rerr != unix.EAGAIN:
		return fmt.Errorf("%w: %w", errLocalNoise, rerr)
	}
	return nil
}

// writeLocalRelease writes the frame and closes the sending side.
func writeLocalRelease(conn *os.File, frame []byte) error {
	if _, err := conn.Write(frame); err != nil {
		return err
	}
	raw, err := conn.SyscallConn()
	if err != nil {
		return err
	}
	var serr error
	err = raw.Control(func(fd uintptr) { serr = unix.Shutdown(int(fd), unix.SHUT_WR) })
	return errors.Join(err, serr)
}

// waitLocalEnd waits for the end of the gate, which the probe closes right
// before it runs the agent.
func waitLocalEnd(conn *os.File) error {
	var b [1]byte
	switch n, err := conn.Read(b[:]); {
	case n > 0:
		return errLocalNoise
	case err != io.EOF:
		return err
	}
	return nil
}
