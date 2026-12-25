//go:build linux && ataniq_devlaunch

package leaddaemon

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"ataniq/internal/activation"
	"ataniq/internal/clientapi"
	"ataniq/internal/deskcontrol"
)

// A dev waiver may say phase 1 or 2. A waiver of phase 2 passes the dev start
// checks as one of phase 1 does, and adds two operations, send and interrupt:
// the desk's windows may then allow them beside stop and start. The phase
// alone sends and interrupts nothing: a window must list the operation, and
// the lead's holder must say it takes messages, or an interrupt
// (devlaunch_send_linux_test.go, devlaunch_interrupt_linux_test.go).

// phaseTwoDrive is preflightDevDrive with a valid waiver of phase 2.
func phaseTwoDrive(x *mrRun) {
	preflightDevDrive(x, true)
	seams := x.cfg.driveSeams
	x.cfg.driveSeams = func(d *managedDrive) {
		seams(d)
		read := d.readActivation
		d.readActivation = func() activation.State {
			st := read()
			v := *st.Verified
			v.Record.Phase = 2
			st.Verified = &v
			return st
		}
	}
}

func TestDevWaiverPhaseTwo(t *testing.T) {
	t.Run("PreflightPassesPhaseOneAndTwo", func(t *testing.T) {
		for _, phase := range []int{1, 2} {
			f := newPreflightFixture(t)
			f.state.Verified.Record.Phase = phase
			f.check(t, context.Background(), "", 1, 4, 1)
		}
	})

	t.Run("ComposedStartReachesTheHome", func(t *testing.T) {
		lookups := preflightDaemonLookups(t)
		f := &dsjFixture{startFixture: newStartFixtureWith(t, phaseTwoDrive)}
		f.planner = managedPlanner{plan: f.m.cfg.Plan, boundFacts: f.m.cfg.Plan}
		f.dsjCompose(f.m.drive)
		if st := f.m.drive.readActivation(); st.Verified == nil || st.Verified.Record.Phase != 2 {
			t.Fatalf("the composed drive reads %+v, want a waiver of phase 2", st)
		}
		starts := f.x.broker.starts()
		id := f.card()
		digest := f.seat.digest(id)
		f.approve(id)
		r := f.start(id, "approved")
		f.m.startWorkers.Wait()
		var got struct{ Receipt clientapi.LeadReceipt }
		if !r.OK || json.Unmarshal(r.Result, &got) != nil || got.Receipt.Result != resultNotDone || got.Receipt.Reason != codeDriveLaunchRefused {
			t.Fatalf("refused bind receipt = %+v", r)
		}
		// The preflight ran to its end (the daemon account was looked up) and
		// the home received the bind.
		checkPreflightBind(t, f.x.home, id, digest)
		if strings.Contains(f.x.log.String(), "lifecycle preflight refused") || lookups.Load() != 1 {
			t.Fatalf("daemon lookups %d, log %s", lookups.Load(), f.x.log)
		}
		if len(f.home.calls) != 0 || f.x.broker.starts() != starts {
			t.Fatalf("fixture binds %d, launcher starts %d", len(f.home.calls), f.x.broker.starts()-starts)
		}
	})

	t.Run("AddsSendAndInterrupt", func(t *testing.T) {
		withInterrupt := [][]deskcontrol.Op{
			{deskcontrol.OpInterrupt}, {deskcontrol.OpStart, deskcontrol.OpInterrupt},
			{deskcontrol.OpStop, deskcontrol.OpStart, deskcontrol.OpSend, deskcontrol.OpInterrupt},
		}
		request := func(f *startFixture, ops []deskcontrol.Op) error {
			p := f.x.r.owner()
			_, err := f.m.desk.Request(p, f.m.desk.State(p).Conn, deskcontrol.WindowRequest{Ops: ops, Targets: f.m.targetsOf(p), Nonce: cgNonce})
			return err
		}
		f := newStartFixtureWith(t, phaseTwoDrive)
		if st := f.m.drive.readActivation(); st.Verified == nil || st.Verified.Record.Phase != 2 {
			t.Fatalf("the composed drive reads %+v, want a waiver of phase 2", st)
		}
		p := f.x.r.owner()
		// Stop, start, send and interrupt pass the check of the request and
		// meet the open window instead.
		for _, ops := range append([][]deskcontrol.Op{
			{deskcontrol.OpStop, deskcontrol.OpStart}, {deskcontrol.OpSend}, {deskcontrol.OpStop, deskcontrol.OpSend},
			{deskcontrol.OpStop, deskcontrol.OpStart, deskcontrol.OpSend},
		}, withInterrupt...) {
			if err := request(f, ops); !errors.Is(err, deskcontrol.ErrWindowOpen) {
				t.Errorf("a window request for %v: %v, want %v", ops, err, deskcontrol.ErrWindowOpen)
			}
		}
		if w := f.m.desk.State(p).Window; w == nil || !slices.Equal(w.Ops, []deskcontrol.Op{deskcontrol.OpStart}) {
			t.Errorf("the open window is %+v, want one that allows start alone", w)
		}

		// At phase 1 a request that names interrupt is malformed.
		var phase atomic.Int64
		phase.Store(1)
		one := newStartFixtureWith(t, func(x *mrRun) { phaseDrive(x, &phase) })
		if st := one.m.drive.readActivation(); st.Verified == nil || st.Verified.Record.Phase != 1 {
			t.Fatalf("the composed drive reads %+v, want a waiver of phase 1", st)
		}
		for _, ops := range withInterrupt {
			if err := request(one, ops); !errors.Is(err, deskcontrol.ErrBadRequest) {
				t.Errorf("phase 1: a window request for %v: %v, want %v", ops, err, deskcontrol.ErrBadRequest)
			}
		}
	})
}
