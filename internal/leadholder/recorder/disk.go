package recorder

import (
	"io"
	"io/fs"
	"time"
)

// Clock is the time the recorder reads and waits on. The recorder bounds every
// file operation and every wait with it, so a test can hold a write and move
// the time on.
type Clock interface {
	Now() time.Time
	NewTimer(d time.Duration) Timer
}

// Timer is a timer of a [Clock].
type Timer interface {
	C() <-chan time.Time
	// Stop stops the timer and reports whether it had not fired yet.
	Stop() bool
}

// SystemClock is the wall clock with the runtime's timers.
type SystemClock struct{}

// Now returns time.Now.
func (SystemClock) Now() time.Time { return time.Now() }

// NewTimer returns a timer of the runtime.
func (SystemClock) NewTimer(d time.Duration) Timer { return sysTimer{time.NewTimer(d)} }

type sysTimer struct{ t *time.Timer }

func (s sysTimer) C() <-chan time.Time { return s.t.C }
func (s sysTimer) Stop() bool          { return s.t.Stop() }

// Info is what the recorder looks at in a file or folder, read without
// following a link.
type Info struct {
	Mode     fs.FileMode
	UID, GID uint32
	Size     int64
}

// File is a file the recorder created and writes.
type File interface {
	io.Writer
	// Sync flushes the file to the disk; only period-start uses it.
	Sync() error
	Close() error
}

// Disk is every file operation of the recorder. The recorder calls it from one
// goroutine at a time and bounds each call with its clock, so an operation
// that hangs costs the recording, never the lead. The errors may name a path:
// the recorder passes none of them on.
type Disk interface {
	// Lstat reads a file's facts without following a link.
	Lstat(path string) (Info, error)
	// ReadSmall opens a file without following a link, reads its facts from
	// the open file and, when it is a regular file of at most max bytes, its
	// content. A larger file is an error.
	ReadSmall(path string, max int) ([]byte, Info, error)
	// Create makes a new file exclusively, without following a link, and sets
	// its mode to perm on the open file.
	Create(path string, perm fs.FileMode) (File, error)
	// List returns the names in a folder.
	List(dir string) ([]string, error)
	// Remove removes a file, or a link itself, never a folder.
	Remove(path string) error
	// Link gives the file oldpath the new name newpath, without following a
	// link at oldpath. It fails when newpath exists, so it never replaces a
	// file.
	Link(oldpath, newpath string) error
	// Free returns the bytes free for an unprivileged writer and the size of
	// the file system that holds path.
	Free(path string) (free, total uint64, err error)
}
