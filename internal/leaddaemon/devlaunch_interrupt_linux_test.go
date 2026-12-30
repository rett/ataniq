//go:build linux && ataniq_devlaunch

package leaddaemon

import (
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"ataniq/internal/clientapi"
	"ataniq/internal/deskcontrol"
	"ataniq/internal/leadholder/serve"
	"ataniq/internal/leadunit"
)

// TestDevLaunchInterruptCallBound: the daemon still waits when the holder gives
// up on an interrupt and answers, with at least a second for the dial, the
// greeting and the answer's way back.
func TestDevLaunchInterruptCallBound(t *testing.T) {
	if interruptCallBound < serve.InterruptTimeout+time.Second {
		t.Fatalf("the daemon waits %v for an interrupt, the holder takes up to %v", interruptCallBound, serve.InterruptTimeout)
	}
}

// TestDevLaunchInterruptPermit: the dev launch build's check of an interrupt
// reads the installed, verified waiver at each call, passes only at phase 2
// and answers as the check of a send does.
func TestDevLaunchInterruptPermit(t *testing.T) {
	if (&managedDaemon{}).interruptPermit() != nil {
		t.Fatal("a daemon without a drive has a waiver check for an interrupt")
	}
	var phase atomic.Int64
	phase.Store(1)
	f := newPhaseSendFixture(t, &phase)
	permit, send := f.m.interruptPermit(), f.m.sendPermit()
	if permit == nil || send == nil {
		t.Fatal("a daemon with a drive has no waiver check")
	}
	for _, step := range []struct {
		phase     int64
		interrupt error
		send      error
	}{
		{1, errInterruptNotPermitted, errSendNotPermitted},
		{2, nil, nil},
		{1, errInterruptNotPermitted, errSendNotPermitted},
	} {
		phase.Store(step.phase)
		if err := permit(); err != step.interrupt {
			t.Errorf("phase %d: an interrupt: %v, want %v", step.phase, err, step.interrupt)
		}
		if err := send(); err != step.send {
			t.Errorf("phase %d: a send: %v, want %v", step.phase, err, step.send)
		}
	}
}

// TestDevLaunchManagedInterruptPhase: the dev launch build composes interrupt
// only with a waiver of phase 2, and reads the waiver again at each interrupt
// and at each offer. managed_interrupt_linux_test.go holds the interrupt
// itself.
func TestDevLaunchManagedInterruptPhase(t *testing.T) {
	compose := func(t *testing.T, phase *atomic.Int64) (*sendFixture, *intrHolderFake) {
		k := &intrHolderFake{}
		return newSendFixtureWith(t, func(x *mrRun, _ *sendFixture) {
			if phase != nil {
				phaseDrive(x, phase)
			}
			x.cfg.interruptHolders = k
		}), k
	}

	t.Run("NoDriveHasNone", func(t *testing.T) {
		f, k := compose(t, nil)
		if f.m.drive != nil {
			t.Fatal("the fixture has a drive")
		}
		checkNoInterrupt(t, f, k)
	})

	t.Run("PhaseOneHasNone", func(t *testing.T) {
		var phase atomic.Int64
		phase.Store(1)
		f, k := compose(t, &phase)
		if st := f.m.drive.readActivation(); st.Verified == nil || st.Verified.Record.Phase != 1 {
			t.Fatalf("the composed drive reads %+v, want a waiver of phase 1", st)
		}
		checkNoInterrupt(t, f, k)
	})

	t.Run("PhaseTwoInterrupts", func(t *testing.T) {
		var phase atomic.Int64
		phase.Store(2)
		f, k := compose(t, &phase)
		if !f.m.interruptBuilt || !f.m.sendBuilt {
			t.Fatalf("a waiver of phase 2 composed interrupt %v, send %v\nlog:\n%s", f.m.interruptBuilt, f.m.sendBuilt, f.x.log)
		}
		if s, _ := f.status(); !slices.Equal(s.OfferedOps, []string{"stop", "start", "send", "interrupt"}) {
			t.Fatalf("offered %v", s.OfferedOps)
		}
		f.openWindow(deskcontrol.OpStop, deskcontrol.OpInterrupt)
		f.intrWant("i1", resultDone, "")

		phase.Store(1)
		f.x.cfg.Clock.(*leadunit.FakeClock).Advance(clientapi.InterruptSpacing)
		f.intrRefused(k, "i2", clientapi.SendRefusedWaiver)
		if s, _ := f.status(); s.OfferedOps != nil {
			t.Fatalf("offered %v under a waiver of phase 1", s.OfferedOps)
		}
		phase.Store(2)
		f.intrWant("i3", resultDone, "")
		if _, keys := k.seen(); len(keys) != 2 || keys[0].id != "i1" || keys[1].id != "i3" {
			t.Fatalf("holder requests %+v", keys)
		}
	})
}
