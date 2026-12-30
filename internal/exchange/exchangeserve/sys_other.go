//go:build !linux

package exchangeserve

import (
	"errors"
	"os"
)

// errUnsupported is the answer of every system part on this system: the
// checked start runs on Linux only, so every connection is refused.
var errUnsupported = errors.New("exchangeserve: not supported on this system")

func mountReadOnly(path string) (bool, error) { return false, errUnsupported }

func executable(path string) error { return errUnsupported }

func execFinal(argv, env []string, socket *os.File) error { return errUnsupported }
