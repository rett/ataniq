package mirror

import (
	"fmt"

	"ataniq/internal/exchange/clonecheck"
	"ataniq/internal/exchange/safefs"
)

// hostile returns an error that matches [ErrHostileTree] and carries a reason
// in fixed words.
func hostile(reason string) error { return fmt.Errorf("%w: %s", ErrHostileTree, reason) }

// checkLeadTree is the owner-side check of a lead's clone, before any
// sandbox or git is started. It starts from a handle on the state root, which
// the owner owns, and follows no symlink. It returns an error that matches
// [ErrHostileTree] when:
//   - "leads", "leads/<role>" and "leads/<role>/tree", the clone's folder,
//     are not each a real folder;
//   - ".git" in the clone is not a real folder (a ".git" file would point git
//     somewhere else) or ".git/objects" is not;
//   - ".git/objects/info/alternates" or ".git/objects/info/http-alternates"
//     exists, as a file, symlink or anything else;
//   - ".git/commondir", ".git/gitdir" or ".git/shallow" exists.
//
// The checks inside the clone, from ".git" on, are [clonecheck.Check], the
// list that the serving side checks again on the clone it serves.
//
// Nothing in the clone is read by content, and no path inside the clone is
// returned or handed on: the only lead path that goes anywhere is the clone's
// root folder.
//
// A running lead can race this check: it can write the clone at any time, so
// a file may appear or a folder may be swapped right after the check. It is
// a refusal of the obvious cases and a way to fail early with a clear reason.
// What the owner relies on is the sandbox, which serves the clone with no
// network and read-only, and the checks on what arrives in the staging
// repository: git copies the objects into the pack, whatever alternates the
// clone had, and the staging repository is checked before the mirror is
// touched.
func checkLeadTree(stateRoot, role string) error {
	root, err := safefs.OpenRoot(stateRoot)
	if err != nil {
		return fmt.Errorf("mirror: the state root: %w", err)
	}
	defer root.Close()
	base := "leads/" + role + "/tree"
	for _, f := range []struct{ rel, what string }{
		{"leads", "the folder leads"},
		{"leads/" + role, "the lead's folder"},
		{base, "the lead's clone"},
	} {
		fi, err := root.Lstat(f.rel)
		if err != nil {
			return hostile(f.what + " is missing or cannot be checked")
		}
		if !fi.IsDir() {
			return hostile(f.what + " is not a real folder")
		}
	}
	// The clone's own list is the serving side's too.
	if err := clonecheck.Check(root, base); err != nil {
		return hostile(err.Error())
	}
	return nil
}
