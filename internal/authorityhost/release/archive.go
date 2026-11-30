package release

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"os"
	"syscall"

	"ataniq/internal/authorityhost/switcher"
)

// countingWriter counts the bytes written through it.
type countingWriter struct {
	w io.Writer
	n int64
}

func (c *countingWriter) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	c.n += int64(n)
	return n, err
}

// writeArchive writes the release archive of the release folder dir, in
// the switch's canonical form (see switcher.ArchiveWriter), to the new
// file p, mode 0644, which must not exist, and returns its SHA-256 and
// its size. It reads the folder back as it is on the disk, in the order of
// walk (by the bytes of the paths, a folder before what it holds): the
// archive is what the folder holds. The caller removes p when this fails.
func writeArchive(dir, p string) (string, int64, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return "", 0, ioRefusal(err)
	}
	defer root.Close()
	n := 0
	ents, err := walk(root, ".", &n)
	if err != nil {
		return "", 0, ioRefusal(err)
	}
	out, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		if errors.Is(err, fs.ErrExist) {
			return "", 0, refuse(false, CodeExists, "")
		}
		return "", 0, ioRefusal(err)
	}
	defer out.Close()
	h := sha256.New()
	cw := &countingWriter{w: io.MultiWriter(out, h)}
	aw := switcher.NewArchiveWriter(cw)
	for _, e := range ents {
		switch {
		case e.dir():
			err = aw.Folder(e.path)
		case e.regular():
			err = archiveFile(aw, root, e.path)
		default:
			return "", 0, refuse(false, CodeNotRegular, e.path)
		}
		if err != nil {
			return "", 0, archiveRefusal(err, e.path)
		}
	}
	if err := aw.Close(); err != nil {
		return "", 0, archiveRefusal(err, "")
	}
	if err := out.Chmod(0o644); err != nil {
		return "", 0, ioRefusal(err)
	}
	if err := out.Sync(); err != nil {
		return "", 0, ioRefusal(err)
	}
	if err := out.Close(); err != nil {
		return "", 0, ioRefusal(err)
	}
	return hex.EncodeToString(h.Sum(nil)), cw.n, nil
}

// archiveFile adds the file rel of root, its header and its content, to aw.
func archiveFile(aw *switcher.ArchiveWriter, root *os.Root, rel string) error {
	in, info, err := openRegular(root, rel)
	if err != nil {
		return err
	}
	defer in.Close()
	if err := aw.File(rel, info.Size()); err != nil {
		return err
	}
	n, err := io.Copy(aw, io.LimitReader(in, info.Size()))
	if err == nil && n != info.Size() {
		err = errors.New("file changed while it was read")
	}
	return err
}

// archiveRefusal is the refusal for an error of the archive writer: the
// path rules and the empty folders by their own codes, anything else as
// an error of reading or writing.
func archiveRefusal(err error, name string) *Refusal {
	if r, ok := err.(*Refusal); ok {
		return r
	}
	switch switcher.FailureCode(err) {
	case switcher.CodeBadName:
		return refuse(false, CodeBadName, "")
	case switcher.CodeEmptyFolder:
		return refuse(false, CodeEmptyFolder, "")
	case switcher.CodeFileTooLarge:
		return refuse(false, CodeTooLarge, name)
	}
	return ioRefusal(err)
}
