//go:build !linux

package servecheck

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"time"
)

// errUnsupported is the answer of every system part on this system: a
// connection is served on Linux only, so every one is refused.
var errUnsupported = errors.New("servecheck: not supported on this system")

// ownerUID reports no owner on this system, so the account check refuses.
func ownerUID(fi fs.FileInfo) (uint32, bool) { return 0, false }

// ConnectedSocket refuses every connection on this system.
func ConnectedSocket(in, out *os.File) error { return errUnsupported }

type failReader struct{}

func (failReader) Read([]byte) (int, error) { return 0, errUnsupported }

// NewReader returns a reader that always fails on this system.
func NewReader(f *os.File, deadline time.Time) io.Reader { return failReader{} }
