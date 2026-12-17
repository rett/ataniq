package delivery

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"path"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"

	lp "ataniq/internal/launchpolicy"
	"ataniq/internal/leadsandbox/assert"
)

// Only mount metadata is replaceable in tests. All opens, permission
// checks, reads, directory listings and inode comparisons are real.
type mountView interface {
	table() ([]assert.Mount, error)
	mount(fd int, dest string) (mount, error)
}

type mount struct {
	id               uint64
	readOnly, noExec bool
}

type kernel struct{}

func (kernel) table() ([]assert.Mount, error) {
	return (assert.HostSystem{MountInfoPath: "/proc/thread-self/mountinfo"}).Mounts()
}

func (kernel) mount(fd int, _ string) (mount, error) {
	var x unix.Statx_t
	var fs unix.Statfs_t
	if unix.Statx(fd, "", unix.AT_EMPTY_PATH, unix.STATX_MNT_ID, &x) != nil ||
		x.Mask&unix.STATX_MNT_ID == 0 || x.Mnt_id == 0 || unix.Fstatfs(fd, &fs) != nil {
		return mount{}, ErrDelivery
	}
	return mount{x.Mnt_id, fs.Flags&unix.ST_RDONLY != 0, fs.Flags&unix.ST_NOEXEC != 0}, nil
}

type object struct{ dev, ino uint64 }
type snapshot struct {
	stat unix.Stat_t
	mount
}

type walk struct {
	root    int
	view    mountView
	labels  map[string]lp.Measurement
	implied map[string]bool
	seen    map[object]bool
	saved   map[string]snapshot
	rows    []lp.Measurement
	result  Evidence
}

func newWalk(root int, view mountView, rows []lp.Measurement) *walk {
	w := &walk{
		root: root, view: view,
		labels: make(map[string]lp.Measurement), implied: make(map[string]bool),
		seen: make(map[object]bool), saved: make(map[string]snapshot),
	}
	for _, row := range rows {
		w.labels[row.Dest] = row
		for p := path.Dir(row.Dest); p != "/" && !w.implied[p]; p = path.Dir(p) {
			w.implied[p] = true
		}
	}
	return w
}

func (w *walk) snapshot(fd int, dest string) (snapshot, error) {
	var s snapshot
	if unix.Fstat(fd, &s.stat) != nil {
		return snapshot{}, ErrDelivery
	}
	s.stat.Atim = unix.Timespec{} // Reading can update access time.
	var err error
	s.mount, err = w.view.mount(fd, dest)
	return s, err
}

// The first lookup may cross mounts to the exact inside destination.
// Every lookup below that handle stays on its mount. O_PATH keeps even
// a raced-in device from running its open method.
func pin(parent int, name string, child bool) (int, error) {
	how := unix.OpenHow{
		Flags:   unix.O_PATH | unix.O_CLOEXEC,
		Resolve: unix.RESOLVE_BENEATH | unix.RESOLVE_NO_SYMLINKS | unix.RESOLVE_NO_MAGICLINKS,
	}
	if child {
		how.Resolve |= unix.RESOLVE_NO_XDEV
	}
	return unix.Openat2(parent, name, &how)
}

func absent(root int, optional map[string]bool) bool {
	for p, selected := range optional {
		if selected {
			continue
		}
		fd, err := pin(root, p[1:], false)
		if err == nil {
			unix.Close(fd)
		}
		if err != unix.ENOENT {
			return false
		}
	}
	return true
}

func (w *walk) stable() bool {
	// Re-resolve from the namespace root to catch a renamed ancestor or
	// replacement, including one made after a file was read and closed.
	for dest, before := range w.saved {
		fd, err := pin(w.root, dest[1:], false)
		if err != nil {
			return false
		}
		after, err := w.snapshot(fd, dest)
		unix.Close(fd)
		if err != nil || before != after {
			return false
		}
	}
	return true
}

func (w *walk) visit(parent int, name, dest string, m assert.Mount) error {
	if _, duplicate := w.saved[dest]; duplicate || len(w.saved) >= MaxEntries || !validPath(dest) {
		return ErrDelivery
	}
	child := dest != m.Point
	fd, err := pin(parent, name, child)
	if err != nil {
		return ErrDelivery
	}
	defer unix.Close(fd)
	before, err := w.snapshot(fd, dest)
	if err != nil || before.id != uint64(m.ID) || before.readOnly != m.ReadOnly() {
		return ErrDelivery
	}
	st := before.stat
	key := object{uint64(st.Dev), st.Ino}
	if w.seen[key] {
		return ErrDelivery
	}
	w.seen[key] = true
	w.saved[dest] = before

	label, listed := w.labels[dest]
	dir := st.Mode&unix.S_IFMT == unix.S_IFDIR
	if !child && !listed {
		// inventory and VerifyBindDelivery established this is a store.
		if !dir || before.readOnly || unix.Faccessat2(fd, "", unix.W_OK|unix.X_OK, unix.AT_EMPTY_PATH|unix.AT_EACCESS) != nil {
			return ErrDelivery
		}
		w.result.Stores++
		return nil
	}
	// Do not descend into an unexpected directory, even where a regular
	// file was expected. Only implied parents may lack their own row.
	if !before.readOnly || (listed && dir != (label.Kind == "folder")) ||
		(!listed && (!dir || !w.implied[dest])) {
		return ErrDelivery
	}
	if !dir && (st.Mode&unix.S_IFMT != unix.S_IFREG || st.Nlink != 1) {
		return ErrDelivery
	}
	if label.Role == "helper-binary" && (before.noExec || strings.Contains(","+m.Options+",", ",noexec,") ||
		st.Mode&0111 == 0 || unix.Faccessat2(fd, "", unix.X_OK, unix.AT_EMPTY_PATH|unix.AT_EACCESS) != nil) {
		return ErrDelivery
	}

	// Reopen only the pinned regular file or directory via the kernel's
	// descriptor link. Never reopen a caller-supplied name for data access.
	data, err := unix.Open("/proc/thread-self/fd/"+strconv.Itoa(fd), unix.O_RDONLY|unix.O_NONBLOCK|unix.O_NOCTTY|unix.O_CLOEXEC, 0)
	if err != nil {
		return ErrDelivery
	}
	f := os.NewFile(uintptr(data), "artifact")
	defer f.Close()
	if opened, err := w.snapshot(data, dest); err != nil || opened != before {
		return ErrDelivery
	}
	// Only semantic labels come from the pin. The descriptor and the
	// directory walk determine the path, type, protection and digest.
	row := lp.Measurement{Dest: dest, ReadOnly: before.readOnly, BindRole: label.BindRole, Role: label.Role}
	if dir {
		start := len(w.rows)
		if err := w.folder(f, dest, m); err != nil {
			return err
		}
		if !child {
			row.Kind = "folder"
			row.SHA256 = lp.FolderDigest(dest, w.rows[start:])
			w.result.Folders++
		}
	} else {
		row.Kind = "file"
		row.SHA256, err = w.digest(f, st.Size)
		if err != nil {
			return err
		}
	}
	if after, err := w.snapshot(data, dest); err != nil || after != before {
		return ErrDelivery
	}
	if listed {
		w.rows = append(w.rows, row)
	}
	return nil
}

func (w *walk) digest(f *os.File, size int64) (string, error) {
	if size < 0 || size > MaxFileBytes || size > MaxTotalBytes-w.result.Bytes {
		return "", ErrDelivery
	}
	h := sha256.New()
	n, err := io.Copy(h, io.LimitReader(f, size+1))
	if err != nil || n != size {
		return "", ErrDelivery
	}
	w.result.Files++
	w.result.Bytes += n
	return hex.EncodeToString(h.Sum(nil)), nil
}

func (w *walk) folder(f *os.File, dest string, m assert.Mount) error {
	for {
		names, err := f.Readdirnames(64)
		if err == io.EOF {
			return nil
		}
		if err != nil || len(names) == 0 {
			return ErrDelivery
		}
		for _, name := range names {
			if name == "" || name == "." || name == ".." || strings.Contains(name, "/") {
				return ErrDelivery
			}
			if err := w.visit(int(f.Fd()), name, dest+"/"+name, m); err != nil {
				return err
			}
		}
	}
}
