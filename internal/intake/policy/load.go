package policy

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path/filepath"
	"reflect"

	"ataniq/internal/exchange/safefs"
)

// The owners Load wants of the policy file and of its folder: root, in every
// build but a test of this package, which changes them through its
// export_test.go only.
var (
	wantFileOwner   uint32
	wantFolderOwner uint32
)

// Load reads the policy file at path, an absolute, clean path, and parses it
// with [Parse]. It opens the folder once (safefs.OpenRoot, which refuses a
// symlink as the folder) and the file below it without following a link
// (safefs Root.Open, regular files only), and judges both by the handles it
// opened: the folder must be owned by root and not writable by its group or
// others, and so must the file. The bytes are read from the same handle, at
// most [MaxFileBytes] of them; a longer file is an error.
//
// What the owner check is: the owner the kernel reports for the open file
// and folder. It is not proof that the owner wrote it: inside a user
// namespace that maps an account to 0, that account's own files read as
// root's, and a file system mounted by that account (FUSE) can report any owner
// too. The design does not rest on it alone; the digest of the bytes
// ([Policy.Digest]) goes into the review's digest and the intake record.
//
// What is not checked: the folders above the policy's folder are resolved the
// ordinary way, links followed, and their owner and mode are not judged.
// Whoever can write one of them can make the path lead to another folder of
// root's, as whoever types the path can. Load still refuses a file or a folder
// whose reported owner is not root, or that its group or others may write; what
// a reported owner is worth is said above. The digest says which bytes were
// read.
func Load(path string) (*Policy, error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return nil, errors.New("policy: the path of the policy is not absolute and clean")
	}
	dir, name := filepath.Split(path)
	if name == "" {
		return nil, errors.New("policy: the path of the policy names no file")
	}
	root, err := safefs.OpenRoot(filepath.Clean(dir))
	if err != nil {
		return nil, fmt.Errorf("policy: open the folder: %w", err)
	}
	defer root.Close()
	dfi, err := root.Lstat(".")
	if err != nil {
		return nil, fmt.Errorf("policy: look at the folder: %w", err)
	}
	if err := checkOwned("folder", dfi, wantFolderOwner); err != nil {
		return nil, err
	}
	f, err := root.Open(name)
	if err != nil {
		return nil, fmt.Errorf("policy: open the file: %w", err)
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, fmt.Errorf("policy: look at the file: %w", err)
	}
	if !fi.Mode().IsRegular() {
		return nil, errors.New("policy: the policy is not a regular file")
	}
	if err := checkOwned("file", fi, wantFileOwner); err != nil {
		return nil, err
	}
	data, err := io.ReadAll(io.LimitReader(f, MaxFileBytes+1))
	if err != nil {
		return nil, fmt.Errorf("policy: read the file: %w", err)
	}
	if len(data) > MaxFileBytes {
		return nil, fmt.Errorf("policy: the file has more than %d bytes", MaxFileBytes)
	}
	return Parse(data)
}

// checkOwned refuses fi unless its owner is want and its group and others
// cannot write it.
func checkOwned(what string, fi fs.FileInfo, want uint32) error {
	uid, ok := ownerUID(fi)
	switch {
	case !ok:
		return fmt.Errorf("policy: the owner of the %s cannot be read", what)
	case uid != want:
		return fmt.Errorf("policy: the %s is owned by uid %d, not %d", what, uid, want)
	case fi.Mode().Perm()&0o022 != 0:
		return fmt.Errorf("policy: the %s is writable by its group or others (mode %04o)", what, fi.Mode().Perm())
	}
	return nil
}

// ownerUID returns the owner from a FileInfo's Sys value, read by field name:
// the value is a *syscall.Stat_t for an open file and the *unix.Stat_t of
// safefs for its Lstat, and both have Uid.
func ownerUID(fi fs.FileInfo) (uint32, bool) {
	v := reflect.ValueOf(fi.Sys())
	if v.Kind() == reflect.Pointer && !v.IsNil() {
		v = v.Elem()
	}
	if v.Kind() != reflect.Struct {
		return 0, false
	}
	f := v.FieldByName("Uid")
	if !f.IsValid() || !f.CanUint() {
		return 0, false
	}
	return uint32(f.Uint()), true
}
