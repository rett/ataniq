package intake

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"ataniq/internal/exchange/gitenv"
	"ataniq/internal/exchange/leadtext"
	"ataniq/internal/exchange/sandboxplan"
)

// Errors of [Integrate]. Test them with errors.Is.
var (
	// ErrNotVerified means that the newest verification record for the tip
	// is missing, or is not a clean pass. A later failed run withdraws an
	// earlier pass. Another run may bring the pass that is missing.
	ErrNotVerified = errors.New("intake: the tip has no passing verification")
	// ErrCheckFailed means that a check of the policy failed on the files of
	// the tip ([VerificationRecord.FinalFailure]), on this commit or another
	// with the same tree. It is final: no later run of the same policy takes
	// it back, so this is not an [ErrNotVerified]. Nothing was moved and no
	// record was written. Only an intake under a policy has this error.
	ErrCheckFailed = errors.New("intake: a check of the policy failed on these files, and that is final")
	// ErrNotOrdinary means that an integration asked for with [FormOrdinary]
	// is not one: its review is not the strict one, its sign-off names a
	// path, or the fresh review flags a path. Nothing was moved and no record
	// was written.
	ErrNotOrdinary = errors.New("intake: the change is not an ordinary one")
	// ErrMoved means that the lead branch or the upstream branch is not
	// where the owner looked when the sign-off was made, or that the
	// upstream branch moved while the integration was under way. The
	// integration has moved nothing, and wrote no record: the lead branch
	// or the digest is not the signed one, or the update of the upstream
	// branch was refused or failed and the upstream branch was then found at
	// neither the base nor the tip, at the tip put there by another writer,
	// or gone. Only the update itself, ended unclearly, can find the
	// upstream branch at the tip and record the move: see [ErrRecovered].
	ErrMoved = errors.New("intake: a branch moved after the sign-off")
	// ErrOutcomeUnknown means that the update of the upstream branch ended
	// unclearly (a time-out, a cancel, a kill, or an error after git had
	// prepared the transaction) and the branch could not be read afterwards:
	// it may have moved, and no record was written. The owner must look at
	// the branch and decide.
	ErrOutcomeUnknown = errors.New("intake: the update ended unclearly and the outcome is unknown")
	// ErrRecovered is matched by the error that [Integrate] returns together
	// with a complete record: the update of the upstream branch ended
	// unclearly (a time-out, a cancel, a kill, or an error after git had
	// prepared the transaction), the branch was then found at the tip, and
	// the intake is recorded. It is a warning, as [ErrNotSynced] is: the
	// branch has moved and the record is written. The error also wraps the
	// error of the update. It cannot be told whether this call or another
	// writer put the branch at the tip; the record is of a move that is
	// there.
	ErrRecovered = errors.New("intake: the update ended unclearly; the branch is at the tip and the intake is recorded")
	// ErrNothingToIntegrate is matched by the error of an integration whose
	// lead branch is at the target already.
	ErrNothingToIntegrate = errors.New("nothing to integrate")
	// ErrRecordMissing is matched by a *[RecordError].
	ErrRecordMissing = errors.New("intake: the branch moved but its record is missing")
)

// RecordError is returned when the upstream branch was moved and the intake
// record could not be written. The branch has moved and the record is
// missing. Record holds the record's content, so that it can be written again
// by hand; [Integrate] returns it as its first result too.
type RecordError struct {
	Record IntakeRecord
	Err    error
}

// Error says what happened and what is missing. It holds object ids and
// escaped ref names.
func (e *RecordError) Error() string {
	return fmt.Sprintf("intake: the branch %s moved from %s to %s but the intake record could not be written (the record is missing): %v",
		leadtext.Escape(e.Record.TargetRef), e.Record.Base, e.Record.Tip, e.Err)
}

// Unwrap returns the write error.
func (e *RecordError) Unwrap() error { return e.Err }

// Is matches [ErrRecordMissing].
func (e *RecordError) Is(target error) bool { return target == ErrRecordMissing }

// IntegrateRequest is one integration.
type IntegrateRequest struct {
	// Project is the name of the project ([sandboxplan.ValidName]). Only
	// verification records of this project count.
	Project string
	// Review names what to review: BaseRef is the target branch
	// refs/heads/<target>, TipRef the lead branch under refs/leads/.
	Review Request
	// SignOff is what the owner signed.
	SignOff SignOff
	// Store receives the intake record, so one that is read-only is refused
	// before anything is inspected. It holds the verification records too
	// when Verifications is nil. It should come from [OpenStore], unless the
	// readers of the folder are trusted with this: in a folder of
	// [OpenStoreForReaders] a reader can take the lock between the check of
	// step 4 of [Integrate] and the write, and then the branch has moved and
	// its record is missing (a *[RecordError], [ErrRecordMissing]).
	Store *Store
	// Verifications, when set, is where the verification records are read,
	// for example a folder of the account that runs the checks, opened with
	// [OpenStoreReadOnly]. Integrate never writes there. A pass counts from
	// this store alone, and it is the word of the account that owns the
	// folder. A failed check of the policy counts from both: Store can hold
	// the records of a time when one account did everything. The intake
	// record then holds the owner of this folder
	// ([IntakeRecord.VerificationOwner]).
	Verifications *Store
	// Now gives the time of the record. Nil means time.Now.
	Now func() time.Time
	// Form and PolicyDigest are written into the intake record: the form of
	// the intake ([FormOrdinary] or [FormOwner]) and the digest of the
	// project's policy it was made under, a lower-case hex SHA-256. Both are
	// empty for an intake without a policy, or both are set; PolicyDigest
	// must then equal Review.OrdinaryID, the name of the list the review was
	// judged by, and PlanDigest must be set. A value that is not well formed
	// is refused before anything is done. The newest verification record must
	// name the same policy ([VerificationRecord.PolicyDigest]), else
	// [ErrNotVerified]: a pass made without the policy, or under another one,
	// does not count, even with the same gates. No record of the project, in
	// Verifications or in Store, may be a failed check of that policy on the
	// files of the tip, else [ErrCheckFailed], in both forms. Integrate holds
	// FormOrdinary to
	// what it says, as far as the review shows it: Review.Strict must be set,
	// SignOff.Paths must be empty and the fresh review must flag nothing, else
	// [ErrNotOrdinary]. The bounds of a small change and the targets are the
	// policy's verdict, which the caller asks for. FormOwner adds no check.
	Form, PolicyDigest string
	// PlanDigest, when set, is the [verify.PlanDigest] that the newest
	// verification record must have (the policy's gates): a newest record
	// with another plan is [ErrNotVerified], even when it passed. Empty keeps
	// the rule that any clean pass counts, whatever gates it ran. Integrate
	// checks it on the record it reads itself, so the gates are held by the
	// call that moves the target.
	PlanDigest string

	// afterChecks, when set, is called after every check and before the
	// target is moved. Tests use it to move a ref at that moment.
	afterChecks func()
}

// Integrate moves the upstream branch to the tip of the lead branch, if the
// owner signed off this very review and the tip was verified, and records it.
// It is step 5 of the reviewed intake. In order:
//
//  1. It inspects again, with a fresh [Inspect] of req.Review, which reads
//     the refs as they are now. A tip that does not contain the target is
//     refused with a *[NotFastForwardError], which here also matches
//     [ErrMoved]: a review that was signed had a target that the tip
//     contained. A target that does not exist is [ErrNoRef]; this function
//     never creates a branch.
//  2. The fresh review's tip and digest must equal the sign-off's, else
//     [ErrMoved]; the error names the old and the new commit ids.
//  3. [Review.CheckSignOff] must pass. With [FormOrdinary] the fresh review
//     must flag no path, whatever the sign-off names, else [ErrNotOrdinary];
//     that a review of this form is strict and its sign-off names no path is
//     checked before step 1.
//  4. req.Store must be able to take a record: its lock can be had, its folder
//     can be listed and the newest name in it has a valid time, else an error
//     that matches [ErrStore]. The lock is released at once, so that a run that
//     is just recording a failure still can; another process can therefore
//     take it before step 6. Right before step 5 the intake record, whole but
//     for its time, must be well formed and not longer than 1 MiB, the most
//     that is read (it holds the verification record, whose text can grow when
//     it is written anew), and the folder is listed again.
//     With req.PolicyDigest, no verification record of the project may be a
//     failed check of that policy on the files of the tip, whatever came
//     after it, whichever commit with the same tree it was made for and
//     whatever its mode, else [ErrCheckFailed] ([Store.FailedCheck]). With
//     req.Verifications it is looked for there and in req.Store, and one in
//     either is final. Then the newest verification record for this project
//     and tip must be a clean pass, else [ErrNotVerified]. It is read from
//     req.Verifications if that is set, and a pass in req.Store then counts
//     for nothing. A verification record that cannot be read stops the
//     integration, in each store that is looked in: without req.PolicyDigest
//     those in req.Store are not opened when req.Verifications is set.
//     Without req.PlanDigest any
//     passing record for the project and the tip counts, whatever gates it
//     ran; with it, the newest record must have that plan, else
//     [ErrNotVerified]; with req.PolicyDigest it must also have been made
//     under that policy, else [ErrNotVerified]. For the pass only the newest
//     record is looked at, so a later run made without the policy takes the
//     place of an earlier pass under it. In merge mode
//     only a merge-mode record counts, one whose merge is the tip and whose
//     base is the review's base, the tip the target is at; a lead-mode
//     record of the same commit id, and a merge record made against
//     another base, are no evidence and are not counted at all. The gates that
//     were run are in the returned record (Verification.Gates and
//     Verification.PlanDigest), and the command that calls Integrate must
//     show them to the owner before the sign-off, with the review output,
//     and after it, with the result.
//  5. The target is moved with one compare-and-swap, git update-ref with the
//     old value being the base the review saw, in one transaction on standard
//     input. No reflog message is written: the intake record is the record.
//     The update is refused when the target is no longer at the base. A
//     status of git that comes without "prepare: ok" on its standard output
//     is such a refusal, or another failure before the commit: this call has
//     moved nothing and writes no record, even when the target is found at
//     the tip afterwards, because another writer put it there (a second
//     integration of the same sign-off, for one). The error is [ErrMoved]
//     when the target is no longer at the base, and the status of git when
//     it still is. Only an update that ended unclearly, with a time-out, a
//     cancelled context, a kill, or an error after "prepare: ok", may have
//     been committed. The target is then read again, on a context of its own
//     with a short time limit. At the base: nothing moved, and the error is
//     the original one. At the tip: the branch moved. The record is written
//     as in step 6, and the error that [Integrate] returns with it matches
//     [ErrRecovered] and wraps the error of the update; this cannot be told
//     apart from the same tip put there by someone else after the
//     inspection, and a record of a move that is there is the safe side. At
//     any other id, or gone: [ErrMoved]. Unreadable: [ErrOutcomeUnknown].
//  6. The intake record is written. If that fails, the error is a
//     *[RecordError] that says the branch moved and the record is missing,
//     and carries the record. If the record is written but the folder could
//     not be synced afterwards, the record is there: Integrate returns it
//     with an error that matches [ErrNotSynced], a warning that the caller
//     shows, not a failure. The error [ErrRecovered] is such a warning too,
//     and both can come together.
//
// It writes no ref but the target. It never creates, deletes or forces a
// ref, and runs no checkout, merge, pull, reset, worktree or push: the
// owner's working checkout is not touched.
func Integrate(ctx context.Context, src Source, req IntegrateRequest) (IntakeRecord, error) {
	if req.Store == nil {
		return IntakeRecord{}, errors.New("intake: no records store")
	}
	if err := req.Store.writable(); err != nil {
		return IntakeRecord{}, err
	}
	// checks holds the verification records, and stores is every store that a
	// failed check may be in.
	checks, stores := req.Store, []*Store{req.Store}
	if req.Verifications != nil && req.Verifications != req.Store {
		checks, stores = req.Verifications, []*Store{req.Verifications, req.Store}
	}
	if !sandboxplan.ValidName(req.Project) {
		return IntakeRecord{}, errors.New("intake: the name of the project is not valid")
	}
	if err := checkPolicyFields(req.Form, req.PolicyDigest); err != nil {
		return IntakeRecord{}, fmt.Errorf("intake: %w", err)
	}
	if req.PolicyDigest != req.Review.OrdinaryID {
		return IntakeRecord{}, errors.New("intake: the policy digest is not the name of the ordinary list the review is judged by")
	}
	if req.PlanDigest != "" && !isHex64(req.PlanDigest) {
		return IntakeRecord{}, errors.New("intake: the plan digest is not a lower-case hex SHA-256")
	}
	if req.PolicyDigest != "" && req.PlanDigest == "" {
		return IntakeRecord{}, errors.New("intake: an intake under a policy needs the plan digest of its gates")
	}
	if req.Form == FormOrdinary && !req.Review.Strict {
		return IntakeRecord{}, fmt.Errorf("%w: its review is not the strict one", ErrNotOrdinary)
	}
	if req.Form == FormOrdinary && len(req.SignOff.Paths) > 0 {
		return IntakeRecord{}, fmt.Errorf("%w: its sign-off names %d path(s), and an ordinary change has none to sign", ErrNotOrdinary, len(req.SignOff.Paths))
	}
	now := req.Now
	if now == nil {
		now = time.Now
	}
	rev, err := Inspect(ctx, src, req.Review)
	if err != nil {
		var nf *NotFastForwardError
		if errors.As(err, &nf) {
			return IntakeRecord{}, fmt.Errorf("%w: the sign-off is for tip %s; the target is now at %s and %s at %s, which does not contain it: %w",
				ErrMoved, req.SignOff.Tip, nf.Base, leadtext.Escape(req.Review.TipRef), nf.Tip, err)
		}
		var mb *MergeBaseError
		if errors.As(err, &mb) {
			return IntakeRecord{}, fmt.Errorf("%w: the sign-off is for tip %s, a merge onto %s; the target is now at %s: %w",
				ErrMoved, req.SignOff.Tip, mb.Parent, mb.Base, err)
		}
		return IntakeRecord{}, err
	}
	if rev.Base == rev.Tip {
		return IntakeRecord{}, fmt.Errorf("intake: the lead branch is at the target: %w", ErrNothingToIntegrate)
	}
	if rev.Tip != req.SignOff.Tip {
		return IntakeRecord{}, fmt.Errorf("%w: the sign-off is for tip %s and %s is now at %s",
			ErrMoved, req.SignOff.Tip, leadtext.Escape(rev.TipRef), rev.Tip)
	}
	if digest := rev.Digest(); digest != req.SignOff.Digest {
		return IntakeRecord{}, fmt.Errorf("%w: the sign-off is for review %s and the review of tip %s against the target at %s is now %s",
			ErrMoved, req.SignOff.Digest, rev.Tip, rev.Base, digest)
	}
	if req.Form == FormOrdinary && len(rev.Flagged) > 0 {
		return IntakeRecord{}, fmt.Errorf("%w: the review of tip %s has %d flag(s)", ErrNotOrdinary, rev.Tip, len(rev.Flagged))
	}
	if err := rev.CheckSignOff(req.SignOff); err != nil {
		return IntakeRecord{}, err
	}
	if err := req.Store.probe(); err != nil {
		return IntakeRecord{}, err
	}
	if req.PolicyDigest != "" {
		tree, err := TreeOf(ctx, src, rev.Tip)
		if err != nil {
			return IntakeRecord{}, err
		}
		for _, st := range stores {
			failed, found, err := st.FailedCheck(req.Project, req.PolicyDigest, rev.Tip, tree)
			if err != nil {
				return IntakeRecord{}, err
			}
			if found {
				return IntakeRecord{}, fmt.Errorf("%w: the run on commit %s, started at %s, ended with exit status %d",
					ErrCheckFailed, failed.Tip, failed.Started.UTC().Format(time.RFC3339), failed.Exit)
			}
		}
	}
	ver, err := NewestVerification(checks, req.Project, rev)
	if err != nil {
		return IntakeRecord{}, err
	}
	if req.PlanDigest != "" && ver.PlanDigest != req.PlanDigest {
		return IntakeRecord{}, fmt.Errorf("%w: the newest pass for tip %s ran the plan %s, not %s",
			ErrNotVerified, rev.Tip, ver.PlanDigest, req.PlanDigest)
	}
	if req.PolicyDigest != "" && ver.PolicyDigest != req.PolicyDigest {
		return IntakeRecord{}, fmt.Errorf("%w: the newest pass for tip %s was not made under the policy %s",
			ErrNotVerified, rev.Tip, req.PolicyDigest)
	}
	signed := slices.Clone(req.SignOff.Paths)
	slices.Sort(signed)
	signed = slices.Compact(signed)
	rec := IntakeRecord{
		Version: recordVersion, Time: longestTime, Project: req.Project,
		TargetRef: rev.BaseRef, TipRef: rev.TipRef, Base: rev.Base, Tip: rev.Tip,
		ReviewDigest: rev.Digest(), Commits: len(rev.Commits), Paths: len(rev.Changes),
		SignedPaths: signed, Verification: ver,
		Form: req.Form, PolicyDigest: req.PolicyDigest,
	}
	// A pass from the folder of another account names its owner, as the Store
	// has it, so the caller cannot name another. It is set before the check of
	// the size, which must count it.
	if checks != req.Store {
		owner := checks.owner
		rec.VerificationOwner = &owner
	}
	// Only the time is not known yet, and no time is written longer than this
	// one, so a record that passes here is not refused for its size later.
	if _, err := encodeIntake(rec); err != nil {
		return IntakeRecord{}, err
	}
	// The write of the intake record lists its folder first. A folder that
	// cannot be listed, or is full, must stop here and not after the move.
	if _, err := req.Store.recordFiles(); err != nil {
		return IntakeRecord{}, err
	}
	if req.afterChecks != nil {
		req.afterChecks()
	}
	lim, err := req.Review.Limits.resolved()
	if err != nil {
		return IntakeRecord{}, err
	}
	atTip, moveErr := newRunner(src, lim).moveTarget(ctx, rev.BaseRef, rev.Base, rev.Tip)
	if moveErr != nil && !atTip {
		return IntakeRecord{}, moveErr
	}
	rec.Time = now().UTC()
	// The error that goes with a record that is there, if the update ended
	// unclearly: a warning, which keeps the error of the update.
	var recovered error
	if moveErr != nil {
		recovered = fmt.Errorf("%w (the update ended with: %w)", ErrRecovered, moveErr)
	}
	if err := req.Store.putIntake(rec); err != nil {
		if errors.Is(err, ErrNotSynced) {
			// The record is in the folder; only its durability is in doubt.
			if recovered == nil {
				return rec, err
			}
			return rec, errors.Join(recovered, err)
		}
		if moveErr != nil {
			err = fmt.Errorf("%w (the update ended with an error, %v, and the branch was then found at the tip)", err, moveErr)
		}
		return rec, &RecordError{Record: rec, Err: err}
	}
	return rec, recovered
}

// NewestVerification returns the newest verification record of the project
// for the review's tip, which must be a clean pass, else [ErrNotVerified].
// Only records of the review's mode count: in lead mode the records that are
// not merge records; in merge mode the merge records whose base is the
// review's base. The other records are not evidence for this review, so they
// neither stand for it nor withdraw a pass. It is the lookup of the pass in
// [Integrate] step 4, for a command that shows the pass before the sign-off;
// Integrate reads it again itself, from [IntegrateRequest.Verifications] if
// that is set. It does not look for an earlier failed check, which is final
// under a policy: [Store.FailedCheck] does.
func NewestVerification(st *Store, project string, rev *Review) (VerificationRecord, error) {
	tip := rev.Tip
	// One record is held, and the number of all that count is kept.
	last, count, err := st.lastVerifications(1, func(v VerificationRecord) bool {
		return v.Tip == tip && v.Project == project && v.Merge == rev.Merge && (!rev.Merge || v.Base == rev.Base)
	})
	if err != nil {
		return VerificationRecord{}, err
	}
	if count == 0 {
		if rev.Merge {
			return VerificationRecord{}, fmt.Errorf("%w: no merge-mode verification record for merge %s on base %s", ErrNotVerified, tip, rev.Base)
		}
		return VerificationRecord{}, fmt.Errorf("%w: no verification record for tip %s", ErrNotVerified, tip)
	}
	newest := last[0]
	if !newest.passing() {
		return VerificationRecord{}, fmt.Errorf("%w: the newest of %d record(s) for tip %s is not a clean pass (passed %v, exit %d, stopped %q, output cut %v)",
			ErrNotVerified, count, tip, newest.Passed, newest.Exit, newest.Stopped, newest.OutputCut)
	}
	return newest, nil
}

// longestTime is a time in UTC whose JSON text is as long as that of any time
// in UTC with a year of four digits: its fraction ends in no zero.
var longestTime = time.Date(2000, 1, 1, 0, 0, 0, 999999999, time.UTC)

// rereadTimeout is the time limit of the look at the target after a failed
// update. It is a limit of its own: the call's time may be used up.
const rereadTimeout = 10 * time.Second

// moveTarget sets target from base to tip with one compare-and-swap. The
// transaction is on standard input, NUL separated: update-ref refuses the
// update when the ref is not at base, and it never creates the ref, because
// the old value is not the zero id.
//
// What git printed says how far the transaction came. It prints "prepare: ok"
// when it holds every lock and has checked every old value, and only then
// commits. A status of git without that line is a refusal, or another failure
// before the commit: this call moved nothing. The ref is read again only to
// name the error: [ErrMoved] when it is not at base, the status of git when
// it is. Even at tip it is not this call's move, and moveTarget returns false.
//
// After a failure that is not such a status (a time-out, a cancelled context,
// a signal, an error after "prepare: ok", any other error) the transaction may
// already have been committed, so the ref is read again, on a context that is
// not cancelled and with a time limit of its own. If the ref is at base,
// nothing moved and the original error is returned. If it is at tip, the
// branch moved: moveTarget returns true and the error that the update ended
// with, and the caller records the move. If it is elsewhere, or gone, the
// error is [ErrMoved]. If it cannot be read, the error matches
// [ErrOutcomeUnknown].
func (r *runner) moveTarget(ctx context.Context, target, base, tip string) (atTip bool, err error) {
	if err := checkRefName(target, "refs/heads/"); err != nil {
		return false, err
	}
	if !gitenv.IsObjectID(base) || !gitenv.IsObjectID(tip) || len(base) != len(tip) {
		return false, errors.New("intake: the ids to move between are not full object ids")
	}
	var in bytes.Buffer
	in.WriteString("start\x00")
	in.WriteString("update " + target + "\x00" + tip + "\x00" + base + "\x00")
	in.WriteString("prepare\x00commit\x00")
	out, err := r.gitOut(ctx, []string{"update-ref", "--stdin", "-z", "--no-deref", "--end-of-options"}, &in, smallOutput, nil)
	if err == nil {
		return false, nil
	}
	// A status of git, and no "prepare: ok": the transaction was refused
	// before its commit.
	var ge *gitExit
	refused := errors.As(err, &ge) && ge.exit > 0 && !hasLine(out, "prepare: ok")
	rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), rereadTimeout)
	defer cancel()
	again := &runner{src: r.src, deadline: time.Now().Add(rereadTimeout)}
	id, found, rerr := again.refID(rctx, target)
	switch {
	case rerr != nil && refused:
		return false, fmt.Errorf("intake: moving %s was refused and moved nothing, but its state could not be read: %w", leadtext.Escape(target), err)
	case rerr != nil:
		return false, fmt.Errorf("%w: moving %s failed (%w) and its state could not be read, so it may have moved: %v",
			ErrOutcomeUnknown, leadtext.Escape(target), err, rerr)
	case !found:
		return false, fmt.Errorf("%w: %s no longer exists", ErrMoved, leadtext.Escape(target))
	case id == tip && refused:
		return false, fmt.Errorf("%w: %s is at the tip %s, put there by another writer after the inspection; this call moved nothing and wrote no record",
			ErrMoved, leadtext.Escape(target), tip)
	case id == tip:
		return true, err
	case id != base:
		return false, fmt.Errorf("%w: %s was at %s and is now at %s; nothing was changed", ErrMoved, leadtext.Escape(target), base, id)
	}
	return false, fmt.Errorf("intake: moving %s failed: %w", leadtext.Escape(target), err)
}

// hasLine reports whether out has a line that is exactly want.
func hasLine(out []byte, want string) bool {
	for _, l := range strings.Split(string(out), "\n") {
		if l == want {
			return true
		}
	}
	return false
}

// refID returns the id that the ref with exactly this name points at.
func (r *runner) refID(ctx context.Context, name string) (id string, found bool, err error) {
	out, err := r.git(ctx, []string{
		"for-each-ref", "--format=%(refname) %(objectname)", "--end-of-options", name,
	}, nil, smallOutput, nil)
	if err != nil {
		return "", false, err
	}
	for _, line := range strings.Split(strings.TrimSuffix(string(out), "\n"), "\n") {
		n, got, ok := strings.Cut(line, " ")
		if ok && n == name && gitenv.IsObjectID(got) {
			return got, true, nil
		}
	}
	return "", false, nil
}
