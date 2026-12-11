package packfs

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"slices"
	"strings"
	"syscall"

	"ataniq/internal/renderbroker/rbpack"
)

// The walk's limits. A pack is rules and rubrics: these are far above any
// real pack and bound the memory a pack can take.
const (
	// MaxFileBytes bounds one file of a pack.
	MaxFileBytes = 16 << 20
	// MaxPackBytes bounds the bytes of all files of a pack.
	MaxPackBytes = 64 << 20
	// MaxEntries bounds the files and directories of a pack.
	MaxEntries = 4096
	// maxSegments is the deepest path section 2.4 allows.
	maxSegments = 32
)

// Pack is a loaded pack: its skill-manifest/1 text and digest, and its
// directories and files in memory.
type Pack struct {
	// Name is the root spelling given to Load, or the directory name in
	// the packs folder.
	Name     string
	Digest   string
	Manifest []byte
	FS       *FS
}

// Options are the settings of a walk. The zero value is the service's: Load
// and LoadRegistry use it.
type Options struct {
	// Owner is the uid that must own the packs folder, every pack root and
	// every entry: 0, root, for the service. A test that makes packs in a
	// temporary folder sets its own uid.
	Owner uint32
}

// Load loads the pack whose root directory is root, without following any
// link (see the package documentation). Root must own it and every entry.
func Load(root string) (*Pack, error) { return Options{}.Load(root) }

// Load loads the pack whose root directory is root, as the package Load does
// but with o's owner.
func (o Options) Load(root string) (*Pack, error) {
	fd, st, err := openRoot(root)
	if err != nil {
		return nil, err
	}
	return o.load(fd, st, root)
}

// oPath is Linux's O_PATH, the same value on every architecture Go
// supports; package syscall does not name it.
const oPath = 0x200000

const (
	pathFlags = oPath | syscall.O_NOFOLLOW | syscall.O_CLOEXEC
	dirFlags  = syscall.O_RDONLY | syscall.O_DIRECTORY | syscall.O_NOFOLLOW | syscall.O_CLOEXEC
	fileFlags = syscall.O_RDONLY | syscall.O_NOFOLLOW | syscall.O_NONBLOCK | syscall.O_CLOEXEC
)

// openRoot acquires the directory spelled root component by component and
// answers it open for reading, with its status.
func openRoot(root string) (int, syscall.Stat_t, error) {
	var none syscall.Stat_t
	if root == "" {
		return -1, none, refuse(CodeRootInvalid, root, errors.New("an empty root"))
	}
	var comps []string
	for c := range strings.SplitSeq(root, "/") {
		switch c {
		case "", ".":
			continue
		case "..":
			return -1, none, refuse(CodeRootInvalid, root, errors.New("a .. component"))
		}
		comps = append(comps, c)
	}
	start := "."
	if strings.HasPrefix(root, "/") {
		start = "/"
	}
	if len(comps) == 0 {
		fd, err := syscall.Open(start, dirFlags, 0)
		if err != nil {
			return -1, none, refuse(CodeUnreadable, root, err)
		}
		var st syscall.Stat_t
		if err := syscall.Fstat(fd, &st); err != nil {
			syscall.Close(fd)
			return -1, none, refuse(CodeUnreadable, root, err)
		}
		return fd, st, nil
	}
	cur, err := syscall.Open(start, oPath|syscall.O_DIRECTORY|syscall.O_CLOEXEC, 0)
	if err != nil {
		return -1, none, refuse(CodeUnreadable, start, err)
	}
	spelled := strings.TrimSuffix(start, ".")
	for i, c := range comps {
		if i > 0 {
			spelled += "/"
		}
		spelled += c
		flags := oPath | syscall.O_DIRECTORY | syscall.O_NOFOLLOW | syscall.O_CLOEXEC
		if i == len(comps)-1 {
			flags = dirFlags
		}
		next, st, err := openDirAt(cur, c, spelled, flags)
		syscall.Close(cur)
		if err != nil {
			return -1, none, err
		}
		cur = next
		if i == len(comps)-1 {
			return cur, st, nil
		}
	}
	panic("unreachable")
}

// listing answers the status of name in the directory dirfd without
// following a link: the name opened O_PATH|O_NOFOLLOW and its fstat.
func listing(dirfd int, name string) (syscall.Stat_t, error) {
	var st syscall.Stat_t
	fd, err := syscall.Openat(dirfd, name, pathFlags, 0)
	if err != nil {
		return st, err
	}
	defer syscall.Close(fd)
	err = syscall.Fstat(fd, &st)
	return st, err
}

func isType(st syscall.Stat_t, t uint32) bool { return st.Mode&syscall.S_IFMT == t }

// same tells whether the open handle's status matches the listing.
func same(listed, opened syscall.Stat_t) bool {
	return listed.Dev == opened.Dev && listed.Ino == opened.Ino && listed.Mode == opened.Mode && listed.Uid == opened.Uid
}

// openAt lists name in dirfd, refuses a link, and opens it with flags; the
// handle's fstat must match the listing.
func openAt(dirfd int, name, rel string, flags int) (int, syscall.Stat_t, error) {
	st, err := listing(dirfd, name)
	if err != nil {
		return -1, st, refuse(CodeUnreadable, rel, err)
	}
	if isType(st, syscall.S_IFLNK) {
		return -1, st, refuse(CodeLink, rel, nil)
	}
	return reopen(dirfd, name, rel, flags, st)
}

// openDirAt is openAt for a directory: anything else is refused before it
// is opened for reading.
func openDirAt(dirfd int, name, rel string, flags int) (int, syscall.Stat_t, error) {
	st, err := listing(dirfd, name)
	switch {
	case err != nil:
		return -1, st, refuse(CodeUnreadable, rel, err)
	case isType(st, syscall.S_IFLNK):
		return -1, st, refuse(CodeLink, rel, nil)
	case !isType(st, syscall.S_IFDIR):
		return -1, st, refuse(CodeNotADirectory, rel, nil)
	}
	return reopen(dirfd, name, rel, flags, st)
}

func reopen(dirfd int, name, rel string, flags int, listed syscall.Stat_t) (int, syscall.Stat_t, error) {
	fd, err := syscall.Openat(dirfd, name, flags, 0)
	switch {
	case errors.Is(err, syscall.ELOOP):
		return -1, listed, refuse(CodeLink, rel, nil)
	case err != nil:
		return -1, listed, refuse(CodeUnreadable, rel, err)
	}
	var st syscall.Stat_t
	if err := syscall.Fstat(fd, &st); err != nil {
		syscall.Close(fd)
		return -1, listed, refuse(CodeUnreadable, rel, err)
	}
	if !same(listed, st) {
		syscall.Close(fd)
		return -1, listed, refuse(CodeChanged, rel, errors.New("the open handle does not match the listing"))
	}
	return fd, st, nil
}

// check refuses an owner other than o's, a group or world write bit, the
// setuid, setgid and sticky bits, and a regular file with more than one link.
func (o Options) check(st syscall.Stat_t, rel string) error {
	if st.Uid != o.Owner {
		return refuse(CodeOwner, rel, fmt.Errorf("owned by uid %d, not %d", st.Uid, o.Owner))
	}
	if isType(st, syscall.S_IFREG) && st.Nlink > 1 {
		return refuse(CodeHardLink, rel, fmt.Errorf("%d links", st.Nlink))
	}
	if st.Mode&0o022 != 0 {
		return refuse(CodeMode, rel, fmt.Errorf("mode %#o is writable by group or world", st.Mode&0o7777))
	}
	if st.Mode&0o7000 != 0 {
		return refuse(CodeMode, rel, fmt.Errorf("mode %#o carries setuid, setgid or sticky", st.Mode&0o7777))
	}
	return nil
}

// load walks the open root directory fd (status st), which it closes, and
// builds the pack named name.
func (o Options) load(fd int, st syscall.Stat_t, name string) (*Pack, error) {
	if err := o.check(st, "."); err != nil {
		syscall.Close(fd)
		return nil, err
	}
	w := walker{opts: o, dev: uint64(st.Dev), fs: newFS(fs.FileMode(st.Mode & 0o777))}
	if err := w.dir(fd, "", 0); err != nil {
		return nil, err
	}
	text, digest, err := rbpack.BuildManifest(name, w.entries)
	if err != nil {
		return nil, refuse(err.Error(), ".", nil)
	}
	w.fs.seal()
	return &Pack{Name: name, Digest: digest, Manifest: text, FS: w.fs}, nil
}

type walker struct {
	opts    Options
	dev     uint64
	fs      *FS
	entries []rbpack.ManifestEntry
	bytes   int64
}

func join(rel, name string) string {
	if rel == "" {
		return name
	}
	return rel + "/" + name
}

// dir walks the open directory fd at rel, depth segments below the root,
// and closes fd.
func (w *walker) dir(fd int, rel string, depth int) error {
	f := os.NewFile(uintptr(fd), rel)
	defer f.Close()
	names, err := f.Readdirnames(-1)
	if err != nil {
		return refuse(CodeUnreadable, rel, err)
	}
	slices.Sort(names)
	folded := map[string]string{}
	for _, name := range names {
		key := strings.ToLower(name)
		if other, ok := folded[key]; ok {
			return refuse(CodeCaseCollision, join(rel, name), fmt.Errorf("folds onto %q", other))
		}
		folded[key] = name
	}
	for _, name := range names {
		if err := w.entry(fd, rel, name, depth+1); err != nil {
			return err
		}
	}
	return nil
}

// entry takes the name of the directory dirfd at rel into the pack.
func (w *walker) entry(dirfd int, rel, name string, segments int) error {
	p := join(rel, name)
	if len(w.entries)+1 > MaxEntries {
		return refuse(CodeTooLarge, p, fmt.Errorf("more than %d entries", MaxEntries))
	}
	if segments > maxSegments {
		return refuse(CodePathTooDeep, p, nil)
	}
	st, err := listing(dirfd, name)
	if err != nil {
		return refuse(CodeUnreadable, p, err)
	}
	switch {
	case isType(st, syscall.S_IFLNK):
		return refuse(CodeLink, p, nil)
	case !isType(st, syscall.S_IFDIR) && !isType(st, syscall.S_IFREG):
		return refuse(CodeSpecialFile, p, nil)
	case uint64(st.Dev) != w.dev:
		return refuse(CodeOutsideRoot, p, errors.New("on another device than the root"))
	}
	if err := w.opts.check(st, p); err != nil {
		return err
	}
	perm := fs.FileMode(st.Mode & 0o777)
	if isType(st, syscall.S_IFDIR) {
		fd, _, err := reopen(dirfd, name, p, dirFlags, st)
		if err != nil {
			return err
		}
		w.fs.add(p, true, perm, nil)
		w.entries = append(w.entries, rbpack.ManifestEntry{Path: p, Type: "dir", Mode: uint32(perm)})
		return w.dir(fd, p, segments)
	}
	if st.Size > MaxFileBytes || w.bytes+st.Size > MaxPackBytes {
		return refuse(CodeTooLarge, p, fmt.Errorf("over %d bytes in a file or %d in the pack", MaxFileBytes, MaxPackBytes))
	}
	fd, _, err := reopen(dirfd, name, p, fileFlags, st)
	if err != nil {
		return err
	}
	f := os.NewFile(uintptr(fd), p)
	data, err := io.ReadAll(io.LimitReader(f, st.Size+1))
	f.Close()
	switch {
	case err != nil:
		return refuse(CodeUnreadable, p, err)
	case int64(len(data)) != st.Size:
		return refuse(CodeChanged, p, errors.New("the file's size changed while it was read"))
	}
	w.bytes += st.Size
	w.fs.add(p, false, perm, data)
	w.entries = append(w.entries, rbpack.ManifestEntry{Path: p, Type: "file", Mode: uint32(perm), Content: data})
	return nil
}
