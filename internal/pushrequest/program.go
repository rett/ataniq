package pushrequest

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"time"

	"ataniq/internal/exchange/gitenv"
	"ataniq/internal/intake/policy"
	"ataniq/internal/mirror"
)

// Program is the program for one project. [New] makes it.
type Program struct {
	// LoadPolicy reads the intake policy. Test only; nil means policy.Load, which
	// takes a file of root only.
	LoadPolicy func(path string) (*policy.Policy, error)

	s    Settings
	git  gitenv.Git
	emit func(Outcome) error
	// results is nil unless WriteResults was called.
	results *results
	// journal is the open journal of this start, for the notes about results.
	journal *journal
	// seen is what this start last read of GitHub's develop.
	seen reading
	// rules are set by protect.
	rules protected
	// forReview waits for the next outcome.
	forReview *Files

	// What follows is fixed in New. Only the tests of this package set it
	// otherwise: they read from a local repository, start a script in place of
	// ssh and stop the program at a step.
	now   func() time.Time
	sleep func(context.Context, time.Duration) error
	from  string // the URL that refs and develop are read from
	ssh   string
	step  func(name string)
	// apiFor, when set, changes the GitHub client after it is made.
	apiFor func(*api)
}

// New returns the program for the settings. emit is called once for each
// outcome, as soon as it is known.
func New(s Settings, emit func(Outcome) error) (*Program, error) {
	if err := s.check(); err != nil {
		return nil, fmt.Errorf("the settings: %w", err)
	}
	git, err := gitenv.Find()
	if err != nil {
		return nil, err
	}
	return &Program{
		s: s, git: git, emit: emit,
		now: time.Now, sleep: pause, from: s.readURL(), ssh: "/usr/bin/ssh",
		step: func(string) {},
	}, nil
}

// pause waits for d or until the context ends.
func pause(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// say gives one outcome out, with the time, and then writes its result file. A
// result that cannot be written changes nothing here: ResultsErr tells of it.
func (p *Program) say(o Outcome) error {
	o.Time = stamp(p.now())
	o.ForReview, p.forReview = p.forReview, nil
	err := p.emit(o)
	if p.results != nil {
		p.writeResult(o)
	}
	return err
}

// open starts a session: the journal, the mirror and the work repository. With
// writable set the caller holds the lock, and what killed starts left is
// removed.
func (p *Program) open(ctx context.Context, writable bool) (*session, error) {
	j, err := openJournal(p.s, writable, p.now)
	if err != nil {
		return nil, err
	}
	if writable {
		if err := removeLeft(p.s.Journal); err != nil {
			return nil, err
		}
	}
	if p.results != nil {
		j.seen = &p.seen
	}
	p.journal = j
	var opts []mirror.Option
	if p.s.MirrorOwner != nil {
		opts = append(opts, mirror.OwnedBy(*p.s.MirrorOwner))
	}
	m, err := mirror.Open(ctx, p.git, p.s.Mirror, opts...)
	if err != nil {
		return nil, err
	}
	w, err := newWork(ctx, p.git, p.s.Journal, p.s.Mirror)
	if err != nil {
		return nil, err
	}
	return &session{p: p, w: w, m: m, j: j}, nil
}

// lock takes the one lock of the program.
func (p *Program) lock() (func(), error) {
	if err := checkFolder(p.s.Journal); err != nil {
		return nil, err
	}
	return lockFile(filepath.Join(p.s.Journal, lockName))
}

// finish turns the end of a command into its outcome. An error that is no
// refusal is given out as the word stopped and returned, for the operator.
func (p *Program) finish(o Outcome, err error) error {
	var r *refusal
	switch {
	case err == nil:
		return nil
	case errors.As(err, &r):
		r.into(&o)
		return p.say(o)
	case errors.Is(err, errBusy):
		o.Word = Busy
		return p.say(o)
	case errors.Is(err, errNoRequest):
		o.Word = NoRequest
		return p.say(o)
	}
	o.Word = Stopped
	return errors.Join(p.say(o), err)
}

// about returns an outcome with the fields of a request.
func about(r Request) Outcome {
	return Outcome{Kind: r.Kind, Nonce: r.Nonce, Branch: r.Branch, Old: r.Old, New: r.New, Head: r.Head}
}

// noted returns the outcome that the journal holds for a request, or false
// when the request is still to be done.
func (r *request) noted() (Outcome, bool) {
	if r.same != nil {
		o, ok := r.same.noted()
		o.Nonce, o.line = r.Nonce, r.lastLine()
		return o, ok
	}
	o := about(r.Request)
	o.Noted, o.line = true, r.lastLine()
	switch {
	case r.open:
		o.Word, o.Detail, o.Origin = Unclear, r.last.Detail, r.last.Origin
	case r.pushed:
		o.Word, o.Origin, o.Runs = Pushed, r.New, r.runIDs()
	case r.last.Closed:
		o.Word, o.Detail, o.Origin, o.Runs = r.last.Word, r.last.Detail, r.last.Origin, r.last.Runs
		o.failed = r.last.Failed
	default:
		return Outcome{}, false
	}
	return o, true
}

// Check makes the checks that need this machine only: a to f, what is noted of
// the runs of the commit, and the review record of a develop push. It opens no key and no token, talks to
// no other host, and writes nothing to the journal.
func (p *Program) Check(ctx context.Context) error {
	if err := p.protect(); err != nil {
		return p.finish(Outcome{}, err)
	}
	s, err := p.open(ctx, false)
	if err != nil {
		return p.finish(Outcome{}, err)
	}
	defer s.w.remove()
	if err := s.readRequest(ctx); err != nil {
		return p.finish(Outcome{}, err)
	}
	o := about(s.req)
	if known := s.j.state.byNonce[s.req.Nonce]; known != nil {
		if known.blob != s.blob {
			return p.finish(o, refuse(Malformed, "nonce-used"))
		}
		if o, ok := known.noted(); ok {
			return p.say(o)
		}
	}
	if err = s.local(ctx); err == nil {
		err = s.lookLocal(ctx)
	}
	if err == nil {
		_, err = s.localRun()
	}
	if err == nil && s.req.Kind == KindDevelop {
		err = checkReview(p.s.Journal, s.req)
	}
	if err != nil {
		return p.finish(o, err)
	}
	o.Word = Ready
	return p.say(o)
}

// Status gives out how each noted request stands, and for a pushed merge what
// became of the branch of its feature, from the journal alone. With
// a commit it gives only the requests that name it as the commit to push.
func (p Program) Status(commit string) error {
	// Status is read-only even when the caller enabled results for writes.
	p.results = nil
	j, err := openJournal(p.s, false, p.now)
	if err != nil {
		return p.finish(Outcome{}, err)
	}
	for _, r := range j.state.order {
		if commit != "" && r.New != commit {
			continue
		}
		o, ok := r.noted()
		if !ok {
			o = about(r.Request)
			o.Noted, o.Word, o.Detail, o.Origin = true, r.last.Word, r.last.Detail, r.last.Origin
			o.Paths = r.last.Paths
			if r.last.Event == evNotPushed {
				o.Word, o.Detail = Unclear, "not-there"
			}
		}
		by := r
		if r.same != nil {
			by = r.same
		}
		if by.pushed {
			if failed := j.state.failure(by.New); failed != nil {
				failed.into(&o)
			} else if n := len(by.starts); n > 0 {
				st := by.starts[n-1]
				switch {
				case st.word == RunPassed && j.state.held[by.New]:
					o.Word, o.Detail = RunWaits, "running"
				case st.word != "":
					o.Word, o.Detail = st.word, st.line.Detail
				case st.many:
					o.Word, o.Detail = RunBroken, "more-than-one"
				}
			}
		}
		if err := p.say(o); err != nil {
			return err
		}
		if r.drop != nil {
			o = r.dropOutcome(true)
			o.Nonce = r.Nonce
			if err := p.say(o); err != nil {
				return err
			}
		}
	}
	return nil
}
