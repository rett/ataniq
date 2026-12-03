package homegate

import (
	"errors"
	"net"
	"syscall"

	"golang.org/x/sys/unix"
)

// WriteChecked writes a frame under the connection's deadline. It calls check
// immediately before each nonblocking send, including after a writable wait.
// Its byte count includes any prefix sent before a failed check.
func WriteChecked(c net.Conn, frame []byte, check func() error) (int, error) {
	socket, ok := c.(syscall.Conn)
	if !ok {
		return 0, errors.New("home gate: bind needs a pollable socket")
	}
	raw, err := socket.SyscallConn()
	if err != nil {
		return 0, err
	}
	var sent int
	var sendErr error
	err = raw.Write(func(fd uintptr) bool {
		for sent < len(frame) {
			if sendErr = check(); sendErr != nil {
				return true
			}
			n, err := unix.SendmsgN(int(fd), frame[sent:], nil, nil, unix.MSG_DONTWAIT|unix.MSG_NOSIGNAL)
			switch err {
			case nil:
				sent += n
			case unix.EAGAIN:
				return false
			case unix.EINTR:
				continue
			default:
				sendErr = err
				return true
			}
		}
		return true
	})
	if err != nil {
		return sent, err
	}
	return sent, sendErr
}
