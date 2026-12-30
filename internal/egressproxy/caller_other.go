//go:build !linux

package egressproxy

import (
	"errors"
	"net"
)

// kernelCaller is not available on this system.
func kernelCaller(net.Conn) (uint32, error) {
	return 0, errors.New("egressproxy: the caller is not named by this system")
}
