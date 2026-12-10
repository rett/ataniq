package diskstore

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strings"
	"syscall"

	"ataniq/internal/renderbroker/rbjson"
)

// tmpPrefix starts the name of a file being written. Open removes any such
// file it finds: a write that left one never committed it.
const tmpPrefix = ".tmp-"

// folder is a folder held open: every file in it is opened relative to it.
type folder struct {
	name string // as the domain folder names it: "." for itself
	f    *os.File
}

func (d folder) fd() int { return int(d.f.Fd()) }

// checkPrivate refuses what is not the user's own plain file or folder, or
// what the group or others can reach.
func checkPrivate(fd int, dir bool, what string) (syscall.Stat_t, error) {
	var st syscall.Stat_t
	if err := syscall.Fstat(fd, &st); err != nil {
		return st, fmt.Errorf("diskstore: %s: %w", what, err)
	}
	want := uint32(syscall.S_IFREG)
	if dir {
		want = syscall.S_IFDIR
	}
	switch {
	case st.Mode&syscall.S_IFMT != want:
		return st, fmt.Errorf("%w: %s is not a plain %s", ErrNotPrivate, what, map[bool]string{false: "file", true: "folder"}[dir])
	case int(st.Uid) != os.Geteuid():
		return st, fmt.Errorf("%w: %s belongs to user %d", ErrNotPrivate, what, st.Uid)
	case st.Mode&0o077 != 0:
		return st, fmt.Errorf("%w: %s has mode %04o", ErrNotPrivate, what, st.Mode&0o7777)
	}
	return st, nil
}

// openError names a refused symbolic link: ELOOP under O_NOFOLLOW, or
// ENOTDIR where a folder is opened with O_DIRECTORY too, which also refuses
// a file in a folder's place.
func openError(what string, err error) error {
	switch {
	case errors.Is(err, syscall.ELOOP):
		return fmt.Errorf("%w: %s is a symbolic link", ErrNotPrivate, what)
	case errors.Is(err, syscall.ENOTDIR):
		return fmt.Errorf("%w: %s is a symbolic link or not a folder", ErrNotPrivate, what)
	}
	return fmt.Errorf("diskstore: %s: %w", what, err)
}

// openFolder opens a folder in parent by name, making it with mode 0700 when
// create is set and it is missing. With create set it then syncs parent, so
// the folder's name is durable before the open returns: also when the folder
// was there already, as an open that made it may have failed or ended before
// its sync. at is called before the sync.
func openFolder(parent folder, name string, create bool, at step) (folder, error) {
	what := parent.join(name)
	if create {
		err := syscall.Mkdirat(parent.fd(), name, 0o700)
		if err != nil && !errors.Is(err, syscall.EEXIST) {
			return folder{}, openError(what, err)
		}
	}
	fd, err := syscall.Openat(parent.fd(), name, syscall.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0)
	if err != nil {
		return folder{}, openError(what, err)
	}
	f := os.NewFile(uintptr(fd), what)
	if _, err := checkPrivate(fd, true, what); err != nil {
		f.Close()
		return folder{}, err
	}
	if create {
		if err := syncParent(parent, what, at); err != nil {
			f.Close()
			return folder{}, err
		}
	}
	return folder{name: name, f: f}, nil
}

// syncParent makes the name of the folder what in parent durable.
func syncParent(parent folder, what string, at step) error {
	if err := at("fsync-parent " + what); err != nil {
		return err
	}
	if err := parent.f.Sync(); err != nil {
		return fmt.Errorf("diskstore: sync the folder holding %s: %w", what, err)
	}
	return nil
}

func (d folder) join(name string) string {
	if d.name == "" || d.name == "." {
		return name
	}
	return d.name + "/" + name
}

// names lists the folder's entries.
func (d folder) names() ([]string, error) {
	fd, err := syscall.Openat(d.fd(), ".", syscall.O_RDONLY|syscall.O_DIRECTORY|syscall.O_CLOEXEC, 0)
	if err != nil {
		return nil, fmt.Errorf("diskstore: list %s: %w", d.name, err)
	}
	f := os.NewFile(uintptr(fd), d.name)
	defer f.Close()
	names, err := f.Readdirnames(-1)
	if err != nil {
		return nil, fmt.Errorf("diskstore: list %s: %w", d.name, err)
	}
	return names, nil
}

// readFile reads a private plain file of at most limit bytes.
func (d folder) readFile(name string, limit int64) ([]byte, error) {
	what := d.join(name)
	// O_NONBLOCK keeps a pipe in the file's place from blocking the open.
	fd, err := syscall.Openat(d.fd(), name, syscall.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	if err != nil {
		if errors.Is(err, syscall.ENOENT) {
			return nil, fmt.Errorf("diskstore: %s: %w", what, fs.ErrNotExist)
		}
		return nil, openError(what, err)
	}
	f := os.NewFile(uintptr(fd), what)
	defer f.Close()
	st, err := checkPrivate(fd, false, what)
	if err != nil {
		return nil, err
	}
	if st.Size > limit {
		return nil, fmt.Errorf("%w: %s holds %d bytes, over %d", ErrDamaged, what, st.Size, limit)
	}
	data := make([]byte, st.Size)
	if _, err := io.ReadFull(f, data); err != nil {
		return nil, fmt.Errorf("%w: read %s: %v", ErrDamaged, what, err)
	}
	if n, _ := f.Read(make([]byte, 1)); n != 0 {
		return nil, fmt.Errorf("%w: %s grew while read", ErrDamaged, what)
	}
	return data, nil
}

// readRef reads a file the root or an envelope file names, and checks it.
func (d folder) readRef(r ref, limit int64) ([]byte, error) {
	data, err := d.readFile(r.name, limit)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("%w: %w", ErrDamaged, err)
	}
	if err != nil {
		return nil, err
	}
	if int64(len(data)) != r.size || rbjson.ByteDigest(data) != "sha256:"+r.name {
		return nil, fmt.Errorf("%w: %s does not match its name", ErrDamaged, d.join(r.name))
	}
	return data, nil
}

// step is called before each step of a write that changes the disk, with
// the step's name. An error from it ends the write as the failed step would.
type step func(point string) error

// writeFile writes data under name: a temporary file in the same folder,
// written, synced and renamed over name. The folder still needs a sync for
// the rename to be durable. what names the file in the step points ("root",
// "envelope", "output").
func (d folder) writeFile(name, what string, data []byte, at step) (err error) {
	var random [8]byte
	if _, err := rand.Read(random[:]); err != nil {
		return err
	}
	tmp := tmpPrefix + hex.EncodeToString(random[:])
	if err := at("create " + what); err != nil {
		return err
	}
	fd, err := syscall.Openat(d.fd(), tmp, syscall.O_WRONLY|syscall.O_CREAT|syscall.O_EXCL|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0o600)
	if err != nil {
		return openError(d.join(tmp), err)
	}
	f := os.NewFile(uintptr(fd), d.join(tmp))
	defer func() {
		if f != nil {
			f.Close()
		}
		if err != nil {
			syscall.Unlinkat(d.fd(), tmp)
		}
	}()
	// The mode is set whatever the umask is.
	if err := f.Chmod(0o600); err != nil {
		return err
	}
	if err := at("write " + what); err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		return err
	}
	if err := at("fsync " + what); err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		return err
	}
	closeErr := f.Close()
	f = nil
	if closeErr != nil {
		return closeErr
	}
	if err := at("rename " + what); err != nil {
		return err
	}
	if err := syscall.Renameat(d.fd(), tmp, d.fd(), name); err != nil {
		return fmt.Errorf("diskstore: rename %s: %w", d.join(name), err)
	}
	return nil
}

// sync makes the folder's entries durable.
func (d folder) sync(at step) error {
	if err := at("fsync-dir " + d.name); err != nil {
		return err
	}
	if err := d.f.Sync(); err != nil {
		return fmt.Errorf("diskstore: sync %s: %w", d.name, err)
	}
	return nil
}

// remove unlinks the entries of the folder that keep does not hold: the
// files no root names any more and temporary files. Names this package
// never makes are left alone.
func (d folder) remove(keep map[string]bool, at step) error {
	names, err := d.names()
	if err != nil {
		return err
	}
	var errs []error
	for _, name := range names {
		if keep[name] || (!validName(name) && !strings.HasPrefix(name, tmpPrefix)) {
			continue
		}
		if err := at("unlink " + d.name); err != nil {
			errs = append(errs, err)
			continue
		}
		if err := syscall.Unlinkat(d.fd(), name); err != nil && !errors.Is(err, syscall.ENOENT) {
			errs = append(errs, fmt.Errorf("diskstore: remove %s: %w", d.join(name), err))
		}
	}
	return errors.Join(errs...)
}
