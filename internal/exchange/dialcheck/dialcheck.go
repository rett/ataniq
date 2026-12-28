// Package dialcheck holds the checks that the calling end of a connection
// makes of the socket and of who listens on it, before it sends a byte.
// exchangeconnect and mailboxconnect use it.
package dialcheck

import (
	"errors"
	"net"
	"os"
	"path/filepath"

	"ataniq/internal/peercred"
)

// MaxSocketPath is the longest socket path: a Unix socket address holds 108
// bytes with the closing NUL.
const MaxSocketPath = 107

// ErrSocket is the refusal of [Socket].
var ErrSocket = errors.New("dialcheck: the socket is not the expected one")

// Socket checks the socket's path, its folder and its last name: the path is
// absolute, clean and at most [MaxSocketPath] bytes; the folder that holds it
// is a real folder of the user owner and not writable by group or others; and
// the last name is a socket (lstat, no link followed).
func Socket(path string, owner uint32) error {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path || len(path) > MaxSocketPath {
		return ErrSocket
	}
	dir, err := os.Lstat(filepath.Dir(path))
	if err != nil || !dir.IsDir() || dir.Mode().Perm()&0o022 != 0 {
		return ErrSocket
	}
	if uid, ok := ownerUID(dir); !ok || uid != owner {
		return ErrSocket
	}
	fi, err := os.Lstat(path)
	if err != nil || fi.Mode().Type() != os.ModeSocket {
		return ErrSocket
	}
	return nil
}

// ListenerIs reports whether the listener of conn runs as uid, by the
// kernel's record. A nil reader means the system's.
func ListenerIs(r peercred.Reader, conn net.Conn, uid uint32) bool {
	if r == nil {
		r = systemPeer()
	}
	p, err := r.Read(conn)
	if err != nil {
		return false
	}
	defer p.Close()
	return p.UID() == uid
}
