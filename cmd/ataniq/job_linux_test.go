package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"slices"
	"strings"
	"testing"
	"time"

	"ataniq/internal/leadholder/session"
	"ataniq/internal/localagent"
	"ataniq/internal/localjobs"
)

const jobOfNotes = "ataniq-job-notes.service"

// withJobs runs do with the store of the jobs, whose folder it makes.
func (m *machine) withJobs(do func(*localjobs.Store) error) {
	m.t.Helper()
	folder := m.base + "/h/.local/state/ataniq/local/jobs"
	if err := os.MkdirAll(folder, 0o700); err != nil {
		m.t.Fatal(err)
	}
	jobs, err := localjobs.Open(folder)
	if err == nil {
		err = errors.Join(do(jobs), jobs.Close())
	}
	if err != nil {
		m.t.Fatal(err)
	}
}

// job gives the agent "notes" a job and answers its id.
func (m *machine) job(j localjobs.Job) string {
	m.t.Helper()
	j.Agent = "notes"
	if j.Time == "" {
		j.Time = "every day 7:00"
	}
	if j.Instruction == "" {
		j.Instruction = "write today.md"
	}
	m.withJobs(func(jobs *localjobs.Store) error {
		made, err := localjobs.NewJob(j, m.now())
		if err == nil {
			made, err = jobs.Add(made)
		}
		j = made
		return err
	})
	return j.ID
}

func (m *machine) entry(id string) localjobs.Entry {
	m.t.Helper()
	var found localjobs.Entry
	m.withJobs(func(jobs *localjobs.Store) (err error) {
		found, err = jobOf(jobs, "notes", id)
		return err
	})
	return found
}

// until waits for what the runner of a job does in the background.
func (m *machine) until(what string, is func() bool) {
	m.t.Helper()
	for end := time.Now().Add(20 * time.Second); !is(); time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			m.t.Fatalf("in vain waited for: %s; running are %v", what, m.running())
		}
	}
}

// begins waits until the agent is at work on its job and its runner watches it.
func (m *machine) begins() {
	m.t.Helper()
	m.until("the job at work", func() bool { return slices.Contains(m.running(), both[0]) })
	a := m.app(nil, nil)
	lock, err := a.lock(context.Background(), m.agent("notes")) // which the runner has while it starts
	if err != nil {
		m.t.Fatal(err)
	}
	lock.Close()
}

// A command that waits for a lock says so, also when a test gave it no place for
// that, as begins does.
func TestLockOfAnAppWithoutOutput(t *testing.T) {
	m := made(t)
	ag := m.agent("notes")
	held, err := m.app(nil, nil).lock(context.Background(), ag)
	if err != nil {
		t.Fatal(err)
	}
	a := m.app(nil, nil)
	waits := make(chan struct{})
	said := a.errout
	a.errout = writerFunc(func(b []byte) (int, error) {
		defer close(waits) // it says this once
		return said.Write(b)
	})
	go func() {
		<-waits
		held.Close()
	}()
	lock, err := a.lock(context.Background(), ag)
	if err != nil {
		t.Fatal(err)
	}
	lock.Close()
}

type writerFunc func([]byte) (int, error)

func (f writerFunc) Write(b []byte) (int, error) { return f(b) }

// ended waits until the runner is gone, and answers the last run.
func (m *machine) ended(id string) localjobs.Run {
	m.t.Helper()
	m.until("the end of the runner", func() bool { return !slices.Contains(m.running(), jobOfNotes) })
	e := m.entry(id)
	if e.Begun != nil {
		m.t.Errorf("the run has no end: %+v", e.Begun)
	}
	if got := m.running(); len(got) != 0 {
		m.t.Errorf("%v still run", got)
	}
	return e.Last()
}

// finish ends the agent at its job, with the status and the last screen.
func (m *machine) finish(status int, screen string) {
	m.t.Helper()
	m.mu.Lock()
	defer m.mu.Unlock()
	p := m.units[both[0]]
	if p == nil || !p.job {
		m.t.Fatal("no agent is at work on a job")
	}
	p.status, p.screen = status, screen
	p.end()
}

// waitedFor is what the network helper keeps of the open questions.
func (m *machine) waitedFor(is string) {
	m.t.Helper()
	folder := m.base + "/r/ataniq/helper/notes"
	if err := os.MkdirAll(folder, 0o700); err != nil {
		m.t.Fatal(err)
	}
	m.write(folder+"/new", is)
	if err := os.Rename(folder+"/new", folder+"/waited"); err != nil {
		m.t.Fatal(err)
	}
}

func TestJob(t *testing.T) {
	m := made(t)
	id := m.job(localjobs.Job{Instruction: "Read inbox/\nand write today.md"})
	m.ok("run-due")
	if got := m.startedNames(); len(got) != 0 {
		t.Fatalf("started %v before the time", got)
	}
	m.pass(19 * time.Hour)
	m.ok("run-due")
	m.begins()
	if got, want := m.startedNames(), []string{jobOfNotes, both[1], both[0]}; !slices.Equal(got, want) {
		t.Fatalf("started %v, want %v", got, want)
	}

	runner := m.started[0]
	if !slices.Equal(runner.Argv, []string{"/usr/lib/ataniq/ataniq", "run-job", "notes", id}) || !runner.AskOne ||
		!slices.Equal(runner.Env, []string{"XDG_RUNTIME_DIR=" + m.base + "/r", "HOME=" + m.base + "/h", "XDG_STATE_HOME=", "XDG_CONFIG_HOME="}) {
		t.Errorf("the unit of the job is %+v", runner)
	}
	argv := m.started[2].Argv
	if want := []string{
		"/usr/lib/ataniq/ataniq-holder", "--local", "notes", "--epoch", "1", "--launch-intent", flagOf(argv, "--launch-intent"),
		"--cols", "500", "--rows", "200", "--job",
	}; !slices.Equal(argv, want) {
		t.Errorf("the holder gets\n%q, want\n%q", argv, want)
	}
	if !slices.Equal(m.work, []string{"Read inbox/\nand write today.md"}) {
		t.Errorf("the agent's work is %q", m.work)
	}
	start := m.now()
	if e := m.entry(id); e.Begun == nil || !e.Begun.Start.Equal(start) || e.Begun.Epoch != 1 || len(e.Runs) != 0 {
		t.Errorf("while it runs there is %+v", e)
	}

	// Nobody waits for it, and nothing is started twice.
	m.ok("run-due")
	m.waitedFor(`{"waited_ms":300000}`)
	m.pass(12 * time.Minute)
	m.finish(0, `{"type":"result","subtype":"success","is_error":false,"result":"Wrote today.md.","total_cost_usd":0.12}`)
	got := m.ended(id)
	want := localjobs.Run{Start: start.UTC(), End: start.Add(12 * time.Minute).UTC(), Outcome: localjobs.Done, Text: "Wrote today.md.", WaitedMinutes: 5}
	if got != want { // with no cost, which a subscription has not
		t.Errorf("the run is %+v, want %+v", got, want)
	}
	m.ok("run-due")
	if got := m.startedNames(); len(got) != 3 {
		t.Errorf("started %v", got)
	}
	if len(m.windows) != 0 {
		t.Errorf("there was a window: %q", m.windows)
	}

	// The next day it goes on with the conversation.
	m.spoke()
	m.pass(24 * time.Hour)
	m.ok("run-due")
	m.begins()
	if argv := m.started[5].Argv; strings.Join(argv[len(argv)-2:], " ") != "--continue --job" {
		t.Errorf("the holder gets %q", argv)
	}
	m.finish(0, "")
	if got := m.ended(id); got.Outcome != localjobs.Done || !strings.Contains(got.Text, "left no answer") {
		t.Errorf("without an answer the run is %+v", got)
	}
}

func TestJobWithAKey(t *testing.T) {
	m := made(t)
	m.key(testKey, "set")
	id := m.job(localjobs.Job{SpendCents: 250})
	m.pass(19 * time.Hour)
	m.ok("run-due")
	m.begins()
	if argv := m.started[2].Argv; strings.Join(argv[len(argv)-3:], " ") != "--job --job-cents 250" {
		t.Errorf("the holder gets %q", argv)
	}
	m.finish(0, `{"type":"result","result":"ok","total_cost_usd":1.006}`)
	if got := m.ended(id); got.Outcome != localjobs.Done || got.CostCents == nil || *got.CostCents != 101 {
		t.Errorf("the run is %+v", got)
	}
}

func TestJobResults(t *testing.T) {
	m := made(t)
	ag := m.agent("notes")
	a := m.app(nil, nil)
	job := localjobs.Job{SpendCents: 50}
	for name, c := range map[string]struct {
		status  int
		answer  string
		outcome localjobs.Outcome
		text    string
	}{
		"done":                 {0, `{"type":"result","result":"a\nb"}`, localjobs.Done, "a\nb"},
		"it says it failed":    {0, `{"type":"result","is_error":true,"result":"no login"}`, localjobs.Failed, "no login"},
		"another end":          {0, `{"type":"result","subtype":"error_during_execution","errors":["a","b"]}`, localjobs.Failed, "a\nb"},
		"a status":             {1, `{"type":"result","result":"all is well"}`, localjobs.Failed, "all is well"},
		"no answer":            {3, "a trace", localjobs.Failed, "The client ended with status 3 and left no answer that can be read."},
		"an answer of numbers": {0, `{"type":"result","result":1}`, localjobs.Done, "The client ended with status 0 and left no answer that can be read."},
		"the spending limit":   {1, `{"type":"result","subtype":"error_max_budget_usd","total_cost_usd":0.4}`, localjobs.SpendLimit, ""},
		"... in other words":   {1, `{"type":"result","is_error":true,"total_cost_usd":0.5}`, localjobs.SpendLimit, ""},
		"done for all of it":   {0, `{"type":"result","result":"ok","total_cost_usd":0.6}`, localjobs.Done, "ok"},
		"a cost below 0":       {1, `{"type":"result","total_cost_usd":-9}`, localjobs.Failed, ""},
		"a mad cost":           {0, `{"type":"result","total_cost_usd":1e300}`, localjobs.Done, ""},
		"stopped from outside": {143, "", localjobs.Stopped, "The client ended with status 143 and left no answer that can be read."},
		"killed":               {137, "", localjobs.Failed, "The client ended with status 137 and left no answer that can be read."},
	} {
		rec, err := json.Marshal(session.FinalRecord{
			Epoch: "7", Facts: session.Facts{Status: &session.ExitStatus{Status: c.status}},
			Screen: session.FinalScreen{Cols: localagent.JobCols, Text: c.answer},
		})
		if err != nil {
			t.Fatal(err)
		}
		m.write(ag.HolderState+"/"+session.FinalName, string(rec))
		if got := a.result(ag, job, 7); got.Outcome != c.outcome || got.Text != c.text || got.CostCents != nil {
			t.Errorf("%s: %+v", name, got)
		}
		if got := a.result(ag, localjobs.Job{}, 7); c.outcome == localjobs.SpendLimit && got.Outcome != localjobs.Failed {
			t.Errorf("%s, without a limit: %+v", name, got)
		}
	}
	if got := a.result(ag, job, 8); got.Outcome != localjobs.Failed || !strings.Contains(got.Text, "of another start") {
		t.Errorf("no record: %+v", got)
	}
}

// The holder can be gone before the first question to it.
func TestJobThatIsDoneAtOnce(t *testing.T) {
	m := made(t)
	m.holder = holderIsDone
	id := m.job(localjobs.Job{})
	m.pass(19 * time.Hour)
	m.ok("run-due")
	m.until("a run", func() bool { return len(m.entry(id).Runs) == 1 })
	if got := m.ended(id); got.Outcome != localjobs.Done || got.Text != "quick" {
		t.Errorf("the run is %+v", got)
	}
}

func TestJobTimeLimit(t *testing.T) {
	const hour = 3_600_000
	for name, c := range map[string]struct {
		waited string // of the questions, at the time at
		at     time.Duration
		over   bool
	}{
		"at work":                 {"", 2*time.Hour - time.Second, false},
		"at the limit":            {"", 2 * time.Hour, true},
		"with a question":         {fmt.Sprintf(`{"waited_ms":%d}`, 5*hour), 7*time.Hour - time.Second, false},
		"after a question":        {fmt.Sprintf(`{"waited_ms":%d}`, 5*hour), 7 * time.Hour, true},
		"a question open":         {`{"waited_ms":0,"open_since":"2027-01-02T17:00:00Z"}`, 25 * time.Hour, false},
		"a question for too long": {`{"waited_ms":0,"open_since":"2027-01-02T16:00:00Z"}`, 26 * time.Hour, true},
		"no time in the file":     {"x", 2 * time.Hour, true},
	} {
		t.Run(name, func(t *testing.T) {
			m := made(t)
			id := m.job(localjobs.Job{})
			m.pass(19 * time.Hour)
			m.ok("run-due")
			m.begins()
			if c.waited != "" {
				m.waitedFor(c.waited)
			}
			m.pass(c.at)
			if !c.over {
				time.Sleep(30 * time.Millisecond)
				if got := m.running(); !slices.Contains(got, both[0]) {
					t.Fatalf("running are %v", got)
				}
				m.finish(0, "")
				m.ended(id)
				return
			}
			if got := m.ended(id); got.Outcome != localjobs.TimeLimit || got.End.Sub(got.Start) != c.at {
				t.Errorf("the run is %+v", got)
			}
		})
	}
}

// Stop ends the job too. So does a signal to its unit, which is how the service for
// the phone stops it.
func TestStopOfAJob(t *testing.T) {
	m := made(t)
	m.slowToStop = true // and the runner waits for its end
	id := m.job(localjobs.Job{})
	type way struct {
		name  string
		deaf  bool // the holder does not end when it is asked
		limit time.Duration
		stop  func()
	}
	patient := m.lim.stop
	command := way{"the command", false, patient, func() {
		has(t, m.ok("stop", "notes").out, `"notes" is stopped`, "ataniq open notes")
	}}
	unit := way{"the unit", false, patient, func() {
		if err := m.Stop(jobOfNotes); err != nil {
			t.Error(err)
		}
	}}
	// Its limit is far below the time that the slow holder takes, so a case that
	// gets this limit by mistake fails.
	deaf := way{"a deaf holder", true, time.Millisecond, func() {
		has(t, m.ok("stop", "notes").out, `"notes" is stopped`)
	}}
	for _, c := range []way{deaf, command, deaf, unit, deaf} {
		m.mu.Lock()
		m.deafToStop = c.deaf
		m.mu.Unlock()
		m.lim.stop = c.limit
		m.pass(24 * time.Hour)
		m.ok("run-due")
		m.begins()
		m.forced = nil
		c.stop()
		if forced := slices.Contains(m.forced, both[0]); forced != c.deaf {
			t.Errorf("%s: by force %v", c.name, m.forced)
		}
		if got := m.ended(id); got.Outcome != localjobs.Stopped || !got.Start.Equal(m.now()) {
			t.Errorf("%s: the run is %+v", c.name, got)
		}
		m.ok("run-due")
		if got := m.running(); len(got) != 0 {
			t.Errorf("%s: it was started again: %v", c.name, got)
		}
	}
}

func TestStopOfAJobThatStarts(t *testing.T) {
	m := made(t)
	id := m.job(localjobs.Job{})
	m.holder = holderSilent
	m.pass(19 * time.Hour)
	m.ok("run-due")
	m.until("the holder", func() bool { return slices.Contains(m.running(), both[0]) })
	m.ok("stop", "notes")
	if got := m.ended(id); got.Outcome != localjobs.Stopped {
		t.Errorf("the run is %+v", got)
	}
}

// A job that cannot start is recorded with the reason, and not tried each minute.
func TestJobThatCannotStart(t *testing.T) {
	for name, c := range map[string]struct {
		fault func(*machine)
		words string
	}{
		"the sandbox": {func(m *machine) { m.holder = holderRefuses }, "its sandbox was refused: inside-failed; nothing of it is left running"},
		"the holder": {func(m *machine) { m.holder, m.holderLog = holderEnds, "ataniq-holder: no \x1b[2J room\n" },
			"it ended before it answered: no ?[2J room; nothing of it is left running"},
		"systemd":   {func(m *machine) { m.startErr[both[0]] = errors.New("no\nmore") }, "systemd cannot run it: no?more"},
		"the key":   {func(m *machine) { m.key(testKey, "set"); os.Remove(m.keyFile("notes")) }, "its key is gone"},
		"a program": {func(m *machine) { m.noProgram = holderProgram }, "install the package of Ataniq again"},
		"the agent": {func(m *machine) { m.write(m.agent("notes").State+"/settings.json", "{}") }, "not what Ataniq wrote"},
	} {
		t.Run(name, func(t *testing.T) {
			m := made(t)
			id := m.job(localjobs.Job{})
			c.fault(m)
			m.pass(19 * time.Hour)
			m.ok("run-due")
			got := m.ended(id)
			if got.Outcome != localjobs.NotStarted || !strings.Contains(got.Text, c.words) || strings.Contains(got.Text, "Try again") {
				t.Errorf("the run is %+v", got)
			}
			before := len(m.started)
			m.pass(time.Minute)
			m.ok("run-due")
			if len(m.started) != before {
				t.Errorf("started again: %v", m.startedNames())
			}
		})
	}
}

// Without an end in the record, the next look at the jobs ends the run.
func TestJobAfterACrash(t *testing.T) {
	cutOff := func(m *machine, id string) {
		m.t.Helper()
		if got := m.entry(id).Last(); got.Outcome != localjobs.Failed || !strings.Contains(got.Text, "cut off") {
			m.t.Errorf("the run is %+v", got)
		}
		if m.entry(id).Begun != nil {
			m.t.Error("the run has no end")
		}
	}
	at := func(t *testing.T) (*machine, string) {
		m := made(t)
		id := m.job(localjobs.Job{})
		m.pass(19 * time.Hour)
		m.ok("run-due")
		m.begins()
		return m, id
	}
	t.Run("of the runner", func(t *testing.T) {
		m, id := at(t)
		m.mu.Lock()
		m.killRunner(jobOfNotes)
		m.mu.Unlock()
		if got := m.running(); !slices.Equal(got, both) || m.entry(id).Begun == nil {
			t.Fatalf("%v run, and the run is %+v", got, m.entry(id))
		}
		m.ok("run-due")
		cutOff(m, id)
		if got := m.running(); len(got) != 0 {
			t.Errorf("%v still run", got)
		}
	})
	t.Run("of the computer", func(t *testing.T) {
		m, id := at(t)
		m.crash()
		m.clearRuntime()
		m.ok("run-due")
		cutOff(m, id)
	})
	t.Run("and then the user opens the agent", func(t *testing.T) {
		m, id := at(t)
		m.crash()
		m.ok("open", "notes")
		m.ok("run-due")
		cutOff(m, id)
		if got := m.running(); !slices.Equal(got, both) {
			t.Errorf("%v run, want the user's agent to go on", got)
		}
	})
	t.Run("that cannot be stopped", func(t *testing.T) {
		m, id := at(t)
		m.mu.Lock()
		m.killRunner(jobOfNotes)
		m.stopErr = errors.New("no answer")
		m.mu.Unlock()
		m.holder, m.lim.stop = holderSilent, 20*time.Millisecond
		m.deafToStop = true
		m.refused([]string{"run-due"}, `the jobs of "notes": the agent "notes" cannot be stopped`)
		if m.entry(id).Begun == nil {
			t.Error("the run has its end, and the agent still runs")
		}
		m.stopErr = nil
		m.ok("run-due")
		cutOff(m, id)
	})
	t.Run("of a start that cannot be taken back", func(t *testing.T) {
		m := made(t)
		id := m.job(localjobs.Job{})
		m.holder, m.stopErr = holderRefuses, errors.New("no answer")
		m.pass(19 * time.Hour)
		m.ok("run-due")
		m.until("the end of the runner", func() bool { return !slices.Contains(m.running(), jobOfNotes) })
		if m.entry(id).Begun == nil {
			t.Error("the run has its end, and the agent may still run")
		}
		m.stopErr = nil
		m.ok("run-due")
		cutOff(m, id)
		if got := m.running(); len(got) != 0 {
			t.Errorf("%v still run", got)
		}
	})
	t.Run("before the agent was started", func(t *testing.T) {
		m := made(t)
		id := m.job(localjobs.Job{})
		m.withJobs(func(jobs *localjobs.Store) error { return jobs.Begin("notes", id, m.now()) })
		m.units[both[1]] = &process{m: m, u: unit{Name: both[1]}}
		m.ok("run-due")
		cutOff(m, id)
		if got := m.running(); len(got) != 0 {
			t.Errorf("%v still run", got)
		}
	})
}

// When the timer is off too, nobody would end the agent at its time limit. The lists
// say so, the job cannot be removed, and a stop ends the run.
func TestJobWithoutRunnerAndTimer(t *testing.T) {
	const gone = "what ends that at its time limit is gone. To end it: ataniq stop notes"
	lists := func(m *machine, say bool) {
		m.t.Helper()
		for _, args := range [][]string{{"list"}, {"schedule", "notes"}} {
			if out := m.ok(args...).out; strings.Contains(out, gone) != say {
				m.t.Errorf("%v speaks of a runner that is gone: %v, want %v\n%s", args, !say, say, out)
			}
		}
	}
	settled := func(m *machine, id string) {
		m.t.Helper()
		if e := m.entry(id); e.Begun != nil || e.Last().Outcome != localjobs.Failed || !strings.Contains(e.Last().Text, "cut off") {
			m.t.Errorf("the job is %+v", e)
		}
		if got := m.running(); len(got) != 0 {
			m.t.Errorf("%v still run", got)
		}
		lists(m, false)
		m.ok("schedule", "notes", "remove", id)
	}
	at := func(t *testing.T) (*machine, string) {
		m := made(t)
		id := m.job(localjobs.Job{})
		m.pass(19 * time.Hour)
		m.ok("run-due")
		m.begins()
		lists(m, false)
		return m, id
	}
	kill := func(m *machine) {
		m.mu.Lock()
		defer m.mu.Unlock()
		m.killRunner(jobOfNotes)
	}
	notRemoved := func(m *machine, id string) {
		m.t.Helper()
		m.refused([]string{"schedule", "notes", "remove", id}, id, "was cut off", "ataniq stop notes")
		if m.entry(id).Begun == nil {
			m.t.Error("the beginning is gone")
		}
	}
	t.Run("the agent goes on", func(t *testing.T) {
		m, id := at(t)
		kill(m)
		lists(m, true)
		notRemoved(m, id)
		has(t, m.ok("stop", "notes").out, `"notes" is stopped`)
		settled(m, id)
	})
	t.Run("the computer went off", func(t *testing.T) {
		m, id := at(t)
		m.crash()
		m.clearRuntime()
		lists(m, false) // nothing runs
		notRemoved(m, id)
		m.ok("stop", "notes")
		settled(m, id)
	})
	t.Run("the user has the agent open since", func(t *testing.T) {
		m, id := at(t)
		m.crash()
		m.ok("open", "notes")
		lists(m, false)
		m.ok("stop", "notes")
		settled(m, id)
	})
	t.Run("the agent is damaged", func(t *testing.T) {
		m, id := at(t)
		kill(m)
		settings := m.agent("notes").State + "/settings.json"
		was, err := os.ReadFile(settings)
		if err != nil {
			t.Fatal(err)
		}
		m.write(settings, "{}")
		lists(m, true)
		m.ok("stop", "notes")
		m.write(settings, string(was))
		settled(m, id)
	})
	// The next look at the jobs can be at work on the same run.
	t.Run("the agent is damaged and another command has its lock", func(t *testing.T) {
		m, id := at(t)
		kill(m)
		ag := m.agent("notes")
		settings := ag.State + "/settings.json"
		was, err := os.ReadFile(settings)
		if err != nil {
			t.Fatal(err)
		}
		m.write(settings, "{}")
		lock, err := m.app(nil, nil).lock(context.Background(), ag)
		if err != nil {
			t.Fatal(err)
		}
		defer lock.Close()
		patient := m.lim.lock
		m.lim.lock = 20 * time.Millisecond
		s := m.ok("stop", "notes")
		has(t, s.out, `"notes" is stopped`)
		has(t, s.errout, "Waiting for it", `How the last job of "notes" ended cannot be recorded`, "try again when it is done")
		if m.entry(id).Begun == nil {
			t.Error("the run has its end, and another command had the lock")
		}
		lock.Close()
		m.lim.lock = patient
		m.ok("stop", "notes")
		m.write(settings, string(was))
		settled(m, id)
	})
	t.Run("the agent is damaged and has no lock", func(t *testing.T) {
		m, id := at(t)
		kill(m)
		ag := m.agent("notes")
		settings, file := ag.State+"/settings.json", ag.State+"/"+lockFile
		was, err := os.ReadFile(settings)
		if err != nil {
			t.Fatal(err)
		}
		m.write(settings, "{}")
		if err := errors.Join(os.Remove(file), os.Mkdir(file, 0o700)); err != nil {
			t.Fatal(err)
		}
		if _, err := m.app(nil, nil).lock(context.Background(), ag); !errors.Is(err, errNoLock) {
			t.Fatalf("the lock gives %v, want %v", err, errNoLock)
		}
		if s := m.ok("stop", "notes"); s.errout != "" {
			t.Errorf("it says %s", s.errout)
		}
		if err := os.Remove(file); err != nil {
			t.Fatal(err)
		}
		m.write(settings, string(was))
		settled(m, id)
	})
	t.Run("the jobs cannot be written", func(t *testing.T) {
		m, id := at(t)
		kill(m)
		folder := m.base + "/h/.local/state/ataniq/local/jobs"
		if err := os.Chmod(folder, 0o750); err != nil {
			t.Fatal(err)
		}
		has(t, m.ok("list").out, "The jobs of the agents cannot be read", "chmod 0700")
		s := m.ok("stop", "notes")
		has(t, s.out, `"notes" is stopped`)
		has(t, s.errout, `How the last job of "notes" ended cannot be recorded`, "chmod 0700")
		if err := os.Chmod(folder, 0o700); err != nil {
			t.Fatal(err)
		}
		m.ok("stop", "notes")
		settled(m, id)
	})
}

// While the user has the agent, its jobs wait, and then the one is made up once.
func TestJobWaits(t *testing.T) {
	m := made(t)
	id := m.job(localjobs.Job{})
	m.ok("open", "notes")
	m.pass(3 * 24 * time.Hour)
	m.ok("run-due")
	if got := len(m.started); got != 2 {
		t.Fatalf("started %v", m.startedNames())
	}
	// Nor does a runner take the agent away that came too late.
	m.refused([]string{"run-job", "notes", id}, `"notes" is running`, "wait until it is stopped")
	if e := m.entry(id); e.Begun != nil || len(e.Runs) != 0 {
		t.Errorf("there is a run: %+v", e)
	}
	m.ok("stop", "notes")
	m.ok("run-due")
	m.begins()
	m.finish(0, "")
	m.ended(id)
	m.ok("run-due")
	if got := len(m.started); got != 5 {
		t.Errorf("started %v", m.startedNames())
	}
	m.refused([]string{"run-job", "notes", "0a0b0c0d"}, `"notes" has no job "0a0b0c0d"`)
}

// Another command that is at work on the agent comes first.
func TestRunDueBesideAnotherCommand(t *testing.T) {
	m := made(t)
	m.job(localjobs.Job{})
	m.pass(19 * time.Hour)
	lock, err := m.app(nil, nil).lock(context.Background(), m.agent("notes"))
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if s := m.ok("run-due"); s != (said{}) || len(m.started) != 0 {
		t.Errorf("it says %+v, started %v", s, m.startedNames())
	}
}

// Several jobs of an agent run one after the other, and the one that has waited for
// the longest time is the first.
func TestJobsInTurn(t *testing.T) {
	m := made(t)
	m.noRunner = true
	often := m.job(localjobs.Job{Time: "every 5 minutes"})
	daily := m.job(localjobs.Job{Time: "every day 12:10"})
	next := func() string {
		t.Helper()
		m.ok("run-due")
		m.ok("run-due")
		id := m.started[len(m.started)-1].Argv[3]
		if err := m.Stop(jobOfNotes); err != nil {
			t.Fatal(err)
		}
		m.withJobs(func(jobs *localjobs.Store) error {
			return jobs.AddRun("notes", id, localjobs.Run{Start: m.now(), End: m.now(), Outcome: localjobs.Done})
		})
		return id
	}
	m.pass(5 * time.Minute)
	got := []string{next()}
	m.pass(8 * time.Minute)
	got = append(got, next())
	m.pass(2 * time.Minute)
	got = append(got, next())
	m.pass(time.Minute)
	got = append(got, next())
	// At 12:13 both are due since 12:10, and the one that comes first was made first.
	if want := []string{often, often, daily, often}; !slices.Equal(got, want) || len(m.started) != 4 {
		t.Errorf("the turns are %v, want %v", got, want)
	}
}

func TestRunDueGoesOnAfterAFailure(t *testing.T) {
	m := made(t)
	m.ok("run-due") // without a folder for jobs
	m.ok("new", "a")
	m.job(localjobs.Job{})
	m.write(m.base+"/h/.local/state/ataniq/local/jobs/a.json", "{}")
	m.pass(19 * time.Hour)
	m.noRunner = true
	m.refused([]string{"run-due"}, `the jobs of "a": `, "a.json", "not every agent's jobs")
	if got := m.startedNames(); !slices.Equal(got, []string{jobOfNotes}) {
		t.Errorf("started %v", got)
	}
	m.ok("stop", "notes")
	m.startErr[jobOfNotes] = errors.New("no")
	m.refused([]string{"run-due"}, `of the agent "notes" cannot be started: no`)
	newMachine(t).ok("run-due") // without an agent
}

func TestOpenOfAnAgentAtItsJob(t *testing.T) {
	m := made(t)
	id := m.job(localjobs.Job{})
	m.pass(19 * time.Hour)
	m.ok("run-due")
	m.begins()
	s := m.ok("open", "notes")
	if s.out != `"notes" is at work on a job. This window shows it, and you cannot type here.`+"\n" {
		t.Errorf("it says %q", s.out)
	}
	if len(m.windows) != 1 || !slices.Contains(m.windows[0], "--viewer") {
		t.Errorf("the windows are %q", m.windows)
	}
	m.refused([]string{"open", "notes"}, "at work on a job and already open in a window", "close that one")
	m.refused([]string{"open", "notes", "--fresh"}, `"notes" is running`, "ataniq stop notes")
	m.refused([]string{"remove", "notes"}, `"notes" is running`)
	m.finish(0, `{"type":"result","result":"ok"}`)
	m.ended(id)
}

// The next start takes the record away of how the job ended, so it lets the runner
// read that first.
func TestOpenRightAfterAJob(t *testing.T) {
	m := made(t)
	id := m.job(localjobs.Job{})
	m.pass(19 * time.Hour)
	m.lim.watch = 300 * time.Millisecond
	m.ok("run-due")
	m.begins()
	time.Sleep(20 * time.Millisecond) // the runner has looked, and sleeps now
	m.finish(0, `{"type":"result","result":"ok"}`)
	m.ok("open", "notes")
	if got := m.entry(id).Last(); got.Outcome != localjobs.Done || got.Text != "ok" {
		t.Errorf("the run is %+v", got)
	}
	if got := m.running(); !slices.Equal(got, both) {
		t.Errorf("%v run", got)
	}
}

func TestHiddenCommands(t *testing.T) {
	m := newMachine(t)
	for _, args := range [][]string{{"run-due", "x"}, {"run-job"}, {"run-job", "notes"}, {"run-job", "notes", "x", "y"}} {
		if s := m.runCtx(context.Background(), args...); s.code != exitUsage {
			t.Errorf("%q: status %d", args, s.code)
		}
	}
	for _, verb := range []string{"run-due", "run-job"} {
		lacks(t, usageText, verb)
	}
	m.refused([]string{"run-job", "notes", "x"}, `no agent "notes"`)
	m.ok("new", "notes", path.Join(m.base, "h/notes"))
	m.refused([]string{"run-job", "notes", "x"}, "jobs")
}
