package seatkeys

import (
	"errors"
	"os"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// This file holds what the key file borrowed from the journal's store while it
// lived in package ownerjournal: the errors of a store, the checks of a private
// file and the lock. They are this package's own values and copies of the
// store's code; ownerjournal keeps its own, and its key-file wrappers map these
// errors onto its names.

// The errors of [OpenKeys] and of a closed list, found with errors.Is. They
// mean what the same names mean in the journal's store.
var (
	// ErrLocked says that the list is open elsewhere, in this process or in
	// another, or that another OpenKeys is creating it right now. OpenKeys
	// refuses at once and does not wait.
	ErrLocked = errors.New("seatkeys: the store is open elsewhere")
	// ErrNotPrivate says that the file, its head, or their folder belongs to
	// another user, can be reached by the group or by others, or is not a
	// plain file or folder.
	ErrNotPrivate = errors.New("seatkeys: the file or its folder is not private")
	// ErrDamaged says that the file is not a whole list: it is empty, cut
	// short, of another kind, or a record in it is changed or missing.
	ErrDamaged = errors.New("seatkeys: the store is damaged")
	// ErrClosed says that the list was closed.
	ErrClosed = errors.New("seatkeys: the store is closed")
	// ErrUncertain says that a write returned an error, so it is not known
	// whether the record is in the file, and that the list refuses every
	// later call until it is closed and opened again.
	ErrUncertain = errors.New("seatkeys: a write may or may not have been made; reopen the store")
)

// euid is the user the files must belong to: the process's effective user.
// A test puts another number in it to stand in for files of another owner.
var euid = os.Geteuid

// private reports whether info is the user's own and closed to the group
// and to others.
func private(info os.FileInfo) bool {
	st, ok := info.Sys().(*syscall.Stat_t)
	return ok && st.Uid == uint32(euid()) && info.Mode().Perm()&0o077 == 0
}

// privateFile reports whether info is a plain file of the user with mode
// 0600 and one name.
func privateFile(info os.FileInfo) bool {
	return info.Mode().IsRegular() && private(info) && info.Mode().Perm() == 0o600 &&
		info.Sys().(*syscall.Stat_t).Nlink == 1
}

// errRetry says that the file appeared while a new one was being made.
var errRetry = errors.New("seatkeys: the file appeared meanwhile")

func flock(f *os.File) error {
	err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB)
	if errors.Is(err, unix.EWOULDBLOCK) {
		return ErrLocked
	}
	return err
}

// errNoTime refuses a record without a time.
var errNoTime = errors.New("seatkeys: an entry needs a time")

// validTime reports whether t can be the time of a record: not the zero
// time, and inside the years a count of nanoseconds can hold.
func validTime(t time.Time) bool {
	return !t.IsZero() && t.Year() >= 1970 && t.Year() <= 2200
}
