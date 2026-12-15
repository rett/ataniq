package credstore

import (
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"sync"
	"syscall"

	"ataniq/internal/hostlayout"
	"ataniq/internal/renderbroker/rbjson"
	"ataniq/internal/renderbroker/transport"
)

// DirName is the name of the credentials folder in the broker's state
// folder.
const DirName = "credentials"

// MaxKeyBytes bounds a key.
const MaxKeyBytes = 4096

// tempSuffix names a key being written.
const tempSuffix = ".new"

// The refusal classes. Every error of this package wraps exactly one of them
// and holds no key byte.
var (
	// ErrUntrusted is a folder or key file of the wrong type, owner, mode
	// or link count, a link, or one the store cannot open, read or write.
	ErrUntrusted = errors.New("credstore: not trusted")
	// ErrLabel is a label that is not an identifier of section 2.5.
	ErrLabel = errors.New("credstore: the label is not an identifier")
	// ErrKey is a key that is not 1 to MaxKeyBytes visible ASCII bytes.
	ErrKey = errors.New("credstore: the key is not 1 to 4096 visible ASCII bytes")
	// ErrNoKey is a label with no key on file.
	ErrNoKey = errors.New("credstore: no key on file under the label")
)

// untrusted wraps ErrUntrusted with what was refused and why; it is never
// given key bytes.
func untrusted(what, why string) error { return fmt.Errorf("%w: %s: %s", ErrUntrusted, what, why) }

// Store is the credentials folder, held open.
type Store struct {
	mu  sync.Mutex // serializes the writers
	dir *os.File
	uid uint32
}

var _ transport.Credentials = (*Store)(nil)

// OpenDefault opens the store in the state folder of this build.
func OpenDefault() (*Store, error) { return Open(hostlayout.Current().RenderStateDir) }

// Open opens the store in the broker state folder stateDir, creating the
// credentials folder at 0700 when it does not exist.
func Open(stateDir string) (*Store, error) { return open(stateDir, uint32(os.Getuid())) }

func open(stateDir string, uid uint32) (*Store, error) {
	const dirFlags = syscall.O_RDONLY | syscall.O_DIRECTORY | syscall.O_NOFOLLOW | syscall.O_CLOEXEC
	sfd, err := syscall.Open(stateDir, dirFlags, 0)
	if err != nil {
		return nil, untrusted("state folder", openReason(err))
	}
	defer syscall.Close(sfd)
	if err := checkFolder(sfd, uid, "state folder", func(perm uint32) bool { return perm&0o077 == 0 }); err != nil {
		return nil, err
	}
	fd, err := syscall.Openat(sfd, DirName, dirFlags, 0)
	if errors.Is(err, syscall.ENOENT) {
		if err := syscall.Mkdirat(sfd, DirName, 0o700); err != nil && !errors.Is(err, syscall.EEXIST) {
			return nil, untrusted("credentials folder", "not created")
		}
		if fd, err = syscall.Openat(sfd, DirName, dirFlags, 0); err == nil {
			// The umask may have taken bits off the new folder.
			if err := syscall.Fchmod(fd, 0o700); err != nil {
				syscall.Close(fd)
				return nil, untrusted("credentials folder", "mode not set")
			}
			if err := syscall.Fsync(sfd); err != nil {
				syscall.Close(fd)
				return nil, untrusted("state folder", "not synced")
			}
		}
	}
	if err != nil {
		return nil, untrusted("credentials folder", openReason(err))
	}
	if err := checkFolder(fd, uid, "credentials folder", func(perm uint32) bool { return perm == 0o700 }); err != nil {
		syscall.Close(fd)
		return nil, err
	}
	return &Store{dir: os.NewFile(uintptr(fd), DirName), uid: uid}, nil
}

func openReason(err error) string {
	switch {
	case errors.Is(err, syscall.ELOOP):
		return "a link"
	case errors.Is(err, syscall.ENOTDIR):
		return "not a folder"
	case errors.Is(err, syscall.ENOENT):
		return "missing"
	}
	return "not openable"
}

// checkFolder refuses a descriptor that is not a folder owned by uid whose
// permission bits pass permOK, or that carries setuid, setgid or sticky.
func checkFolder(fd int, uid uint32, what string, permOK func(uint32) bool) error {
	var st syscall.Stat_t
	switch {
	case syscall.Fstat(fd, &st) != nil:
		return untrusted(what, "no status")
	case st.Mode&syscall.S_IFMT != syscall.S_IFDIR:
		return untrusted(what, "not a folder")
	case st.Uid != uid:
		return untrusted(what, "not owned by the broker's uid")
	case st.Mode&0o7000 != 0 || !permOK(st.Mode&0o777):
		return untrusted(what, fmt.Sprintf("mode %#o", st.Mode&0o7777))
	}
	return nil
}

func (s *Store) fd() int { return int(s.dir.Fd()) }

// Close closes the folder.
func (s *Store) Close() error { return s.dir.Close() }

// validKey tells whether key is 1 to MaxKeyBytes visible ASCII bytes.
func validKey(key []byte) bool {
	if len(key) == 0 || len(key) > MaxKeyBytes {
		return false
	}
	for _, c := range key {
		if c < 0x21 || c > 0x7e {
			return false
		}
	}
	return true
}

// Enter keeps key as the provider key under label, replacing any key there.
// It answers only once the key and its name are durable. The caller should
// clear its copy of key afterwards; the store keeps none in memory.
func (s *Store) Enter(label string, key []byte) error {
	if !rbjson.ValidIdentifier(label) {
		return ErrLabel
	}
	if !validKey(key) {
		return ErrKey
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	dirfd := s.fd()
	temp := label + tempSuffix
	if err := syscall.Unlinkat(dirfd, temp); err != nil && !errors.Is(err, syscall.ENOENT) {
		return untrusted("key file", "a leftover temporary file not removable")
	}
	fd, err := syscall.Openat(dirfd, temp,
		syscall.O_WRONLY|syscall.O_CREAT|syscall.O_EXCL|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0o600)
	if err != nil {
		return untrusted("key file", "not created")
	}
	written := func() error {
		defer syscall.Close(fd)
		if err := syscall.Fchmod(fd, 0o600); err != nil {
			return untrusted("key file", "mode not set")
		}
		for rest := key; len(rest) > 0; {
			n, err := syscall.Write(fd, rest)
			if err != nil || n <= 0 {
				return untrusted("key file", "not written")
			}
			rest = rest[n:]
		}
		if err := syscall.Fsync(fd); err != nil {
			return untrusted("key file", "not synced")
		}
		return nil
	}()
	if written == nil {
		if err := syscall.Renameat(dirfd, temp, dirfd, label); err != nil {
			written = untrusted("key file", "not renamed into place")
		}
	}
	if written != nil {
		syscall.Unlinkat(dirfd, temp)
		return written
	}
	if err := syscall.Fsync(dirfd); err != nil {
		return untrusted("credentials folder", "not synced")
	}
	return nil
}

// Remove removes the key under label.
func (s *Store) Remove(label string) error {
	if !rbjson.ValidIdentifier(label) {
		return ErrLabel
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	switch err := syscall.Unlinkat(s.fd(), label); {
	case errors.Is(err, syscall.ENOENT):
		return ErrNoKey
	case err != nil:
		return untrusted("key file", "not removable")
	}
	if err := syscall.Fsync(s.fd()); err != nil {
		return untrusted("credentials folder", "not synced")
	}
	return nil
}

// read reads and checks the key file of label.
func (s *Store) read(label string) ([]byte, error) {
	if !rbjson.ValidIdentifier(label) {
		return nil, ErrLabel
	}
	fd, err := syscall.Openat(s.fd(), label, syscall.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	switch {
	case errors.Is(err, syscall.ENOENT):
		return nil, ErrNoKey
	case err != nil:
		return nil, untrusted("key file", openReason(err))
	}
	f := os.NewFile(uintptr(fd), label)
	defer f.Close()
	var st syscall.Stat_t
	switch {
	case syscall.Fstat(fd, &st) != nil:
		return nil, untrusted("key file", "no status")
	case st.Mode&syscall.S_IFMT != syscall.S_IFREG:
		return nil, untrusted("key file", "not a regular file")
	case st.Uid != s.uid:
		return nil, untrusted("key file", "not owned by the broker's uid")
	case st.Mode&0o7777 != 0o600:
		return nil, untrusted("key file", fmt.Sprintf("mode %#o", st.Mode&0o7777))
	case st.Nlink > 1:
		// One link, or none when a rotation renamed a new key over this
		// one after it was opened: the old key is still whole.
		return nil, untrusted("key file", "more than one link")
	case st.Size < 1 || st.Size > MaxKeyBytes:
		return nil, ErrKey
	}
	key, err := io.ReadAll(io.LimitReader(f, st.Size+1))
	switch {
	case err != nil:
		return nil, untrusted("key file", "not readable")
	case int64(len(key)) != st.Size || !validKey(key):
		clear(key)
		return nil, ErrKey
	}
	return key, nil
}

// Check answers why the key under label would not be used, or nil when it
// would. The error never holds the key.
func (s *Store) Check(label string) error {
	key, err := s.read(label)
	clear(key)
	return err
}

// Key answers the owner-entered key on file under label.
func (s *Store) Key(label string) (string, bool) {
	key, err := s.read(label)
	if err != nil {
		return "", false
	}
	k := string(key)
	clear(key)
	return k, true
}

// Labels answers, sorted, the labels with a key file. A leftover temporary
// file is not a label; any other name that is not a label is refused.
func (s *Store) Labels() ([]string, error) {
	fd, err := syscall.Openat(s.fd(), ".", syscall.O_RDONLY|syscall.O_DIRECTORY|syscall.O_CLOEXEC, 0)
	if err != nil {
		return nil, untrusted("credentials folder", "not listable")
	}
	f := os.NewFile(uintptr(fd), DirName)
	defer f.Close()
	names, err := f.Readdirnames(-1)
	if err != nil {
		return nil, untrusted("credentials folder", "not listable")
	}
	var labels []string
	for _, name := range names {
		if stem, ok := strings.CutSuffix(name, tempSuffix); ok && rbjson.ValidIdentifier(stem) {
			continue
		}
		if !rbjson.ValidIdentifier(name) {
			return nil, untrusted("credentials folder", "holds a name that is not a label")
		}
		labels = append(labels, name)
	}
	slices.Sort(labels)
	return labels, nil
}

// Entered tells whether a usable key is on file under any label.
func (s *Store) Entered() bool {
	labels, err := s.Labels()
	if err != nil {
		return false
	}
	for _, label := range labels {
		if s.Check(label) == nil {
			return true
		}
	}
	return false
}
