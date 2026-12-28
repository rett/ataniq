package pushrequest

import (
	"context"
	"errors"
	"slices"
)

// A failure belongs to the commit. Only the feature that ran the jobs
// can earn a pass, and only after every request has been read.
type decision struct {
	by  map[*request]judged
	err error
}

func (s *state) failure(commit string) *refusal {
	for _, r := range s.pushedCommit(commit) {
		if st := r.failedStart(); st != nil {
			return &refusal{word: RunFailed, detail: "test", runs: r.runIDs(), failed: st.line.Failed, line: st.line}
		}
	}
	return nil
}

func (s *session) verdictOf(ctx context.Context, commit string, mine *request) (judged, error) {
	// A recovery read can predate the scans or a new attempt.
	by := map[*request]judged{}
	err := s.decide(ctx, commit, by)
	return by[mine], err
}

// errAgain means that the second listing showed what the first one did not.
var errAgain = errors.New("the runs changed while they were read")

func (s *session) decide(ctx context.Context, commit string, by map[*request]judged) error {
	for range 3 {
		if err := s.decideOnce(ctx, commit, by); !errors.Is(err, errAgain) {
			return err
		}
	}
	return notRead(ctx, "runs")
}

func (s *session) decideOnce(ctx context.Context, commit string, by map[*request]judged) error {
	state := &s.j.state
	if failed := state.failure(commit); failed != nil {
		return failed
	}
	requests := state.pushedCommit(commit)
	listed, attempts := map[string]bool{}, map[int64]int{}
	pending := false
	hold := func(r *request, err error) error {
		if !errors.Is(err, errAgain) && s.j.writable && !state.held[commit] {
			if holdErr := s.j.note(entry{Event: evHold, Nonce: r.Nonce}); holdErr != nil {
				return holdErr
			}
		}
		return err
	}
	for _, r := range requests {
		v, working, err := s.inspect(ctx, r, listed, attempts)
		if err != nil {
			return hold(r, err)
		}
		if v.word == RunFailed {
			return state.failure(commit)
		}
		by[r] = v
		pending = pending || working
	}
	if len(requests) > 0 {
		working, err := s.inspectOther(ctx, requests, attempts)
		if err != nil {
			return hold(requests[0], err)
		}
		if failed := state.failure(commit); failed != nil {
			return failed
		}
		pending = pending || working
	}
	if pending && !state.held[commit] {
		if err := s.j.note(entry{Event: evHold, Nonce: requests[0].Nonce}); err != nil {
			return err
		}
	}
	for _, r := range requests {
		v := by[r]
		if v.word != RunPassed {
			continue
		}
		if pending {
			by[r] = judged{word: RunWaits, detail: "running", held: true}
			continue
		}
		st := r.starts[len(r.starts)-1]
		if err := s.record(r, st, st.runs[0], &v); err != nil {
			return err
		}
		if state.held[commit] {
			if err := s.j.note(entry{Event: evClear, Nonce: r.Nonce}); err != nil {
				return err
			}
		}
		by[r] = v
	}
	return nil
}

// ownRuns returns the runs of the commit that its starts have.
func (s *state) ownRuns(commit string) map[int64]bool {
	own := map[int64]bool{}
	for _, r := range s.pushedCommit(commit) {
		for _, st := range r.starts {
			for _, id := range st.runs {
				own[id] = true
			}
		}
	}
	return own
}

// keepOther journals the runs of a pushed commit that none of its starts has,
// and returns all that are known.
func (s *session) keepOther(commit string, runs []ghRun) ([]int64, error) {
	requests := s.j.state.pushedCommit(commit)
	if len(requests) == 0 || s.j.state.failure(commit) != nil {
		return nil, nil
	}
	var ids []int64
	// An older request can turn out to be pushed after a newer one kept some.
	for _, r := range requests {
		if r.other != nil {
			ids = append(ids, r.other.runs...)
		}
	}
	own := s.j.state.ownRuns(commit)
	for _, run := range runs {
		if !own[run.ID] {
			ids = append(ids, run.ID)
		}
	}
	slices.Sort(ids)
	ids = slices.Compact(ids)
	keeper := requests[0]
	if len(ids) == 0 || (keeper.other != nil && slices.Equal(ids, keeper.other.runs)) {
		return ids, nil
	}
	return ids, s.j.note(entry{Event: evOther, Nonce: keeper.Nonce, Runs: ids})
}

// inspectOther reads the runs of a pushed commit that belong to none of its
// starts, on whatever branch and however they were started. It asks GitHub by
// commit, so that no run is left out because of where or when it was made. It
// reports whether one of them is still at work, and journals one that failed.
// attempts holds what was read of the runs of the starts. When this later
// listing shows more, the answer is errAgain.
func (s *session) inspectOther(ctx context.Context, requests []*request, attempts map[int64]int) (bool, error) {
	a, err := s.p.api()
	if err != nil {
		return false, err
	}
	keeper := requests[0]
	runs, readErr := a.runs(ctx, "", "", keeper.New, 0)
	again := false
	own := s.j.state.ownRuns(keeper.New)
	for _, run := range runs {
		if own[run.ID] {
			again = again || run.Attempt > attempts[run.ID]
			continue
		}
		// The listing by branch can lag behind this one.
		if st := s.j.state.latest[run.HeadBranch].owner(run); run.Event == eventStart && st != nil && st.request.New == run.HeadSHA {
			if err := s.noteRuns(st.request, st.index, []ghRun{run}); err != nil {
				return false, err
			}
			again = true
		}
	}
	// Even an incomplete listing can show a run that must not be forgotten.
	ids, err := s.keepOther(keeper.New, runs)
	if err != nil {
		return false, err
	}
	if readErr != nil {
		return false, notRead(ctx, "runs")
	}
	if again {
		return false, errAgain
	}
	pending := false
	for _, id := range ids {
		if own[id] {
			continue // It was listed late and has been judged as the run of its start.
		}
		v, err := a.judge(ctx, id, "", "", keeper.New, s.p.s.Jobs)
		if err != nil {
			return false, notRead(ctx, "runs")
		}
		if v.word == RunFailed {
			return false, s.record(keeper, keeper.other, id, &v)
		}
		pending = pending || v.word == RunWaits
	}
	return pending, nil
}

// inspect keeps the newest start's word and reports work still in progress
// separately. Even an ambiguous or superseded start can hold or fail a pass.
func (s *session) inspect(ctx context.Context, r *request, listed map[string]bool, attempts map[int64]int) (judged, bool, error) {
	if len(r.starts) == 0 && r.Kind == KindFeature {
		return judged{word: NoRun, detail: "not-started"}, false, nil
	}
	a, err := s.p.api()
	if err != nil {
		return judged{}, false, err
	}
	// One listing covers all starts of this commit on a branch. Record
	// all its candidates before judging any of them.
	if r.Kind == KindDevelop || !listed[r.Branch] {
		if _, err := s.find(ctx, a, r); err != nil {
			return judged{}, false, s.findFailed(ctx, err)
		}
		listed[r.Branch] = true
	}
	if len(r.starts) == 0 {
		v := s.missing(r.last.Time)
		return v, v.word == RunWaits, nil
	}
	var v judged
	pending := false
	for _, st := range r.starts {
		switch {
		case st.refused:
			v = st.broken()
		case len(st.runs) == 0:
			v = s.missing(st.at)
			pending = pending || v.word == RunWaits
		}
		for _, id := range st.runs {
			v, err = a.judge(ctx, id, r.event(), r.Branch, r.New, s.p.s.Jobs)
			if err != nil {
				return judged{}, false, notRead(ctx, "runs")
			}
			attempts[id] = v.newest
			pending = pending || v.word == RunWaits
			if v.word == RunFailed || (!st.many && v.word == RunBroken) {
				if err := s.record(r, st, id, &v); err != nil {
					return judged{}, false, err
				}
				if v.word == RunFailed {
					return v, false, nil
				}
			}
		}
		if st.many {
			v = st.broken()
		}
	}
	return v, pending, nil
}

// A final word discovered while checking another request still belongs to
// this request. Journal it before publishing, even if nothing will print it.
func (s *session) record(r *request, st *start, id int64, v *judged) error {
	if v.word == st.word && st.line != nil && st.line.Detail == v.detail &&
		(s.j.seen == nil || slices.Equal(st.line.Failed, v.failed)) {
		v.line = st.line
		return nil
	}
	e := entry{Event: evVerdict, Nonce: r.Nonce, Runs: []int64{id}, Word: v.word, Detail: v.detail, Failed: v.failed}
	if v.word == RunPassed || v.word == RunFailed {
		e.For = r.answer
	}
	if err := s.j.note(e); err != nil {
		return err
	}
	v.line = st.line
	s.p.step("verdict-noted")
	if s.p.results != nil && e.For != "" {
		s.p.writeResult(r.runOutcome(*v))
	}
	return nil
}
