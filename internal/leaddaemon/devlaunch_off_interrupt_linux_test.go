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

// TestManagedInterruptNotBuilt: a build without the dev launch tag composes no
// interrupt, with a drive too, and lead.interrupt is answered as an unknown
// operation is.
func TestManagedInterruptNotBuilt(t *testing.T) {
	for _, drive := range []bool{false, true} {
		k := &intrHolderFake{}
		f := newSendFixtureWith(t, func(x *mrRun, _ *sendFixture) {
			x.cfg.interruptHolders = k
			if drive {
				withDrive(x, func() ([]byte, error) { return []byte("2"), nil })
				x.cfg.EUID = os.Geteuid
			}
		})
		if (f.m.drive != nil) != drive {
			t.Fatalf("the fixture has a drive: %v, want %v", f.m.drive != nil, drive)
		}
		checkNoInterrupt(t, f, k)
	}
}
