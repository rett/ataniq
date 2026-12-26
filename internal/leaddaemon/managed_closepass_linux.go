package leaddaemon

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"sync"

	"ataniq/internal/assignment"
	"ataniq/internal/assignment/launchrec"
	"ataniq/internal/leadlifecycle"
	"ataniq/internal/leadregistry"
	"ataniq/internal/leadrole"
	"ataniq/internal/leadunit"
	"ataniq/internal/unitid"
)

// This file holds the set of the roles whose launch is still closing, and the
// loop that tries their closes again every closeRetry until the lifecycle has
// proved the stop and both names are settled (N7 section 7). A role in the set
// is refused a new start with restart-closing by the preflight, before any
// card is asked for; other roles are not held. The drive's failed closes put
// their role in it, and so does the restart pass. Nothing here touches the
// launch secrets, sends anything to a holder or asks the home.

// closeLife is what the closer needs of the lifecycle controller.
type closeLife interface {
	CloseLaunch(ctx context.Context, role leadrole.Role, launch assignment.LaunchID, opt leadlifecycle.CloseOptions) (leadlifecycle.CloseResult, error)
}

// pendingClose is a role's launch still to be closed.
type pendingClose struct {
	// The drive and retry loop share one attempt at a time. A proven close
	// stays with this launch even after its role leaves the pending set.
	attempt sync.Mutex
	proof   *leadlifecycle.CloseResult

	launch assignment.LaunchID
	rule   leadlifecycle.RetireRule
	why    string
	last   string
	// unnamed is a close whose launch the drive could not name: the closer
	// names it from the registry (current) on a try. before is the launch the
	// role had before the start's bind, which is not the start's.
	unnamed bool
	before  *assignment.LaunchID
}

// launchCloser closes launches and holds the roles still closing.
type launchCloser struct {
	life  closeLife
	clock leadunit.Clock
	logf  func(format string, a ...any)
	// current is the role's current launch, from the registry's entry: false
	// with no intent. It reads nothing else.
	current func(leadrole.Role) (assignment.LaunchID, bool, error)
	// onStop, when set, is called once when run returns: the drive's stop
	// (stopDrives), so that the daemon's stop of this loop waits for the drives.
	onStop func()

	mu      sync.Mutex
	pending map[leadrole.Role]*pendingClose
	// ran says that run was called: from then on takeOut removes nothing.
	ran bool
	// kick wakes the loop when a close is put in the set.
	kick chan struct{}
}

func newLaunchCloser(life closeLife, clock leadunit.Clock, logf func(string, ...any)) *launchCloser {
	return &launchCloser{life: life, clock: clock, logf: logf, pending: map[leadrole.Role]*pendingClose{}, kick: make(chan struct{}, 1)}
}

// holds says whether the role is still closing.
func (c *launchCloser) holds(role leadrole.Role) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.pending[role] != nil
}

// pend puts the role's launch in the set, to be closed by the loop.
func (c *launchCloser) pend(role leadrole.Role, launch assignment.LaunchID, rule leadlifecycle.RetireRule, why string) *pendingClose {
	p := &pendingClose{launch: launch, rule: rule, why: why}
	c.mu.Lock()
	c.pending[role] = p
	c.mu.Unlock()
	select {
	case c.kick <- struct{}{}:
	default:
	}
	return p
}

// pendUnnamed puts the role in the set with no launch yet: the registry could
// not name the launch of a bound start, and its entries are not left for the
// restart pass, nor a later start of the role to ErrPredecessorOpen alone. The
// role is held until a try reads the registry, which names the launch or
// finds that the start began none (before is the role's launch from before the
// bind, copied).
func (c *launchCloser) pendUnnamed(role leadrole.Role, before *assignment.LaunchID, why string) {
	p := &pendingClose{rule: leadlifecycle.RetireWhenClosed, why: why, unnamed: true}
	if before != nil {
		b := *before
		p.before = &b
	}
	c.mu.Lock()
	c.pending[role] = p
	c.mu.Unlock()
	select {
	case c.kick <- struct{}{}:
	default:
	}
}

// name gives an unnamed close its launch from the registry. It returns the
// close named, or nil when the role stays held (the registry cannot be read)
// or leaves the set (the start began no launch of its own).
func (c *launchCloser) name(role leadrole.Role, p *pendingClose) *pendingClose {
	var l assignment.LaunchID
	var ok bool
	err := errors.New("no reading of the registry")
	if c.current != nil {
		l, ok, err = c.current(role)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.pending[role] != p {
		return nil
	}
	switch {
	case err != nil:
		if p.last != "launch-unnamed" {
			p.last = "launch-unnamed"
			c.logf("managed close of %s (%s): launch-unnamed; it is tried again every %s", role, p.why, closeRetry)
		}
	case !ok || (p.before != nil && *p.before == l):
		delete(c.pending, role)
		c.logf("managed close of %s (%s): no launch of the start is in the registry; nothing to close", role, p.why)
	default:
		n := &pendingClose{launch: l, rule: p.rule, why: p.why}
		c.pending[role] = n
		return n
	}
	return nil
}

// takeOut takes the role out of the set without a close, and says whether it
// did. It is for a launch that is shown to run on as it did before a restart.
// It removes only a close that names exactly this launch, that nobody is
// trying and that has not been tried with success, and only before run is
// called: once the loop runs, a close may have begun, and a launch in the set
// is closed. The caller holds the role's lifecycle lock.
func (c *launchCloser) takeOut(role leadrole.Role, launch assignment.LaunchID) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	p := c.pending[role]
	if c.ran || p == nil || p.unnamed || p.launch != launch || !p.attempt.TryLock() {
		return false
	}
	defer p.attempt.Unlock()
	if p.proof != nil {
		return false
	}
	delete(c.pending, role)
	return true
}

// left says how many roles are still closing.
func (c *launchCloser) left() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.pending)
}

// closeCode returns "" only when the attempt proved the stop and settled
// both names. Other codes describe what prevented that proof.
func closeCode(res leadlifecycle.CloseResult, err error) string {
	switch {
	case err != nil && errors.Is(err, leadunit.ErrUnavailable):
		return "launcher-unavailable"
	case err != nil:
		return "close-failed"
	case res.StillOpen:
		return "still-open"
	case !res.Closed():
		return "name-open"
	case !res.Stopped || res.Uncertain:
		return "close-unproven"
	}
	return ""
}

// closeNow puts the role in the set and tries its close once. The role leaves
// the set only when the close proved the stop and settled both names
// (or the launch is no longer the role's: then there is nothing of it to
// close here); otherwise the loop tries again.
func (c *launchCloser) closeNow(ctx context.Context, role leadrole.Role, launch assignment.LaunchID, rule leadlifecycle.RetireRule, why string) (leadlifecycle.CloseResult, error) {
	// The drive needs proof for this exact launch even if the retry loop
	// races this call and the role becomes startable again.
	p := c.pend(role, launch, rule, why)
	return c.tryPending(ctx, role, p)
}

// try is one close of the role's pending launch.
func (c *launchCloser) try(ctx context.Context, role leadrole.Role) (leadlifecycle.CloseResult, error) {
	c.mu.Lock()
	p := c.pending[role]
	c.mu.Unlock()
	if p == nil {
		return leadlifecycle.CloseResult{}, nil
	}
	if p.unnamed {
		if p = c.name(role, p); p == nil {
			return leadlifecycle.CloseResult{}, nil
		}
	}
	// A drive may hold the attempt until onStop cancels it. Leave that
	// close to its owner so the loop can reach onStop.
	if !p.attempt.TryLock() {
		return leadlifecycle.CloseResult{Uncertain: true}, nil
	}
	defer p.attempt.Unlock()
	return c.closeLocked(ctx, role, p)
}

// The drive waits for a racing retry so it can use that attempt's proof.
func (c *launchCloser) tryPending(ctx context.Context, role leadrole.Role, p *pendingClose) (leadlifecycle.CloseResult, error) {
	p.attempt.Lock()
	defer p.attempt.Unlock()
	return c.closeLocked(ctx, role, p)
}

func (c *launchCloser) closeLocked(ctx context.Context, role leadrole.Role, p *pendingClose) (leadlifecycle.CloseResult, error) {
	if p.proof != nil {
		return *p.proof, nil
	}
	res, err := c.life.CloseLaunch(ctx, role, p.launch, leadlifecycle.CloseOptions{Retire: p.rule})
	code := closeCode(res, err)
	if code == "" {
		p.proof = &res
	}
	if code == "" || errors.Is(err, leadlifecycle.ErrLaunchMismatch) {
		c.mu.Lock()
		if c.pending[role] == p {
			delete(c.pending, role)
		}
		c.mu.Unlock()
		c.logClosed(role, p, res, err)
		return res, err
	}
	c.mu.Lock()
	changed := code != p.last
	p.last = code
	c.mu.Unlock()
	if changed {
		c.logf("managed close of %s, launch %d/%s (%s): %s; it is tried again every %s", role, p.launch.Epoch, p.launch.Intent, p.why, code, closeRetry)
	}
	return res, err
}

// run tries every close of the set, and while one is left tries again every
// closeRetry on the clock; with none left it waits for the next, until ctx
// ends. A stop of the daemon never waits for a close, but it waits for the
// drives (onStop) once the loop has ended: a drive cut off then ends as a
// cancelled context ends it, its close under that context failing, and its
// launch is the next restart pass's.
func (c *launchCloser) run(ctx context.Context) {
	c.mu.Lock()
	c.ran = true
	c.mu.Unlock()
	if c.onStop != nil {
		defer c.onStop()
	}
	for ctx.Err() == nil {
		c.mu.Lock()
		roles := make([]leadrole.Role, 0, len(c.pending))
		for r := range c.pending {
			roles = append(roles, r)
		}
		c.mu.Unlock()
		if len(roles) == 0 {
			select {
			case <-c.kick:
				continue
			case <-ctx.Done():
				return
			}
		}
		sort.Slice(roles, func(i, j int) bool { return roles[i].String() < roles[j].String() })
		for _, r := range roles {
			if ctx.Err() != nil {
				return
			}
			c.try(ctx, r)
		}
		if c.left() > 0 && c.clock.Sleep(ctx, closeRetry) != nil {
			return
		}
	}
}

// logClosed logs what a close returned, by stage names and codes only.
func (c *launchCloser) logClosed(role leadrole.Role, p *pendingClose, res leadlifecycle.CloseResult, err error) {
	retire := res.RetireCode
	if res.Retired {
		retire = "retired"
	}
	state := "closed"
	if err != nil {
		state = "not the role's launch"
	}
	c.logf("managed close of %s, launch %d/%s (%s): %s; holder %s, workload %s, stopped %t, still open %t, uncertain %t, retire %s",
		role, p.launch.Epoch, p.launch.Intent, p.why, state, nameWords(res.Holder), nameWords(res.Workload),
		res.Stopped, res.StillOpen, res.Uncertain, SafeText(retire))
}

func nameWords(n leadlifecycle.NameState) string {
	switch {
	case !n.Consumed:
		return "not consumed"
	case n.Closed != "":
		return "closed " + SafeText(n.Closed)
	case n.Sent:
		return "sent and open"
	}
	return "consumed and open"
}

// registryLaunch is the closer's reading of a role's current launch: the
// registry's intent, and nothing else of it.
func registryLaunch(reg *leadregistry.Registry) func(leadrole.Role) (assignment.LaunchID, bool, error) {
	return func(role leadrole.Role) (assignment.LaunchID, bool, error) {
		e, err := reg.Get(role)
		if err != nil || e.Intent == nil {
			return assignment.LaunchID{}, false, err
		}
		return assignment.LaunchID{Epoch: e.Intent.Epoch, Intent: e.Intent.ID}, true, nil
	}
}

// restartPass is the restart pass's start (N7 section 7): from the registry
// alone, before the daemon is ready, it puts in the closing set every managed
// role whose newest launch may still hold a unit or an open name, to be closed
// by the loop with the reason daemon-restart. A released lead is put in the set
// like any other, and the pass does not ask whether one was. A lead leaves the
// set without a close only in the dev launch build, after a planned restart and
// before the loop begins, when every check of devlaunch_reattach_linux.go shows
// that it runs on as it did (takeOut). Per role, for its newest launch (the
// role's current one):
//
//   - the holder's entry is open, whatever the workload's shows: the close;
//   - the holder's entry is closed and the workload's is open: the close;
//   - no entry is open: the same close, whose stop has nothing to do, so only
//     the launcher's half runs (a close cut off after the registry's writes
//     is finished: an unsent consumed name fenced, a launch whose workload was
//     never sent retired);
//   - a pending launch whose holder entry is bound is owed an outcome: it is
//     the restart judgement's (managed_restart_linux.go), and is left.
//
// An older launch of a role is never closed here: the launcher closed its
// unsent names when it consumed the newer one. Each close retires only a
// launch whose workload was never sent: a launch that ran keeps its folders
// until the role's next start, which retires them before its bind
// (retireOlder, through the lifecycle's RetireClosed).
func restartPass(reg *leadregistry.Registry, c *launchCloser, logf func(string, ...any)) error {
	ls, err := reg.BoundLaunches()
	if err != nil {
		return fmt.Errorf("restart pass: %w", err)
	}
	newest := map[leadrole.Role]leadregistry.BoundLaunch{}
	for _, l := range ls {
		newest[l.Role] = l
	}
	roles := make([]leadrole.Role, 0, len(newest))
	for r := range newest {
		roles = append(roles, r)
	}
	sort.Slice(roles, func(i, j int) bool { return roles[i].String() < roles[j].String() })
	for _, role := range roles {
		rec, err := launchrec.Decode(newest[role].Line)
		if err != nil {
			return fmt.Errorf("restart pass: a launch-begin of %s does not decode: %w", role, err)
		}
		launch := assignment.LaunchID{Epoch: rec.RoleEpoch, Intent: rec.LaunchIntent}
		e, err := reg.Get(role)
		if err != nil {
			return fmt.Errorf("restart pass: %w", err)
		}
		if in := e.Intent; in == nil || in.Epoch != launch.Epoch || in.ID != launch.Intent {
			continue
		}
		entries, err := reg.Dispatches(role)
		if err != nil {
			return fmt.Errorf("restart pass: %w", err)
		}
		owed := false
		for _, d := range entries {
			if d.Launch == launch && d.Purpose == unitid.Holder {
				owed = e.Intent.Outcome == leadregistry.OutcomePending && d.Stage == leadregistry.StageBound
			}
		}
		if owed {
			continue
		}
		c.pend(role, launch, leadlifecycle.RetireIfNeverSent, codeDaemonRestart)
	}
	if n := c.left(); n > 0 {
		logf(restartPassLine, n, codeDaemonRestart)
	}
	return nil
}
