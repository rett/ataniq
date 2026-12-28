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
	defer s.api.revoke()
	if err := s.j.room(); err != nil {
		return p.finish(Outcome{}, err)
	}
	err = s.readRequest(ctx)
	if nonce != "" && s.asked != "" && s.asked != nonce {
		// Before the form of the request is judged: a fault of another request is
		// not to be told now either.
		return p.finish(Outcome{Nonce: nonce}, refuse(NoRequest, "other-nonce"))
	}
	if err != nil {
		if missingErr := s.writeMissing(ctx); missingErr != nil {
			return p.finish(Outcome{}, missingErr)
		}
		return p.finish(Outcome{asked: s.asked}, err)
	}
	o := about(s.req)
	known := s.j.state.byNonce[s.req.Nonce]
	if known != nil && known.blob != s.blob {
		return p.finish(o, refuse(Malformed, "nonce-used"))
	}
	noted := known != nil && !known.open
	for _, prior := range s.j.state.order {
		if prior.open && prior.Branch == s.req.Branch && prior.New == s.req.New {
			if err := s.settle(ctx, prior); err != nil {
				return p.finish(o, err)
			}
		}
	}
	if missingErr := s.writeMissing(ctx); missingErr != nil {
		return p.finish(Outcome{}, missingErr)
	}
	if known != nil {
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
		// Check the file before asking for public refs. Sign-in opens and
		// validates it again just before requesting a grant.
		f, openErr := openSecret(p.s.App.KeyFile)
		if openErr != nil {
			return p.finish(o, errKey)
		}
		if err := f.Close(); err != nil {
			return p.finish(o, errKey)
		}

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

// gitToken asks for the token of one push or deletion. An outage of GitHub is
// the refusal not-read. A sign-in that GitHub refuses stops the program.
func (s *session) gitToken(ctx context.Context) (secret, error) {
	token, err := s.api.gitToken(ctx)
	if err != nil && !loginFailed(err) {
		return nil, notRead(ctx, "sign-in")
	}
	return token, err
}

// push is step m.
func (s *session) push(ctx context.Context) error {
	r, p := s.req, s.p
	old := r.Old
	if old == noneID {
		old = ""
	}
	token, err := s.gitToken(ctx)
	if err != nil {
		return p.finish(about(r), err)
	}
	cmd, err := s.w.git.PushCommit(s.w.gitDir, p.from, token, "refs/heads/"+r.Branch, old, r.New)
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
// pushed, so its run is checked before answering the new nonce.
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
		if _, err := s.verdictOf(ctx, r.New, r); err != nil {
			return p.finish(o, err)
		}
		return p.finish(o, s.start(ctx, r))
	}
	if n := len(r.starts); n > 0 && (r.starts[n-1].found() || r.starts[n-1].many || r.starts[n-1].refused) {
		before := r.knownRun()
		v, err := s.verdictOf(ctx, r.New, r)
		if err != nil {
			if asked == r && before.word == RunFailed {
				return nil
			}
			if asked != r && s.j.state.failure(r.New) != nil {
				o.Noted = true
			}
			return p.finish(o, err)
		}
		if v.word == RunWaits && before.word == RunStarted && v.detail == "running" && !v.held {
			v = before
		}
		if asked == r && before.word == v.word {
			return nil
		}
		return s.sayRun(r, v, before.word == v.word)
	}
	// Even an unlisted start can belong to a commit that failed elsewhere.
	if len(r.starts) > 0 {
		if _, err := s.verdictOf(ctx, r.New, r); err != nil {
			return p.finish(o, err)
		}
	}
	return p.finish(o, s.await(ctx, r))
}

// start starts the test workflow on the pushed branch, once, and looks for its
// run.
func (s *session) start(ctx context.Context, r *request) error {
	a := s.api
	heads, err := s.far(ctx, r.Branch)
	if err != nil {
		return err
	}
	if heads[r.Branch] != r.New {
		return &refusal{word: RunBroken, detail: "branch-moved", origin: heads[r.Branch], runs: r.runIDs()}
	}
	e := entry{Event: evStart, Nonce: r.Nonce}
	before, readErr := a.runs(ctx, eventStart, r.Branch, "", math.MaxInt64)
	if err := s.keepRuns(r, before); err != nil {
		return err
	}
	if readErr != nil {
		return s.findFailed(ctx, readErr)
	}
	// A retry can reveal a late run or a new attempt on a known id.
	v, err := s.verdictOf(ctx, r.New, r)
	if err != nil {
		return err
	}
	if v.word != RunBroken && v.word != NoRun {
		return s.sayRun(r, v, false)
	}
	for st := s.j.state.latest[r.Branch]; st != nil; st = st.prev {
		e.After = max(e.After, st.after)
	}
	// Every noted run was there before this start, whatever is known of it yet.
	for id := range s.j.state.seen {
		e.After = max(e.After, id)
	}
	token, err := a.runToken(ctx)
	if err != nil {
		return s.findFailed(ctx, err)
	}
	if err := s.j.note(e); err != nil {
		return err
	}
	s.p.step("start-noted")
	err = a.start(ctx, r.Branch, token)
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
	a := s.api
	for try := range findTries {
		if try > 0 {
			if err := s.p.sleep(ctx, findPause); err != nil {
				return err
			}
		}
		// A listing that fails is tried again like one that is empty.
		found, err := s.find(ctx, a, r)
		var ne *noteError
		if loginFailed(err) || errors.As(err, &ne) {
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
	held   bool  // this pass waits for another run
	read   ghRun // the run at its newest attempt, as it was read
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

// find reads through the oldest start of this commit on the branch.
// Even an incomplete listing can reveal ids that must never be forgotten.
func (s *session) find(ctx context.Context, a *api, r *request) (bool, error) {
	var readErr error
	if r.Kind == KindDevelop {
		runs, err := a.runs(ctx, eventPush, r.Branch, r.New, 0)
		readErr = err
		if err := s.keepRuns(r, runs); err != nil {
			return false, err
		}
	} else {
		latest := s.j.state.latest[r.Branch]
		after := int64(math.MaxInt64)
		for st := latest; st != nil; st = st.prev {
			if !st.refused && st.request.New == r.New {
				after = st.after
			}
		}
		if after == math.MaxInt64 {
			return false, nil
		}
		runs, err := a.runs(ctx, eventStart, r.Branch, "", after)
		readErr = err
		if err := s.keepRuns(r, runs); err != nil {
			return false, err
		}
	}
	n := len(r.starts)
	return n > 0 && len(r.starts[n-1].runs) > 0, readErr
}

// A late run belongs to the newest eligible start of its own commit.
// Without a match it still counts against the start in whose interval it
// appeared, since the branch could have moved before dispatch.
func (latest *start) owner(run seenRun) *start {
	var interval *start
	for st := latest; st != nil; st = st.prev {
		if run.ID <= st.after {
			continue
		}
		if interval == nil {
			interval = st
		}
		if !st.refused && st.request.New == run.Commit {
			return st
		}
	}
	if interval != nil && interval.refused {
		return nil
	}
	return interval
}

// keepRuns can stop between its two parts. What assign has left undone it does
// the next time.
func (s *session) keepRuns(r *request, runs []ghRun) error {
	if err := s.saw(r, runs...); err != nil {
		return err
	}
	_, err := s.assign(r)
	return err
}

// assign gives the noted runs on the branch of the request to the starts they
// belong to, and reports whether a start got one that it did not have. It goes
// by the journal alone.
func (s *session) assign(r *request) (bool, error) {
	state := &s.j.state
	if r.Kind == KindDevelop {
		return s.noteRuns(r, 0, state.seenRuns(func(run seenRun) bool {
			return run.Event == eventPush && run.Branch == r.Branch && run.Commit == r.New
		}))
	}
	latest := state.latest[r.Branch]
	byStart := map[*start][]seenRun{}
	for _, run := range state.seenRuns(func(run seenRun) bool { return run.Event == eventStart && run.Branch == r.Branch }) {
		if st := latest.owner(run); st != nil && st.word != RunFailed {
			byStart[st] = append(byStart[st], run)
		}
	}
	any := false
	for st := latest; st != nil; st = st.prev {
		joined, err := s.noteRuns(st.request, st.index, byStart[st])
		if err != nil {
			return any, err
		}
		any = any || joined
	}
	return any, nil
}

func (s *session) noteRuns(r *request, n int, runs []seenRun) (bool, error) {
	var known []int64
	if n < len(r.starts) {
		known = r.starts[n].runs
	}
	ids := slices.Clone(known)
	other := false
	for _, run := range runs {
		ids = append(ids, run.ID)
		other = other || run.Commit != r.New
	}
	slices.Sort(ids)
	ids = slices.Compact(ids)
	if slices.Equal(ids, known) {
		return false, nil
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
	return true, nil
}

func (r *request) event() string {
	if r.Kind == KindDevelop {
		return eventPush
	}
	return eventStart
}

// findFailed keeps an error of the journal or sign-in and turns any other into not-read.
func (s *session) findFailed(ctx context.Context, err error) error {
	var ne *noteError
	if loginFailed(err) || errors.As(err, &ne) {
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
	defer s.api.revoke()
	if err := s.j.room(); err != nil {
		return p.finish(Outcome{New: commit}, err)
	}
	if missingErr := s.writeMissing(ctx); missingErr != nil {
		return p.finish(Outcome{}, missingErr)
	}
	r := s.j.state.pushedAs(KindFeature, "", commit)
	if r == nil {
		return p.finish(Outcome{New: commit}, refuse(NoRun, "not-pushed"))
	}
	o := r.about()
	v, err := s.verdictOf(ctx, commit, r)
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
// nothing. Without a commit it skips settled merges and their heads,
// and leaves unchanged final words out of the output.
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
	defer s.api.revoke()
	any := false
	var targets []*request
	done := map[*request]Word{}
	for _, r := range s.j.state.order {
		if commit != "" && r.New != commit {
			continue
		}
		o := r.about()
		if r.open {
			any = true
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
		}
		if !r.pushed {
			continue
		}
		if commit == "" && r.final() {
			done[r] = r.knownRun().word
		}
		targets = append(targets, r)
	}
	if missingErr := s.writeMissing(ctx); missingErr != nil {
		return p.finish(Outcome{}, missingErr)
	}
	for _, r := range targets {
		if r.dropping() {
			any = true
			if err := s.dropMerged(ctx, r, false); err != nil {
				return p.finish(r.about(), err)
			}
		}
	}
	var skip map[string]bool
	if commit == "" {
		skip = s.j.state.settledMerges(targets)
	}
	// Only outputs of this verdict share a reading. No push or start follows.
	decisions := map[string]decision{}
	for _, r := range targets {
		if skip[r.New] {
			continue
		}
		d, ok := decisions[r.New]
		if !ok {
			d.by = map[*request]judged{}
			d.err = s.decide(ctx, r.New, d.by)
			decisions[r.New] = d
		}
		v, err := d.by[r], d.err
		if done[r] == RunFailed || (done[r] == RunPassed && ((err == nil && v.word == RunPassed) || (!r.failed() && s.j.state.failure(r.New) != nil))) {
			continue
		}
		any = true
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

// A merge and its head leave the polling set together. A held pass
// or another push of either commit without a final word keeps both in.
func (s *state) settledMerges(targets []*request) map[string]bool {
	pending := map[string]bool{}
	for _, r := range targets {
		if !r.final() || (s.held[r.New] && !r.failed()) {
			pending[r.New] = true
		}
	}
	skip := map[string]bool{}
	for _, r := range targets {
		if r.Kind == KindDevelop && !pending[r.Head] && !pending[r.New] {
			skip[r.Head], skip[r.New] = true, true
		}
	}
	return skip
}

// final reports whether the request has a pass or a permanent failure.
func (r *request) final() bool {
	n := len(r.starts)
	return r.failed() || (n > 0 && r.starts[n-1].word == RunPassed)
}

// failed reports whether a run of the request failed. That is final for the
// commit.
func (r *request) failed() bool { return r.failedStart() != nil }

func (r *request) failedStart() *start {
	for _, st := range r.allStarts() {
		if st.word == RunFailed {
			return st
		}
	}
	return nil
}
