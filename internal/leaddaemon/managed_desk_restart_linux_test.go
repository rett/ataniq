package leaddaemon

import (
	"errors"
	"testing"

	"ataniq/internal/clientapi"
	"ataniq/internal/controljournal"
	"ataniq/internal/deskcontrol"
	"ataniq/internal/homegate"
)

func TestManagedDeskRestart(t *testing.T) {
	x, m, _ := stopFixture(t, false)
	r := x.r
	p := r.owner()
	c := m.desk.State(p).Conn
	ref := m.targetsOf(p)[0]
	req := deskcontrol.AdmitRequest{CommandID: "brake1", Ref: ref, Op: deskcontrol.OpBrakeStop, PayloadDigest: mrHex("21")}
	if _, err := m.desk.AdmitBrake(p, c, req); err != nil {
		t.Fatal(err)
	}
	if err := m.desk.BrakeOffFromSeat(p); err != nil {
		t.Fatal(err)
	}
	if err := m.desk.LockFromConsole(p, c); err != nil {
		t.Fatal(err)
	}
	closeSweepStores(t, m)
	next := newMRRun(t, r)
	next.home.rows = []homegate.SnapshotRow{mrRow(t, r, "alpha")}
	take := next.cfg.TakeDesk
	next.cfg.TakeDesk = func(h clientapi.ManagedHandler, opts clientapi.ManagedOptions, desk clientapi.DeskOptions) (DeskServer, error) {
		s := opts.Gate.(*deskcontrol.Desk).State(p)
		if !s.Locked || !s.BrakeOff || s.LockGen != 2 || s.LockedBy != "console" || s.BrakeOffBy != "seat" || s.HasConn || s.Window != nil || s.Pending != nil {
			t.Fatalf("state at listener handoff: %+v", s)
		}
		return take(h, opts, desk)
	}
	m = composeDeskFixture(t, next)
	if next.desk == nil {
		t.Fatal(next.log)
	}
	openOpsPeer(t, next, p)
	c = m.desk.State(p).Conn
	req.CommandID = "brake2"
	if _, err := m.desk.AdmitBrake(p, c, req); !errors.Is(err, deskcontrol.ErrBrakeOff) {
		t.Fatal(err)
	}
	if err := m.desk.UnlockAt(p, 1); !errors.Is(err, deskcontrol.ErrLockChanged) {
		t.Fatal(err)
	}
	if err := m.desk.UnlockAt(p, 2); err != nil {
		t.Fatal(err)
	}
	if _, err := m.desk.AdmitBrake(p, c, req); !errors.Is(err, deskcontrol.ErrRate) {
		t.Fatal(err)
	}
	closeSweepStores(t, m)
	last := newMRRun(t, r)
	m = composeDeskFixture(t, last)
	if m.desk == nil {
		t.Fatal(last.log)
	}
	if s := m.desk.State(p); s.Locked || s.BrakeOff || s.LockGen != 2 || s.HasConn {
		t.Fatalf("explicit unlock: %+v", s)
	}
}

func TestManagedDeskRestartRefusesUncertainEvidence(t *testing.T) {
	for _, kind := range []string{"lock", "brake", "gap", "unlock", "interrupted seat lock"} {
		t.Run(kind, func(t *testing.T) {
			r := newMRRig(t)
			m := composeDeskFixture(t, newMRRun(t, r))
			p := r.owner()
			var err error
			switch kind {
			case "lock", "brake":
				m.journal.Break()
				if kind == "lock" {
					err = m.desk.LockFromSeat(p)
				} else {
					err = m.desk.BrakeOff(p)
				}
			case "gap":
				err = m.journal.Event(controljournal.Record{Kind: controljournal.KindBrakeOff, Issuer: p.Issuer, ClientID: p.ClientID, DeskSeq: 2})
			case "unlock":
				err = m.journal.Event(controljournal.Record{Kind: controljournal.KindUnlocked, Issuer: p.Issuer, ClientID: p.ClientID, DeskSeq: 1, Reason: "seat"})
			case "interrupted seat lock":
				err = m.journal.Event(controljournal.Record{Kind: controljournal.KindSeatAct, Issuer: p.Issuer, ClientID: p.ClientID, Reason: "lock", SeatKeyID: fixtureDecision.SeatKeyID})
			}
			if err != nil {
				t.Fatal(err)
			}
			closeSweepStores(t, m)
			x := newMRRun(t, r)
			m = composeDeskFixture(t, x)
			if m.desk != nil || x.desk != nil || m.adminL != nil || x.gate.served != 0 {
				t.Fatal("accepted unverifiable history")
			}
		})
	}
}

func TestManagedDeskRestartDiscardsWindow(t *testing.T) {
	x, m, _ := stopFixture(t, false)
	p := x.r.owner()
	c := m.desk.State(p).Conn
	q := deskcontrol.WindowRequest{Targets: m.targetsOf(p), Ops: []deskcontrol.Op{deskcontrol.OpStart}, Nonce: cgNonce}
	req, err := m.desk.Request(p, c, q)
	if err != nil {
		t.Fatal(err)
	}
	out, err := m.desk.DecideVerified(req.ID, true, fixtureDecision)
	if err != nil || out.Window == nil {
		t.Fatal(err)
	}
	closeSweepStores(t, m)
	next := newMRRun(t, x.r)
	m = composeDeskFixture(t, next)
	if m.desk == nil {
		t.Fatal(next.log)
	}
	if s := m.desk.State(p); s.Window != nil || s.Pending != nil || s.HasConn {
		t.Fatal(s)
	}
	if _, err := m.desk.DecideVerified(req.ID, true, fixtureDecision); !errors.Is(err, deskcontrol.ErrVoid) {
		t.Fatal(err)
	}
}
