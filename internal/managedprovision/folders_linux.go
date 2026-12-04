//go:build linux

package managedprovision

import (
	"errors"
	"fmt"
	"io/fs"
	"path"
	"strings"

	"golang.org/x/sys/unix"

	"ataniq/internal/leadsandbox/safefile"
)

// DirMode is the mode of every folder made here. A file a lead reads is 0600,
// an executable 0500 and a copy of a policy file 0400: the caller picks those.
const DirMode = 0o700

// Area is a folder opened by handle, with the absolute path it is known by in
// messages. Every lookup is beneath the handle and follows no symbolic link;
// nothing is looked up by its name from outside.
type Area struct {
	Root *safefile.Root
	Base string // absolute path, for messages only
	Log  func(string)
}

// At returns the absolute path of rel, for messages.
func (a *Area) At(rel string) string {
	if rel == "." {
		return a.Base
	}
	return a.Base + "/" + rel
}

// Owned reports whether the caller owns the entry.
func Owned(info safefile.Info) bool { return info.UID == uint32(unix.Geteuid()) }

// CheckFolder reports why info is not a folder provisioning accepts: a real
// folder of the caller with mode 0700 exactly. It returns "" for one that is.
func CheckFolder(info safefile.Info) string {
	switch {
	case info.IsSymlink():
		return "is a symbolic link"
	case !info.IsDir():
		return "is not a folder"
	case !Owned(info):
		return "is not owned by the caller"
	case info.Mode&(fs.ModePerm|fs.ModeSetuid|fs.ModeSetgid|fs.ModeSticky) != DirMode:
		return fmt.Sprintf("has mode %04o, must be 0700", info.Mode&fs.ModePerm)
	}
	return ""
}

// LookFolder is the look before a folder is made: it returns whether rel
// exists, and an error when something is there that is not a folder
// provisioning accepts (a symbolic link in any component included).
func (a *Area) LookFolder(rel string) (bool, error) {
	info, err := a.Root.Lstat(rel)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return false, nil
		}
		return false, fmt.Errorf("%s: %w", a.At(rel), err)
	}
	if why := CheckFolder(info); why != "" {
		return true, fmt.Errorf("%s: %s", a.At(rel), why)
	}
	return true, nil
}

// LookAbsent is the look before a file is made: nothing may be there, a
// symbolic link included.
func (a *Area) LookAbsent(rel string) error {
	info, err := a.Root.Lstat(rel)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("%s: %w", a.At(rel), err)
	}
	if info.IsSymlink() {
		return fmt.Errorf("%s: is a symbolic link", a.At(rel))
	}
	return fmt.Errorf("%s: exists already", a.At(rel))
}

// Dir makes the folder rel with mode 0700, or keeps one that is there and is
// as provisioning would make it. Its parent must exist or be made by an
// earlier call: callers go top down so that each folder is checked and
// reported.
func (a *Area) Dir(rel string) error {
	_, err := a.dir(rel)
	return err
}

// dir is Dir that also says whether it made the folder.
func (a *Area) dir(rel string) (made bool, err error) {
	exists, err := a.LookFolder(rel)
	if err != nil {
		return false, err
	}
	if exists {
		a.say("kept folder " + a.At(rel))
		return false, nil
	}
	if err := a.Root.MkdirAll(rel, DirMode); err != nil {
		return false, fmt.Errorf("%s: %w", a.At(rel), err)
	}
	// MkdirAll gives the mode before the umask, and an existing folder keeps
	// its own: look at the result.
	info, err := a.Root.Lstat(rel)
	if err != nil {
		return false, fmt.Errorf("%s: %w", a.At(rel), err)
	}
	if why := CheckFolder(info); why != "" {
		return false, fmt.Errorf("%s: %s", a.At(rel), why)
	}
	a.say("made folder " + a.At(rel))
	return true, nil
}

// File makes the regular file rel with data and the mode, exclusively: it
// never replaces anything and never follows a link. The mode is checked on the
// result, because the umask may have cleared bits.
func (a *Area) File(rel string, data []byte, mode fs.FileMode) error {
	if err := a.Root.WriteFileExclusive(rel, data, mode); err != nil {
		return fmt.Errorf("%s: %w", a.At(rel), err)
	}
	info, err := a.Root.Lstat(rel)
	if err != nil {
		return fmt.Errorf("%s: %w", a.At(rel), err)
	}
	switch {
	case !info.IsRegular() || info.Mode&(fs.ModeSetuid|fs.ModeSetgid|fs.ModeSticky) != 0:
		return fmt.Errorf("%s: is not a plain regular file", a.At(rel))
	case !Owned(info):
		return fmt.Errorf("%s: is not owned by the caller", a.At(rel))
	case info.Mode&fs.ModePerm != mode:
		return fmt.Errorf("%s: has mode %04o, wanted %04o", a.At(rel), info.Mode&fs.ModePerm, mode)
	case info.Size != int64(len(data)):
		return fmt.Errorf("%s: holds %d bytes, wanted %d", a.At(rel), info.Size, len(data))
	}
	if err := a.Root.Sync(rel); err != nil {
		return fmt.Errorf("%s: %w", a.At(rel), err)
	}
	a.say("made file " + a.At(rel))
	return nil
}

// Empty reports that the folder rel holds nothing; a folder that is not there
// is empty. A name is returned for one that is not.
func (a *Area) Empty(rel string) (string, error) {
	sub, err := a.Root.SubRoot(rel)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return "", nil
		}
		return "", fmt.Errorf("%s: %w", a.At(rel), err)
	}
	defer sub.Close()
	names, err := sub.ReadDirNames(".", 1024)
	if err != nil {
		return "", fmt.Errorf("%s: %w", a.At(rel), err)
	}
	if len(names) > 0 {
		return names[0], nil
	}
	return "", nil
}

func (a *Area) say(line string) {
	if a.Log != nil {
		a.Log(line)
	}
}

// syncFolder is the sync MakeFolders makes of a folder; a test replaces it to
// see which it makes.
var syncFolder = func(r *safefile.Root, rel string) error { return r.Sync(rel) }

// MakeFolders makes a lead's folders by handle and syncs them. Each rel is
// relative, clean, not "." and has no ".." element; its parent is ".", an
// earlier entry, or a folder that is there already; otherwise it is ErrInvalid.
// An entry in the way that is not a folder Dir keeps (a file, a link, another
// mode or owner) is refused, in the same first pass, so that nothing is made
// and nothing is replaced or removed. The folders are then made top down, and
// each folder made and each parent of one is synced once. The list is the
// caller's: this package names no folder. A refusal about an entry in the way
// matches ErrRule and carries the folder's path, as the messages of Dir do.
func MakeFolders(a *Area, rels []string) error {
	listed := map[string]bool{}
	for _, rel := range rels {
		if rel == "" || rel == "." || path.IsAbs(rel) || path.Clean(rel) != rel || rel == ".." || strings.HasPrefix(rel, "../") {
			return invalid("a folder is not a relative, clean path below the area")
		}
		_, err := a.LookFolder(rel)
		if parent := path.Dir(rel); err == nil && parent != "." && !listed[parent] {
			var there bool
			if there, err = a.LookFolder(parent); err == nil && !there {
				return invalid("a folder's parent is neither listed before it nor there")
			}
		}
		if err != nil {
			return fmt.Errorf("%w: %w", ErrRule, err)
		}
		listed[rel] = true
	}
	var todo []string
	for _, rel := range rels {
		made, err := a.dir(rel)
		if err != nil {
			return fmt.Errorf("%w: %w", ErrRule, err)
		}
		if made {
			todo = append(todo, rel)
		}
	}
	for _, rel := range todo {
		todo = append(todo, path.Dir(rel))
	}
	synced := map[string]bool{}
	for _, rel := range todo {
		if !synced[rel] {
			synced[rel] = true
			if err := syncFolder(a.Root, rel); err != nil {
				return fmt.Errorf("%w: %s: %w", ErrRule, a.At(rel), err)
			}
		}
	}
	return nil
}
