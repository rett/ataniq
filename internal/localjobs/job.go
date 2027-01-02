package localjobs

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	// MaxJobs is the most jobs that an agent has.
	MaxJobs = 20
	// MaxInstruction is the longest instruction in bytes.
	MaxInstruction = 8000

	// A run's time limit.
	DefaultLimit = 2 * time.Hour
	MinLimit     = time.Minute
	MaxLimit     = 12 * time.Hour

	maxNameLen = 31
)

// Job is one thing that an agent does by itself.
type Job struct {
	ID          string        `json:"id"` // short, made by the store
	Agent       string        `json:"agent"`
	Time        string        `json:"time"` // as [Schedule.String] writes it
	Instruction string        `json:"instruction"`
	Limit       time.Duration `json:"limit"`
	SpendCents  int           `json:"spend_cents,omitempty"` // US cents; 0 is no spending limit
	Paused      bool          `json:"paused,omitempty"`
	Made        time.Time     `json:"made"`             // no run is due for a time before it
	Resumed     time.Time     `json:"resumed,omitzero"` // nor before this, its last resuming
}

// NewJob completes a job that a user asks for: Agent, Time as typed,
// Instruction, and if wanted Limit, SpendCents and Paused. The machine's local
// time is the location of now. A single time that has passed is refused.
func NewJob(j Job, now time.Time) (Job, error) {
	s, err := Parse(j.Time)
	if err != nil {
		return Job{}, err
	}
	if s.Next(now, now.Location()).IsZero() {
		return Job{}, fmt.Errorf("%q has passed already", s)
	}
	j.ID, j.Time, j.Made = "", s.String(), now.UTC()
	if j.Limit == 0 {
		j.Limit = DefaultLimit
	}
	if err := j.check(); err != nil {
		return Job{}, err
	}
	return j, nil
}

// check refuses a job that is not whole, all but its ID.
func (j Job) check() error {
	if err := CheckName(j.Agent); err != nil {
		return err
	}
	s, err := Parse(j.Time)
	if err != nil {
		return err
	}
	switch {
	case s.String() != j.Time:
		return fmt.Errorf("the time %q of a job is written %q", j.Time, s)
	case j.Instruction == "" || len(j.Instruction) > MaxInstruction:
		return fmt.Errorf("an instruction has 1 to %d bytes", MaxInstruction)
	case !utf8.ValidString(j.Instruction):
		return errors.New("the instruction is not UTF-8 text")
	case strings.ContainsFunc(j.Instruction, func(r rune) bool { return r != '\n' && unicode.IsControl(r) }):
		return errors.New("the instruction has a control character: only new lines are allowed, no tabs")
	case j.Limit < MinLimit || j.Limit > MaxLimit:
		return errors.New("a time limit is 1 minute to 12 hours")
	case j.SpendCents < 0:
		return errors.New("a spending limit is not below 0")
	case j.Made.IsZero():
		return errors.New("the job does not say when it was made")
	}
	return nil
}

// CheckName refuses a name that no agent can have. It is the rule of the agents
// themselves, and here the name is also a file's name.
func CheckName(name string) error {
	ok := name != "" && len(name) <= maxNameLen && name[0] >= 'a' && name[0] <= 'z' && !strings.HasSuffix(name, "-")
	for _, r := range name {
		ok = ok && (r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-')
	}
	if !ok {
		return fmt.Errorf("%q cannot be the name of an agent", name)
	}
	return nil
}

// Printable is s made fit for one line of a terminal: cut when it is long, and
// with a ? for every character that could do something to the terminal.
func Printable(s string) string {
	const most = 400
	r := []rune(s)
	if len(r) > most {
		r = append(r[:most], []rune("...")...)
	}
	return strings.Map(func(c rune) rune {
		if strconv.IsPrint(c) {
			return c
		}
		return '?'
	}, string(r))
}
