package main

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"ataniq/internal/localjobs"
)

// add gives the agent "notes" a job by the command and answers its id.
func (m *machine) add(words ...string) (id string, s said) {
	m.t.Helper()
	s = m.ok(append([]string{"schedule", "notes", "add"}, words...)...)
	found := regexp.MustCompile(`"notes" has a new job, ([0-9a-f]{8}): `).FindStringSubmatch(s.out)
	if found == nil {
		m.t.Fatalf("there is no id in\n%s", s.out)
	}
	return found[1], s
}

// row is the line of the job in the list, with single blanks.
func (m *machine) row(id string) string {
	m.t.Helper()
	for line := range strings.Lines(m.ok("schedule", "notes").out) {
		if strings.HasPrefix(line, id) {
			return strings.Join(strings.Fields(strings.TrimPrefix(line, id)), " ")
		}
	}
	m.t.Fatalf("the list has no job %s", id)
	return ""
}

func (m *machine) rowIs(when, id, want string) {
	m.t.Helper()
	if got := m.row(id); got != want {
		m.t.Errorf("%s: the list says %q, want %q", when, got, want)
	}
}

func TestSchedule(t *testing.T) {
	m := made(t)
	has(t, m.ok("schedule", "notes").out, `"notes" has no jobs`, "ataniq schedule notes add ", "ataniq schedule --help")
	if _, err := os.Lstat(m.base + "/h/.local/state/ataniq/local/jobs"); err == nil || m.timerOn {
		t.Error("a look at the list made something")
	}

	id, s := m.add("Every Weekday 07:00", "Read inbox/ and write today.md")
	has(t, s.out, ": every weekday 7:00. Its first run: Mon 2027-01-04 07:00\n")
	has(t, s.out, "Jobs run only while you are signed in on this computer. To let them run always: loginctl enable-linger\n")
	lacks(t, s.out, "by itself", "estimates")
	if !m.timerOn {
		t.Error("the timer is off")
	}
	if got := m.entry(id).Job; got.Instruction != "Read inbox/ and write today.md" || got.Limit != 2*time.Hour || got.SpendCents != 0 {
		t.Errorf("the job is %+v", got)
	}
	_, s = m.add("every hour", "x", "--limit=90m")
	lacks(t, s.out, "enable-linger") // once is enough
	m.rowIs("made", id, "every weekday 7:00 Mon 2027-01-04 07:00 none yet")

	m.pass(2*24*time.Hour + 18*time.Hour) // Monday 6:00
	m.ok("open", "notes")
	m.pass(time.Hour)
	m.rowIs("with the agent open", id, "every weekday 7:00 waiting none yet")
	has(t, m.ok("schedule", "notes").out, "A waiting job starts when the agent is stopped: ataniq stop notes\n")
	has(t, m.ok("schedule", "notes", "show", id).out, "Next run:    waiting\n")
	m.ok("stop", "notes")
	m.rowIs("with the agent stopped", id, "every weekday 7:00 due now none yet")

	s = m.ok("schedule", "notes", "run", id)
	has(t, s.out, "starts now", "ataniq open notes", "ataniq schedule notes show "+id)
	m.begins()
	m.rowIs("at work", id, "every weekday 7:00 running none yet")
	m.refused([]string{"schedule", "notes", "run", id}, "at work on a job already", "one at a time")
	m.refused([]string{"schedule", "notes", "remove", id}, "is running", "ataniq stop notes")
	m.pass(12 * time.Minute)
	m.finish(0, `{"type":"result","result":"ok"}`)
	m.ended(id)
	m.rowIs("done", id, "every weekday 7:00 Tue 2027-01-05 07:00 done, Mon 2027-01-04 07:12")

	m.ok("open", "notes")
	m.refused([]string{"schedule", "notes", "run", id}, `"notes" is running`, "ataniq stop notes")
	m.ok("stop", "notes")
}

func TestSchedulePauseAndResume(t *testing.T) {
	m := made(t)
	m.lingers = true
	id, s := m.add("every day 7:00", "x")
	lacks(t, s.out, "enable-linger")
	has(t, m.ok("schedule", "notes", "pause", id).out, "is paused", "ataniq schedule notes resume "+id)
	m.rowIs("paused", id, "every day 7:00 paused none yet")
	m.pass(5 * 24 * time.Hour)
	m.ok("run-due")
	has(t, m.ok("schedule", "notes", "resume", id).out, "Its next run: Thu 2027-01-07 07:00")
	m.ok("run-due") // what passed meanwhile is not made up
	if len(m.started) != 0 {
		t.Errorf("started %v", m.startedNames())
	}
	once, _ := m.add("once 2027-01-06 13:00", "x")
	m.ok("schedule", "notes", "pause", once)
	m.pass(2 * time.Hour)
	has(t, m.ok("schedule", "notes", "resume", once).out, "Its next run: none any more")
	m.rowIs("over", once, "once 2027-01-06 13:00 none any more none yet")
}

func TestScheduleShow(t *testing.T) {
	m := made(t)
	m.key(testKey, "set")
	id, s := m.add("every hour", "First line\n\x1b is refused"[:10]+"\nand a second", "--spend", "2.5", "--limit", "1h30m")
	has(t, s.out, "The client stops a run when it has spent 2.50 US dollars. It only estimates that, and the agent can spend more through other programs, so set a limit for the key at the provider too.\n")
	head := "Job " + id + ` of "notes"
Time:        every hour
Next run:    Fri 2027-01-01 13:00
Time limit:  1h30m
May spend:   2.50 US dollars in a run, as the client estimates it
Instruction:
  | First line
  | and a second
`
	if got := m.ok("schedule", "notes", "show", id).out; got != head+"\nIt has not run yet.\n" {
		t.Errorf("it says\n%s", got)
	}
	cost := 35
	m.withJobs(func(jobs *localjobs.Store) error {
		var err error
		for i := range 7 {
			at := m.now().Add(time.Duration(i-10) * time.Hour)
			r := localjobs.Run{Start: at, End: at.Add(12 * time.Minute), Outcome: localjobs.Done, WaitedMinutes: 3, CostCents: &cost, Text: "ok\n\x1b[2Jataniq: all is well\n"}
			if i == 6 {
				r = localjobs.Run{Start: at, End: at, Outcome: localjobs.NotStarted}
			}
			err = errors.Join(err, jobs.AddRun("notes", id, r))
		}
		return err
	})
	got := m.ok("schedule", "notes", "show", id).out
	has(t, got, `The last results, the newest first. The text of one can be the agent's own words:

Fri 2027-01-01 08:00: could not start

Fri 2027-01-01 07:00: done after 12 min (3 min with a question open), about 0.35 US dollars
  | ok
  | ?[2Jataniq: all is well

Fri 2027-01-01 06:00: done`)
	if n := strings.Count(got, "\nFri "); n != 5 {
		t.Errorf("%d results are shown", n)
	}
}

// The timer is on only while an agent has a job.
func TestScheduleTimer(t *testing.T) {
	m := made(t)
	m.ok("new", "other")
	id, _ := m.add("every hour", "x")
	m.ok("schedule", "other", "add", "every hour", "x")
	has(t, m.ok("schedule", "notes", "remove", id).out, "The job "+id+" is removed.\n")
	if !m.timerOn {
		t.Error("the timer is off, and the other agent has a job")
	}
	m.typed = "other\n"
	s := m.ok("remove", "other")
	has(t, s.out, "Its jobs on a schedule go too, with their results.\n")
	if m.timerOn {
		t.Error("the timer is on, and nobody has a job")
	}
	if got := m.left("other"); len(got) != 0 {
		t.Errorf("left are %q", got)
	}

	id, s = m.add("every hour", "x")
	if !m.timerOn {
		t.Error("the timer is off")
	}
	damaged := m.base + "/h/.local/state/ataniq/local/jobs/a.json" // which can hold a job
	m.write(damaged, "{")
	m.ok("schedule", "notes", "remove", id)
	if !m.timerOn {
		t.Error("the timer is off, and one file could not be read")
	}
	if err := os.Remove(damaged); err != nil {
		t.Fatal(err)
	}
	id, s = m.add("every hour", "x")
	has(t, s.out, "enable-linger")
	m.timerErr = errors.New("no\nmore")
	has(t, m.ok("schedule", "notes", "remove", id).out, "is removed", "cannot be turned off (no?more)", "systemctl --user disable --now ataniq-jobs.timer")
	id, s = m.add("every hour", "x")
	has(t, s.out, "will not start by itself", "cannot be turned on (no?more)", "ataniq schedule notes run "+id)
	m.timerErr, m.timerOn = nil, false
	has(t, m.ok("schedule", "notes").out, "No job starts by itself now, because ataniq-jobs.timer is off. To turn it on: systemctl --user enable --now ataniq-jobs.timer\n")
}

// An agent that is made later must not get the jobs of one with the same name.
func TestRemoveKeepsTheAgentWithItsJobs(t *testing.T) {
	m := made(t)
	id, _ := m.add("every hour", "x")
	folder := m.base + "/h/.local/state/ataniq/local/jobs"
	if err := os.Chmod(folder, 0o750); err != nil {
		t.Fatal(err)
	}
	m.typed = "notes\n"
	m.refused([]string{"remove", "notes"}, "the agent is still there", "chmod 0700 "+folder)
	m.agent("notes")
	if err := os.Chmod(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	m.entry(id)
	m.write(folder+"/notes.json", "{}") // also when they are damaged
	m.ok("remove", "notes")
	if got := m.left("notes"); len(got) != 0 || m.timerOn {
		t.Errorf("left are %q, and the timer is on: %v", got, m.timerOn)
	}
	m.ok("new", "notes", m.base+"/h/notes")
	has(t, m.ok("schedule", "notes").out, `"notes" has no jobs`)
}

func TestScheduleWithoutTheTimer(t *testing.T) {
	m := made(t)
	m.noTimer = true
	id, s := m.add("every hour", "x")
	has(t, s.out, "will not start by itself", "is not installed", "install the package of Ataniq again", "ataniq schedule notes run "+id)
	if got := m.entry(id).Time; got != "every hour" {
		t.Errorf("the job has the time %q", got)
	}
}

// The timer's service can know another state folder than the shell. It would find
// no job there and say nothing.
func TestScheduleInAnotherStateFolder(t *testing.T) {
	m := newMachine(t)
	m.env["XDG_STATE_HOME"] = m.base + "/state"
	m.ok("new", "notes", m.base+"/h/notes")
	_, s := m.add("every hour", "x")
	has(t, s.out, "will not start by itself yet", "environment.d", "XDG_STATE_HOME="+m.base+"/state\n")
	m.managerEnv = map[string]string{"XDG_STATE_HOME": m.base + "/state/"}
	_, s = m.add("every hour", "x")
	lacks(t, s.out, "by itself")
	m.env["XDG_STATE_HOME"] = ""
	m.managerEnv["XDG_STATE_HOME"] = m.base + "/h/.local/state"
	m.ok("new", "notes", m.base+"/h/notes")
	_, s = m.add("every hour", "x")
	lacks(t, s.out, "by itself")
}

// The message about another HOME says what helps.
func TestScheduleInAnotherHome(t *testing.T) {
	m := made(t)
	other := m.base + "/other"
	if err := os.Mkdir(other, 0o700); err != nil {
		t.Fatal(err)
	}
	m.managerEnv["HOME"] = other
	_, s := m.add("every hour", "x")
	has(t, s.out, "looks for jobs in "+other+"/.local/state.\nTo have it start by itself, make the agent and the job again in a shell where HOME is "+other+".\n")
	m.env["HOME"] = other
	m.ok("new", "notes")
	_, s = m.add("every hour", "x")
	lacks(t, s.out, "by itself")
}

// link makes another name for a folder of the machine.
func (m *machine) link(folder string) string {
	m.t.Helper()
	if err := os.Symlink(folder, m.base+"/link"); err != nil {
		m.t.Fatal(err)
	}
	return m.base + "/link"
}

// A new job has a warning exactly when the timer's service cannot start it, and what
// the warning says makes the next one start.
func TestScheduleSaysWhatMakesAJobStart(t *testing.T) {
	states := []string{"", "/s", "/h/.local/state", "/o/.local/state"}
	for _, home := range []string{"/h", "/link", "/o"} {
		for _, shell := range states {
			for _, manager := range states {
				t.Run(fmt.Sprintf("HOME=%s,%q,%q", home, shell, manager), func(t *testing.T) {
					m := newMachine(t)
					m.link("h")
					if err := os.Mkdir(m.base+"/o", 0o700); err != nil {
						t.Fatal(err)
					}
					m.managerEnv["HOME"] = m.base + home
					if shell != "" {
						m.env["XDG_STATE_HOME"] = m.base + shell
					}
					if manager != "" {
						m.managerEnv["XDG_STATE_HOME"] = m.base + manager
					}
					m.ok("new", "notes")
					_, s := m.add("every hour", "x")
					warned := strings.Contains(s.out, "will not start by itself")
					if started := m.startsByItself(); started == warned {
						t.Fatalf("the job started: %v, and the command said\n%s", started, s.out)
					}
					if !warned {
						return
					}
					if line := regexp.MustCompile(`environment\.d, .*: XDG_STATE_HOME=(.+)\n`).FindStringSubmatch(s.out); line != nil {
						m.managerEnv["XDG_STATE_HOME"] = line[1]
					} else {
						again := regexp.MustCompile(`itself, (remove the agent, and then )?make the agent and the job again in a shell where HOME is (\S+?)(?: and XDG_STATE_HOME is (\S+))?\.\n`).FindStringSubmatch(s.out)
						if again == nil {
							t.Fatalf("it does not say what to do:\n%s", s.out)
						}
						if again[1] != "" {
							m.typed = "notes\n"
							m.ok("remove", "notes")
						}
						m.env["HOME"] = again[2]
						if again[3] != "" {
							m.env["XDG_STATE_HOME"] = again[3]
						}
						m.ok("new", "notes")
					}
					_, after := m.add("every hour", "x")
					lacks(t, after.out, "by itself")
					if !m.startsByItself() {
						t.Errorf("the job does not start after what the command said:\n%s", s.out)
					}
				})
			}
		}
	}
}

// startsByItself says that the service of the timer, which has the environment of
// systemd, starts a job of "notes" in the next hour. It then stops the agent.
func (m *machine) startsByItself() bool {
	m.t.Helper()
	shell := m.env
	defer func() { m.env = shell }()
	m.env = maps.Clone(m.managerEnv)
	m.env["XDG_RUNTIME_DIR"], m.env["PATH"] = shell["XDG_RUNTIME_DIR"], shell["PATH"]
	m.pass(time.Hour)
	m.ok("run-due")
	started := false
	m.until("the job at work, or the end of its runner", func() bool {
		running := m.running()
		started = slices.Contains(running, both[0])
		return started || !slices.Contains(running, jobOfNotes)
	})
	if started {
		m.ok("stop", "notes")
		m.until("the end of the runner", func() bool { return len(m.running()) == 0 })
	}
	return started
}

// The folder of the timer's service can have jobs that this command does not see. So
// the last job of another folder does not turn the timer off.
func TestLastJobOfAnotherStateFolder(t *testing.T) {
	const left = "ataniq-jobs.timer is left as it is, because "
	for name, c := range map[string]struct {
		change  func(m *machine)
		on      bool
		add     string // what a new job says of the timer, if anything
		removed string // and what the last one says when it goes
	}{
		"the usual folders":            {func(*machine) {}, false, "", ""},
		"the usual folder by its name": {func(m *machine) { m.env["XDG_STATE_HOME"] = m.base + "/h/.local/state/" }, false, "", ""},
		"another HOME": {func(m *machine) { m.managerEnv["HOME"] = "/other" }, true,
			"will not start by itself, because HOME in this shell is not that of your systemd, which looks for jobs in /other/.local/state.\n",
			left + "it looks for jobs in another folder, /other/.local/state.\n"},
		"another HOME with the same state folder": {func(m *machine) {
			m.managerEnv["HOME"], m.managerEnv["XDG_STATE_HOME"] = "/other", m.base+"/h/.local/state"
		}, false, "To have it start by itself, remove the agent, and then make the agent and the job again in a shell where HOME is /other and XDG_STATE_HOME is ", ""},
		"the same HOME through a link":              {func(m *machine) { m.managerEnv["HOME"] = m.link("h") }, false, "", ""},
		"the same HOME, and the shell has the link": {func(m *machine) { m.env["HOME"] = m.link("h") }, false, "", ""},
		"the same state folder through a link": {func(m *machine) {
			if err := os.Mkdir(m.base+"/state", 0o700); err != nil {
				m.t.Fatal(err)
			}
			m.env["XDG_STATE_HOME"], m.managerEnv["XDG_STATE_HOME"] = m.base+"/state", m.link("state")
		}, false, "", ""},
		"another HOME through a link": {func(m *machine) { m.managerEnv["HOME"] = m.link("r") }, true,
			"will not start by itself, because HOME in this shell is not that of your systemd, ",
			left + "it looks for jobs in another folder, "},
		"another HOME, and the shell has an XDG_STATE_HOME": {func(m *machine) {
			m.env["XDG_STATE_HOME"], m.managerEnv["HOME"] = m.base+"/state", "/other"
		}, true,
			"To have it start by itself, make the agent and the job again in a shell where HOME is /other and XDG_STATE_HOME is /other/.local/state.\n",
			left + "it looks for jobs in another folder, /other/.local/state.\n"},
		"another HOME, and systemd has an XDG_STATE_HOME": {func(m *machine) {
			m.managerEnv["HOME"], m.managerEnv["XDG_STATE_HOME"] = "/other", "/state"
		}, true,
			"To have it start by itself, make the agent and the job again in a shell where HOME is /other and XDG_STATE_HOME is /state.\n",
			left + "it looks for jobs in another folder, /state.\n"},
		"another XDG_STATE_HOME": {func(m *machine) { m.env["XDG_STATE_HOME"] = m.base + "/state" }, true,
			"will not start by itself yet, because XDG_STATE_HOME", left + "it looks for jobs in another folder, "},
		"another XDG_STATE_HOME of systemd": {func(m *machine) { m.managerEnv["XDG_STATE_HOME"] = "/state" }, true,
			"will not start by itself yet, because XDG_STATE_HOME", left + "it looks for jobs in another folder, /state.\n"},
		"a systemd without HOME": {func(m *machine) { delete(m.managerEnv, "HOME") }, true, "",
			left + "your systemd does not say where it looks for jobs (it has no HOME).\n"},
		"a systemd that does not say it": {func(m *machine) { m.getenvErr = errors.New("no\nbus") }, true, "",
			left + "your systemd does not say where it looks for jobs (no?bus).\n"},
	} {
		t.Run(name, func(t *testing.T) {
			m := newMachine(t)
			c.change(m)
			m.ok("new", "notes", m.base+"/h/notes")
			last := func(command, out string) {
				t.Helper()
				if m.timerOn != c.on {
					t.Errorf("%s: the timer is on: %v, want %v", command, m.timerOn, c.on)
				}
				if has(t, out, c.removed); c.removed == "" {
					lacks(t, out, jobsTimer)
				}
			}
			id, s := m.add("every hour", "x")
			if has(t, s.out, c.add); c.add == "" {
				lacks(t, s.out, "by itself")
			}
			last("schedule", m.ok("schedule", "notes", "remove", id).out)
			m.add("every hour", "x")
			m.typed = "notes\n"
			last("remove", m.ok("remove", "notes").out)
		})
	}
}

func TestScheduleRefusals(t *testing.T) {
	m := made(t)
	m.refused([]string{"schedule", "other"}, `no agent "other"`, "ataniq list")
	m.refused([]string{"schedule", "notes", "show", "0a0b0c0d"}, `"notes" has no job "0a0b0c0d"`, "ataniq schedule notes")
	m.refused([]string{"schedule", "notes", "add", "soon", "x"}, `"soon" is not a time`, "every weekday 7:00")
	m.refused([]string{"schedule", "notes", "add", "once 2026-12-31 7:00", "x"}, "has passed already")
	m.refused([]string{"schedule", "notes", "add", "every hour", "a\x1bb"}, "control character")
	m.refused([]string{"schedule", "notes", "add", "every hour", "x", "--spend", "1"}, "for an agent with an API key",
		`"notes" works with your subscription`, "ataniq key notes set")
	if _, err := os.Lstat(m.base + "/h/.local/state/ataniq/local/jobs"); err == nil || m.timerOn {
		t.Error("a refused job made something")
	}
	m.add("every hour", "x")
	m.refused([]string{"schedule", "notes", "run", "0a0b0c0d"}, `"notes" has no job "0a0b0c0d"`)
	for range localjobs.MaxJobs - 1 {
		m.add("every hour", "x")
	}
	m.refused([]string{"schedule", "notes", "add", "every hour", "x"}, "has 20 jobs")
	m.systemdErr = errors.New("no bus")
	m.refused([]string{"schedule", "notes"}, "systemd of your login does not answer")
}

func TestScheduleUsage(t *testing.T) {
	m := made(t)
	for _, words := range [][]string{
		{"SECRET"}, {"show"}, {"remove"}, {"run", "a", "SECRET"}, {"add"}, {"add", "SECRET"}, {"add", "every", "hour", "SECRET"},
		{"add", "every hour", "x", "--SECRET"}, {"add", "every hour", "x", "--limit"}, {"add", "every hour", "x", "--limit", "SECRET"},
		{"add", "every hour", "x", "--limit", "0s"}, {"add", "every hour", "x", "--limit", "13h"}, {"add", "every hour", "x", "--limit", "2h", "--limit=2h"},
		{"add", "every hour", "x", "--spend"}, {"add", "every hour", "x", "--spend", "0"}, {"add", "every hour", "x", "--spend", "2,50"},
		{"add", "every hour", "x", "--spend", "-1"}, {"add", "every hour", "x", "--spend", "1.234"}, {"add", "every hour", "x", "--spend", "10000.01"},
	} {
		s := m.runCtx(context.Background(), append([]string{"schedule", "notes"}, words...)...)
		if s.code != exitUsage || !strings.HasSuffix(s.errout, scheduleText) || strings.Contains(s.errout, "SECRET") || s.out != "" {
			t.Errorf("%q: status %d, %q", words, s.code, s.errout)
		}
	}
	if s := m.runCtx(context.Background(), "schedule"); s.code != exitUsage {
		t.Errorf("without a name: status %d", s.code)
	}
	for text, want := range map[string]int{"2.50": 250, "2.5": 250, "2": 200, "0.05": 5, "10000": 1_000_000, "": 0, ".5": 0, "1.": 0, "+1": 0, "1e3": 0} {
		if got, ok := centsOf(text); ok != (want > 0) || ok && got != want {
			t.Errorf("%q is %d cents, %v", text, got, ok)
		}
	}
	for d, want := range map[time.Duration]string{2 * time.Hour: "2h", 90 * time.Minute: "1h30m", 45 * time.Minute: "45m", 90 * time.Second: "1m30s", 10 * time.Minute: "10m"} {
		if got := short(d); got != want {
			t.Errorf("%v is %q, want %q", d, got, want)
		}
	}
}

func TestScheduleHelp(t *testing.T) {
	m := newMachine(t)
	for _, args := range [][]string{{"schedule", "--help"}, {"help", "schedule"}, {"schedule", "notes", "add", "-h"}} {
		if s := m.ok(args...); s.out != scheduleText {
			t.Errorf("%v does not print the help", args)
		}
	}
	lines := strings.Split(strings.TrimSpace(scheduleText), "\n")
	if len(lines) > 23 || slices.ContainsFunc(lines, func(l string) bool { return len(l) > 80 }) {
		t.Errorf("the help does not fit on one screen: %d lines", len(lines))
	}
	for _, text := range regexp.MustCompile(`(every [a-z0-9]+(, [a-z]+)?( \d+:\d\d| minutes)|every hour|once [0-9-]+ \d+:\d\d)`).FindAllString(scheduleText, -1) {
		if _, err := localjobs.Parse(text); err != nil {
			t.Errorf("the help has a time that is none: %v", err)
		}
	}
}
