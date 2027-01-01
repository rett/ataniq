package localjobs

import "time"

// State is what an agent is doing.
type State int

const (
	Free     State = iota
	OnScreen       // the user has it open
	Running        // it is running a job
)

// Action is what to do now with a job.
type Action int

const (
	Nothing Action = iota
	Start          // run it now
	Wait           // it is due, and its agent is not free
)

// Decide says what to do with j at now, whose location is the machine's local
// time. last is the job's newest run, or the zero Run when it has none.
//
// A job is due once a time of it has come since it was made or last started,
// however many have: runs missed while the machine was off are made up once, and
// so is a job that waits while its next time comes. That holds too for the times
// that passed while it was paused. An agent runs one job at a time, so after each
// Start the caller asks again for the others with Running.
func Decide(j Job, last Run, now time.Time, state State) Action {
	s, err := Parse(j.Time)
	if err != nil || j.Paused {
		return Nothing
	}
	since := j.Made
	if last.Start.After(since) {
		since = last.Start
	}
	due := s.Next(since, now.Location())
	switch {
	case due.IsZero() || due.After(now):
		return Nothing
	case state != Free:
		return Wait
	}
	return Start
}
