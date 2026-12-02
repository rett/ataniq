package leaddaemon

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"sync"

	"ataniq/internal/assignment"
	"ataniq/internal/assignment/launchrec"
	"ataniq/internal/homeclient"
	"ataniq/internal/launcher/client"
	"ataniq/internal/leadregistry"
	"ataniq/internal/leadrole"
	"ataniq/internal/leadunit"
	"ataniq/internal/unitid"
)

// This file is the judgement of the owed outcomes a previous run of the daemon
// left (the J3 n1-08 follow-up; N7's "owed outcomes after a restart are
// m06-run-core's"). The home client judges the records it catches up itself
// and holds their outcomes in memory only (homeclient's settleOwed), so after a
// restart such a record keeps its role pending in the registry until it is
// judged here, by the client's own C6 and C7 rule applied to what the registry
// holds when the daemon starts.
//
// A launch is owed when its registry outcome is pending and its holder's
// dispatch entry is still bound: the daemon that bound it died before it
// requested anything (or the launch-begin came from a catch-up whose outcome
// was in that daemon's memory only). The set is fixed at the first judgement,
// when the daemon starts: a launch bound after that is the live daemon's own
// (its home client's catch-up, or a start between its bind and its request)
// and is never judged here. A pending launch whose holder entry was requested
// or observed is the N7 restart pass's (managed-start-drive): it is logged once
// and left alone.
//
// For each owed launch the launcher's consumed-name record is asked about both
// unit names of its record, and nothing else is asked of the launcher: no
// start, observe, fence, signal, empty or retire, and no home call. Neither
// consumed: the outcome abandoned, reason never-sent (C6). Either consumed: the
// launch-begin is kept, its key is inhibited unit-without-record for the
// launch, and the owner is told (C7); the outcome stays pending, so the role
// stays refused (fail closed). An error, a lost reply or an unreachable
// launcher writes nothing: the judgement is tried again on the next round of
// the launch check loop, and its code is logged when it changes.
//
// Until a role's owed launch is judged, nothing new can start it: the registry
// refuses a launch-begin while the role's launch is pending, and the bound
// start refuses with leadregistry.ErrLaunchPending before any home call. No
// refusal code of its own is needed.

// restartLauncher is the judgement's one launcher query: whether the launcher
// consumed a unit name. The composition passes the launcher client's.
type restartLauncher interface {
	Consumed(ctx context.Context, name string) (bool, error)
}

// consumedQuery adapts the launcher client's consumed-name query.
type consumedQuery struct{ c *client.Client }

func (q consumedQuery) Consumed(ctx context.Context, name string) (bool, error) {
	got, err := q.c.Consumed(ctx, name)
	if err != nil {
		return false, err
	}
	return got.Consumed, nil
}

// owedLaunch is one launch the judgement owes an outcome.
type owedLaunch struct {
	role     leadrole.Role
	key      assignment.Key
	launch   assignment.LaunchID
	seq      uint64
	holder   string
	workload string
}

func (o owedLaunch) String() string {
	return fmt.Sprintf("%s at role epoch %d (sequence %d)", o.role, o.launch.Epoch, o.seq)
}

// restartJudge judges the owed outcomes. It is used by one goroutine at a
// time: the start-up step, then the launch check loop.
type restartJudge struct {
	reg      *leadregistry.Registry
	launcher restartLauncher
	notices  homeclient.Notices
	logf     func(format string, a ...any)

	mu       sync.Mutex
	recorded bool
	owed     []owedLaunch
	lastCode string
}

// first records the owed launches of the registry as it is now and judges
// them: the start-up step's judgement. A registry error is returned; a
// launcher error is not.
func (j *restartJudge) first(ctx context.Context) error {
	if err := j.record(); err != nil {
		return err
	}
	return j.again(ctx)
}

// left says whether an owed launch is still not judged.
func (j *restartJudge) left() bool {
	j.mu.Lock()
	defer j.mu.Unlock()
	return len(j.owed) > 0
}

// record lists the owed launches, once.
func (j *restartJudge) record() error {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.recorded {
		return nil
	}
	ls, err := j.reg.BoundLaunches()
	if err != nil {
		return err
	}
	for _, l := range ls {
		if l.Outcome != "" {
			continue
		}
		o, err := owedOf(l)
		if err != nil {
			return err
		}
		entry, ok, err := j.holderEntry(o)
		switch {
		case err != nil:
			return err
		case !ok:
			// indexLaunch opens both entries with every launch-begin: a
			// pending launch without its holder entry is not a state the
			// registry makes.
			j.logf("restart: registry inconsistency: the pending launch of %s has no holder entry; it is left as it is", o)
		case entry.Stage == leadregistry.StageBound:
			j.owed = append(j.owed, o)
		default:
			j.logf("restart: the pending launch of %s has its holder %s: left to the restart pass", o, entry.Stage)
		}
	}
	j.recorded = true
	if n := len(j.owed); n > 0 {
		j.logf("restart: %d launch(es) a previous run bound and never sent are owed an outcome", n)
	}
	return nil
}

// owedOf reads the launch of a pending launch-begin.
func owedOf(l leadregistry.BoundLaunch) (owedLaunch, error) {
	rec, err := launchrec.Decode(l.Line)
	if err != nil {
		return owedLaunch{}, fmt.Errorf("restart: a launch-begin of %s does not decode: %w", l.Role, err)
	}
	workload, err := rec.WorkloadName()
	if err != nil {
		return owedLaunch{}, fmt.Errorf("restart: a launch-begin of %s has no workload unit: %w", l.Role, err)
	}
	return owedLaunch{role: l.Role, key: rec.Key, seq: rec.Sequence,
		launch: assignment.LaunchID{Epoch: rec.RoleEpoch, Intent: rec.LaunchIntent},
		holder: rec.Unit.Name, workload: workload}, nil
}

// holderEntry is the holder's dispatch entry of an owed launch.
func (j *restartJudge) holderEntry(o owedLaunch) (leadregistry.DispatchEntry, bool, error) {
	entries, err := j.reg.Dispatches(o.role)
	if err != nil {
		return leadregistry.DispatchEntry{}, false, err
	}
	for _, e := range entries {
		if e.Launch == o.launch && e.Purpose == unitid.Holder {
			return e, true, nil
		}
	}
	return leadregistry.DispatchEntry{}, false, nil
}

// stillOwed says whether the registry still holds the launch as the role's
// pending one with its holder entry bound: the home client or a stop may
// have closed it since it was recorded.
func (j *restartJudge) stillOwed(o owedLaunch) (bool, error) {
	e, err := j.reg.Get(o.role)
	if err != nil {
		return false, err
	}
	if in := e.Intent; in == nil || in.ID != o.launch.Intent || in.Epoch != o.launch.Epoch || in.Outcome != leadregistry.OutcomePending {
		return false, nil
	}
	entry, ok, err := j.holderEntry(o)
	return ok && entry.Stage == leadregistry.StageBound, err
}

// again judges the owed launches still left, in registry order, until the
// launcher fails to answer. A registry error is returned; a launcher error
// ends the round and is not.
func (j *restartJudge) again(ctx context.Context) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	for len(j.owed) > 0 {
		o := j.owed[0]
		done, err := j.judge(ctx, o)
		if err != nil {
			return err
		}
		if !done {
			return nil
		}
		j.owed = j.owed[1:]
	}
	j.lastCode = ""
	return nil
}

// judge judges one owed launch. It reports false, with no error, when the
// launcher did not answer.
func (j *restartJudge) judge(ctx context.Context, o owedLaunch) (bool, error) {
	still, err := j.stillOwed(o)
	if err != nil {
		return false, err
	}
	if !still {
		j.logf("restart: the launch of %s was closed or requested since the daemon started; it owes nothing more here", o)
		return true, nil
	}
	consumed := false
	for _, name := range []string{o.holder, o.workload} {
		c, err := j.launcher.Consumed(ctx, name)
		if err != nil {
			if code := launcherCode(err); code != j.lastCode {
				j.lastCode = code
				j.logf("restart: the launcher did not answer for the launch of %s (%s); nothing was written, it is asked again", o, code)
			}
			return false, nil
		}
		consumed = consumed || c
	}
	j.lastCode = ""
	if !consumed {
		_, err := j.reg.RecordOutcomeWith(o.role, o.launch.Intent, o.launch.Epoch, leadregistry.OutcomeAbandoned,
			leadregistry.UnitEvidence{}, leadregistry.OutcomeOptions{Reason: leadregistry.OutcomeReasonNeverSent})
		switch {
		case errors.Is(err, leadregistry.ErrIntentResolved), errors.Is(err, leadregistry.ErrIntentMismatch), errors.Is(err, leadregistry.ErrStaleEpoch):
			j.logf("restart: the launch of %s was closed meanwhile; it owes nothing more here", o)
			return true, nil
		case err != nil:
			return false, fmt.Errorf("restart: the outcome of the launch of %s was not written: %w", o, err)
		}
		j.logf("restart: the launch of %s was never sent: closed abandoned, never-sent", o)
		return true, nil
	}
	in := leadregistry.Inhibition{Key: o.key, Reason: leadregistry.InhibitUnitWithoutRecord, Launch: &o.launch,
		Detail: "sequence " + strconv.FormatUint(o.seq, 10) + ": a unit name the launcher consumed for a launch the daemon never sent"}
	held, err := j.reg.Inhibitions()
	if err != nil {
		return false, err
	}
	for _, h := range held {
		if h.Key == in.Key && h.Reason == in.Reason && h.Launch != nil && *h.Launch == o.launch {
			j.logf("restart: the launch of %s stays pending and inhibited, as recorded", o)
			return true, nil
		}
	}
	if err := j.reg.Inhibit(in); err != nil {
		return false, fmt.Errorf("restart: the inhibition of the launch of %s was not written: %w", o, err)
	}
	key, launch := o.key, o.launch
	j.notices.Raise(homeclient.Disposition{Kind: homeclient.DispositionUnitWithoutRecord, Key: &key, Launch: &launch, Detail: in.Detail})
	j.logf("restart: the launcher consumed a unit name of the launch of %s: it stays pending and its key is inhibited", o)
	return true, nil
}

// launcherCode is the word of a launcher error that a log line may hold: a
// code of the broker's closed list, or a fixed word.
func launcherCode(err error) string {
	var ref *client.Refusal
	switch {
	case errors.As(err, &ref):
		return "refused " + SafeText(ref.Code)
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return "cancelled"
	case errors.Is(err, leadunit.ErrUnavailable):
		return "unavailable"
	}
	return "error"
}
