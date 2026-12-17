package deskevent

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"ataniq/internal/clientapi"
	"ataniq/internal/controljournal"
	"ataniq/internal/deskcontrol"
)

func recoverRig(t *testing.T, r *rig, data []byte) (*deskcontrol.Desk, error) {
	t.Helper()
	return deskcontrol.New(deskcontrol.Config{
		Now: r.opts.Now, Rand: r.opts.Rand, Directory: r.rows, Home: r.home, Admissions: Admissions(r.j),
		EndConn: func(deskcontrol.Principal, deskcontrol.ConnID) {},
		Limits:  deskcontrol.Limits{BrakePerHour: 2, RequestsPerHour: 1},
		Recover: func(visit func(deskcontrol.Restriction) error) error {
			return Recover(bytes.NewReader(data), deskP.Issuer, visit)
		},
	})
}

func restartBytes(t *testing.T, r *rig) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(r.dir, controljournal.FileName))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestRecoveryPerRunSequence(t *testing.T) {
	r := newRig(t, newOptions())
	put := func(kind controljournal.Kind, seq uint64, reason string) {
		t.Helper()
		if err := r.j.Event(controljournal.Record{Kind: kind, DeskSeq: seq, Reason: reason, Issuer: deskP.Issuer, ClientID: deskP.ClientID}); err != nil {
			t.Fatal(err)
		}
	}
	put(controljournal.KindUnlocked, 2, "root")
	if d, err := recoverRig(t, r, restartBytes(t, r)); err == nil || d != nil {
		t.Fatal("accepted gap")
	}
	put(controljournal.KindBrakeOff, 1, "seat")
	r.reopen()
	put(controljournal.KindBrakeOff, 1, "")
	if err := r.j.Event(controljournal.Record{Kind: controljournal.KindSeatAct, Reason: "unlock", Issuer: deskP.Issuer, ClientID: deskP.ClientID, SeatKeyID: digest[:16]}); err != nil {
		t.Fatal(err)
	}
	data := restartBytes(t, r)
	d, err := recoverRig(t, r, data)
	if err != nil {
		t.Fatal(err)
	}
	if s := d.State(deskP); s.LockGen != 2 || s.Locked || !s.BrakeOff || s.BrakeOffBy != "" {
		t.Fatalf("seat intent unlocked desk: %+v", s)
	}
	put(controljournal.KindUnlocked, 1, "seat")
	for _, bad := range [][]byte{data[:len(data)-1], restartBytes(t, r)} {
		if d, err := recoverRig(t, r, bad); err == nil || d != nil {
			t.Fatal("accepted torn or duplicate evidence")
		}
	}
}

func TestRecoveryPendingLimit(t *testing.T) {
	r := newRig(t, newOptions())
	history := func(waiting uint64) []byte {
		t.Helper()
		data := restartBytes(t, r)
		// The first two lines are the header and run. Put sequence 1 last
		// so both cases have a complete, otherwise valid desk history.
		for i := uint64(0); i <= waiting; i++ {
			seq := i + 2
			if i == waiting {
				seq = 1
			}
			rec := controljournal.Record{
				N: i + 3, At: r.opts.Now(), DeskSeq: seq, Kind: controljournal.KindBrakeOff,
				Issuer: deskP.Issuer, ClientID: deskP.ClientID,
			}
			if seq%2 == 0 {
				rec.Kind, rec.Reason = controljournal.KindUnlocked, "root"
			}
			line, err := controljournal.Encode(rec)
			if err != nil {
				t.Fatal(err)
			}
			data = append(data, line...)
		}
		return data
	}
	d, err := recoverRig(t, r, history(1024))
	if err != nil {
		t.Fatal(err)
	}
	if s := d.State(deskP); !s.BrakeOff || s.LockGen != 513 {
		t.Fatalf("did not drain the whole sequence: %+v", s)
	}
	if d, err := recoverRig(t, r, history(1025)); err == nil || d != nil {
		t.Fatal("accepted 1025 waiting records")
	}
}

func TestRestartBrakeChargedOnceAndWindowDiscarded(t *testing.T) {
	r := newRig(t, newOptions())
	c := connID(1)
	r.open(c)
	target := clientapi.DirectoryTarget{Authority: digest, ProjectID: "alpha", LeadRole: "alpha/lead", Generation: 1, BindingID: "with space"}.ID()
	a := ref(target, "L1")
	r.rows.set(a.Target, a.Launch)
	r.rows.set("b", "L2")
	r.rows.set("c", "L3")
	info := r.request(c, nonce1, stopStart, a)
	r.approve(info.ID)
	if _, err := r.d.AdmitBrake(deskP, c, deskcontrol.AdmitRequest{CommandID: "one", Op: deskcontrol.OpBrakeStop, Ref: a, PayloadDigest: digest}); err != nil {
		t.Fatal(err)
	}
	r.reopen()
	d, err := recoverRig(t, r, restartBytes(t, r))
	if err != nil {
		t.Fatal(err)
	}
	if s := d.State(deskP); s.HasConn || s.Window != nil || s.Pending != nil {
		t.Fatal(s)
	}
	if _, err := d.DecideVerified(info.ID, true, testDecision); !errors.Is(err, deskcontrol.ErrVoid) {
		t.Fatal("reused window decision", err)
	}
	c = connID(2)
	if err := d.OpenControl(connCtx{context.Background(), c}, deskP, c); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Request(deskP, c, deskcontrol.WindowRequest{Nonce: nonce2, Targets: []deskcontrol.TargetRef{a}, Ops: stopStart}); !errors.Is(err, deskcontrol.ErrRate) {
		t.Fatal("window request quota", err)
	}
	if _, err := d.Brake(deskP, c, a.Target); !errors.Is(err, deskcontrol.ErrRate) {
		t.Fatal("encoded target spacing", err)
	}
	if _, err := d.Brake(deskP, c, "b"); err != nil {
		t.Fatal("double charge", err)
	}
	if _, err := d.Brake(deskP, c, "c"); !errors.Is(err, deskcontrol.ErrRate) {
		t.Fatal("hourly cap", err)
	}
}
