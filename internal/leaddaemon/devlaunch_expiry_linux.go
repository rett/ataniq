//go:build linux && ataniq_devlaunch

package leaddaemon

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"ataniq/internal/assignment"
	"ataniq/internal/launcher/brokerwire"
	"ataniq/internal/launcher/client"
	"ataniq/internal/leadlifecycle"
	"ataniq/internal/leadrole"
	"ataniq/internal/unitid"
)

type devExpiryConfig struct {
	Expiry *DevExpiry
}

// DevExpiry holds the deadline of one waiver: the one this daemon booted with,
// or the one that a lead it took back was started under. A renewal takes a
// restart and moves neither for a lead that runs. Once observed, expiry survives
// a wall-clock step back.
type DevExpiry struct {
	end   time.Time
	now   func() time.Time
	ended atomic.Bool
	log   func(string)
}

func NewDevExpiry(end time.Time, now func() time.Time, log func(string)) *DevExpiry {
	return &DevExpiry{end: end, now: now, log: log}
}

func (e *DevExpiry) expired() bool {
	if e == nil {
		return false
	}
	if !e.now().Before(e.end) {
		e.ended.Store(true)
	}
	return e.ended.Load()
}

type expiryStop struct{}

func (m *managedDaemon) configureDevExpiry(c *client.Config) {
	if m.banner == nil {
		return
	}
	if m.cfg.Expiry == nil {
		m.cfg.Expiry = NewDevExpiry(m.banner.NotAfter, m.Clock.Now, func(line string) { m.logf("%s", line) })
	}
	c.SignalFrame = func(ctx context.Context) byte {
		if ctx.Value(expiryStop{}) == true {
			return brokerwire.DevExpirySignal
		}
		return brokerwire.KindSignal
	}
}

func (c devExpiryConfig) startRefusal() string {
	if c.Expiry.expired() {
		return AdminDevWaiverExpired
	}
	return ""
}

// watchDevExpiry stops every lead at the end of the daemon's waiver, and each
// lead that was taken back at the end of its own, if that comes first. The
// caller calls the function it returns, which waits for the stops under way.
func (m *managedDaemon) watchDevExpiry(ctx context.Context) func() {
	ctx, cancel := context.WithCancel(ctx)
	var watches sync.WaitGroup
	for _, k := range m.kept {
		watches.Go(func() { m.watchKeptLead(ctx, k) })
	}
	if e := m.cfg.Expiry; e != nil {
		watches.Go(func() {
			if m.awaitExpiry(ctx, e) != nil {
				return
			}
			e.log("dev waiver expired")
			for ctx.Err() == nil {
				m.stopExpiredLeads(context.WithValue(ctx, expiryStop{}, true), e)
				// Include a dispatch that was in flight at the deadline, and
				// retry any role whose lifecycle could not yet prove it stopped.
				if m.Clock.Sleep(ctx, managedRetryMax) != nil {
					return
				}
			}
		})
	}
	return func() { cancel(); watches.Wait() }
}

// awaitExpiry returns nil once e has expired, or an error if ctx ends first.
func (m *managedDaemon) awaitExpiry(ctx context.Context, e *DevExpiry) error {
	for !e.expired() {
		// Re-read the wall clock across suspend and clock adjustments.
		if err := m.Clock.Sleep(ctx, min(e.end.Sub(m.Clock.Now()), time.Second)); err != nil {
			return err
		}
	}
	return nil
}

// watchKeptLead stops one lead that was taken back at the end of the waiver it
// was started under, and tries again until the stop is proven. The launcher ends
// it then too, but without this the daemon would show it running until somebody
// stopped it.
func (m *managedDaemon) watchKeptLead(ctx context.Context, k keptLead) {
	if m.awaitExpiry(ctx, k.end) != nil {
		return
	}
	ctx = context.WithValue(ctx, expiryStop{}, true)
	for ctx.Err() == nil && !m.stopKeptLead(ctx, k) {
		if m.Clock.Sleep(ctx, managedRetryMax) != nil {
			return
		}
	}
}

// stopKeptLead stops exactly the launch that was taken back, never a later one
// of its role, and reports whether nothing of it is left to stop.
func (m *managedDaemon) stopKeptLead(ctx context.Context, k keptLead) bool {
	if !m.launchClosed(k.role, k.launch) {
		_, _, err := m.ctl.StopLaunchEffect(ctx, k.role, k.launch)
		switch {
		case errors.Is(err, leadlifecycle.ErrLaunchMismatch) && m.launchReplaced(k):
			// The role has a later launch, which began only after this one
			// was closed.
		case err != nil:
			m.logf("stop %s who=expiry: %s", k.role, SafeText(err.Error()))
			return false
		default:
			m.logf("stop %s who=expiry: stopped", k.role)
		}
	}
	m.drive.secrets.forget(k.holder)
	return true
}

// launchReplaced reports whether the registry shows another launch, or none, as
// the current one of the lead's role. ErrLaunchMismatch alone does not say so: it
// also stands for a registry that could not be read, which shows nothing.
func (m *managedDaemon) launchReplaced(k keptLead) bool {
	e, err := m.reg.Get(k.role)
	return err == nil && (e.Intent == nil || assignment.LaunchID{Epoch: e.Intent.Epoch, Intent: e.Intent.ID} != k.launch)
}

func (m *managedDaemon) stopExpiredLeads(ctx context.Context, e *DevExpiry) {
	entries, err := m.reg.OpenDispatches()
	if err != nil {
		e.log("expiry: cannot list open dispatches: " + SafeText(err.Error()))
		return
	}
	seen := make(map[leadrole.Role]bool)
	for _, d := range entries {
		if seen[d.Role] || ctx.Err() != nil {
			continue
		}
		seen[d.Role] = true
		if _, err := m.ctl.Stop(ctx, d.Role); err != nil {
			e.log(fmt.Sprintf("stop %s who=expiry: %s", d.Role, SafeText(err.Error())))
			continue
		}
		e.log(fmt.Sprintf("stop %s who=expiry: stopped", d.Role))
		if m.drive != nil {
			for _, entry := range entries {
				if entry.Role == d.Role && entry.Purpose == unitid.Holder {
					m.drive.secrets.forget(entry.Name)
				}
			}
		}
	}
}
