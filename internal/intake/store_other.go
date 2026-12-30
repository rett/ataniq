//go:build !linux

package intake

import (
	"errors"

	"ataniq/internal/exchange/safefs"
)

var errStoreUnsupported = errors.New("the records store works on Linux only")

// folder is not available on this system.
type folder struct{}

func openFolder(string, *safefs.Root, uint32, uint32) (folder, error) {
	return folder{}, errStoreUnsupported
}
func (folder) close() error                        { return errStoreUnsupported }
func (folder) create(string, []byte, uint32) error { return errStoreUnsupported }
func (folder) names(int) ([]string, error)         { return nil, errStoreUnsupported }
func (folder) lock() error                         { return errStoreUnsupported }
func (folder) unlock()                             {}
