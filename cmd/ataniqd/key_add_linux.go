package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"ataniq/internal/controljournal"
	"ataniq/internal/leaddaemon"
	"ataniq/internal/leadlock"
	"golang.org/x/sys/unix"
)

// Neither leadlock.Acquire (creates and writes the pid) nor controljournal.Open
// (repairs the tail and marker and appends a run) is a read-only operation.
func checkKeyAddRollback(state string, uid uint32) error {
	path := leadlock.DaemonPath(state)
	lock, err := openKeyAddFile(unix.AT_FDCWD, path, uid)
	if err != nil {
		return fmt.Errorf("key-add rollback requires the existing daemon lock: %w", err)
	}
	defer lock.Close()
	if err := unix.Flock(int(lock.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		return fmt.Errorf("cannot lock the stopped gate: %w", err)
	}
	held, err := lock.Stat()
	if err != nil {
		return err
	}
	if now, err := os.Lstat(path); err != nil || !os.SameFile(held, now) {
		return leadlock.ErrReplaced
	}

	dir, err := openControlDir(state, uid)
	if err != nil {
		return err
	}
	defer unix.Close(dir)
	var marker unix.Stat_t
	if err := unix.Fstatat(dir, "key-add.used", &marker, unix.AT_SYMLINK_NOFOLLOW); err == nil {
		return errors.New("rollback refused: the control journal has a key-add.used marker")
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return scanKeyAdds(dir, uid, func(controljournal.Record) error {
		return errors.New("rollback refused: the control journal holds key-add records")
	})
}

// Pin the control directory so the marker and journal checks see the same
// directory. The admin command reads it as root. Follow no links.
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
// A missing header, gap or incomplete tail cannot establish a safe rollback.
func scanKeyAdds(dir int, uid uint32, visit func(controljournal.Record) error) error {
	f, err := openKeyAddFile(dir, controljournal.FileName, uid)
	if err != nil {
		return err
	}
	defer f.Close()
	const maxRequestLine = 20 << 10 // controljournal's larger limit for window requests
	r := bufio.NewReaderSize(io.LimitReader(f, controljournal.DefaultMaxSize+1), maxRequestLine)
	var size int64
	for n := uint64(1); ; n++ {
		line, err := r.ReadSlice('\n')
		if err == io.EOF && len(line) == 0 && n > 1 {
			return nil
		}
		size += int64(len(line))
		if err != nil || size > controljournal.DefaultMaxSize {
			return fmt.Errorf("cannot read control journal line %d", n)
		}
		rec, err := controljournal.Decode(line)
		if err != nil || rec.N != n || (rec.Kind == controljournal.KindHeader) != (n == 1) ||
			(n == 2 && rec.Kind != controljournal.KindRun) ||
			(len(line) > controljournal.DefaultMaxLine && rec.Kind != controljournal.KindRequested) {
			return fmt.Errorf("invalid control journal line %d", n)
		}
		if rec.Kind == controljournal.KindKeyAdd {
			if err := visit(rec); err != nil {
				return err
			}
		}
	}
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
