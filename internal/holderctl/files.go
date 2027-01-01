package holderctl

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

var (
	// ErrLockTimeout is a lock that another command held for the whole wait.
	ErrLockTimeout = errors.New("timed out waiting for a lock: another command is in progress")
	// ErrNeverStarted is an epoch file that does not exist.
	ErrNeverStarted = errors.New("it was never started")
	// ErrNoEpoch is an epoch file without a number: the first start failed.
	ErrNoEpoch = errors.New("it has no epoch")
)

// flockWait takes the flock how (unix.LOCK_SH or LOCK_EX) on f, waiting up to
// wait for another holder to let go.
func flockWait(f *os.File, how int, wait time.Duration) error {
	deadline := time.Now().Add(wait)
	for {
		err := unix.Flock(int(f.Fd()), how|unix.LOCK_NB)
		if err == nil {
			return nil
		}
		if err != unix.EWOULDBLOCK && err != unix.EINTR {
			return err
		}
		if !time.Now().Before(deadline) {
			return ErrLockTimeout
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// OpenPrivate opens (creating it when create is set) a regular file with mode
// 0600, refusing a link, and tightens the mode of an existing file.
func OpenPrivate(path string, flag int, create bool) (*os.File, error) {
	if create {
		flag |= os.O_CREATE
	}
	f, err := os.OpenFile(path, flag|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0o600)
	if err != nil {
		return nil, err
	}
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() {
		f.Close()
		if err == nil {
			err = errors.New("not a regular file")
		}
		return nil, fmt.Errorf("%s: %w", filepath.Base(path), err)
	}
	if fi.Mode().Perm() != 0o600 {
		if err := f.Chmod(0o600); err != nil {
			f.Close()
			return nil, err
		}
	}
	return f, nil
}

// maxEpochFile bounds what is read from the epoch file.
const maxEpochFile = 32

func parseEpoch(b []byte) (uint64, error) {
	s := strings.TrimSuffix(string(b), "\n")
	if s == "" {
		return 0, nil
	}
	n, err := strconv.ParseUint(s, 10, 64)
	if err != nil || strconv.FormatUint(n, 10) != s {
		return 0, errors.New("the epoch file is damaged")
	}
	return n, nil
}

func readEpochFrom(f *os.File) (uint64, error) {
	buf := make([]byte, maxEpochFile+1)
	n, err := f.ReadAt(buf, 0)
	if err != nil && !errors.Is(err, io.EOF) {
		return 0, err
	}
	if n > maxEpochFile {
		return 0, errors.New("the epoch file is damaged")
	}
	return parseEpoch(buf[:n])
}

// ReadEpoch returns the epoch of the last start from the file path, under a
// shared lock so that a start that is writing it is waited for.
func ReadEpoch(path string, wait time.Duration) (uint64, error) {
	f, err := OpenPrivate(path, os.O_RDONLY, false)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return 0, ErrNeverStarted
		}
		return 0, err
	}
	defer f.Close()
	if err := flockWait(f, unix.LOCK_SH, wait); err != nil {
		return 0, err
	}
	n, err := readEpochFrom(f)
	if err != nil {
		return 0, err
	}
	if n == 0 {
		return 0, ErrNoEpoch
	}
	return n, nil
}

// EpochHold is an exclusive lock on the epoch file with the new epoch
// written. A start holds it until the holder has answered, so that two starts
// never take the same number and no other command reads a half-started epoch.
type EpochHold struct {
	f    *os.File
	prev uint64
	N    uint64
}

// NextEpoch increases the counter in the file path (the first epoch is 1) and
// returns the lock on it.
func NextEpoch(path string, wait time.Duration) (*EpochHold, error) {
	f, err := OpenPrivate(path, os.O_RDWR, true)
	if err != nil {
		return nil, err
	}
	if err := flockWait(f, unix.LOCK_EX, wait); err != nil {
		f.Close()
		return nil, err
	}
	prev, err := readEpochFrom(f)
	if err != nil {
		f.Close()
		return nil, err
	}
	if prev == math.MaxUint64 {
		f.Close()
		return nil, errors.New("the epoch counter is exhausted")
	}
	h := &EpochHold{f: f, prev: prev, N: prev + 1}
	if err := h.write(h.N); err != nil {
		f.Close()
		return nil, err
	}
	return h, nil
}

func (h *EpochHold) write(n uint64) error {
	if err := h.f.Truncate(0); err != nil || n == 0 {
		return err
	}
	if _, err := h.f.WriteAt([]byte(strconv.FormatUint(n, 10)+"\n"), 0); err != nil {
		return err
	}
	return h.f.Sync()
}

// Undo puts the previous number back, for a start in which no holder was
// started, so that the holder that is running for the name keeps its epoch.
func (h *EpochHold) Undo() error { return h.write(h.prev) }

// Release lets go of the lock.
func (h *EpochHold) Release() error { return h.f.Close() }
