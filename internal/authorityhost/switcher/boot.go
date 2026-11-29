package switcher

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path/filepath"
	"strings"
	"time"
)

// DirBoot is the direction of the outcome a failed ah-switch boot owes
// (see Boot). It is no transaction's: no switch or rollback request is a
// retry of it, so every one is refused until the owner acknowledges it.
const DirBoot = "boot"

// bootReason is the reason of the inhibit ah-switch boot writes before it
// runs anything. An inhibit holding exactly this reason, with no journal
// open and no outcome owed under its run, is the mark of a boot that did
// not finish (see Boot).
const bootReason = "boot: decisions are refused from the boot until ah-switch boot has qualified current again"

// Boot runs ah-switch boot, which its unit runs at every boot (see
// deploy/authority-host/README.md, "Boot requalification"): after a
// reboot decisions stay refused until the host has been qualified since
// that boot.
//
// Under the lock, before anything is run, it writes decisions.inhibit as
// its own record (reason boot, the id of this run) when there is none and
// no journal is open, and takes over the inhibit of an earlier boot that
// did not finish (see unfinishedBoot), writing it again as this run's.
// While a journal is open it never writes its own record: the inhibit of
// a readable journal is the transaction's, written back first when it was
// removed (see guardJournal), and one that cannot be read gets a plain
// record no boot takes over (unreadableJournalReason, also written by
// guardJournal first). It then qualifies the
// release current points at again as a settling transaction does
// (qualifyAgain: verified with the switch policy's trust, then its reload
// list, its health check and its post-activation no-AI check), and
// removes that inhibit, still this run's, only when all of it passed. A
// failure (the policy that cannot be used and the release that does not
// verify included) is written into the inhibit first, then handled as a
// settling transaction's (requalifyFailed: the host's stop list runs),
// then added to owed.json with requalify_failed, and exits 1 (see
// bootFailed).
//
// Only a real AI finding fails the qualification at boot. The no-AI check
// is the last step of it, and every hit is a finding unless it is a note (an
// unlisted package) or a notice (an incomplete result the owner waived in
// the root-owned waiver file, naming its reason, its file and the sha256 of
// the bytes the check read from it: see noaicheck.Hit.Class). A check that exits
// noaicheck.ExitNoticeOnly has hits and none is a finding: boot does not
// stop decisions then, it reports the notices. It writes the result to
// owed.json as an outcome marked incomplete, which status shows, and lifts
// its inhibit (bootIncomplete). Any other incomplete result, one the owner
// did not waive, or waived for a file that changed since, is a finding and
// fails the qualification as an agent binary does, and so does the budget,
// time, entries, depth or input spent, which no waiver covers. The no-AI
// check has no other notice path: the switch has no seat notice of its own
// (the seat's notifier only sends the cards that wait), so owed.json, status
// and the output are it.
// The same holds where boot settles a transaction left open in phase done
// (bootSettle, through requalifyCurrent): a notice-only check leaves
// the transaction as decided and its outcome is owed marked incomplete; a
// finding fails it as before. Every other command, a forward switch, a
// rollback and a recovery, passes a notice-only check with the notices
// printed in its step line, and fails on a finding. If the crash of bootIncomplete leaves its
// inhibit beside the incomplete outcome, ack leaves the inhibit (see
// ackBootFailure), the outcome and status say decisions stay inhibited until
// the next boot qualifies current, which takes the record over; for any other
// inhibit they name it as found (decisionsAfterIncomplete).
//
// Any other inhibit stays exactly as found (a transaction's, a held
// journal, a failure, one waiting for the owner's inhibit-clear, one that
// cannot be read strictly): boot lifts nothing then. It settles an open
// journal through reconcile, as every command does (that transaction
// lifts the inhibit by its own rules), and prints what is owed. It never
// acknowledges anything, and its own qualification never writes
// deploy.json (the settlement of an open transaction records that
// transaction there, as in any command). Only a host where
// nothing was ever deployed (no current release, and none of what
// bootDeployed looks for) is refused with ExitNoRelease, nothing created or
// changed; a deployed host whose current is missing inhibits decisions
// and fails as any failed qualification does ("current is missing").
func (s *Switcher) Boot(ctx context.Context) int {
	if err := s.checkConfig(); err != nil {
		s.errorf("%v", err)
		return ExitUsage
	}
	if s.cfg.Dry || s.cfg.From != "" || s.cfg.Mode != "" || s.cfg.NoAICheck != "" {
		s.errorf("boot takes only --root and --allow-exec")
		return ExitUsage
	}
	s.boot = true
	// A policy that cannot be used is a failure of the qualification,
	// once decisions are inhibited; it never keeps them from being.
	code, usage, blocked := s.applyPolicy()
	if usage {
		return code
	}
	s.printf("ah-switch: boot (root %s)", q(s.cfg.Root))
	// The lock is taken without creating anything: a host where nothing
	// was deployed is left as it is.
	lk, code := s.lockWith(false, false)
	if lk == nil {
		return code
	}
	defer lk.release()
	defer s.closeRoots()
	if s.lockFile == nil {
		// No state folder, or no lock file in it: no switch ever took
		// the lock here.
		_, ok, err := s.bootCurrent()
		what := "current is there"
		if err == nil && !ok {
			what, err = s.bootDeployed()
			if err == nil && what == "" {
				return s.noRelease()
			}
		}
		if err == nil && s.stateRoot == nil {
			err = failf(CodeStateInvalid, "the state folder %s is missing although %s", q(s.stateDir()), what)
		}
		if err != nil && s.stateRoot == nil {
			s.printf("boot: FAILED: %s; nothing is run or changed", describe(err))
			return ExitFailed
		}
		if err != nil {
			// What cannot be read (current, the release folder, an
			// inhibit) proves nothing either way: in an intact state
			// folder the failure is the locked path's, once decisions
			// are inhibited (it reads the same again below).
			s.printf("boot: %s; the lock file is made and decisions are inhibited before this fails", describe(err))
		}
		// Something is deployed, or what is cannot be read, and the state
		// folder has no lock file: the lock file is made, as every switch
		// makes it.
		s.closeRoots()
		if lk, code = s.lockWith(false, true); lk == nil {
			return code
		}
		defer lk.release()
	}
	s.guardJournal()
	s.stopsOwed(ctx)
	_, open, jerr := s.readJournal()
	in, settling, there, ierr := s.readInhibit()
	cur, curOK, cerr := s.bootCurrent()
	pending := jerr != nil || open || settling != nil
	if !pending && cerr == nil && !curOK {
		// No current: nothing deployed, or a deployed host whose current
		// is missing, which fails below once decisions are inhibited.
		what, err := s.bootDeployed()
		if err == nil && what == "" {
			return s.noRelease()
		}
		cerr = err
		if err == nil {
			cerr = failf(CodeStateInvalid, "current is missing although %s", what)
		}
	}
	run, mine, ok := s.bootInhibit(in, there, ierr, pending)
	if !ok {
		return ExitFailed
	}
	if mine {
		if err := s.crash(CrashBootInhibit); err != nil {
			return ExitFailed
		}
	}
	if pending {
		return s.bootSettle(ctx, blocked)
	}
	if !mine {
		s.printOwed()
		s.emit("result: decisions stay inhibited: %s was there before this boot and stays as found; look at the host (ah-switch status), then switch, or run ah-switch inhibit-clear --asked WORDS", InhibitFile)
		return ExitFailed
	}
	err := blocked
	if err == nil {
		err = cerr
	}
	if err == nil {
		err = s.openReleases()
	}
	if err == nil {
		_, _, err = s.qualifyAgain(ctx, checkRef{}, cur, curOK, "boot: since the boot, ")
	}
	if errors.Is(err, errCrashed) {
		return ExitFailed
	}
	// The no-AI check is the last step of the qualification, so its status
	// says the reload and the health check passed. A check that exited
	// noaicheck.ExitNoticeOnly (hits, none of them a finding) is not a
	// failure at boot, and the other statuses but 0 are; boot is the one
	// command that owes the notices (see postCheck).
	var incomplete error
	if incompleteOnly(err) {
		incomplete, err = err, nil
	}
	if err != nil {
		return s.bootFailed(ctx, run, cur, err)
	}
	if err := s.crash(CrashBootQualified); err != nil {
		return ExitFailed
	}
	if incomplete != nil {
		return s.bootIncomplete(run, cur)
	}
	return s.bootLift(run, cur, false)
}

// bootCurrent reads where current points; ok is false when opt/authority-host
// or current is missing: nothing is deployed.
func (s *Switcher) bootCurrent() (cur string, ok bool, err error) {
	base, err := s.openTrusted(BaseDir, false)
	if errors.Is(err, fs.ErrNotExist) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	defer base.Close()
	return readLink(base, "current")
}

// bootDeployed says what shows that something was deployed on a host
// whose current is missing, "" when nothing does: deploy.json or a
// journal (open in txn.json, or held by decisions.inhibit) in the state
// folder, or any entry of opt/authority-host/releases (a release, or the
// staging folder of an import). Such a host is not one where nothing is
// deployed: its current is missing. err is what cannot be read (a
// decisions.inhibit that cannot be read included, which may hold a
// journal), which proves nothing either way.
func (s *Switcher) bootDeployed() (string, error) {
	if s.stateRoot != nil {
		for _, name := range []string{DeployFile, JournalFile} {
			_, err := s.stateRoot.Lstat(name)
			if err == nil {
				return name + " is there", nil
			}
			if !errors.Is(err, fs.ErrNotExist) {
				return "", err
			}
		}
		// An inhibit that cannot be read may hold a journal (one that
		// fails its trust check): that proves nothing either way, and is
		// never taken for a host with nothing deployed.
		_, settling, _, err := s.readInhibit()
		if err != nil {
			return "", err
		}
		if settling != nil {
			return InhibitFile + " holds a journal", nil
		}
	}
	rel, err := s.openTrusted(filepath.Join(BaseDir, "releases"), false)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	defer rel.Close()
	d, err := rel.Open(".")
	if err != nil {
		return "", err
	}
	defer d.Close()
	names, err := d.Readdirnames(1)
	if len(names) > 0 {
		return fmt.Sprintf("releases/%s is there", q(names[0])), nil
	}
	if err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	return "", nil
}

// noRelease is the refusal of boot on a host where nothing was ever
// deployed: nothing is run, created or changed, decisions.inhibit
// included.
func (s *Switcher) noRelease() int {
	s.printf("boot: refused: there is no current release, no release folder, no %s and no transaction open (nothing is deployed): nothing is qualified, run or changed, and %s is left as found", DeployFile, InhibitFile)
	s.printf("boot: no decision-capable service runs without a release, since each comes with one; the decision guard answers by the state folder alone: it refuses while that folder is missing or %s is there, and allows otherwise", InhibitFile)
	return ExitNoRelease
}

// unfinishedBoot reports whether the inhibit in is the record of an
// earlier boot that did not finish: exactly the record boot writes (read
// strictly; each of its fields as boot writes it: the reason bootReason,
// a run id, the time in UTC as now writes it), with no journal open and
// no outcome owed under its run. Such
// a boot died after it inhibited decisions and before its failure was
// recorded or the inhibit lifted; nothing but that boot changed since it
// found no inhibit, so this boot does what it did, from the start.
func (s *Switcher) unfinishedBoot(in inhibit, pending bool) bool {
	if pending || in.Reason != bootReason || !txnPattern.MatchString(in.Txn) || !bootTime(in.Time) {
		return false
	}
	owed, err := s.readOwed()
	if err != nil {
		return false
	}
	for _, o := range owed {
		// An incomplete outcome is not a failure: the boot that owes it
		// qualified current, and a crash before it lifted the inhibit left
		// this record, which the next boot takes over.
		if o.Txn == in.Txn && !o.Incomplete {
			return false
		}
	}
	return true
}

// bootTime reports whether t is a time as boot writes it (see now):
// RFC 3339, in UTC, to the second.
func bootTime(t string) bool {
	parsed, err := time.Parse(time.RFC3339, t)
	return err == nil && parsed.UTC().Format(time.RFC3339) == t
}

// bootInhibit makes sure decisions are inhibited before boot runs
// anything: with no journal pending, it writes this run's record when
// there is no inhibit, or when the inhibit is an unfinished boot's, and
// leaves any other as found. With a journal pending (open, held or
// unreadable) the inhibit is never this run's: one there stays as found,
// and when none is there (guardJournal could not write it) a plain record
// is written that no boot takes over, as guardJournal writes it beside a
// journal that cannot be read. mine says the inhibit is this run's (run); ok false is a failure,
// said.
func (s *Switcher) bootInhibit(in inhibit, there bool, ierr error, pending bool) (run inhibit, mine, ok bool) {
	switch {
	case ierr != nil:
		s.printf("boot: %s is there and cannot be read strictly (%s); it stays as found", InhibitFile, describe(ierr))
		return inhibit{}, false, true
	case there && !s.unfinishedBoot(in, pending):
		s.printf("boot: decisions are inhibited (%s) since %s, set by transaction or boot run %s: %s; it stays as found: ah-switch boot lifts only the inhibit it wrote itself", InhibitFile, q(in.Time), q(in.Txn), q(in.Reason))
		return inhibit{}, false, true
	case there:
		s.printf("boot: %s is the record of an earlier ah-switch boot (run %s, since %s) that did not finish; this boot takes it over and qualifies current from the start", InhibitFile, q(in.Txn), q(in.Time))
	case pending:
		id, err := newTxnID()
		if err == nil {
			err = s.writeInhibit(inhibit{Txn: id, Reason: unreadableJournalReason, Time: s.now()})
		}
		if err != nil {
			s.printf("boot: FAILED: %s not written: %s; nothing is run, and decisions are NOT inhibited", InhibitFile, q(err.Error()))
			return inhibit{}, false, false
		}
		s.printf("boot: decisions inhibited (%s, run %s) for the transaction still open; no boot takes this record over", InhibitFile, id)
		return inhibit{}, false, true
	}
	id, err := newTxnID()
	if err == nil {
		run = inhibit{Txn: id, Reason: bootReason, Time: s.now()}
		err = s.writeInhibit(run)
	}
	if err != nil {
		state := "decisions are NOT inhibited"
		if there {
			state = "the earlier record stays, and decisions stay inhibited"
		}
		s.printf("boot: FAILED: %s not written: %s; nothing is run, and %s", InhibitFile, q(err.Error()), state)
		return inhibit{}, false, false
	}
	s.printf("boot: decisions inhibited (%s, run %s) before anything runs", InhibitFile, run.Txn)
	return run, true, true
}

// bootSettle settles the transaction left open, through reconcile as any
// command does, and lifts nothing itself: the transaction removes the
// inhibit only when it ends healthy, having qualified its release in this
// command, since this boot. It prints what is owed, and fails unless
// decisions are no longer inhibited.
func (s *Switcher) bootSettle(ctx context.Context, blocked error) int {
	s.printf("boot: a transaction is still open; it is settled as any command settles it, and ah-switch boot lifts nothing itself")
	code := ExitOK
	if blocked != nil {
		code = s.stopFirst(ctx, blocked, false)
	} else if c, done := s.openBase(); done {
		code = c
	} else if c, halt := s.reconcile(ctx, false); halt {
		code = c
	}
	s.printOwed()
	if _, _, there, err := s.readInhibit(); there || err != nil {
		s.printf("boot: decisions stay inhibited (%s): look at the host (ah-switch status)", InhibitFile)
		return ExitFailed
	}
	if code != ExitOK {
		return ExitFailed
	}
	s.printf("boot: decisions are no longer inhibited: the transaction ended healthy, its release qualified since the boot")
	return ExitOK
}

// bootFailed ends a boot whose qualification of current (cur) failed with
// cause. The failure is made durable first: this run's inhibit is
// rewritten with it, a record no later boot takes over (see
// unfinishedBoot), before anything else is done. Then it is handled as a
// settling transaction's failure (the host's stop list runs, see
// requalifyFailed), then owed with requalify_failed. A crash after the
// rewrite never loses the inhibit or its failure, and an ack of the
// outcome owed leaves a record no boot lifts; one before or during the
// stop list (a kill at the unit's time limit included) loses that stop
// list too, which nothing resumes: the services the reload started may
// still run, refusing decisions while the inhibit is there, until the
// owner stops them by hand or a switch ends healthy. When the rewrite fails, the
// run's own record stays and the failure is still owed, which keeps a
// later boot from taking that record over; the ack of that outcome
// rewrites the record with the failure before anything else, and refuses
// when it cannot (see ackBootFailure).
func (s *Switcher) bootFailed(ctx context.Context, run inhibit, cur string, cause error) int {
	s.printf("boot: FAILED: %s", describe(cause))
	kept := inhibit{Txn: run.Txn, Reason: bootFailedReason(cur, describe(cause)), Time: s.now()}
	keptErr := s.writeInhibit(kept)
	if keptErr != nil {
		s.printf("boot: FAILED: %s not rewritten with the failure: %s; it stays as this boot wrote it, decisions stay inhibited, and the failure is owed under its run", InhibitFile, q(keptErr.Error()))
	} else if err := s.crash(CrashBootKept); err != nil {
		return ExitFailed
	}
	notes := s.requalifyFailed(ctx, "after the boot", cur, cause)
	if err := s.crash(CrashBootFailed); err != nil {
		return ExitFailed
	}
	id := ""
	if rid, err := s.targetID(cur); err == nil && cur != "" {
		id = rid.Name
	}
	o := owedOutcome{
		Txn:             run.Txn,
		RequestID:       requestID(DirBoot, id),
		Direction:       DirBoot,
		Requested:       DirBoot,
		ID:              id,
		CurrentID:       id,
		Result:          ResultFailed,
		FailedStep:      DirBoot,
		Detail:          boundDetail(strings.Join(notes, "; ")),
		Time:            s.now(),
		RequalifyFailed: true,
	}
	owed, err := s.addOwedOutcome(o)
	if err != nil {
		s.printf("boot: FAILED: %s not written: %s; %s holds the failure, and decisions stay inhibited", OwedFile, describe(err), InhibitFile)
		return ExitFailed
	}
	if err := s.crash(CrashBootOwed); err != nil {
		return ExitFailed
	}
	s.printf("boot: the failure is owed until %s; decisions stay inhibited (%s)", ackCommand(owed), InhibitFile)
	s.reportOwed(o, ackCommand(owed))
	return ExitFailed
}

// bootFailedReason is the reason of the record a failed boot leaves:
// current (cur, where the link points) did not pass, or, with no current
// (cur empty), nothing was qualified, and why. It starts "boot: after the
// boot, ", which no boot takes over (see unfinishedBoot).
func bootFailedReason(cur, why string) string {
	what := nothingQualified
	if cur != "" {
		what = q(cur) + " did not pass its reload, health check and no-AI check again"
	}
	return boundDetail(fmt.Sprintf("boot: after the boot, %s (%s)", what, why))
}

// ackBootFailure is what ack does first, before it records or removes
// anything of the outcomes owed: when decisions.inhibit is still the own
// record of a boot (bootReason) whose failure is owed under its run (that
// boot could not rewrite it with the failure, see bootFailed), the record
// is rewritten as that failure, as bootFailed would have written it, so
// that no later boot takes it over once the outcome is acknowledged. An
// incomplete outcome (owedOutcome.Incomplete) is skipped: it is no failure.
// rewrote says it was; err is a write that failed, and the ack must then
// acknowledge nothing.
func (s *Switcher) ackBootFailure(owed []owedOutcome) (run string, rewrote bool, err error) {
	in, settling, _, rerr := s.readInhibit()
	if rerr != nil || settling != nil || in.Reason != bootReason {
		return "", false, nil
	}
	for _, o := range owed {
		// An incomplete outcome is no failure: the inhibit it may sit
		// beside (a crash of bootIncomplete) stays the boot's own record,
		// which the next boot takes over and qualifies again.
		if o.Direction != DirBoot || o.Txn != in.Txn || o.Incomplete {
			continue
		}
		cur := ""
		if o.CurrentID != "" {
			cur = "releases/" + o.CurrentID
		}
		if err := s.writeInhibit(inhibit{Txn: in.Txn, Reason: bootFailedReason(cur, o.Detail), Time: s.now()}); err != nil {
			return in.Txn, false, err
		}
		return in.Txn, true, nil
	}
	return "", false, nil
}

// noAINotices is the words of a no-AI check that reported only notices, in
// the outcome owed and the output: the program's exit status and what it
// means. No hit is written (a switch never records the check's output): the
// owner runs the check by hand to see them.
const noAINotices = "exit status 3: notices only, no finding; run ah-noaicheck --phase post by hand to see them"

// bootIncomplete ends a boot whose current (cur) passed its reload list and
// its health check, and whose no-AI check exited
// noaicheck.ExitNoticeOnly: it could not see a place that the owner waived
// (an environment source it cannot resolve in a profile he read, whose
// sha256 his waiver line pins) or found a package that is not listed, and
// none of its hits is a finding (see noaicheck.Hit.Class).
// Only a finding stops decisions at boot, so this boot lifts its
// inhibit, after it wrote the incomplete outcome to owed.json (direction
// boot, result ok, incomplete): status and the next switch's refusal show
// it, and the owner acknowledges it with ack once he has looked at the
// notices. The switch has no seat notice path of its own (the seat's
// notifier only sends the cards that wait), so owed.json, status and this
// output are the notice; none is invented. The outcome is written
// first: a crash before it keeps the inhibit, and a later boot takes it over
// and qualifies again; one after it leaves the same inhibit and an
// incomplete outcome owed under its run, which a later boot also takes over
// (see unfinishedBoot). Not being able to write owed.json keeps decisions
// inhibited, as any failure of a boot does.
func (s *Switcher) bootIncomplete(run inhibit, cur string) int {
	id := ""
	if rid, err := s.targetID(cur); err == nil && cur != "" {
		id = rid.Name
	}
	s.printf("boot: %s passed its reload list and health check, and its no-AI check reported only notices and found no AI (%s)", id, noAINotices)
	o := owedOutcome{
		Txn:        run.Txn,
		RequestID:  requestID(DirBoot, id),
		Direction:  DirBoot,
		Requested:  DirBoot,
		ID:         id,
		CurrentID:  id,
		Result:     ResultOK,
		Detail:     boundDetail(fmt.Sprintf("after the boot, the no-AI check of %s reported only notices and found no AI (%s)", id, noAINotices)),
		Time:       s.now(),
		Incomplete: true,
	}
	if _, err := s.addOwedOutcome(o); err != nil {
		s.printf("boot: FAILED: %s not written: %s; the incomplete result is not recorded, so decisions stay inhibited (%s)", OwedFile, describe(err), InhibitFile)
		return ExitFailed
	}
	if err := s.crash(CrashBootIncomplete); err != nil {
		return ExitFailed
	}
	return s.bootLift(run, cur, true)
}

// bootLift removes the inhibit of this run, run, once current (cur) was
// qualified again: it must still be exactly what this run wrote.
// incomplete says its no-AI check reported only notices (see bootIncomplete).
func (s *Switcher) bootLift(run inhibit, cur string, incomplete bool) int {
	in, _, there, err := s.readInhibit()
	if err != nil || !there || in != run {
		s.printf("boot: FAILED: %s is no longer the record this boot wrote; it is left as it is, and nothing is lifted", InhibitFile)
		return ExitFailed
	}
	if err := removeFileIn(s.stateRoot, InhibitFile); err != nil {
		s.printf("boot: FAILED: %s not removed: %s; decisions stay inhibited", InhibitFile, q(err.Error()))
		return ExitFailed
	}
	if err := s.crash(CrashBootLifted); err != nil {
		return ExitFailed
	}
	s.printf("boot: decisions no longer inhibited: %s removed", InhibitFile)
	if incomplete {
		// Only now, with the inhibit gone: until it was lifted decisions
		// were stopped, and a boot that crashed or could not lift says so.
		s.printf("boot: decisions are not stopped: the no-AI check reported only notices")
	}
	s.printOwed()
	id, _ := s.targetID(cur)
	if incomplete {
		s.emit("result: ok; current -> %s, qualified since the boot; its no-AI check reported only notices, which are owed until the owner acknowledges them (see the line above and ah-switch status)", id.Name)
		return ExitOK
	}
	s.emit("result: ok; current -> %s, qualified since the boot", id.Name)
	return ExitOK
}

// printOwed prints the outcomes owed, as status shows them, and leaves
// them owed: while a transaction may still be open (its journal in
// txn.json, held by the inhibit, or one that cannot be read, a
// decisions.inhibit that cannot be read included, which may hold one) an
// outcome owed is not final, and no ack command is printed for it (see
// owedStatus).
func (s *Switcher) printOwed() {
	_, open, jerr := s.readJournal()
	_, settling, _, ierr := s.readInhibit()
	lines, err := s.owedStatus(open || jerr != nil || settling != nil || ierr != nil)
	if err != nil {
		s.printf("boot: %s cannot be read: %s", OwedFile, describe(err))
		return
	}
	for _, line := range lines {
		s.printf("boot: %s", line)
	}
}
