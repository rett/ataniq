//go:build linux

package exchangeconnect

import (
	"io/fs"
	"syscall"

	"ataniq/internal/peercred"
)

// systemPeer is the system's peer reader.
func systemPeer() peercred.Reader { return peercred.New() }

// ownerUID returns the owning user of a file from the result of os.Lstat.
func ownerUID(fi fs.FileInfo) (uint32, bool) {
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, false
	}
	return st.Uid, true
}
