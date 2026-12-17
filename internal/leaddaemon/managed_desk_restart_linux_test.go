package leaddaemon

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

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
				if !errors.Is(err, deskcontrol.ErrRevocationUnrecorded) {
					t.Fatalf("lost failure: %v", err)
				}
				state := m.desk.State(p)
				if kind == "lock" && !state.Locked || kind == "brake" && !state.BrakeOff {
					t.Fatal(state)
				}
				err = nil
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
			m = tryComposeDeskFixture(t, x)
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

func TestManagedDeskRestartPinFailures(t *testing.T) {
	for _, stage := range []string{"read", "write", "sync", "check", "crash"} {
		t.Run(stage, func(t *testing.T) {
			r := newMRRig(t)
			m := composeDeskFixture(t, newMRRun(t, r))
			p := r.owner()
			j := m.journal
			pin := filepath.Join(r.state, controlPin)
			if stage == "crash" {
				// Lose the process immediately after listener handoff, without Close.
				if err := j.release(); err != nil {
					t.Fatal(err)
				}
				j.active = false
			} else {
				j.fault = func(op string) error {
					if op == stage {
						return os.ErrPermission
					}
					return nil
				}
				if stage == "check" {
					if err := os.Rename(pin, pin+".saved"); err != nil {
						t.Fatal(err)
					}
				}
				if stage == "write" || stage == "read" {
					for range 2 {
						word := adWord(adCall(t, m.admin, AdminDeskBrakeOff, AdminDeskParams{Account: "ataniq-desk-owner"}, &AdminEmpty{}))
						if word != AdminJournal || !m.desk.State(p).BrakeOff {
							t.Fatal(word, m.desk.State(p))
						}
					}
				} else if err := m.desk.LockFromSeat(p); !errors.Is(err, deskcontrol.ErrRevocationUnrecorded) || !m.desk.State(p).Locked {
					t.Fatal(err, m.desk.State(p))
				}
				if stage == "check" {
					if err := os.Rename(pin+".saved", pin); err != nil {
						t.Fatal(err)
					}
				}
				j.fault = nil
				if j.Available() || m.desk.Unlock(p) == nil {
					t.Fatal("restored authority after uncertain restriction")
				}
			}
			closeSweepStores(t, m)
			before, err := os.ReadFile(pin)
			if err != nil {
				t.Fatal(err)
			}
			next := newMRRun(t, r)
			n := tryComposeDeskFixture(t, next)
			if n.desk != nil || next.desk != nil || n.adminL != nil || next.gate.served != 0 {
				t.Fatal("served unsealed history")
			}
			if after, err := os.ReadFile(pin); err != nil || !bytes.Equal(before, after) {
				t.Fatal("repaired unsealed pin")
			}
		})
	}
}

func awaitCheckpoint[T any](t *testing.T, step string, ch <-chan T) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for %s", step)
		var zero T
		return zero
	}
}

func TestManagedJournalLookupHoldsCheckpointMutex(t *testing.T) {
	r := newMRRig(t)
	j := composeDeskFixture(t, newMRRun(t, r)).journal
	p := r.owner()
	a := deskcontrol.AdmittedRecord{
		Principal: p, Seq: 1, AdmissionID: strings.Repeat("a", 32), CommandID: "retry",
		ConnHash: deskcontrol.HashConn(deskcontrol.ConnID{1}), Target: "alpha", Launch: "one",
		Op: deskcontrol.OpBrakeStop, PayloadDigest: mrHex("4"),
	}
	if err := j.AppendAdmitted(a); err != nil {
		t.Fatal(err)
	}
	if err := j.Outcome(controljournal.Outcome{
		Issuer: p.Issuer, ClientID: p.ClientID, CommandID: a.CommandID, Result: controljournal.ResultDone,
	}); err != nil {
		t.Fatal(err)
	}

	// With no writer or other reader, only Lookup can hold the checkpoint
	// mutex at the index read. The concurrent retry below can be descheduled.
	probed := false
	j.fault = func(stage string) error {
		if stage != "lookup" {
			return nil
		}
		probed = true
		if j.mu.TryLock() {
			j.mu.Unlock()
			t.Error("Lookup left the checkpoint mutex unlocked at the index read")
		}
		return os.ErrPermission
	}
	c, ok := j.Lookup(controljournal.Principal(p), a.CommandID)
	j.fault = nil
	if !probed {
		t.Fatal("Lookup skipped the index read probe")
	}
	if !ok || c.AdmissionID != a.AdmissionID || c.State != controljournal.StateUncertain || c.Reason != "journal-unavailable" {
		t.Fatalf("lookup fault must preserve the admission and withhold success, got %+v, found %v", c, ok)
	}
	if c, ok := j.Lookup(controljournal.Principal(p), a.CommandID); !ok || c.State != controljournal.StateDone {
		t.Fatalf("expected the checkpointed outcome after clearing the fault, got %+v", c)
	}
}

func TestManagedJournalRestartOutcomeCheckpoint(t *testing.T) {
	x, m, _ := stopFixture(t, false)
	p := x.r.owner()
	req := deskcontrol.AdmitRequest{CommandID: "retry", Ref: m.targetsOf(p)[0], Op: deskcontrol.OpBrakeStop, PayloadDigest: mrHex("4")}
	adm, err := m.desk.AdmitBrake(p, m.desk.State(p).Conn, req)
	if err != nil {
		t.Fatal(err)
	}
	h := x.desk.h.(*deskOperations)
	entered, release := make(chan struct{}), make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	defer unblock()
	m.journal.fault = func(stage string) error {
		if stage == "sync" {
			close(entered)
			<-release
			return os.ErrPermission
		}
		return nil
	}
	done := make(chan clientapi.Admitted, 1)
	go func() { done <- h.finish(adm, clientapi.LeadReceipt{Result: resultDone}) }()
	awaitCheckpoint(t, "pin sync", entered)

	// Probe the mutex shared by commit and Lookup from the retry itself.
	// A sync.Mutex wait is not a durable block for synctest.Wait.
	probed := make(chan bool, 1)
	retry := make(chan previousCommand, 1)
	go func() {
		acquired := m.journal.mu.TryLock()
		if acquired {
			m.journal.mu.Unlock()
		}
		probed <- acquired
		old, _ := h.previous(p, req, "")
		retry <- old
	}()
	if awaitCheckpoint(t, "retry lock probe", probed) {
		t.Error("pin sync left the journal mutex unlocked")
	}
	// The underlying index already says done. Neither caller may see it.
	if cmd, ok := m.journal.log.Lookup(controljournal.Principal(p), req.CommandID); !ok || cmd.State != controljournal.StateDone {
		t.Errorf("expected done in the index before pin sync, got %q", cmd.State)
	}
	select {
	case <-done:
		t.Fatal("finish returned before pin sync")
	case <-retry:
		t.Fatal("lookup passed unfinished checkpoint")
	default:
	}
	unblock()
	first := awaitCheckpoint(t, "finish after failed pin sync", done)
	old := awaitCheckpoint(t, "retry after failed pin sync", retry)
	if old.receipt == nil {
		t.Fatal("retry lost admission")
	}
	for _, receipt := range []clientapi.Admitted{first, *old.receipt} {
		if receipt.CommandID != req.CommandID || receipt.Admission != adm.Record.AdmissionID {
			t.Fatalf("lost original admission: %+v", receipt)
		}
		if out, ok := receipt.Receipt.(clientapi.LeadReceipt); !ok || out.Result != resultUncertain || out.Reason != "journal-unavailable" {
			t.Fatalf("failed checkpoint must return journal-unavailable uncertainty, got %+v", receipt)
		}
	}
	if _, err := m.desk.AdmitBrake(p, m.desk.State(p).Conn, req); err == nil {
		t.Fatal("redispatched")
	}
	closeSweepStores(t, m)
	if next := tryComposeDeskFixture(t, newMRRun(t, x.r)); next.desk != nil {
		t.Fatal("served failed checkpoint")
	}
}

func TestManagedDeskRestartAfterDisconnect(t *testing.T) {
	x, m, peer := stopFixture(t, false)
	p := x.r.owner()
	c := m.desk.State(p).Conn
	a := m.targetsOf(p)[0]
	req, err := m.desk.Request(p, c, deskcontrol.WindowRequest{Targets: []deskcontrol.TargetRef{a}, Ops: []deskcontrol.Op{deskcontrol.OpStart}, Nonce: cgNonce})
	if err != nil {
		t.Fatal(err)
	}
	out, err := m.desk.DecideVerified(req.ID, true, fixtureDecision)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.desk.StartRequest(p, c, out.Window.Epoch, a, m.Clock.Now().Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	m.journal.mu.Lock()
	before := m.journal.lines
	m.journal.mu.Unlock()
	peer.c.Close()
	cgEventually(t, "disconnect", func() bool { return !m.desk.State(p).HasConn && m.journal.Available() && m.desk.State(p).Window == nil })
	// The close event is delivered after releasing the desk mutex.
	cgEventually(t, "close checkpoint", func() bool {
		m.journal.mu.Lock()
		defer m.journal.mu.Unlock()
		return m.journal.lines == before+1
	})
	closeSweepStores(t, m)
	next := newMRRun(t, x.r)
	next.home.rows = []homegate.SnapshotRow{mrRow(t, x.r, "alpha")}
	m = composeDeskFixture(t, next)
	if m.desk == nil {
		t.Fatal(next.log)
	}
	if st := m.desk.State(p); st.HasConn || st.Window != nil || st.Pending != nil {
		t.Fatal(st)
	}
	openOpsPeer(t, next, p)
	c = m.desk.State(p).Conn
	req, err = m.desk.Request(p, c, deskcontrol.WindowRequest{Targets: []deskcontrol.TargetRef{a}, Ops: []deskcontrol.Op{deskcontrol.OpStart}, Nonce: cgNonce})
	if err != nil {
		t.Fatal(err)
	}
	out, err = m.desk.DecideVerified(req.ID, true, fixtureDecision)
	if err != nil {
		t.Fatal(err)
	}
	if err = m.desk.CheckStartRequest(p, c, out.Window.Epoch, a); !errors.Is(err, deskcontrol.ErrRate) {
		t.Fatal(err)
	}
}

func TestManagedDeskRestartSeatAuthorizationWriteFailure(t *testing.T) {
	r := newCGRig(t)
	r.seatUp()
	r.svc.cfg.Journal = func(controljournal.Record) error { return os.ErrPermission }
	for _, act := range []string{"lock", "brake-off", "unlock"} {
		if _, code := r.act(act, cgOwner, 0); code == "" {
			t.Fatal("acknowledged", act)
		}
	}
	if st := r.desk.State(cgOwner); !st.Locked || !st.BrakeOff || st.LockGen != 1 {
		t.Fatal(st)
	}
}
