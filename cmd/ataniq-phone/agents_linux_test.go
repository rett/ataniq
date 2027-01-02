package main

import (
	"context"
	"errors"
	"maps"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"ataniq/internal/leadholder/wire"
	"ataniq/internal/localagent"
	"ataniq/internal/localjobs"
	"ataniq/internal/phoneapp"
)

var testLimits = limits{
	show: patience, job: patience, lock: 100 * time.Millisecond, ask: patience, end: patience,
	look: time.Millisecond, all: patience, poll: 2 * time.Millisecond,
}

type fakeStore struct {
	entries []localagent.Entry
	err     error
	agent   localagent.Agent
	loadErr error
}

func (s fakeStore) List() ([]localagent.Entry, error)          { return s.entries, s.err }
func (s fakeStore) Load(name string) (localagent.Agent, error) { return s.agent, s.loadErr }

func TestList(t *testing.T) {
	f := &fakeUnits{active: map[string]bool{}}
	f.run(agentUnit("a"), agentUnit("b"), jobUnit("b"), jobUnit("c"), agentUnit("not-listed"))
	a := &agents{units: f, lim: testLimits, store: fakeStore{entries: []localagent.Entry{
		{Name: "a"}, {Name: "b"}, {Name: "c", Problem: errors.New("damaged")}, {Name: "d"},
	}}}
	want := []phoneapp.Agent{
		{Name: "a", State: phoneapp.Running}, {Name: "b", State: phoneapp.Working}, {Name: "c", State: phoneapp.Working}, {Name: "d"},
	}
	if got, err := a.List(t.Context()); err != nil || !slices.Equal(got, want) {
		t.Errorf("the agents are %+v, %v", got, err)
	}
	f.late = map[string]bool{agentUnit("a"): true, agentUnit("b"): true, jobUnit("c"): true}
	want[0].State, want[2].State = phoneapp.Stopping, phoneapp.Stopping
	if got, err := a.List(t.Context()); err != nil || !slices.Equal(got, want) {
		t.Errorf("while some stop, the agents are %+v, %v", got, err)
	}
	f.fail = map[string]error{"show": errors.New("no systemd")}
	if got, err := a.List(t.Context()); err == nil {
		t.Errorf("without systemd: %+v", got)
	}
	a.store = fakeStore{}
	if got, err := a.List(t.Context()); err != nil || got != nil {
		t.Errorf("without agents: %+v, %v", got, err)
	}
	a.store = fakeStore{err: errors.New("no list")}
	if _, err := a.List(t.Context()); err == nil {
		t.Error("no error without the list")
	}
}

func TestResults(t *testing.T) {
	folder := filepath.Join(t.TempDir(), "jobs")
	a := &agents{jobs: folder, store: fakeStore{entries: []localagent.Entry{{Name: "notes"}, {Name: "site"}, {Name: "books"}}}}
	if got, err := a.Results(t.Context()); err != nil || got != nil {
		t.Errorf("without the folder: %+v, %v", got, err)
	}
	if err := os.Mkdir(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	s, err := localjobs.Open(folder)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	now := time.Date(2030, 5, 6, 7, 0, 0, 0, time.UTC)
	// Two agents take turns, and one that is no longer listed has the newest run.
	for _, name := range []string{"notes", "site", "gone"} {
		j, err := localjobs.NewJob(localjobs.Job{Agent: name, Time: "every day 7:00", Instruction: canary}, now)
		if err == nil {
			j, err = s.Add(j)
		}
		if err != nil {
			t.Fatal(err)
		}
		for i := range 8 {
			end := now.Add(time.Duration(2*i) * time.Hour)
			if name != "notes" {
				end = end.Add(time.Hour)
			}
			if err := s.AddRun(name, j.ID, localjobs.Run{Start: now, End: end, Outcome: localjobs.Done, Text: name + strconv.Itoa(i)}); err != nil {
				t.Fatal(err)
			}
		}
	}
	got, err := a.Results(t.Context())
	var texts []string
	for _, r := range got {
		if !strings.HasPrefix(r.Run.Text, r.Agent) {
			t.Errorf("%s has the result %s", r.Agent, r.Run.Text)
		}
		texts = append(texts, r.Run.Text)
	}
	if want := "site7 notes7 site6 notes6 site5 notes5 site4 notes4 site3 notes3"; err != nil || strings.Join(texts, " ") != want {
		t.Errorf("the results are %v, %v", texts, err)
	}

	file := filepath.Join(folder, "site.json")
	b, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	for _, spoilt := range []string{
		strings.Replace(string(b), `"text": "site0"`, `"text": ["`+canary+`"]`, 1),
		strings.Replace(string(b), `"text": "site0"`, `"text": "`+canary+`", "x": 1`, 1),
		string(b) + canary,
	} {
		if err := os.WriteFile(file, []byte(spoilt), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := a.Results(t.Context()); err == nil || strings.Contains(err.Error(), canary) {
			t.Errorf("a damaged file: %v", err)
		}
	}
}

// standIn is the holder of a running agent. It notes the epoch of a request to
// stop. With answers it says yes, and with ends it ends the agent's unit.
func standIn(t *testing.T, f *fakeUnits, ag localagent.Agent, answers, ends bool) {
	t.Helper()
	l, err := net.Listen("unix", filepath.Join(ag.Runtime, "control.sock"))
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	wg.Go(func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			fr, err := wire.NewReader(c, wire.ControlRequests).Next()
			if err == nil {
				var req wire.Request
				if req, err = wire.DecodeRequest(fr.Payload); err == nil {
					f.note(string(req.Op) + " " + strconv.FormatUint(req.Epoch, 10))
				}
			}
			if err != nil {
				t.Error(err)
			}
			if answers {
				b, err := wire.EncodeResponse(wire.Response{OK: true})
				if err == nil {
					err = wire.NewWriter(c, wire.ControlResponses).WriteFrame(wire.TypeResponse, b)
				}
				if err != nil {
					t.Error(err)
				}
			}
			if ends {
				f.end(agentUnit(ag.Name))
			}
			c.Close()
		}
	})
	t.Cleanup(func() { l.Close(); wg.Wait() })
}

// stopWorld is the agent "notes" that runs with a job, in its fourth epoch.
func stopWorld(t *testing.T) (*agents, *fakeUnits, localagent.Agent) {
	t.Helper()
	base := shortFolder(t)
	ag := localagent.Agent{Name: "notes", State: base + "/s", Runtime: base + "/r"}
	for _, d := range []string{ag.State, ag.Runtime} {
		if err := os.Mkdir(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(ag.State+"/epoch", []byte("4\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	f := &fakeUnits{active: map[string]bool{}, fail: map[string]error{}}
	f.run(agentUnit("notes"), jobUnit("notes"), egressUnit("notes"))
	return &agents{units: f, store: fakeStore{agent: ag}, lim: testLimits}, f, ag
}

var (
	job, agent, egress = jobUnit("notes"), agentUnit("notes"), egressUnit("notes")
	askStop            = string(wire.OpStop) + " 4"
)

func TestStop(t *testing.T) {
	broken := errors.New("it does not stop")
	for name, c := range map[string]struct {
		change func(a *agents, f *fakeUnits, ag localagent.Agent)
		want   []string
		err    string
	}{
		"the holder ends": {func(_ *agents, f *fakeUnits, ag localagent.Agent) { standIn(t, f, ag, true, true) },
			[]string{job, askStop, agent, egress}, ""},
		"the holder does not answer": {func(_ *agents, f *fakeUnits, ag localagent.Agent) { standIn(t, f, ag, false, false) },
			[]string{job, askStop, agent, egress}, ""},
		"the holder says yes and stays": {func(a *agents, f *fakeUnits, ag localagent.Agent) {
			standIn(t, f, ag, true, false)
			a.lim.end = 20 * time.Millisecond
		}, []string{job, askStop, agent, egress}, ""},
		"no holder": {func(*agents, *fakeUnits, localagent.Agent) {},
			[]string{job, agent, egress}, ""},
		"never started": {func(_ *agents, _ *fakeUnits, ag localagent.Agent) { os.Remove(ag.State + "/epoch") },
			[]string{job, agent, egress}, ""},
		"only the job runs": {func(_ *agents, f *fakeUnits, ag localagent.Agent) { f.end(agent); standIn(t, f, ag, true, true) },
			[]string{job, agent, egress}, ""},
		"of another version": {func(a *agents, f *fakeUnits, ag localagent.Agent) {
			standIn(t, f, ag, true, true)
			a.store = fakeStore{agent: ag, loadErr: localagent.ErrOutdated}
		}, []string{job, askStop, agent, egress}, ""},
		"damaged": {func(a *agents, _ *fakeUnits, _ localagent.Agent) { a.store = fakeStore{loadErr: errors.New("damaged")} },
			[]string{job, agent, egress}, ""},
		"no such agent": {func(a *agents, _ *fakeUnits, _ localagent.Agent) { a.store = fakeStore{loadErr: localagent.ErrNoAgent} },
			nil, localagent.ErrNoAgent.Error()},
		// What fails is said, and the rest is stopped all the same.
		"the job stays":   {func(_ *agents, f *fakeUnits, _ localagent.Agent) { f.fail[job] = broken }, []string{job, agent, egress}, broken.Error()},
		"the agent stays": {func(_ *agents, f *fakeUnits, _ localagent.Agent) { f.fail[agent] = broken }, []string{job, agent, egress}, broken.Error()},
	} {
		t.Run(name, func(t *testing.T) {
			a, f, ag := stopWorld(t)
			c.change(a, f, ag)
			// The phone is gone before it begins, which changes nothing.
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			err := a.Stop(ctx, "notes")
			if (err == nil) != (c.err == "") || err != nil && !strings.Contains(err.Error(), c.err) {
				t.Errorf("the error is %v", err)
			}
			if did := f.take(); !slices.Equal(did, c.want) {
				t.Errorf("it did %q, want %q", did, c.want)
			}
		})
	}
}

// While a command starts or stops the agent, only the job is stopped, and the user
// is told.
func TestStopBesideACommand(t *testing.T) {
	a, f, ag := stopWorld(t)
	lock, err := os.OpenFile(filepath.Join(ag.State, openLock), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if err := unix.Flock(int(lock.Fd()), unix.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	if err := a.Stop(t.Context(), "notes"); err == nil || !strings.Contains(err.Error(), "starting or stopping") {
		t.Errorf("the error is %v", err)
	}
	if did := f.take(); !slices.Equal(did, []string{job}) {
		t.Errorf("it did %q", did)
	}
	lock.Close()
	if err := a.Stop(t.Context(), "notes"); err != nil {
		t.Error(err)
	}
}

// A unit that is still stopping at the end of the time is no failure. All else is.
func TestStopThatTakesLong(t *testing.T) {
	broken := errors.New("it does not stop")
	for name, c := range map[string]struct {
		slow     string
		locked   bool // by the runner of the job
		change   func(a *agents, f *fakeUnits)
		stopping bool
		err      string // if not stopping; "" for stopped
	}{
		"the runner stops the agent":             {slow: job, locked: true, stopping: true},
		"the runner has still to record the end": {slow: job, stopping: true},
		"the runner is done a little later": {slow: job, locked: true, change: func(_ *agents, f *fakeUnits) {
			f.looked = func() { f.end(job); f.end(agent); f.end(egress) }
		}},
		"the agent takes long":  {slow: agent, stopping: true},
		"the helper takes long": {slow: egress, stopping: true},
		"systemd does not act": {slow: job, err: "deadline", change: func(_ *agents, f *fakeUnits) {
			f.looked = func() { clear(f.late) }
		}},
		"systemd does not answer": {slow: job, err: "no systemd", change: func(_ *agents, f *fakeUnits) {
			f.looked = func() { f.fail["show"] = errors.New("no systemd") }
		}},
		"another step is refused": {slow: job, err: broken.Error(), change: func(_ *agents, f *fakeUnits) { f.fail[agent] = broken }},
	} {
		t.Run(name, func(t *testing.T) {
			a, f, ag := stopWorld(t)
			a.lim.job = 10 * time.Millisecond
			f.slow, f.late = map[string]bool{c.slow: true}, map[string]bool{}
			if c.change != nil {
				c.change(a, f)
			}
			if c.locked {
				lock, err := os.OpenFile(filepath.Join(ag.State, openLock), os.O_RDWR|os.O_CREATE, 0o600)
				if err != nil {
					t.Fatal(err)
				}
				defer lock.Close()
				if err := unix.Flock(int(lock.Fd()), unix.LOCK_EX); err != nil {
					t.Fatal(err)
				}
			}
			// The app's time is shorter than the service's own.
			ctx, cancel := context.WithTimeout(t.Context(), 500*time.Millisecond)
			defer cancel()
			begin := time.Now()
			err := a.Stop(ctx, "notes")
			if took := time.Since(begin); took > patience/2 {
				t.Errorf("it took %s", took)
			}
			switch {
			case c.stopping:
				if !errors.Is(err, phoneapp.ErrStopping) {
					t.Errorf("the error is %v", err)
				}
			case errors.Is(err, phoneapp.ErrStopping) || (err == nil) != (c.err == "") || err != nil && !strings.Contains(err.Error(), c.err):
				t.Errorf("the error is %v, want %q", err, c.err)
			}
		})
	}
}

func TestStopTakesOnlyNames(t *testing.T) {
	a, f, _ := stopWorld(t)
	for _, name := range []string{"", "-a", "../notes", "notes.service", "a b", "*", "notes\n", "Notes"} {
		if a.Stop(t.Context(), name) == nil {
			t.Errorf("%q was stopped", name)
		}
	}
	if did := f.take(); did != nil {
		t.Errorf("it did %q", did)
	}
}

// The steps of a stop leave time for the last one, within what the app waits.
func TestStopFitsTheAppsWait(t *testing.T) {
	l := realLimits
	if most := l.job + l.lock + 4*l.ask + l.end; most+3*time.Second > l.all || l.all >= 20*time.Second || l.all > endTime {
		t.Errorf("the steps take %s of %s", most, l.all)
	}
}

func TestSystemd(t *testing.T) {
	var asked []string
	var answer result
	var fail error
	s := systemd{func(_ context.Context, argv ...string) (result, error) {
		asked = append(asked, strings.Join(argv, " "))
		return answer, fail
	}}
	answer.out = "ActiveState=active\nId=a.service\n\nId=b.service\nActiveState=inactive\n\nId=c.service\nActiveState=failed\n\nId=d.service\nActiveState=deactivating\n"
	got, err := s.Active(t.Context(), []string{"a.service", "b.service", "c.service", "d.service"})
	if err != nil || !got["a.service"] || got["b.service"] || got["c.service"] || !got["d.service"] {
		t.Errorf("active are %v, %v", got, err)
	}
	states, err := s.States(t.Context(), []string{"a.service", "b.service", "c.service", "d.service"})
	if want := (map[string]unitState{"a.service": active, "b.service": ended, "c.service": ended, "d.service": stopping}); err != nil || !maps.Equal(states, want) {
		t.Errorf("the states are %v, %v", states, err)
	}
	asked = asked[1:]
	// A unit without an answer is no unit that has ended.
	for _, out := range []string{"", "Id=a.service\n", "ActiveState=active\n", "Id=b.service\nActiveState=inactive\n", "Id=a.service\nActiveState=\n"} {
		answer.out = out
		if got, err := s.Active(t.Context(), []string{"a.service"}); err == nil {
			t.Errorf("%q: %v", out, got)
		}
	}
	for code, ok := range map[int]bool{0: true, notLoaded: true, 1: false} {
		answer = result{code: code, errout: "Failed\x1b[2J to\nmore"}
		err := s.Stop(t.Context(), "a.service")
		if (err == nil) != ok || err != nil && !strings.HasSuffix(err.Error(), ": Failed?[2J to") {
			t.Errorf("status %d: %v", code, err)
		}
	}
	if _, err := s.Active(t.Context(), []string{"a.service"}); err == nil && answer.code != 0 {
		t.Error("a failed question had an answer")
	}
	fail = errors.New("no systemctl")
	if _, err := s.Active(t.Context(), []string{"a.service"}); err == nil {
		t.Error("no error without systemctl")
	}
	if s.Stop(t.Context(), "a.service") == nil {
		t.Error("no error without systemctl")
	}
	if asked[0] != "systemctl --user show --property=Id,ActiveState a.service b.service c.service d.service" || asked[6] != "systemctl --user stop a.service" {
		t.Errorf("it ran %q", asked)
	}
}

func TestRunProgram(t *testing.T) {
	if r, err := runProgram(t.Context(), "sh", "-c", "echo out; echo err >&2; exit 5"); err != nil || r != (result{5, "out\n", "err\n"}) {
		t.Errorf("%+v, %v", r, err)
	}
	if _, err := runProgram(t.Context(), "/nonexistent/program"); err == nil {
		t.Error("no error for a program that is not there")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	if _, err := runProgram(ctx, "sleep", "60"); !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "in time") {
		t.Errorf("a program that hangs: %v", err)
	}
}
