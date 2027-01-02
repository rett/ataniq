package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"

	"golang.org/x/sys/unix"

	"ataniq/internal/holderctl"
	"ataniq/internal/leadholder/buildid"
	"ataniq/internal/leadholder/session"
	"ataniq/internal/localagent"
	"ataniq/internal/localjobs"
)

// The states of an agent in the list.
const (
	stateRunning  = "running"
	stateOpen     = "running, open in a window"
	stateBusy     = "starting or stopping"
	stateSilent   = "running, but does not answer"
	stateNever    = "not started yet"
	stateStopped  = "stopped"
	stateCrashed  = "stopped unexpectedly"
	stateGone     = "ended by a restart or a logout"
	stateRefused  = "did not start the last time"
	stateDamaged  = "cannot be used"
	stateNotKnown = "not known"
)

func (a *app) list() error {
	all, err := a.store.List()
	if err != nil {
		return err
	}
	if len(all) == 0 {
		fmt.Fprintln(a.out, "You have no agents yet. Make one with: ataniq new NAME")
		return nil
	}
	w := tabwriter.NewWriter(a.out, 0, 0, 3, ' ', 0)
	fmt.Fprintln(w, "NAME\tSTATE\tFOLDER")
	var notes, reaches []string
	checked := false
	load := a.store.Loader()
	// Any agent does to find the folder that they share.
	var jobs *localjobs.Store
	if first, err := a.store.Places(all[0].Name); err == nil {
		if jobs, err = a.openJobs(first); err == nil {
			defer jobs.Close()
		} else if !errors.Is(err, fs.ErrNotExist) {
			notes = append(notes, fmt.Sprintf("The jobs of the agents cannot be read: %v.", err))
		}
	}
	for _, e := range all {
		state, note := a.state(e, load)
		fmt.Fprintf(w, "%s\t%s\t%s\n", e.Name, state, printable(e.Folder))
		if note != "" && !slices.Contains(notes, note) {
			notes = append(notes, note)
		}
		if ag, err := a.store.Places(e.Name); err == nil && jobs != nil {
			if note := a.withoutRunner(ag, jobs); note != "" {
				notes = append(notes, note)
			}
		}
		// Not the access of e: a record that is damaged can have one too.
		if access, err := a.store.Access(e.Name); err != nil {
			reaches = append(reaches, "What "+e.Name+" may reach cannot be read.")
		} else if what := more(access); what != "" {
			reaches = append(reaches, e.Name+" "+what+".")
		}
		checked = checked || state == stateRunning || state == stateOpen
	}
	w.Flush()
	if len(reaches) > 0 {
		fmt.Fprintf(a.out, "\n%s\n", strings.Join(reaches, "\n"))
	}
	if checked {
		fmt.Fprintf(a.out, "\nAt the start of each running agent: %s.\n", checksLine)
	}
	for _, n := range notes {
		fmt.Fprintf(a.out, "\n%s\n", visible(n, ""))
	}
	return nil
}

// state says what the agent is doing, and what the user can do about it when
// something is wrong.
func (a *app) state(e localagent.Entry, load func(string) (localagent.Agent, error)) (state, note string) {
	running, err := a.units.Running(agentUnit(e.Name))
	if err != nil {
		return stateNotKnown, noSystemd(err).Error() + "."
	}
	var ag localagent.Agent
	if err = e.Problem; err == nil {
		ag, err = load(e.Name)
	}
	if errors.Is(err, localagent.ErrOutdated) {
		if state, note = a.doing(ag, running); note == "" {
			note = e.Name + " was made with another version of Ataniq. The next start brings it up to date."
		}
		return state, note
	}
	if err != nil {
		note = e.Name + ": " + noAgent(err, e.Name).Error() + "."
		if running {
			note += " It is still running. Stop it with: ataniq stop " + e.Name
		}
		return stateDamaged, note
	}
	return a.doing(ag, running)
}

// doing is state for an agent that is not damaged.
func (a *app) doing(ag localagent.Agent, running bool) (state, note string) {
	if locked(path.Join(ag.State, lockFile)) {
		return stateBusy, ""
	}
	epoch, err := client(ag).Epoch()
	if running {
		if err == nil {
			if st, err := client(ag).Status(epoch); err == nil {
				if a.runsWith(ag) == hasOther {
					had := "what it was allowed to reach"
					if ag.SignIn == localagent.APIKey {
						had += ", or the sign-in that it had,"
					}
					note = ag.Name + " runs with " + had + " before you changed that. To restart it: ataniq stop " + ag.Name + ", and then ataniq open " + ag.Name + "."
				}
				if st.WriterPresent {
					return stateOpen, note
				}
				return stateRunning, note
			}
		}
		return stateSilent, ag.Name + " runs but does not answer. Stop it with: ataniq stop " + ag.Name
	}
	switch {
	case errors.Is(err, holderctl.ErrNeverStarted), errors.Is(err, holderctl.ErrNoEpoch):
		return stateNever, ""
	case err != nil:
		return stateDamaged, fmt.Sprintf("Ataniq's own notes on %s cannot be read (%v): make a new agent.", ag.Name, err)
	}
	return lastEnd(ag, epoch), ""
}

// lastEnd says how the last start ended. The holder names its epoch in its state
// file when it starts, and in its final record when it ends in good order. The
// folder of its sockets is not on a disk: it goes with a restart, and when the
// user has logged out everywhere.
func lastEnd(ag localagent.Agent, epoch uint64) string {
	// A file that cannot be read gives the epoch 0, which no start has.
	if rec, _ := buildid.ReadRecord(ag.HolderState); rec.Epoch != epoch {
		return stateRefused
	}
	if finalEpoch(path.Join(ag.HolderState, session.FinalName)) == strconv.FormatUint(epoch, 10) {
		return stateStopped
	}
	if _, err := os.Lstat(ag.Runtime); errors.Is(err, fs.ErrNotExist) {
		return stateGone
	}
	return stateCrashed
}

// finalEpoch is the epoch of a final record, or "".
func finalEpoch(file string) string {
	f, err := holderctl.OpenPrivate(file, os.O_RDONLY, false)
	if err != nil {
		return ""
	}
	defer f.Close()
	var rec session.FinalRecord
	if json.NewDecoder(io.LimitReader(f, 16<<20)).Decode(&rec) != nil {
		return ""
	}
	return rec.Epoch
}

// locked says that another command has the lock of the agent.
func locked(file string) bool {
	f, err := holderctl.OpenPrivate(file, os.O_RDWR, false)
	if err != nil {
		return false
	}
	defer f.Close()
	return errors.Is(unix.Flock(int(f.Fd()), unix.LOCK_SH|unix.LOCK_NB), unix.EWOULDBLOCK)
}
