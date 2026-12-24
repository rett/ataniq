//go:build linux && !ataniq_devlaunch

package leaddaemon

import (
	"os"
	"testing"
)

// TestInterruptPermitNotBuilt: a build without the dev launch tag has no waiver
// check for an interrupt, with a drive too, so it can compose none.
func TestInterruptPermitNotBuilt(t *testing.T) {
	if (&managedDaemon{}).interruptPermit() != nil {
		t.Fatal("the build has a waiver check for an interrupt without a drive")
	}
	f := newSendFixtureWith(t, func(x *mrRun, _ *sendFixture) {
		withDrive(x, func() ([]byte, error) { return []byte("2"), nil })
		x.cfg.EUID = os.Geteuid
	})
	if f.m.drive == nil || f.m.interruptPermit() != nil {
		t.Fatal("the build has a waiver check for an interrupt, or the fixture no drive")
	}
}
