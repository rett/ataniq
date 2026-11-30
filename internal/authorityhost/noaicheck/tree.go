package noaicheck

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"slices"
	"strings"
	"syscall"
	"time"
)

// maxLinks bounds the links followed while resolving one path, as the kernel
// does, so that a link loop ends with an error instead of a hang.
const maxLinks = 40

// errLoop is returned when resolving a path follows more than maxLinks links.
var errLoop = errors.New("too many levels of symbolic links")

// errNotRegular is returned when a file to read is not a regular file.
var errNotRegular = errors.New("not a regular file")

// errTooLarge is returned when a file is larger than the reader allows.
var errTooLarge = errors.New("file too large")

// errChanged is returned when the file opened is not the one looked at
// before opening it: it was replaced in between.
var errChanged = errors.New("changed while opened")

// errBudget is returned by every read once the run's budget is spent. It is
// never reported where it happens: the report holds one "incomplete budget"
// hit for it (see Checker.Report).
var errBudget = errors.New("budget spent")

// errEscape is returned by resolveStrict for a link whose target climbs
// above the root.
var errEscape = errors.New("link climbs above the root")

// errDirent is returned for a directory listing the kernel gave in a form
// that cannot be read.
var errDirent = errors.New("malformed directory entry")

// errUntyped is passed to a walk's fail for an entry whose type the kernel
// did not give in the listing and a stat could not find: the walk cannot
// tell whether it is a folder to enter. The check reports it as
// "incomplete <path> type".
var errUntyped = errors.New("entry type unknown")

// limits bound the work of one run, shared by every check: the folder
// entries listed, the bytes of files read, the time since the tree was
// opened, and the memory held for names waiting their turn in a walk and
// for hits.
type limits struct {
	entries int64
	bytes   int64
	time    time.Duration
	memory  int64
}

// defaultLimits are far above what the host holds (a few hundred thousand
// entries) and below the switch's 5-minute limit for the check.
var defaultLimits = limits{entries: 4_000_000, bytes: 1 << 30, time: 4 * time.Minute, memory: 256 << 20}

// The names of the limits, the detail of the "incomplete budget" hit.
const (
	budgetEntries = "entries"
	budgetBytes   = "bytes"
	budgetTime    = "time"
	budgetMemory  = "memory"
	budgetNesting = "nesting"
)

// maxNesting bounds how deep the shell parser follows nested expansions
// ($(...), ${...}, quotes in them) and brace groups; a profile nested
// deeper spends the run's budget ("incomplete budget nesting"). No
// ordinary profile comes near it.
const maxNesting = 64

// budget counts a run's work against its limits. Once one is reached, spent
// names it and every later read fails with errBudget: the run ends early and
// says so, never passes.
type budget struct {
	lim      limits
	deadline time.Time
	entries  int64
	bytes    int64
	memory   int64
	spent    string
}

func newBudget(l limits) *budget {
	return &budget{lim: l, deadline: time.Now().Add(l.time)}
}

// fork is a budget with b's limits and deadline and nothing spent: the
// budget of one stage of a run (see Checker.stage), or of a read that must
// not be charged to the run's (see Checker.waivers). Time stays the run's.
func (b *budget) fork() *budget {
	return &budget{lim: b.lim, deadline: b.deadline}
}

// out reports whether the budget is spent, checking the time.
func (b *budget) out() bool {
	if b.spent == "" && !time.Now().Before(b.deadline) {
		b.spent = budgetTime
	}
	return b.spent != ""
}

func (b *budget) exceed(which string) bool {
	if b.spent == "" {
		b.spent = which
	}
	return false
}

// entry counts one listed entry; false when the budget is spent.
func (b *budget) entry() bool {
	if b.out() {
		return false
	}
	b.entries++
	if b.entries > b.lim.entries {
		return b.exceed(budgetEntries)
	}
	return true
}

// read counts n bytes read; false when the budget is spent.
func (b *budget) read(n int64) bool {
	b.bytes += n
	if b.bytes > b.lim.bytes {
		return b.exceed(budgetBytes)
	}
	return !b.out()
}

// hold counts n bytes held until release; false (and nothing held) when
// they do not fit.
func (b *budget) hold(n int64) bool {
	if b.memory+n > b.lim.memory {
		return b.exceed(budgetMemory)
	}
	b.memory += n
	return true
}

func (b *budget) release(n int64) { b.memory -= n }

// tree reads beneath one root folder. Paths are slash-separated and relative
// to the root ("usr/bin", "." for the root itself); a path shown to a person
// is the same path with a leading '/'.
//
// A path is resolved component by component through an [os.Root], so no
// link leads outside the root. A file is opened without following a final
// link and without blocking, and the open descriptor is checked (fstat)
// before a byte is read. A walk opens each folder relative to its parent's
// descriptor, never by path, and lists it in bounded batches.
type tree struct {
	r *os.Root
	b *budget
	// reads keeps the hash of the bytes of each file read (see readLog);
	// prefix, when set, is the name of the tree's root in the path a hit
	// shows (a release folder outside the host's root).
	reads  *readLog
	prefix string
}

func openTree(dir string) (*tree, error) {
	r, err := openRoot(dir)
	if err != nil {
		return nil, err
	}
	return &tree{r: r, b: newBudget(defaultLimits), reads: newReadLog()}, nil
}

func (t *tree) close() error { return t.r.Close() }

// show is the path as a person reads it: absolute within the root.
func show(rel string) string {
	if rel == "." || rel == "" {
		return "/"
	}
	return "/" + rel
}

// clean turns an absolute or relative path into a clean path relative to the
// root; ".." never climbs above the root. It is for a path the check makes
// itself; a path a file names is never cleaned (see rooted).
func clean(p string) string {
	p = path.Clean("/" + p)
	if p == "/" {
		return "."
	}
	return p[1:]
}

// rooted is the path p a file names, relative to the root: its one leading
// '/' dropped and nothing else changed, so that show gives p back. A
// '..' after a link, a '.', an empty part or a trailing '/' stay where the
// file wrote them: the check reads, and names in its hits, the path the
// login shell or the manager opens, never a cleaned one (see Hit.Waivable).
func rooted(p string) string { return strings.TrimPrefix(p, "/") }

// join is the path of the entry name in the folder dir, as spelled: dir is
// the path the folder was reached by, kept as it is (no link of it resolved,
// nothing cleaned). Every path the check builds from another is built so,
// which keeps a link or an unclean part of the parent in the child's name.
func join(dir, name string) string {
	if dir == "" || dir == "." {
		return name
	}
	return dir + "/" + name
}

// dirOf is the folder of the spelled path p, as spelled.
func dirOf(p string) string {
	switch i := strings.LastIndexByte(p, '/'); {
	case i < 0:
		return "."
	case i == 0:
		return "/"
	default:
		return p[:i]
	}
}

// resolve follows every link in rel, component by component, within the root:
// an absolute target starts again at the root and ".." stops at it, as for a
// process whose root folder is the tree's root. The result holds no link
// (barring a change while it runs) and names an existing entry.
func (t *tree) resolve(rel string) (string, error) {
	return t.resolveLinks(rel, false)
}

// resolveStrict is resolve, except that a ".." of a link target that would
// climb above the root is the error errEscape instead of stopping at it:
// such a link points outside the tree that is checked.
func (t *tree) resolveStrict(rel string) (string, error) {
	return t.resolveLinks(rel, true)
}

// resolveLinks resolves rel as the kernel does: rel is not cleaned first, so
// a ".." that follows a link leads out of the folder the link names, not out
// of the folder that holds the link.
func (t *tree) resolveLinks(rel string, strict bool) (string, error) {
	parts := strings.Split(rel, "/")
	done := "."
	links := 0
	for len(parts) > 0 {
		c := parts[0]
		parts = parts[1:]
		switch c {
		case "", ".":
			continue
		case "..":
			if strict && done == "." && links > 0 {
				return "", &fs.PathError{Op: "resolve", Path: show(rel), Err: errEscape}
			}
			done = clean(path.Dir(done))
			continue
		}
		next := path.Join(done, c)
		fi, err := t.r.Lstat(next)
		if err != nil {
			return "", err
		}
		if fi.Mode()&fs.ModeSymlink == 0 {
			done = next
			continue
		}
		links++
		if links > maxLinks {
			return "", &fs.PathError{Op: "resolve", Path: show(rel), Err: errLoop}
		}
		target, err := t.r.Readlink(next)
		if err != nil {
			return "", err
		}
		if strings.HasPrefix(target, "/") {
			done = "."
		}
		parts = append(strings.Split(target, "/"), parts...)
	}
	return done, nil
}

// lstat resolves the folder of rel, as spelled, and stats its last component
// without following it. A last component that is "", "." or ".." names the
// folder itself (as the kernel reads it) and is resolved whole.
func (t *tree) lstat(rel string) (string, fs.FileInfo, error) {
	base := rel[strings.LastIndexByte(rel, '/')+1:]
	dir := dirOf(rel)
	if base == "" || base == "." || base == ".." {
		dir, base = rel, "."
	}
	dir, err := t.resolve(dir)
	if err != nil {
		return "", nil, err
	}
	p := path.Join(dir, base)
	fi, err := t.r.Lstat(p)
	return p, fi, err
}

// readFile resolves rel and reads it when it is a regular file of at most
// max bytes. A FIFO or device is never opened: the entry's type is checked
// first. The open neither follows a final link nor blocks, and the opened
// descriptor must be a regular file and the same file as the one checked,
// so a file swapped in between is refused, not read. The bytes count
// against the run's budget.
func (t *tree) readFile(rel string, max int64) (string, []byte, error) {
	p, data, _, err := t.readFileInfo(rel, max)
	return p, data, err
}

// readFileInfo is readFile and also returns what the opened descriptor
// says of the file (its fstat), the checked descriptor that the bytes were
// read from: its owner and mode are the file's at the moment of the read.
func (t *tree) readFileInfo(rel string, max int64) (string, []byte, fs.FileInfo, error) {
	if t.b.out() {
		return "", nil, nil, errBudget
	}
	p, err := t.resolve(rel)
	if err != nil {
		return "", nil, nil, err
	}
	// The name the file was reached by, for the waiver's rule that a file
	// reached by two names is never waived.
	t.reads.reached(t.key(rel), t.key(p))
	// Every read that gets as far as a file is logged with the hash of the
	// bytes it returned, or with none when it failed (see readLog).
	fail := func(fi fs.FileInfo, err error) (string, []byte, fs.FileInfo, error) {
		if !errors.Is(err, errBudget) && !errors.Is(err, fs.ErrNotExist) {
			t.reads.add(t.key(p), "", fi, &hitKey{KindUnreadable, describe(err)})
		}
		return p, nil, nil, err
	}
	lfi, err := t.r.Lstat(p)
	if err != nil {
		return fail(nil, err)
	}
	if !lfi.Mode().IsRegular() {
		return fail(nil, &fs.PathError{Op: "read", Path: show(p), Err: errNotRegular})
	}
	if testHookBeforeOpen != nil {
		testHookBeforeOpen(p)
	}
	f, err := t.r.OpenFile(p, os.O_RDONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW|syscall.O_NOCTTY, 0)
	if err != nil {
		return fail(nil, err)
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return fail(nil, err)
	}
	if !fi.Mode().IsRegular() {
		return fail(fi, &fs.PathError{Op: "read", Path: show(p), Err: errNotRegular})
	}
	if !os.SameFile(lfi, fi) {
		return fail(fi, &fs.PathError{Op: "read", Path: show(p), Err: errChanged})
	}
	data, err := io.ReadAll(io.LimitReader(f, max+1))
	if !t.b.read(int64(len(data))) {
		return p, nil, nil, errBudget
	}
	if err != nil {
		return fail(fi, err)
	}
	if int64(len(data)) > max {
		// The file is too large to parse. Its hash is of the whole of it,
		// read from the same descriptor, so that the owner can waive "HIT
		// unreadable <file> file too large" at the content he looked at.
		sum, ok := t.sumLarge(f, data)
		if !ok {
			return p, nil, nil, errBudget
		}
		t.reads.add(t.key(p), sum, fi, &hitKey{KindUnreadable, describe(errTooLarge)})
		return p, nil, nil, &fs.PathError{Op: "read", Path: show(p), Err: errTooLarge}
	}
	t.reads.add(t.key(p), sumOf(data), fi, nil)
	return p, data, fi, nil
}

// testHookBeforeOpen, set by a test only, runs between the type check and
// the open of readFile, where a file can be swapped.
var testHookBeforeOpen func(rel string)

// readlink reads the target of the link rel without following it.
func (t *tree) readlink(rel string) (string, error) {
	return t.r.Readlink(clean(rel))
}

// wentry is one entry a walk meets.
type wentry struct {
	rel   string      // its path from the root, spelled as the walk was asked for its folder (see join)
	name  string      // its name in its folder
	typ   fs.FileMode // its type bits: fs.ModeDir, fs.ModeSymlink, 0 for a regular file, ...
	depth int         // 1 for an entry of the folder the walk starts at
	dirfd int         // its folder's descriptor, open while the entry is visited
}

func (e *wentry) isDir() bool     { return e.typ == fs.ModeDir }
func (e *wentry) isLink() bool    { return e.typ == fs.ModeSymlink }
func (e *wentry) isRegular() bool { return e.typ == 0 }

// O_PATH opens an entry to stat it without opening the file itself, so
// that no device or FIFO is ever opened for a stat (Linux).
const oPath = 0x200000

// statAt stats the entry name of the folder dirfd without following it and
// returns its type and permission bits.
func statAt(dirfd int, name string) (fs.FileMode, error) {
	fd, err := syscall.Openat(dirfd, name, oPath|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0)
	if err != nil {
		return 0, err
	}
	defer syscall.Close(fd)
	var st syscall.Stat_t
	if err := syscall.Fstat(fd, &st); err != nil {
		return 0, err
	}
	m := fs.FileMode(st.Mode & 0o777)
	switch st.Mode & syscall.S_IFMT {
	case syscall.S_IFDIR:
		m |= fs.ModeDir
	case syscall.S_IFLNK:
		m |= fs.ModeSymlink
	case syscall.S_IFREG:
	case syscall.S_IFIFO:
		m |= fs.ModeNamedPipe
	case syscall.S_IFSOCK:
		m |= fs.ModeSocket
	case syscall.S_IFCHR:
		m |= fs.ModeDevice | fs.ModeCharDevice
	case syscall.S_IFBLK:
		m |= fs.ModeDevice
	default:
		m |= fs.ModeIrregular
	}
	return m, nil
}

// direntType is the file type of a linux_dirent64 d_type, or false for
// DT_UNKNOWN, which needs a stat.
func direntType(t byte) (fs.FileMode, bool) {
	switch t {
	case syscall.DT_DIR:
		return fs.ModeDir, true
	case syscall.DT_REG:
		return 0, true
	case syscall.DT_LNK:
		return fs.ModeSymlink, true
	case syscall.DT_FIFO:
		return fs.ModeNamedPipe, true
	case syscall.DT_SOCK:
		return fs.ModeSocket, true
	case syscall.DT_CHR:
		return fs.ModeDevice | fs.ModeCharDevice, true
	case syscall.DT_BLK:
		return fs.ModeDevice, true
	}
	return 0, false
}

// direntBuf is the size of one getdents read, and dirBatch the most entries
// of one folder held at a time. A folder of up to dirBatch entries is
// visited in name order; a larger one in batches, each in name order.
const (
	direntBuf = 32 << 10
	dirBatch  = 1024
)

// dent is a listed entry before it is visited; untyped says its type could
// not be found (it is then visited as an irregular entry and reported).
type dent struct {
	name    string
	typ     fs.FileMode
	untyped bool
}

// testHookDirent, set by a test only, can give an entry another d_type and
// make its stat fail with an error.
var testHookDirent func(name string) (byte, error)

// dirStream reads one open folder's entries in batches.
type dirStream struct {
	fd   int
	buf  []byte
	n    int
	off  int
	done bool
}

// next returns the folder's next batch, sorted by name, and the memory it
// holds (to release once the batch is visited); an empty batch at the end.
func (t *tree) next(d *dirStream) ([]dent, int64, error) {
	var batch []dent
	var held int64
	for len(batch) < dirBatch {
		if d.off >= d.n {
			if d.done {
				break
			}
			n, err := syscall.ReadDirent(d.fd, d.buf)
			if errors.Is(err, syscall.EINTR) {
				continue
			}
			if err != nil {
				return batch, held, err
			}
			if n <= 0 {
				d.done = true
				break
			}
			d.n, d.off = n, 0
		}
		const head = 19 // d_ino, d_off, d_reclen, d_type
		if d.n-d.off < head {
			return batch, held, errDirent
		}
		rec := d.buf[d.off:d.n]
		reclen := int(binary.NativeEndian.Uint16(rec[16:18]))
		if reclen < head || reclen > len(rec) {
			return batch, held, errDirent
		}
		d.off += reclen
		name := rec[head:reclen]
		if i := bytes.IndexByte(name, 0); i >= 0 {
			name = name[:i]
		}
		if len(name) == 0 || string(name) == "." || string(name) == ".." {
			continue
		}
		e := dent{name: string(name)}
		dtype, hookErr := rec[18], error(nil)
		if testHookDirent != nil {
			if t, err := testHookDirent(e.name); t != 0 || err != nil {
				dtype, hookErr = t, err
			}
		}
		typ, ok := direntType(dtype)
		if !ok {
			m, err := statAt(d.fd, e.name)
			if hookErr != nil {
				err = hookErr
			}
			if errors.Is(err, syscall.ENOENT) {
				continue // gone since it was listed
			}
			if err != nil {
				m, e.untyped = fs.ModeIrregular, true
			}
			typ = m.Type()
		}
		e.typ = typ
		n := int64(len(e.name)) + 48
		if !t.b.hold(n) {
			return batch, held, errBudget
		}
		held += n
		batch = append(batch, e)
	}
	slices.SortFunc(batch, func(a, b dent) int { return strings.Compare(a.name, b.name) })
	return batch, held, nil
}

// walk resolves start, opens the folder it names and calls visit for every
// entry, with its path from the root. When visit returns true for a folder,
// the walk goes into it, down to maxDepth levels (1: start's own entries
// only); a folder visit wants entered below that is not entered, and deep is
// true. Each folder is opened relative to its parent's descriptor without
// following a link, so a walk never follows a link and always ends. A
// folder that cannot be read is passed to fail, one that went away is not.
// The start's own error is returned (with the resolved start when there is
// one), not passed to fail. An entry's path is the start's spelling and its
// name (see join), never the resolved start's: a link on the way to the start
// stays in the path of every entry below it. Every entry counts against the
// budget; once it is spent the walk stops and returns errBudget.
func (t *tree) walk(start string, maxDepth int, visit func(e *wentry) bool, fail func(rel string, err error)) (p string, deep bool, err error) {
	if t.b.out() {
		return "", false, errBudget
	}
	p, err = t.resolve(start)
	if err != nil {
		return "", false, err
	}
	f, err := t.r.OpenFile(p, os.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return p, false, err
	}
	defer f.Close()
	w := walker{t: t, maxDepth: maxDepth, visit: visit, fail: fail}
	if err := w.dir(int(f.Fd()), start, 1); err != nil {
		return p, w.deep, err
	}
	return p, w.deep, nil
}

type walker struct {
	t        *tree
	maxDepth int
	visit    func(e *wentry) bool
	fail     func(rel string, err error)
	deep     bool
}

// dir visits the entries of the open folder fd, at path dir and depth.
// Only errBudget is returned; every other error goes to fail.
func (w *walker) dir(fd int, dir string, depth int) error {
	if !w.t.b.hold(direntBuf) {
		return errBudget
	}
	defer w.t.b.release(direntBuf)
	d := &dirStream{fd: fd, buf: make([]byte, direntBuf)}
	for {
		batch, held, err := w.t.next(d)
		if err != nil {
			w.t.b.release(held)
			if errors.Is(err, errBudget) {
				return err
			}
			w.fail(dir, &fs.PathError{Op: "readdir", Path: show(dir), Err: err})
			return nil
		}
		if len(batch) == 0 {
			return nil
		}
		err = w.batch(fd, dir, depth, batch)
		w.t.b.release(held)
		if err != nil {
			return err
		}
	}
}

func (w *walker) batch(fd int, dir string, depth int, batch []dent) error {
	for _, d := range batch {
		if !w.t.b.entry() {
			return errBudget
		}
		e := wentry{rel: join(dir, d.name), name: d.name, typ: d.typ, depth: depth, dirfd: fd}
		if d.untyped {
			w.fail(e.rel, &fs.PathError{Op: "stat", Path: show(e.rel), Err: errUntyped})
		}
		if !w.visit(&e) || !e.isDir() {
			continue
		}
		if depth >= w.maxDepth {
			w.deep = true
			continue
		}
		cfd, err := syscall.Openat(fd, d.name, os.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
		if errors.Is(err, syscall.EINTR) {
			cfd, err = syscall.Openat(fd, d.name, os.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
		}
		if err != nil {
			if !errors.Is(err, syscall.ENOENT) {
				w.fail(e.rel, &fs.PathError{Op: "open", Path: show(e.rel), Err: err})
			}
			continue
		}
		err = w.dir(cfd, e.rel, depth+1)
		syscall.Close(cfd)
		if err != nil {
			return err
		}
	}
	return nil
}

// describe is an error's kind without its path, for a person.
func describe(err error) string {
	var pe *fs.PathError
	if errors.As(err, &pe) {
		err = pe.Err
	}
	var le *os.LinkError
	if errors.As(err, &le) {
		err = le.Err
	}
	return fmt.Sprint(err)
}
