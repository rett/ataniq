package recorder

import (
	"errors"
	"io/fs"
	"os"
	"syscall"

	"golang.org/x/sys/unix"
)

// OSDisk is the [Disk] of the host.
type OSDisk struct{}

func infoOf(st *unix.Stat_t) Info {
	m := fs.FileMode(st.Mode & 0o777)
	switch st.Mode & unix.S_IFMT {
	case unix.S_IFDIR:
		m |= fs.ModeDir
	case unix.S_IFLNK:
		m |= fs.ModeSymlink
	case unix.S_IFREG:
	default:
		m |= fs.ModeIrregular
	}
	if st.Mode&unix.S_ISUID != 0 {
		m |= fs.ModeSetuid
	}
	if st.Mode&unix.S_ISGID != 0 {
		m |= fs.ModeSetgid
	}
	if st.Mode&unix.S_ISVTX != 0 {
		m |= fs.ModeSticky
	}
	return Info{Mode: m, UID: st.Uid, GID: st.Gid, Size: st.Size}
}

// Lstat reads a file's facts without following a link.
func (OSDisk) Lstat(path string) (Info, error) {
	var st unix.Stat_t
	if err := unix.Lstat(path, &st); err != nil {
		return Info{}, &fs.PathError{Op: "lstat", Path: path, Err: err}
	}
	return infoOf(&st), nil
}

// ReadSmall opens path read-only without following a link and without
// waiting on a FIFO, and reads it when it is a regular file of at most max
// bytes.
func (OSDisk) ReadSmall(path string, max int) ([]byte, Info, error) {
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, Info{}, &fs.PathError{Op: "open", Path: path, Err: err}
	}
	f := os.NewFile(uintptr(fd), path)
	defer f.Close()
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		return nil, Info{}, &fs.PathError{Op: "fstat", Path: path, Err: err}
	}
	info := infoOf(&st)
	if !info.Mode.IsRegular() {
		return nil, info, errors.New("recorder: not a regular file")
	}
	if info.Size > int64(max) {
		return nil, info, errors.New("recorder: file too large")
	}
	buf := make([]byte, max+1)
	n := 0
	for n < len(buf) {
		m, err := f.Read(buf[n:])
		n += m
		if err != nil {
			break
		}
	}
	if n > max {
		return nil, info, errors.New("recorder: file too large")
	}
	return buf[:n], info, nil
}

// Create makes path exclusively, without following a link, and sets its mode
// with fchmod, so the umask does not decide it.
func (OSDisk) Create(path string, perm fs.FileMode) (File, error) {
	fd, err := unix.Open(path, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0o600)
	if err != nil {
		return nil, &fs.PathError{Op: "create", Path: path, Err: err}
	}
	if err := unix.Fchmod(fd, uint32(perm.Perm())); err != nil {
		_ = unix.Close(fd)
		_ = unix.Unlink(path)
		return nil, &fs.PathError{Op: "fchmod", Path: path, Err: err}
	}
	return os.NewFile(uintptr(fd), path), nil
}

// List returns the names in dir.
func (OSDisk) List(dir string) ([]string, error) {
	f, err := os.OpenFile(dir, os.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return f.Readdirnames(-1)
}

// Remove removes the file path; it never removes a folder.
func (OSDisk) Remove(path string) error {
	if err := unix.Unlink(path); err != nil {
		return &fs.PathError{Op: "unlink", Path: path, Err: err}
	}
	return nil
}

// Link makes newpath a hard link of oldpath with link(2), which follows no
// link at oldpath and fails with EEXIST when newpath exists.
func (OSDisk) Link(oldpath, newpath string) error {
	if err := unix.Linkat(unix.AT_FDCWD, oldpath, unix.AT_FDCWD, newpath, 0); err != nil {
		return &fs.PathError{Op: "link", Path: newpath, Err: err}
	}
	return nil
}

// Free reads the file system that holds path.
func (OSDisk) Free(path string) (uint64, uint64, error) {
	var st unix.Statfs_t
	if err := unix.Statfs(path, &st); err != nil {
		return 0, 0, &fs.PathError{Op: "statfs", Path: path, Err: err}
	}
	bs := uint64(st.Bsize)
	return st.Bavail * bs, st.Blocks * bs, nil
}
