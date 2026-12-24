//go:build linux && ataniq_devlaunch

package leaddaemon

import (
	"sync/atomic"
	"testing"
)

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
