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
// A job is due once its [Job.Due] has come, however many of its times have passed
// since: runs missed while the machine was off are made up once, and so is a job
// that waits while its next time comes. An agent runs one job at a time, so after
// each Start the caller asks again for the others with Running.
func Decide(j Job, last Run, now time.Time, state State) Action {
	due := j.Due(last, now.Location())
	switch {
	case j.Paused || due.IsZero() || due.After(now):
		return Nothing
	case state != Free:
		return Wait
	}
	return Start
}

// Due is the first time of j since it was made, last resumed or last started, which
// can have passed, or the zero time when none comes. It does not look at Paused. A
// time that passed while the job was paused is not made up.
func (j Job) Due(last Run, loc *time.Location) time.Time {
	s, err := Parse(j.Time)
	if err != nil {
		return time.Time{}
	}
	since := j.Made
	for _, t := range []time.Time{j.Resumed, last.Start} {
		if t.After(since) {
			since = t
		}
	}
	return s.Next(since, loc)
}
