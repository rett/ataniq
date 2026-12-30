// Package clonecheck is the one list of what a lead's clone must not hold
// before git serves it: the check that the owner side makes before it starts
// the serving side, and that the serving side makes again on the clone it
// serves.
//
// [Check] refuses, with an error that matches [ErrHostile], a clone where:
//   - ".git" is not a real folder (a ".git" file would point git somewhere
//     else) or ".git/objects" is not;
//   - ".git/objects/info/alternates" or ".git/objects/info/http-alternates"
//     exists, as a file, symlink or anything else;
//   - ".git/commondir", ".git/gitdir" or ".git/shallow" exists.
//
// It reads through a [safefs.Root], so it follows no symlink. It reads no
// content of the clone, and its error text is a reason in fixed words: no
// path, name or byte of the clone. A lead that can write the clone can race
// the check; it refuses the obvious cases and fails early with a clear
// reason.
package clonecheck

import (
	"errors"
	"io/fs"

	"ataniq/internal/exchange/safefs"
)

// ErrHostile matches every refusal of [Check].
var ErrHostile = errors.New("clonecheck: the clone is hostile")

// hostile is a refusal: its text is the reason alone.
type hostile string

func (h hostile) Error() string        { return string(h) }
func (h hostile) Is(target error) bool { return target == ErrHostile }

// Check checks the clone at the relative name clone below root ("." when
// root is the clone itself). It returns nil for a clone that passes, and
// otherwise an error that matches [ErrHostile] and whose text is the reason.
func Check(root *safefs.Root, clone string) error {
	base := clone + "/.git"
	for _, f := range []struct{ rel, what string }{
		{base, "the .git folder of the clone"},
		{base + "/objects", "the object folder of the clone"},
	} {
		fi, err := root.Lstat(f.rel)
		if err != nil {
			return hostile(f.what + " is missing or cannot be checked")
		}
		if !fi.IsDir() {
			return hostile(f.what + " is not a real folder")
		}
	}
	for _, f := range []struct{ rel, has, unknown string }{
		{base + "/objects/info/alternates", "the clone has an alternates file", "the clone cannot be checked for an alternates file"},
		{base + "/objects/info/http-alternates", "the clone has an http-alternates file", "the clone cannot be checked for an http-alternates file"},
		{base + "/commondir", "the clone has a commondir file", "the clone cannot be checked for a commondir file"},
		{base + "/gitdir", "the clone has a gitdir file", "the clone cannot be checked for a gitdir file"},
		{base + "/shallow", "the clone is shallow", "the clone cannot be checked for a shallow file"},
	} {
		_, err := root.Lstat(f.rel)
		switch {
		case err == nil:
			return hostile(f.has)
		case !errors.Is(err, fs.ErrNotExist):
			// A symlink on the way, a file where a folder should be, or a
			// folder that cannot be read: the absence cannot be shown.
			return hostile(f.unknown)
		}
	}
	return nil
}
