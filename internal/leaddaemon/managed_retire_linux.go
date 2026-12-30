package leaddaemon

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"ataniq/internal/assignment/launchrec"
	"ataniq/internal/launcher/brokerwire"
	"ataniq/internal/leadlifecycle"
	"ataniq/internal/leadrole"
)

// This file is the retire of a role's earlier launches before a granted
// start's bind (N7 section 7): a launch that ran keeps its runtime folders
// for root's look until the role's next start, which asks the launcher to
// retire them here. Only the launches of the running boot are asked: the
// launcher refuses a line of another boot, and the reboot emptied its
// folders. What it writes: lines in the daemon's log, codes only. It writes no
// registry entry, takes no arm and draws no secret. The dev launch build's
// admin retire (retireManaged) is the second caller of retireOlder.

// The bounds of the retire before a start's bind: at most startRetireLimit
// launches, newest first, within startRetireTimeout. The rest wait for the
// role's next start.
const (
	startRetireLimit   = 8
	startRetireTimeout = 3 * time.Second
)

// retireLife is the lifecycle's retire of a role's closed launches. The drive
// retires only when its lifecycle has it.
type retireLife interface {
	RetireClosed(ctx context.Context, role leadrole.Role, targets []leadlifecycle.RetireTarget) ([]leadlifecycle.RetireOutcome, error)
}

var _ retireLife = (*leadlifecycle.Controller)(nil)

// retireKey names one launch of a role.
type retireKey struct {
	role   leadrole.Role
	intent string
}

// retireMemory is the set of launches the drive no longer asks to retire: those
// retired, and those no retire can succeed for. It is in memory only; a daemon
// restart empties it, and the launches are asked once more. Its zero value is
// empty and ready.
type retireMemory struct {
	mu   sync.Mutex
	done map[retireKey]bool
}

func (m *retireMemory) has(k retireKey) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.done[k]
}

func (m *retireMemory) add(k retireKey) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.done == nil {
		m.done = map[retireKey]bool{}
	}
	m.done[k] = true
}

// retireFinal says whether no later retire of the launch can change its
// outcome: it was retired, it was never consumed, or the launcher refused its
// line itself. Every other outcome is asked again at the next retire.
func retireFinal(o leadlifecycle.RetireOutcome) bool {
	if o.Retired {
		return true
	}
	switch o.Code {
	case brokerwire.CodeNotConsumed, brokerwire.CodeOtherBoot, brokerwire.CodeForeignInstance, brokerwire.CodeForeignLog,
		brokerwire.CodeBadSignature, brokerwire.CodeNameMismatch, brokerwire.CodeMalformed:
		return true
	}
	return false
}

// The codes of the launches retireOlder leaves without an outcome of the
// lifecycle: a line that does not decode, a launch past the limit, and one the
// lifecycle returned nothing for.
const (
	retireLeftLine       = "line-unread"
	retireLeftLimit      = "over-limit"
	retireLeftUnanswered = "unavailable"
)

// retireOlder asks the lifecycle to retire the role's earlier launches of the
// running boot, at most limit of them, newest first, and returns how many were
// retired and, for each launch left for a later retire, its code. A launch
// retired, or one no retire can succeed for, is remembered and not asked again;
// a launch of another boot is remembered without being asked. A lifecycle without
// RetireClosed is no retire: nothing is read and nothing logged. A boot that
// cannot be read retires nothing, with one log line. Each outcome is one log
// line by its code; the lifecycle's error is returned after the outcomes were
// kept, and its text is never logged. why names the caller in the log.
func (d *managedDrive) retireOlder(ctx context.Context, role leadrole.Role, limit int, why string) (retired int, left []string, err error) {
	life, ok := d.life.(retireLife)
	if !ok || d.reg == nil {
		return 0, nil, nil
	}
	who := SafeText(role.String())
	boot, err := d.bootID()
	if err != nil {
		d.logf("managed retire of %s (%s): the boot cannot be read; nothing is retired", who, SafeText(why))
		return 0, nil, errors.New("leaddaemon: the boot cannot be read")
	}
	ls, err := d.reg.BoundLaunches()
	if err != nil {
		return 0, nil, fmt.Errorf("leaddaemon: the bound launches: %w", err)
	}
	var targets []leadlifecycle.RetireTarget
	for i := len(ls) - 1; i >= 0; i-- {
		if ls[i].Role != role {
			continue
		}
		rec, err := launchrec.Decode(ls[i].Line)
		if err != nil {
			left = append(left, retireLeftLine)
			continue
		}
		k := retireKey{role: role, intent: rec.LaunchIntent}
		switch {
		case rec.BootID != boot:
			// The launcher refuses its line (other-boot), and the reboot
			// emptied its folders.
			d.finished.add(k)
		case d.finished.has(k):
		case len(targets) >= limit:
			left = append(left, retireLeftLimit)
		default:
			targets = append(targets, leadlifecycle.RetireTarget{Launch: rec.LaunchID(), Line: ls[i].Line})
		}
	}
	if len(targets) == 0 {
		return 0, left, nil
	}
	outs, err := life.RetireClosed(ctx, role, targets)
	for _, o := range outs {
		code := "retired"
		if !o.Retired {
			code = SafeText(o.Code)
		}
		d.logf("managed retire of %s, launch %d/%s (%s): %s", who, o.Launch.Epoch, SafeText(o.Launch.Intent), SafeText(why), code)
		switch {
		case retireFinal(o):
			d.finished.add(retireKey{role: role, intent: o.Launch.Intent})
		default:
			left = append(left, code)
		}
		if o.Retired {
			retired++
		}
	}
	for range len(targets) - len(outs) {
		left = append(left, retireLeftUnanswered)
	}
	if errors.Is(err, leadlifecycle.ErrRoleOpen) {
		d.logf("managed retire of %s (%s): the role holds an open entry", who, SafeText(why))
	}
	return retired, left, err
}
