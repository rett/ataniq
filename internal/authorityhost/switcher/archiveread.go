package switcher

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
)

// archiveRead is what extractArchive read: the files it extracted, and
// the archive's size and SHA-256, the digest a stage prints for it.
type archiveRead struct {
	files int
	bytes int64
	sum   string
}

// countingHash hashes and counts the bytes written to it.
type countingHash struct {
	h hash.Hash
	n int64
}

func newCountingHash() *countingHash { return &countingHash{h: sha256.New()} }

func (c *countingHash) Write(p []byte) (int, error) {
	c.h.Write(p)
	c.n += int64(len(p))
	return len(p), nil
}

func (c *countingHash) sum() string { return hex.EncodeToString(c.h.Sum(nil)) }

// openArchive opens the release archive from, a regular file that the
// caller saw with Lstat (as seen), without following a link, without
// blocking and without becoming its terminal; what it opened must be that
// very regular file.
func openArchive(from string, seen fs.FileInfo) (*os.File, error) {
	if incomingHook != nil {
		incomingHook(from)
	}
	f, err := os.OpenFile(from, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK|syscall.O_NOCTTY, 0)
	if err != nil {
		if errors.Is(err, syscall.ELOOP) {
			return nil, failf(CodeReleaseNotFolder, "archive %s is a symbolic link", q(from))
		}
		return nil, failf(CodeReadFailed, "archive %s cannot be opened: %s", q(from), q(err.Error()))
	}
	opened, err := f.Stat()
	switch {
	case err != nil:
		f.Close()
		return nil, failf(CodeReadFailed, "archive %s: %s", q(from), q(err.Error()))
	case !opened.Mode().IsRegular() || !os.SameFile(seen, opened):
		f.Close()
		return nil, failf(CodeFileChanged, "archive %s changed while it was opened", q(from))
	}
	return f, nil
}

// archiveApart refuses an archive from that lies beneath the folder
// relPath, opened as relRoot (releases/, or the stage folder): by the
// real path of its folder, every symbolic link resolved, and by the
// folders from there up to the root (device and inode, which a bind mount
// keeps). A path that cannot be resolved is refused too.
func archiveApart(from, relPath string, relRoot *os.Root) error {
	overlap := func() error {
		return failf(CodeIncomingOverlaps, "archive %s lies beneath %s; copy it to a folder outside it", q(from), q(relPath))
	}
	unreadable := func(err error) error {
		return failf(CodeIncomingOverlaps, "archive %s cannot be told apart from %s: %s", q(from), q(relPath), q(err.Error()))
	}
	dirReal, err := filepath.EvalSymlinks(filepath.Dir(from))
	if err != nil {
		return unreadable(err)
	}
	relReal, err := filepath.EvalSymlinks(relPath)
	if err != nil {
		return unreadable(err)
	}
	if within(dirReal, relReal) {
		return overlap()
	}
	relInfo, err := relRoot.Stat(".")
	if err != nil {
		return unreadable(err)
	}
	for p := dirReal; ; p = filepath.Dir(p) {
		info, err := os.Stat(p)
		if err != nil {
			return unreadable(err)
		}
		if os.SameFile(info, relInfo) {
			return overlap()
		}
		if p == filepath.Dir(p) {
			return nil
		}
	}
}

// extractArchive reads the release archive in, in the canonical form
// ArchiveWriter writes, and extracts it into the folder dst, a stage's own
// new folder, with the import's rules for new files (createFresh and
// finishFresh: new inodes, folders 0700 until sealed, files 0755 below
// bin/ and 0644 otherwise, root's when the switch runs as root).
//
// Each header must be, byte for byte, the canonical header of its path,
// type and size (archiveHeader): the USTAR magic and version, the modes of
// the builder, owner 0 without names, time 0, no link name, no device, the
// path split as the writer splits it, and its checksum; a type other than
// a folder or a regular file (a link, a device, a FIFO, a PAX or GNU
// record) is refused before that. The paths must follow the writer's
// rules (archiveOrder: valid, sorted, no path twice, a folder before what
// it holds), each file's padding must be zero bytes, and the archive must
// end with two zero blocks and nothing after them. Every entry counts
// against the switch's entry limit and every file against its size limits
// before it is written, and the bytes written are charged as the import
// charges them; the reading counts against the time budget. No folder but
// bin, etc and share may be empty.
//
// What was parsed is written again by ArchiveWriter, and the result must
// have the archive's own length and SHA-256: that SHA-256 is the archive's
// digest. Any refusal leaves what was extracted for the caller to remove.
func (s *Switcher) extractArchive(in io.Reader, dst *os.Root) (archiveRead, error) {
	invalid := func(format string, args ...any) error {
		return failf(CodeArchiveInvalid, format, args...)
	}
	read := newCountingHash()
	r := io.TeeReader(budgetReader{in, s.budget}, read)
	again := newCountingHash()
	re := NewArchiveWriter(again)
	t := tally{b: s.budget}
	out := archiveRead{}
	var blk [blockSize]byte
	readBlock := func(what string) error {
		if _, err := io.ReadFull(r, blk[:]); err != nil {
			if code, _ := codeOf(err); code == CodeTimeBudget {
				return err
			}
			if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
				return invalid("the archive ends inside %s", what)
			}
			return failf(CodeReadFailed, "the archive: %s", q(err.Error()))
		}
		return nil
	}
	for entry := 1; ; entry++ {
		if err := readBlock(fmt.Sprintf("the header of entry %d, before its two zero blocks", entry)); err != nil {
			return out, err
		}
		if zeroBlock(blk[:]) {
			if err := readBlock("its second zero block"); err != nil {
				return out, err
			}
			if !zeroBlock(blk[:]) {
				return out, invalid("a zero block is not followed by a second one: the archive ends with two zero blocks")
			}
			var one [1]byte
			_, err := io.ReadFull(r, one[:])
			if err == nil {
				return out, invalid("bytes follow the two zero blocks that end the archive")
			}
			if !errors.Is(err, io.EOF) {
				if code, _ := codeOf(err); code == CodeTimeBudget {
					return out, err
				}
				return out, failf(CodeReadFailed, "the archive: %s", q(err.Error()))
			}
			break
		}
		p, folder, size, err := parseHeader(&blk, entry)
		if err != nil {
			return out, err
		}
		// The path rules and the order, as the writer holds them; the
		// writer also writes the canonical header to again.
		if folder {
			err = re.Folder(p)
		} else {
			err = re.File(p, size)
		}
		if err != nil {
			return out, err
		}
		want, err := archiveHeader(p, folder, size)
		if err != nil {
			return out, err
		}
		if !bytes.Equal(want[:], blk[:]) {
			return out, invalid("the header of %s is not the canonical one (at byte %d of the header): the type, mode, owner, time, names, magic, split or checksum is not what ah-release build writes", q(p), firstDiff(want[:], blk[:]))
		}
		if err := t.entry(p, 0); err != nil {
			return out, err
		}
		if folder {
			if err := dst.Mkdir(p, 0o700); err != nil {
				return out, err
			}
			continue
		}
		if size > s.budget.lim.FileBytes {
			return out, failf(CodeFileTooLarge, "%s is larger than %d bytes", q(p), s.budget.lim.FileBytes)
		}
		if err := s.extractFile(r, dst, p, size, &t, re); err != nil {
			return out, err
		}
		out.files++
		if pad := (blockSize - size%blockSize) % blockSize; pad > 0 {
			if _, err := io.ReadFull(r, blk[:pad]); err != nil {
				return out, invalid("the archive ends inside the padding of %s", q(p))
			}
			if !zeroBlock(blk[:pad]) {
				return out, invalid("the padding of %s is not zero bytes", q(p))
			}
		}
	}
	if err := re.Close(); err != nil {
		return out, err
	}
	out.bytes, out.sum = read.n, read.sum()
	if again.n != read.n || again.sum() != out.sum {
		return out, invalid("written again, the archive is %d bytes of sha256 %s, not its own %d bytes of sha256 %s", again.n, again.sum(), read.n, out.sum)
	}
	return out, nil
}

// extractFile writes size bytes of r, the content of the file p of the
// archive, to the new file p of dst, charging them to t, and to re, the
// archive written again.
func (s *Switcher) extractFile(r io.Reader, dst *os.Root, p string, size int64, t *tally, re *ArchiveWriter) error {
	out, err := createFresh(dst, p)
	if err != nil {
		return err
	}
	defer out.Close()
	n, err := io.Copy(io.MultiWriter(chargedWriter{out, t}, re), io.LimitReader(r, size))
	if err != nil {
		switch code, _ := codeOf(err); code {
		case CodeTimeBudget, CodeTooLarge:
			return err
		}
		return failf(CodeReadFailed, "%s: %s", q(p), q(err.Error()))
	}
	if n != size {
		return failf(CodeArchiveInvalid, "the archive ends inside the content of %s", q(p))
	}
	return finishFresh(out, ExecutablePath(p))
}

// parseHeader reads from the header blk of entry what the canonical
// header is made from: the path (the prefix field, a slash and the name
// field, or the name field alone, each up to its first zero byte), the
// type (a folder or a regular file; anything else is refused) and the
// size (eleven octal digits and a zero byte).
func parseHeader(blk *[blockSize]byte, entry int) (string, bool, int64, error) {
	name, prefix := cString(blk[0:100]), cString(blk[345:500])
	p := name
	if prefix != "" {
		p = prefix + "/" + name
	}
	var folder bool
	switch typ := blk[156]; typ {
	case typeFile:
	case typeFolder:
		folder = true
	default:
		return "", false, 0, failf(CodeBadEntry, "entry %d of the archive, %s, is of type %s: a release holds only folders and regular files (no link, device, FIFO, PAX or GNU record)", entry, q(p), q(string(rune(typ))))
	}
	field := blk[124:136]
	var size int64
	for _, c := range field[:11] {
		if c < '0' || c > '7' {
			return "", false, 0, failf(CodeArchiveInvalid, "the size of entry %d of the archive, %s, is not eleven octal digits", entry, q(p))
		}
		size = size<<3 | int64(c-'0')
	}
	if field[11] != 0 {
		return "", false, 0, failf(CodeArchiveInvalid, "the size of entry %d of the archive, %s, is not ended by a zero byte", entry, q(p))
	}
	return p, folder, size, nil
}

// cString is the bytes of b up to its first zero byte.
func cString(b []byte) string {
	if i := bytes.IndexByte(b, 0); i >= 0 {
		b = b[:i]
	}
	return string(b)
}

// zeroBlock reports whether b is all zero bytes.
func zeroBlock(b []byte) bool {
	for _, c := range b {
		if c != 0 {
			return false
		}
	}
	return true
}

// firstDiff is the offset of the first byte where a and b differ.
func firstDiff(a, b []byte) int {
	for i := range a {
		if i >= len(b) || a[i] != b[i] {
			return i
		}
	}
	return len(a)
}
