package controljournal

import (
	"errors"
	"fmt"
	"os"
)

// Sentinel errors of the store and the journal. Use errors.Is.
var (
	// ErrExists means Create found a journal file already there. Nothing was
	// written. A file that is also held by another journal is [ErrOwned] too.
	ErrExists = fmt.Errorf("controljournal: journal already exists: %w", os.ErrExist)
	// ErrOwned means another journal holds the file's lock.
	ErrOwned = errors.New("controljournal: journal already open")
	// ErrUnsafe means the directory or the file is not private to the caller:
	// not owned by the effective user, open to the group or others, a symlink,
	// not a regular file, or linked a second time.
	ErrUnsafe = errors.New("controljournal: unsafe storage")
	// ErrBroken means an earlier write, sync or name check failed, so a record
	// may have been lost: nothing more is appended. Reopen the journal; the
	// replay shows what the file proves.
	ErrBroken = errors.New("controljournal: journal broken by an earlier failure")
	// ErrClosed means the journal is closed.
	ErrClosed = errors.New("controljournal: closed")
	// ErrFull means the record would take the file past [Options].MaxSize. It
	// was not written, and the journal is not broken.
	ErrFull = errors.New("controljournal: journal full")
)
