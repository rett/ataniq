//go:build linux && ataniq_devlaunch

package leaddaemon

import (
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
