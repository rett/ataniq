package pushrequest

import (
	"context"
	"errors"
	"math"
	"slices"
	"time"
)

const (
	// A run shows up in GitHub's list some seconds after its start.
	findTries = 24
	findPause = 5 * time.Second
	// lostAfter is how long a start may stay without a run before it counts as
	// lost and the operator may start again.
	lostAfter = 10 * time.Minute
	// readTries is how often a push that git calls done is looked for.
	readTries = 3
	readPause = 2 * time.Second
)

// Push makes every check on the open request and then the push. For a request
// that is done it gives the noted outcome, and finishes only what a start that
// ended early left open: the search for the result of a push, and the start of
// the test workflow. A request for what an earlier one pushed, when GitHub still
// stands there, is answered like a repeat of that one.
//
// With a nonce it does all this for the request of that nonce only. When the
// newest request has another one, the outcome says so and nothing is done.
func (p *Program) Push(ctx context.Context, nonce string) error {
	unlock, err := p.lock()
	if err != nil {
		return p.finish(Outcome{}, err)
	}
	defer unlock()
	if err := p.protect(); err != nil {
		return p.finish(Outcome{}, err)
	}
	s, err := p.open(ctx, true)
	if err != nil {
		return p.finish(Outcome{}, err)
	}
	defer s.w.remove()
	if err := s.j.room(); err != nil {
		return p.finish(Outcome{}, err)
	}
	err = s.readRequest(ctx)
	if nonce != "" && s.asked != "" && s.asked != nonce {
		// Before the form of the request is judged: a fault of another request is
		// not to be told now either.
		return p.finish(Outcome{Nonce: nonce}, refuse(NoRequest, "other-nonce"))
	}
	s.writeMissing()
	if err != nil {
		return p.finish(Outcome{asked: s.asked}, err)
	}
	o := about(s.req)
	if known := s.j.state.byNonce[s.req.Nonce]; known != nil {
		if known.blob != s.blob {
			return p.finish(o, refuse(Malformed, "nonce-used"))
		}
		noted := !known.open
		if known.open {
			if err := s.settle(ctx, known); err != nil {
				return p.finish(o, err)
			}
		}
		if known.pushed || known.same != nil {
			return s.after(ctx, known, noted)
		}
		if o, ok := known.noted(); ok {
			return p.say(o)
		}
	}
	if same, err := s.pushedBefore(ctx); err != nil {
		return p.finish(o, err)
	} else if same != nil {
		return s.after(ctx, same, true)
	}
	err = s.local(ctx)
	if err == nil {
		// The files of the key and the token are looked at before anything is
		// asked of GitHub, so that a push never stops half way for them.
		err = s.p.checkFiles()
	}
	if err == nil {
		err = s.remote(ctx)
	}
	if err != nil {
		return p.finish(o, s.noteRefusal(err))
	}
	return s.push(ctx)
}

// pushedBefore looks for an earlier request of the same kind that pushed exactly
// the commit to the branch. When there is one and GitHub's branch stands at that
// commit now, the nonce is noted as used, and the request is returned. In every
// other case it returns nil, and the checks decide.
func (s *session) pushedBefore(ctx context.Context) (*request, error) {
	r := s.req
	first := s.j.state.pushedAs(r.Kind, r.Branch, r.New)
	if first == nil {
		return nil, nil
	}
	heads, err := s.far(ctx, r.Branch, developBranch)
	if err != nil {
		return nil, err
	}
	if heads[r.Branch] != r.New {
		return nil, nil
	}
	e := s.line(evSame)
	e.Earlier, e.For = first.Nonce, r.Nonce
	if err := s.j.note(e); err != nil {
		return nil, err
	}
	return s.j.state.byNonce[r.Nonce], nil
}

// checkFiles looks at the files that a push needs.
func (p *Program) checkFiles() error {
	if err := checkSecret(p.s.DeployKey); err != nil {
		return errors.Join(errors.New("the deploy key file"), err)
	}
	if _, err := readOwn(p.s.KnownHosts, 1<<20); err != nil {
		return errors.Join(errors.New("the known_hosts file"), err)
	}
	_, err := p.api()
	return err
}

func (p *Program) api() (*api, error) {
	token, err := readToken(p.s.TokenFile)
	if err != nil {
		return nil, errors.Join(errors.New("the token file"), err)
	}
	a := newAPI(&p.s, token)
	if p.apiFor != nil {
		p.apiFor(a)
	}
	return a, nil
}

// line returns a journal line with the fields of the request.
func (s *session) line(event string) entry {
	r := s.req
	return entry{Event: event, Nonce: r.Nonce, Blob: s.blob, Kind: r.Kind, Branch: r.Branch, Old: r.Old, New: r.New,
		Head: r.Head, Feature: r.Feature, Members: r.Members}
}

// noteRefusal writes a refusal of a check to the journal, unless it only says
// what the last line says, or that GitHub could not be read. It returns err,
// which then knows its line, or the error of the journal.
func (s *session) noteRefusal(err error) error {
	var r *refusal
	if !errors.As(err, &r) || r.word == NotRead {
		return err
	}
	var o Outcome
	r.into(&o)
	if known := s.j.state.byNonce[s.req.Nonce]; known != nil && known.last.Event == evRefused &&
		known.last.Word == o.Word && known.last.Detail == o.Detail && known.last.Origin == o.Origin && slices.Equal(known.last.Runs, o.Runs) &&
		(s.j.seen == nil || slices.Equal(known.last.Failed, o.failed)) &&
		slices.Equal(known.last.Paths, o.Paths) {
		r.line = known.lastLine()
		return err
	}
	e := s.line(evRefused)
	e.Word, e.Detail, e.Origin, e.Paths, e.Runs, e.Closed = o.Word, o.Detail, o.Origin, o.Paths, o.Runs, r.closes()
	e.Failed, e.For = o.failed, s.req.Nonce
	if nerr := s.j.note(e); nerr != nil {
		return nerr
	}
	r.line = s.j.state.byNonce[s.req.Nonce].lastLine()
	return err
}

// push is step m.
func (s *session) push(ctx context.Context) error {
	r, p := s.req, s.p
	old := r.Old
	if old == noneID {
		old = ""
	}
	cmd, err := s.w.git.PushCommit(s.w.gitDir, p.s.Remote, p.s.sshCommand(p.ssh), "refs/heads/"+r.Branch, old, r.New)
	if err != nil {
		return p.finish(about(r), err)
	}
	if err := s.j.note(s.line(evPushIntent)); err != nil {
		return p.finish(about(r), err)
	}
	p.step("push-noted")
	_, pushErr := s.w.remote(ctx, "push", cmd, nil)
	p.step("push-made")
	origin := s.readBack(ctx, r.Branch, r.New, pushErr)
	p.step("push-read")
	known := s.j.state.byNonce[r.Nonce]
	if origin == r.New {
		if err := s.j.note(entry{Event: evPushed, Nonce: r.Nonce, Origin: origin, For: r.Nonce}); err != nil {
			return p.finish(about(r), err)
		}
		p.step("pushed-noted")
		return s.after(ctx, known, false)
	}
	return p.finish(about(r), s.unclear(known, origin))
}

// readBack reads where GitHub's branch stands after git was started to bring it
// to want, "none" for a deletion. How git ended says nothing for sure: only what
// GitHub shows now counts, and sent, git's error, only says that waiting longer
// is of no use. The answer is "" when GitHub was not read.
func (s *session) readBack(ctx context.Context, branch, want string, sent error) string {
	origin := ""
	for try := range readTries {
		if try > 0 {
			if err := s.p.sleep(ctx, readPause); err != nil {
				break
			}
		}
		if heads, err := s.far(ctx, branch); err == nil {
			origin = heads[branch]
		}
		if origin == want || (sent != nil && origin != "") {
			break
		}
	}
	return origin
}

// unclear notes that the end of a push is not known and returns the refusal.
// origin is what GitHub holds, or "" when it was not read.
func (s *session) unclear(r *request, origin string) error {
	detail := "other-commit"
	switch origin {
	case "":
		detail = "not-read"
	case r.Old:
		detail = "not-there"
	}
	if r.last.Event != evUnclear || r.last.Detail != detail || r.last.Origin != origin {
		if err := s.j.note(entry{Event: evUnclear, Nonce: r.Nonce, Detail: detail, Origin: origin}); err != nil {
			return err
		}
	}
	return &refusal{word: Unclear, detail: detail, origin: origin, line: r.lastLine()}
}

// settle finds out how a push ended that an earlier start announced. GitHub is
// read; nothing is pushed. After it the request is pushed, or was not made and
// is checked from the start again.
func (s *session) settle(ctx context.Context, r *request) error {
	heads, err := s.far(ctx, r.Branch)
	if err != nil {
		return err
	}
	switch origin := heads[r.Branch]; origin {
	case r.New:
		return s.j.note(entry{Event: evPushed, Nonce: r.Nonce, Origin: origin, For: r.Nonce})
	case r.Old:
		return s.j.note(entry{Event: evNotPushed, Nonce: r.Nonce, Origin: origin})
	default:
		return s.unclear(r, origin)
	}
}

// after gives out that the request asked is pushed, by itself or by an earlier
// one, deletes the branch of a merged feature when the settings say so, and
// starts or finds the run when that is still to be done. The lead has no
// word about the run under the nonce of a request that an earlier one had
// pushed, so what the journal knows of it is given out too.
func (s *session) after(ctx context.Context, asked *request, noted bool) error {
	p, r := s.p, asked
	if asked.same != nil {
		r = asked.same
	}
	r.answer = asked.Nonce
	o := r.about()
	o.Word, o.Origin, o.Runs, o.Noted, o.line = Pushed, r.New, r.runIDs(), noted, asked.lastLine()
	if err := p.say(o); err != nil {
		return err
	}
	o = r.about()
	if err := s.dropMerged(ctx, r, p.s.DeleteMerged); err != nil {
		return p.finish(o, err)
	}
	if len(r.starts) == 0 && r.Kind == KindFeature {
		return p.finish(o, s.start(ctx, r))
	}
	if n := len(r.starts); n > 0 && (r.starts[n-1].found() || r.starts[n-1].many || r.starts[n-1].refused) {
		if asked != r {
			return s.sayRun(r, r.knownRun(), true)
		}
		return nil
	}
	return p.finish(o, s.await(ctx, r))
}

// start starts the test workflow on the pushed branch, once, and looks for its
// run.
func (s *session) start(ctx context.Context, r *request) error {
	a, err := s.p.api()
	if err != nil {
		return err
	}
	heads, err := s.far(ctx, r.Branch)
	if err != nil {
		return err
	}
	if heads[r.Branch] != r.New {
		return &refusal{word: RunBroken, detail: "branch-moved", origin: heads[r.Branch], runs: r.runIDs()}
	}
	before, err := a.runs(ctx, eventStart, r.Branch, "", math.MaxInt64)
	if err != nil {
		return notRead(ctx, "runs")
	}
	e := entry{Event: evStart, Nonce: r.Nonce}
	for _, run := range before {
		e.After = max(e.After, run.ID)
	}
	if err := s.j.note(e); err != nil {
		return err
	}
	s.p.step("start-noted")
	err = a.start(ctx, r.Branch)
	s.p.step("start-made")
	var ae *apiError
	if errors.As(err, &ae) && ae.status < 500 {
		// A clear no. Any other failure can hide a start that was made.
		if err := s.j.note(entry{Event: evStartNot, Nonce: r.Nonce}); err != nil {
			return err
		}
		return &refusal{word: RunBroken, detail: "start-refused", runs: r.runIDs(), line: r.starts[len(r.starts)-1].line}
	}
	return s.await(ctx, r)
}

// await looks for the run of the newest start for some time and gives it out.
func (s *session) await(ctx context.Context, r *request) error {
	a, err := s.p.api()
	if err != nil {
		return err
	}
	for try := range findTries {
		if try > 0 {
			if err := s.p.sleep(ctx, findPause); err != nil {
				return err
			}
		}
		// A listing that fails is tried again like one that is empty.
		found, err := s.find(ctx, a, r, max(len(r.starts)-1, 0))
		var ne *noteError
		if errors.As(err, &ne) {
			return err
		}
		if err != nil || !found {
			continue
		}
		st := r.starts[len(r.starts)-1]
		if st.many || st.word == RunBroken {
			v := st.broken()
			return &refusal{word: v.word, detail: v.detail, runs: r.runIDs(), line: v.line}
		}
		o := r.about()
		o.Word, o.Runs, o.line = RunStarted, r.runIDs(), st.line
		return s.p.say(o)
	}
	return &refusal{word: RunWaits, detail: "not-found", runs: r.runIDs()}
}

// noteError is an error of the journal inside a search.
type noteError struct{ error }

func (e *noteError) Unwrap() error { return e.error }

// judged says how a run stands.
type judged struct {
	word   Word
	detail string
	// failed names the jobs that did not pass, as fitJobs writes them.
	failed []string
	// line is the journal line that says the same, or nil.
	line *entry
}

// broken names why a start has no run that can be judged.
func (s *start) broken() judged {
	v := judged{word: RunBroken, detail: "other-commit", line: s.line}
	switch {
	case s.refused:
		v.detail = "start-refused"
	case s.many:
		v.detail = "more-than-one"
	}
	return v
}

// find looks once for the run of the start number n of the request and notes
// it. For a feature it is the one run that a start by hand made on the branch
// after the runs that were there before, and before the next start. If there
// is more than one, nobody can say which one this program started, and none
// counts. For develop it is the run that the push of the commit made.
func (s *session) find(ctx context.Context, a *api, r *request, n int) (bool, error) {
	event, commit := eventStart, ""
	after, until := int64(0), int64(math.MaxInt64)
	if r.Kind == KindDevelop {
		event, commit = eventPush, r.New
	} else {
		after = r.starts[n].after
		if n+1 < len(r.starts) {
			until = r.starts[n+1].after
		}
	}
	runs, readErr := a.runs(ctx, event, r.Branch, commit, after)
	var known []int64
	if n < len(r.starts) {
		known = r.starts[n].runs
	}
	ids := slices.Clone(known)
	other := false
	for _, run := range runs {
		if run.ID > after && run.ID <= until {
			ids = append(ids, run.ID)
			other = other || run.HeadSHA != r.New
		}
	}
	slices.Sort(ids)
	ids = slices.Compact(ids)
	if slices.Equal(ids, known) {
		return len(ids) > 0, readErr
	}
	e := entry{Event: evRun, Nonce: r.Nonce, Runs: ids, Start: n}
	if len(ids) > 1 {
		e.Event = evStartMany
	}
	s.p.step("run-seen")
	if err := s.j.note(e); err != nil {
		return false, &noteError{err}
	}
	if len(ids) == 1 && other {
		// The branch moved between the push and the start.
		if err := s.j.note(entry{Event: evVerdict, Nonce: r.Nonce, Runs: ids, Word: RunBroken, Detail: "other-commit"}); err != nil {
			return false, &noteError{err}
		}
	}
	return true, readErr
}

// verdict asks GitHub how the runs of a pushed request stand, and notes what is
// final. One failed run decides, however many runs there are, also one of a
// start that has more than one; else the newest start does. While any noted run
// is at work a passed one does not count yet, because the other can still fail.
// told says that the caller gives the word out for this request, so that a result
// is wanted for it.
func (s *session) verdict(ctx context.Context, r *request, told bool) (judged, error) {
	if st := r.failedStart(); st != nil {
		return judged{word: RunFailed, detail: "test", failed: st.line.Failed, line: st.line}, nil
	}
	a, err := s.p.api()
	if err != nil {
		return judged{}, err
	}
	if len(r.starts) == 0 {
		if r.Kind == KindFeature {
			return judged{word: NoRun, detail: "not-started"}, nil
		}
		// The run of a push to develop is looked for by its commit.
		found, err := s.find(ctx, a, r, 0)
		if err != nil {
			return judged{}, s.findFailed(ctx, err)
		}
		if !found {
			return s.missing(r.last.Time), nil
		}
	}
	var v judged
	atWork := false
	for n := 0; n < len(r.starts); n++ {
		st := r.starts[n]
		if !st.refused {
			if _, err := s.find(ctx, a, r, n); err != nil {
				return judged{}, s.findFailed(ctx, err)
			}
		}
		switch {
		case st.refused:
			v = st.broken()
		case len(st.runs) == 0:
			v = s.missing(st.at)
		}
		// A start has one run, or many of which nobody knows the right one. None
		// of many can let the commit pass, but each can fail it.
		for _, id := range st.runs {
			if v, err = a.judge(ctx, id, r.event(), r.Branch, r.New, s.p.s.Jobs); err != nil {
				return judged{}, notRead(ctx, "runs")
			}
			atWork = atWork || v.word == RunWaits
			note := v.word == RunFailed
			if !st.many {
				changed := v.word != st.word || st.line == nil || st.line.Detail != v.detail ||
					(s.j.seen != nil && !slices.Equal(st.line.Failed, v.failed))
				note = v.word != RunWaits && changed && (v.word != RunPassed || !atWork)
			}
			if note {
				e := entry{Event: evVerdict, Nonce: r.Nonce, Runs: []int64{id}, Word: v.word, Detail: v.detail, Failed: v.failed}
				if told {
					e.For = r.answer
				}
				if err := s.j.note(e); err != nil {
					return judged{}, err
				}
				if told {
					s.p.step("verdict-noted")
				}
			}
			if v.word != RunWaits {
				v.line = st.line
			}
			if v.word == RunFailed {
				return v, nil
			}
		}
		if st.many {
			v = st.broken()
		}
	}
	if atWork && v.word == RunPassed {
		return judged{word: RunWaits, detail: "running"}, nil
	}
	return v, nil
}

// verdictOf asks GitHub about the runs of every request that pushed the commit,
// because one that failed is final for the commit and not for a branch name:
// that is the refusal run-failed. Else it returns how the runs of the request
// mine stand, which may be nil. told is as for verdict, for mine only.
func (s *session) verdictOf(ctx context.Context, commit string, mine *request, told bool) (judged, error) {
	var of judged
	for _, r := range s.j.state.pushedCommit(commit) {
		v, err := s.verdict(ctx, r, told && r == mine)
		if err != nil {
			return judged{}, err
		}
		if v.word == RunFailed {
			return judged{}, &refusal{word: v.word, detail: v.detail, runs: r.runIDs(), failed: v.failed, line: v.line}
		}
		if r == mine {
			of = v
		}
	}
	return of, nil
}

func (r *request) event() string {
	if r.Kind == KindDevelop {
		return eventPush
	}
	return eventStart
}

// findFailed keeps an error of the journal and turns any other into not-read.
func (s *session) findFailed(ctx context.Context, err error) error {
	var ne *noteError
	if errors.As(err, &ne) {
		return err
	}
	return notRead(ctx, "runs")
}

// missing judges a start without a run by its age.
func (s *session) missing(since string) judged {
	at, err := time.Parse(time.RFC3339, since)
	if err == nil && s.p.now().Sub(at) < lostAfter {
		return judged{word: RunWaits, detail: "not-found"}
	}
	return judged{word: RunBroken, detail: "start-lost"}
}

// Again starts the test workflow once more for a pushed feature commit whose
// runs, on whatever branch, all gave no verdict. The operator asks for it by hand.
func (p *Program) Again(ctx context.Context, commit string) error {
	unlock, err := p.lock()
	if err != nil {
		return p.finish(Outcome{New: commit}, err)
	}
	defer unlock()
	s, err := p.open(ctx, true)
	if err != nil {
		return p.finish(Outcome{New: commit}, err)
	}
	defer s.w.remove()
	if err := s.j.room(); err != nil {
		return p.finish(Outcome{New: commit}, err)
	}
	s.writeMissing()
	r := s.j.state.pushedAs(KindFeature, "", commit)
	if r == nil {
		return p.finish(Outcome{New: commit}, refuse(NoRun, "not-pushed"))
	}
	o := r.about()
	v, err := s.verdictOf(ctx, commit, r, true)
	if err != nil {
		return p.finish(o, err)
	}
	if v.word == RunBroken || v.word == NoRun {
		return p.finish(o, s.start(ctx, r))
	}
	return s.sayRun(r, v, false)
}

// sayRun gives out how the runs of the request stand. noted says that this is
// from the journal alone.
func (s *session) sayRun(r *request, v judged, noted bool) error {
	o := r.runOutcome(v)
	o.Noted = noted
	return s.p.say(o)
}

func (r *request) runOutcome(v judged) Outcome {
	o := r.about()
	o.Word, o.Detail, o.Runs, o.failed, o.line = v.word, v.detail, r.runIDs(), v.failed, v.line
	return o
}

// knownRun says what the journal knows of the runs of a request whose newest
// start is known to have a run or none that counts.
func (r *request) knownRun() judged {
	st := r.failedStart()
	if st == nil {
		st = r.starts[len(r.starts)-1]
	}
	switch {
	case st.word != "":
		return judged{word: st.word, detail: st.line.Detail, failed: st.line.Failed, line: st.line}
	case st.refused || st.many:
		return st.broken()
	}
	return judged{word: RunStarted, line: st.line}
}

// Verdict asks GitHub for the state of the runs that the journal notes, and
// how a push or a deletion ended that is not clear. It pushes, deletes and starts
// nothing. With a commit it looks at the pushes of that commit, else at all that
// have no final word yet.
func (p *Program) Verdict(ctx context.Context, commit string) error {
	unlock, err := p.lock()
	if err != nil {
		return p.finish(Outcome{New: commit}, err)
	}
	defer unlock()
	s, err := p.open(ctx, true)
	if err != nil {
		return p.finish(Outcome{New: commit}, err)
	}
	defer s.w.remove()
	s.writeMissing()
	any := false
	for _, r := range s.j.state.order {
		if commit != "" && r.New != commit {
			continue
		}
		done := commit == "" && r.final()
		if !r.open && !r.dropping() && (!r.pushed || done) {
			continue
		}
		any = true
		o := r.about()
		if r.open {
			if err := s.settle(ctx, r); err != nil {
				if err := p.finish(o, err); err != nil {
					return err
				}
				continue
			}
			o.Word, o.Origin, o.line = Pushed, r.New, r.lastLine()
			if !r.pushed {
				o.Word, o.Detail, o.Origin = Unclear, "not-there", r.Old
			}
			if err := p.say(o); err != nil {
				return err
			}
			if !r.pushed {
				continue
			}
		}
		if r.dropping() {
			if err := s.dropMerged(ctx, r, false); err != nil {
				return p.finish(o, err)
			}
			if done {
				continue
			}
		}
		v, err := s.verdict(ctx, r, true)
		if err != nil {
			if err := p.finish(r.about(), err); err != nil {
				return err
			}
			continue
		}
		if err := s.sayRun(r, v, false); err != nil {
			return err
		}
	}
	if !any {
		return p.finish(Outcome{New: commit}, refuse(NoRun, "nothing-noted"))
	}
	return nil
}

// final reports whether the runs of the request have a word that stays.
func (r *request) final() bool {
	n := len(r.starts)
	return n > 0 && (r.starts[n-1].word == RunPassed || r.failed())
}

// failed reports whether a run of the request failed. That is final for the
// commit.
func (r *request) failed() bool { return r.failedStart() != nil }

func (r *request) failedStart() *start {
	for _, st := range r.starts {
		if st.word == RunFailed {
			return st
		}
	}
	return nil
}
