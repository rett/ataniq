package switcher

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"
)

// txn is one transaction being driven: its journal, and the releases it
// needs, opened and verified once, with the trust the journal names, when
// they are first needed.
type txn struct {
	j journal
	// resumed: driven by a later command than the one that began it; the
	// outcome is then kept for a retry of the same request to report.
	resumed bool
	cand    *release // the release switched to
	candErr error
	candSet bool
	fb      *release // the release current pointed at before, to go back to
	fbErr   error
	fbSet   bool
	owned   []*release // opened by the txn, closed by close
	// begun: decisions.inhibit is known to be there for this transaction.
	begun bool
	// requalify: the transaction was found in phase done (a reboot may
	// have come between its health check and its settling), so the
	// release current points at is reloaded, health checked and no-AI
	// checked again before the inhibit is removed (unless the journal
	// says that failed already: j.RequalifyFailed).
	requalify bool
	// incomplete: ah-switch boot qualified current again and its no-AI
	// check reported only notices and found no AI (see requalifyCurrent).
	// Kept in memory only: a crash before the outcome is owed qualifies
	// current again, which finds the same.
	incomplete bool
}

func (t *txn) close() {
	for _, r := range t.owned {
		r.Close()
	}
	t.owned = nil
}

func (t *txn) forward() bool { return t.j.Direction == DirForward }

// check is the no-AI check the transaction runs, as its journal says.
func (t *txn) check() checkRef { return checkRef{prog: t.j.CheckProgram, sum: t.j.CheckSHA256} }

// kind is how the transaction is named in a line.
func (t *txn) kind() string {
	if t.forward() {
		return "switch to"
	}
	return "rollback to"
}

// errNoFallback: the transaction has no earlier release to go back to.
var errNoFallback = errors.New("no earlier release")

// openStoredTree checks the protected tree and all its file hashes.
func (s *Switcher) openStoredTree(id ReleaseID) (*release, error) {
	b := &budget{lim: s.cfg.Limits, deadline: s.cfg.Now().Add(s.cfg.Limits.Time), now: s.cfg.Now}
	return openRelease(id, s.relRoot, id.Name, filepath.Join(s.base(), "releases", id.Name), s.entryTrusted, b)
}

// openVerified opens releases/<id> and verifies it as the switch policy and
// the transaction's trust say.
func (s *Switcher) openVerified(ctx context.Context, id ReleaseID) (*release, error) {
	rel, err := s.openStoredTree(id)
	if err != nil {
		return nil, err
	}
	if err := s.checkRelease(ctx, rel); err != nil {
		rel.Close()
		return nil, err
	}
	if err := s.checkProvenance(rel); err != nil {
		rel.Close()
		return nil, err
	}
	return rel, nil
}

// candidate is the transaction's release, verified.
func (s *Switcher) candidate(ctx context.Context, t *txn) (*release, error) {
	if !t.candSet {
		t.candSet = true
		id, _ := ParseID(t.j.ID)
		t.cand, t.candErr = s.openVerified(ctx, id)
		if t.cand != nil {
			t.owned = append(t.owned, t.cand)
		}
	}
	return t.cand, t.candErr
}

// fallback is the release current pointed at before the transaction,
// verified; errNoFallback when there was none.
func (s *Switcher) fallback(ctx context.Context, t *txn) (*release, error) {
	if !t.fbSet {
		t.fbSet = true
		if t.j.OldCurrent == "" {
			t.fbErr = errNoFallback
		} else {
			id, _ := s.targetID(t.j.OldCurrent)
			t.fb, t.fbErr = s.openVerified(ctx, id)
			if t.fb != nil {
				t.owned = append(t.owned, t.fb)
			}
		}
	}
	return t.fb, t.fbErr
}

// save writes the journal: every change of phase is durable before
// anything of the next phase is done.
func (s *Switcher) save(t *txn) error {
	if err := s.writeJournal(t.j); err != nil {
		return failf(CodeRecordFailed, "%s not written: %s", JournalFile, q(err.Error()))
	}
	return nil
}

// ensureLink makes the link name of opt/authority-host point at target, or
// removes it when target is empty, and syncs the folder either way: a link
// that already points there is only synced, so that a change a crash left
// visible but not durable becomes durable. The rename or the sync failing is
// an error: a link is only taken as moved once its folder is synced.
func (s *Switcher) ensureLink(name, target string) error {
	cur, ok, err := readLink(s.baseRoot, name)
	if err != nil {
		return err
	}
	switch {
	case target == "" && !ok, ok && cur == target:
		return syncLinkDir(s.baseRoot)
	case target == "":
		if err := s.baseRoot.Remove(name); err != nil {
			return err
		}
		return syncLinkDir(s.baseRoot)
	}
	return replaceLink(s.baseRoot, name, target)
}

// drive runs the transaction from its phase until it is settled (its
// outcome recorded and its journal removed) or cannot go on: a crash, or a
// step that left it unresolved, which keeps the journal for the next
// command. It returns the exit code and whether the transaction settled.
func (s *Switcher) drive(ctx context.Context, t *txn) (int, bool) {
	if err := s.ensureInhibit(t); err != nil {
		s.printf("result: unresolved: %s; %s stays in phase %s, and the next switch, rollback or recover resumes it", describe(err), JournalFile, t.j.Phase)
		return ExitFailed, false
	}
	if t.resumed && t.j.Phase == PhaseDone {
		t.requalify = true
	}
	for {
		var err error
		switch t.j.Phase {
		case PhasePackages:
			err = s.resumePackages(ctx, t)
		case PhaseLinks:
			err = s.putBack(ctx, t, "interrupted", failf(CodeInterrupted, "the %s %s was interrupted before it was activated", t.kind(), t.j.ID))
		case PhaseActivating:
			err = s.activate(ctx, t)
		case PhaseRestoring:
			err = s.restore(ctx, t)
		case PhaseStopping:
			err = s.stop(ctx, t)
		case PhaseDone:
			return s.settle(ctx, t)
		}
		if err != nil {
			if !errors.Is(err, errCrashed) {
				s.printf("result: unresolved: %s; %s stays in phase %s, and the next switch, rollback or recover resumes it", describe(err), JournalFile, t.j.Phase)
			}
			return ExitFailed, false
		}
	}
}

// fail sets the outcome of a failure at step.
func (t *txn) fail(step string, cause error) {
	t.j.FailedStep = step
	t.j.Error, t.j.Detail = codeOf(cause)
}

// note adds words to the outcome's detail.
func (t *txn) note(format string, args ...any) {
	if t.j.Detail != "" {
		t.j.Detail += "; "
	}
	t.j.Detail += fmt.Sprintf(format, args...)
}

// done ends the transaction with result: it is recorded next.
func (s *Switcher) done(t *txn, result string) error {
	t.j.Result = result
	t.j.Phase = PhaseDone
	if err := s.save(t); err != nil {
		return err
	}
	return s.crash(CrashDone)
}

// putBack is the resume of a links phase, and what a link that cannot be
// written in it leads to: current and previous are put back as the journal
// says they were (or removed where there was none), and synced; the
// counter stays used. Nothing was reloaded in that phase, but the host is
// not taken as it was: the transaction then goes back as a failed health
// check does (restoring: the candidate's services stopped, the earlier
// release reloaded and checked), or, with no earlier release, stops the
// decision services, so that it ends with decisions inhibited unless that
// release is qualified again.
func (s *Switcher) putBack(ctx context.Context, t *txn, step string, cause error) error {
	if err := s.ensureLink("current", t.j.OldCurrent); err != nil {
		return failf(CodeLinkFailed, "current not put back: %s", q(err.Error()))
	}
	if err := s.ensureLink("previous", t.j.OldPrevious); err != nil {
		return failf(CodeLinkFailed, "previous not put back: %s", q(err.Error()))
	}
	if err := s.crash(CrashPutBack); err != nil {
		return err
	}
	t.fail(step, cause)
	t.note("current and previous were put back")
	s.printf("back: current -> %s, previous -> %s", linkText(t.j.OldCurrent), linkText(t.j.OldPrevious))
	if t.j.OldCurrent == "" {
		return s.toStopping(ctx, t, ResultFailed)
	}
	t.j.Phase = PhaseRestoring
	if err := s.save(t); err != nil {
		return err
	}
	return s.crash(CrashRestoring)
}

func linkText(target string) string {
	if target == "" {
		return "none"
	}
	return q(target)
}

// activate is the activating phase: the links point at the new release
// (made so again, and synced, when resumed), its reload list runs and it
// must be healthy. A failure goes back (restoring), or stops the decision
// services when there is nothing to go back to.
func (s *Switcher) activate(ctx context.Context, t *txn) error {
	cand, err := s.candidate(ctx, t)
	if err != nil {
		// Only a resumed transaction gets here: the release was verified
		// before its links moved.
		return s.toRecovery(ctx, t, "interrupted", failf(CodeInterrupted, "the %s %s was interrupted and its release cannot be verified again: %s", t.kind(), t.j.ID, describe(err)))
	}
	prev := t.j.OldPrevious
	if t.j.OldCurrent != "" {
		prev = t.j.OldCurrent
	}
	if err := s.ensureLink("previous", prev); err != nil {
		return failf(CodeLinkFailed, "previous: %s", q(err.Error()))
	}
	if err := s.ensureLink("current", "releases/"+t.j.ID); err != nil {
		return failf(CodeLinkFailed, "current: %s", q(err.Error()))
	}
	if err := s.stopDeparting(ctx, t, false); err != nil {
		return err
	}
	t.j.CandidateUnits = cand.units
	if err := s.reload(ctx, cand.reloads); err != nil {
		return s.toRecovery(ctx, t, "reload", err)
	}
	if err := s.crash(CrashReload); err != nil {
		return err
	}
	if err := s.checkHealth(ctx, cand.health); err != nil {
		return s.toRecovery(ctx, t, stepNames[7], err)
	}
	if err := s.crash(CrashHealth); err != nil {
		return err
	}
	if err := s.postCheck(ctx, t.check(), cand); err != nil {
		t.j.Check = CheckFailed
		return s.toRecovery(ctx, t, stepNames[8], err)
	}
	t.j.Check = CheckPassed
	if err := s.crash(CrashPostCheck); err != nil {
		return err
	}
	if t.resumed {
		t.note("completed after an interruption")
	}
	return s.done(t, ResultOK)
}

// toRecovery ends the activation that failed at step: the transaction goes
// back to the old release (restoring), or, on a first switch, stops the
// decision services.
func (s *Switcher) toRecovery(ctx context.Context, t *txn, step string, cause error) error {
	n := 7
	switch step {
	case "reload":
		n = 6
	case stepNames[8]:
		n = 8
	}
	s.step(n, "FAILED: %s", describe(cause))
	t.fail(step, cause)
	if t.j.OldCurrent == "" {
		t.note("there is no earlier release to go back to, so current stays at %s", t.j.ID)
		return s.toStopping(ctx, t, ResultFailed)
	}
	return s.toRestoring(ctx, t)
}

// toRestoring saves the phase restoring, after an activation failed: the
// candidate's reload may have started its services. When the phase cannot
// be saved the transaction stays unresolved in the phase the journal
// still says, but its services are not left running: the stop list of the
// candidate (when it verifies) and the host's run first, under the lock,
// then the failure is reported. The next command resumes the phase.
func (s *Switcher) toRestoring(ctx context.Context, t *txn) error {
	durable := t.j.Phase
	t.j.Phase = PhaseRestoring
	if err := s.save(t); err != nil {
		t.j.Phase = durable
		s.printf("back: FAILED: %s; the services of %s are stopped before the failure is reported", describe(err), t.j.ID)
		s.stopUnrecorded(ctx, t)
		return err
	}
	return s.crash(CrashRestoring)
}

// stopUnrecorded stops the decision services of the transaction t whose
// next phase could not be recorded: the host's stop list, then the stop
// list of its release when that verifies. A failure of either is reported
// and changes nothing else: the journal still says what it said.
func (s *Switcher) stopUnrecorded(ctx context.Context, t *txn) {
	s.hostStopsFirst(ctx)
	if cand, err := s.candidate(ctx, t); err == nil {
		s.runStops(ctx, t.j.ID, cand.stops)
	} else {
		s.printf("stop: the stop list of %s is not run: it cannot be verified (%s)", t.j.ID, describe(err))
	}
}

// restore is the restoring phase: first the services of the transaction's
// release are stopped and checked using the host list followed by any
// verified release list. A failed departure stays retryable. Then
// the old release, verified as the transaction's trust says, is made
// current again with previous as it was, its own reload list runs, and it
// must be healthy and pass the no-AI check of its phase post on the host as
// it now is (the package step may have changed it). Anything of that
// failing, putting previous back included, is a failed recovery: the
// decision services are stopped.
func (s *Switcher) restore(ctx context.Context, t *txn) error {
	failed := func(format string, args ...any) error {
		t.note(format, args...)
		return s.toStopping(ctx, t, ResultFailedRecovery)
	}
	fb, err := s.fallback(ctx, t)
	if err != nil {
		s.printf("back: FAILED: the earlier release cannot be used: %s", describe(err))
		return failed("the earlier release cannot be used (%s)", describe(err))
	}
	if err := s.stopDeparting(ctx, t, true); err != nil {
		return err
	}
	if err := s.crash(CrashCandidateStopped); err != nil {
		return err
	}
	if err := s.ensureLink("current", t.j.OldCurrent); err != nil {
		t.j.RestoredHealth = "failed"
		return failed("going back failed: current: %s", q(err.Error()))
	}
	if err := s.ensureLink("previous", t.j.OldPrevious); err != nil {
		t.j.RestoredHealth = "failed"
		return failed("going back failed: previous: %s", q(err.Error()))
	}
	s.printf("back: current -> %s, previous -> %s", linkText(t.j.OldCurrent), linkText(t.j.OldPrevious))
	if err := s.crash(CrashRestoreLinks); err != nil {
		return err
	}
	t.j.OldUnits = fb.units
	if err := s.reload(ctx, fb.reloads); err != nil {
		t.j.RestoredHealth = "failed"
		return failed("going back failed: %s", describe(err))
	}
	if err := s.crash(CrashRestoreReload); err != nil {
		return err
	}
	if err := s.checkHealth(ctx, fb.health); err != nil {
		t.j.RestoredHealth = "failed"
		return failed("going back failed: %s", describe(err))
	}
	if err := s.crash(CrashRestoreHealth); err != nil {
		return err
	}
	if err := s.postCheck(ctx, t.check(), fb); err != nil {
		t.j.RestoredHealth = "failed"
		s.printf("back: FAILED: the no-AI check of %s: %s", fb.id.Name, describe(err))
		return failed("going back failed: the no-AI check of %s, phase post: %s", fb.id.Name, describe(err))
	}
	t.j.RestoredHealth = "ok"
	return s.done(t, ResultRolledBack)
}

// Only systemctl stop of a single named unit gives exit 5 this meaning.
func (s *Switcher) unitNotLoaded(argv []string, err error) bool {
	if len(argv) != 3 || argv[1] != "stop" || strings.HasPrefix(argv[2], "-") {
		return false
	}
	switch argv[0] {
	case "systemctl", filepath.Join(s.cfg.Root, "usr/bin/systemctl"), filepath.Join(s.cfg.Root, "bin/systemctl"):
		var failure *RunError
		return errors.As(err, &failure) && failure.Status == 5
	}
	return false
}

// runStops runs the stop commands cmds of list, every one whatever the
// others do, and returns the failures.
func (s *Switcher) runStops(ctx context.Context, list string, cmds [][]string) []string {
	var failures []string
	for _, c := range cmds {
		if _, err := s.cfg.Runner.Run(ctx, Command{Argv: c, Timeout: ReloadTimeout}); err != nil {
			if s.unitNotLoaded(c, err) {
				s.printf("stop: manager reported unit not loaded: %s", qargv(c))
				continue
			}
			s.printf("stop: FAILED: %s: %s", qargv(c), summary(err))
			failures = append(failures, list+": "+q(c[0])+": "+summary(err))
			continue
		}
		s.printf("stop: ran %s", qargv(c))
	}
	return failures
}

// stop is the stopping phase: the host's own stop list runs, then the stop
// lists of the transaction's release and of the old release, each one
// that can be verified (the host's list is what does not depend on that).
// Both inventories must be observed inactive or absent. On failure the
// journal stays here and the next command repeats the stops and checks.
func (s *Switcher) stop(ctx context.Context, t *txn) error {
	var failures []string
	run := func(list string, cmds [][]string) {
		failures = append(failures, s.runStops(ctx, list, cmds)...)
	}
	// The host's list, run once per command, first (it may have run
	// already, before anything that could fail: see hostStopsFirst).
	s.hostStopsFirst(ctx)
	failures = append(failures, s.hostStopsFailures...)
	cand, err := s.candidate(ctx, t)
	if err == nil {
		run(t.j.ID, cand.stops)
	} else {
		s.printf("stop: the stop list of %s is not run: it cannot be verified (%s)", t.j.ID, describe(err))
	}
	fb, err := s.fallback(ctx, t)
	if err == nil {
		run(fb.id.Name, fb.stops)
	} else if !errors.Is(err, errNoFallback) {
		s.printf("stop: the stop list of the earlier release is not run: it cannot be verified (%s)", describe(err))
	}
	if err := s.confirmStopped(ctx, t.j.ID, t.j.CandidateUnits); err != nil {
		failures = append(failures, describe(err))
	}
	if t.j.OldCurrent != "" {
		old, _ := s.targetID(t.j.OldCurrent)
		if err := s.confirmStopped(ctx, old.Name, t.j.OldUnits); err != nil {
			failures = append(failures, describe(err))
		}
	}
	if err := s.crash(CrashStopped); err != nil {
		return err
	}
	if len(failures) > 0 {
		t.j.StopFailures = boundDetail(fmt.Sprint(len(failures), " failed: ", joinFailures(failures)))
		if err := s.save(t); err != nil {
			return err
		}
		return failf(CodeStopFailed, "%d stop failure(s), so the decision services may still run (%s); run the command again once the cause is fixed, or ah-switch recover --services-stopped once they are stopped by hand", len(failures), joinFailures(failures))
	}
	t.j.Stopped = true
	t.j.StopFailures = ""
	return s.done(t, t.j.Result)
}

func joinFailures(f []string) string {
	out := ""
	for i, s := range f {
		if i > 0 {
			out += ", "
		}
		out += s
	}
	return boundDetail(out)
}

// settle is the done phase: the link folder is synced (a link is not taken
// as moved before that), the counter is made at least the transaction's
// when it was used, deploy.json records the outcome, and the transaction
// ends: healthy, the journal is renamed over decisions.inhibit and that
// is removed (see InhibitFile); otherwise the inhibit is rewritten with
// the outcome and the journal removed. Any of that failing keeps the
// journal (in the inhibit, after the rename), and the next command
// settles it again; the result is printed only once it is recorded. A
// transaction found in this phase that ended healthy is qualified again
// first (see requalifyCurrent): a reboot may have come since its health
// check.
func (s *Switcher) settle(ctx context.Context, t *txn) (int, bool) {
	unresolved := func(what string, err error) (int, bool) {
		s.step(9, "FAILED: %s: %s", what, q(err.Error()))
		s.printf("result: unresolved: the outcome (%s) is not recorded yet; %s stays, and the next switch, rollback or recover records it", t.j.Result, JournalFile)
		return ExitFailed, false
	}
	if err := syncLinkDir(s.baseRoot); err != nil {
		return unresolved("the link folder was not synced", err)
	}
	if t.j.CounterUsed {
		id, _ := ParseID(t.j.ID)
		if err := s.counterLogged(id); err != nil {
			return unresolved(CountersLog+" not written", err)
		}
		if err := s.highestAtLeast(t.j.Counter); err != nil {
			return unresolved(HighestFile+" not written", err)
		}
	}
	cur, curOK, err := readLink(s.baseRoot, "current")
	if err != nil {
		return unresolved("current cannot be read", err)
	}
	if t.requalify && t.healthy() && !t.j.RequalifyFailed {
		if err := s.stopDeparting(ctx, t, t.j.Result == ResultRolledBack); err != nil {
			return unresolved("departure stops before requalification", err)
		}
		if err := s.requalifyCurrent(ctx, t, cur, curOK); err != nil {
			if errors.Is(err, errCrashed) {
				return ExitFailed, false
			}
			return unresolved("the failed requalification was not journaled", err)
		}
	}
	// A reload may start shared units from the qualified target. Every
	// departing-only unit must still be inactive when decisions resume.
	if t.healthy() && !t.j.RequalifyFailed {
		departed, current := t.j.OldUnits, t.j.CandidateUnits
		if t.j.Result == ResultRolledBack {
			departed, current = current, departed
		}
		if err := s.checkInactive(ctx, departed, current); err != nil {
			return unresolved("departure after reload", err)
		}
	}
	rec, err := s.txnRecord(t, cur, curOK)
	if err != nil {
		return unresolved(DeployFile+" not written", err)
	}
	if err := s.writeRecord(&rec); err != nil {
		return unresolved(DeployFile+" not written", err)
	}
	// The outcome is owed before the journal goes, whichever command
	// settles it; only the owner's acknowledgement takes it back (a retry
	// of the same request reports it, see answerOwed), never the result
	// line below.
	owed, err := s.addOwed(rec, t.j.Direction, t.j.RequalifyFailed, t.incomplete)
	if err != nil {
		return unresolved(OwedFile+" not written", err)
	}
	if err := s.crash(CrashRecord); err != nil {
		return ExitFailed, false
	}
	if t.healthy() && !t.j.RequalifyFailed {
		// The journal goes into the inhibit, then the inhibit goes: the
		// one step that opens decisions (see InhibitFile). A failure
		// after the rename leaves the inhibit holding the journal, which
		// the next command settles.
		if err := s.stateRoot.Rename(JournalFile, InhibitFile); err != nil {
			return unresolved(JournalFile+" not renamed to "+InhibitFile, err)
		}
		held := func(what string, err error) (int, bool) {
			s.step(9, "FAILED: %s: %s", what, q(err.Error()))
			s.printf("result: unresolved: the outcome (%s) is recorded, but %s holds the journal and decisions stay inhibited; the next switch, rollback or recover qualifies current again and settles it", t.j.Result, InhibitFile)
			return ExitFailed, false
		}
		if err := syncRoot(s.stateRoot); err != nil {
			return held("the state folder was not synced", err)
		}
		if err := s.crash(CrashJournalMoved); err != nil {
			return ExitFailed, false
		}
		if err := removeFileIn(s.stateRoot, InhibitFile); err != nil {
			return held(InhibitFile+" not removed", err)
		}
		s.step(9, "decisions no longer inhibited: %s removed", InhibitFile)
	} else {
		if err := s.keepInhibit(t); err != nil {
			return unresolved(InhibitFile, err)
		}
		if err := s.crash(CrashInhibitKept); err != nil {
			return ExitFailed, false
		}
		if err := s.dropJournal(); err != nil {
			return unresolved(JournalFile+" not removed", err)
		}
	}
	if err := s.crash(CrashUnreported); err != nil {
		return ExitFailed, false
	}
	s.step(9, "recorded in %s; the outcome is owed until %s (the same request run again reports it)", q(filepath.Join(s.stateDir(), DeployFile)), ackCommand(owed))
	s.printResult(rec)
	if t.j.RequalifyFailed {
		s.emit("%s", requalifyFailedLine(rec.CurrentID, ackCommand(owed), "after the interruption"))
		return ExitFailed, true
	}
	if t.incomplete {
		s.emit("%s", incompleteLine(rec.CurrentID, ackCommand(owed), s.decisionsAfterIncomplete()))
	}
	if rec.Result == ResultOK {
		return ExitOK, true
	}
	return ExitFailed, true
}

// requalifyCurrent qualifies again the release current points at (cur),
// for a healthy transaction t found in phase done: between its health
// check and its settling the host may have rebooted, and a decision-capable
// service may then not run at all, or run from a start that nothing
// checked. That release, verified with the transaction's trust, runs its
// reload list, its health check and its post-activation no-AI check (on the
// host as it now is) again, decisions still inhibited (see qualifyAgain).
// When any of it fails (the release not verifying again included) the
// failure is handled as requalifyFailed says; t.j.RequalifyFailed is set
// and noted (a failed no-AI check also as the record's check) and
// journaled before the outcome is recorded, as it was decided, with
// decisions inhibited (see keepInhibit). The error is that journal not
// being written (or errCrashed, a test's crash): the transaction then
// stays unresolved.
func (s *Switcher) requalifyCurrent(ctx context.Context, t *txn, cur string, curOK bool) error {
	intro := fmt.Sprintf("reconcile: the %s %s was decided before an interruption; ", t.kind(), t.j.ID)
	units, checkFailed, err := s.qualifyAgain(ctx, t.check(), cur, curOK, intro)
	if err == nil {
		if cur == t.j.OldCurrent {
			t.j.OldUnits = units
		} else {
			t.j.CandidateUnits = units
		}
		return nil
	}
	if errors.Is(err, errCrashed) {
		return err
	}
	// At boot only an AI finding fails the qualification: a no-AI check
	// whose hits are all notices (see noaicheck.Hit.Class) leaves the
	// transaction as decided. Its outcome is owed marked incomplete, so
	// that status and the output say it; any other command passes it with
	// the notices printed (see postCheck).
	if s.boot && checkFailed && incompleteOnly(err) {
		if cur == t.j.OldCurrent {
			t.j.OldUnits = units
		} else {
			t.j.CandidateUnits = units
		}
		t.incomplete = true
		t.note("after the boot, the no-AI check of %s reported only notices and found no AI (%s)", linkText(cur), noAINotices)
		s.printf("boot: %s passed its reload list and health check, and its no-AI check reported only notices and found no AI (%s)", linkText(cur), noAINotices)
		return nil
	}
	t.j.RequalifyFailed = true
	if checkFailed {
		t.j.Check = CheckFailed
	}
	for _, n := range s.requalifyFailed(ctx, "after an interruption in phase done", cur, err) {
		t.note("%s", n)
	}
	return s.save(t)
}

// qualifyAgain runs, decisions still inhibited, the reload list, the health
// check and the post-activation no-AI check (the program check names) of
// the release current points at (cur), verified again as the switch's
// trust says, and returns the first failure; checkFailed says it was the
// no-AI check's (the release's units are returned with it). A test's crash (see crash) returns errCrashed. intro begins the line that says it runs. The verdict of an
// earlier post-activation check is never reused: the firewall and the
// listeners may have changed since.
func (s *Switcher) qualifyAgain(ctx context.Context, check checkRef, cur string, curOK bool, intro string) (units []string, checkFailed bool, err error) {
	if !curOK {
		return nil, false, failf(CodeStateInvalid, "current is missing")
	}
	id, err := s.targetID(cur)
	if err != nil {
		return nil, false, err
	}
	s.printf("%s%s runs its reload list, health check and no-AI check again before decisions are no longer inhibited", intro, id.Name)
	rel, err := s.openVerified(ctx, id)
	if err != nil {
		return nil, false, err
	}
	defer rel.Close()
	if err := s.reload(ctx, rel.reloads); err != nil {
		return nil, false, err
	}
	if err := s.crash(CrashRequalifyReload); err != nil {
		return nil, false, err
	}
	if err := s.checkHealth(ctx, rel.health); err != nil {
		return nil, false, err
	}
	if err := s.crash(CrashRequalifyHealth); err != nil {
		return nil, false, err
	}
	if err := s.postCheck(ctx, check, rel); err != nil {
		// The units are returned with the failure: an incomplete-only
		// result of the check at boot is not a failure (see Boot).
		return rel.units, true, err
	}
	return rel.units, false, nil
}

// requalifyFailed is what follows a requalification of current (cur) that
// failed with err, whichever command ran it: decisions stay inhibited, and
// since a service may run (from an activation before an interruption, from
// the boot or from the reload) the host's stop list runs. It returns the
// words the record of the failure carries: when it happened (when), what
// failed, and how the stop list ended.
func (s *Switcher) requalifyFailed(ctx context.Context, when, cur string, err error) []string {
	notes := []string{fmt.Sprintf("%s, %s did not pass its reload, health check and no-AI check again (%s); decisions stay inhibited", when, linkText(cur), describe(err))}
	s.hostStopsFirst(ctx)
	if len(s.hostStopsFailures) > 0 {
		notes = append(notes, fmt.Sprintf("the host's stop list failed (%s); the decision services may still run", joinFailures(s.hostStopsFailures)))
	} else {
		notes = append(notes, "the host's stop list ran")
	}
	return notes
}

// txnRecord is the record of the settled transaction t, current pointing
// at cur.
func (s *Switcher) txnRecord(t *txn, cur string, curOK bool) (Record, error) {
	last, _, err := s.readRecord()
	if err != nil {
		return Record{}, err
	}
	rec := Record{
		ID:              t.j.ID,
		Counter:         t.j.Counter,
		Mode:            t.j.TrustMode,
		Trust:           s.policy.Trust(),
		Rollback:        !t.forward(),
		Result:          t.j.Result,
		Check:           t.j.Check,
		FailedStep:      t.j.FailedStep,
		Error:           t.j.Error,
		Detail:          t.j.Detail,
		PackageSnapshot: last.PackageSnapshot,
		RestoredHealth:  t.j.RestoredHealth,
		Txn:             t.j.Txn,
		Requested:       t.j.Requested,
		RequestID:       requestID(t.j.Direction, t.j.ID),
		ServicesStopped: t.j.Stopped,
		CounterUsed:     t.j.CounterUsed,
		// The owner's last clearing of the inhibit, and last
		// acknowledgement, stay on record.
		InhibitClearedAt:    last.InhibitClearedAt,
		InhibitClearedAsked: last.InhibitClearedAsked,
		OutcomeAckedAt:      last.OutcomeAckedAt,
		OutcomeAckedAsked:   last.OutcomeAckedAsked,
		OutcomeAckedTxn:     last.OutcomeAckedTxn,
	}
	if t.j.OldCurrent != "" {
		id, _ := s.targetID(t.j.OldCurrent)
		rec.PreviousID = id.Name
	}
	if curOK {
		id, err := s.targetID(cur)
		if err != nil {
			return Record{}, err
		}
		rec.CurrentID = id.Name
		if id.Name == t.j.ID {
			rec.CurrentUnits = t.j.CandidateUnits
		} else if cur == t.j.OldCurrent {
			rec.CurrentUnits = t.j.OldUnits
		}
	}
	switch t.j.PackageState {
	case PackageDone:
		rec.PackageSnapshot = t.j.PackageTo
		rec.PackageState, rec.PackageFrom, rec.PackageTo, rec.PackageStatedAt = "", "", "", ""
	case PackageStarted, PackageUnknown:
		// Never the old snapshot nor the new: unknown until settled.
		rec.PackageState, rec.PackageFrom, rec.PackageTo = PackageUnknown, t.j.PackageFrom, t.j.PackageTo
	default:
		rec.PackageState, rec.PackageFrom, rec.PackageTo, rec.PackageStatedAt = last.PackageState, last.PackageFrom, last.PackageTo, last.PackageStatedAt
	}
	return rec, nil
}

// printResult prints the last line of a settled transaction, and says
// whether it was written.
func (s *Switcher) printResult(rec Record) error {
	cur := rec.CurrentID
	if cur == "" {
		cur = "none"
	}
	switch rec.Result {
	case ResultOK:
		return s.emit("result: ok; current -> %s", cur)
	}
	line := fmt.Sprintf("result: %s at %s; current -> %s", rec.Result, rec.FailedStep, cur)
	if rec.RestoredHealth != "" {
		line += "; health after going back: " + rec.RestoredHealth
	}
	if rec.ServicesStopped {
		line += "; the decision services are stopped"
	}
	return s.emit("%s", line)
}

// highestAtLeast writes highest-counter as n when it holds less: a counter
// that a switch attempted stays used.
func (s *Switcher) highestAtLeast(n uint64) error {
	cur, present, err := s.readHighest()
	if err == nil && present && cur >= n {
		return nil
	}
	return writeFileIn(s.stateRoot, HighestFile, []byte(fmt.Sprintf("%d\n", n)), 0o644)
}

// resumePackages is the resume of a packages phase: the transaction stopped
// before its links, so nothing but the package step was done. A package
// step that was started and is not known to be done leaves the host's
// package state unknown, once its process is known to have ended (see
// helperEnded); it is never taken as done or as not run. Either way the
// package step may have changed the host, which nothing checked since:
// the decision services are stopped, and decisions stay inhibited.
func (s *Switcher) resumePackages(ctx context.Context, t *txn) error {
	switch t.j.PackageState {
	case PackageDone:
		t.fail("interrupted", failf(CodeInterrupted, "the %s %s was interrupted before its links; the package step had brought the host to snapshot %s", t.kind(), t.j.ID, q(t.j.PackageTo)))
	default:
		if err := s.helperEnded(t.j.HelperPID, t.j.HelperStart); err != nil {
			return err
		}
		t.j.PackageState = PackageUnknown
		t.fail("interrupted", failf(CodePackageInterrupted, "the package step from %s to %s was interrupted", q(t.j.PackageFrom), q(t.j.PackageTo)))
		t.note("%s", describe(packageUnknownError(t.j.PackageFrom, t.j.PackageTo)))
	}
	return s.toStopping(ctx, t, ResultFailed)
}

// toStopping ends the transaction t with result, after the decision
// services are stopped (the stopping phase). The host's stop list runs
// first, before the phase is saved: a journal that cannot be written
// must not keep the decision services running. Then the phase is saved;
// when that fails the transaction is unresolved, and the next command
// runs the stops again.
func (s *Switcher) toStopping(ctx context.Context, t *txn, result string) error {
	t.j.Result = result
	t.j.Phase = PhaseStopping
	s.hostStopsFirst(ctx)
	if err := s.save(t); err != nil {
		return err
	}
	return s.crash(CrashStopping)
}

// now is the time as deploy.json records it.
func (s *Switcher) now() string { return s.cfg.Now().UTC().Format(time.RFC3339) }
