//go:build linux

package clientapi

import (
	"fmt"
	"io"
	"path/filepath"

	"golang.org/x/sys/unix"
)

// deskMapMode is the exact permission of the desk map file: readable by the
// daemon's group, writable by root alone, unreadable by others.
const deskMapMode = 0o640

// ReadDeskMap reads the root-owned desk principal map at path, once. The file
// must be a regular file, opened without following a symbolic link, owned by
// UID 0 with group daemonGID, with permission bits exactly 0640 and no set-id
// or sticky bit; and every folder from its parent up to "/" must be a real
// folder owned by UID 0 that group and others cannot write. It checks the open
// descriptor, never the path, reads at most 16 KiB and one byte more, and
// parses with [ParseDeskMap]. A map with no entry is [ErrNoDesks].
//
// The path must be clean and absolute, and daemonGID is not 0. The checks go
// through a seam that tests replace; no option relaxes them.
func ReadDeskMap(path string, daemonGID uint32) (DeskMap, error) {
	return readDeskMap(realSys{}, path, daemonGID)
}

func readDeskMap(sys deskSys, path string, daemonGID uint32) (DeskMap, error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path || path == "/" {
		return DeskMap{}, deskMapErr("the path %q is not a clean absolute file path", path)
	}
	if daemonGID == 0 {
		return DeskMap{}, deskMapErr("the daemon's group is 0")
	}
	f, err := sys.OpenNoFollow(path)
	if err != nil {
		return DeskMap{}, fmt.Errorf("%w: %w", ErrDeskMap, err)
	}
	defer f.Close()
	st, err := sys.StatFile(f)
	if err != nil {
		return DeskMap{}, fmt.Errorf("%w: %w", ErrDeskMap, err)
	}
	switch {
	case !st.isType(unix.S_IFREG):
		return DeskMap{}, deskMapErr("%s is not a regular file", path)
	case st.UID != 0:
		return DeskMap{}, deskMapErr("%s is not owned by root", path)
	case st.GID != daemonGID:
		return DeskMap{}, deskMapErr("%s is not in the daemon's group", path)
	case st.perm() != deskMapMode:
		return DeskMap{}, deskMapErr("%s has mode %04o, not %04o", path, st.perm(), deskMapMode)
	}
	if err := checkRootAncestors(sys, filepath.Dir(path)); err != nil {
		return DeskMap{}, fmt.Errorf("%w: %w", ErrDeskMap, err)
	}
	data, err := io.ReadAll(io.LimitReader(f, maxDeskMapBytes+1))
	if err != nil {
		return DeskMap{}, fmt.Errorf("%w: %w", ErrDeskMap, err)
	}
	return ParseDeskMap(data)
}

// checkRootAncestors checks dir and every folder above it up to "/": each is a
// real folder (not a symbolic link) owned by UID 0 that group and others
// cannot write. dir is a clean absolute path.
func checkRootAncestors(sys deskSys, dir string) error {
	for d := dir; ; d = filepath.Dir(d) {
		st, err := sys.Lstat(d)
		switch {
		case err != nil:
			return err
		case !st.isType(unix.S_IFDIR):
			return fmt.Errorf("%s is not a real folder", d)
		case st.UID != 0:
			return fmt.Errorf("%s is not owned by root", d)
		case st.Mode&0o022 != 0:
			return fmt.Errorf("%s is writable by group or others", d)
		}
		if d == "/" || d == filepath.Dir(d) {
			return nil
		}
	}
}
