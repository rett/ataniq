package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"ataniq/internal/leaddaemon"
	"ataniq/internal/leadregistry"
	"golang.org/x/sys/unix"
)

// OpenRoot may create missing directories and uses O_PATH for ancestors.
// First require the readable, link-free walk used by controljournal.openDir.
func checkControlPath(state string) error {
	if !filepath.IsAbs(state) || filepath.Clean(state) != state || state == "/" {
		return errors.New("expected a clean absolute state directory")
	}
	const flags = unix.O_RDONLY | unix.O_DIRECTORY | unix.O_CLOEXEC
	fd, err := unix.Openat2(unix.AT_FDCWD, "/", &unix.OpenHow{Flags: flags, Resolve: unix.RESOLVE_NO_SYMLINKS})
	if err != nil {
		return err
	}
	defer func() { unix.Close(fd) }()
	for _, part := range strings.Split(state[1:], "/") {
		next, err := unix.Openat(fd, part, flags|unix.O_NOFOLLOW, 0)
		if err == unix.ENOENT {
			// New subdirectories would inherit setgid all the way down.
			var st unix.Stat_t
			if err := unix.Fstat(fd, &st); err != nil {
				return err
			}
			if st.Mode&unix.S_ISGID != 0 {
				return errors.New("managed state directory would inherit setgid")
			}
			return nil
		}
		if err != nil {
			return &os.PathError{Op: "open", Path: state, Err: err}
		}
		unix.Close(fd)
		fd = next
	}
	return nil
}

// After waiting for the root lock, resolve the full path as the stopped
// verifier does. The creating daemon lock and control store use this name.
func checkPinnedControlRoot(root *os.File) error {
	if err := checkControlPath(root.Name()); err != nil {
		return err
	}
	fd, err := unix.Openat2(unix.AT_FDCWD, root.Name(), &unix.OpenHow{
		Flags:   unix.O_RDONLY | unix.O_DIRECTORY | unix.O_CLOEXEC,
		Resolve: unix.RESOLVE_NO_SYMLINKS,
	})
	if err != nil {
		return &os.PathError{Op: "open", Path: root.Name(), Err: err}
	}
	defer unix.Close(fd)
	var pinned, current unix.Stat_t
	if err := unix.Fstat(int(root.Fd()), &pinned); err != nil {
		return err
	}
	if err := unix.Fstat(fd, &current); err != nil {
		return err
	}
	if current.Dev != pinned.Dev || current.Ino != pinned.Ino {
		return errors.New("managed state directory changed during initialization")
	}
	if current.Uid != uint32(os.Geteuid()) || current.Mode != unix.S_IFDIR|0700 {
		return errors.New("managed state directory must be caller-owned with mode exactly 0700")
	}
	return nil
}

// Earlier initializers could leave a private replay copy after a crash.
// Remove only its known journal entry and empty directory, under the root lock.
func (a *app) cleanRegistryChecks(root *os.File) error {
	entries, err := root.ReadDir(-1)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		name := entry.Name()
		if !entry.IsDir() || !strings.HasPrefix(name, ".registry-check-") {
			continue
		}
		fd, err := unix.Openat(int(root.Fd()), name, unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_RDONLY|unix.O_CLOEXEC, 0)
		if err != nil {
			return err
		}
		err = unix.Unlinkat(fd, leadregistry.FileName, 0)
		unix.Close(fd)
		if err != nil && err != unix.ENOENT {
			return err
		}
		if err := unix.Unlinkat(int(root.Fd()), name, unix.AT_REMOVEDIR); err != nil {
			return err
		}
		if err := root.Sync(); err != nil {
			return err
		}
		fmt.Fprintf(a.stderr, "ataniqd init: removed stale registry check copy %s\n", leaddaemon.SafeText(name))
	}
	return nil
}
