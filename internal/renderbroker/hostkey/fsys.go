package hostkey

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"syscall"
)

// The refusal classes. Every error of this package wraps exactly one of them.
var (
	// ErrUntrusted is a file or folder of the wrong type, owner or mode, or
	// a symlink.
	ErrUntrusted = errors.New("hostkey: not trusted")
	// ErrMalformed is a key or pin file whose content does not parse.
	ErrMalformed = errors.New("hostkey: malformed")
	// ErrMissing is a folder or pin file that does not exist.
	ErrMissing = errors.New("hostkey: missing")
	// ErrPinMismatch is an operator owner_pin that differs from the pin file.
	ErrPinMismatch = errors.New("hostkey: owner_pin differs from the render signers file")
)

func refuse(class error, what, format string, args ...any) error {
	return fmt.Errorf("%w: %s: %s", class, what, fmt.Sprintf(format, args...))
}

// stat is the part of a file's status the trust rules read.
type stat struct {
	mode  fs.FileMode
	uid   uint32
	nlink uint64
	size  int64
}

func statOf(fi fs.FileInfo) (stat, bool) {
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return stat{}, false
	}
	return stat{mode: fi.Mode(), uid: st.Uid, nlink: uint64(st.Nlink), size: fi.Size()}, true
}

// specialBits are the mode bits no trusted file or folder carries.
const specialBits = fs.ModeSetuid | fs.ModeSetgid | fs.ModeSticky

// openNoFollow opens path for reading without following a symlink at its
// last component, and returns the open file with its status. A missing file
// wraps fs.ErrNotExist; a symlink is ErrUntrusted.
func openNoFollow(path, what string) (*os.File, stat, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil, stat{}, fmt.Errorf("%w: %s: %w", ErrMissing, what, fs.ErrNotExist)
	case errors.Is(err, syscall.ELOOP):
		return nil, stat{}, refuse(ErrUntrusted, what, "a symlink")
	case err != nil:
		return nil, stat{}, refuse(ErrUntrusted, what, "not openable")
	}
	fi, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, stat{}, refuse(ErrUntrusted, what, "no status")
	}
	st, ok := statOf(fi)
	if !ok {
		f.Close()
		return nil, stat{}, refuse(ErrUntrusted, what, "no owner in its status")
	}
	return f, st, nil
}

// readLimited reads f, refusing more than limit bytes.
func readLimited(f *os.File, limit int, what string) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(f, int64(limit)+1))
	if err != nil {
		return nil, refuse(ErrUntrusted, what, "not readable")
	}
	if len(b) > limit {
		return nil, refuse(ErrMalformed, what, "over %d bytes", limit)
	}
	return b, nil
}

// syncDir makes a new or removed name in dir durable.
func syncDir(dir string) error {
	d, err := os.OpenFile(dir, os.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}
