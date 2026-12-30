//go:build !linux

package pushrequest

import (
	"io/fs"

	"ataniq/internal/exchange/safefs"
)

const oNoFollow = 0

func ownerUID(fs.FileInfo) (uint32, bool) { return 0, false }

func lockFile(string) (func(), error) { return nil, safefs.ErrUnsupported }

func lockWorkDir(string) (func(), error) { return nil, safefs.ErrUnsupported }

func checkResults(string) error { return safefs.ErrUnsupported }

func (r *results) put(string, []byte) error { return safefs.ErrUnsupported }
