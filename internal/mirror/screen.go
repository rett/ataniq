package mirror

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"ataniq/internal/exchange/gitenv"
	"ataniq/internal/exchange/sandboxplan"
)

// ErrRemotePlan is returned by a remote fetch ([FetchRequest.Remote]) whose
// sandbox plan names the lead's clone on this host: as the repository path,
// or as an element of the upload-pack argv or of the measure argv. A remote
// fetch reaches a source that the caller cannot see, so a plan that points at
// the host's clone is not a remote plan. It is returned before any command
// of the fetch starts, and the error text says which part of the plan named
// the clone.
var ErrRemotePlan = errors.New("mirror: a remote fetch was given a plan that names the lead's clone on this host")

// Screen judges what arrived in the staging repository before it moves into
// the mirror: step 7 of [Mirror.Fetch]. It takes plain values only, so that
// the package that implements it need not import this one.
//
// git is the mirror's git. gitDir is the staging repository, a bare
// repository that has the mirror's objects as its alternate; a screen reads
// it and writes nothing. refNames are the full names of the refs of the
// staging repository, sorted by name: each is under the lead's namespace,
// refs/leads/<role>/heads/<branch>, mapped by the fetch's refspec from the
// lead's refs/heads/<branch>, and has passed the name and type checks of
// step 7. The branch part is lead text: escape a name before it is shown.
// tips holds the object id of each, at the same index. known are the
// object ids of every ref that the mirror held before the fetch, in all
// namespaces, sorted and without repeats, so that what this fetch brings new
// is what is reachable from a tip and from none of known.
//
// A nil error lets the fetch go on to the move. Any other error refuses the
// fetch: it returns an error that matches [ErrRefused] and wraps the screen's
// own error, and the mirror is unchanged. The screen's error text becomes a
// part of the fetch's error, so it must hold no raw lead text.
//
// Check runs while the fetch holds the mirror's lock, so no other fetch into
// the mirror can start until it returns. ctx carries the fetch's time limit,
// but the fetch cannot stop a screen: the limit covers the screen only as far
// as the screen honours ctx, and a screen that ignores it holds the fetch and
// the lock for as long as it runs. A screen must return when ctx ends; an
// error after the end of ctx is returned as the fetch's time limit or as the
// screen's error, as for the other runs of the step, and not as a refusal.
type Screen interface {
	Check(ctx context.Context, git gitenv.Git, gitDir string, refNames, tips, known []string) error
}

// screen runs the request's screen on the staging repository: staged are its
// refs, sorted by name, and before is the snapshot of the mirror taken before
// the fetch. A refusal matches [ErrRefused] and wraps the screen's error. An
// error after ctx ended is returned as it is, for the caller's timedOut.
func (m *Mirror) screen(ctx context.Context, s Screen, st *staging, before, staged []record) error {
	refNames := make([]string, 0, len(staged))
	tips := make([]string, 0, len(staged))
	for _, r := range staged {
		refNames = append(refNames, r.Name)
		tips = append(tips, r.ID)
	}
	known := make([]string, 0, len(before))
	for _, r := range before {
		known = append(known, r.ID)
	}
	slices.Sort(known)
	known = slices.Compact(known)
	if err := s.Check(ctx, m.git, st.path, refNames, tips, known); err != nil {
		if ctx.Err() != nil {
			return err
		}
		return fmt.Errorf("%w: the screen refused what arrived: %w", ErrRefused, err)
	}
	return nil
}

// checkRemotePlan refuses a plan for a remote fetch that names the lead's
// clone, tree, on this host: as the repository path, or as an element of the
// upload-pack argv or of the measure argv. The comparison is of the strings
// as they are.
func checkRemotePlan(plan sandboxplan.ServePlan, tree string) error {
	switch {
	case plan.Repository == tree:
		return fmt.Errorf("%w: the repository path is the clone's", ErrRemotePlan)
	case slices.Contains(plan.UploadPack, tree):
		return fmt.Errorf("%w: the upload-pack command names the clone", ErrRemotePlan)
	case slices.Contains(plan.Measure.Argv, tree):
		return fmt.Errorf("%w: the measure command names the clone", ErrRemotePlan)
	}
	return nil
}
