package heldtext

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"

	"ataniq/internal/inject/command"
)

var (
	_ command.TextStore   = (*Dir)(nil)
	_ command.TempSweeper = (*Dir)(nil)
)

// tmpPrefix starts the name a text is written under before its rename. No
// valid id starts with a dot.
const tmpPrefix = ".tmp-"

// Dir is the side-text store over one folder.
type Dir struct {
	root *os.Root
	max  int
	// synced, when set, is called after each sync: "file" or "folder". Tests
	// count the syncs through it.
	synced func(what string)
}

// Open opens the store over dir, which must be an absolute, clean path to a
// directory, not a symlink, owned by the effective user, with no group or other
// permission bit. maxBytes bounds a text.
func Open(dir string, maxBytes int) (*Dir, error) {
	if !filepath.IsAbs(dir) || filepath.Clean(dir) != dir {
		return nil, fmt.Errorf("heldtext: %q is not an absolute, clean path", dir)
	}
	if maxBytes <= 0 {
		return nil, errors.New("heldtext: the size bound must be positive")
	}
	fi, err := os.Lstat(dir)
	if err != nil {
		return nil, fmt.Errorf("heldtext: %w", err)
	}
	if err := ownFolder(fi); err != nil {
		return nil, fmt.Errorf("heldtext: %s: %w", dir, err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, fmt.Errorf("heldtext: %w", err)
	}
	held, err := root.Stat(".")
	if err == nil && !os.SameFile(fi, held) {
		err = errors.New("the folder changed while it was opened")
	}
	if err == nil {
		err = ownFolder(held)
	}
	if err != nil {
		root.Close()
		return nil, fmt.Errorf("heldtext: %s: %w", dir, err)
	}
	return &Dir{root: root, max: maxBytes}, nil
}

// ownFolder checks the folder's kind, owner and mode.
func ownFolder(fi fs.FileInfo) error {
	switch {
	case fi.Mode()&fs.ModeSymlink != 0:
		return errors.New("a symlink")
	case !fi.IsDir():
		return errors.New("not a directory")
	case !ownedByMe(fi):
		return errors.New("not owned by the effective user")
	case fi.Mode().Perm()&0o077 != 0:
		return fmt.Errorf("mode %v has a group or other bit", fi.Mode().Perm())
	}
	return nil
}

func ownedByMe(fi fs.FileInfo) bool {
	st, ok := fi.Sys().(*syscall.Stat_t)
	return ok && int(st.Uid) == os.Geteuid()
}

// Close releases the folder.
func (d *Dir) Close() error { return d.root.Close() }

func (d *Dir) sync(f *os.File, what string) error {
	if err := f.Sync(); err != nil {
		return err
	}
	if d.synced != nil {
		d.synced(what)
	}
	return nil
}

func (d *Dir) syncFolder() error {
	f, err := d.root.Open(".")
	if err != nil {
		return err
	}
	defer f.Close()
	return d.sync(f, "folder")
}

func badID(id string) error {
	return fmt.Errorf("heldtext: %q is not a command id", id)
}

// Put stores the text of id and makes it durable. It refuses a bad id, a text
// over the bound and an id that has a text.
func (d *Dir) Put(id, text string) error {
	if !command.ValidName(id) {
		return badID(id)
	}
	if len(text) > d.max {
		return fmt.Errorf("heldtext: a text of %d bytes, the bound is %d", len(text), d.max)
	}
	if _, err := d.root.Lstat(id); err == nil {
		return fmt.Errorf("heldtext: %q has a text", id)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("heldtext: %w", err)
	}
	tmp := tmpPrefix + id
	if err := d.root.Remove(tmp); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("heldtext: remove a stale %s: %w", tmp, err)
	}
	if err := d.write(tmp, text); err != nil {
		d.root.Remove(tmp)
		return fmt.Errorf("heldtext: %w", err)
	}
	if err := d.root.Rename(tmp, id); err != nil {
		d.root.Remove(tmp)
		return fmt.Errorf("heldtext: %w", err)
	}
	if err := d.syncFolder(); err != nil {
		return fmt.Errorf("heldtext: %w", err)
	}
	return nil
}

func (d *Dir) write(name, text string) error {
	f, err := d.root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	if err := f.Chmod(0o600); err != nil {
		return err
	}
	if _, err := io.WriteString(f, text); err != nil {
		return err
	}
	if err := d.sync(f, "file"); err != nil {
		return err
	}
	return f.Close()
}

// checkFile checks a text file's kind, size, mode and owner.
func (d *Dir) checkFile(fi fs.FileInfo) error {
	switch {
	case fi.Mode()&fs.ModeSymlink != 0:
		return errors.New("a symlink")
	case !fi.Mode().IsRegular():
		return errors.New("not a regular file")
	case fi.Size() > int64(d.max):
		return fmt.Errorf("%d bytes, the bound is %d", fi.Size(), d.max)
	case fi.Mode().Perm() != 0o600:
		return fmt.Errorf("mode %v, not 0600", fi.Mode().Perm())
	case !ownedByMe(fi):
		return errors.New("not owned by the effective user")
	}
	return nil
}

// Get returns the text of id, or an error wrapping command.ErrTextMissing when
// there is none.
func (d *Dir) Get(id string) (string, error) {
	if !command.ValidName(id) {
		return "", badID(id)
	}
	fi, err := d.root.Lstat(id)
	if errors.Is(err, fs.ErrNotExist) {
		return "", fmt.Errorf("heldtext: %s: %w", id, command.ErrTextMissing)
	}
	if err != nil {
		return "", fmt.Errorf("heldtext: %w", err)
	}
	if err := d.checkFile(fi); err != nil {
		return "", fmt.Errorf("heldtext: %s: %w", id, err)
	}
	f, err := d.root.OpenFile(id, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if errors.Is(err, fs.ErrNotExist) {
		return "", fmt.Errorf("heldtext: %s: %w", id, command.ErrTextMissing)
	}
	if err != nil {
		return "", fmt.Errorf("heldtext: %w", err)
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil {
		return "", fmt.Errorf("heldtext: %w", err)
	}
	if !os.SameFile(fi, opened) {
		return "", fmt.Errorf("heldtext: %s changed while it was opened", id)
	}
	if err := d.checkFile(opened); err != nil {
		return "", fmt.Errorf("heldtext: %s: %w", id, err)
	}
	b, err := io.ReadAll(io.LimitReader(f, int64(d.max)+1))
	if err != nil {
		return "", fmt.Errorf("heldtext: %w", err)
	}
	if len(b) > d.max {
		return "", fmt.Errorf("heldtext: %s grew over the bound", id)
	}
	return string(b), nil
}

// Remove deletes the text of id; a missing text is not an error.
func (d *Dir) Remove(id string) error {
	if !command.ValidName(id) {
		return badID(id)
	}
	if err := d.root.Remove(id); errors.Is(err, fs.ErrNotExist) {
		return nil
	} else if err != nil {
		return fmt.Errorf("heldtext: %w", err)
	}
	if err := d.syncFolder(); err != nil {
		return fmt.Errorf("heldtext: %w", err)
	}
	return nil
}

// errMalformedTemp is what SweepTemp returns for a ".tmp-" entry that Put
// never writes. It is fixed: the entry's name is not checked, so it is never
// copied into an error.
var errMalformedTemp = errors.New("heldtext: a temporary entry with a malformed name")

// SweepTemp removes every ".tmp-<id>" entry for a command id: what a crash
// between the sync of a text and its rename leaves, plaintext that List does
// not name and that no Put of another id would replace. The caller runs it
// when no Put is under way (command.RestoreDesk does, before the daemon takes
// a send). It syncs the folder when it removed anything. Any other ".tmp-"
// entry is left and fails the sweep with errMalformedTemp, after the others
// are removed; a failed removal names only the id, never the path.
func (d *Dir) SweepTemp() error {
	f, err := d.root.Open(".")
	if err != nil {
		return fmt.Errorf("heldtext: %w", err)
	}
	names, err := f.Readdirnames(-1)
	f.Close()
	if err != nil {
		return fmt.Errorf("heldtext: %w", err)
	}
	removed, malformed := false, false
	for _, n := range names {
		id, ok := strings.CutPrefix(n, tmpPrefix)
		switch {
		case !ok:
			continue
		case !command.ValidName(id):
			malformed = true
			continue
		}
		if err := d.root.Remove(n); err != nil && !errors.Is(err, fs.ErrNotExist) {
			var pe *fs.PathError
			if errors.As(err, &pe) {
				err = pe.Err
			}
			return fmt.Errorf("heldtext: remove the partly written text of %s: %w", id, err)
		}
		removed = true
	}
	if removed {
		if err := d.syncFolder(); err != nil {
			return fmt.Errorf("heldtext: %w", err)
		}
	}
	if malformed {
		return errMalformedTemp
	}
	return nil
}

// List returns the ids that have a text, sorted. Names that are not command
// ids, among them the ".tmp-" files, are left out.
func (d *Dir) List() ([]string, error) {
	f, err := d.root.Open(".")
	if err != nil {
		return nil, fmt.Errorf("heldtext: %w", err)
	}
	defer f.Close()
	names, err := f.Readdirnames(-1)
	if err != nil {
		return nil, fmt.Errorf("heldtext: %w", err)
	}
	var ids []string
	for _, n := range names {
		if command.ValidName(n) {
			ids = append(ids, n)
		}
	}
	sort.Strings(ids)
	return ids, nil
}
