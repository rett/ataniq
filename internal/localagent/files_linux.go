package localagent

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"golang.org/x/sys/unix"

	"ataniq/internal/leadsandbox/safefile"
)

const (
	dirMode  = 0o700
	fileMode = 0o600
	maxNames = 4096 // read from one folder
)

// tree is an open folder and its path. Every name is looked up below the handle
// and without following a link.
type tree struct {
	*safefile.Root
	path string
}

func (t *tree) abs(rel string) string { return path.Join(t.path, rel) }

// realPath is p with its links resolved, as far as p exists.
func realPath(p string) (string, error) {
	rest := ""
	for {
		r, err := filepath.EvalSymlinks(p)
		if err == nil {
			return path.Join(r, rest), nil
		}
		if !errors.Is(err, fs.ErrNotExist) || p == "/" {
			return "", err
		}
		p, rest = path.Dir(p), path.Join(path.Base(p), rest)
	}
}

// openTree opens the folder at the real path p.
func openTree(p string) (*tree, error) {
	r, err := safefile.OpenRootNoLinks(p)
	if err != nil {
		return nil, wrap(p, err)
	}
	return &tree{r, p}, nil
}

// makeTree is openTree that first makes the folders that are not there.
func makeTree(p string) (*tree, error) {
	have := p
	r, err := safefile.OpenRootNoLinks(have)
	for errors.Is(err, fs.ErrNotExist) && have != "/" {
		have = path.Dir(have)
		r, err = safefile.OpenRootNoLinks(have)
	}
	if err != nil {
		return nil, wrap(have, err)
	}
	if have == p {
		return &tree{r, p}, nil
	}
	defer r.Close()
	if err := r.MkdirAll(strings.TrimPrefix(p[len(have):], "/"), dirMode); err != nil {
		return nil, wrap(p, err)
	}
	return openTree(p)
}

// wrap names the path p and puts what a user can mend into words.
func wrap(p string, err error) error {
	switch {
	case errors.Is(err, safefile.ErrSymlink):
		return refuse(err, "%s is a symbolic link or lies behind one, and Ataniq follows none here", p)
	case errors.Is(err, safefile.ErrNotDirectory):
		return refuse(err, "%s is not a folder, or lies below something that is not one", p)
	}
	return fmt.Errorf("localagent: %s: %w", p, err)
}

// checkOwn refuses what is not of the type, not this user's or not of the mode.
func checkOwn(p string, info safefile.Info, mode fs.FileMode, dir bool) error {
	const bits = fs.ModePerm | fs.ModeSetuid | fs.ModeSetgid | fs.ModeSticky
	switch {
	case dir && !info.IsDir():
		return refuse(nil, "%s is not a folder", p)
	case !dir && !info.IsRegular():
		return refuse(nil, "%s is not a regular file", p)
	case info.UID != uint32(os.Geteuid()):
		return refuse(nil, "%s belongs to another user", p)
	case info.Mode&bits != mode:
		return refuse(nil, "%s has other permissions than Ataniq gave it: chmod %04o %s", p, mode, p)
	}
	return nil
}

// private refuses the folder rel unless it is this user's alone.
func (t *tree) private(rel string) error {
	info, err := t.Lstat(rel)
	if err != nil {
		return wrap(t.abs(rel), err)
	}
	return checkOwn(t.abs(rel), info, dirMode, true)
}

// mkdir makes the folder rel unless it is there, and checks it.
func (t *tree) mkdir(rel string) error {
	if err := t.MkdirAll(rel, dirMode); err != nil {
		return wrap(t.abs(rel), err)
	}
	return t.private(rel)
}

// write makes the file rel, which must not be there, and brings it to the disk.
func (t *tree) write(rel string, data []byte) error {
	if err := t.WriteFileExclusive(rel, data, fileMode); err != nil {
		return wrap(t.abs(rel), err)
	}
	return t.sync(rel, path.Dir(rel))
}

func (t *tree) sync(rels ...string) error {
	for _, rel := range rels {
		if err := t.Sync(rel); err != nil {
			return wrap(t.abs(rel), err)
		}
	}
	return nil
}

// readOwn reads the file rel, which must be one that write made.
func (t *tree) readOwn(rel string, max int64) ([]byte, error) {
	res, err := t.ReadFileInfo(rel, max, safefile.RefuseHardLinks())
	if err != nil {
		return nil, err
	}
	return res.Data, checkOwn(t.abs(rel), res.Info, fileMode, false)
}

// only refuses the folder rel when it holds another name than those given.
func (t *tree) only(rel string, allowed ...string) error {
	names, err := t.ReadDirNames(rel, maxNames)
	if err != nil {
		return wrap(t.abs(rel), err)
	}
	for _, n := range names {
		if !slices.Contains(allowed, n) {
			return refuse(nil, "%s holds %q, which does not belong there", t.abs(rel), n)
		}
	}
	return nil
}

// in calls fn with the open folder that holds rel, and with rel's last name. It
// is for the calls that safefile does not have. They take one name in that
// folder, so there is nothing on the way that could be a link.
func (t *tree) in(rel string, fn func(fd int, name string) error) error {
	h, err := t.OpenDirHandle(path.Dir(rel))
	if err != nil {
		return wrap(t.abs(rel), err)
	}
	defer h.Close()
	fd, err := h.Fd()
	if err == nil {
		err = fn(fd, path.Base(rel))
	}
	if err != nil {
		return fmt.Errorf("localagent: %s: %w", t.abs(rel), err)
	}
	return nil
}

// remove removes the file rel, or with [unix.AT_REMOVEDIR] the empty folder, if
// it is there.
func (t *tree) remove(rel string, flags int) error {
	return t.in(rel, func(fd int, name string) error {
		if err := unix.Unlinkat(fd, name, flags); err != unix.ENOENT {
			return err
		}
		return nil
	})
}

func (t *tree) open(rel string, flags int) (*os.File, error) {
	var f *os.File
	err := t.in(rel, func(fd int, name string) error {
		n, err := unix.Openat(fd, name, flags|unix.O_NOFOLLOW|unix.O_CLOEXEC|unix.O_NONBLOCK, fileMode)
		if err == nil {
			f = os.NewFile(uintptr(n), t.abs(rel))
		}
		return err
	})
	return f, err
}

func (t *tree) chmodDir(rel string, mode fs.FileMode) error {
	d, err := t.open(rel, unix.O_RDONLY|unix.O_DIRECTORY)
	if err != nil {
		return err
	}
	defer d.Close()
	return errors.Join(d.Chmod(mode), d.Sync())
}
