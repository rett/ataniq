package pushrequest

import (
	"context"
	"errors"
)

// This file is the third effect: the branch of a feature goes away on GitHub
// once its merge is in develop there. It comes after the push of develop is
// noted, and nothing that happens here changes the outcome of that push.

// The details of branch-deleted and branch-kept.
const (
	dropGone     = "already-gone"   // it was not there before anything was sent
	dropNotRead  = "not-read"       // GitHub could not be read, nothing was sent
	dropUnclear  = "unclear"        // the deletion was tried and not read back
	dropOther    = "other-commit"   // the branch is not at head
	dropNotMade  = "not-made"       // it was tried and the branch is still at head
	dropLater    = "later-push"     // this program pushed more to it after head
	dropNotOurs  = "not-pushed"     // this program did not push it
	dropAsked    = "request-open"   // a request for the branch waits
	dropNotThere = "not-in-develop" // GitHub's develop does not hold the merge
)

// dropping reports whether a deletion was announced and its end is not known.
func (r *request) dropping() bool { return r.drop != nil && r.drop.Event == evDrop }

// dropOutcome is what the newest line about the branch of the merged feature
// says. The outcome names that branch, and as new the commit that it was at.
func (r *request) dropOutcome(noted bool) Outcome {
	o := Outcome{Kind: r.Kind, Nonce: r.answer, Branch: r.Feature, New: r.Head, Noted: noted,
		Word: BranchKept, Detail: r.drop.Detail, Origin: r.drop.Origin, line: r.drop}
	switch r.drop.Event {
	case evDrop:
		o.Detail = dropUnclear
	case evDropped:
		o.Word = BranchDeleted
	}
	return o
}

// dropMerged deletes the feature branch of a pushed merge on GitHub, when every
// condition of whyKeep holds, and gives out what became of it. An earlier
// deletion that is open is first looked for. Without try nothing is sent: only
// such an open one gets its end. A deletion that is done is only said again,
// and one that was not made is tried again with every condition read anew.
//
// A sign-in or journal error stops the command.
func (s *session) dropMerged(ctx context.Context, r *request, try bool) error {
	switch {
	case r.Kind != KindDevelop:
		return nil
	case r.drop != nil && r.drop.Event == evDropped:
		return s.p.say(r.dropOutcome(true))
	case !try && !r.dropping():
		return nil
	}
	heads, err := s.far(ctx, r.Feature, developBranch)
	if err != nil {
		return s.dropUnread(r, err)
	}
	switch origin := heads[r.Feature]; {
	case origin == noneID && r.dropping():
		return s.noteDrop(r, evDropped, "", origin)
	case origin == noneID:
		return s.noteDrop(r, evDropped, dropGone, origin)
	case origin != r.Head:
		return s.noteDrop(r, evKept, dropOther, origin)
	case !try:
		return s.noteDrop(r, evKept, dropNotMade, origin)
	}
	why, err := s.whyKeep(ctx, r, heads[developBranch])
	if err != nil {
		return s.dropUnread(r, err)
	}
	if why != "" {
		return s.noteDrop(r, evKept, why, r.Head)
	}
	return s.drop(ctx, r)
}

// whyKeep returns the detail that says why the branch must stay, or "". The
// caller has read that GitHub's branch stands at head, and develop there.
func (s *session) whyKeep(ctx context.Context, r *request, develop string) (string, error) {
	switch s.j.state.tips[r.Feature] {
	case r.Head:
	case "":
		return dropNotOurs, nil
	default:
		return dropLater, nil
	}
	for _, q := range s.j.state.order {
		if q.Kind != KindFeature || q.Branch != r.Feature || !q.waits() {
			continue
		}
		// A refused request that a later one overtook has nothing left to send:
		// head holds its commit. One whose push was tried always counts.
		overtaken := false
		if !q.open {
			var err error
			if overtaken, err = s.w.isCommit(ctx, q.New); err == nil && overtaken {
				overtaken, err = s.w.contains(ctx, r.Head, q.New)
			}
			if err != nil {
				return "", err
			}
		}
		if !overtaken {
			return dropAsked, nil
		}
	}
	if develop == r.New {
		return "", nil
	}
	if develop == noneID {
		return dropNotThere, nil
	}
	develop, err := s.fetchDevelop(ctx)
	if err != nil {
		return "", err
	}
	in, err := s.w.contains(ctx, develop, r.New)
	if err != nil {
		return "", err
	}
	if !in {
		return dropNotThere, nil
	}
	return "", nil
}

// drop makes the deletion. Like a push it counts only when GitHub shows it.
func (s *session) drop(ctx context.Context, r *request) error {
	p := s.p
	token, err := s.gitToken(ctx)
	if err != nil {
		return s.dropUnread(r, err)
	}
	cmd, err := s.w.git.DeleteFeature(s.w.gitDir, p.from, token, "refs/heads/"+r.Feature, r.Head)
	if err != nil {
		return err
	}
	if err := s.j.note(entry{Event: evDrop, Nonce: r.Nonce, Branch: r.Feature, Old: r.Head}); err != nil {
		return err
	}
	p.step("delete-noted")
	_, sent := s.w.remote(ctx, "push", cmd, nil)
	p.step("delete-made")
	origin := s.readBack(ctx, r.Feature, noneID, sent)
	p.step("delete-read")
	switch origin {
	case "":
		return p.say(r.dropOutcome(false))
	case noneID:
		return s.noteDrop(r, evDropped, "", origin)
	case r.Head:
		return s.noteDrop(r, evKept, dropNotMade, origin)
	}
	return s.noteDrop(r, evKept, dropOther, origin)
}

// noteDrop writes the line about the branch, unless the newest one says the
// same, and gives it out.
func (s *session) noteDrop(r *request, event, detail, origin string) error {
	same := r.drop != nil && r.drop.Event == event && r.drop.Detail == detail && r.drop.Origin == origin
	if !same {
		if err := s.j.note(entry{Event: event, Nonce: r.Nonce, Branch: r.Feature, Detail: detail, Origin: origin, For: r.answer}); err != nil {
			return err
		}
		s.p.step("delete-told")
	}
	return s.p.say(r.dropOutcome(same))
}

// dropUnread gives out that GitHub could not be read. Nothing is noted, so an
// open deletion stays open. Any other error is returned.
func (s *session) dropUnread(r *request, err error) error {
	var unread *refusal
	if !errors.As(err, &unread) {
		return err
	}
	if r.dropping() {
		return s.p.say(r.dropOutcome(true))
	}
	return s.p.say(Outcome{Kind: r.Kind, Nonce: r.answer, Branch: r.Feature, New: r.Head, Word: BranchKept, Detail: dropNotRead})
}
