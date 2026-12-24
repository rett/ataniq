package intake

import (
	"slices"
	"strings"

	"ataniq/internal/intake/execconfig"
)

// kindOrder is the order of the kinds when flags of one path are sorted.
var kindOrder = []FlagKind{FlagExecConfig, FlagSymlink, FlagSubmodule, FlagAliased, FlagHistory, FlagOddPath}

func kindRank(k FlagKind) int {
	if i := slices.Index(kindOrder, k); i >= 0 {
		return i
	}
	return len(kindOrder)
}

// addFlag adds f to flags. A flag of the same kind and path is not added
// twice: its reason gets the new reason after a semicolon.
func addFlag(flags []Flag, f Flag) []Flag {
	for i := range flags {
		if flags[i].Kind == f.Kind && flags[i].Path == f.Path {
			if f.Reason != "" && !strings.Contains(flags[i].Reason, f.Reason) {
				flags[i].Reason += "; " + f.Reason
			}
			return flags
		}
	}
	return append(flags, f)
}

// sortFlags sorts by path bytes and then by kind.
func sortFlags(flags []Flag) {
	slices.SortStableFunc(flags, func(a, b Flag) int {
		if c := strings.Compare(a.Path, b.Path); c != 0 {
			return c
		}
		return kindRank(a.Kind) - kindRank(b.Kind)
	})
}

// Reasons of the flags that a policy adds. See [JudgeEntry].
const (
	reasonOffList    = "not on the project's ordinary list"
	reasonExecutable = "an executable file"
	// reasonUnknownStatus is the reason for an entry whose status the
	// review's own listing never gives.
	reasonUnknownStatus = "a change of a kind the review does not list"
)

// Entry is one changed entry as [JudgeEntry] reads it: the path as git stores
// it (raw lead text), the git file modes of the two sides as numbers (0 where
// there is no entry) and the status letter of the change ('A', 'M', 'D' or
// 'T'). They are the values of one record of the review's own listing, git
// diff-tree -r -z --raw --no-renames --full-index: no rename or copy is
// detected, so a moved file is a deletion and an addition, and every id is
// full. A listing of another form (a porcelain diff, which detects renames
// and abbreviates ids) does not give such entries.
type Entry struct {
	Path             string
	OldMode, NewMode uint32
	Status           byte
}

// entry returns the entry of a change.
func (ch Change) entry() Entry {
	return Entry{Path: ch.Path, OldMode: ch.OldMode, NewMode: ch.NewMode, Status: ch.Status}
}

// JudgeEntry is the judgement of one changed entry by itself, under the three
// values of a [Request] that decide it: rules (Request.Rules), ordinary
// (Request.Ordinary, nil for no list) and strict (Request.Strict). It returns
// the flags the entry earns, in the order exec-config, symlink, submodule,
// odd-path, and ok true when there is none: the entry is ordinary by itself.
//
//   - exec-config: the path matches rules (the flag carries the rule's
//     pattern); or ordinary is not nil and returns false for the path; or
//     strict is set and the old or the new mode is an executable file. One
//     flag holds every reason that applies.
//   - symlink and submodule: by the old or the new mode.
//   - odd-path: strict is set and [OddPath] gives a reason for the path.
//
// An entry whose status is not 'A', 'M', 'D' or 'T' (a rename, a copy, or
// no status) is never ordinary: it gets exec-config ("a change of a kind the
// review does not list"), whatever else holds. The review never has one.
//
// [Inspect] judges every change of the net change with it and with nothing
// else, and so must any other listing that judges entries one by one, so
// that the two cannot disagree. What needs more than one entry (the aliases
// of a symlink, the history of the branch) is not judged here. With a zero
// Set, a nil ordinary and strict false nothing is flagged but symlinks,
// submodules and an unknown status.
func JudgeEntry(rules execconfig.Set, ordinary func(path string) bool, strict bool, e Entry) (flags []Flag, ok bool) {
	if m, ok := rules.Match(e.Path); ok {
		flags = addFlag(flags, Flag{Kind: FlagExecConfig, Path: e.Path, Pattern: m.Pattern, Reason: m.Reason})
	}
	if ordinary != nil && !ordinary(e.Path) {
		flags = addFlag(flags, Flag{Kind: FlagExecConfig, Path: e.Path, Reason: reasonOffList})
	}
	if strict && (isExecutable(e.OldMode) || isExecutable(e.NewMode)) {
		flags = addFlag(flags, Flag{Kind: FlagExecConfig, Path: e.Path, Reason: reasonExecutable})
	}
	switch e.Status {
	case 'A', 'M', 'D', 'T':
	default:
		flags = addFlag(flags, Flag{Kind: FlagExecConfig, Path: e.Path, Reason: reasonUnknownStatus})
	}
	switch {
	case e.NewMode == modeSymlink:
		flags = addFlag(flags, Flag{Kind: FlagSymlink, Path: e.Path,
			Reason: "a symlink entry can make a checkout alias an execution-config path"})
	case e.OldMode == modeSymlink:
		flags = addFlag(flags, Flag{Kind: FlagSymlink, Path: e.Path,
			Reason: "a symlink entry is changed or removed"})
	}
	if e.OldMode == modeSubmodule || e.NewMode == modeSubmodule {
		flags = addFlag(flags, Flag{Kind: FlagSubmodule, Path: e.Path,
			Reason: "a submodule entry fetches and runs other code"})
	}
	if why := OddPath(e.Path); strict && why != "" {
		// The same flag as merge mode's (addOddPathFlags), so that a review
		// in both modes holds one.
		flags = addFlag(flags, Flag{Kind: FlagOddPath, Path: e.Path,
			Reason: "the path is odd (" + why + "); the matcher does not fold it"})
	}
	return flags, len(flags) == 0
}

// isExecutable reports whether a git file mode is a regular file with an
// execute bit. Git writes 100755 for one; any other regular mode with an
// execute bit counts too.
func isExecutable(mode uint32) bool {
	return mode&0o170000 == 0o100000 && mode&0o111 != 0
}

// sortKinds sorts the flags of one path by kind.
func sortKinds(flags []Flag) {
	slices.SortStableFunc(flags, func(a, b Flag) int { return kindRank(a.Kind) - kindRank(b.Kind) })
}

// collect returns the flags of all changes, with the extra flags added, as
// the sorted Flagged list, one flag for each kind and path.
func collect(changes []Change, extra []Flag) []Flag {
	var all []Flag
	for _, ch := range changes {
		for _, f := range ch.Flags {
			all = addFlag(all, f)
		}
	}
	for _, f := range extra {
		all = addFlag(all, f)
	}
	sortFlags(all)
	return all
}
