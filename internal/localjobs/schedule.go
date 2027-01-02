package localjobs

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Schedule is a parsed time of a job. Its times are wall clock times of the
// machine. The zero Schedule never comes.
type Schedule struct {
	once  time.Time // a single run: its wall clock, written as if it were UTC
	days  uint      // one bit for each [time.Weekday] of a repeating one
	every int       // minutes between runs, 60 for every hour, 0 for a daily time
	daily int       // the minute of the day of a daily time
}

const (
	allDays  = 1<<7 - 1
	weekDays = allDays &^ (1<<time.Saturday | 1<<time.Sunday)

	// The years that a systemd calendar expression can have.
	firstYear, lastYear = 1970, 2199
)

// week is the days in the order in which they are written.
var week = []time.Weekday{time.Monday, time.Tuesday, time.Wednesday, time.Thursday, time.Friday, time.Saturday, time.Sunday}

// Parse reads a time as a user types it:
//
//	every day 7:00
//	every weekday 7:00
//	every monday 18:30            or several days: every monday, friday 18:30
//	every hour
//	every 15 minutes              5 to 59, counted from the start of each hour
//	once 2027-03-01 9:00
func Parse(text string) (Schedule, error) {
	bad := func(why string) (Schedule, error) {
		return Schedule{}, errors.New(why + `: write for example "every weekday 7:00" or "once 2027-03-01 9:00"`)
	}
	unknown := fmt.Sprintf("%q is not a time that Ataniq knows", text)
	w := strings.Fields(strings.ToLower(text))
	switch {
	case len(w) == 3 && w[0] == "once":
		day, err := time.Parse("2006-01-02", w[1])
		at, ok := minuteOfDay(w[2])
		if err != nil || !ok || day.Year() < firstYear || day.Year() > lastYear {
			return bad(unknown)
		}
		return Schedule{once: day.Add(time.Duration(at) * time.Minute)}, nil
	case len(w) == 2 && w[0] == "every" && w[1] == "hour":
		return Schedule{days: allDays, every: 60}, nil
	case len(w) == 3 && w[0] == "every" && w[2] == "minutes":
		n, err := strconv.Atoi(w[1])
		if err != nil || n < 5 || n > 59 {
			return bad("the minutes between two runs are 5 to 59")
		}
		return Schedule{days: allDays, every: n}, nil
	case len(w) >= 3 && w[0] == "every":
		at, ok := minuteOfDay(w[len(w)-1])
		days := parseDays(strings.Join(w[1:len(w)-1], " "))
		if !ok || days == 0 {
			return bad(unknown)
		}
		return Schedule{days: days, daily: at}, nil
	}
	return bad(unknown)
}

// minuteOfDay reads H:MM or HH:MM.
func minuteOfDay(s string) (int, bool) {
	h, m, ok := strings.Cut(s, ":")
	hour, err1 := strconv.ParseUint(h, 10, 8)
	minute, err2 := strconv.ParseUint(m, 10, 8)
	ok = ok && err1 == nil && err2 == nil && len(h) <= 2 && len(m) == 2 && hour < 24 && minute < 60
	return int(hour*60 + minute), ok
}

// parseDays is 0 when s does not name days.
func parseDays(s string) uint {
	switch s {
	case "day":
		return allDays
	case "weekday":
		return weekDays
	}
	var days uint
	for _, name := range strings.Split(s, ",") {
		i := slices.IndexFunc(week, func(d time.Weekday) bool { return strings.ToLower(d.String()) == strings.TrimSpace(name) })
		if i < 0 {
			return 0
		}
		days |= 1 << week[i]
	}
	return days
}

// dayNames are the days of s, in the order of the week.
func (s Schedule) dayNames(name func(time.Weekday) string) string {
	var out []string
	for _, d := range week {
		if s.days&(1<<d) != 0 {
			out = append(out, name(d))
		}
	}
	return strings.Join(out, ",")
}

// String is the one way of writing s, which [Parse] reads back.
func (s Schedule) String() string {
	clock := fmt.Sprintf("%d:%02d", s.daily/60, s.daily%60)
	switch {
	case !s.once.IsZero():
		return "once " + s.once.Format("2006-01-02 ") + fmt.Sprintf("%d:%02d", s.once.Hour(), s.once.Minute())
	case s.every == 60:
		return "every hour"
	case s.every != 0:
		return fmt.Sprintf("every %d minutes", s.every)
	case s.days == allDays:
		return "every day " + clock
	case s.days == weekDays:
		return "every weekday " + clock
	}
	return "every " + s.dayNames(func(d time.Weekday) string { return strings.ToLower(d.String()) }) + " " + clock
}

// OnCalendar is s as a systemd calendar expression in local time.
//
// A timer of it leaves out a wall time that a clock change leaves out, while
// [Schedule.Next] puts such a run at the next minute that there is.
func (s Schedule) OnCalendar() string {
	clock := fmt.Sprintf("%02d:%02d:00", s.daily/60, s.daily%60)
	switch {
	case !s.once.IsZero():
		return s.once.Format("2006-01-02 15:04:05")
	case s.every == 60:
		return "*-*-* *:00:00"
	case s.every != 0:
		// Each minute by name: with "00/25", systemd 262 passes over 0:00.
		var list []string
		for m := 0; m < 60; m += s.every {
			list = append(list, fmt.Sprintf("%02d", m))
		}
		return "*-*-* *:" + strings.Join(list, ",") + ":00"
	case s.days == allDays:
		return "*-*-* " + clock
	case s.days == weekDays:
		return "Mon..Fri *-*-* " + clock
	}
	return s.dayNames(func(d time.Weekday) string { return d.String()[:3] }) + " *-*-* " + clock
}

// Next is the first run of s after the given moment on a machine in loc, or the
// zero time when none comes. A wall time that the clock leaves out runs at the
// next minute that there is, and one that the clock shows twice runs the first
// time only.
func (s Schedule) Next(after time.Time, loc *time.Location) time.Time {
	if !s.once.IsZero() {
		if t := instant(s.once, loc); t.After(after) {
			return t
		}
		return time.Time{}
	}
	y, m, d := after.In(loc).Date()
	// From the day before, whose last times a clock change can move into this
	// one, to a week ahead.
	for i := -1; i <= 8; i++ {
		day := time.Date(y, m, d+i, 0, 0, 0, 0, time.UTC)
		if s.days&(1<<day.Weekday()) == 0 {
			continue
		}
		for _, at := range s.minutes() {
			if t := instant(day.Add(time.Duration(at)*time.Minute), loc); t.After(after) {
				return t
			}
		}
	}
	return time.Time{}
}

// minutes are the minutes of a day at which s runs. "Every N minutes" begins
// anew with each hour, as systemd has it.
func (s Schedule) minutes() []int {
	if s.every == 0 {
		return []int{s.daily}
	}
	var out []int
	for hour := range 24 {
		for m := 0; m < 60; m += s.every {
			out = append(out, hour*60+m)
		}
	}
	return out
}

// instant is the first moment at which a clock in loc shows wall, which is
// written as if it were UTC, or else the first later minute that it does show.
func instant(wall time.Time, loc *time.Location) time.Time {
	for ; ; wall = wall.Add(time.Minute) {
		var first time.Time
		// The offsets in force before and after any change near wall.
		for _, near := range []time.Duration{-36 * time.Hour, 0, 36 * time.Hour} {
			_, offset := wall.Add(near).In(loc).Zone()
			t := wall.Add(-time.Duration(offset) * time.Second).In(loc)
			_, shown := t.Zone()
			if shown == offset && (first.IsZero() || t.Before(first)) {
				first = t
			}
		}
		if !first.IsZero() {
			return first
		}
	}
}
