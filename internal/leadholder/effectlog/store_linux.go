package effectlog

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

const fileName = "effects.v1.log"
const tempName = fileName + ".tmp"

// store is the file side: one locked directory, one log file, one write
// offset. It does no interpretation of records.
type store struct {
	dir   *os.File
	file  *os.File
	ident os.FileInfo
	size  int64
	path  string
}

func privateOwned(info os.FileInfo, directory bool) bool {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok || st.Uid != uint32(os.Geteuid()) {
		return false
	}
	if directory {
		return info.IsDir() && info.Mode().Perm()&0077 == 0 && info.Mode().Perm()&0700 == 0700
	}
	return info.Mode().IsRegular() && info.Mode().Perm() == 0600 && st.Nlink == 1
}

// openDir opens dir without following a symlink in any component.
func openDir(path string) (*os.File, error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path || strings.ContainsRune(path, 0) {
		return nil, fmt.Errorf("%w: expected a clean absolute directory path", ErrInvalid)
	}
	cur, err := os.Open("/")
	if err != nil {
		return nil, err
	}
	for _, part := range strings.Split(strings.TrimPrefix(path, "/"), "/") {
		if part == "" {
			continue
		}
		fd, e := syscall.Openat(int(cur.Fd()), part, syscall.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0)
		_ = cur.Close()
		if e != nil {
			return nil, &os.PathError{Op: "open", Path: path, Err: e}
		}
		cur = os.NewFile(uintptr(fd), part)
	}
	return cur, nil
}

func (s *store) openFile(name string, flags int) (*os.File, error) {
	fd, err := syscall.Openat(int(s.dir.Fd()), name, flags|syscall.O_CLOEXEC|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0600)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: filepath.Join(s.path, name), Err: err}
	}
	return os.NewFile(uintptr(fd), name), nil
}

// acquire opens and locks the directory.
func acquire(dir string) (*store, error) {
	d, err := openDir(dir)
	if err != nil {
		return nil, err
	}
	s := &store{dir: d, path: dir}
	info, err := d.Stat()
	if err == nil && !privateOwned(info, true) {
		err = fmt.Errorf("%w: directory must be owned by the caller with mode 0700", ErrInvalid)
	}
	if err == nil {
		if e := syscall.Flock(int(d.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); e != nil {
			err = e
			if errors.Is(e, syscall.EWOULDBLOCK) {
				err = ErrOwned
			}
		}
	}
	if err != nil {
		_ = d.Close()
		return nil, err
	}
	return s, nil
}

func (s *store) exists(name string) (bool, error) {
	var st unix.Stat_t
	err := unix.Fstatat(int(s.dir.Fd()), name, &st, unix.AT_SYMLINK_NOFOLLOW)
	if errors.Is(err, syscall.ENOENT) {
		return false, nil
	}
	return err == nil, err
}

// publish writes content to the temporary name, fsyncs it, and moves it into
// place: by link (never replacing) when replace is false, by rename when true.
// The directory is fsynced after the move. hit marks the cut points.
func (s *store) publish(content []byte, replace bool, op string, hit func(string) error) error {
	fd := int(s.dir.Fd())
	if err := syscall.Unlinkat(fd, tempName); err != nil && !errors.Is(err, syscall.ENOENT) {
		return err
	}
	f, err := s.openFile(tempName, syscall.O_WRONLY|syscall.O_CREAT|syscall.O_EXCL)
	if err != nil {
		return err
	}
	step := func(name string, do func() error) error {
		if err := do(); err != nil {
			return err
		}
		return hit(op + "." + name)
	}
	err = step("created", func() error { return f.Chmod(0600) })
	if err == nil {
		err = step("written", func() error { _, e := f.Write(content); return e })
	}
	if err == nil {
		err = step("file-synced", f.Sync)
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		if replace {
			err = step("renamed", func() error { return syscall.Renameat(fd, tempName, fd, fileName) })
		} else {
			err = step("linked", func() error { return unix.Linkat(fd, tempName, fd, fileName, 0) })
			if err == nil {
				err = syscall.Unlinkat(fd, tempName)
			}
		}
	}
	if err == nil {
		err = step("dir-synced", s.dir.Sync)
	}
	return err
}

func newStoreID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}

// create publishes a fresh log file with a header and no entry.
func (s *store) create(storeID string, hit func(string) error) error {
	ok, err := s.exists(fileName)
	if err != nil {
		return err
	}
	if ok {
		return &os.PathError{Op: "create", Path: filepath.Join(s.path, fileName), Err: os.ErrExist}
	}
	return s.publish(encodeHeader(storeID, 0), false, "create", hit)
}

// compact atomically replaces the file with a header whose floor is the new
// epoch, then reopens it.
func (s *store) compact(storeID string, floor uint64, hit func(string) error) error {
	if err := s.check(); err != nil {
		return err
	}
	if err := s.publish(encodeHeader(storeID, floor), true, "compact", hit); err != nil {
		return err
	}
	old := s.file
	s.file = nil
	if old != nil {
		_ = old.Close()
	}
	return s.load()
}

// load opens the log file and pins its inode.
func (s *store) load() error {
	f, err := s.openFile(fileName, syscall.O_RDWR)
	if err != nil {
		return err
	}
	info, err := f.Stat()
	if err == nil {
		info, err = s.dropPublishResidue(f, info)
	}
	if err == nil && !privateOwned(info, false) {
		err = fmt.Errorf("%w: log must be an owned regular 0600 file with one link", ErrCorrupt)
	}
	if err != nil {
		_ = f.Close()
		return err
	}
	s.file, s.ident, s.size = f, info, info.Size()
	return nil
}

// dropPublishResidue removes the temporary name when a crash between the link
// and the unlink left it as a second name of the log itself. Any other file of
// that name is left for the next publish to replace.
func (s *store) dropPublishResidue(f *os.File, info os.FileInfo) (os.FileInfo, error) {
	temp, err := os.Lstat(filepath.Join(s.path, tempName))
	if err != nil || !os.SameFile(temp, info) {
		return info, nil
	}
	if err := syscall.Unlinkat(int(s.dir.Fd()), tempName); err != nil {
		return info, err
	}
	if err := s.dir.Sync(); err != nil {
		return info, err
	}
	return f.Stat()
}

// read returns the whole file, refusing one over limit.
func (s *store) read(limit int64) ([]byte, error) {
	if s.size > limit {
		return nil, fmt.Errorf("%w: file of %d bytes is over the bound of %d", ErrCorrupt, s.size, limit)
	}
	data, err := io.ReadAll(io.NewSectionReader(s.file, 0, s.size))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) != s.size {
		return nil, fmt.Errorf("%w: short read", ErrCorrupt)
	}
	return data, nil
}

// truncate cuts a torn tail and makes the cut durable.
func (s *store) truncate(size int64) error {
	if err := s.file.Truncate(size); err != nil {
		return err
	}
	if err := s.file.Sync(); err != nil {
		return err
	}
	s.size = size
	return nil
}

// check refuses a log whose name no longer points at the pinned inode.
func (s *store) check() error {
	info, err := os.Lstat(filepath.Join(s.path, fileName))
	if err != nil {
		return err
	}
	if !privateOwned(info, false) || !os.SameFile(info, s.ident) {
		return errors.New("effectlog: log path changed")
	}
	return nil
}

// appendLine writes one line at the end and fsyncs the file. The directory
// entry of an existing file is already durable (Create and compact sync it),
// so no directory sync follows an append.
func (s *store) appendLine(line []byte, op string, hit func(string) error) error {
	if err := s.check(); err != nil {
		return err
	}
	if _, err := s.file.WriteAt(line, s.size); err != nil {
		return err
	}
	s.size += int64(len(line))
	if err := hit(op + ".written"); err != nil {
		return err
	}
	if err := s.file.Sync(); err != nil {
		return err
	}
	return hit(op + ".synced")
}

func (s *store) close() error {
	var err error
	if s.file != nil {
		err = s.file.Close()
	}
	return errors.Join(err, s.dir.Close())
}

// open acquires the directory, creates or replays the log, and returns it.
func open(dir string, opts Options, create bool, fault func(string) error) (_ *Log, err error) {
	opts, err = opts.normalized()
	if err != nil {
		return nil, err
	}
	s, err := acquire(dir)
	if err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, s.close())
		}
	}()
	hit := func(op string) error {
		if fault == nil {
			return nil
		}
		return fault(op)
	}
	if create {
		id, e := newStoreID()
		if e != nil {
			return nil, e
		}
		if err = s.create(id, hit); err != nil {
			return nil, err
		}
	}
	if err = s.load(); err != nil {
		return nil, err
	}
	data, err := s.read(maxFileBytes(opts.MaxEntries))
	if err != nil {
		return nil, err
	}
	st, err := replay(data)
	if err != nil {
		return nil, err
	}
	var recovered int64
	if st.validSize != s.size {
		recovered = s.size - st.validSize
		if err = s.truncate(st.validSize); err != nil {
			return nil, err
		}
	}
	return &Log{
		store: s, opts: opts, storeID: st.storeID, epoch: st.epoch,
		entries: st.entries, order: st.order, recov: recovered, fault: fault,
	}, nil
}
