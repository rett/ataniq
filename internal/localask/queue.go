package localask

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"sync"
	"time"

	"ataniq/internal/exchange/leadtext"
)

const (
	// Wait is how long a question stays open. After that it counts as no.
	Wait = 12 * time.Hour
	// MaxPerAgent and MaxOpen limit the open questions.
	MaxPerAgent = 20
	MaxOpen     = 100

	maxHistory = 100
	maxEnded   = 200
	maxWho     = 128
)

var (
	// ErrUnknown means that there is no such question, or that it ended long ago.
	ErrUnknown = errors.New("localask: there is no such question")
	// ErrDecided means that the question already has an answer.
	ErrDecided = errors.New("localask: the question is already answered")
	// ErrEnded means that the question was withdrawn or its time ran out.
	ErrEnded = errors.New("localask: the question has ended")
	// ErrChanged means that the digest is not the one of the question. The
	// question stays open.
	ErrChanged = errors.New("localask: the answer is for another text")
	// ErrNotShown means a yes to a question that is not fully shown. The
	// question stays open and can be refused.
	ErrNotShown = errors.New("localask: a question that is not fully shown cannot be allowed")
)

// Clock is the caller's time. time.Now and time.After fit. The functions are
// called while the queue is locked, so they must not call the queue.
type Clock struct {
	Now   func() time.Time
	After func(time.Duration) <-chan time.Time
}

// Pending is an open question.
type Pending struct {
	ID    string
	Agent string
	Asked time.Time
	Ends  time.Time
	Question
	// Digest is a SHA-256 over everything above, in hex.
	Digest string
}

// Decided is a question that got a yes or a no. One that was withdrawn, or
// turned away because there were too many, is not among them: otherwise an
// agent alone could push the answers of the user out of the history.
type Decided struct {
	ID      string
	Agent   string
	Tool    string
	Summary string // the start of the command, the path or the first field
	Result  Result // Allowed, Refused or TimedOut
	At      time.Time
	Who     string // empty if nobody answered
}

type entry struct {
	Pending
	ctx    context.Context
	done   chan struct{} // closed when result is set
	result Result
}

type endedID struct {
	id  string
	err error
}

// Queue holds the open questions of all agents. It is safe for concurrent use.
type Queue struct {
	clock Clock

	mu      sync.Mutex
	open    []*entry // oldest first
	ended   []endedID
	history []Decided
	changed chan struct{}
	closed  bool
}

// NewQueue returns an empty queue.
func NewQueue(clock Clock) *Queue {
	return &Queue{clock: clock, changed: make(chan struct{})}
}

// Ask puts the question to the user and waits for the result. The end of ctx
// withdraws the question.
func (q *Queue) Ask(ctx context.Context, agent string, question Question) Result {
	e, timer, result := q.add(ctx, agent, question)
	if e == nil {
		return result
	}
	select {
	case <-e.done:
	case <-ctx.Done():
	case <-timer:
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	now := q.sweep()
	if slices.Contains(q.open, e) {
		// The timer ran the whole time although the wall clock says less: the
		// clock was set back.
		q.end(e, TimedOut, "", now)
	}
	return e.result
}

func (q *Queue) add(ctx context.Context, agent string, question Question) (*entry, <-chan time.Time, Result) {
	q.mu.Lock()
	defer q.mu.Unlock()
	now := q.sweep()
	// A question without a tool did not come from Parse. Nobody could know
	// what a yes to it means.
	if q.closed || ctx.Err() != nil || question.Tool == "" {
		return nil, nil, NoDecision
	}
	agent = leadtext.EscapeName(agent)
	own := 0
	for _, e := range q.open {
		if e.Agent == agent {
			own++
		}
	}
	if own >= MaxPerAgent || len(q.open) >= MaxOpen {
		return nil, nil, TooMany
	}
	e := &entry{
		Pending: Pending{
			ID:       newID(),
			Agent:    agent,
			Asked:    now,
			Ends:     now.Add(Wait),
			Question: question.clone(),
		},
		ctx:  ctx,
		done: make(chan struct{}),
	}
	e.Digest = digest(e.Pending)
	timer := q.clock.After(Wait)
	q.open = append(q.open, e)
	q.signal()
	return e, timer, NoDecision
}

// Answer decides the question id. The digest must be the one of the text that
// the user saw. The first answer wins. who is kept for the history.
func (q *Queue) Answer(id, digest string, allow bool, who string) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	now := q.sweep()
	i := slices.IndexFunc(q.open, func(e *entry) bool { return e.ID == id })
	if i < 0 {
		for _, old := range q.ended {
			if old.id == id {
				return old.err
			}
		}
		return ErrUnknown
	}
	e := q.open[i]
	if digest != e.Digest {
		return ErrChanged
	}
	result := Refused
	switch {
	case allow && !e.Whole():
		return ErrNotShown
	case allow:
		result = Allowed
	}
	who, _ = leadtext.Line(who, maxWho)
	q.end(e, result, who, now)
	return nil
}

// List returns the open questions, newest last.
func (q *Queue) List() []Pending {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.sweep()
	list := make([]Pending, len(q.open))
	for i, e := range q.open {
		list[i] = e.Pending
		list[i].Question = e.Question.clone()
	}
	return list
}

// Changed returns a channel that closes when the number of open questions
// next changes. Take it before List, so that no change is missed between them.
func (q *Queue) Changed() <-chan struct{} {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.changed
}

// History returns the last questions that were decided, newest last.
func (q *Queue) History() []Decided {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.sweep()
	return slices.Clone(q.history)
}

// Close withdraws all open questions and every later one.
func (q *Queue) Close() {
	q.mu.Lock()
	defer q.mu.Unlock()
	now := q.sweep()
	q.closed = true
	for _, e := range slices.Clone(q.open) {
		q.end(e, NoDecision, "", now)
	}
}

// sweep ends what is over by now. Every call does it first, because the
// goroutine in Ask can be late, and a timer stands still while the machine
// sleeps. It returns the wall time.
func (q *Queue) sweep() time.Time {
	now := q.clock.Now().UTC() // UTC also drops the monotonic reading
	for _, e := range slices.Clone(q.open) {
		if e.ctx.Err() != nil {
			q.end(e, NoDecision, "", now)
		} else if !now.Before(e.Ends) {
			q.end(e, TimedOut, "", now)
		}
	}
	return now
}

// end is the only place where a question leaves the queue. e must be open.
func (q *Queue) end(e *entry, r Result, who string, now time.Time) {
	q.open = slices.DeleteFunc(q.open, func(o *entry) bool { return o == e })
	e.result = r
	if (r == Refused || r == TimedOut) && !e.Whole() {
		e.result = TooLong // the agent can do something about that
	}
	close(e.done)
	err := ErrDecided
	if r == NoDecision || r == TimedOut {
		err = ErrEnded
	}
	q.ended = appendLast(q.ended, endedID{e.ID, err}, maxEnded)
	if r != NoDecision {
		q.history = appendLast(q.history, Decided{
			ID: e.ID, Agent: e.Agent, Tool: e.Tool, Summary: e.summary,
			Result: r, At: now, Who: who,
		}, maxHistory)
	}
	q.signal()
}

func (q *Queue) signal() {
	close(q.changed)
	q.changed = make(chan struct{})
}

func appendLast[T any](list []T, v T, most int) []T {
	list = append(list, v)
	return slices.Delete(list, 0, max(0, len(list)-most))
}

func newID() string {
	var b [16]byte
	_, _ = rand.Read(b[:]) // never returns an error
	return hex.EncodeToString(b[:])
}

func digest(p Pending) string {
	h := sha256.New()
	// JSON keeps the strings apart, and a new field of Question is in it
	// without a change here. Strings, numbers and bools always encode.
	_ = json.NewEncoder(h).Encode(struct {
		Kind        string
		ID, Agent   string
		Asked, Ends int64
		Question    Question
	}{"ataniq local question 1", p.ID, p.Agent, p.Asked.UnixNano(), p.Ends.UnixNano(), p.Question})
	return hex.EncodeToString(h.Sum(nil))
}
