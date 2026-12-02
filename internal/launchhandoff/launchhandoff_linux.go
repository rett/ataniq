//go:build linux

package launchhandoff

import (
	"errors"
	"fmt"
	"os"
	"time"

	"golang.org/x/sys/unix"
)

// Pair makes the carrier: one socketpair(AF_UNIX, SOCK_SEQPACKET|SOCK_CLOEXEC).
// The launcher's end is non-blocking, so that it takes deadlines; the holder's
// end is blocking, for the unit's standard input (the holder sets the mode it
// wants itself).
func Pair() (launcherEnd, holderEnd *os.File, err error) {
	fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_SEQPACKET|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		return nil, nil, fmt.Errorf("%w: %w", ErrSocket, err)
	}
	if err := unix.SetNonblock(fds[0], true); err != nil {
		unix.Close(fds[0])
		unix.Close(fds[1])
		return nil, nil, fmt.Errorf("%w: %w", ErrSocket, err)
	}
	return os.NewFile(uintptr(fds[0]), "launchhandoff-launcher"), os.NewFile(uintptr(fds[1]), "launchhandoff-holder"), nil
}

// SendReady sends the ready message on f: one sendmsg of its two bytes, with
// no control data. It is the holder's half.
func SendReady(f *os.File) error {
	msg := readyMessage()
	return send(f, msg[:], -1)
}

// SendHandoff sends the handoff message on f: one sendmsg of [HandoffSize]
// bytes and one SCM_RIGHTS right, master's descriptor. It refuses an all-zero
// secret and sends nothing then. It keeps no copy of the secret. It is the
// launcher's half, called only after [AwaitReady] returned nil.
func SendHandoff(f *os.File, secret *[SecretSize]byte, master *os.File) error {
	if secret == nil || allZero(secret[:]) {
		return ErrZeroSecret
	}
	if master == nil {
		return ErrRights
	}
	mrc, err := master.SyscallConn()
	if err != nil {
		return ErrRights
	}
	var buf [HandoffSize]byte
	defer clear(buf[:])
	buf[0] = Version
	copy(buf[1:], secret[:])
	var serr error
	if err := mrc.Control(func(mfd uintptr) { serr = send(f, buf[:], int(mfd)) }); err != nil {
		return ErrRights
	}
	return serr
}

// send sends one message on f, with the descriptor right when right is not
// negative. A pollable f waits at most [HandoffTimeout] for room.
func send(f *os.File, data []byte, right int) error {
	rc, err := f.SyscallConn()
	if err != nil {
		return fmt.Errorf("%w: %w", ErrSocket, err)
	}
	var oob []byte
	if right >= 0 {
		oob = unix.UnixRights(right)
	}
	if f.SetWriteDeadline(time.Now().Add(HandoffTimeout)) == nil {
		defer f.SetWriteDeadline(time.Time{})
	}
	var serr error
	werr := rc.Write(func(fd uintptr) bool {
		for {
			serr = unix.Sendmsg(int(fd), data, oob, nil, unix.MSG_NOSIGNAL|unix.MSG_DONTWAIT)
			if serr != unix.EINTR {
				break
			}
		}
		return serr != unix.EAGAIN
	})
	switch {
	case werr != nil:
		return fmt.Errorf("%w: %w", ErrSocket, werr)
	case serr != nil:
		return fmt.Errorf("%w: %w", ErrSocket, serr)
	}
	return nil
}

// received is one message as recvmsg gave it.
type received struct {
	n      int   // the data bytes
	flags  int   // the message's flags
	fds    []int // every descriptor received, to be closed or kept
	rights int   // the number of SCM_RIGHTS messages
	other  bool  // control data of another kind, or control data that did not parse
}

func (r *received) closeAll() {
	for _, fd := range r.fds {
		unix.Close(fd)
	}
	r.fds = nil
}

// receive reads one message of f into data, with room in its control buffer
// for room descriptors, waiting at most timeout. f must take a deadline: the
// wait is the deadline, and it ends at once when the other end closes.
func receive(f *os.File, timeout time.Duration, data []byte, room int) (received, error) {
	var r received
	rc, err := f.SyscallConn()
	if err != nil {
		return r, fmt.Errorf("%w: %w", ErrSocket, err)
	}
	if err := f.SetReadDeadline(time.Now().Add(timeout)); err != nil {
		if errors.Is(err, os.ErrNoDeadline) {
			return r, ErrNoDeadline
		}
		return r, fmt.Errorf("%w: %w", ErrSocket, err)
	}
	defer f.SetReadDeadline(time.Time{})
	oob := make([]byte, unix.CmsgSpace(room*4))
	var oobn int
	var rerr error
	err = rc.Read(func(fd uintptr) bool {
		for {
			r.n, oobn, r.flags, _, rerr = unix.Recvmsg(int(fd), data, oob, unix.MSG_CMSG_CLOEXEC|unix.MSG_DONTWAIT)
			if rerr != unix.EINTR {
				break
			}
		}
		return rerr != unix.EAGAIN
	})
	if err == nil && rerr == nil && oobn > 0 {
		msgs, perr := unix.ParseSocketControlMessage(oob[:oobn])
		if perr != nil {
			r.other = true
		}
		for i := range msgs {
			m := &msgs[i]
			if m.Header.Level != unix.SOL_SOCKET || m.Header.Type != unix.SCM_RIGHTS {
				r.other = true
				continue
			}
			r.rights++
			fds, ferr := unix.ParseUnixRights(m)
			if ferr != nil {
				r.other = true
			}
			r.fds = append(r.fds, fds...)
		}
	}
	switch {
	case err != nil:
		if errors.Is(err, os.ErrDeadlineExceeded) {
			return r, ErrNoMessage
		}
		return r, fmt.Errorf("%w: %w", ErrSocket, err)
	case rerr != nil:
		return r, fmt.Errorf("%w: %w", ErrSocket, rerr)
	}
	return r, nil
}

// AwaitReady waits at most timeout for the ready message on f, the launcher's
// end: one recvmsg, with room for one descriptor so that a descriptor sent
// with the ready is seen (and closed). It refuses unless the data is exactly
// [ReadySize] bytes, [Version] then [CodeReady], with no control data and no
// truncation flag. End of file, a zero-length message and the deadline are
// refusals.
func AwaitReady(f *os.File, timeout time.Duration) error {
	var buf [dataRoom]byte
	defer clear(buf[:])
	r, err := receive(f, timeout, buf[:], 1)
	r.closeAll()
	switch {
	case err != nil:
		return err
	case r.flags&(unix.MSG_TRUNC|unix.MSG_CTRUNC) != 0:
		return ErrTruncated
	case r.n == 0:
		return ErrNoMessage
	case r.rights != 0 || r.other:
		return ErrRights
	}
	return checkReady(buf[:r.n])
}

// ReceiveHandoff waits at most timeout for the handoff message on f, the
// holder's end, which must take a deadline: one recvmsg with MSG_CMSG_CLOEXEC,
// with room for two descriptors so that a second one is seen. It refuses
// unless the data is exactly [HandoffSize] bytes starting with [Version], the
// control data is exactly one SCM_RIGHTS message with exactly one descriptor,
// and neither MSG_TRUNC nor MSG_CTRUNC is set; then unless the descriptor is a
// pseudo-terminal master and the secret is not all zero. On every refusal it
// closes every descriptor it received and returns a zero secret. It is the
// holder's half.
func ReceiveHandoff(f *os.File, timeout time.Duration) (secret [SecretSize]byte, master *os.File, err error) {
	var buf [dataRoom]byte
	defer clear(buf[:])
	r, err := receive(f, timeout, buf[:], 2)
	refuse := func(e error) ([SecretSize]byte, *os.File, error) {
		r.closeAll()
		clear(secret[:])
		return secret, nil, e
	}
	switch {
	case err != nil:
		return refuse(err)
	case r.flags&(unix.MSG_TRUNC|unix.MSG_CTRUNC) != 0:
		return refuse(ErrTruncated)
	case r.n == 0:
		return refuse(ErrNoMessage)
	case r.other || r.rights != 1 || len(r.fds) != 1:
		return refuse(ErrRights)
	}
	if err := checkHandoff(buf[:r.n]); err != nil {
		return refuse(err)
	}
	copy(secret[:], buf[1:HandoffSize])
	if !isMaster(r.fds[0]) {
		return refuse(ErrNotMaster)
	}
	if allZero(secret[:]) {
		return refuse(ErrZeroSecret)
	}
	return secret, os.NewFile(uintptr(r.fds[0]), "ptmx"), nil
}

// isMaster reports whether fd is a pseudo-terminal master: TIOCGPTN answers on
// a master only.
func isMaster(fd int) bool {
	n, err := unix.IoctlGetInt(fd, unix.TIOCGPTN)
	return err == nil && n >= 0
}
