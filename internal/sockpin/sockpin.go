package sockpin

import "errors"

// ID is the identity of a pinned entry: the device and inode of the socket the
// entry denotes.
type ID struct{ Dev, Ino uint64 }

// The closed list of errors of this package. Any other failure is a system
// error wrapped with the name of the step that failed. Match with errors.Is.
var (
	// ErrName: the name is not one plain entry name (empty, "." or "..", or it
	// holds a slash or a NUL byte). Nothing was opened.
	ErrName = errors.New("sockpin: not one plain entry name")
	// ErrNotExist: there is no such entry in the folder.
	ErrNotExist = errors.New("sockpin: no such entry")
	// ErrLink: the entry is a symbolic link.
	ErrLink = errors.New("sockpin: the entry is a symbolic link")
	// ErrNotSocket: the entry is neither a link nor a socket.
	ErrNotSocket = errors.New("sockpin: the entry is not a socket")
	// ErrOtherInode: the entry is not the expected one.
	ErrOtherInode = errors.New("sockpin: the entry is another inode than expected")
	// ErrBusy: the listener's queue is full; try again later.
	ErrBusy = errors.New("sockpin: the listener's queue is full")
	// ErrRefused: nothing listens on the pinned socket.
	ErrRefused = errors.New("sockpin: nothing listens on the pinned socket")
	// ErrClosed: the pin was closed.
	ErrClosed = errors.New("sockpin: the pin is closed")
)
