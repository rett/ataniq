package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"slices"
	"time"

	"golang.org/x/sys/unix"

	"ataniq/internal/holderctl"
	"ataniq/internal/localagent"
	"ataniq/internal/localjobs"
	"ataniq/internal/phoneapp"
)

const (
	// openLock is the file in an agent's State that "ataniq" locks while it
	// starts or stops the agent.
	openLock = "open.lock"

	// kept is how many results the app shows.
	kept = 10
)

// limits are the waits of the service. Tests shorten them.
type limits struct {
	show time.Duration // for what systemd says of the units
	// The next four are the steps of a stop, and all is the whole of it: a little
	// less than the app waits.
	job  time.Duration // for the unit of the job
	lock time.Duration // for a command that starts or stops the agent
	ask  time.Duration // for each of the holder's lock, its connection and its answer
	end  time.Duration // for a holder that was asked to stop
	all  time.Duration
	poll time.Duration
}

var realLimits = limits{
	show: 10 * time.Second, job: 5 * time.Second, lock: 2 * time.Second, ask: time.Second, end: 4 * time.Second,
	all: 19 * time.Second, poll: 50 * time.Millisecond,
}

// store is the part of a *localagent.Store that the service uses.
type store interface {
	List() ([]localagent.Entry, error)
	Load(name string) (localagent.Agent, error)
}

// agents is what the app sees of the agents.
type agents struct {
	store store
	units units
	jobs  string // the folder of the jobs, which may not be there
	lim   limits
}

func (a *agents) names() ([]string, error) {
	entries, err := a.store.List()
	var names []string
	for _, e := range entries {
		names = append(names, e.Name) // also one with a Problem: it may still run
	}
	return names, err
}

func (a *agents) List(ctx context.Context) ([]phoneapp.Agent, error) {
	names, err := a.names()
	if err != nil || len(names) == 0 {
		return nil, err
	}
	var all []string
	for _, n := range names {
		all = append(all, agentUnit(n), jobUnit(n))
	}
	ctx, cancel := context.WithTimeout(ctx, a.lim.show)
	defer cancel()
	active, err := a.units.Active(ctx, all)
	if err != nil {
		return nil, err
	}
	var list []phoneapp.Agent
	for _, n := range names {
		g := phoneapp.Agent{Name: n}
		switch {
		case active[jobUnit(n)]:
			g.State = phoneapp.Working
		case active[agentUnit(n)]:
			g.State = phoneapp.Running
		}
		list = append(list, g)
	}
	return list, nil
}

func (a *agents) Results(context.Context) ([]phoneapp.Result, error) {
	names, err := a.names()
	if err != nil {
		return nil, err
	}
	jobs, err := localjobs.Open(a.jobs)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer jobs.Close()
	var all []phoneapp.Result
	for _, n := range names {
		entries, err := jobs.Load(n)
		if err != nil {
			return nil, err
		}
		for _, e := range entries {
			for _, r := range e.Runs {
				all = append(all, phoneapp.Result{Agent: n, Run: r})
			}
		}
	}
	slices.SortStableFunc(all, func(x, y phoneapp.Result) int { return y.Run.End.Compare(x.Run.End) })
	return all[:min(len(all), kept)], nil
}

// Stop stops the job's unit, then the agent's, which gets the chance to end by
// itself, and then the network helper's, as "ataniq stop" does. A step that fails
// does not keep the next one from its turn.
func (a *agents) Stop(ctx context.Context, name string) error {
	if err := localagent.CheckName(name); err != nil {
		return err
	}
	// The phone can go away in the middle, and half a stop would be the worst.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), a.lim.all)
	defer cancel()

	ag, loadErr := a.store.Load(name)
	if errors.Is(loadErr, localagent.ErrNoAgent) {
		return loadErr
	}
	jobCtx, jobDone := context.WithTimeout(ctx, a.lim.job)
	jobErr := a.units.Stop(jobCtx, jobUnit(name))
	jobDone()

	// An agent that cannot be loaded must still be stoppable. For one of another
	// version of Ataniq all that a stop needs is known.
	if loadErr == nil || errors.Is(loadErr, localagent.ErrOutdated) {
		lock, err := a.lock(ctx, ag)
		if err != nil {
			// A start that is under way would go on after the stop.
			return errors.Join(jobErr, err)
		}
		defer lock.Close()
		a.askHolder(ctx, ag)
	}
	return errors.Join(jobErr, a.units.Stop(ctx, agentUnit(name)), a.units.Stop(ctx, egressUnit(name)))
}

func (a *agents) lock(ctx context.Context, ag localagent.Agent) (*os.File, error) {
	f, err := holderctl.OpenPrivate(path.Join(ag.State, openLock), os.O_RDWR, true)
	if err != nil {
		return nil, fmt.Errorf("the lock of the agent cannot be used: %w", err)
	}
	for end := time.Now().Add(a.lim.lock); ; {
		err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB)
		if err == nil {
			return f, nil
		}
		switch {
		case err != unix.EWOULDBLOCK && err != unix.EINTR:
			err = fmt.Errorf("the lock of the agent cannot be used: %w", err)
		case time.Now().After(end) || !a.pause(ctx):
			err = errors.New("a command on the computer is starting or stopping it")
		default:
			continue
		}
		f.Close()
		return nil, err
	}
}

// pause waits for one poll. It is false when ctx ends.
func (a *agents) pause(ctx context.Context) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(a.lim.poll):
		return true
	}
}

// askHolder asks the holder to stop, and waits a little for its end. So the agent
// can end in good order. Whatever goes wrong here, the unit is stopped after it.
func (a *agents) askHolder(ctx context.Context, ag localagent.Agent) {
	unit := agentUnit(ag.Name)
	if active, err := a.units.Active(ctx, []string{unit}); err != nil || !active[unit] {
		return
	}
	c := holderctl.Client{State: ag.State, Runtime: ag.Runtime, Waits: holderctl.Waits{Lock: a.lim.ask, Exchange: a.lim.ask}}
	epoch, err := c.Epoch()
	if err != nil || c.Stop(epoch) != nil {
		return
	}
	for end := time.Now().Add(a.lim.end); time.Now().Before(end) && a.pause(ctx); {
		if active, err := a.units.Active(ctx, []string{unit}); err != nil || !active[unit] {
			return
		}
	}
}
