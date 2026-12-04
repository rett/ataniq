// Package testsocket supplies connected local stream sockets for test peers.
package testsocket

import (
	"net"
	"os"

	"golang.org/x/sys/unix"
)

// Conn is a pollable Unix socket with the net.Conn address methods.
type Conn struct{ *os.File }

func (*Conn) LocalAddr() net.Addr  { return &net.UnixAddr{Net: "unix"} }
func (*Conn) RemoteAddr() net.Addr { return &net.UnixAddr{Net: "unix"} }

// Pair returns two connected Unix sockets without binding a filesystem path.
func Pair() (*Conn, *Conn, error) {
	fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM|unix.SOCK_NONBLOCK|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		return nil, nil, err
	}
	return &Conn{os.NewFile(uintptr(fds[0]), "test-client")}, &Conn{os.NewFile(uintptr(fds[1]), "test-peer")}, nil
}
