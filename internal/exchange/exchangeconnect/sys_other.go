//go:build !linux

package exchangeconnect

import (
	"errors"
	"io/fs"

	"ataniq/internal/peercred"
)

// systemPeer has no peer credentials on this system: every listener is
// refused.
func systemPeer() peercred.Reader {
	return &peercred.Fake{Err: errors.New("exchangeconnect: no peer credentials on this system")}
}

// ownerUID reports no owner on this system, so the socket check refuses.
func ownerUID(fi fs.FileInfo) (uint32, bool) { return 0, false }
