package witnessd

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
)

// AnchorName is the anchor's file name in the broker's state folder.
const AnchorName = "witness-anchor"

const (
	anchorFormat       = "render-witness-anchor/2"
	legacyAnchorFormat = "render-witness-anchor/1"
)

// maxAnchorBytes bounds the anchor file a load reads.
const maxAnchorBytes = 4096

// Mark names the broker's last journal mark and, during a save, the digest
// of the pending document. The zero Mark means the file is missing.
type Mark struct {
	Seq     int64
	Head    string
	Pending string
	// empty distinguishes a settled, empty journal from a missing file.
	empty bool
}

// Anchor keeps the last journal mark the broker saw, outside the witness's
// reach. Load answers the zero Mark when none was saved.
type Anchor interface {
	Load() (Mark, error)
	Save(Mark) error
}

// FileAnchor is an Anchor in a file of the broker's state folder, replaced
// whole at each save (a temporary file, synced and renamed, and the folder
// synced).
type FileAnchor struct {
	mu  sync.Mutex
	dir string
}

// OpenAnchor returns the anchor in the state folder at dir, the file
// AnchorName. The folder must be private; the file need not exist yet.
func OpenAnchor(dir string) (*FileAnchor, error) {
	if !filepath.IsAbs(dir) || filepath.Clean(dir) != dir || strings.ContainsRune(dir, 0) {
		return nil, errors.New("witnessd: the path must be absolute and clean")
	}
	f, err := openDir(dir)
	if err != nil {
		return nil, err
	}
	f.Close()
	return &FileAnchor{dir: dir}, nil
}

func openDir(dir string) (*os.File, error) {
	f, err := os.OpenFile(dir, os.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, fmt.Errorf("witnessd: open %s: %w", dir, err)
	}
	if err := checkPrivate(int(f.Fd()), true, "the anchor's folder"); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

type anchorFile struct {
	Format  string `json:"format"`
	Head    string `json:"head"`
	Pending string `json:"pending"`
	Seq     int64  `json:"seq"`
}

func (m Mark) valid() bool {
	if m.Pending != "" && !digestPattern.MatchString(m.Pending) {
		return false
	}
	if m.Seq == 0 {
		return m.Head == "" && (m.empty || m.Pending != "")
	}
	return m.Seq > 0 && !m.empty && digestPattern.MatchString(m.Head)
}

// Load reads the anchor; the zero Mark when the file is missing.
func (a *FileAnchor) Load() (Mark, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	dir, err := openDir(a.dir)
	if err != nil {
		return Mark{}, err
	}
	defer dir.Close()
	fd, err := syscall.Openat(int(dir.Fd()), AnchorName, syscall.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0)
	switch {
	case errors.Is(err, syscall.ENOENT):
		return Mark{}, nil
	case err != nil:
		return Mark{}, fmt.Errorf("witnessd: open the anchor: %w", err)
	}
	f := os.NewFile(uintptr(fd), AnchorName)
	defer f.Close()
	if err := checkPrivate(fd, false, "the anchor"); err != nil {
		return Mark{}, err
	}
	data, err := io.ReadAll(io.LimitReader(f, maxAnchorBytes+1))
	if err != nil {
		return Mark{}, fmt.Errorf("witnessd: read the anchor: %w", err)
	}
	var af anchorFile
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if len(data) > maxAnchorBytes || d.Decode(&af) != nil || d.More() {
		return Mark{}, fmt.Errorf("%w: the anchor is not readable", ErrDamaged)
	}
	m := Mark{Seq: af.Seq, Head: af.Head, Pending: af.Pending}
	m.empty = af.Seq == 0 && af.Pending == ""
	if !m.valid() {
		return Mark{}, fmt.Errorf("%w: invalid anchor mark", ErrDamaged)
	}
	var again []byte
	switch af.Format {
	case legacyAnchorFormat:
		if m.Seq == 0 {
			return Mark{}, fmt.Errorf("%w: empty legacy anchor", ErrDamaged)
		}
		again, err = canonical(map[string]any{"format": legacyAnchorFormat, "head": m.Head, "seq": m.Seq})
	case anchorFormat:
		again, err = encodeAnchor(m)
	default:
		return Mark{}, fmt.Errorf("%w: unknown anchor format", ErrDamaged)
	}
	if err != nil || !bytes.Equal(again, data) {
		return Mark{}, fmt.Errorf("%w: the anchor is not canonical", ErrDamaged)
	}
	return m, nil
}

func encodeAnchor(m Mark) ([]byte, error) {
	return canonical(map[string]any{"format": anchorFormat, "head": nullable(m.Head), "pending": nullable(m.Pending), "seq": m.Seq})
}

// Save replaces the anchor with m.
func (a *FileAnchor) Save(m Mark) (err error) {
	if !m.valid() {
		return errors.New("witnessd: not a mark")
	}
	data, err := encodeAnchor(m)
	if err != nil {
		return err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	dir, err := openDir(a.dir)
	if err != nil {
		return err
	}
	defer dir.Close()
	var suffix [8]byte
	if _, err := rand.Read(suffix[:]); err != nil {
		return err
	}
	tmp := ".tmp-" + AnchorName + "-" + hex.EncodeToString(suffix[:])
	fd, err := syscall.Openat(int(dir.Fd()), tmp,
		syscall.O_WRONLY|syscall.O_CREAT|syscall.O_EXCL|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0o600)
	if err != nil {
		return fmt.Errorf("witnessd: write the anchor: %w", err)
	}
	f := os.NewFile(uintptr(fd), tmp)
	defer func() {
		if err != nil {
			syscall.Unlinkat(int(dir.Fd()), tmp)
		}
	}()
	_, werr := f.Write(data)
	serr := f.Sync()
	cerr := f.Close()
	if err := errors.Join(werr, serr, cerr); err != nil {
		return fmt.Errorf("witnessd: write the anchor: %w", err)
	}
	if err := syscall.Renameat(int(dir.Fd()), tmp, int(dir.Fd()), AnchorName); err != nil {
		return fmt.Errorf("witnessd: replace the anchor: %w", err)
	}
	if err := dir.Sync(); err != nil {
		return fmt.Errorf("witnessd: sync the anchor's folder: %w", err)
	}
	return nil
}
