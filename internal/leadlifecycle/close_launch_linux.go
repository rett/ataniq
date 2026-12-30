package leadlifecycle

import (
	"context"
	"errors"
	"fmt"

	"ataniq/internal/assignment"
	"ataniq/internal/leadregistry"
	"ataniq/internal/leadrole"
	"ataniq/internal/leadunit"
)

// RetireRule says when CloseLaunch may retire the launch's folders.
type RetireRule int

const (
	// RetireWhenClosed retires a launch as soon as both of its names are
	// closed: the rule of a failed start, which is retired at once (N7 6).
	RetireWhenClosed RetireRule = iota + 1
	// RetireIfNeverSent retires only a launch whose workload name the
	// launcher says was never sent: the rule of the restart pass. A launch
	// that ran keeps its folders for root's look until the role's next start,
	// which retires them before its bind (the daemon's retireOlder, through
	// [Controller.RetireClosed]; N7 6 and 7).
	RetireIfNeverSent
)

// CloseOptions are the options of [Controller.CloseLaunch].
type CloseOptions struct {
	Retire RetireRule
}

// NameState is one name of a launch as the launcher last answered for it.
type NameState struct {
	Consumed, Sent bool
	// Closed is the stage that closed the name, "" while it is open or was
	// never consumed.
	Closed string
}

// settled says whether the name holds nothing open at the launcher: it was
// never consumed, or it is closed.
func (n NameState) settled() bool { return !n.Consumed || n.Closed != "" }

// CloseResult is what [Controller.CloseLaunch] did and found.
type CloseResult struct {
	// Holder and Workload are the launcher's answers for the two names.
	Holder, Workload NameState
	// Stopped says step 1 closed every open entry of the launch.
	Stopped bool
	// StillOpen says a sent name is still open after the close.
	StillOpen bool
	// Retired says the launcher retired the launch's folders.
	Retired bool
	// RetireCode is why no retire was made or what it answered: a code of the
	// launcher's list, retire-not-built, retire-not-due or "" after a retire.
	RetireCode string
	// Uncertain says a launcher reply was lost, a name stayed open or a stop
	// was not proven.
	Uncertain bool
}

// Closed says whether both names hold nothing open at the launcher and no
// sent name stays open. Stop proof is reported separately in Stopped.
func (r CloseResult) Closed() bool {
	return r.Holder.settled() && r.Workload.settled() && !r.StillOpen
}

// LauncherCoder is an error of the launcher that names its refusal code (a
// code of the launcher's closed list). The composer's launch handle returns
// one; this package reads the code and never the error's text.
type LauncherCoder interface {
	LauncherCode() string
}

// launchRetirer is the handle's retire, which only the composer's handle has.
type launchRetirer interface {
	Retire(context.Context) error
}

// The retire codes this package names itself.
const (
	retireNotBuilt   = "retire-not-built"
	retireNotDue     = "retire-not-due"
	retireFailed     = "retire-failed"
	retireUnanswered = "unavailable"
)

// CloseLaunch closes a launch of a role of a managed registry whatever stage
// it reached (N7 section 7: the close after a failure and the restart pass),
// and returns what it did. A scratch registry is refused with ErrCrossMode
// before anything is read. Under the role's lock:
//
//  1. The role's current intent must be the launch, or the error wraps
//     ErrLaunchMismatch and nothing is written or asked. Only that error
//     wraps it: a registry that cannot be read, or a dispatch index that does
//     not hold both entries of the current launch, is an error that does not,
//     so a caller that holds the launch to close keeps it.
//  2. The managed stop's sequence (fence, pinned signal, emptiness) for every
//     entry of this launch that is requested or observed, through the managed
//     stop's own code for one name; a requested entry is closed by first
//     observation or fence. An entry of another launch is not touched. When
//     an entry was open the role is shown as the managed stop shows it.
//  3. The launcher's two names are reconciled: the consumed record of each is
//     asked, and a name that was consumed, never sent and is not closed is
//     fenced through the launch's handle (the launcher closes it fenced); the
//     registry's entry for it stays bound. A sent name still open is not
//     fenced: StillOpen.
//  4. Only when both names hold nothing open, the holder's was consumed, and
//     opt.Retire allows it: the launch's folders are retired through the
//     handle. A handle without a retire is retire-not-built and no call (the
//     folders stay for root's settle); a refusal is recorded by the
//     launcher's code.
//
// A launcher that does not answer is an error wrapping leadunit.ErrUnavailable
// with the result so far; the caller tries again, and repeating is safe. It
// never asks the home, never calls Admit, never reads a secret and never
// starts a unit.
func (c *Controller) CloseLaunch(ctx context.Context, role leadrole.Role, launch assignment.LaunchID, opt CloseOptions) (CloseResult, error) {
	if !c.managed {
		return CloseResult{}, fmt.Errorf("%w: a launch's close is the managed registry's", ErrCrossMode)
	}
	if opt.Retire != RetireWhenClosed && opt.Retire != RetireIfNeverSent {
		return CloseResult{}, errors.New("leadlifecycle: CloseOptions.Retire is not a rule")
	}
	unlock, err := c.lock(ctx, role)
	if err != nil {
		return CloseResult{}, err
	}
	defer unlock()
	e, err := c.reg.Get(role)
	if err != nil {
		return CloseResult{}, fmt.Errorf("leadlifecycle: the role cannot be read: %w", err)
	}
	if in := e.Intent; in == nil || launch.Intent == "" || in.Epoch != launch.Epoch || in.ID != launch.Intent {
		return CloseResult{}, fmt.Errorf("%w: %s, launch %d/%s", ErrLaunchMismatch, role, launch.Epoch, launch.Intent)
	}
	holder, workload, err := c.launchEntries(role, launch)
	if errors.Is(err, ErrLaunchMismatch) {
		// The launch is the role's current one: an index without both of
		// its entries is not a mismatch.
		return CloseResult{}, fmt.Errorf("leadlifecycle: the dispatch index does not hold both entries of launch %d/%s", launch.Epoch, launch.Intent)
	}
	if err != nil {
		return CloseResult{}, err
	}
	var res CloseResult
	stopErr := c.closeEntries(ctx, role, launch, &res)
	if ctx.Err() != nil {
		return res, sealed(ctx.Err())
	}
	h, err := c.launch.Launch(holder.Binding)
	if err != nil {
		res.Uncertain = true
		return res, errors.Join(stopErr, fmt.Errorf("leadlifecycle: the launch record cannot be bound: %s", words(err)))
	}
	if err := c.reconcileName(ctx, h, holder.Name, &res.Holder, &res); err != nil {
		return res, errors.Join(stopErr, err)
	}
	if err := c.reconcileName(ctx, h, workload.Name, &res.Workload, &res); err != nil {
		return res, errors.Join(stopErr, err)
	}
	if !res.Closed() {
		res.Uncertain, res.RetireCode = true, retireNotDue
		return res, stopErr
	}
	retireErr := c.retireLaunch(ctx, h, opt, &res)
	return res, errors.Join(stopErr, retireErr)
}

// closeEntries is step 2: the managed stop of each open entry of the launch,
// workload first, through the stop's code for one name, then the role shown as
// the managed stop shows it. Its error is the stop's when a launcher did not
// answer; a stop that is otherwise not proven only marks the result uncertain.
func (c *Controller) closeEntries(ctx context.Context, role leadrole.Role, launch assignment.LaunchID, res *CloseResult) error {
	all, err := c.stopTargets(role)
	if err != nil {
		res.Uncertain = true
		return err
	}
	var targets []leadregistry.DispatchEntry
	for _, d := range all {
		if d.Launch == launch {
			targets = append(targets, d)
		}
	}
	if !anyOpen(targets) {
		res.Stopped = true
		return nil
	}
	if e, err := c.reg.Get(role); err == nil && e.Desired != leadregistry.DesiredStopped {
		if _, err := c.reg.SetDesired(role, leadregistry.DesiredStopped); err != nil {
			res.Uncertain = true
			return err
		}
	}
	r := &stopRun{c: c, role: role, targets: targets, closed: map[string]leadregistry.DispatchEntry{}}
	for _, ent := range targets {
		if err := r.target(ctx, ent); err != nil {
			res.Uncertain = true
			return err
		}
	}
	unanswered := false
	for _, f := range r.failures {
		if errors.Is(f.err, leadunit.ErrUnavailable) || errors.Is(f.err, leadunit.ErrReplyLost) {
			unanswered = true
		}
	}
	_, ferr := r.finish(ctx, nil)
	res.Stopped = len(r.failures) == 0 && ferr == nil
	if !res.Stopped {
		res.Uncertain = true
	}
	if unanswered {
		return fmt.Errorf("leadlifecycle: the stop of the launch was not answered: %w", leadunit.ErrUnavailable)
	}
	return nil
}

// reconcileName is step 3 for one name: its consumed record, and a fence of a
// name consumed, never sent and not closed, then its record again.
func (c *Controller) reconcileName(ctx context.Context, h LaunchUnits, name string, n *NameState, res *CloseResult) error {
	ask := func() error {
		type answer struct {
			consumed, sent bool
			closed         string
		}
		a, err := retry(ctx, c, func(ctx context.Context) (answer, error) {
			consumed, sent, closed, err := c.launch.Consumed(ctx, name)
			return answer{consumed, sent, closed}, err
		})
		if err != nil {
			res.Uncertain = true
			return fmt.Errorf("leadlifecycle: the launcher was not asked what it consumed: %s: %w", words(err), sealed(err))
		}
		*n = NameState{Consumed: a.consumed, Sent: a.sent, Closed: clip(a.closed, 32)}
		return nil
	}
	if err := ask(); err != nil {
		return err
	}
	switch {
	case !n.Consumed || n.Closed != "":
		return nil
	case n.Sent:
		res.StillOpen, res.Uncertain = true, true
		return nil
	}
	_, err := retry(ctx, c, func(ctx context.Context) (leadunit.State, error) { return h.Fence(ctx, name) })
	switch {
	case err != nil && (errors.Is(err, leadunit.ErrUnavailable) || ctx.Err() != nil):
		res.Uncertain = true
		return fmt.Errorf("leadlifecycle: the fence of an unsent name was not answered: %s: %w", words(err), sealed(err))
	case err != nil:
		// A refused fence leaves the name as the launcher holds it; its
		// record, asked again, says so.
		res.Uncertain = true
	}
	if err := ask(); err != nil {
		return err
	}
	if !n.settled() {
		res.Uncertain = true
	}
	return nil
}

// retireLaunch is step 4: the retire the rule allows.
func (c *Controller) retireLaunch(ctx context.Context, h LaunchUnits, opt CloseOptions, res *CloseResult) error {
	switch {
	case !res.Holder.Consumed:
		// The launcher made no folder for a launch it never consumed.
		res.RetireCode = retireNotDue
		return nil
	case opt.Retire == RetireIfNeverSent && res.Workload.Sent:
		res.RetireCode = retireNotDue
		return nil
	}
	rt, ok := h.(launchRetirer)
	if !ok {
		res.RetireCode = retireNotBuilt
		return nil
	}
	err := rt.Retire(ctx)
	code, unanswered := retireReply(ctx, err)
	res.Retired, res.RetireCode = err == nil, code
	return unanswered
}

// retireReply reads one answer of a handle's Retire: the code it is recorded
// by ("" when the folders were retired) and, when it is no answer of the
// launcher's, an error wrapping leadunit.ErrUnavailable or the context's
// error. A leadunit.ErrUnavailable or an ended context is "unavailable" with
// that error, whether or not the launcher named a code; a launcher's short
// code is that code; anything else is retire-failed. The error never carries
// the launcher's text.
func retireReply(ctx context.Context, err error) (code string, unanswered error) {
	var coder LauncherCoder
	switch {
	case err == nil:
		return "", nil
	case errors.Is(err, leadunit.ErrUnavailable) || ctx.Err() != nil:
		return retireUnanswered, fmt.Errorf("leadlifecycle: the retire was not answered: %w", sealed(err))
	case errors.As(err, &coder) && isShortCode(coder.LauncherCode()):
		return coder.LauncherCode(), nil
	}
	return retireFailed, nil
}

// isShortCode says whether s is a code of a closed list: lower-case letters,
// digits and hyphens, at most 32 bytes.
func isShortCode(s string) bool {
	if s == "" || len(s) > 32 {
		return false
	}
	for i := 0; i < len(s); i++ {
		if !(s[i] >= 'a' && s[i] <= 'z' || s[i] >= '0' && s[i] <= '9' || s[i] == '-') {
			return false
		}
	}
	return true
}
