package main

import (
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"ataniq/internal/localagent"
	"ataniq/internal/localjobs"
)

const scheduleText = `An agent can work by itself at set times.

  ataniq schedule NAME               show its jobs with their next and last run
  ataniq schedule NAME add "TIME" "INSTRUCTION" [--limit 2h] [--spend 2.50]
  ataniq schedule NAME show ID       show the instruction and the last results
  ataniq schedule NAME run ID        run the job now
  ataniq schedule NAME pause ID      keep the job from running, until: resume ID
  ataniq schedule NAME remove ID     delete the job and its results

TIME is one of these, by the clock of this computer:
  every day 7:00        every weekday 7:00       every monday, friday 18:30
  every hour            every 15 minutes         once 2027-03-01 9:00
The minutes are 5 to 59 and begin again at each hour: "every 25 minutes" is at
7:00, 7:25, 7:50 and then at 8:00.

A job has the agent's own sandbox, folder and conversation, and no window. It
may take 2 hours, or --limit, from 1m to 12h. The time in which it waits for
your answer does not count, up to 24 hours. --spend is in US dollars, for an
agent with an API key. While you have the agent open, its jobs wait: ataniq stop
NAME lets them run. What was missed while the computer was off is made up once.
`

const (
	// jobsTimer is a unit of the package. It calls "ataniq run-due" each minute.
	jobsTimer = "ataniq-jobs.timer"
	turnOn    = "systemctl --user enable --now " + jobsTimer

	shownRuns = 5
	clockForm = "Mon 2006-01-02 15:04"

	// maxCents is the most that the holder takes for one job.
	maxCents = 1_000_000
)

var errNotInstalled = errors.New("it is not installed")

// plan is what the words after "schedule NAME" ask for.
type plan struct {
	what string // "" for the list
	id   string
	job  localjobs.Job // of "add": Time, Instruction, Limit and SpendCents
}

func schedulePlan(words []string) (plan, error) {
	if len(words) == 0 {
		return plan{}, nil
	}
	p, rest := plan{what: words[0]}, words[1:]
	switch p.what {
	case "add":
		var err error
		p.job, err = newJob(rest)
		return p, err
	case "show", "run", "pause", "resume", "remove":
		if len(rest) != 1 {
			return plan{}, usageError(`"` + p.what + `" needs the ID of one job, which the list shows`)
		}
		p.id = rest[0]
		return p, nil
	}
	return plan{}, usageError(`after the agent's name, "schedule" takes add, show, run, pause, resume or remove`)
}

// newJob reads the words after "add".
func newJob(words []string) (localjobs.Job, error) {
	var j localjobs.Job
	var texts []string
	given := map[string]bool{}
	for i := 0; i < len(words); i++ {
		option, value, joined := strings.Cut(words[i], "=")
		if !strings.HasPrefix(option, "--") {
			texts = append(texts, words[i])
			continue
		}
		if option != "--limit" && option != "--spend" {
			return j, usageError(`"add" has no options but --limit and --spend`)
		}
		if given[option] {
			return j, usageError(option + " is there twice")
		}
		given[option] = true
		if !joined && i+1 < len(words) {
			i++
			value = words[i]
		}
		var ok bool
		if option == "--limit" {
			if j.Limit, ok = limitOf(value); !ok {
				return j, usageError("--limit needs a time from 1m to 12h, such as 45m or 2h")
			}
		} else if j.SpendCents, ok = centsOf(value); !ok {
			return j, usageError("--spend needs an amount in US dollars from 0.01 to " + dollars(maxCents) + ", such as 2.50")
		}
	}
	if len(texts) != 2 {
		return j, usageError(`"add" needs a time and an instruction, each in quotes`)
	}
	j.Time, j.Instruction = texts[0], texts[1]
	return j, nil
}

func limitOf(s string) (time.Duration, bool) {
	d, err := time.ParseDuration(s)
	return d, err == nil && d >= localjobs.MinLimit && d <= localjobs.MaxLimit
}

// centsOf reads dollars with at most two digits after the point.
func centsOf(s string) (int, bool) {
	whole, part, point := strings.Cut(s, ".")
	if len(part) > 2 || point && part == "" {
		return 0, false
	}
	n, err := strconv.ParseUint(whole+(part + "00")[:2], 10, 31)
	return int(n), err == nil && whole != "" && n > 0 && n <= maxCents
}

func dollars(cents int) string { return fmt.Sprintf("%d.%02d", cents/100, cents%100) }

// short is d as a user writes it: 2h, 45m or 1h30m.
func short(d time.Duration) string {
	s := d.String()
	if strings.HasSuffix(s, "m0s") {
		s = s[:len(s)-2]
	}
	if strings.HasSuffix(s, "h0m") {
		s = s[:len(s)-2]
	}
	return s
}

// schedule shows or changes the jobs of an agent.
func (a *app) schedule(name string, p plan) error {
	ag, err := a.store.Places(name)
	if err != nil {
		return noAgent(err, name)
	}
	if p.what == "add" {
		return a.addJob(ag, p.job)
	}
	jobs, err := a.openJobs(ag)
	if errors.Is(err, fs.ErrNotExist) {
		if p.what != "" {
			return noJob(name, p.id)
		}
		a.sayNoJobs(name)
		return nil
	}
	if err != nil {
		return err
	}
	defer jobs.Close()
	if p.what == "" {
		if err := a.listJobs(ag, jobs); err != nil {
			return err
		}
		if note := a.withoutRunner(ag, jobs); note != "" {
			fmt.Fprintf(a.out, "\n%s\n", visible(note, ""))
		}
		return nil
	}
	e, err := jobOf(jobs, name, p.id)
	if err != nil {
		return err
	}
	switch p.what {
	case "show":
		return a.showJob(ag, e)
	case "run":
		return a.runNow(ag, e)
	case "remove":
		return a.removeJob(jobs, e)
	}
	if err := jobs.SetPaused(name, e.ID, p.what == "pause", a.now()); err != nil {
		return err
	}
	if p.what == "pause" {
		fmt.Fprintf(a.out, "The job %s is paused. To let it go on: ataniq schedule %s resume %s\n", e.ID, name, e.ID)
		return nil
	}
	if e, err = jobOf(jobs, name, e.ID); err != nil {
		return err
	}
	fmt.Fprintf(a.out, "The job %s goes on. Its next run: %s\n", e.ID, a.nextRun(e, localjobs.Free))
	return nil
}

func (a *app) addJob(ag localagent.Agent, j localjobs.Job) error {
	if j.SpendCents > 0 {
		h, err := a.store.Helper(ag.Name)
		if err != nil {
			return fmt.Errorf("how the agent %q signs in cannot be read: %w", ag.Name, err)
		}
		if h.SignIn != localagent.APIKey {
			return fmt.Errorf("--spend is for an agent with an API key, and %q works with your subscription, where no run has a price of its own: leave --spend out, or give the agent a key with: ataniq key %s set", ag.Name, ag.Name)
		}
	}
	j.Agent = ag.Name
	j, err := localjobs.NewJob(j, a.now())
	if err != nil {
		return err
	}
	if err := os.Mkdir(jobsFolder(ag), 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return fmt.Errorf("the folder for the jobs cannot be made: %w", err)
	}
	jobs, err := a.openJobs(ag)
	if err != nil {
		return err
	}
	defer jobs.Close()
	first := !anyJobs(jobs)
	if j, err = jobs.Add(j); err != nil {
		return err
	}
	fmt.Fprintf(a.out, "%q has a new job, %s: %s. Its first run: %s\n", ag.Name, j.ID, j.Time, a.nextRun(localjobs.Entry{Job: j}, localjobs.Free))
	if j.SpendCents > 0 {
		fmt.Fprintf(a.out, "The client stops a run when it has spent %s US dollars. It only estimates that, and the agent can spend more through other programs, so set a limit for the key at the provider too.\n", dollars(j.SpendCents))
	}
	byHand := fmt.Sprintf("Until then, run it with: ataniq schedule %s run %s", ag.Name, j.ID)
	switch err := a.units.Enable(jobsTimer); {
	case errors.Is(err, errNotInstalled):
		fmt.Fprintf(a.out, "It will not start by itself, because %s, a part of Ataniq, is not installed: install the package of Ataniq again, and then type: %s\n%s\n", jobsTimer, turnOn, byHand)
	case err != nil:
		fmt.Fprintf(a.out, "It will not start by itself, because %s cannot be turned on (%s). To try that again: %s\n%s\n", jobsTimer, visible(err.Error(), ""), turnOn, byHand)
	default:
		a.sayOtherState()
	}
	if first && !a.host.Lingers() {
		fmt.Fprintln(a.out, "Jobs run only while you are signed in on this computer. To let them run always: loginctl enable-linger")
	}
	return nil
}

const stateHome = "XDG_STATE_HOME"

// stateFolders are the folders below which this command and the service of the timer
// look for jobs. An error means that the second is not known.
func (a *app) stateFolders() (here, there string, err error) {
	here = stateFolder(a.getenv(stateHome), a.getenv("HOME"))
	state, err := a.units.Getenv(stateHome)
	if err != nil {
		return here, "", err
	}
	home := ""
	if !path.IsAbs(state) {
		if home, err = a.units.Getenv("HOME"); err == nil && !path.IsAbs(home) {
			err = errors.New("it has no HOME")
		}
	}
	return here, stateFolder(state, home), err
}

// stateFolder is the folder for these values of XDG_STATE_HOME and HOME.
func stateFolder(state, home string) string {
	if !path.IsAbs(state) { // which counts as unset
		return path.Join(home, ".local/state")
	}
	return path.Clean(state)
}

// sameFolder compares the real paths of two folders, which an agent's files hold. So
// two mounts of one folder are not the same. One that cannot be found counts as it is
// written.
func sameFolder(a, b string) bool {
	if a == b {
		return true
	}
	realA, errA := filepath.EvalSymlinks(a)
	realB, errB := filepath.EvalSymlinks(b)
	return errA == nil && errB == nil && realA == realB
}

// sayOtherState warns when the timer's service cannot start the jobs of this command.
// It has to look in the same folder for them, and an agent works only with the HOME in
// which it was made.
func (a *app) sayOtherState() {
	here, there, err := a.stateFolders()
	if err != nil {
		return
	}
	home, err := a.units.Getenv("HOME")
	if err != nil || !path.IsAbs(home) || sameFolder(home, a.getenv("HOME")) {
		if !sameFolder(here, there) {
			fmt.Fprintf(a.out, "It will not start by itself yet, because %s in this shell is not that of your systemd. Put this line into a file in ~/.config/environment.d, such as ataniq.conf, and restart the computer: %s=%s\n", stateHome, stateHome, printable(here))
		}
		return
	}
	first, and := "", ""
	infoHere, errHere := os.Stat(here)
	infoThere, errThere := os.Stat(there)
	if errHere == nil && errThere == nil && os.SameFile(infoHere, infoThere) {
		// The name is taken there, also through another mount.
		first = "remove the agent, and then "
	}
	if !sameFolder(stateFolder(a.getenv(stateHome), home), there) {
		and = fmt.Sprintf(" and %s is %s", stateHome, printable(there))
	}
	fmt.Fprintf(a.out, "It will not start by itself, because HOME in this shell is not that of your systemd, which looks for jobs in %s.\nTo have it start by itself, %smake the agent and the job again in a shell where HOME is %s%s.\n", printable(there), first, printable(home), and)
}

// anyJobs says that an agent has a job. What cannot be read counts as one.
func anyJobs(jobs *localjobs.Store) bool {
	names, err := jobs.Agents()
	return err != nil || slices.ContainsFunc(names, func(name string) bool {
		all, err := jobs.Load(name)
		return err != nil || len(all) > 0
	})
}

// letSleep turns the timer off when no agent has a job any more. A timer whose
// service looks in another folder stays on: there can be jobs that are not seen here.
func (a *app) letSleep(jobs *localjobs.Store) {
	if anyJobs(jobs) {
		return
	}
	switch here, there, err := a.stateFolders(); {
	case err != nil:
		fmt.Fprintf(a.out, "%s is left as it is, because your systemd does not say where it looks for jobs (%s).\n", jobsTimer, visible(err.Error(), ""))
		return
	case !sameFolder(here, there):
		fmt.Fprintf(a.out, "%s is left as it is, because it looks for jobs in another folder, %s.\n", jobsTimer, printable(there))
		return
	}
	if err := a.units.Disable(jobsTimer); err != nil {
		fmt.Fprintf(a.out, "No agent has a job now, but %s cannot be turned off (%s). To try that again: systemctl --user disable --now %s\n", jobsTimer, visible(err.Error(), ""), jobsTimer)
		return
	}
	// Another command can have added one in between.
	if anyJobs(jobs) {
		if err := a.units.Enable(jobsTimer); err != nil {
			fmt.Fprintf(a.out, "The jobs will not start by themselves (%s). Type: %s\n", visible(err.Error(), ""), turnOn)
		}
	}
}

func (a *app) removeJob(jobs *localjobs.Store, e localjobs.Entry) error {
	err := jobs.Remove(e.Agent, e.ID)
	if errors.Is(err, localjobs.ErrBegun) {
		return fmt.Errorf("the job %s is running, or was cut off: type: ataniq stop %s, and then remove it", e.ID, e.Agent)
	}
	if err != nil {
		return err
	}
	fmt.Fprintf(a.out, "The job %s is removed.\n", e.ID)
	a.letSleep(jobs)
	return nil
}

func (a *app) runNow(ag localagent.Agent, e localjobs.Entry) error {
	state, err := a.stateForJobs(ag)
	switch {
	case err != nil:
		return err
	case state == localjobs.Running:
		return fmt.Errorf("the agent %q is at work on a job already, and it does one at a time: try again when that is done", ag.Name)
	case state == localjobs.OnScreen:
		return fmt.Errorf("the agent %q is running, or just starts or stops: stop it with: ataniq stop %s, and then run the job", ag.Name, ag.Name)
	}
	if err := a.startRunner(ag.Name, e.ID); err != nil {
		return err
	}
	fmt.Fprintf(a.out, "The job %s starts now. To watch it: ataniq open %s\nTo see how it ended: ataniq schedule %s show %s\n", e.ID, ag.Name, ag.Name, e.ID)
	return nil
}

// stateForJobs is what the agent is doing. One that is just starting or stopping
// counts as on screen.
func (a *app) stateForJobs(ag localagent.Agent) (localjobs.State, error) {
	working, err := a.units.Running(jobUnit(ag.Name))
	if err != nil {
		return 0, noSystemd(err)
	}
	if working {
		return localjobs.Running, nil
	}
	running, err := a.units.Running(agentUnit(ag.Name))
	if err != nil {
		return 0, noSystemd(err)
	}
	if running || locked(path.Join(ag.State, lockFile)) {
		return localjobs.OnScreen, nil
	}
	return localjobs.Free, nil
}

// nextRun is when the job runs next, in words.
func (a *app) nextRun(e localjobs.Entry, state localjobs.State) string {
	if e.Begun != nil && state == localjobs.Running {
		return "running"
	}
	if e.Paused {
		return "paused"
	}
	now := a.now()
	switch localjobs.Decide(e.Job, e.Last(), now, state) {
	case localjobs.Wait:
		return "waiting"
	case localjobs.Start:
		return "due now"
	}
	due := e.Due(e.Last(), now.Location())
	if due.IsZero() {
		return "none any more"
	}
	return due.Format(clockForm)
}

func (a *app) sayNoJobs(name string) {
	fmt.Fprintf(a.out, "%q has no jobs. To give it one: ataniq schedule %s add \"every weekday 7:00\" \"Read inbox/ and write today.md\"\nMore: ataniq schedule --help\n", name, name)
}

func (a *app) listJobs(ag localagent.Agent, jobs *localjobs.Store) error {
	all, err := jobs.Load(ag.Name)
	if err != nil {
		return err
	}
	if len(all) == 0 {
		a.sayNoJobs(ag.Name)
		return nil
	}
	state, err := a.stateForJobs(ag)
	if err != nil {
		return err
	}
	w := tabwriter.NewWriter(a.out, 0, 0, 3, ' ', 0)
	fmt.Fprintln(w, "ID\tTIME\tNEXT RUN\tLAST RUN")
	waits := false
	for _, e := range all {
		next, last := a.nextRun(e, state), "none yet"
		waits = waits || next == "waiting"
		if r := e.Last(); r != (localjobs.Run{}) {
			last = string(r.Outcome) + ", " + r.End.In(a.now().Location()).Format(clockForm)
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", e.ID, e.Time, next, last)
	}
	w.Flush()
	if waits && state == localjobs.OnScreen {
		fmt.Fprintf(a.out, "\nA waiting job starts when the agent is stopped: ataniq stop %s\n", ag.Name)
	}
	a.sayTimer()
	fmt.Fprintf(a.out, "\nTo see what a job did: ataniq schedule %s show ID\n", ag.Name)
	return nil
}

// sayTimer says when nothing starts the jobs.
func (a *app) sayTimer() {
	if on, err := a.units.Running(jobsTimer); err == nil && !on {
		fmt.Fprintf(a.out, "\nNo job starts by itself now, because %s is off. To turn it on: %s\n", jobsTimer, turnOn)
	}
}

func (a *app) showJob(ag localagent.Agent, e localjobs.Entry) error {
	state, err := a.stateForJobs(ag)
	if err != nil {
		return err
	}
	fmt.Fprintf(a.out, "Job %s of %q\nTime:        %s\nNext run:    %s\nTime limit:  %s\n", e.ID, e.Agent, e.Time, a.nextRun(e, state), short(e.Limit))
	if e.SpendCents > 0 {
		fmt.Fprintf(a.out, "May spend:   %s US dollars in a run, as the client estimates it\n", dollars(e.SpendCents))
	}
	fmt.Fprintf(a.out, "Instruction:\n%s", indented(e.Instruction))
	if len(e.Runs) == 0 {
		fmt.Fprintln(a.out, "\nIt has not run yet.")
		return nil
	}
	fmt.Fprintln(a.out, "\nThe last results, the newest first. The text of one can be the agent's own words:")
	for i, r := range slices.Backward(e.Runs) {
		if i < len(e.Runs)-shownRuns {
			break
		}
		fmt.Fprintf(a.out, "\n%s\n%s", a.runLine(r), indented(r.Text))
	}
	return nil
}

// runLine is a run without its text.
func (a *app) runLine(r localjobs.Run) string {
	line := fmt.Sprintf("%s: %s", r.Start.In(a.now().Location()).Format(clockForm), r.Outcome)
	if r.Outcome != localjobs.NotStarted {
		line += fmt.Sprintf(" after %d min", int(math.Round(r.End.Sub(r.Start).Minutes())))
	}
	if r.WaitedMinutes > 0 {
		line += fmt.Sprintf(" (%d min with a question open)", r.WaitedMinutes)
	}
	if r.CostCents != nil {
		line += fmt.Sprintf(", about %s US dollars", dollars(*r.CostCents))
	}
	return line
}

// indented sets each line of a text off from Ataniq's own, which an agent could
// imitate.
func indented(text string) string {
	if strings.TrimSpace(text) == "" {
		return ""
	}
	var b strings.Builder
	for line := range strings.Lines(strings.TrimRight(text, "\n")) {
		b.WriteString("  | " + visible(strings.TrimRight(line, "\n"), "") + "\n")
	}
	return b.String()
}
