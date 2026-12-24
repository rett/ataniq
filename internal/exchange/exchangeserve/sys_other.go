//go:build !linux

package exchangeserve

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"time"
)

// errUnsupported is the answer of every system part on this system: the
// checked start runs on Linux only, so every connection is refused.
var errUnsupported = errors.New("exchangeserve: not supported on this system")

// ownerUID reports no owner on this system, so the account check refuses.
func ownerUID(fi fs.FileInfo) (uint32, bool) { return 0, false }

func checkSocket(in, out *os.File) error { return errUnsupported }

func mountReadOnly(path string) (bool, error) { return false, errUnsupported }

type failReader struct{}

func (failReader) Read([]byte) (int, error) { return 0, errUnsupported }

func newHelloReader(f *os.File, deadline time.Time) io.Reader { return failReader{} }

func executable(path string) error { return errUnsupported }

func plainObjects(clone string) error { return errNotPlain }

func execFinal(argv, env []string, socket *os.File) error { return errUnsupported }
