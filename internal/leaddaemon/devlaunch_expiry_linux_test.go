//go:build linux && ataniq_devlaunch

package leaddaemon

import (
	"bytes"
	"context"
	"crypto/rand"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"ataniq/internal/assignment"
	"ataniq/internal/homegate/frame"
	"ataniq/internal/launcher/brokerwire"
	"ataniq/internal/leadregistry"
	"ataniq/internal/leadunit"
	"ataniq/internal/unitid"
)

// expiryBroker serves the one observed holder. Its group stays populated
// until a signal naming that invocation reaches it.
type expiryBroker struct {
	state   brokerwire.StateBody
	stopped atomic.Bool
	starts  atomic.Int32
	expiry  atomic.Bool
}

func (b *expiryBroker) dial(ctx context.Context) (net.Conn, error) {
	c, s := net.Pipe()
	go func() {
		defer s.Close()
		f, err := brokerwire.ReadFrame(s, time.Second, time.Second)
		if err != nil {
			return
		}
		kind := f.Kind
		if kind == 0x40 {
			kind = brokerwire.KindSignal
		}
		req, err := brokerwire.DecodeRequest(kind, f.Body)
		if err != nil {
			return
		}
		ok := brokerwire.OK{Seq: frame.Counter(req.RequestSeq())}
		switch kind {
		case brokerwire.KindInspect:
			name := req.(*brokerwire.NameRequest).Name
			st := brokerwire.StateBody{Unit: name, Active: "inactive", Names: []string{}, DropInPaths: []string{}}
			if name == b.state.Unit && !b.stopped.Load() {
				st = b.state
			}
			ok.State = &st
		case brokerwire.KindSignal:
			r := req.(*brokerwire.SignalRequest)
			if r.Name != b.state.Unit || r.InvocationID != b.state.InvocationID || r.ControlGroup != b.state.ControlGroup || r.ControlGroupID != b.state.ControlGroupID {
				return
			}
			b.expiry.Store(f.Kind == 0x40)
			b.stopped.Store(true)
		case brokerwire.KindEmpty:
			empty := b.stopped.Load()
			ok.Empty = &empty
		case brokerwire.KindConsumed:
			ok.Consumed = &brokerwire.ConsumedBody{Consumed: true, Sent: true}
		case brokerwire.KindStartHolder, brokerwire.KindStartWorkload:
			b.starts.Add(1)
			return
		}
		brokerwire.WriteOK(s, ok)
	}()
	return c, nil
}

// Exercise the managed composition and its serving loop over the pipe broker.
// The outer command's inherited listeners are outside this test.
func serveExpiryDaemon(t *testing.T, x *mrRun) *managedDaemon {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	x.r.reg.Close()
	x.cfg.Seat = nil
	x.cfg.Rand = rand.Reader
	m := &managedDaemon{daemon: daemon{Config: x.cfg.Config, log: x.log}, cfg: x.cfg, banner: x.cfg.DevLaunch.Clone()}
	if err := m.openRegistry(ctx, mrBoot); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { m.home.Close(); m.reg.Close() })
	if err := m.buildManager(); err != nil {
		t.Fatal(err)
	}
	m.compose(ctx)
	t.Cleanup(m.closeStores)
	x.requireDesk(t, m)
	done := make(chan struct{})
	go func() { defer close(done); m.loop(ctx) }()
	t.Cleanup(func() { cancel(); <-done })
	return m
}

// A registry that cannot be read does not show that the role has a later launch:
// the watcher of a kept lead's end goes on until the lead is stopped. Only a
// registry that shows another launch, or none, ends it without a stop.
func TestDevLaunchKeptLeadExpiryReadError(t *testing.T) {
	h := newRSHost(t, time.Hour, 5*time.Hour)
	l := h.restart(rsAlpha)[0]
	x := h.start(1, nil)
	h.back(x, l)
	k, ok := x.m.kept.find(l.role, l.id)
	if !ok {
		t.Fatal("the lead's own end was not noted")
	}

	// m is the daemon with a clock of its own, which stands at the lead's end.
	clock := leadunit.NewFakeClock(k.waiver.NotAfter)
	k.end = NewDevExpiry(k.waiver.NotAfter, clock.Now, nil)
	m := &managedDaemon{daemon: daemon{log: x.log}, drive: x.m.drive}
	m.Clock = clock
	// watch runs the watcher. The context that it returns ends with it, or after
	// 30 s with another error.
	watch := func(k keptLead) context.Context {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		t.Cleanup(cancel)
		go func() { defer cancel(); m.watchKeptLead(ctx, k) }()
		return ctx
	}
	wantEnded := func(watcher context.Context) {
		t.Helper()
		if <-watcher.Done(); watcher.Err() != context.Canceled {
			t.Fatalf("the watcher goes on\nlog:\n%s", x.log)
		}
	}

	// A closed registry answers every read with an error.
	broken := newMRRig(t).reg
	ctl, err := managedController(broken, launcherFuncs(x.m.launch), nil, refusePreflight{}, h.clock)
	if err != nil {
		t.Fatal(err)
	}
	if err := broken.Close(); err != nil {
		t.Fatal(err)
	}
	m.reg, m.ctl = broken, ctl
	watcher := watch(k)
	for range 2 {
		if err := clock.BlockUntil(watcher, 1); err != nil {
			t.Fatalf("the watcher gave the lead up after a read error: %v\nlog:\n%s", err, x.log)
		}
		if !x.has(l) || len(h.signals(l)) != 0 {
			t.Fatal("a read error changed something")
		}
		clock.Advance(managedRetryMax)
	}
	if err := clock.BlockUntil(watcher, 1); err != nil {
		t.Fatal(err)
	}
	m.reg, m.ctl = x.m.reg, x.m.ctl
	clock.Advance(managedRetryMax)
	wantEnded(watcher)
	if s := h.signals(l); !bytes.Equal(s, []byte{brokerwire.DevExpirySignal, brokerwire.DevExpirySignal}) || !m.launchClosed(l.role, l.id) || x.has(l) {
		t.Fatalf("the lead was not stopped after a good read: signals %x\nlog:\n%s", s, x.log)
	}

	later := h.lead(x, rsAlpha)
	unlisted, never := k, k
	unlisted.launch.Intent = strings.Repeat("e", unitid.IntentLen)
	never.role = mrRole(t, rsBeta)
	for name, k := range map[string]keptLead{"closed": k, "not listed any more": unlisted, "no launch": never} {
		wantEnded(watch(k))
		if len(h.signals(later)) != 0 || !x.has(later) || x.m.launchClosed(later.role, later.id) {
			t.Fatalf("%s: a later launch of the role was touched", name)
		}
	}
	h.stop(x)
}

func TestDevExpiryClocks(t *testing.T) {
	for _, tc := range []struct {
		name                  string
		stepAt, wall, elapsed time.Duration
	}{
		{"back just before expiry", 59 * time.Second, -time.Minute, time.Minute},
		{"back after start", time.Second, -time.Hour, time.Minute},
		{"suspend", time.Second, time.Hour, time.Hour},
		{"forward", time.Second, time.Minute, 2 * time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			start := bannerValue().NotAfter.Add(-time.Minute)
			wall, boot := start, handoverTestNow
			e := newDevExpiry(start.Add(time.Minute), func() time.Time { return wall }, func() uint64 { return boot }, nil)
			wall, boot = start.Add(tc.stepAt), handoverTestNow+uint64(tc.stepAt)
			if e.expired() {
				t.Fatal("early expiry")
			}
			wall = start.Add(tc.wall)
			if tc.wall < 0 {
				boot = handoverTestNow + uint64(time.Minute) - 1
				if left := e.remaining(); left != time.Nanosecond {
					t.Fatalf("rollback left %v, want 1 ns", left)
				}
			}
			boot = handoverTestNow + uint64(tc.elapsed)
			if !e.expired() {
				t.Fatal("watch missed the earlier deadline")
			}
			wall = start
			if !e.expired() {
				t.Fatal("expiry was forgotten")
			}
		})
	}
}

func TestDevExpiryClockFailure(t *testing.T) {
	now := bannerValue().NotAfter.Add(-time.Minute)
	for _, ns := range []uint64{0, ^uint64(0)} {
		e := newDevExpiry(now.Add(time.Minute), func() time.Time { return now }, func() uint64 { return ns }, nil)
		if !e.expired() {
			t.Fatal("unreadable or overflowing boot time allowed a start")
		}
	}
}

func TestDevExpiry(t *testing.T) {
	t.Run("StartsRefused", func(t *testing.T) {
		banner := bannerValue()
		clock := leadunit.NewFakeClock(banner.NotAfter.Add(-time.Second))
		r := newMRRigWithClock(t, clock.Now)
		r.define("alpha")
		x := newMRRun(t, r)
		x.cfg.DevLaunch = banner
		x.cfg.Clock = clock
		var calls atomic.Int32
		x.cfg.Drive = func(context.Context, StartGrant, StartRechecks) error {
			calls.Add(1)
			return nil
		}
		m := serveExpiryDaemon(t, x)
		g := r.rootGrant("alpha")
		synctest.Test(t, func(t *testing.T) {
			if err := m.starter.Begin(g); err != nil {
				t.Fatalf("before expiry: %v", err)
			}
			synctest.Wait()
			if n := calls.Load(); n != 1 {
				t.Fatalf("before expiry: %d drive calls", n)
			}
			clock.Advance(time.Second)
			code := StartRefusalCode(m.starter.Begin(g))
			synctest.Wait()
			if n := calls.Load(); code != AdminDevWaiverExpired || n != 1 {
				t.Fatalf("at expiry: %s, %d drive calls", code, n)
			}
		})
	})
	t.Run("RunningLeadsStopped", func(t *testing.T) {
		banner := bannerValue()
		clock := leadunit.NewFakeClock(banner.NotAfter.Add(-time.Second))
		r := newMRRigWithClock(t, clock.Now)
		role := r.define("alpha")
		line, in := r.requested("alpha")
		id := assignment.LaunchID{Epoch: in.Epoch, Intent: in.ID}
		name, _ := mrUnits(t, line)
		b := &expiryBroker{state: brokerwire.StateBody{Unit: name, Loaded: true, Active: "active", Names: []string{name}, DropInPaths: []string{},
			InvocationID: strings.Repeat("a", 32), ControlGroup: "/test.slice/" + name, ControlGroupID: "1:2:3", BootID: mrBoot}}
		ch := leadregistry.DispatchChange{Stage: leadregistry.StageObserved, InvocationID: b.state.InvocationID,
			ControlGroupPath: b.state.ControlGroup, ControlGroupID: b.state.ControlGroupID}
		if _, err := r.reg.RecordDispatch(role, id, unitid.Holder, ch); err != nil {
			t.Fatal(err)
		}
		if _, err := r.reg.RecordOutcomeWith(role, in.ID, in.Epoch, leadregistry.OutcomeLaunched, leadregistry.UnitEvidence{
			InvocationID: ch.InvocationID, ControlGroupPath: ch.ControlGroupPath, ControlGroupID: ch.ControlGroupID, BootID: mrBoot},
			leadregistry.OutcomeOptions{}); err != nil {
			t.Fatal(err)
		}
		x := newMRRun(t, r)
		x.cfg.DevLaunch = banner
		x.cfg.Launcher.Dial = b.dial
		x.cfg.Clock = clock
		m := serveExpiryDaemon(t, x)
		if b.stopped.Load() {
			t.Fatal("holder stopped before expiry")
		}
		clock.Advance(time.Second)
		deadline := time.Now().Add(3 * time.Second)
		for !strings.Contains(x.log.String(), "who=expiry: stopped") && time.Now().Before(deadline) {
			time.Sleep(time.Millisecond)
		}
		e, err := m.reg.Get(role)
		if err != nil || e.Desired != leadregistry.DesiredStopped || !b.stopped.Load() || !b.expiry.Load() || b.starts.Load() != 0 || !m.launchClosed(role, id) {
			t.Fatalf("expiry stop: desired %s, signal %v, expiry %v, starts %d, err %v\n%s", e.Desired, b.stopped.Load(), b.expiry.Load(), b.starts.Load(), err, x.log)
		}
	})
}
