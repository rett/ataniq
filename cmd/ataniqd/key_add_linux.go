package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"ataniq/internal/controljournal"
	"ataniq/internal/leaddaemon"
	"golang.org/x/sys/unix"
)

// The admin command reads the control journal as root. Follow no links.
func openControlDir(state string, uid uint32) (int, error) {
	path := filepath.Join(state, managedControlDirName)
	fd, err := unix.Openat2(unix.AT_FDCWD, path, &unix.OpenHow{
		Flags:   unix.O_RDONLY | unix.O_DIRECTORY | unix.O_CLOEXEC,
		Resolve: unix.RESOLVE_NO_SYMLINKS,
	})
	if err != nil {
		return -1, &os.PathError{Op: "open", Path: path, Err: err}
	}
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		unix.Close(fd)
		return -1, err
	}
	if st.Uid != uid || st.Mode&0777 != 0700 {
		unix.Close(fd)
		return -1, errors.New("unsafe control journal directory")
	}
	return fd, nil
}

func openKeyAddFile(dir int, path string, uid uint32) (*os.File, error) {
	fd, err := unix.Openat2(dir, path, &unix.OpenHow{
		Flags:   unix.O_RDONLY | unix.O_CLOEXEC | unix.O_NOCTTY | unix.O_NONBLOCK,
		Resolve: unix.RESOLVE_NO_SYMLINKS,
	})
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		unix.Close(fd)
		return nil, err
	}
	if st.Mode&unix.S_IFMT != unix.S_IFREG || st.Uid != uid || st.Nlink != 1 || st.Mode&07777&^0600 != 0 {
		unix.Close(fd)
		return nil, fmt.Errorf("unsafe file: %s", path)
	}
	return os.NewFile(uintptr(fd), path), nil
}

// Scan complete canonical lines, including the newline required by Decode.
func scanKeyAdds(dir int, uid uint32, visit func(controljournal.Record) error) error {
	f, err := openKeyAddFile(dir, controljournal.FileName, uid)
	if err != nil {
		return err
	}
	defer f.Close()
	return controljournal.Replay(f, func(r controljournal.Record) error {
		if r.Kind == controljournal.KindKeyAdd {
			return visit(r)
		}
		return nil
	})
}

func keyAddOutcome(state string, uid uint32, p leaddaemon.AdminPaired) (string, error) {
	dir, err := openControlDir(state, uid)
	if err != nil {
		return "", err
	}
	defer unix.Close(dir)
	var last string
	err = scanKeyAdds(dir, uid, func(r controljournal.Record) error {
		if r.CardID != p.Card {
			return nil
		}
		switch r.Reason {
		case "raised":
			if last != "" || r.NewKeyID != p.ID {
				return errors.New("key-add card does not match the pending credential")
			}
		case "applied":
			if last != "approved" {
				return errors.New("missing key-add approval")
			}
		default:
			if last != "raised" && last != "approved" {
				return errors.New("unexpected key-add record")
			}
		}
		last = r.Reason
		return nil
	})
	if err != nil {
		return "", err
	}
	switch last {
	case "applied", "denied", "expired", "withdrawn", "void":
		return last, nil
	}
	return "", errors.New("no final record for this card")
}
