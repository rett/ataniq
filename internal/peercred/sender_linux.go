package peercred

import (
	"errors"
	"fmt"
	"net"
	"os"
	"syscall"

	"golang.org/x/sys/unix"
)

// The peer credentials of a connection ([Reader]) are those of the process
// that made it or, for the connecting side, of the process that called
// listen(2). When the system manager made the listening socket and passed it
// to a service, the client sees root's credentials, not the service's. The
// functions here authenticate the process that serves the connection instead:
// it sends a message with its own credentials (SCM_CREDENTIALS), which the
// kernel checks against the sending process (an unprivileged sender can name
// only its own process ID and one of its own user and group IDs), and the
// receiver reads them with the data.

// maxPassedFDs bounds the descriptors a received message may carry and still
// be seen, so that each is closed; a message with more is cut short by the
// kernel, which then installs none past the room, and is refused.
const maxPassedFDs = 16

// PassCredentials turns on SO_PASSCRED for the socket of c, so that each later
// read returns the credentials of the message's sender. Data that reached the
// socket before it was turned on carries none.
func PassCredentials(c net.Conn) error {
	uc, ok := c.(*net.UnixConn)
	if !ok {
		return ErrNotUnix
	}
	rc, err := uc.SyscallConn()
	if err != nil {
		return err
	}
	return PassCredControl("unix", "", rc)
}

// PassCredControl turns on SO_PASSCRED for the socket of rc. Its signature is
// that of [net.Dialer].Control, so a client turns the option on before it
// connects, and no message of the server can arrive before it.
func PassCredControl(_, _ string, rc syscall.RawConn) error {
	var serr error
	if err := rc.Control(func(fd uintptr) {
		serr = unix.SetsockoptInt(int(fd), unix.SOL_SOCKET, unix.SO_PASSCRED, 1)
	}); err != nil {
		return err
	}
	if serr != nil {
		return fmt.Errorf("peercred: SO_PASSCRED: %w", serr)
	}
	return nil
}

// SendCredentials writes b to c in one message that carries the credentials
// of this process: its process ID and its effective user and group IDs. The
// kernel refuses credentials that are not the sender's own, so the receiver
// can trust them. A short write is an error.
func SendCredentials(c net.Conn, b []byte) error {
	uc, ok := c.(*net.UnixConn)
	if !ok {
		return ErrNotUnix
	}
	oob := unix.UnixCredentials(&unix.Ucred{
		Pid: int32(os.Getpid()),
		Uid: uint32(os.Geteuid()),
		Gid: uint32(os.Getegid()),
	})
	n, oobn, err := uc.WriteMsgUnix(b, oob, nil)
	if err != nil {
		return err
	}
	if n != len(b) || oobn != len(oob) {
		return errors.New("peercred: the message with the credentials was written in part")
	}
	return nil
}

// ReadCredentialed reads exactly n bytes from c and returns them with the
// credentials of their sender. It turns SO_PASSCRED on first. Every read must
// carry exactly one set of credentials with a process ID (the kernel's answer
// for data sent before the option was on has none: [ErrNoSenderCredentials]),
// all reads the same sender, and none of them passed descriptors (each one
// received is closed). The end of the stream before n bytes is an error. It
// never reads past n bytes, so the stream after them is left as it was.
func ReadCredentialed(c net.Conn, n int) ([]byte, Sender, error) {
	uc, ok := c.(*net.UnixConn)
	if !ok {
		return nil, Sender{}, ErrNotUnix
	}
	if n <= 0 {
		return nil, Sender{}, errors.New("peercred: nothing to read")
	}
	if err := PassCredentials(uc); err != nil {
		return nil, Sender{}, err
	}
	buf := make([]byte, n)
	oob := make([]byte, unix.CmsgSpace(unix.SizeofUcred)+unix.CmsgSpace(4*maxPassedFDs))
	var first Sender
	for got := 0; got < n; {
		k, oobn, flags, _, err := uc.ReadMsgUnix(buf[got:], oob)
		s, serr := senderOf(oob[:oobn], flags)
		if err != nil {
			return nil, Sender{}, err
		}
		if k == 0 {
			return nil, Sender{}, fmt.Errorf("peercred: the stream ended after %d of %d bytes", got, n)
		}
		if serr != nil {
			return nil, Sender{}, serr
		}
		if got == 0 {
			first = s
		} else if s != first {
			return nil, Sender{}, errors.New("peercred: the bytes came from more than one sender")
		}
		got += k
	}
	return buf, first, nil
}

// senderOf reads the control messages of one read: every descriptor passed is
// closed and refuses the read, and exactly one SCM_CREDENTIALS with a process
// ID must be there.
func senderOf(oob []byte, flags int) (Sender, error) {
	msgs, perr := unix.ParseSocketControlMessage(oob)
	var (
		creds  []*unix.Ucred
		rights bool
		other  bool
	)
	for _, m := range msgs {
		switch {
		case m.Header.Level == unix.SOL_SOCKET && m.Header.Type == unix.SCM_RIGHTS:
			rights = true
			if fds, err := unix.ParseUnixRights(&m); err == nil {
				for _, fd := range fds {
					unix.Close(fd)
				}
			}
		case m.Header.Level == unix.SOL_SOCKET && m.Header.Type == unix.SCM_CREDENTIALS:
			if uc, err := unix.ParseUnixCredentials(&m); err == nil {
				creds = append(creds, uc)
			} else {
				other = true
			}
		default:
			other = true
		}
	}
	switch {
	case perr != nil:
		return Sender{}, fmt.Errorf("peercred: unreadable control messages: %w", perr)
	case flags&unix.MSG_CTRUNC != 0:
		return Sender{}, errors.New("peercred: the control messages were cut short")
	case rights:
		return Sender{}, errors.New("peercred: the sender passed descriptors")
	case other:
		return Sender{}, errors.New("peercred: an unexpected control message")
	case len(creds) != 1 || creds[0].Pid <= 0:
		return Sender{}, ErrNoSenderCredentials
	}
	return Sender{PID: int(creds[0].Pid), UID: creds[0].Uid, GID: creds[0].Gid}, nil
}
