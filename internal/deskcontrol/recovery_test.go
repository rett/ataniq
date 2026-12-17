package deskcontrol

import (
	"errors"
	"testing"
	"time"
)

func replayRestrictions(records ...Restriction) func(*Config) {
	return func(c *Config) {
		c.Recover = func(visit func(Restriction) error) error {
			for _, r := range records {
				r.At = c.Now().Add(-24 * time.Hour) // no proof of elapsed time
				if err := visit(r); err != nil {
					return err
				}
			}
			return nil
		}
	}
}

func TestRecoverySpendAgesAndOrder(t *testing.T) {
	r := newRig(t, func(c *Config) {
		c.Limits.BrakePerHour = 2
		c.Limits.RequestsPerHour = 1
	}, replayRestrictions(
		Restriction{Principal: deskP, Kind: EventRequested, Age: time.Hour},
		Restriction{Principal: deskP, Kind: EventOpened, Age: time.Hour},
		Restriction{Principal: deskP, Op: OpBrakeStop, Target: "a", Age: 10 * time.Second},
		Restriction{Principal: deskP, Op: OpBrakeStop, Target: "b", Age: time.Hour - time.Second},
		Restriction{Principal: deskP, Op: OpBrakeStop, Target: "a", Age: time.Hour},
		Restriction{Principal: deskP, Kind: EventLocked, Actor: "console"},
		Restriction{Principal: deskP, Kind: EventBrakeOff, Actor: "seat"},
		Restriction{Principal: deskP, Kind: EventUnlocked, Actor: "root"},
	))
	if st := r.d.State(deskP); st.Locked || st.BrakeOff || st.Window != nil || st.HasConn || st.LockGen != 1 {
		t.Fatal(st)
	}
	c := r.connect(deskP)
	a := ref("a", "L1")
	r.rows.set(deskP, "b", "L2")
	w := r.windowOps(deskP, c, []Op{OpStart}, a)
	wantErr(t, r.startRequest(deskP, c, w.Epoch, a), nil)
	_, err := r.d.Brake(deskP, c, "b")
	wantErr(t, err, ErrRate)
	r.clk.advance(time.Second)
	_, err = r.d.Brake(deskP, c, "a")
	wantErr(t, err, ErrRate)
	_, err = r.d.Brake(deskP, c, "b")
	wantErr(t, err, nil)
}

func TestRecoveryRevocationFailure(t *testing.T) {
	r := newRig(t, func(c *Config) { c.AppendEvent = func(Event) error { return errors.New("broken") } })
	c := r.connect(deskP)
	wantErr(t, r.d.LockFromConsole(deskP, c), ErrRevocationUnrecorded)
	wantErr(t, r.d.BrakeOff(deskP), ErrRevocationUnrecorded)
	wantErr(t, r.d.BrakeOffFromSeat(deskP), ErrRevocationUnrecorded)
	wantErr(t, r.d.Unlock(deskP), ErrJournal)
	if st := r.d.State(deskP); st.HasConn || !st.Locked || !st.BrakeOff || st.LockGen != 1 {
		t.Fatal(st)
	}
}

func TestRestartSpend(t *testing.T) {
	r := newRig(t, allOps, manyRefusals, func(c *Config) {
		c.Limits.StopsPerMinute = 1
		c.Limits.RequestsPerHour = 1
		c.Limits.BrakePerHour = 1
	}, replayRestrictions(
		Restriction{Principal: otherP, Kind: EventRequested},
		Restriction{Principal: deskP, Kind: EventOpened},
		Restriction{Principal: deskP, Op: OpBrakeStop, Target: "a"},
		Restriction{Principal: deskP, Op: OpStop, Target: "a"},
		Restriction{Principal: otherP, Op: OpInterrupt, Target: "a"},
	))
	if s := r.d.State(deskP); s.Window != nil || s.HasConn || s.Pending != nil || len(r.events()) != 0 {
		t.Fatal(s)
	}
	conn, other := r.connect(deskP), r.connect(otherP)
	a := ref("a", "L1")
	r.rows.set(otherP, "a", "L1")
	r.rows.set(deskP, "b", "L2")
	w := r.windowOps(deskP, conn, []Op{OpStop, OpStart, OpInterrupt}, a)
	for _, op := range []Op{OpStop, OpInterrupt} {
		_, err := r.d.Admit(deskP, conn, areq("command", w.Epoch, a, op))
		wantErr(t, err, ErrRate)
	}
	wantErr(t, r.startRequest(deskP, conn, w.Epoch, a), ErrRate)
	_, err := r.d.Brake(deskP, conn, "b")
	wantErr(t, err, ErrRate)
	q := WindowRequest{Targets: []TargetRef{a}, Ops: []Op{OpStop}, Nonce: nonce}
	_, err = r.d.Request(otherP, other, q)
	wantErr(t, err, ErrRate)
	r.clk.advance(DefaultStartRequestSpacing)
	wantErr(t, r.startRequest(deskP, conn, w.Epoch, a), nil)
	r.admitOK(deskP, conn, areq("stop", w.Epoch, a, OpStop))
	r.admitOK(deskP, conn, areq("interrupt", w.Epoch, a, OpInterrupt))
	r.clk.advance(time.Hour)
	_, err = r.d.Brake(deskP, conn, "b")
	wantErr(t, err, nil)
	_, err = r.d.Request(otherP, other, q)
	wantErr(t, err, nil)
}

func TestRecoveryUnlockRequiresCommit(t *testing.T) {
	r := newRig(t, replayRestrictions(
		Restriction{Principal: deskP, Kind: EventBrakeOff},
		Restriction{Principal: deskP, Kind: EventLocked, Actor: "seat"},
		Restriction{Principal: deskP, Kind: EventLocked, Actor: "console"},
	), func(c *Config) { c.AppendEvent = func(Event) error { return errors.New("failed") } })
	wantErr(t, r.d.UnlockAt(deskP, 1), ErrLockChanged)
	wantErr(t, r.d.Unlock(deskP), ErrJournal)
	s := r.d.State(deskP)
	if s.LockGen != 2 || s.LockedBy != "seat" || !s.Locked || !s.BrakeOff || s.BrakeOffBy != "" || s.LockedAt.IsZero() {
		t.Fatal(s)
	}
}

func TestRecoveryRejectsAmbiguousRestrictions(t *testing.T) {
	r := newRig(t)
	now := r.clk.now()
	for _, bad := range []Restriction{
		{Principal: deskP, Kind: EventUnlocked, Actor: "root", At: now},
		{Principal: deskP, Kind: EventLocked, Actor: "daemon", At: now},
		{Principal: deskP, Kind: EventBrakeOff, At: now.Add(time.Second)},
		{Principal: deskP, Op: OpStop, At: now},
		{Kind: EventBrakeOff, At: now},
	} {
		if err := r.d.restore(bad, now); err == nil {
			t.Fatalf("accepted %+v", bad)
		}
	}
}
