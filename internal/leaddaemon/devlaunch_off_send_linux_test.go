//go:build linux && !ataniq_devlaunch

package leaddaemon

import (
	"os"
	"testing"
)

// TestManagedSendNotBuilt: a build without the dev launch tag composes no send,
// with a drive too, and lead.send is answered as an unknown operation is.
func TestManagedSendNotBuilt(t *testing.T) {
	f := newSendFixtureWith(t, func(x *mrRun, _ *sendFixture) {
		withDrive(x, func() ([]byte, error) { return []byte("2"), nil })
		x.cfg.EUID = os.Geteuid
	})
	if f.m.drive == nil || f.m.sendPermit() != nil {
		t.Fatal("the build has a waiver check for send, or the fixture no drive")
	}
	checkNoSend(t, f)
}
