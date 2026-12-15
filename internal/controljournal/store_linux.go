package controljournal

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

const tempName = FileName + ".tmp"

const keyAddMarker = "key-add.used"

// store is the file side: one directory, one journal file with its lock, one
// write offset. It does no interpretation of records.
type store struct {
	dir   *os.File
	file  *os.File
	ident os.FileInfo
	size  int64
	path  string
	// syncFile makes the file durable; a test replaces it to fail a sync.
	syncFile func(*os.File) error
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
		return nil, invalid("expected a clean absolute directory path")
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
			return nil, unsafeIfLink(&os.PathError{Op: "open", Path: path, Err: e})
		}
		cur = os.NewFile(uintptr(fd), part)
	}
	return cur, nil
}

// unsafeIfLink says ErrUnsafe for a refusal to follow a symlink, to open a
// directory that is not one, or to open what the caller may not read and
// write, and returns every other error as it is.
func unsafeIfLink(err error) error {
	if errors.Is(err, syscall.ELOOP) || errors.Is(err, syscall.ENOTDIR) || errors.Is(err, syscall.EACCES) {
		return fmt.Errorf("%w: %w", ErrUnsafe, err)
	}
	return err
}

// acquire opens the directory and checks that it is private. It takes no lock:
// the directory is the daemon's state root and holds other stores.
func acquire(dir string) (*store, error) {
	d, err := openDir(dir)
	if err != nil {
		return nil, err
	}
	info, err := d.Stat()
	if err == nil && !privateOwned(info, true) {
		err = fmt.Errorf("%w: the directory must be owned by the caller with mode 0700", ErrUnsafe)
	}
	if err != nil {
		_ = d.Close()
		return nil, err
	}
	return &store{dir: d, path: dir, syncFile: (*os.File).Sync}, nil
}

func (s *store) openFile(name string, flags int) (*os.File, error) {
	fd, err := syscall.Openat(int(s.dir.Fd()), name, flags|syscall.O_CLOEXEC|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0600)
	if err != nil {
		return nil, unsafeIfLink(&os.PathError{Op: "open", Path: filepath.Join(s.path, name), Err: err})
	}
	return os.NewFile(uintptr(fd), name), nil
}

// ensureKeyAddMarker makes the rollback warning durable before the journal
// can gain a kind older readers reject. Repeat both syncs even if the file
// exists, since a previous attempt may have failed after creating it.
func (s *store) ensureKeyAddMarker() error {
	f, err := s.openFile(keyAddMarker, syscall.O_WRONLY|syscall.O_CREAT)
	if err != nil {
		return err
	}
	info, err := f.Stat()
	if err == nil && (!privateOwned(info, false) || info.Size() != 0) {
		err = fmt.Errorf("%w: %s must be a private empty file", ErrUnsafe, keyAddMarker)
	}
	if err == nil {
		err = s.syncFile(f)
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	return s.syncFile(s.dir)
}

// lock takes the exclusive lock on the file's own descriptor, without
// waiting.
func lock(f *os.File) error {
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return ErrOwned
		}
		return err
	}
	return nil
}

func (s *store) exists(name string) (bool, error) {
	var st unix.Stat_t
	err := unix.Fstatat(int(s.dir.Fd()), name, &st, unix.AT_SYMLINK_NOFOLLOW)
	if errors.Is(err, syscall.ENOENT) {
		return false, nil
	}
	return err == nil, err
}

// heldElsewhere reports whether another journal holds the lock of the
// existing file.
func (s *store) heldElsewhere() bool {
	f, err := s.openFile(FileName, syscall.O_RDONLY)
	if err != nil {
		return false
	}
	defer f.Close()
	return errors.Is(lock(f), ErrOwned)
}

// create publishes content as a new journal file and keeps it open and
// locked. The content is written to a temporary name, locked, fsynced and
// linked into place, and the directory is fsynced, so the file is never seen
// torn: after any cut it is absent or whole. hit marks the cuts.
func (s *store) create(content []byte, hit func(string) error) (err error) {
	exists := func() error {
		ok, e := s.exists(FileName)
		switch {
		case e != nil:
			return e
		case ok && s.heldElsewhere():
			return fmt.Errorf("%w: %w", ErrOwned, ErrExists)
		case ok:
			return fmt.Errorf("%w: %s", ErrExists, filepath.Join(s.path, FileName))
		}
		return nil
	}
	if err = exists(); err != nil {
		return err
	}
	f, err := s.openFile(tempName, syscall.O_RDWR|syscall.O_CREAT)
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_ = f.Close()
		}
	}()
	if err = lock(f); err != nil {
		return err
	}
	info, err := f.Stat()
	if err != nil {
		return err
	}
	if st, ok := info.Sys().(*syscall.Stat_t); !ok || !info.Mode().IsRegular() || st.Uid != uint32(os.Geteuid()) || st.Nlink != 1 {
		return fmt.Errorf("%w: the temporary file is not an owned regular file with one link", ErrUnsafe)
	}
	// The name may be a leftover of a crash, or a competitor's file that
	// became the journal while we waited: look again under the lock.
	if err = exists(); err != nil {
		return err
	}
	step := func(name string, do func() error) error {
		if e := do(); e != nil {
			return e
		}
		return hit("create." + name)
	}
	fd := int(s.dir.Fd())
	err = step("created", func() error { return errors.Join(f.Chmod(0600), f.Truncate(0)) })
	if err == nil {
		err = step("written", func() error { _, e := f.WriteAt(content, 0); return e })
	}
	if err == nil {
		err = step("file-synced", func() error { return s.syncFile(f) })
	}
	if err == nil {
		err = step("linked", func() error { return unix.Linkat(fd, tempName, fd, FileName, 0) })
		if errors.Is(err, syscall.EEXIST) {
			err = fmt.Errorf("%w: %s", ErrExists, filepath.Join(s.path, FileName))
		}
	}
	if err == nil {
		err = syscall.Unlinkat(fd, tempName)
	}
	if err == nil {
		err = step("dir-synced", s.dir.Sync)
	}
	if err != nil {
		return err
	}
	if info, err = f.Stat(); err != nil {
		return err
	}
	s.file, s.ident, s.size = f, info, int64(len(content))
	return nil
}

// load opens the existing journal file, takes its lock and pins its inode.
func (s *store) load() error {
	f, err := s.openFile(FileName, syscall.O_RDWR)
	if err != nil {
		return err
	}
	if err = lock(f); err != nil {
		_ = f.Close()
		return err
	}
	info, err := f.Stat()
	if err == nil {
		info, err = s.dropPublishResidue(f, info)
	}
	if err == nil && !privateOwned(info, false) {
		err = fmt.Errorf("%w: the journal must be an owned regular file of mode 0600 with one link", ErrUnsafe)
	}
	if err != nil {
		_ = f.Close()
		return err
	}
	s.file, s.ident, s.size = f, info, info.Size()
	return nil
}

// dropPublishResidue removes the temporary name when a crash between the link
// and the unlink left it as a second name of the journal itself. This is the
// one second name of the journal that is recovered rather than refused as
// [ErrUnsafe]: it is the name this package itself gave the file a moment
// before. Any other file of that name is left for the next Create to reuse.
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

// reader reads the file from its start up to the size the store knows.
func (s *store) reader() io.Reader { return io.NewSectionReader(s.file, 0, s.size) }

// truncate cuts a torn tail and makes the cut durable.
func (s *store) truncate(size int64) error {
	if err := s.file.Truncate(size); err != nil {
		return err
	}
	if err := s.syncFile(s.file); err != nil {
		return err
	}
	s.size = size
	return nil
}

// check refuses a journal whose name no longer points at the pinned inode.
func (s *store) check() error {
	info, err := os.Lstat(filepath.Join(s.path, FileName))
	if err != nil {
		return err
	}
	if !privateOwned(info, false) || !os.SameFile(info, s.ident) {
		return errors.New("controljournal: the journal's name no longer points at the open file")
	}
	return nil
}

// appendLine writes one line at the end and fsyncs the file. The directory
// entry of an existing file is already durable (Create syncs it), so no
// directory sync follows an append. hit marks the cuts.
func (s *store) appendLine(line []byte, hit func(string) error) error {
	if err := s.check(); err != nil {
		return err
	}
	if _, err := s.file.WriteAt(line, s.size); err != nil {
		return err
	}
	s.size += int64(len(line))
	if err := hit("append.written"); err != nil {
		return err
	}
	if err := s.syncFile(s.file); err != nil {
		return err
	}
	return hit("append.synced")
}

func (s *store) close() error {
	var err error
	if s.file != nil {
		err = s.file.Close()
	}
	return errors.Join(err, s.dir.Close())
}
