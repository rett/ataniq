//go:build !linux

package homegate

import (
	"errors"
	"net"
)

// WriteChecked is Linux's: it needs a nonblocking send on a pollable socket.
// Elsewhere it writes nothing and refuses, so a bind is never sent without the
// per-attempt deadline check, and the packages that name it still build.
func WriteChecked(net.Conn, []byte, func() error) (int, error) {
	return 0, errors.New("home gate: bind needs a Linux socket")
}
