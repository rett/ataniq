package switcher

import (
	"errors"
	"io"
	"strconv"
	"strings"
)

// The release archive: the one file that carries a release from the host
// that builds it to the authority host, <id>.tar beside the release folder
// ah-release build makes. Its form is canonical, so that two builders of
// the same inputs write the same bytes and one SHA-256 covers the content,
// the modes and the folders of the release:
//
//   - uncompressed USTAR: 512-byte headers with the magic "ustar\0" and the
//     version "00", each file's content padded with zero bytes to a whole
//     block, and two zero blocks at the end, nothing after them;
//   - a path is named relative to the release folder, without "./" and
//     without a trailing slash, in the header's name field when it fits
//     its 100 bytes, otherwise split at the last slash that leaves at most
//     155 bytes before it (the prefix field) and at most 100 after it;
//   - entries sorted by the bytes of their paths, every folder an entry of
//     its own before what it holds (so a parent always comes first), and
//     no path twice;
//   - folders (type '5', size 0) and regular files (type '0') only: no
//     link, device, FIFO, PAX or GNU record and no extended attribute;
//   - folders mode 0755, files below bin/ 0755, every other file 0644;
//     uid and gid 0, empty user and group names, mtime 0, device numbers
//     0, the empty link name; each number written in octal, zero-padded
//     to its field and ended by a NUL, the checksum in six digits, a NUL
//     and a space;
//   - every path valid by ValidPath, a folder at most MaxDepth names deep
//     and a file one more, and no empty folder but bin, etc and share.
//
// ArchiveWriter writes that form; the stage reads it back and refuses
// anything else.

// ArchiveSuffix ends the name of a release archive, <id>.tar.
const ArchiveSuffix = ".tar"

// blockSize is the size of a USTAR block.
const blockSize = 512

// The USTAR header's fields that a path is named in.
const (
	ustarName   = 100
	ustarPrefix = 155
)

// The modes of the canonical archive.
const (
	archiveDirMode  = 0o755
	archiveExecMode = 0o755
	archiveFileMode = 0o644
)

// The type flags of the canonical archive.
const (
	typeFile   = '0'
	typeFolder = '5'
)

// EmptyFolderAllowed reports whether the folder p of a release may be
// empty: only bin, etc and share, the folders every release has.
func EmptyFolderAllowed(p string) bool {
	return p == "bin" || p == "etc" || p == "share"
}

// ExecutablePath reports whether a file at the path p of a release is
// executable: those below bin/, and no other.
func ExecutablePath(p string) bool { return strings.HasPrefix(p, "bin/") }

// ustarSplit splits the path p into the prefix and name fields of a USTAR
// header: the whole path in name when it fits, otherwise at the last slash
// within the first ustarPrefix+1 bytes, which must leave a name of 1 to
// ustarName bytes (Go's archive/tar splits a path the same way).
func ustarSplit(p string) (prefix, name string, ok bool) {
	if len(p) <= ustarName {
		return "", p, true
	}
	n := len(p)
	if n > ustarPrefix+1 {
		n = ustarPrefix + 1
	}
	i := strings.LastIndex(p[:n], "/")
	if i <= 0 || len(p)-i-1 > ustarName || len(p)-i-1 == 0 {
		return "", "", false
	}
	return p[:i], p[i+1:], true
}

// putOctal writes v into the field f in octal, zero-padded to all but the
// field's last byte, which is NUL; false when v does not fit.
func putOctal(f []byte, v int64) bool {
	s := strconv.FormatInt(v, 8)
	if v < 0 || len(s) > len(f)-1 {
		return false
	}
	copy(f, strings.Repeat("0", len(f)-1-len(s))+s)
	f[len(f)-1] = 0
	return true
}

// archiveHeader is the canonical header of the entry p: a folder, or a
// file of size bytes. p must be a valid path (see archivePathError).
func archiveHeader(p string, folder bool, size int64) ([blockSize]byte, error) {
	var h [blockSize]byte
	prefix, name, ok := ustarSplit(p)
	if !ok {
		return h, failf(CodeBadName, "%s does not fit a USTAR header", q(p))
	}
	mode, typ := int64(archiveFileMode), byte(typeFile)
	switch {
	case folder:
		mode, typ, size = archiveDirMode, typeFolder, 0
	case ExecutablePath(p):
		mode = archiveExecMode
	}
	copy(h[0:100], name)
	ok = putOctal(h[100:108], mode) &&
		putOctal(h[108:116], 0) && // uid
		putOctal(h[116:124], 0) && // gid
		putOctal(h[124:136], size) &&
		putOctal(h[136:148], 0) && // mtime
		putOctal(h[329:337], 0) && // devmajor
		putOctal(h[337:345], 0) // devminor
	if !ok {
		return h, failf(CodeFileTooLarge, "%s is too large for a USTAR header", q(p))
	}
	h[156] = typ
	copy(h[257:263], "ustar\x00")
	copy(h[263:265], "00")
	copy(h[345:500], prefix)
	// The checksum is the sum of the header's bytes with its own field
	// read as spaces, in six octal digits, a NUL and a space.
	copy(h[148:156], "        ")
	sum := int64(0)
	for _, b := range h {
		sum += int64(b)
	}
	putOctal(h[148:155], sum)
	h[155] = ' '
	return h, nil
}

// archiveOrder holds what the order rules of the canonical archive need
// to know of the entries so far: the last path, the folders, and which of
// them hold an entry.
type archiveOrder struct {
	last    string
	n       int
	folders map[string]bool // a folder, and whether it holds an entry
}

// add checks the entry p, a folder or a file, against the entries before
// it: a valid path, deep at most MaxDepth names for a folder and one more
// for a file, after the last path by its bytes, and inside a folder that
// came before it.
func (o *archiveOrder) add(p string, folder bool) error {
	if !ValidPath(p) {
		return failf(CodeBadName, "an entry's path is not letters, digits and ._@+- names of 1 to %d bytes, %d bytes in all, that fit a USTAR header", MaxName, MaxPath)
	}
	if !WithinDepth(p, folder) {
		return failf(CodeBadName, "%s is nested more than %d folders deep", q(p), MaxDepth)
	}
	if o.n > 0 && p <= o.last {
		if p == o.last {
			return failf(CodeArchiveInvalid, "%s is in the archive twice", q(p))
		}
		return failf(CodeArchiveInvalid, "%s comes after %s: the entries are not sorted by path", q(p), q(o.last))
	}
	if o.folders == nil {
		o.folders = map[string]bool{}
	}
	if i := strings.LastIndex(p, "/"); i >= 0 {
		parent := p[:i]
		if _, ok := o.folders[parent]; !ok {
			return failf(CodeArchiveInvalid, "%s comes before its folder %s, or its folder is not an entry", q(p), q(parent))
		}
		o.folders[parent] = true
	}
	if folder {
		o.folders[p] = false
	}
	o.last = p
	o.n++
	return nil
}

// finish refuses an empty folder other than bin, etc and share.
func (o *archiveOrder) finish() error {
	return emptyFolders(o.folders)
}

// emptyFolders refuses, by the first path in byte order, a folder of
// folders that holds no entry, other than bin, etc and share.
func emptyFolders(folders map[string]bool) error {
	first := ""
	for p, filled := range folders {
		if !filled && !EmptyFolderAllowed(p) && (first == "" || p < first) {
			first = p
		}
	}
	if first != "" {
		return failf(CodeEmptyFolder, "the folder %s is empty: a release holds no empty folder but bin, etc and share", q(first))
	}
	return nil
}

// ArchiveWriter writes a release archive in the canonical form: the caller
// adds the folders and files in byte order of their paths, the content of
// each file right after it, and closes the writer, which writes the end.
// Any entry the form does not allow is an error, and the writer then
// writes nothing more.
type ArchiveWriter struct {
	w     io.Writer
	order archiveOrder
	left  int64 // bytes of the current file still to come
	pad   int64 // the zero bytes that end its last block
	err   error
}

// NewArchiveWriter writes a release archive to w.
func NewArchiveWriter(w io.Writer) *ArchiveWriter { return &ArchiveWriter{w: w} }

// Folder adds the folder p.
func (a *ArchiveWriter) Folder(p string) error { return a.entry(p, true, 0) }

// File adds the file p of size bytes; its content follows with Write.
func (a *ArchiveWriter) File(p string, size int64) error { return a.entry(p, false, size) }

func (a *ArchiveWriter) entry(p string, folder bool, size int64) error {
	if a.err != nil {
		return a.err
	}
	if err := a.endFile(); err != nil {
		return a.fail(err)
	}
	if err := a.order.add(p, folder); err != nil {
		return a.fail(err)
	}
	h, err := archiveHeader(p, folder, size)
	if err != nil {
		return a.fail(err)
	}
	if _, err := a.w.Write(h[:]); err != nil {
		return a.fail(err)
	}
	if !folder {
		a.left, a.pad = size, (blockSize-size%blockSize)%blockSize
	}
	return nil
}

// Write writes content of the current file, no more than its size.
func (a *ArchiveWriter) Write(b []byte) (int, error) {
	if a.err != nil {
		return 0, a.err
	}
	if int64(len(b)) > a.left {
		return 0, a.fail(errors.New("more content than the file's size"))
	}
	n, err := a.w.Write(b)
	a.left -= int64(n)
	if err != nil {
		return n, a.fail(err)
	}
	return n, nil
}

// endFile ends the current file: all its content written, then its
// padding.
func (a *ArchiveWriter) endFile() error {
	if a.left != 0 {
		return errors.New("less content than the file's size")
	}
	if a.pad > 0 {
		var zero [blockSize]byte
		if _, err := a.w.Write(zero[:a.pad]); err != nil {
			return err
		}
		a.pad = 0
	}
	return nil
}

// Close ends the archive: the last file's padding and the two zero
// blocks. It refuses an empty folder other than bin, etc and share.
func (a *ArchiveWriter) Close() error {
	if a.err != nil {
		return a.err
	}
	if err := a.endFile(); err != nil {
		return a.fail(err)
	}
	if err := a.order.finish(); err != nil {
		return a.fail(err)
	}
	if _, err := a.w.Write(make([]byte, 2*blockSize)); err != nil {
		return a.fail(err)
	}
	a.err = errors.New("the archive is closed")
	return nil
}

func (a *ArchiveWriter) fail(err error) error {
	a.err = err
	return err
}
