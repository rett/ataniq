package osc7501

import (
	"bytes"
	"maps"
	"slices"
	"sync"
	"time"
)

// MaxTasks is the most open tasks a Tracker follows by their ids.
const MaxTasks = 32

// Event is what Tracker.Observe made of one payload.
type Event int

// The three kinds of payload.
const (
	// EventInvalid is a payload that is neither a query nor a readable report.
	EventInvalid Event = iota
	// EventQuery is the support query.
	EventQuery
	// EventReport is a valid report, of the session or of one of its tasks.
	EventReport
)

// String names the event.
func (e Event) String() string {
	switch e {
	case EventQuery:
		return "query"
	case EventReport:
		return "report"
	}
	return "invalid"
}

// Counts are the totals a Tracker has seen.
type Counts struct {
	Queries int
	Reports int
	Invalid int
}

// Tracker remembers the last valid report of one agent's session and which of
// its background tasks are open, and counts what it was shown. A report with an
// ID is about a task, one without is about the session. It is safe for
// concurrent use. The zero Tracker is ready.
type Tracker struct {
	mu     sync.Mutex
	counts Counts
	// last, lastAt and hasLast are of the session's reports only.
	last        Report
	lastAt      time.Time
	hasLast     bool
	lastInvalid time.Time
	hasInvalid  bool
	// stale is set by an unreadable payload and cleared by a valid report of
	// the session: it records the order of arrival, which the times cannot
	// (several payloads of one read carry the same time).
	stale bool
	// tasks holds the ids of the open tasks, at most MaxTasks. tasksUncertain is
	// set by an open that did not fit and by an unreadable report of a task. It
	// is never cleared: no later close can be matched to either.
	tasks          map[string]struct{}
	tasksUncertain bool
}

// Status is everything a caller needs to know about the reports, read at once.
//
// Report, At, Has and Stale are about the session; a report of a task changes
// none of them. Has is false until a valid report arrived. Stale is true when
// an unreadable payload arrived after the last valid report, or when unreadable
// payloads arrived and no valid report ever did: the agent's state is then
// unknown, and Report is the last state that could be read, not the current
// one. A stale report must never be treated as the agent's state.
//
// OpenTasks is the number of tasks that were reported open and not closed since,
// and TaskIDs their ids, sorted, at most MaxTasks and a copy of the caller's
// own. TasksUncertain is true once more tasks were open than the Tracker follows
// or a report of a task could not be read. A task that TaskIDs does not name may
// then be open, for the life of the Tracker, and OpenTasks is at least 1.
// The zero Status has no report and no open task.
type Status struct {
	Report Report
	At     time.Time
	Has    bool
	Stale  bool

	OpenTasks      int
	TaskIDs        []string
	TasksUncertain bool
}

// Observe classifies one OSC 7501 payload received at the given time and
// counts it. A valid report without an ID replaces the last report (state=clear
// included) and leaves the open tasks as they are. A valid report with an ID
// opens or closes that task and changes nothing else. An invalid payload leaves
// the last report alone but records its time, see LastInvalid, and marks the
// report stale until the next valid report without an ID, see Status. An invalid
// payload with an id field also makes the open tasks uncertain for good: it may
// have opened a task. A query changes only its count.
func (t *Tracker) Observe(payload []byte, at time.Time) Event {
	if IsQuery(payload) {
		t.mu.Lock()
		t.counts.Queries++
		t.mu.Unlock()
		return EventQuery
	}
	r, err := Parse(payload)
	t.mu.Lock()
	defer t.mu.Unlock()
	if err != nil {
		t.counts.Invalid++
		t.lastInvalid, t.hasInvalid = at, true
		t.stale = true
		if hasID(payload) {
			t.tasksUncertain = true
		}
		return EventInvalid
	}
	t.counts.Reports++
	if r.ID != "" {
		t.observeTask(r)
		return EventReport
	}
	t.last, t.lastAt, t.hasLast = r, at, true
	t.stale = false
	return EventReport
}

// hasID reports whether a payload that Parse refused has a field with the key
// id. It looks at every byte, also past the limits of Parse, and not at the id.
func hasID(payload []byte) bool {
	p := trimPrefix(payload)
	return bytes.HasPrefix(p, []byte("id=")) || bytes.Contains(p, []byte(":id="))
}

// observeTask opens or closes the task of a report with an ID. The app is not
// looked at: a close comes without one, and an open from any app is safer
// counted than dropped. The caller holds the lock.
func (t *Tracker) observeTask(r Report) {
	switch r.State {
	case StateDone, StateIdle, StateClear:
		// Only clear was recorded as a close. That done and idle are closes
		// is an assumption, in the unsafe direction, until it is recorded.
		delete(t.tasks, r.ID)
		return
	}
	// Working, blocked and error: the task is there and has not ended well.
	if _, open := t.tasks[r.ID]; open {
		return
	}
	if len(t.tasks) >= MaxTasks {
		t.tasksUncertain = true
		return
	}
	if t.tasks == nil {
		t.tasks = make(map[string]struct{})
	}
	t.tasks[r.ID] = struct{}{}
}

// Status returns the last valid report of the session, its time, whether there
// is one, whether an unreadable payload arrived after it, and the open tasks.
// It does not change the tracker.
func (t *Tracker) Status() Status {
	t.mu.Lock()
	defer t.mu.Unlock()
	st := Status{
		Report: t.last, At: t.lastAt, Has: t.hasLast, Stale: t.stale,
		OpenTasks: len(t.tasks), TaskIDs: slices.Sorted(maps.Keys(t.tasks)), TasksUncertain: t.tasksUncertain,
	}
	if st.TasksUncertain {
		st.OpenTasks = max(st.OpenTasks, 1)
	}
	return st
}

// Last returns the last valid report of the session and the time it was
// observed. The bool is false when none has arrived.
func (t *Tracker) Last() (Report, time.Time, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.last, t.lastAt, t.hasLast
}

// LastInvalid returns the time of the last unreadable payload. The bool is
// false when there was none. Do not compare it with the last report's time to
// find out whether the report is stale: payloads of one read share a time. Use
// Status.Stale.
func (t *Tracker) LastInvalid() (time.Time, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.lastInvalid, t.hasInvalid
}

// Counts returns the totals so far.
func (t *Tracker) Counts() Counts {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.counts
}
