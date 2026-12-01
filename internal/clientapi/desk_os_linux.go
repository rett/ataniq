package clientapi

import (
	"os"
	"syscall"

	"golang.org/x/sys/unix"
)

// statInfo is what the desk checks read of a file: the raw st_mode, so that
// the type and the set-id and sticky bits are all visible, and the owner.
type statInfo struct {
	Mode     uint32
	UID, GID uint32
}

func (s statInfo) isType(t uint32) bool { return s.Mode&unix.S_IFMT == t }

// perm is the permission bits with the set-id and sticky bits, which a check
// of an exact mode must see.
func (s statInfo) perm() uint32 { return s.Mode & 0o7777 }

// deskSys is the one seam between the desk checks and the system. The real
// one, [realSys], touches the file system and the process; a test replaces it
// to report root ownership for a file in a temporary folder. No exported field
// or option reaches it, so no caller can weaken the owner rules.
type deskSys interface {
	// OpenNoFollow opens path read-only without following a symbolic link at
	// its last element, and without blocking on a FIFO.
	OpenNoFollow(path string) (*os.File, error)
	// StatFile is fstat of an open file.
	StatFile(f *os.File) (statInfo, error)
	// Lstat is lstat of a path.
	Lstat(path string) (statInfo, error)
}

// realSys is the system itself.
type realSys struct{}

func (realSys) OpenNoFollow(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_CLOEXEC|syscall.O_NONBLOCK, 0)
}

func (realSys) StatFile(f *os.File) (statInfo, error) {
	fi, err := f.Stat()
	if err != nil {
		return statInfo{}, err
	}
	return statOf(fi.Sys())
}

func (realSys) Lstat(path string) (statInfo, error) {
	var st unix.Stat_t
	if err := unix.Lstat(path, &st); err != nil {
		return statInfo{}, &os.PathError{Op: "lstat", Path: path, Err: err}
	}
	return statInfo{Mode: uint32(st.Mode), UID: st.Uid, GID: st.Gid}, nil
}

func statOf(sys any) (statInfo, error) {
	st, ok := sys.(*syscall.Stat_t)
	if !ok {
		return statInfo{}, syscall.ENOTSUP
	}
	return statInfo{Mode: uint32(st.Mode), UID: st.Uid, GID: st.Gid}, nil
}
