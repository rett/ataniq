//go:build linux

package mailboxserve

import (
	"bytes"
	"errors"
	"io"
	"os"
	"time"

	"golang.org/x/sys/unix"

	"ataniq/internal/exchange/mailboxwire"
)

// maxNames is the most names of the folder that are looked at. A folder of
// this service never comes near it.
const maxNames = 4096

// lockPause is the time between two tries for the lock.
const lockPause = 20 * time.Millisecond

// retry calls fn until it is not interrupted.
func retry(fn func() error) error {
	for {
		if err := fn(); err != unix.EINTR {
			return err
		}
	}
}

// openFolder opens the folder at path; a link there is refused.
func openFolder(path string) (*os.File, error) {
	fd := -1
	err := retry(func() (err error) {
		fd, err = unix.Open(path, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		return err
	})
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(fd), path), nil
}

// ownedBy reports whether the open folder belongs to the account.
func ownedBy(dir *os.File, euid int) bool {
	var st unix.Stat_t
	return retry(func() error { return unix.Fstat(int(dir.Fd()), &st) }) == nil && int64(st.Uid) == int64(euid)
}

// errNoMountFact is the error of a kernel that does not tell the root of a
// mount (before Linux 5.8).
var errNoMountFact = errors.New("mailboxserve: the kernel does not say whether the folder is the root of a mount")

// mountFacts reports whether the open folder is the root of a mount and
// whether that mount has the read-only flag.
func mountFacts(dir *os.File) (root, readOnly bool, err error) {
	fd := int(dir.Fd())
	var x unix.Statx_t
	if err := retry(func() error {
		return unix.Statx(fd, "", unix.AT_EMPTY_PATH, unix.STATX_BASIC_STATS, &x)
	}); err != nil {
		return false, false, err
	}
	if x.Attributes_mask&unix.STATX_ATTR_MOUNT_ROOT == 0 {
		return false, false, errNoMountFact
	}
	var st unix.Statfs_t
	if err := retry(func() error { return unix.Fstatfs(fd, &st) }); err != nil {
		return false, false, err
	}
	return x.Attributes&unix.STATX_ATTR_MOUNT_ROOT != 0, st.Flags&unix.ST_RDONLY != 0, nil
}

// lock takes the lock of the folder, which lasts until the folder is closed
// or the process ends. It waits for another delivery until the deadline.
func lock(dir *os.File, deadline time.Time) bool {
	for {
		if retry(func() error { return unix.Flock(int(dir.Fd()), unix.LOCK_EX|unix.LOCK_NB) }) == nil {
			return true
		}
		if !time.Now().Before(deadline) {
			return false
		}
		time.Sleep(lockPause)
	}
}

// contents is what the folder holds.
type contents struct {
	files []fileName
	bytes int64
	// highest is the highest number, 0 for none.
	highest int
	// leftover: a delivery that died left its file.
	leftover bool
}

// find returns the file with the nonce and the kind.
func (c contents) find(kind mailboxwire.Kind, nonce string) (fileName, bool) {
	for _, f := range c.files {
		if f.kind == kind && f.nonce == nonce {
			return f, true
		}
	}
	return fileName{}, false
}

// look reads the folder and reports whether it holds only what this service
// puts there. It opens no entry and changes nothing.
func look(dir *os.File, euid int) (contents, bool) {
	var c contents
	fd := int(dir.Fd())
	var st unix.Stat_t
	if retry(func() error { return unix.Fstat(fd, &st) }) != nil || st.Mode&0o022 != 0 {
		return c, false
	}
	names, err := dir.Readdirnames(maxNames + 1)
	if err != nil && err != io.EOF || len(names) > maxNames {
		return c, false
	}
	type delivered struct {
		kind  mailboxwire.Kind
		nonce string
	}
	numbers, nonces := map[int]bool{}, map[delivered]bool{}
	for _, name := range names {
		if retry(func() error { return unix.Fstatat(fd, name, &st, unix.AT_SYMLINK_NOFOLLOW) }) != nil ||
			st.Mode&unix.S_IFMT != unix.S_IFREG || int64(st.Uid) != int64(euid) {
			return c, false
		}
		if name == leftoverName {
			c.leftover = true
			continue
		}
		f, ok := parseName(name)
		if !ok || numbers[f.number] || nonces[delivered{f.kind, f.nonce}] {
			return c, false
		}
		numbers[f.number], nonces[delivered{f.kind, f.nonce}] = true, true
		c.files = append(c.files, f)
		c.bytes += st.Size
		c.highest = max(c.highest, f.number)
	}
	return c, true
}

// holds reports whether the file f holds the body, after the first line that
// this service wrote. The words of that line are not compared, so that a
// repeat is known as one also after they changed.
func holds(dir *os.File, f fileName, body []byte) bool {
	fd := -1
	if retry(func() (err error) {
		fd, err = unix.Openat(int(dir.Fd()), f.String(), unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
		return err
	}) != nil {
		return false
	}
	file := os.NewFile(uintptr(fd), f.String())
	defer file.Close()
	const maxFirstLine = 1024
	got, err := io.ReadAll(io.LimitReader(file, int64(mailboxwire.MaxBody(f.kind)+maxFirstLine+1)))
	if err != nil {
		return false
	}
	if FirstLine(f.kind) != "" {
		_, rest, ok := bytes.Cut(got, []byte("\n"))
		if !ok {
			return false
		}
		got = rest
	}
	return bytes.Equal(got, body)
}

// store puts the body into the open folder. See the package documentation.
func (s *server) store(dir *os.File, body []byte) (delivery, mailboxwire.Code) {
	if !lock(dir, deadline(s.cfg.LockTimeout, lockTimeout)) {
		return delivery{}, mailboxwire.CodeBusy
	}
	s.after("lock")
	c, ok := look(dir, s.euid)
	if !ok {
		return delivery{}, mailboxwire.CodeOddFolder
	}
	s.after("look")
	kind := s.hello.Kind
	if f, there := c.find(kind, s.hello.Nonce); there {
		if !holds(dir, f, body) {
			return delivery{}, mailboxwire.CodeNonceUsed
		}
		// The delivery that wrote it may have died before this.
		return delivery{number: f.number, repeated: true, unclear: s.sync("folder", dir) != nil}, ""
	}
	text := body
	if first := FirstLine(kind); first != "" {
		text = append([]byte(first+"\n"), body...)
	}
	if len(c.files) >= MaxFiles || c.bytes+int64(len(text)) > MaxBytes || c.highest >= mailboxwire.MaxNumber {
		return delivery{}, mailboxwire.CodeFull
	}
	if c.leftover {
		if remove(dir) != nil {
			return delivery{}, mailboxwire.CodeWrite
		}
		s.after("clean")
	}
	name := fileName{number: c.highest + 1, kind: kind, nonce: s.hello.Nonce}
	if code := s.write(dir, name, text); code != "" {
		return delivery{}, code
	}
	if s.sync("folder", dir) != nil {
		return delivery{number: name.number, unclear: true}, ""
	}
	s.after("sync-folder")
	return delivery{number: name.number}, ""
}

// write makes the file under the leftover name and renames it. On a failure
// it removes what it made.
func (s *server) write(dir *os.File, name fileName, text []byte) mailboxwire.Code {
	fd := -1
	err := retry(func() (err error) {
		fd, err = unix.Openat(int(dir.Fd()), leftoverName, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0o444)
		return err
	})
	if err == unix.EEXIST {
		// Not there a moment ago, under the lock: not this service's.
		return mailboxwire.CodeOddFolder
	}
	if err != nil {
		return mailboxwire.CodeWrite
	}
	f := os.NewFile(uintptr(fd), leftoverName)
	s.after("create")
	fail := func(code mailboxwire.Code) mailboxwire.Code {
		f.Close()
		remove(dir)
		return code
	}
	write := s.cfg.write
	if write == nil {
		write = (*os.File).Write
	}
	if n, err := write(f, text); err != nil || n != len(text) {
		return fail(mailboxwire.CodeWrite)
	}
	s.after("write")
	// The mode of the creation went through the umask.
	if f.Chmod(0o444) != nil || s.sync("file", f) != nil || f.Close() != nil {
		return fail(mailboxwire.CodeWrite)
	}
	s.after("sync-file")
	err = retry(func() error {
		return unix.Renameat2(int(dir.Fd()), leftoverName, int(dir.Fd()), name.String(), unix.RENAME_NOREPLACE)
	})
	if err == unix.EEXIST {
		return fail(mailboxwire.CodeOddFolder)
	}
	if err != nil {
		return fail(mailboxwire.CodeWrite)
	}
	s.after("rename")
	return ""
}

// remove removes the file under the leftover name.
func remove(dir *os.File) error {
	return retry(func() error { return unix.Unlinkat(int(dir.Fd()), leftoverName, 0) })
}

// sync syncs an open file or folder.
func (s *server) sync(name string, f *os.File) error {
	if s.cfg.sync != nil {
		return s.cfg.sync(name, f)
	}
	return f.Sync()
}
