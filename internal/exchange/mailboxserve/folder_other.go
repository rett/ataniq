//go:build !linux

package mailboxserve

import (
	"errors"
	"os"

	"ataniq/internal/exchange/mailboxwire"
)

// errUnsupported is the answer of every system part on this system: a
// delivery is served on Linux only, so every connection is refused.
var errUnsupported = errors.New("mailboxserve: not supported on this system")

func openFolder(path string) (*os.File, error) { return nil, errUnsupported }

func ownedBy(dir *os.File, euid int) bool { return false }

func mountFacts(dir *os.File) (root, readOnly bool, err error) { return false, false, errUnsupported }

func (s *server) store(dir *os.File, body []byte) (delivery, mailboxwire.Code) {
	return delivery{}, mailboxwire.CodeInternal
}
