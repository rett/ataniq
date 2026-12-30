//go:build !linux

package mailboxconnect

import (
	"errors"
	"os"
)

// openPlain refuses every file on this system: a delivery is made on Linux
// only.
func openPlain(path string) (*os.File, error) {
	return nil, errors.New("mailboxconnect: not supported on this system")
}
