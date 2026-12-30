package pushrequest

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"ataniq/internal/intake/execconfig"
	"ataniq/internal/intake/policy"
	"ataniq/internal/mirror"
)

// This file says which files wait for the owner and which are only shown to
// the reviewer. Both are named by patterns of the project's intake policy, and
// package execconfig, which matches them for the policy, matches them here.

// workflows is judged whatever the settings say.
const workflows = "/.github/"

// protected holds the rules of one start.
type protected struct {
	// judged are the files of check i: workflows and judged_paths.
	judged execconfig.Set
	// ownerFirst are all owner-first files of the policy, those that are built
	// into every policy included.
	ownerFirst execconfig.Set
}

// judgedSet returns the rules of check i for the patterns of the settings.
func judgedSet(patterns []string) (execconfig.Set, error) {
	return execconfig.Set{}.With(append([]string{workflows}, patterns...))
}

// protect reads the intake policy and holds judged_paths against it. A start
// that judges paths calls it before anything else is done.
func (p *Program) protect() error {
	load := p.LoadPolicy
	if load == nil {
		load = policy.Load
	}
	pol, err := load(p.s.Policy)
	if err != nil {
		return fmt.Errorf("the intake policy: %w", err)
	}
	if pol.Project() != p.s.Project || pol.Role() != p.s.Role {
		return errors.New("the intake policy is for another project or role than the settings")
	}
	own := map[string]bool{}
	for _, r := range pol.OwnerFirst().Rules() {
		if r.Source == execconfig.SourceProject {
			own[r.Pattern] = true
		}
	}
	for _, pattern := range p.s.JudgedPaths {
		if !own[pattern] {
			return fmt.Errorf("judged_paths holds %q, which is not an owner_first pattern of the intake policy", pattern)
		}
	}
	judged, err := judgedSet(p.s.JudgedPaths)
	if err != nil {
		return fmt.Errorf("judged_paths: %w", err)
	}
	p.rules = protected{judged: judged, ownerFirst: pol.OwnerFirst()}
	return nil
}

// files returns every file of a commit by its path.
func (s *session) files(ctx context.Context, id string) (map[string]treeEntry, error) {
	all, err := s.w.tree(ctx, id, true, maxListing)
	if err != nil {
		return nil, err
	}
	files := make(map[string]treeEntry, len(all))
	for _, e := range all {
		files[e.path] = e
	}
	return files, nil
}

// split sorts the paths at which two commits differ, also where only one of
// them has a file: those that check i judges, and the other owner-first ones.
func (r protected) split(mine, theirs map[string]treeEntry) (judged, others []string) {
	add := func(path string) {
		if _, ok := r.judged.Match(path); ok {
			judged = append(judged, path)
		} else if _, ok := r.ownerFirst.Match(path); ok {
			others = append(others, path)
		}
	}
	for path, e := range mine {
		if theirs[path] != e {
			add(path)
		}
	}
	for path := range theirs {
		if _, ok := mine[path]; !ok {
			add(path)
		}
	}
	slices.Sort(judged)
	slices.Sort(others)
	return judged, others
}

// lookLocal finds the files for the reviewer without a network: against the
// commit that a merge names as GitHub's develop, or against develop as this
// machine knows it. It refuses nothing. When there is nothing to compare with,
// or the tree is one that check i will refuse, the outcome has no such list.
func (s *session) lookLocal(ctx context.Context) error {
	develop := s.req.Old
	if s.req.Kind != KindDevelop {
		name, err := mirror.UpstreamRef(developBranch)
		if err != nil {
			return err
		}
		if develop, err = resolve(ctx, s.m, name); err != nil || develop == "" {
			return err
		}
	}
	var trees [2]map[string]treeEntry
	for i, id := range []string{s.req.New, develop} {
		var err error
		if trees[i], err = s.files(ctx, id); errors.Is(err, errPathTwice) {
			return nil
		} else if err != nil {
			return err
		}
	}
	_, others := s.p.rules.split(trees[0], trees[1])
	s.p.forReview = showFiles(develop, others)
	return nil
}

// Files are the owner-first files that a change touches and that check i does
// not judge, for the operator and the reviewer.
type Files struct {
	// Develop is the commit that the pushed one was compared with.
	Develop string `json:"develop"`
	Count   int    `json:"count"`
	// Paths are in the form of showPath, at most maxShownPaths of them.
	Paths []string `json:"paths,omitempty"`
	// Cut says that a path is missing in Paths or not there to its end.
	Cut bool `json:"cut,omitempty"`
}

func showFiles(develop string, paths []string) *Files {
	f := &Files{Develop: develop, Count: len(paths), Cut: len(paths) > maxShownPaths}
	for _, p := range paths[:min(len(paths), maxShownPaths)] {
		shown, whole := fitPath(p)
		f.Paths, f.Cut = append(f.Paths, shown), f.Cut || !whole
	}
	return f
}
