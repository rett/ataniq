//go:build linux && ataniq_devlaunch

package leaddaemon

import (
	"testing"

	"ataniq/internal/leadholder/wire"
)

// TestDevManagedStartDrive: the dev launch build's D2 is the waived proof
// (devlaunch-pk4-waived), when the waiver lists pk4-client, and spec-missing
// when it does not; the rest of the drive is the untagged one.
func TestDevManagedStartDrive(t *testing.T) {
	t.Run("WaivedProofThenReleased", func(t *testing.T) {
		x := newDVRig(t)
		x.act = devPK4Act(pk4WaiverCheck)
		x.holder(x.at(wire.StartWaiting), x.at(wire.StartPreparing), x.at(wire.StartLaunched),
			x.at(wire.StartReported), x.at(wire.StartJudged), x.at(wire.StartReleased))
		res := x.drive()
		wantResult(t, res, resultDone, codeDevLocalRelease)
		if x.life.count("workload") != 1 || len(x.life.closes()) != 0 {
			t.Fatalf("calls %+v", x.life.calls)
		}
		seen := x.net.wait(t)
		if len(seen) != 6 {
			t.Fatalf("%d connections, want the proof and five polls", len(seen))
		}
		pk4NoSpec(t, seen)
		if phaseLines(x.log(), wire.StartWaiting) != 0 || phaseLines(x.log(), wire.StartPreparing) != 1 {
			t.Fatalf("log:\n%s", x.log())
		}
	})

	t.Run("WaiverWithoutTheWordIsSpecMissing", func(t *testing.T) {
		x := newDVRig(t)
		x.act = devPK4Act("other-check")
		x.holder(x.at(wire.StartWaiting))
		res := x.drive()
		wantResult(t, res, resultNotDone, codeSpecMissing)
		if x.net.calls.Load() != 0 || x.life.count("workload") != 0 {
			t.Fatal("the holder was dialled, or a workload asked, without the waiver's word")
		}
		x.wantClosed(res)
	})
}
