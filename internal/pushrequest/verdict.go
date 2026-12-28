package pushrequest

import (
	"cmp"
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

// errAgain means that the reading does not fit what is known of the runs: there
// is a new candidate or a new field, or an answer was behind a known attempt.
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

// saw journals the runs that an answer named, each under its own commit and
// with its newest attempt, before anything is made of them. From then on no
// crash and no later answer that knows less can take them back.
func (s *session) saw(r *request, runs ...ghRun) error {
	var fresh []seenRun
	for _, run := range runs {
		now := seenRun{ID: run.ID, Attempt: run.Attempt, Commit: run.HeadSHA, Branch: run.HeadBranch, Event: run.Event}
		known, ok := s.j.state.seen[run.ID]
		if ok {
			now = known.with(now)
		}
		if now != known {
			fresh = append(fresh, now)
		}
	}
	for part := range slices.Chunk(fresh, maxSeen) {
		if err := s.j.note(entry{Event: evSeen, Nonce: r.Nonce, Seen: part}); err != nil {
			return &noteError{err}
		}
	}
	if len(fresh) > 0 {
		s.p.step("runs-noted")
	}
	return nil
}

// judge reads one noted run. It journals what the answer adds to the run even
// when the rest of it could not be read.
func (s *session) judge(ctx context.Context, a *api, r *request, id int64, event, branch string) (judged, error) {
	v, readErr := a.judge(ctx, id, event, branch, r.New, s.p.s.Jobs)
	run, ok := s.j.state.seen[id]
	if !ok {
		return judged{}, errors.New("a run of the journal that no line names with its commit")
	}
	v.read.ID, v.read.HeadSHA = id, run.Commit
	if err := s.saw(r, v.read); err != nil {
		return judged{}, err
	}
	if readErr != nil {
		return judged{}, notRead(ctx, "runs")
	}
	return v, nil
}

// late reports whether v is a stale answer, which must not lift the hold of a
// newer attempt.
func (s *session) late(id int64, v judged) bool { return v.read.Attempt < s.j.state.seen[id].Attempt }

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

// seenRuns returns the noted runs that fit, the oldest first.
func (s *state) seenRuns(fit func(seenRun) bool) []seenRun {
	var runs []seenRun
	for _, run := range s.seen {
		if fit(run) {
			runs = append(runs, run)
		}
	}
	slices.SortFunc(runs, func(a, b seenRun) int { return cmp.Compare(a.ID, b.ID) })
	return runs
}

// keepOther returns the noted runs of a pushed commit that none of its starts
// has, and journals them with the request, so that one of them can fail it.
func (s *session) keepOther(keeper *request) ([]int64, error) {
	own := s.j.state.ownRuns(keeper.New)
	var ids []int64
	for _, run := range s.j.state.seenRuns(func(run seenRun) bool { return run.Commit == keeper.New && !own[run.ID] }) {
		ids = append(ids, run.ID)
	}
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
	again := false
	own := s.j.state.ownRuns(keeper.New)
	for _, run := range runs {
		again = again || (own[run.ID] && run.Attempt > s.j.state.seen[run.ID].Attempt)
	}
	if err := s.saw(keeper, runs...); err != nil {
		return false, err
	}
	// The listing by branch can lag behind this one, and a crash can have come
	// between the line about a run and the one that gives it to its start.
	for _, r := range requests {
		joined, err := s.assign(r)
		if err != nil {
			return false, err
		}
		again = again || joined
	}
	ids, err := s.keepOther(keeper)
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
		whole := s.j.state.seen[id].whole()
		v, err := s.judge(ctx, a, keeper, id, "", "")
		if err != nil {
			return false, err
		}
		if v.word == RunFailed {
			return false, s.record(keeper, keeper.other, id, &v)
		}
		// Only now is it known whether a run listed in part belongs to a start.
		again = again || !whole || s.late(id, v)
		pending = pending || v.word == RunWaits
	}
	if again {
		return false, errAgain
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
			v, err = s.judge(ctx, a, r, id, r.event(), r.Branch)
			if err != nil {
				return judged{}, false, err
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
			if s.late(id, v) {
				return judged{}, false, errAgain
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
	first := len(s.j.state.due)
	if err := s.j.note(e); err != nil {
		return err
	}
	v.line = st.line
	s.p.step("verdict-noted")
	if s.p.results != nil && !s.p.results.missing {
		for _, o := range s.j.state.due[first:] {
			s.p.writeResult(o)
		}
	}
	return nil
}
