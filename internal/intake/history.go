package intake

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"ataniq/internal/exchange/leadtext"
	"ataniq/internal/intake/execconfig"
)

// historyFactor is how many times MaxPaths the commit-by-commit listing may
// have records.
const historyFactor = 4

// seen is what the commits of the branch did to one path.
type seen struct {
	match     *execconfig.Match
	symlink   bool
	submodule bool
	// aliases are the symlinks that make the path an execution-config path
	// under another name.
	aliases []link
	// offList is set when the request has an ordinary list and the path is
	// not on it; executable when the request is strict and the entry was an
	// executable file on a side of some commit's change.
	offList, executable bool
}

// historyFlags returns the history-only flags. It lists the change of every
// commit of the branch against each of its parents (diff-tree -m, so a merge
// commit counts once for each parent), and for a merge commit it keeps only
// the paths that differ from every parent, as git's combined diff does. A
// path that equals one parent was brought in by that parent: a commit of
// the branch that carries it has it in its own change, and upstream's own
// change is not the lead's. A path that was execution config, a
// symlink or a submodule entry in the change of some commit, and that is not
// in the net change, was added and removed again, or changed and changed back,
// inside the branch. What the commits did to it enters upstream history and the
// net change does not show it, so it needs a sign-off. A
// path that is in the net change gets the flag too when it was a symlink or a
// submodule entry in a commit and is neither at the tip: the net change then
// does not show it. A path that lies at or below the target of an aliasing
// symlink (see aliasFlags) counts as execution config too, and the reason
// names the symlink. The aliases are those of the base's tree and of the
// tip's tree together: a symlink that the branch removed or retargeted still
// stood for its folder in the commits before that.
//
// Under a policy the same holds for a path that is not on the request's
// ordinary list and, in a strict review, for an executable file: such a path
// counts as execution config. A path of the net change that was an
// executable file in a commit and is none on either side of the net change
// gets the flag too, as a symlink does.
//
// In a strict review and in merge mode, where an odd path of the net change
// gets the flag odd-path, a path that [OddPath] has a reason for and that is
// not in the net change gets the history-only flag as well. The kind is
// history-only and not odd-path, since it says that the net change does not
// show the path. A path that is in the net change has its odd-path flag there
// and gets nothing here for its name, no words in the reason of another flag
// either.
func (r *runner) historyFlags(ctx context.Context, req Request, aliases *aliasSet, commits []Commit, changes []Change, lim Limits) ([]Flag, error) {
	rules := req.Rules
	if len(commits) == 0 {
		return nil, nil
	}
	var in bytes.Buffer
	headers := 0
	parents := make(map[string]int, len(commits))
	for _, c := range commits {
		in.WriteString(c.ID + "\n")
		headers += max(len(c.Parents), 1)
		parents[c.ID] = len(distinct(c.Parents))
	}
	records := historyFactor * lim.MaxPaths
	sink := newCapture(2*records+headers, maxFieldBytes, "paths in the commits")
	_, err := r.git(ctx, []string{
		"diff-tree", "--stdin", "-m", "-r", "-z", "--raw", "--no-renames", "--root",
		"--no-ext-diff", "--no-textconv", "--full-index",
	}, &in, capFor(int64(records+headers)*bytesPerRecord), sink)
	if err != nil {
		return nil, err
	}
	recs, err := parseRaw(sink.buf, true)
	if err != nil {
		return nil, err
	}
	recs, err = differsFromEveryParent(recs, parents)
	if err != nil {
		return nil, err
	}
	hist := map[string]*seen{}
	for _, rec := range recs {
		s := hist[rec.path]
		if s == nil {
			s = &seen{}
			hist[rec.path] = s
		}
		if m, ok := rules.Match(rec.path); ok && s.match == nil {
			s.match = &m
		}
		if s.aliases == nil {
			s.aliases = aliases.reaching(rec.path)
		}
		if rec.oldMode == modeSymlink || rec.newMode == modeSymlink {
			s.symlink = true
		}
		if rec.oldMode == modeSubmodule || rec.newMode == modeSubmodule {
			s.submodule = true
		}
		if req.Ordinary != nil && !s.offList && !req.Ordinary(rec.path) {
			s.offList = true
		}
		if req.Strict && (isExecutable(rec.oldMode) || isExecutable(rec.newMode)) {
			s.executable = true
		}
	}
	net := make(map[string]Change, len(changes))
	for _, ch := range changes {
		net[ch.Path] = ch
	}
	paths := make([]string, 0, len(hist))
	for p := range hist {
		paths = append(paths, p)
	}
	slices.Sort(paths)
	var flags []Flag
	for _, p := range paths {
		s := hist[p]
		ch, inNet := net[p]
		odd := ""
		if !inNet && (req.Strict || req.Merge) {
			odd = OddPath(p)
		}
		if !(s.match != nil || s.symlink || s.submodule || len(s.aliases) > 0 || s.offList || s.executable || odd != "") {
			continue
		}
		var parts []string
		f := Flag{Kind: FlagHistory, Path: p}
		if s.match != nil {
			f.Pattern = s.match.Pattern
			parts = append(parts, "execution config ("+s.match.Reason+")")
		}
		if s.offList {
			parts = append(parts, "execution config ("+reasonOffList+")")
		}
		if s.executable {
			parts = append(parts, "execution config ("+reasonExecutable+")")
		}
		for _, l := range s.aliases {
			if f.Pattern == "" {
				f.Pattern = l.pattern
			}
			parts = append(parts, fmt.Sprintf("reached through the symlink %s (%s), which points at %s",
				leadtext.EscapeName(l.path), l.reason, leadtext.EscapeName(l.targetText())))
		}
		if s.symlink {
			parts = append(parts, "a symlink entry")
		}
		if s.submodule {
			parts = append(parts, "a submodule entry")
		}
		if odd != "" {
			parts = append(parts, "an odd path ("+odd+")")
		}
		switch {
		case !inNet:
			f.Reason = "added and removed again, or changed and changed back, inside the branch, " +
				"so it enters history and the net change does not show it: " +
				strings.Join(parts, ", ")
		case (s.symlink || s.submodule) && !hasKind(ch.Flags, FlagSymlink) && !hasKind(ch.Flags, FlagSubmodule):
			f.Reason = "was a symlink or submodule entry inside the branch and is not one at its tip: " +
				strings.Join(parts, ", ")
		case s.executable && !isExecutable(ch.OldMode) && !isExecutable(ch.NewMode):
			f.Reason = "was an executable file inside the branch and is none on either side of the net change: " +
				strings.Join(parts, ", ")
		default:
			continue
		}
		flags = append(flags, f)
	}
	return flags, nil
}

// distinct returns the ids of ids without repeats.
func distinct(ids []string) []string {
	var out []string
	for _, id := range ids {
		if !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	return out
}

// differsFromEveryParent drops, for each merge commit, the records of the
// paths that do not differ from every parent. The -m output has one record
// for a path for each parent that the merge's entry differs from, so a path
// is kept when it has as many records as the commit has distinct parents.
// Other commits keep all records. parents maps a commit id to its number of
// distinct parents.
func differsFromEveryParent(recs []rawRecord, parents map[string]int) ([]rawRecord, error) {
	type key struct{ commit, path string }
	count := map[key]int{}
	for _, rec := range recs {
		n, ok := parents[rec.commit]
		if !ok {
			return nil, errors.New("intake: unexpected output of git diff-tree")
		}
		if n > 1 {
			count[key{rec.commit, rec.path}]++
		}
	}
	kept := recs[:0:0]
	for _, rec := range recs {
		if n := parents[rec.commit]; n > 1 && count[key{rec.commit, rec.path}] < n {
			continue
		}
		kept = append(kept, rec)
	}
	return kept, nil
}

func hasKind(flags []Flag, kind FlagKind) bool {
	for _, f := range flags {
		if f.Kind == kind {
			return true
		}
	}
	return false
}
