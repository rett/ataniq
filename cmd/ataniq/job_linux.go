package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"path"
	"slices"
	"strings"
	"syscall"
	"time"

	"ataniq/internal/agentegress"
	"ataniq/internal/localagent"
	"ataniq/internal/localjobs"
)

// The run of a job. Its beginning is recorded before anything of it starts, and its
// end after nothing of it is left. A beginning without an end whose runner is gone
// belongs to a run that was cut off, and settle ends it.

// mostWaiting is how much longer than its time limit a job can take, because the time
// of an open question does not count. The agent can keep one open on purpose.
const mostWaiting = 24 * time.Hour

// ownProgram is this program, for the unit of a job.
const ownProgram = "ataniq"

// openJobs opens the jobs of all agents, whose folder is beside the agent's own. The
// error is fs.ErrNotExist while nobody has had a job.
func (a *app) openJobs(ag localagent.Agent) (*localjobs.Store, error) {
	return localjobs.Open(jobsFolder(ag))
}

func jobsFolder(ag localagent.Agent) string {
	return path.Join(path.Dir(path.Dir(ag.State)), "jobs")
}

// jobOf is the job id of the agent.
func jobOf(jobs *localjobs.Store, name, id string) (localjobs.Entry, error) {
	all, err := jobs.Load(name)
	if err != nil {
		return localjobs.Entry{}, err
	}
	i := slices.IndexFunc(all, func(e localjobs.Entry) bool { return e.ID == id })
	if i < 0 {
		return localjobs.Entry{}, noJob(name, id)
	}
	return all[i], nil
}

func noJob(name, id string) error {
	return fmt.Errorf("the agent %q has no job %q. See its jobs with: ataniq schedule %s", name, id, name)
}

// jobService is the unit that runs one job. The time to stop leaves it room to stop
// the agent and to record that.
func (a *app) jobService(name, id, program string) unit {
	return unit{
		Name: jobUnit(name), Description: "Job of the Ataniq agent " + name,
		Properties: []string{"Restart=no", "TimeoutStopSec=60", noKeys},
		Env:        a.placesEnv(a.getenv("XDG_RUNTIME_DIR")),
		Argv:       []string{program, "run-job", name, id},
		AskOne:     true,
	}
}

// runJob runs a job from its beginning to its end. It is the program of the job's
// unit. An agent that runs already is left alone, and the job then stays due.
func (a *app) runJob(ctx context.Context, name, id string) error {
	ag, err := a.store.Places(name)
	if err != nil {
		return err
	}
	jobs, err := a.openJobs(ag)
	if err != nil {
		return err
	}
	defer jobs.Close()
	lock, err := a.lock(ctx, ag)
	if err != nil {
		return err
	}
	defer lock.Close()
	// This is the only runner, so a run that began before has none.
	if err := a.settle(ctx, ag, jobs); err != nil {
		return err
	}
	if running, err := a.units.Running(agentUnit(name)); err != nil {
		return noSystemd(err)
	} else if running {
		return fmt.Errorf("the agent %q is running, and its jobs wait until it is stopped", name)
	}
	job, err := jobOf(jobs, name, id)
	if err != nil {
		return err
	}
	if err := jobs.Begin(name, id, a.now()); err != nil {
		return err
	}

	var run localjobs.Run
	epoch, err := a.startJob(ctx, job.Job, jobs)
	switch {
	case err == nil:
		start := a.now()
		lock.Close()
		if run, err = a.followJob(ctx, ag, job.Job, epoch, start); err != nil {
			return err // the next look at the jobs settles the run
		}
	case ctx.Err() != nil:
		run.Outcome = localjobs.Stopped
	default:
		run.Outcome, run.Text = localjobs.NotStarted, visible(err.Error(), "")
	}
	if err != nil {
		if running, rerr := a.units.Running(agentUnit(name)); rerr != nil || running {
			return err // as above
		}
	}
	run.End = a.now()
	if err := jobs.End(name, id, run); err != nil {
		return fmt.Errorf("how the job %s ended (%s) cannot be recorded: %w", id, run.Outcome, err)
	}
	fmt.Fprintf(a.out, "The job %s of %q has ended: %s.\n", id, name, run.Outcome)
	return nil
}

// startJob starts the agent for the job, as open does for a window.
func (a *app) startJob(ctx context.Context, job localjobs.Job, jobs *localjobs.Store) (epoch uint64, err error) {
	ag, err := a.load(job.Agent)
	outdated := errors.Is(err, localagent.ErrOutdated)
	if err != nil && !outdated {
		return 0, err
	}
	progs, err := a.programs(holderProgram, egressProgram)
	if err != nil {
		return 0, err
	}
	if err := a.store.WriteJob(job.Agent, job.Instruction); err != nil {
		return 0, err
	}
	epoch, _, err = a.start(ctx, ag, outdated, progs, form{
		cols: localagent.JobCols, rows: localagent.JobRows,
		job: &jobStart{
			cents:  uint64(job.SpendCents),
			record: func(epoch uint64) error { return jobs.SetEpoch(job.Agent, job.ID, epoch) },
		},
	})
	return epoch, err
}

// followJob waits for the end of a job whose agent runs since start, and stops it at
// its time limit or when ctx ends. An error means that the agent may still run.
func (a *app) followJob(ctx context.Context, ag localagent.Agent, job localjobs.Job, epoch uint64, start time.Time) (localjobs.Run, error) {
	var run localjobs.Run
	for {
		if over, err := a.over(ag, epoch); err == nil && over {
			run = a.result(ag, job, epoch)
			break
		}
		took := a.now().Sub(start)
		if ctx.Err() != nil {
			run.Outcome = localjobs.Stopped
		} else if took-a.waited(ag) >= job.Limit || took >= job.Limit+mostWaiting {
			run.Outcome = localjobs.TimeLimit
		}
		if run.Outcome != "" {
			// A stop is brought to its end, also when it was asked for by a signal.
			if err := a.stopRun(context.WithoutCancel(ctx), ag, epoch); err != nil {
				return run, err
			}
			break
		}
		select {
		case <-ctx.Done():
		case <-time.After(a.lim.watch):
		}
	}
	run.WaitedMinutes = int(a.waited(ag) / time.Minute)
	return run, nil
}

// over says that the start with the epoch has ended. Another one can run by then.
func (a *app) over(ag localagent.Agent, epoch uint64) (bool, error) {
	running, err := a.units.Running(agentUnit(ag.Name))
	if err != nil || !running {
		return !running, err
	}
	last, err := client(ag).Epoch()
	return err == nil && last != epoch, err
}

func (a *app) stopRun(ctx context.Context, ag localagent.Agent, epoch uint64) error {
	lock, err := a.lock(ctx, ag)
	if err != nil {
		return err
	}
	defer lock.Close()
	return a.haltRun(ctx, ag, epoch)
}

// haltRun stops the agent if it still runs with the epoch. The caller has its lock.
func (a *app) haltRun(ctx context.Context, ag localagent.Agent, epoch uint64) error {
	if over, err := a.over(ag, epoch); err != nil || over {
		return err
	}
	_, err := a.halt(ctx, ag.Name, &ag)
	return err
}

// waited is for how long a question of the running agent has been open, or was.
func (a *app) waited(ag localagent.Agent) time.Duration {
	d, err := agentegress.Waited(helperFolder(ag), a.now())
	if err != nil {
		fmt.Fprintf(a.errout, "The time of the open questions is not known, and counts as work: %s\n", visible(err.Error(), ""))
		return 0
	}
	return d
}

func helperFolder(ag localagent.Agent) string {
	return agentegress.HelperFolder(path.Dir(path.Dir(path.Dir(ag.Egress))), ag.Name)
}

// result reads how a job ended that nobody stopped. The agent can have written what
// the client says of it.
func (a *app) result(ag localagent.Agent, job localjobs.Job, epoch uint64) localjobs.Run {
	res, err := ag.JobResult(epoch)
	if err != nil {
		return localjobs.Run{Outcome: localjobs.Failed, Text: visible(err.Error(), "")}
	}
	run := localjobs.Run{Outcome: localjobs.Failed}
	said, ok := res.Said()
	if !ok {
		run.Text = fmt.Sprintf("The client ended with status %d and left no answer that can be read.", res.Exit)
	} else if run.Text = said.Text; run.Text == "" {
		run.Text = strings.Join(said.Errors, "\n")
	}
	dollars := 0.0
	if said.Cost != nil && *said.Cost >= 0 && *said.Cost < 1e6 {
		dollars = *said.Cost
		// With a subscription the client names a price too, and nobody pays it.
		if ag.SignIn == localagent.APIKey {
			cents := int(math.Round(dollars * 100))
			run.CostCents = &cents
		}
	}
	switch {
	case res.Exit == 128+int(syscall.SIGTERM):
		run.Outcome = localjobs.Stopped // by another program than ataniq
	case res.Exit == 0 && !said.Failed:
		run.Outcome = localjobs.Done
	case job.SpendCents > 0 && (said.OverLimit || dollars*100 >= float64(job.SpendCents)):
		run.Outcome = localjobs.SpendLimit
	}
	return run
}

// settle ends the runs of the agent that began and have no end. The caller has the
// agent's lock and knows that no runner is at work on them.
func (a *app) settle(ctx context.Context, ag localagent.Agent, jobs *localjobs.Store) error {
	all, err := jobs.Load(ag.Name)
	if err != nil {
		return err
	}
	for _, e := range all {
		if e.Begun == nil {
			continue
		}
		// The agent that runs can be one that the user has opened since.
		if e.Begun.Epoch != 0 {
			if err := a.haltRun(ctx, ag, e.Begun.Epoch); err != nil {
				return err
			}
		}
		if running, err := a.units.Running(agentUnit(ag.Name)); err != nil {
			return noSystemd(err)
		} else if !running {
			if err := a.units.Stop(egressUnit(ag.Name)); err != nil {
				return fmt.Errorf("the network helper of the agent %q cannot be stopped: %w", ag.Name, err)
			}
		}
		if err := jobs.End(ag.Name, e.ID, localjobs.Run{
			End: a.now(), Outcome: localjobs.Failed,
			Text: "The run was cut off: Ataniq's own program for it ended too soon, or the computer did.",
		}); err != nil {
			return err
		}
	}
	return nil
}

// settleStopped is settle after a stop of the agent, which ends a run without a
// runner too. A runner that is still there records the end itself.
func (a *app) settleStopped(ctx context.Context, ag localagent.Agent) error {
	jobs, err := a.openJobs(ag)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer jobs.Close()
	if working, err := a.units.Running(jobUnit(ag.Name)); err != nil {
		return noSystemd(err)
	} else if working {
		return nil
	}
	return a.settle(ctx, ag, jobs)
}

// withoutRunner says what to do when the agent is at a job and the runner of that
// has died, or is "". The next look at the jobs would stop the agent, but the timer
// can be off.
func (a *app) withoutRunner(ag localagent.Agent, jobs *localjobs.Store) string {
	all, err := jobs.Load(ag.Name)
	if err != nil {
		return fmt.Sprintf("The jobs of %s cannot be read: %v.", ag.Name, err)
	}
	// In this order: a runner is there before the beginning, and until the end of the
	// agent.
	i := slices.IndexFunc(all, func(e localjobs.Entry) bool { return e.Begun != nil && e.Begun.Epoch != 0 })
	if i < 0 {
		return ""
	}
	if working, err := a.units.Running(jobUnit(ag.Name)); err != nil || working {
		return ""
	}
	// The user can have opened the agent since, and then it is not at the job.
	if over, err := a.over(ag, all[i].Begun.Epoch); err == nil && over {
		return ""
	}
	return fmt.Sprintf("%s is at its job %s, but what ends that at its time limit is gone. To end it: ataniq stop %s", ag.Name, all[i].ID, ag.Name)
}

// letRecord gives the runner of a job that has just ended the time to read how,
// because the next start takes that record away. The caller has the agent's lock.
func (a *app) letRecord(ctx context.Context, ag localagent.Agent) {
	for end := time.Now().Add(a.lim.answer); time.Now().Before(end); {
		jobs, err := a.openJobs(ag)
		if err != nil {
			return
		}
		all, err := jobs.Load(ag.Name)
		jobs.Close()
		if err != nil || !slices.ContainsFunc(all, func(e localjobs.Entry) bool { return e.Begun != nil }) {
			return
		}
		if working, err := a.units.Running(jobUnit(ag.Name)); err != nil || !working || !a.pause(ctx) {
			return
		}
	}
}

// startDue is "ataniq run-due", which the timer calls each minute: it starts the job
// that has been due for the longest time of each agent that is free. It waits for no
// run.
func (a *app) startDue(ctx context.Context) error {
	agents, err := a.store.List()
	if err != nil || len(agents) == 0 {
		return err
	}
	// Any agent does to find the folder that they share.
	first, err := a.store.Places(agents[0].Name)
	if err != nil {
		return err
	}
	jobs, err := a.openJobs(first)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer jobs.Close()
	failed := false
	for _, e := range agents {
		if err := a.startDueOf(ctx, jobs, e.Name); err != nil {
			failed = true
			fmt.Fprintf(a.errout, "ataniq: the jobs of %q: %s\n", e.Name, visible(err.Error(), ""))
		}
	}
	if failed {
		return errors.New("not every agent's jobs could be looked after")
	}
	return nil
}

func (a *app) startDueOf(ctx context.Context, jobs *localjobs.Store, name string) error {
	// Most of the time there is nothing to do, and that is found without systemd.
	all, err := jobs.Load(name)
	if err != nil {
		return err
	}
	if firstDue(all, a.now(), localjobs.Free) == nil && !slices.ContainsFunc(all, func(e localjobs.Entry) bool { return e.Begun != nil }) {
		return nil
	}
	ag, err := a.store.Places(name)
	if err != nil {
		return err
	}
	// Another command that starts or stops the agent comes first. With the lock, no
	// runner can begin between the looks below.
	if locked(path.Join(ag.State, lockFile)) {
		return nil
	}
	lock, err := a.lock(ctx, ag)
	if err != nil {
		return err
	}
	defer lock.Close()
	state := localjobs.Free
	if working, err := a.units.Running(jobUnit(name)); err != nil {
		return noSystemd(err)
	} else if working {
		return nil
	}
	if err := a.settle(ctx, ag, jobs); err != nil {
		return err
	}
	if running, err := a.units.Running(agentUnit(name)); err != nil {
		return noSystemd(err)
	} else if running {
		state = localjobs.OnScreen
	}
	if all, err = jobs.Load(name); err != nil {
		return err
	}
	due := firstDue(all, a.now(), state)
	if due == nil {
		return nil
	}
	return a.startRunner(name, due.ID)
}

// startRunner starts the unit that runs the job.
func (a *app) startRunner(name, id string) error {
	progs, err := a.programs(ownProgram)
	if err == nil {
		err = a.units.Start(a.jobService(name, id, progs[ownProgram]))
	}
	if err != nil {
		return fmt.Errorf("the job %s of the agent %q cannot be started: %w", id, name, err)
	}
	return nil
}

// firstDue is the job to start now, or nil. Of several it is the one that has been
// due for the longest time, so that a frequent job does not keep the others from
// their turn.
func firstDue(all []localjobs.Entry, now time.Time, state localjobs.State) *localjobs.Entry {
	var first *localjobs.Entry
	var since time.Time
	for i, e := range all {
		if localjobs.Decide(e.Job, e.Last(), now, state) != localjobs.Start {
			continue
		}
		if due := e.Due(e.Last(), now.Location()); first == nil || due.Before(since) {
			first, since = &all[i], due
		}
	}
	return first
}
