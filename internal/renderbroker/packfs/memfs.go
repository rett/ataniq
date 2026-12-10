package packfs

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"slices"
	"strings"
	"time"
)

// The refusal codes. The section 2.4 codes come from rbpack.BuildManifest
// too (PATH_INVALID, PATH_TOO_DEEP, FILE_DIRECTORY_CLASH, DUPLICATE_PATH,
// EMPTY_PACK); the rest are this package's.
const (
	CodeRootInvalid   = "ROOT_INVALID"
	CodeLink          = "LINK"
	CodeSpecialFile   = "SPECIAL_FILE"
	CodeCaseCollision = "CASE_COLLISION"
	CodePathTooDeep   = "PATH_TOO_DEEP"
	// CodeMode is an entry with a group or world write bit or a setuid,
	// setgid or sticky bit.
	CodeMode = "MODE"
	// CodeOwner is the packs folder, a pack root or an entry that another
	// uid than root (the walk's Options.Owner) owns.
	CodeOwner = "OWNER"
	// CodeHardLink is a regular file with more than one link: its bytes can
	// be changed through a name outside the walk.
	CodeHardLink = "HARD_LINK"
	// CodeChanged is an entry whose open handle does not match its listing.
	CodeChanged = "CHANGED"
	// CodeOutsideRoot is an entry on another device than its root.
	CodeOutsideRoot = "OUTSIDE_ROOT"
	// CodeTooLarge is a file, or a pack, over the size or entry limits.
	CodeTooLarge = "TOO_LARGE"
	// CodeUnreadable is an entry the walk cannot open or read.
	CodeUnreadable = "UNREADABLE"
	// CodeNotADirectory is a root, or an entry of the packs folder, that
	// is not a directory.
	CodeNotADirectory = "NOT_A_DIRECTORY"
	// CodeDuplicatePack is a pack whose digest another pack of the folder
	// has.
	CodeDuplicatePack = "DUPLICATE_PACK"
)

// Error is a refused walk: its Code, and the Path of the entry relative to
// the root ("." for the root itself, the spelling given for a root
// component).
type Error struct {
	Code string
	Path string
	Err  error
}

func (e *Error) Error() string {
	if e.Err != nil {
		return fmt.Sprintf("packfs: %s at %q: %v", e.Code, e.Path, e.Err)
	}
	return fmt.Sprintf("packfs: %s at %q", e.Code, e.Path)
}

func (e *Error) Unwrap() error { return e.Err }

// CodeOf answers the refusal code of err, or "" when err is not a refusal.
func CodeOf(err error) string {
	var e *Error
	if errors.As(err, &e) {
		return e.Code
	}
	return ""
}

func refuse(code, p string, err error) error { return &Error{Code: code, Path: p, Err: err} }

// FS is a pack in memory: an immutable fs.FS of its directories and regular
// files with their permission bits. It also implements fs.ReadDirFS,
// fs.ReadFileFS and fs.StatFS. Modification times are zero.
type FS struct {
	nodes map[string]*node
}

type node struct {
	name    string
	mode    fs.FileMode
	data    []byte
	entries []fs.DirEntry // a directory's, sorted by name
}

var (
	_ fs.ReadDirFS  = (*FS)(nil)
	_ fs.ReadFileFS = (*FS)(nil)
	_ fs.StatFS     = (*FS)(nil)
)

// newFS makes an FS with an empty root directory of mode perm.
func newFS(perm fs.FileMode) *FS {
	return &FS{nodes: map[string]*node{".": {name: ".", mode: fs.ModeDir | perm}}}
}

// add puts a directory (data nil and dir set) or a file under its parent,
// which must already be in the FS.
func (f *FS) add(name string, dir bool, perm fs.FileMode, data []byte) {
	n := &node{name: path.Base(name), mode: perm, data: data}
	if dir {
		n.mode |= fs.ModeDir
	}
	f.nodes[name] = n
	parent := f.nodes[path.Dir(name)]
	parent.entries = append(parent.entries, info{n})
}

// seal sorts every directory's entries.
func (f *FS) seal() {
	for _, n := range f.nodes {
		slices.SortFunc(n.entries, func(a, b fs.DirEntry) int { return strings.Compare(a.Name(), b.Name()) })
	}
}

func (f *FS) lookup(op, name string) (*node, error) {
	if !fs.ValidPath(name) {
		return nil, &fs.PathError{Op: op, Path: name, Err: fs.ErrInvalid}
	}
	n, ok := f.nodes[name]
	if !ok {
		return nil, &fs.PathError{Op: op, Path: name, Err: fs.ErrNotExist}
	}
	return n, nil
}

// Open opens the named file or directory.
func (f *FS) Open(name string) (fs.File, error) {
	n, err := f.lookup("open", name)
	if err != nil {
		return nil, err
	}
	if n.mode.IsDir() {
		return &openDir{n: n}, nil
	}
	return &openFile{n: n, r: bytes.NewReader(n.data)}, nil
}

// ReadFile answers a copy of the named file's bytes.
func (f *FS) ReadFile(name string) ([]byte, error) {
	n, err := f.lookup("readfile", name)
	if err != nil {
		return nil, err
	}
	if n.mode.IsDir() {
		return nil, &fs.PathError{Op: "readfile", Path: name, Err: errors.New("is a directory")}
	}
	return bytes.Clone(n.data), nil
}

// ReadDir answers the named directory's entries, sorted by name.
func (f *FS) ReadDir(name string) ([]fs.DirEntry, error) {
	n, err := f.lookup("readdir", name)
	if err != nil {
		return nil, err
	}
	if !n.mode.IsDir() {
		return nil, &fs.PathError{Op: "readdir", Path: name, Err: errors.New("not a directory")}
	}
	return slices.Clone(n.entries), nil
}

// Stat answers the named entry's status.
func (f *FS) Stat(name string) (fs.FileInfo, error) {
	n, err := f.lookup("stat", name)
	if err != nil {
		return nil, err
	}
	return info{n}, nil
}

// info is both the fs.FileInfo and the fs.DirEntry of a node.
type info struct{ n *node }

func (i info) Name() string               { return i.n.name }
func (i info) Size() int64                { return int64(len(i.n.data)) }
func (i info) Mode() fs.FileMode          { return i.n.mode }
func (i info) ModTime() time.Time         { return time.Time{} }
func (i info) IsDir() bool                { return i.n.mode.IsDir() }
func (i info) Sys() any                   { return nil }
func (i info) Type() fs.FileMode          { return i.n.mode.Type() }
func (i info) Info() (fs.FileInfo, error) { return i, nil }
func (i info) String() string             { return fs.FormatFileInfo(i) }

type openFile struct {
	n *node
	r *bytes.Reader
}

func (o *openFile) Stat() (fs.FileInfo, error) { return info{o.n}, nil }
func (o *openFile) Read(b []byte) (int, error) { return o.r.Read(b) }
func (o *openFile) Close() error               { return nil }

type openDir struct {
	n      *node
	offset int
}

func (o *openDir) Stat() (fs.FileInfo, error) { return info{o.n}, nil }
func (o *openDir) Close() error               { return nil }
func (o *openDir) Read([]byte) (int, error) {
	return 0, &fs.PathError{Op: "read", Path: o.n.name, Err: errors.New("is a directory")}
}

func (o *openDir) ReadDir(count int) ([]fs.DirEntry, error) {
	rest := o.n.entries[o.offset:]
	if count <= 0 {
		o.offset = len(o.n.entries)
		return slices.Clone(rest), nil
	}
	if len(rest) == 0 {
		return nil, io.EOF
	}
	rest = rest[:min(count, len(rest))]
	o.offset += len(rest)
	return slices.Clone(rest), nil
}
