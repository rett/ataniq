package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"ataniq/internal/agentegress"
	"ataniq/internal/asklink"
	"ataniq/internal/leadsandbox/profile"
	"ataniq/internal/leadsandbox/sandboxnet"
	"ataniq/internal/localagent"
	"ataniq/internal/localask"
	"ataniq/internal/localjobs"
)

// The steps of the end-to-end test for an agent that works without a window: jobs,
// questions to the user's phone, and an API key.

// aloneSteps each have an agent of their own, so each runs after a failure of another.
var aloneSteps = []struct {
	short, name string
	run         func(e *e2e, t *testing.T, name string)
}{
	{"ask", "a job that asks and gets yes", (*e2e).askAndGetYes},
	{"nobody", "a job with nobody to ask", (*e2e).nobodyToAsk},
	{"limit", "a job at its time limit", (*e2e).timeLimit},
	{"halt", "stop while a question is open", (*e2e).stopWhileAsking},
	{"due", "the timer", (*e2e).startedByTimer},
	{"key", "a key", (*e2e).keyStaysOutside},
}

const (
	// answerAfter is how long the user thinks about a question.
	answerAfter = 3 * time.Second
	// never is a time at which no run of this test sees a job start.
	never = "once 2199-12-31 12:00"
)

func (e *e2e) alone(t *testing.T, first int) {
	for i, s := range aloneSteps {
		name := e.agent(s.short)
		t.Run(fmt.Sprintf("%d %s", first+i, s.name), func(t *testing.T) {
			defer func() {
				if err := e.halt(name); err != nil {
					t.Error(err)
				}
			}()
			defer e.diary(t, name)
			s.run(e, t, name)
		})
	}
}

// servePhone serves the questions of all agents in folder, as the phone service does,
// until t ends.
func servePhone(t *testing.T, folder string) *localask.Queue {
	t.Helper()
	if err := os.MkdirAll(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	questions := localask.NewQueue(localask.Clock{Now: time.Now, After: time.After})
	s, err := asklink.Listen(folder, questions.Ask)
	if err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- s.Serve(ctx) }()
	t.Cleanup(func() {
		stop()
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	return questions
}

// worker is an agent with one job.
type worker struct {
	*e2e
	name, id string
}

// worker makes an agent and gives it a job with the command. The instruction is a
// question to the stand-in.
func (e *e2e) worker(t *testing.T, name, instruction string, options ...string) *worker {
	t.Helper()
	e.ok(t, "new", name)
	out := e.ok(t, append([]string{"schedule", name, "add", never, instruction}, options...)...).out
	found := regexp.MustCompile(`has a new job, ([0-9a-f]{8}): `).FindStringSubmatch(out)
	if found == nil {
		t.Fatalf("there is no id in\n%s", out)
	}
	return &worker{e, name, found[1]}
}

func (w *worker) start(t *testing.T) {
	t.Helper()
	has(t, w.ok(t, "schedule", w.name, "run", w.id).out, "The job "+w.id+" starts now.")
}

func (w *worker) entry(t *testing.T) localjobs.Entry {
	t.Helper()
	jobs, err := localjobs.Open(w.store("jobs"))
	if err != nil {
		t.Fatal(err)
	}
	defer jobs.Close()
	found, err := jobOf(jobs, w.name, w.id)
	if err != nil {
		t.Fatal(err)
	}
	return found
}

// works waits until the stand-in is at work, and answers its processes.
func (w *worker) works(t *testing.T) []liveProcess {
	t.Helper()
	if !until(t, startLimit, func() bool { return len(w.starts(t, w.name)) > 0 || len(w.entry(t).Runs) > 0 }) ||
		len(w.entry(t).Runs) > 0 {
		t.Fatalf("the job is not at work: %+v", w.entry(t))
	}
	return w.processes(t, agentUnit(w.name))
}

// question waits for the one question of the agent.
func (w *worker) question(t *testing.T, questions *localask.Queue) localask.Pending {
	t.Helper()
	var open []localask.Pending
	until(t, startLimit, func() bool {
		open = questions.List()
		return len(open) > 0 || len(w.entry(t).Runs) > 0
	})
	if len(open) != 1 || open[0].Agent != w.name {
		t.Fatalf("the open questions are %+v, want one of %s. The job is %+v", open, w.name, w.entry(t))
	}
	return open[0]
}

// ended waits for the end of the one run and of all its units.
func (w *worker) ended(t *testing.T, limit time.Duration) localjobs.Run {
	t.Helper()
	var is localjobs.Entry
	if !until(t, limit, func() bool { is = w.entry(t); return is.Begun == nil && len(is.Runs) > 0 }) {
		t.Fatalf("the job has not ended: %+v", is)
	}
	w.gone(t, w.name)
	if is = w.entry(t); len(is.Runs) != 1 {
		t.Errorf("the job has run more than once: %+v", is.Runs)
	}
	return is.Runs[0]
}

// resultIs checks the run, and what the user reads of it.
func (w *worker) resultIs(t *testing.T, run localjobs.Run, outcome localjobs.Outcome, text string) {
	t.Helper()
	if run.Outcome != outcome || run.Text != text {
		t.Errorf("the run is %+v, want %q with the text %q", run, outcome, text)
	}
	words := []string{": " + string(outcome) + " after "}
	if text != "" {
		words = append(words, "\n  | "+text+"\n")
	}
	has(t, w.ok(t, "schedule", w.name, "show", w.id).out, words...)
}

// wrote checks the file in the agent's folder. "" is no file.
func (w *worker) wrote(t *testing.T, file, want string) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(w.folder(w.name), file))
	if string(b) != want || (want == "") != errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the file %s has %q (%v), want %q", file, b, err, want)
	}
}

// waitedFor is for how long a question was open. The run itself has whole minutes
// only.
func (w *worker) waitedFor(t *testing.T) time.Duration {
	t.Helper()
	d, err := agentegress.Waited(agentegress.HelperFolder(w.path("run"), w.name), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func (e *e2e) askAndGetYes(t *testing.T, name string) {
	questions := servePhone(t, agentegress.PhoneFolder(e.path("run")))
	w := e.worker(t, name, "ask yes.txt some words")
	w.start(t)
	q := w.question(t, questions)
	if q.Tool != "Write" || len(q.Fields) != 2 || !strings.HasSuffix(strings.Join(q.Fields[0].Lines, "\n"), "/yes.txt") {
		t.Errorf("the question is %+v", q)
	}
	time.Sleep(answerAfter)
	w.wrote(t, "yes.txt", "")
	if got := len(questions.List()); got != 1 {
		t.Errorf("after a while %d questions are open, want 1", got)
	}
	if err := questions.Answer(q.ID, q.Digest, true, "the test"); err != nil {
		t.Fatal(err)
	}
	w.resultIs(t, w.ended(t, startLimit), localjobs.Done, "written")
	w.wrote(t, "yes.txt", "some words\n")
	// A little less, because the clock of the computer can be set meanwhile.
	if got := w.waitedFor(t); got < answerAfter/2 {
		t.Errorf("the question was open for %s, and the answer came after %s", got, answerAfter)
	}
	if got := questions.History(); len(got) != 1 || got[0].Result != localask.Allowed {
		t.Errorf("the answers are %+v, want one yes", got)
	}
}

func (e *e2e) nobodyToAsk(t *testing.T, name string) {
	socket := filepath.Join(agentegress.PhoneFolder(e.path("run")), asklink.SocketName)
	if _, err := os.Lstat(socket); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("there is a phone service: %v", err)
	}
	w := e.worker(t, name, "ask yes.txt some words")
	w.start(t)
	w.resultIs(t, w.ended(t, startLimit), localjobs.Done, "not written: no decision")
	w.wrote(t, "yes.txt", "")
	if got := w.waitedFor(t); got > answerAfter {
		t.Errorf("the question was open for %s, with nobody to answer it", got)
	}
}

// timeLimit has the shortest limit that there is. To take no longer than that needs,
// its stand-in does nothing and ends at the first signal.
func (e *e2e) timeLimit(t *testing.T, name string) {
	w := e.worker(t, name, "wait", "--limit", "1m")
	w.start(t)
	before := w.works(t)
	begun := time.Now()
	run := w.ended(t, 80*time.Second)
	t.Logf("the units were gone %s after the work began", time.Since(begun).Round(time.Second))
	allGone(t, before)
	w.resultIs(t, run, localjobs.TimeLimit, "")
	if took := run.End.Sub(run.Start); took < time.Minute {
		t.Errorf("the run ended after %s, before its limit", took)
	}
}

func (e *e2e) stopWhileAsking(t *testing.T, name string) {
	questions := servePhone(t, agentegress.PhoneFolder(e.path("run")))
	w := e.worker(t, name, "ask yes.txt some words")
	w.start(t)
	q := w.question(t, questions)
	before := w.works(t)
	has(t, e.ok(t, "stop", name).out, strconv.Quote(name)+" is stopped")
	allGone(t, before)
	// The queue withdraws a question when its connection ends.
	if !until(t, endLimit, func() bool { return len(questions.List()) == 0 }) {
		t.Error("the question is still open")
	}
	if err := questions.Answer(q.ID, q.Digest, true, "the test"); !errors.Is(err, localask.ErrEnded) {
		t.Errorf("a yes that comes too late gets %v, want %v", err, localask.ErrEnded)
	}
	w.resultIs(t, w.ended(t, endLimit), localjobs.Stopped, "")
	w.wrote(t, "yes.txt", "")
}

// timerUnits are the test's own in the place of ataniq-jobs.timer and its service,
// which the user who runs the test may use.
func (e *e2e) timerUnits() []string {
	return []string{e.prefix + "run-due.timer", e.prefix + "run-due.service"}
}

func (e *e2e) startedByTimer(t *testing.T, name string) {
	e.ok(t, "new", name)
	w := &worker{e, name, e.dueJob(t, name, "write due.txt some words")}
	units := e.timerUnits()
	defer func() {
		if err := e.sys.Stop(units...); err != nil {
			t.Error(err)
		}
	}()
	began := time.Now()
	// Not more often: systemd refuses a unit that starts more than 5 times in 10 seconds.
	if _, err := e.sys.call("systemd-run", "--user", "--quiet", "--collect", "--unit="+units[1],
		"--on-calendar=*-*-* *:*:0/5", "--timer-property=AccuracySec=100ms",
		"--property=Type=oneshot", "--property=TimeoutStartSec=300",
		"--setenv=XDG_RUNTIME_DIR="+e.path("run"), "--setenv=HOME="+e.path("home"),
		"--setenv=XDG_STATE_HOME=", "--setenv=XDG_CONFIG_HOME=",
		"--", e.path("bin/ataniq"), "run-due"); err != nil {
		t.Fatal(err)
	}
	// The timer goes on all the while, and must not start the job a second time.
	run := w.ended(t, startLimit)
	w.resultIs(t, run, localjobs.Done, "written")
	w.wrote(t, "due.txt", "some words\n")
	if run.Start.Before(began) {
		t.Errorf("the job ran at %s, before there was a timer", run.Start)
	}
	if err := e.sys.Stop(units...); err != nil {
		t.Error(err)
	}
	e.unitsGone(t, units...)
	if got := e.starts(t, name); len(got) != 1 {
		t.Errorf("the stand-ins %q have run, want one", got)
	}
}

// dueJob gives the agent a job that was made two hours ago for a time one hour ago.
// The command takes only a time to come, and the next one is up to a minute away.
func (e *e2e) dueJob(t *testing.T, name, instruction string) (id string) {
	t.Helper()
	if err := os.MkdirAll(e.store("jobs"), 0o700); err != nil {
		t.Fatal(err)
	}
	jobs, err := localjobs.Open(e.store("jobs"))
	if err != nil {
		t.Fatal(err)
	}
	defer jobs.Close()
	made := time.Now().Add(-2 * time.Hour)
	j, err := localjobs.NewJob(localjobs.Job{
		Agent: name, Time: "once " + made.Add(time.Hour).Format("2006-01-02 15:04"), Instruction: instruction,
	}, made)
	if err == nil {
		j, err = jobs.Add(j)
	}
	if err != nil {
		t.Fatal(err)
	}
	return j.ID
}

func (e *e2e) keyStaysOutside(t *testing.T, name string) {
	var random [16]byte
	rand.Read(random[:]) // which never fails
	secret := hex.EncodeToString(random[:])
	key := "made-up-key-" + secret
	e.ok(t, "new", name)
	s := e.pipe(t, key+"\n", "key", name, "set")
	if s.code != exitOK {
		t.Fatalf("the key was not taken: status %d\n%s%s", s.code, s.out, s.errout)
	}
	has(t, s.out, "The API key of "+strconv.Quote(name)+" is saved.")
	lacks(t, s.out+s.errout, secret)
	// What must be hidden has to be there.
	file := e.store("keys", name)
	if b, err := os.ReadFile(file); string(b) != key {
		t.Fatalf("the file %s does not have the key (%v)", file, err)
	}

	d := &demo{e2e: e, whole: t, name: name}
	d.w = d.open(t, t, name)
	d.started(t, 1)
	has(t, d.w.said(), "It uses its API key, so there is no sign-in on the client's own screen.")
	use := keyUse(t)
	const noFile = "failed: no such file or directory"
	d.asks(t,
		// This also shows that the search finds what is there.
		question{"the placeholder for the key", "trace / " + backwards(use.placeholder), "found in the settings"},
		question{"the address for the requests", "variable " + use.variable, use.address},
		question{"the key", "trace / " + backwards(secret[:16]) + " " + backwards(secret[16:]), "no trace"},
		question{"the file of the key", "look " + file, noFile},
		question{"the folder of the keys", "look " + filepath.Dir(file), noFile})
	lacks(t, d.w.said(), secret)
	e.ok(t, "stop", name)
	e.gone(t, name)
	d.w.closesItself(t, strconv.Quote(name)+" was stopped.")
}

// backwards is a word as the stand-in's "trace" wants it.
func backwards(s string) string {
	b := []byte(s)
	slices.Reverse(b)
	return string(b)
}

// keyInside is what the client gets in the place of a key: a placeholder, and the
// variable with the address of the network helper.
type keyInside struct{ placeholder, variable, address string }

func keyUse(t *testing.T) keyInside {
	t.Helper()
	var is struct {
		Key struct {
			Settings map[string]string
			Env      map[string]string
		}
	}
	if err := json.Unmarshal(clientJSON, &is); err != nil {
		t.Fatal(err)
	}
	if len(is.Key.Settings) != 1 || len(is.Key.Env) != 1 {
		t.Fatalf("for a key the client gets %+v, want one setting and one variable", is.Key)
	}
	policy, err := sandboxnet.LookupPolicy(sandboxnet.PolicyProviderSocket)
	if err != nil {
		t.Fatal(err)
	}
	var out keyInside
	for _, command := range is.Key.Settings {
		_, out.placeholder, _ = strings.Cut(command, " ")
	}
	for name, value := range is.Key.Env {
		out.variable, out.address = name, strings.ReplaceAll(value, "@LOOPBACK@", policy.ProxyURL())
	}
	return out
}

// timerTurned checks what the jobs did to ataniq-jobs.timer, which the stand-in for
// systemctl wrote down: it is on from the first job on, and off after the last one.
func (e *e2e) timerTurned(t *testing.T) {
	t.Helper()
	b, err := os.ReadFile(e.path("stubs/turned"))
	if err != nil {
		t.Error(err)
	}
	got := slices.Compact(strings.Split(strings.TrimSpace(string(b)), "\n"))
	if want := []string{"enable " + jobsTimer, "disable " + jobsTimer}; !slices.Equal(got, want) {
		t.Errorf("the timer was turned %q, want %q", got, want)
	}
}

// The rest is for TestEndToEndParts.

// standinDoesJobs gives the stand-in the real command line of a job and the real way
// of a question, but for the sandbox.
func standinDoesJobs(t *testing.T, bin, dir string) {
	base := filepath.Join(dir, "jobs")
	folder := func(name string) string {
		p := filepath.Join(base, name)
		if err := os.MkdirAll(p, 0o700); err != nil {
			t.Fatal(err)
		}
		return p
	}
	work, assignment, phone := folder("work"), folder("assignment"), folder("phone")
	settings := filepath.Join(base, "settings.json")
	var is struct{ Settings json.RawMessage }
	if err := json.Unmarshal(clientJSON, &is); err != nil {
		t.Fatal(err)
	}
	address := serveHelper(t, folder("helper"), phone)
	if err := os.WriteFile(settings, []byte(strings.ReplaceAll(string(is.Settings), "@LOOPBACK@", address)), 0o600); err != nil {
		t.Fatal(err)
	}
	argv := []string{"/usr/bin/env", "-C", work, filepath.Join(bin, standin)}
	for _, arg := range (localagent.Agent{}).JobCommandLine(true, 250) {
		argv = append(argv, strings.ReplaceAll(arg, profile.AssignmentInside, assignment))
	}
	env := []string{"STANDIN_SETTINGS=" + settings}
	instruct := func(t *testing.T, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(assignment, "job.md"), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	said := func(text string) string {
		return `{"type":"result","subtype":"success","is_error":false,"result":"` + text + `"}`
	}
	exists := func(t *testing.T, file string, want bool) {
		t.Helper()
		if _, err := os.Lstat(filepath.Join(work, file)); (err == nil) != want {
			t.Errorf("the file %s: %v, want it to be there: %v", file, err, want)
		}
	}

	for _, allow := range []bool{true, false} {
		t.Run(fmt.Sprintf("the answer %v", allow), func(t *testing.T) {
			questions := servePhone(t, phone)
			file := fmt.Sprintf("%v.txt", allow)
			instruct(t, "ask "+file+" some words")
			w := openWindow(t, t, env, argv...)
			if !until(t, answerLimit, func() bool { return w.hasEnded() || len(questions.List()) == 1 }) || w.hasEnded() {
				t.Fatalf("there is no question. %s", w.seen())
			}
			q := questions.List()[0]
			if q.Agent != "notes" || q.Tool != "Write" || len(q.Fields) != 2 || q.Fields[0].Lines[0] != filepath.Join(work, file) {
				t.Errorf("the question is %+v", q)
			}
			exists(t, file, false)
			if err := questions.Answer(q.ID, q.Digest, allow, "the test"); err != nil {
				t.Fatal(err)
			}
			want := said("written")
			if !allow {
				want = said("not written: The user said no.")
			}
			w.closesItself(t, want)
			exists(t, file, allow)
		})
	}
	t.Run("nobody to ask", func(t *testing.T) {
		instruct(t, "ask nobody.txt some words")
		openWindow(t, t, env, argv...).closesItself(t, said("not written: no decision"))
		exists(t, "nobody.txt", false)
	})
	t.Run("an input that is no terminal", func(t *testing.T) {
		instruct(t, "write no.txt some words")
		cmd := exec.Command(argv[0], argv[1:]...)
		cmd.Env = env
		out, err := cmd.Output()
		if err == nil || !strings.Contains(string(out), `"is_error":true,"result":"the input is no terminal`) {
			t.Errorf("it ends with %v and says %s", err, out)
		}
		exists(t, "no.txt", false)
	})
}

// serveHelper serves an agent "notes" as its network helper does, and answers the
// address at which the sandbox would reach that.
func serveHelper(t *testing.T, folder, phone string) (address string) {
	t.Helper()
	policy, err := sandboxnet.LookupPolicy(sandboxnet.PolicyProviderSocket)
	if err != nil {
		t.Fatal(err)
	}
	helper, err := agentegress.Listen(agentegress.Config{
		Folder: folder, Hosts: policy.TunnelHosts(), Signature: policy.EgressSignature(),
		Ask: func(ctx context.Context, body []byte) ([]byte, error) { return asklink.Ask(ctx, phone, "notes", body) },
		Log: func(string) {},
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- helper.Serve(ctx) }()
	t.Cleanup(func() {
		stop()
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	loopback, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { loopback.Close() })
	go func() {
		for {
			c, err := loopback.Accept()
			if err != nil {
				return
			}
			up, err := net.Dial("unix", helper.Path())
			if err != nil {
				c.Close()
				continue
			}
			go func() { io.Copy(up, c); up.Close() }()
			go func() { io.Copy(c, up); c.Close() }()
		}
	}()
	return "http://" + loopback.Addr().String()
}

func standinLooksForATrace(t *testing.T, bin, dir string) {
	if use := keyUse(t); use.placeholder == "" || strings.ContainsAny(use.placeholder, " @") || !strings.HasPrefix(use.address, "http://127.0.0.1:") {
		t.Errorf("for a key the client gets %+v", use)
	}
	root := filepath.Join(dir, "trace")
	if err := os.MkdirAll(filepath.Join(root, "deep"), 0o700); err != nil {
		t.Fatal(err)
	}
	file, settings := filepath.Join(root, "deep/file"), filepath.Join(root, "settings.json")
	for name, text := range map[string]string{file: "a word-in-a-file\n", settings: `{"a": "word-in-the-settings"}`} {
		if err := os.WriteFile(name, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	other := exec.Command("/bin/sh", "-c", "read nothing")
	other.Env = []string{"OTHER=word-of-another-process"}
	input, err := other.StdinPipe()
	if err == nil {
		err = other.Start()
	}
	if err != nil {
		t.Fatal(err)
	}
	defer other.Wait()
	defer input.Close()
	w := openWindow(t, t, []string{"STANDIN_SETTINGS=" + settings, "SOME=word-in-a-variable"},
		"/usr/bin/env", "-C", root, filepath.Join(bin, standin))
	standinID(t, w, answerLimit)
	for _, tc := range []struct{ word, want string }{
		{"word-in-the-settings", "found in the settings"},
		{"word-in-a-variable", "found in the environment"},
		{"word-in-a-file", "found in " + file},
		{"word-in-no-place", "no trace"},
		{"word-of-another-process", "no trace"},
	} {
		if got := w.ask(t, answerLimit, "trace "+root+" nothing "+backwards(tc.word)); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.word, got, tc.want)
		}
	}
	if got := w.ask(t, answerLimit, "variable SOME"); got != "word-in-a-variable" {
		t.Errorf("the variable is %q", got)
	}
}

// packageUnitsLeftAlone shows that no call of "ataniq" about the units of the package
// goes past the stand-in for systemctl, and that the others do.
func packageUnitsLeftAlone(t *testing.T, bin, dir string) {
	stubs := filepath.Join(dir, "stubs")
	if err := os.Mkdir(stubs, 0o700); err != nil {
		t.Fatal(err)
	}
	copyFile(t, filepath.Join(bin, fakeSystemctl), filepath.Join(stubs, fakeSystemctl))
	real := filepath.Join(dir, "real")
	if err := os.WriteFile(real, []byte("#!/bin/sh\necho the real one: \"$@\"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", stubs+":"+os.Getenv("PATH"))
	t.Setenv("E2E_SYSTEMCTL", real)
	sys := systemd{runProgram}
	const phone = "ataniq-phone.service"
	runs := func(when, name string, want bool) {
		t.Helper()
		if got, err := sys.Running(name); err != nil || got != want {
			t.Errorf("%s: %s runs: %v (%v), want %v", when, name, got, err, want)
		}
	}
	runs("at first", jobsTimer, false)
	if err := sys.Enable(jobsTimer); err != nil {
		t.Error(err)
	}
	runs("turned on", jobsTimer, true)
	runs("with the other one on", phone, false)
	if err := errors.Join(sys.Disable(jobsTimer), sys.Disable(phone)); err != nil {
		t.Error(err)
	}
	runs("turned off", jobsTimer, false)
	if err := sys.Stop(jobsTimer); err == nil {
		t.Error("a call that the stand-in does not know is no error")
	}
	t.Setenv("HOME", dir)
	if got, err := sys.Getenv("HOME"); got != dir || err != nil {
		t.Errorf("the HOME of systemd is %q (%v), want %q", got, err, dir)
	}
	b, err := os.ReadFile(filepath.Join(stubs, "turned"))
	if want := "enable " + jobsTimer + "\ndisable " + jobsTimer + "\ndisable " + phone + "\n"; string(b) != want {
		t.Errorf("it wrote down %q (%v), want %q", b, err, want)
	}
	if got, err := sys.call("systemctl", "--user", "stop", agentUnit("notes")); got != "the real one: --user stop "+agentUnit("notes") {
		t.Errorf("another call gives %q (%v)", got, err)
	}
}
