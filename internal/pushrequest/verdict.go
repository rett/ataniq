package pushrequest

import (
	"context"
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

func (s *session) decide(ctx context.Context, commit string, by map[*request]judged) error {
	state := &s.j.state
	if failed := state.failure(commit); failed != nil {
		return failed
	}
	requests := state.pushedCommit(commit)
	listed := map[string]bool{}
	pending := false
	for _, r := range requests {
		v, working, err := s.inspect(ctx, r, listed)
		if err != nil {
			if s.j.writable && !state.held[commit] {
				if holdErr := s.j.note(entry{Event: evHold, Nonce: r.Nonce}); holdErr != nil {
					return holdErr
				}
			}
			return err
		}
		if v.word == RunFailed {
			return state.failure(commit)
		}
		by[r] = v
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
		}
		if st.many || st.refused {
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
