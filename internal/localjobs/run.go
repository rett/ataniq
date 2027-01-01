package localjobs

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	// KeptRuns is how many runs of a job are kept, the newest ones.
	KeptRuns = 20
	// MaxText is the most bytes kept of what an agent says about a run.
	MaxText = 2000
)

// Outcome is how a run ended.
type Outcome string

const (
	Done       Outcome = "done"
	Failed     Outcome = "failed"
	TimeLimit  Outcome = "time limit"
	SpendLimit Outcome = "spending limit"
	Stopped    Outcome = "stopped"
	NotStarted Outcome = "could not start"
)

var outcomes = []Outcome{Done, Failed, TimeLimit, SpendLimit, Stopped, NotStarted}

// Begun is a run that has begun and has no end yet. One that is left after its
// runner has gone was cut off.
type Begun struct {
	Start time.Time `json:"start"`
	// Epoch is the number of the agent's start that is this run, or 0 before that.
	Epoch uint64 `json:"epoch,omitempty"`
}

// Run is the result of one run that has ended.
type Run struct {
	Start         time.Time `json:"start"`
	End           time.Time `json:"end"`
	Outcome       Outcome   `json:"outcome"`
	Text          string    `json:"text,omitempty"` // the agent's words, or why there are none: data
	WaitedMinutes int       `json:"waited_minutes,omitempty"`
	CostCents     *int      `json:"cost_cents,omitempty"` // nil when it is not known
}

// kept is r in the form in which it is stored.
func (r Run) kept() Run {
	r.Start, r.End = r.Start.UTC(), r.End.UTC()
	r.Text = strings.ToValidUTF8(r.Text, string(utf8.RuneError))
	if len(r.Text) > MaxText {
		end := MaxText
		for !utf8.RuneStart(r.Text[end]) {
			end--
		}
		r.Text = r.Text[:end]
	}
	return r
}

func (r Run) check() error {
	switch {
	case r.Start.IsZero() || r.End.IsZero():
		return errors.New("a run has a start and an end")
	case !slices.Contains(outcomes, r.Outcome):
		return fmt.Errorf("%q is not how a run ends", r.Outcome)
	case len(r.Text) > MaxText:
		return fmt.Errorf("the text of a run has more than %d bytes", MaxText)
	case r.WaitedMinutes < 0 || r.CostCents != nil && *r.CostCents < 0:
		return errors.New("the minutes and the cost of a run are not below 0")
	}
	return nil
}

// Stopwatch counts the time of a run without the time that it waited for the
// user's answers, which does not count against its time limit. It is not safe
// for use by several goroutines.
type Stopwatch struct {
	start  time.Time
	asked  time.Time // since when a question has been open
	open   int       // questions without an answer
	waited time.Duration
}

// NewStopwatch starts with the run.
func NewStopwatch(start time.Time) *Stopwatch { return &Stopwatch{start: start} }

// Ask is called for each question to the user.
func (w *Stopwatch) Ask(now time.Time) {
	if w.open == 0 {
		w.asked = now
	}
	w.open++
}

// Answer is called when a question has its answer, also the "no" of one that
// nobody answered in time.
func (w *Stopwatch) Answer(now time.Time) {
	if w.open == 0 {
		return
	}
	if w.open--; w.open == 0 {
		w.waited += now.Sub(w.asked)
	}
}

// Waited is the time so far with a question open.
func (w *Stopwatch) Waited(now time.Time) time.Duration {
	if w.open == 0 {
		return w.waited
	}
	return w.waited + now.Sub(w.asked)
}

// Left is how much of limit remains. It stands still while a question is open.
func (w *Stopwatch) Left(limit time.Duration, now time.Time) time.Duration {
	return limit - (now.Sub(w.start) - w.Waited(now))
}
