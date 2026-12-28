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

// errAgain means that a new candidate or a newer attempt overtook the reading.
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
	listed := map[string]bool{}
	pending := false
	hold := func(r *request, err error) error {
		if s.j.writable && !state.held[commit] {
			if holdErr := s.j.note(entry{Event: evHold, Nonce: r.Nonce}); holdErr != nil {
				return holdErr
			}
		}
		return err
	}
	for _, r := range requests {
		v, working, err := s.inspect(ctx, r, listed)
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
		working, err := s.inspectOther(ctx, requests)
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

// saw keeps the newest attempt of each run that any answer named. A later
// answer that knows less is not the state of the run.
func (s *session) saw(runs ...ghRun) {
	if s.attempts == nil {
		s.attempts = map[int64]int{}
	}
	for _, run := range runs {
		s.attempts[run.ID] = max(s.attempts[run.ID], run.Attempt)
	}
}

// ownRuns returns the runs that the starts of the commit have.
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

// otherRuns returns the runs that any request for the commit keeps beside its
// starts. Which request keeps them can change when an older push turns out to
// have been made.
func (s *state) otherRuns(commit string) []int64 {
	var ids []int64
	for _, r := range s.order {
		if r.New == commit && r.other != nil {
			ids = append(ids, r.other.runs...)
		}
	}
	slices.Sort(ids)
	return slices.Compact(ids)
}

// keepOther journals the runs of a commit that none of its starts has, and
// returns all that are known. A push whose end is not known yet can have
// brought the commit to GitHub, so its request keeps them too.
func (s *session) keepOther(commit string, runs []ghRun) ([]int64, error) {
	state := &s.j.state
	var keeper *request
	if requests := state.pushedCommit(commit); len(requests) > 0 {
		keeper = requests[0]
	} else if i := slices.IndexFunc(state.order, func(r *request) bool { return r.open && r.New == commit }); i >= 0 {
		keeper = state.order[i]
	}
	if keeper == nil || state.failure(commit) != nil {
		return nil, nil
	}
	ids, own := state.otherRuns(commit), state.ownRuns(commit)
	for _, run := range runs {
		if !own[run.ID] {
			ids = append(ids, run.ID)
		}
	}
	slices.Sort(ids)
	ids = slices.Compact(ids)
	if len(ids) == 0 || (keeper.other != nil && slices.Equal(ids, keeper.other.runs)) {
		return ids, nil
	}
	return ids, s.j.note(entry{Event: evOther, Nonce: keeper.Nonce, Runs: ids})
}

// inspectOther reads the runs of a pushed commit that belong to none of its
// starts, on whatever branch and however they were started. It asks GitHub by
// commit, so that no run is left out because of where or when it was made. It
// reports whether one of them is still at work, and journals one that failed.
func (s *session) inspectOther(ctx context.Context, requests []*request) (bool, error) {
	a, err := s.p.api()
	if err != nil {
		return false, err
	}
	keeper := requests[0]
	runs, readErr := a.runs(ctx, "", "", keeper.New, 0)
	// All ids go into one line first, even those of an incomplete listing, so
	// that no crash leaves some of them out.
	ids, err := s.keepOther(keeper.New, runs)
	if err != nil {
		return false, err
	}
	again := false
	own := s.j.state.ownRuns(keeper.New)
	joins := map[*start][]ghRun{}
	for _, run := range runs {
		if own[run.ID] {
			again = again || run.Attempt > s.attempts[run.ID]
		} else if st := s.j.state.latest[run.HeadBranch].owner(run); run.Event == eventStart && st != nil && st.request.New == run.HeadSHA {
			// The listing by branch can lag behind this one.
			joins[st] = append(joins[st], run)
		}
	}
	s.saw(runs...)
	for st, runs := range joins {
		if err := s.noteRuns(st.request, st.index, runs); err != nil {
			return false, err
		}
		again = true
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
		if v.newest < s.attempts[id] {
			return false, errAgain
		}
		pending = pending || v.word == RunWaits
	}
	return pending, nil
}

// inspect keeps the newest start's word and reports work still in progress
// separately. Even an ambiguous or superseded start can hold or fail a pass.
func (s *session) inspect(ctx context.Context, r *request, listed map[string]bool) (judged, bool, error) {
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
			pending = pending || v.word == RunWaits
			if v.word == RunFailed || (!st.many && v.word == RunBroken) {
				if err := s.record(r, st, id, &v); err != nil {
					return judged{}, false, err
				}
				if v.word == RunFailed {
					return v, false, nil
				}
			}
			if v.newest < s.attempts[id] {
				return judged{}, false, errAgain
			}
			s.saw(ghRun{ID: id, Attempt: v.newest})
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
