package leaddaemon

import (
	"context"

	"ataniq/internal/approval/controlcard"
	"ataniq/internal/deskcontrol"
)

// The wire tests can run unchanged on a daemon without the desk operations.
// Only this test build can supply the fake policy judgment and lifecycle.
func (h *deskOperations) setStartFixture(d *managedDrive) {
	h.m.cfg.DeskRecheck = h.m.cfg.RootRecheck
	h.starts.judge = func(StartPlan) error { return nil }
	if h.m.cfg.Plan != nil {
		h.starts.planner.boundFacts = h.m.cfg.Plan
	}
	h.starts.drive = d.driveGranted
}

func (h *deskOperations) clearStartPolicy() { h.starts.judge = nil }

func (f *startFixture) pendingStartCard(id string) (controlcard.Card, string) {
	f.p.t.Helper()
	shown, code := f.seat.show(id)
	card, err := controlcard.Decode(shown.Card)
	if code != "" || err != nil || shown.State != "pending" || card.Kind != controlcard.KindStart || card.Start == nil {
		f.p.t.Fatalf("pending start card = %+v, code %s, error %v", shown, code, err)
	}
	return card, shown.ExpiresAt
}

// driveWith replaces the drive of the desk's start commands.
func (f *startFixture) driveWith(drive func(context.Context, StartGrant, StartRechecks, *deskcontrol.Admission) DriveResult) {
	f.p.t.Helper()
	h, ok := f.x.desk.h.(*deskOperations)
	if !ok {
		f.p.t.Fatalf("the desk's handler is %T", f.x.desk.h)
	}
	h.starts.drive = drive
}
