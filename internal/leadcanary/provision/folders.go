//go:build linux && ataniq_canary

package provision

import (
	"io/fs"

	"ataniq/internal/leadsandbox/safefile"
	"ataniq/internal/managedprovision"
)

// The code that makes a folder or a file by handle lives in
// internal/managedprovision, which the managed provisioning shares; the names
// below are the canary provisioning's own and each is a call into it, so that
// the messages and the checks are the same in both.

// dirMode and the file modes provisioning gives. Every folder is 0700; a file
// the lead reads is 0600, the guard hook's executable 0500 and the
// managed-settings copy 0400.
const (
	dirMode = managedprovision.DirMode
)

// area is a folder opened by handle, with the absolute path it is known by in
// messages. Every lookup is beneath the handle and follows no symbolic link;
// nothing is looked up by its name from outside.
type area struct {
	root *safefile.Root
	base string // absolute path, for messages only
	log  func(string)
}

// shared is the same area as the shared package holds it.
func (a *area) shared() *managedprovision.Area {
	return &managedprovision.Area{Root: a.root, Base: a.base, Log: a.log}
}

// at returns the absolute path of rel, for messages.
func (a *area) at(rel string) string { return a.shared().At(rel) }

// owned reports whether the caller owns the entry.
func owned(info safefile.Info) bool { return managedprovision.Owned(info) }

// checkFolder reports why info is not a folder provisioning accepts: a real
// folder of the caller with mode 0700 exactly. It returns "" for one that is.
func checkFolder(info safefile.Info) string { return managedprovision.CheckFolder(info) }

// lookFolder is the look before a folder is made: it returns whether rel
// exists, and an error when something is there that is not a folder
// provisioning accepts (a symbolic link in any component included).
func (a *area) lookFolder(rel string) (bool, error) { return a.shared().LookFolder(rel) }

// lookAbsent is the look before a file is made: nothing may be there, a
// symbolic link included.
func (a *area) lookAbsent(rel string) error { return a.shared().LookAbsent(rel) }

// dir makes the folder rel with mode 0700, or keeps one that is there and is
// as provisioning would make it. Its parent must exist or be made by an
// earlier call: callers go top down so that each folder is checked and
// reported.
func (a *area) dir(rel string) error { return a.shared().Dir(rel) }

// file makes the regular file rel with data and the mode, exclusively: it
// never replaces anything and never follows a link. The mode is checked on the
// result, because the umask may have cleared bits.
func (a *area) file(rel string, data []byte, mode fs.FileMode) error {
	return a.shared().File(rel, data, mode)
}

// empty reports that the folder rel holds nothing; a folder that is not there
// is empty. A name is returned for one that is not.
func (a *area) empty(rel string) (string, error) { return a.shared().Empty(rel) }

func (a *area) say(line string) {
	if a.log != nil {
		a.log(line)
	}
}
