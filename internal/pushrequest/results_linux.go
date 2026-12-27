package pushrequest

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"

	"golang.org/x/sys/unix"
)

// openResults opens the folder of the results. It refuses a link and a folder
// that anybody but the running user can open.
func openResults(path string) (*os.File, error) {
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, fmt.Errorf("the results folder: %w", err)
	}
	dir := os.NewFile(uintptr(fd), path)
	fi, err := dir.Stat()
	if err != nil {
		dir.Close()
		return nil, fmt.Errorf("the results folder: %w", err)
	}
	if uid, ok := ownerUID(fi); !ok || uid != uint32(os.Geteuid()) || fi.Mode().Perm() != 0o700 {
		dir.Close()
		return nil, errors.New("the results folder is not a folder of the running user with mode 0700")
	}
	return dir, nil
}

func checkResults(path string) error {
	dir, err := openResults(path)
	if err != nil {
		return err
	}
	return dir.Close()
}

// put makes the file with this content, whole or not at all. A file of the name
// that holds the same is left as it is, and one that holds something else is
// an error. The caller holds the lock of the program.
func (r *results) put(name string, body []byte) error {
	dir, err := openResults(r.dir)
	if err != nil {
		return err
	}
	defer dir.Close()
	at := int(dir.Fd())
	if there, err := holds(at, name, body); err != nil {
		return err
	} else if there {
		// The start that wrote it may have died before this.
		return dir.Sync()
	}
	// A start that died may have left the temporary file.
	tmp := "." + name + ".tmp"
	if err := unix.Unlinkat(at, tmp, 0); err != nil && err != unix.ENOENT {
		return fmt.Errorf("an old temporary file: %w", err)
	}
	fd, err := unix.Openat(at, tmp, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0o600)
	if err != nil {
		return err
	}
	f := os.NewFile(uintptr(fd), tmp)
	n, err := r.write(f, body)
	if err == nil && n != len(body) {
		err = io.ErrShortWrite
	}
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = unix.Renameat2(at, tmp, at, name, unix.RENAME_NOREPLACE)
	}
	if err != nil {
		return errors.Join(err, unix.Unlinkat(at, tmp, 0))
	}
	return dir.Sync()
}

// holds reports whether the folder has a file of this name with this content.
func holds(dir int, name string, body []byte) (bool, error) {
	fd, err := unix.Openat(dir, name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err == unix.ENOENT {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("the file that is there: %w", err)
	}
	f := os.NewFile(uintptr(fd), name)
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return false, err
	}
	if fi.Mode().IsRegular() {
		got, err := io.ReadAll(io.LimitReader(f, int64(len(body))+1))
		if err != nil {
			return false, err
		}
		if bytes.Equal(got, body) {
			return true, nil
		}
	}
	return false, errors.New("the folder has another file of the same name")
}
