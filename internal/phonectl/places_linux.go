package phonectl

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"

	"ataniq/internal/leadsandbox/safefile"
)

const (
	dirMode  = 0o700
	fileMode = 0o600
)

// Places are the folders of the phone service.
type Places struct {
	State   string // the settings, the keys and the subscriptions
	Ask     string // the socket for the questions, of package asklink
	Control string // the socket of this package
}

// FindPlaces finds the folders in the environment. It makes nothing.
func FindPlaces(getenv func(string) string) (Places, error) {
	runtime := getenv("XDG_RUNTIME_DIR")
	if !path.IsAbs(runtime) {
		return Places{}, errors.New("XDG_RUNTIME_DIR does not name your runtime folder: Ataniq needs an ordinary login of your own, not one through su or sudo")
	}
	state := getenv("XDG_STATE_HOME")
	if !path.IsAbs(state) { // which the XDG rules treat as unset
		home := getenv("HOME")
		if !path.IsAbs(home) {
			return Places{}, errors.New("HOME does not name your home folder")
		}
		state = path.Join(home, ".local/state")
	}
	// A link in the user's own part of the path is the user's choice. Below it
	// no link is followed.
	for _, p := range []*string{&runtime, &state} {
		real, err := realPath(path.Clean(*p))
		if err != nil {
			return Places{}, fmt.Errorf("the folder %s cannot be used: %w", *p, err)
		}
		*p = real
	}
	return Places{
		State:   path.Join(state, "ataniq/phone"),
		Ask:     path.Join(runtime, "ataniq/phone"),
		Control: path.Join(runtime, "ataniq/phone-control"),
	}, nil
}

// realPath is p with its links resolved, as far as p exists.
func realPath(p string) (string, error) {
	rest := ""
	for {
		real, err := filepath.EvalSymlinks(p)
		if err == nil {
			return path.Join(real, rest), nil
		}
		if !errors.Is(err, fs.ErrNotExist) || p == "/" {
			return "", err
		}
		p, rest = path.Dir(p), path.Join(path.Base(p), rest)
	}
}

// Make makes the folders that are not there, and checks all three.
func (p Places) Make() error {
	// A missing runtime folder means that there is no login, and one made here
	// would stay on the disk.
	if _, err := os.Stat(path.Dir(path.Dir(p.Ask))); err != nil {
		return fmt.Errorf("the runtime folder (XDG_RUNTIME_DIR) cannot be used, and an ordinary login makes it: %w", err)
	}
	for _, folder := range []string{p.State, p.Ask, p.Control} {
		if err := makeFolder(folder); err != nil {
			return err
		}
	}
	return nil
}

func makeFolder(folder string) error {
	have := folder
	dir, err := safefile.OpenRootNoLinks(have)
	for errors.Is(err, fs.ErrNotExist) && have != "/" {
		have = path.Dir(have)
		dir, err = safefile.OpenRootNoLinks(have)
	}
	if err != nil {
		return placeError(have, err)
	}
	if have != folder {
		err = dir.MkdirAll(strings.TrimPrefix(folder[len(have):], "/"), dirMode)
	}
	dir.Close()
	if err != nil {
		return placeError(folder, err)
	}
	dir, err = openFolder(folder)
	if err != nil {
		return err
	}
	return dir.Close()
}

// openFolder opens a folder that Make made.
func openFolder(folder string) (*safefile.Root, error) {
	dir, err := safefile.OpenRootNoLinks(folder)
	if err != nil {
		return nil, placeError(folder, err)
	}
	info, err := dir.Lstat(".")
	if err == nil {
		err = checkOwn(folder, info, dirMode)
	}
	if err != nil {
		dir.Close()
		return nil, err
	}
	return dir, nil
}

func placeError(p string, err error) error {
	switch {
	case errors.Is(err, safefile.ErrSymlink):
		return fmt.Errorf("%s is a symbolic link or lies behind one, and Ataniq follows none here", p)
	case errors.Is(err, safefile.ErrNotDirectory):
		return fmt.Errorf("%s is not a folder, or lies below something that is not one", p)
	}
	return fmt.Errorf("%s: %w", p, err)
}

// checkOwn refuses what is not this user's or not of the mode.
func checkOwn(p string, info safefile.Info, mode fs.FileMode) error {
	const bits = fs.ModePerm | fs.ModeSetuid | fs.ModeSetgid | fs.ModeSticky
	switch {
	case info.UID != uint32(os.Geteuid()):
		return fmt.Errorf("%s belongs to another user", p)
	case info.Mode&bits != mode:
		return fmt.Errorf("%s has other permissions than Ataniq gave it: chmod %04o %s", p, mode, p)
	}
	return nil
}

// readFile reads a file that writeFile made. A missing one is fs.ErrNotExist.
func readFile(folder, name string, most int64) ([]byte, error) {
	dir, err := openFolder(folder)
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	p := path.Join(folder, name)
	res, err := dir.ReadFileInfo(name, most, safefile.RefuseHardLinks())
	if err != nil {
		return nil, fmt.Errorf("%s: %w", p, err)
	}
	return res.Data, checkOwn(p, res.Info, fileMode)
}

// writeFile puts data in the place of the file name in one step. Without replace
// a file that is there stays, and the error is fs.ErrExist.
func writeFile(folder, name string, data []byte, replace bool) error {
	dir, err := openFolder(folder)
	if err != nil {
		return err
	}
	defer dir.Close()
	if err := putFile(dir, name, data, replace); err != nil {
		return fmt.Errorf("%s cannot be written: %w", path.Join(folder, name), err)
	}
	return nil
}

func putFile(dir *safefile.Root, name string, data []byte, replace bool) error {
	h, err := dir.OpenDirHandle(".")
	if err != nil {
		return err
	}
	defer h.Close()
	at, err := h.Fd()
	if err != nil {
		return err
	}
	// A descriptor that can be locked, unlike the handle's.
	fd, err := unix.Openat(at, ".", unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	defer unix.Close(fd)
	for err = unix.EINTR; err == unix.EINTR; {
		err = unix.Flock(fd, unix.LOCK_EX)
	}
	if err != nil {
		return err
	}
	// Under the lock nobody else has this file: it is left from a loss of power.
	tmp := name + ".new"
	if err := unix.Unlinkat(fd, tmp, 0); err != nil && err != unix.ENOENT {
		return err
	}
	if err := dir.WriteFileExclusive(tmp, data, fileMode); err != nil {
		return err
	}
	if err = dir.Sync(tmp); err == nil {
		if replace {
			err = unix.Renameat(fd, tmp, fd, name)
		} else {
			err = dir.RenameNoReplace(tmp, name)
		}
	}
	if err != nil {
		_ = unix.Unlinkat(fd, tmp, 0)
		return err
	}
	return unix.Fsync(fd)
}
