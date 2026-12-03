//go:build linux && ataniq_devlaunch

package leaddaemon

import (
	"context"
	"fmt"
	"sync/atomic"
	"time"

	"ataniq/internal/launcher/brokerwire"
	"ataniq/internal/launcher/client"
	"ataniq/internal/leadrole"
	"ataniq/internal/unitid"
)

type devExpiryConfig struct {
	Expiry *DevExpiry
}

// DevExpiry holds the deadline of the waiver this daemon booted with. A
// renewal takes a restart. Once observed, expiry survives a wall-clock step back.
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

func (m *managedDaemon) watchDevExpiry(ctx context.Context) func() {
	e := m.cfg.Expiry
	if e == nil {
		return func() {}
	}
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for !e.expired() {
			// Re-read the wall clock across suspend and clock adjustments.
			if m.Clock.Sleep(ctx, min(e.end.Sub(m.Clock.Now()), time.Second)) != nil {
				return
			}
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
	}()
	return func() { cancel(); <-done }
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
