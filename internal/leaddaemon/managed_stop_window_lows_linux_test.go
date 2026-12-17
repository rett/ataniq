package leaddaemon

import (
	"fmt"
	"testing"
	"time"

	"ataniq/internal/deskcontrol"
	"ataniq/internal/homegate"
	"ataniq/internal/leadunit"
)

func init() {
	cgCase("StopWindowExtendsOnlyOnTransition", func(t *testing.T) {
		r := newControlRig(t)
		r.define("alpha")
		_, launch := r.requested("alpha")
		x := newMRRun(t, r)
		clock := leadunit.NewFakeClock(cgStart)
		x.cfg.Clock = clock
		x.home.rows = []homegate.SnapshotRow{mrRow(t, r, "alpha")}
		m := composeDeskFixture(t, x)
		principal := r.owner()
		p := openOpsPeer(t, x, principal)
		p.launch = fmt.Sprintf("launch/%d/%s", launch.Epoch, launch.ID)
		req, err := m.desk.Request(principal, m.desk.State(principal).Conn, deskcontrol.WindowRequest{
			Ops: []deskcontrol.Op{deskcontrol.OpStop}, Targets: m.targetsOf(principal), Nonce: cgNonce,
		})
		if err != nil {
			t.Fatal(err)
		}
		win, err := m.desk.DecideVerified(req.ID, true, fixtureDecision)
		if err != nil {
			t.Fatal(err)
		}

		clock.Advance(time.Second)
		expectStop(t, p.ask("lead.stop", p.stopParams("first-stop", win.Window.Epoch)))
		first := m.desk.State(principal).Window
		if first == nil || !first.IdleDeadline.Equal(win.Window.IdleDeadline.Add(time.Second)) {
			t.Fatalf("stop did not extend the idle deadline from %v: %+v", win.Window.IdleDeadline, first)
		}

		// Use a fresh command ID so the second stop goes through admission.
		clock.Advance(time.Second)
		expectStop(t, p.ask("lead.stop", p.stopParams("stop-again", win.Window.Epoch)))
		second := m.desk.State(principal).Window
		if second == nil || !second.IdleDeadline.Equal(first.IdleDeadline) {
			t.Fatalf("stop of a resting launch changed the idle deadline from %v: %+v", first.IdleDeadline, second)
		}
	})
}
