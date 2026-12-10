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

	"ataniq/internal/renderbroker/rbjson"
)

// AnchorName is the anchor's file name in the broker's state folder.
const AnchorName = "witness-anchor"

const anchorFormat = "render-witness-anchor/1"

// maxAnchorBytes bounds the anchor file a load reads.
const maxAnchorBytes = 4096

// Mark names one journal mark: its sequence and its hash. The zero Mark is
// none.
type Mark struct {
	Seq  int64
	Head string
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
	Format string `json:"format"`
	Head   string `json:"head"`
	Seq    int64  `json:"seq"`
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
	if len(data) > maxAnchorBytes || d.Decode(&af) != nil || d.More() || af.Format != anchorFormat || af.Seq < 1 ||
		!digestPattern.MatchString(af.Head) {
		return Mark{}, fmt.Errorf("%w: the anchor is not readable", ErrDamaged)
	}
	if again, err := encodeAnchor(Mark{Seq: af.Seq, Head: af.Head}); err != nil || !bytes.Equal(again, data) {
		return Mark{}, fmt.Errorf("%w: the anchor is not canonical", ErrDamaged)
	}
	return Mark{Seq: af.Seq, Head: af.Head}, nil
}

func encodeAnchor(m Mark) ([]byte, error) {
	raw, err := json.Marshal(anchorFile{Format: anchorFormat, Head: m.Head, Seq: m.Seq})
	if err != nil {
		return nil, err
	}
	return rbjson.Canonicalize(raw)
}

// Save replaces the anchor with m.
func (a *FileAnchor) Save(m Mark) (err error) {
	if m.Seq < 1 || !digestPattern.MatchString(m.Head) {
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
