package localjobs

import (
	"strings"
	"testing"
	"time"
	_ "time/tzdata" // the zones of the clock change tests, on any machine
)

func TestParse(t *testing.T) {
	for _, c := range []struct{ in, text, calendar string }{
		{"every day 7:00", "every day 7:00", "*-*-* 07:00:00"},
		{"Every  DAY 07:05", "every day 7:05", "*-*-* 07:05:00"},
		{"every weekday 7:00", "every weekday 7:00", "Mon..Fri *-*-* 07:00:00"},
		{"every monday 18:30", "every monday 18:30", "Mon *-*-* 18:30:00"},
		{"EVERY Sunday 0:00", "every sunday 0:00", "Sun *-*-* 00:00:00"},
		{"every friday, monday,friday 23:59", "every monday,friday 23:59", "Mon,Fri *-*-* 23:59:00"},
		{"every tuesday ,wednesday,thursday 9:00", "every tuesday,wednesday,thursday 9:00", "Tue,Wed,Thu *-*-* 09:00:00"},
		{"every friday,thursday,wednesday,tuesday,monday 9:00", "every weekday 9:00", "Mon..Fri *-*-* 09:00:00"},
		{"every saturday,sunday,monday,tuesday,wednesday,thursday,friday 9:00", "every day 9:00", "*-*-* 09:00:00"},
		{"every hour", "every hour", "*-*-* *:00:00"},
		{"every 5 minutes", "every 5 minutes", "*-*-* *:00,05,10,15,20,25,30,35,40,45,50,55:00"},
		{"every 15 Minutes", "every 15 minutes", "*-*-* *:00,15,30,45:00"},
		{"every 59 minutes", "every 59 minutes", "*-*-* *:00,59:00"},
		{"once 2027-03-01 9:00", "once 2027-03-01 9:00", "2027-03-01 09:00:00"},
		{"Once 2028-02-29 18:05", "once 2028-02-29 18:05", "2028-02-29 18:05:00"},
	} {
		s, err := Parse(c.in)
		if err != nil {
			t.Errorf("%q: %v", c.in, err)
			continue
		}
		if s.String() != c.text || s.OnCalendar() != c.calendar {
			t.Errorf("%q: %q and %q, want %q and %q", c.in, s, s.OnCalendar(), c.text, c.calendar)
		}
		if again, err := Parse(s.String()); err != nil || again != s {
			t.Errorf("%q: read back as %q, %v", c.in, again, err)
		}
	}
}

func TestParseRefuses(t *testing.T) {
	for _, in := range []string{
		"", "7:00", "every", "every day", "daily 7:00", "every day 7", "every day 7:0", "every day 24:00",
		"every day 7:60", "every day 007:00", "every day +7:00", "every day 7:00 pm", "every day 7:00:00",
		"every mon 7:00", "every monday friday 7:00", "every monday, 7:00", "every ,monday 7:00",
		"every day,monday 7:00", "every weekday,saturday 7:00", "every week 7:00",
		"every 4 minutes", "every 60 minutes", "every 0 minutes", "every x minutes", "every 1 hour",
		"every 15 minute", "every 2 hours", "once 9:00", "once 2027-03-01", "once 2027-3-1 9:00",
		"once 2027-02-29 9:00", "once 2027-13-01 9:00", "once 1969-12-31 9:00", "once 2200-01-01 9:00",
		"jeden Montag 7:00",
	} {
		s, err := Parse(in)
		if err == nil {
			t.Errorf("%q: accepted as %q", in, s)
		} else if m := err.Error(); !strings.Contains(m, `"every weekday 7:00"`) || !strings.Contains(m, `"once 2027-03-01 9:00"`) {
			t.Errorf("%q: the error names no two examples: %v", in, err)
		}
	}
}

// at is a moment with its offset, so that it says which of two equal wall times
// it means.
func at(t *testing.T, s string) time.Time {
	t.Helper()
	m, err := time.Parse("2006-01-02 15:04 -07:00", s)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestNext(t *testing.T) {
	// Berlin goes from 2:00 to 3:00 on 2027-03-28 and back from 3:00 to 2:00 on
	// 2027-10-31. Santiago has its changes at midnight. Apia left out all of
	// 2011-12-30.
	for _, c := range []struct {
		zone, time, after string
		want              []string // one after another; "" is none
	}{
		{"Europe/Berlin", "every day 7:00", "2027-01-01 06:59 +01:00", []string{"2027-01-01 07:00 +01:00", "2027-01-02 07:00 +01:00"}},
		{"Europe/Berlin", "every day 7:00", "2027-01-01 07:00 +01:00", []string{"2027-01-02 07:00 +01:00"}},
		{"Europe/Berlin", "every weekday 7:00", "2027-01-01 08:00 +01:00", []string{"2027-01-04 07:00 +01:00"}},
		{"Europe/Berlin", "every monday 18:30", "2027-01-04 18:30 +01:00", []string{"2027-01-11 18:30 +01:00"}},
		{"Europe/Berlin", "every saturday,monday 8:00", "2027-01-01 09:00 +01:00", []string{"2027-01-02 08:00 +01:00", "2027-01-04 08:00 +01:00"}},
		{"Europe/Berlin", "every hour", "2027-01-01 23:00 +01:00", []string{"2027-01-02 00:00 +01:00"}},
		{"Europe/Berlin", "every 25 minutes", "2027-01-01 12:10 +01:00", []string{
			"2027-01-01 12:25 +01:00", "2027-01-01 12:50 +01:00", "2027-01-01 13:00 +01:00", "2027-01-01 13:25 +01:00"}},
		{"Europe/Berlin", "every 25 minutes", "2027-01-01 23:30 +01:00", []string{"2027-01-01 23:50 +01:00", "2027-01-02 00:00 +01:00"}},
		{"Europe/Berlin", "once 2027-03-01 9:00", "2027-01-01 00:00 +01:00", []string{"2027-03-01 09:00 +01:00", ""}},

		// Left out by the clock.
		{"Europe/Berlin", "every day 2:30", "2027-03-27 03:00 +01:00", []string{"2027-03-28 03:00 +02:00", "2027-03-29 02:30 +02:00"}},
		{"Europe/Berlin", "every day 2:00", "2027-03-27 03:00 +01:00", []string{"2027-03-28 03:00 +02:00", "2027-03-29 02:00 +02:00"}},
		{"Europe/Berlin", "every 15 minutes", "2027-03-28 01:40 +01:00", []string{
			"2027-03-28 01:45 +01:00", "2027-03-28 03:00 +02:00", "2027-03-28 03:15 +02:00"}},
		{"Europe/Berlin", "every hour", "2027-03-28 01:00 +01:00", []string{"2027-03-28 03:00 +02:00", "2027-03-28 04:00 +02:00"}},
		{"Europe/Berlin", "once 2027-03-28 2:30", "2027-03-01 00:00 +01:00", []string{"2027-03-28 03:00 +02:00", ""}},
		{"America/Santiago", "every day 0:30", "2027-09-04 12:00 -04:00", []string{"2027-09-05 01:00 -03:00", "2027-09-06 00:30 -03:00"}},
		{"Pacific/Apia", "every day 7:00", "2011-12-29 12:00 -10:00", []string{"2011-12-31 00:00 +14:00", "2011-12-31 07:00 +14:00"}},

		// Shown twice.
		{"Europe/Berlin", "every day 2:30", "2027-10-30 12:00 +02:00", []string{"2027-10-31 02:30 +02:00", "2027-11-01 02:30 +01:00"}},
		{"Europe/Berlin", "every day 2:30", "2027-10-31 02:10 +01:00", []string{"2027-11-01 02:30 +01:00"}},
		{"Europe/Berlin", "every 15 minutes", "2027-10-31 02:30 +02:00", []string{"2027-10-31 02:45 +02:00", "2027-10-31 03:00 +01:00"}},
		{"Europe/Berlin", "every hour", "2027-10-31 01:00 +02:00", []string{"2027-10-31 02:00 +02:00", "2027-10-31 03:00 +01:00"}},
		{"Europe/Berlin", "once 2027-10-31 2:30", "2027-10-31 02:30 +02:00", []string{""}},
		{"America/Santiago", "every day 23:30", "2027-04-03 12:00 -03:00", []string{"2027-04-03 23:30 -03:00", "2027-04-04 23:30 -04:00"}},
	} {
		loc, err := time.LoadLocation(c.zone)
		if err != nil {
			t.Fatal(err)
		}
		s, err := Parse(c.time)
		if err != nil {
			t.Fatal(err)
		}
		after := at(t, c.after)
		for _, want := range c.want {
			got := s.Next(after, loc)
			if want == "" {
				if !got.IsZero() {
					t.Errorf("%s: %q after %s: %s, want none", c.zone, c.time, after, got)
				}
				break
			}
			if !got.Equal(at(t, want)) {
				t.Errorf("%s: %q after %s: %s, want %s", c.zone, c.time, after, got, want)
				break
			}
			after = got
		}
	}
	if got := (Schedule{}).Next(time.Now(), time.UTC); !got.IsZero() {
		t.Errorf("the zero schedule comes at %s", got)
	}
}
