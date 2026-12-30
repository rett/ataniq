//go:build linux && ataniq_devlaunch

package leaddaemon

import (
	"slices"
	"sync/atomic"
	"testing"

	"ataniq/internal/activation"
	"ataniq/internal/clientapi"
	"ataniq/internal/deskcontrol"
)

// The dev launch build's own check of lead.send: the installed, verified
// waiver's phase, read when the desk is composed and again before each send
// is admitted. managed_send_linux_test.go holds the send itself.

// phaseDrive is preflightDevDrive with a valid waiver whose phase is the value
// of phase at each reading.
func phaseDrive(x *mrRun, phase *atomic.Int64) {
	preflightDevDrive(x, true)
	seams := x.cfg.driveSeams
	x.cfg.driveSeams = func(d *managedDrive) {
		seams(d)
		read := d.readActivation
		d.readActivation = func() activation.State {
			st := read()
			v := *st.Verified
			v.Record.Phase = int(phase.Load())
			st.Verified = &v
			return st
		}
	}
}

func newPhaseSendFixture(t *testing.T, phase *atomic.Int64) *sendFixture {
	t.Helper()
	return newSendFixtureWith(t, func(x *mrRun, _ *sendFixture) { phaseDrive(x, phase) })
}

func TestDevLaunchManagedSendPhase(t *testing.T) {
	t.Run("PhaseOneHasNoSend", func(t *testing.T) {
		var phase atomic.Int64
		phase.Store(1)
		f := newPhaseSendFixture(t, &phase)
		if st := f.m.drive.readActivation(); st.Verified == nil || st.Verified.Record.Phase != 1 {
			t.Fatalf("the composed drive reads %+v, want a waiver of phase 1", st)
		}
		checkNoSend(t, f)
	})

	t.Run("PhaseTwoSends", func(t *testing.T) {
		var phase atomic.Int64
		phase.Store(2)
		f := newPhaseSendFixture(t, &phase)
		if !f.m.sendBuilt {
			t.Fatalf("a waiver of phase 2 composed no send\nlog:\n%s", f.x.log)
		}
		if s, _ := f.status(); !s.Offers(clientapi.WindowOpSend) {
			t.Fatalf("offered %v", s.OfferedOps)
		}
		f.openWindow(deskcontrol.OpStop, deskcontrol.OpSend)
		f.want("s1", "", resultDone, "")

		// The waiver is read again before each send: one of phase 1 refuses
		// the send before its admission and offers send no more.
		phase.Store(1)
		before := f.commands()
		f.refusedBefore(f.send("s2", "", "hello"), clientapi.SendRefusedWaiver)
		if f.commands() != before || len(f.holder.calls()) != 1 {
			t.Fatal("a send under a waiver of phase 1 wrote a command or reached the holder")
		}
		if s, _ := f.status(); s.OfferedOps != nil {
			t.Fatalf("offered %v under a waiver of phase 1", s.OfferedOps)
		}
		phase.Store(2)
		f.want("s3", "", resultDone, "")
		if calls := f.holder.calls(); len(calls) != 2 || !slices.Equal([]string{calls[0].id, calls[1].id}, []string{"s1", "s3"}) {
			t.Fatalf("holder requests %+v", calls)
		}
	})
}
