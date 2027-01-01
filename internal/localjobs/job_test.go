package localjobs

import (
	"strings"
	"testing"
	"time"
)

var noon = time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC) // a Friday

func TestNewJob(t *testing.T) {
	asked := Job{ID: "mine", Agent: "notes", Time: "Every Day 07:00", Instruction: "Read inbox/\nand write today.md"}
	j, err := NewJob(asked, noon.In(time.FixedZone("", 3600)))
	want := asked
	want.ID, want.Time, want.Limit, want.Made = "", "every day 7:00", 2*time.Hour, noon
	if err != nil || j != want {
		t.Fatalf("%+v, %v", j, err)
	}
	for name, ok := range map[string]func(*Job){
		"the shortest limit":  func(j *Job) { j.Limit = time.Minute },
		"the longest limit":   func(j *Job) { j.Limit = 12 * time.Hour },
		"a spending limit":    func(j *Job) { j.SpendCents = 250 },
		"paused":              func(j *Job) { j.Paused = true },
		"one byte":            func(j *Job) { j.Instruction = "x" },
		"the most bytes":      func(j *Job) { j.Instruction = strings.Repeat("ä", 4000) },
		"a single time ahead": func(j *Job) { j.Time = "once 2027-01-01 12:01" },
	} {
		j := asked
		ok(&j)
		if _, err := NewJob(j, noon); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	for name, bad := range map[string]func(*Job){
		"no name":             func(j *Job) { j.Agent = "" },
		"a path for a name":   func(j *Job) { j.Agent = "../notes" },
		"a capital":           func(j *Job) { j.Agent = "Notes" },
		"a digit first":       func(j *Job) { j.Agent = "1notes" },
		"a hyphen last":       func(j *Job) { j.Agent = "notes-" },
		"a long name":         func(j *Job) { j.Agent = strings.Repeat("a", 32) },
		"no time":             func(j *Job) { j.Time = "" },
		"a time that is gone": func(j *Job) { j.Time = "once 2027-01-01 12:00" },
		"no instruction":      func(j *Job) { j.Instruction = "" },
		"too many bytes":      func(j *Job) { j.Instruction = strings.Repeat("ä", 4000) + "x" },
		"not UTF-8":           func(j *Job) { j.Instruction = "a\xffb" },
		"a tab":               func(j *Job) { j.Instruction = "a\tb" },
		"a return":            func(j *Job) { j.Instruction = "a\r\nb" },
		"an escape":           func(j *Job) { j.Instruction = "a\x1b[2J" },
		"a NUL":               func(j *Job) { j.Instruction = "a\x00" },
		"a high control":      func(j *Job) { j.Instruction = "a\u009bb" },
		"a short limit":       func(j *Job) { j.Limit = time.Minute - 1 },
		"a long limit":        func(j *Job) { j.Limit = 12*time.Hour + 1 },
		"a limit below 0":     func(j *Job) { j.Limit = -time.Hour },
		"spending below 0":    func(j *Job) { j.SpendCents = -1 },
	} {
		j := asked
		bad(&j)
		if got, err := NewJob(j, noon); err == nil {
			t.Errorf("%s: accepted %+v", name, got)
		}
	}
}

func TestDecide(t *testing.T) {
	day := func(d, hour, minute int) time.Time { return time.Date(2027, 1, d, hour, minute, 0, 0, time.UTC) }
	daily := Job{Time: "every day 7:00", Made: noon}
	once := Job{Time: "once 2027-01-02 7:00", Made: noon}
	paused := daily
	paused.Paused = true
	resumed, resumedOnce := daily, once
	resumed.Resumed, resumedOnce.Resumed = day(4, 12, 0), day(4, 12, 0)
	for name, c := range map[string]struct {
		job   Job
		last  time.Time // the start of the last run
		now   time.Time
		state State
		want  Action
	}{
		"before the first time":      {daily, time.Time{}, day(2, 6, 59), Free, Nothing},
		"not for a time before made": {daily, time.Time{}, day(1, 23, 0), Free, Nothing},
		"on the time":                {daily, time.Time{}, day(2, 7, 0), Free, Start},
		"open on screen":             {daily, time.Time{}, day(2, 7, 0), OnScreen, Wait},
		"running another":            {daily, time.Time{}, day(2, 7, 0), Running, Wait},
		"not due while not free":     {daily, time.Time{}, day(2, 6, 0), Running, Nothing},
		"after its run":              {daily, day(2, 7, 0), day(2, 7, 1), Free, Nothing},
		"the next day":               {daily, day(2, 7, 0), day(3, 7, 0), Free, Start},
		"many missed":                {daily, day(2, 7, 0), day(20, 12, 0), Free, Start},
		"made up once":               {daily, day(20, 12, 0), day(20, 12, 1), Free, Nothing},
		"waited past the next":       {daily, day(2, 7, 0), day(4, 8, 0), Free, Start},
		"then once only":             {daily, day(4, 8, 0), day(4, 9, 0), Free, Nothing},
		"paused":                     {paused, time.Time{}, day(9, 7, 0), Free, Nothing},
		"resumed":                    {resumed, day(2, 7, 0), day(4, 12, 1), Free, Nothing},
		"resumed, its first day":     {resumed, time.Time{}, day(4, 12, 1), Free, Nothing},
		"resumed, the next time":     {resumed, day(2, 7, 0), day(5, 7, 0), Free, Start},
		"resumed, and run since":     {resumed, day(5, 7, 0), day(5, 7, 1), Free, Nothing},
		"once, passed while paused":  {resumedOnce, time.Time{}, day(9, 7, 0), Free, Nothing},
		"once, early":                {once, time.Time{}, day(2, 6, 0), Free, Nothing},
		"once, missed":               {once, time.Time{}, day(9, 7, 0), Free, Start},
		"once, done":                 {once, day(2, 7, 0), day(9, 7, 0), Free, Nothing},
		"a time nobody wrote":        {Job{Time: "soon", Made: noon}, time.Time{}, day(9, 7, 0), Free, Nothing},
		"the clock went back":        {daily, day(9, 7, 0), day(5, 7, 0), Free, Nothing},
	} {
		if got := Decide(c.job, Run{Start: c.last}, c.now, c.state); got != c.want {
			t.Errorf("%s: %d, want %d", name, got, c.want)
		}
	}

	if got := daily.Due(Run{Start: day(4, 8, 0)}, time.UTC); got != day(5, 7, 0) {
		t.Errorf("the next time is %s", got)
	}
	if got := once.Due(Run{Start: day(2, 7, 0)}, time.UTC); !got.IsZero() {
		t.Errorf("a single run comes again at %s", got)
	}

	// The location of now is the machine's local time.
	east := time.FixedZone("", 2*3600)
	if got := Decide(daily, Run{}, day(2, 5, 0).In(east), Free); got != Start {
		t.Errorf("7:00 local: %d", got)
	}
	if got := Decide(daily, Run{}, day(2, 5, 0), Free); got != Nothing {
		t.Errorf("5:00 local: %d", got)
	}
}

func TestStopwatch(t *testing.T) {
	m := func(n int) time.Time { return noon.Add(time.Duration(n) * time.Minute) }
	w := NewStopwatch(m(0))
	check := func(now, waited, left int) {
		t.Helper()
		if got, rest := w.Waited(m(now)), w.Left(time.Hour, m(now)); got != time.Duration(waited)*time.Minute || rest != time.Duration(left)*time.Minute {
			t.Errorf("at %d: waited %s, left %s; want %dm and %dm", now, got, rest, waited, left)
		}
	}
	check(10, 0, 50)
	w.Answer(m(10)) // without a question
	w.Ask(m(10))
	check(10, 0, 50)
	check(600, 590, 50)
	w.Ask(m(601)) // a second one beside it
	w.Answer(m(602))
	check(610, 600, 50)
	w.Answer(m(610))
	check(620, 600, 40)
	w.Ask(m(620))
	w.Answer(m(625))
	check(665, 605, 0)
	check(666, 605, -1)
}

func TestPrintable(t *testing.T) {
	for in, want := range map[string]string{
		"done: 3 files":          "done: 3 files",
		"zwei Dateien, fünf €":   "zwei Dateien, fünf €",
		"a\nb\tc\r\x1b[2J\x00":   "a?b?c??[2J?",
		"a\u202eb\u009b\u2028":   "a?b??",
		"bad\xffbyte":            "bad\ufffdbyte",
		strings.Repeat("ä", 400): strings.Repeat("ä", 400),
		strings.Repeat("ä", 401): strings.Repeat("ä", 400) + "...",
		"":                       "",
	} {
		if got := Printable(in); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}

func TestRunKept(t *testing.T) {
	east := time.FixedZone("", 3600)
	for in, want := range map[string]string{
		"all done":                         "all done",
		strings.Repeat("x", 2001):          strings.Repeat("x", 2000),
		strings.Repeat("x", 1998) + "ä":    strings.Repeat("x", 1998) + "ä",
		strings.Repeat("x", 1999) + "ä":    strings.Repeat("x", 1999),
		strings.Repeat("x", 1997) + "𝄞":    strings.Repeat("x", 1997),
		"a\xffb":                           "a\ufffdb",
		strings.Repeat("x", 1999) + "\xff": strings.Repeat("x", 1999),
	} {
		got := Run{Start: noon.In(east), End: noon.In(east), Outcome: Done, Text: in}.kept()
		if got.Text != want || got.Start != noon || got.End != noon || got.check() != nil {
			t.Errorf("%d bytes: %d kept, %v", len(in), len(got.Text), got.check())
		}
	}
	good := Run{Start: noon, End: noon, Outcome: NotStarted}
	below := -1
	for name, bad := range map[string]func(*Run){
		"no start":       func(r *Run) { r.Start = time.Time{} },
		"no end":         func(r *Run) { r.End = time.Time{} },
		"no outcome":     func(r *Run) { r.Outcome = "" },
		"another word":   func(r *Run) { r.Outcome = "ok" },
		"a long text":    func(r *Run) { r.Text = strings.Repeat("x", 2001) },
		"minutes below":  func(r *Run) { r.WaitedMinutes = -1 },
		"a cost below 0": func(r *Run) { r.CostCents = &below },
	} {
		r := good
		bad(&r)
		if r.check() == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
