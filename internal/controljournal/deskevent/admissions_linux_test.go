package deskevent

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"ataniq/internal/controljournal"
	"ataniq/internal/deskcontrol"
)

var phase2 = []deskcontrol.Op{deskcontrol.OpStop, deskcontrol.OpStart, deskcontrol.OpSend, deskcontrol.OpInterrupt}

// window opens a window of epoch 1 over lead-a at launch L1 with every
// operation, on a fresh control connection, and returns the connection.
func (r *rig) window(id deskcontrol.ConnID) {
	r.t.Helper()
	r.rows.set("lead-a", "L1")
	r.open(id)
	r.approve(r.request(id, nonce1, phase2, ref("lead-a", "L1")).ID)
}

func admit(r *rig, id deskcontrol.ConnID, cmd string, op deskcontrol.Op, turn *deskcontrol.Turn) (deskcontrol.Admission, error) {
	return r.d.Admit(deskP, id, deskcontrol.AdmitRequest{
		CommandID: cmd, Epoch: 1, Ref: ref("lead-a", "L1"), Op: op, PayloadDigest: digest, ExpectedTurn: turn,
	})
}

func journalLines(t *testing.T, dir string) int { return len(fileRecords(t, dir)) }

func init() {
	n4("AdmissionLogAppends", func(t *testing.T) {
		r := newRig(t, newOptions(), phase2...)
		c1 := connID(1)
		r.window(c1)
		stop, err := admit(r, c1, "cmd-stop", deskcontrol.OpStop, nil)
		if err != nil {
			t.Fatal(err)
		}
		send, err := admit(r, c1, "cmd-send", deskcontrol.OpSend, &deskcontrol.Turn{Completed: 12, InProgress: true})
		if err != nil {
			t.Fatal(err)
		}
		sendIdle, err := admit(r, c1, "cmd-send-idle", deskcontrol.OpSend, &deskcontrol.Turn{Completed: 12})
		if err != nil {
			t.Fatal(err)
		}
		r.home.session("") // the home is down: a stop is still admitted, with no session
		stopDown, err := admit(r, c1, "cmd-stop-down", deskcontrol.OpStop, nil)
		if err != nil {
			t.Fatal(err)
		}
		// Each command is pending before the restart.
		for _, id := range []string{"cmd-stop", "cmd-send", "cmd-send-idle", "cmd-stop-down"} {
			if c, ok := r.j.Lookup(controljournal.Principal{Issuer: deskP.Issuer, ClientID: deskP.ClientID}, id); !ok || c.State != controljournal.StatePending {
				t.Fatalf("%s before the reopen: %+v %v", id, c, ok)
			}
		}
		if len(r.j.Uncertain()) != 0 {
			t.Fatal("a pending command is listed as uncertain")
		}

		r.reopen()
		byCmd := map[string]controljournal.Record{}
		n := 0
		for _, rec := range fileRecords(t, r.dir) {
			if rec.Kind == controljournal.KindAdmitted {
				byCmd[rec.CommandID] = rec
				n++
			}
		}
		if n != 4 || len(byCmd) != 4 {
			t.Fatalf("%d admitted lines", n)
		}
		type want struct {
			adm     deskcontrol.Admission
			op      controljournal.Op
			turn    string
			session string
		}
		for id, w := range map[string]want{
			"cmd-stop":      {stop, controljournal.OpStop, "", "S1"},
			"cmd-send":      {send, controljournal.OpSend, "12+", "S1"},
			"cmd-send-idle": {sendIdle, controljournal.OpSend, "12", "S1"},
			"cmd-stop-down": {stopDown, controljournal.OpStop, "", ""},
		} {
			g := byCmd[id]
			rec := w.adm.Record
			if g.AdmissionID != rec.AdmissionID || len(g.AdmissionID) != 32 || g.DeskSeq != rec.Seq || g.DeskSeq == 0 ||
				g.Issuer != "instance" || g.ClientID != "desk:owner" || g.ConnHash != deskcontrol.HashConn(c1) ||
				g.WindowEpoch != 1 || g.Target != "lead-a" || g.LaunchID != "L1" || g.Op != w.op ||
				g.PayloadDigest != digest || g.ExpectedTurn != w.turn || g.BoundSession != w.session {
				t.Fatalf("%s:\n record %+v\n admission %+v", id, g, rec)
			}
			// After the restart the command is uncertain, with the same
			// admission ID, so a recovered receipt is the same receipt.
			c, ok := r.j.Lookup(controljournal.Principal{Issuer: deskP.Issuer, ClientID: deskP.ClientID}, id)
			if !ok || c.State != controljournal.StateUncertain || c.Reason != controljournal.ReasonRestart || c.AdmissionID != rec.AdmissionID || c.DeskSeq != rec.Seq {
				t.Fatalf("%s after the reopen: %+v %v", id, c, ok)
			}
		}
		if got := len(r.j.Uncertain()); got != 4 {
			t.Fatalf("Uncertain lists %d", got)
		}
		// The admission's sequence number is the desk's: the admitted lines
		// and the desk events are ordered by one counter, and the raw
		// connection ID is nowhere.
		seqs := map[uint64]bool{}
		for _, rec := range fileRecords(t, r.dir) {
			if rec.DeskSeq != 0 {
				if seqs[rec.DeskSeq] {
					t.Fatalf("desk_seq %d twice", rec.DeskSeq)
				}
				seqs[rec.DeskSeq] = true
			}
		}
		file, _ := os.ReadFile(filepath.Join(r.dir, controljournal.FileName))
		if bytes.Contains(file, c1[:]) {
			t.Fatal("the raw connection ID is in the journal")
		}
	})

	// The desk admits one command ID for two principals, and the journal
	// holds them as two commands: both are admitted, each is found under its
	// own principal, and after a restart each is uncertain with its own
	// admission ID, so a recovered receipt is the right receipt.
	n4("SameCommandIDTwoPrincipals", func(t *testing.T) {
		r := newRig(t, newOptions(), phase2...)
		otherP := deskcontrol.Principal{Issuer: deskP.Issuer, ClientID: "desk:other"}
		jp := func(p deskcontrol.Principal) controljournal.Principal {
			return controljournal.Principal{Issuer: p.Issuer, ClientID: p.ClientID}
		}
		c1, c2 := connID(1), connID(40)
		r.window(c1)
		r.rows.set("lead-a", "L1")
		if err := r.d.OpenControl(connCtx{context.Background(), c2}, otherP, c2); err != nil {
			t.Fatal(err)
		}
		info, err := r.d.Request(otherP, c2, deskcontrol.WindowRequest{Targets: []deskcontrol.TargetRef{ref("lead-a", "L1")}, Ops: phase2, Nonce: nonce2})
		if err != nil {
			t.Fatal(err)
		}
		r.approve(info.ID)

		first, err := admit(r, c1, "cmd-1", deskcontrol.OpStop, nil)
		if err != nil {
			t.Fatal(err)
		}
		second, err := r.d.Admit(otherP, c2, deskcontrol.AdmitRequest{
			CommandID: "cmd-1", Epoch: 1, Ref: ref("lead-a", "L1"), Op: deskcontrol.OpStop, PayloadDigest: digest,
		})
		if err != nil {
			t.Fatalf("the second principal's cmd-1: %v", err)
		}
		if first.Record.AdmissionID == second.Record.AdmissionID {
			t.Fatal("two admissions share an ID")
		}
		check := func(j *controljournal.Journal, state controljournal.State) {
			t.Helper()
			for p, want := range map[deskcontrol.Principal]string{deskP: first.Record.AdmissionID, otherP: second.Record.AdmissionID} {
				c, ok := j.Lookup(jp(p), "cmd-1")
				if !ok || c.State != state || c.AdmissionID != want || c.ClientID != p.ClientID {
					t.Fatalf("%s: %+v %v, want %s admission %s", p.ClientID, c, ok, state, want)
				}
			}
		}
		check(r.j, controljournal.StatePending)
		var admitted []controljournal.Record
		for _, rec := range fileRecords(t, r.dir) {
			if rec.Kind == controljournal.KindAdmitted {
				admitted = append(admitted, rec)
			}
		}
		if len(admitted) != 2 || admitted[0].ClientID == admitted[1].ClientID {
			t.Fatalf("admitted lines: %+v", admitted)
		}

		j := r.reopen()
		check(j, controljournal.StateUncertain)
		if got := len(j.Uncertain()); got != 2 {
			t.Fatalf("Uncertain lists %d", got)
		}
		// After the restart each principal's repeat is refused as its own
		// duplicate and carries its own earlier command.
		r.d = r.desk(j, phase2...)
		r.rows.set("lead-a", "L1")
		r.open(c1)
		r.approve(r.request(c1, nonce1, phase2, ref("lead-a", "L1")).ID)
		var dup *controljournal.DuplicateError
		if _, err := admit(r, c1, "cmd-1", deskcontrol.OpStop, nil); !errors.Is(err, controljournal.ErrDuplicate) ||
			!errors.As(err, &dup) || dup.Command.AdmissionID != first.Record.AdmissionID {
			t.Fatalf("the first principal's repeat: %v", err)
		}
		if err := r.d.OpenControl(connCtx{context.Background(), c2}, otherP, c2); err != nil {
			t.Fatal(err)
		}
		info, err = r.d.Request(otherP, c2, deskcontrol.WindowRequest{Targets: []deskcontrol.TargetRef{ref("lead-a", "L1")}, Ops: phase2, Nonce: nonce2})
		if err != nil {
			t.Fatal(err)
		}
		r.approve(info.ID)
		dup = nil
		if _, err := r.d.Admit(otherP, c2, deskcontrol.AdmitRequest{
			CommandID: "cmd-1", Epoch: 1, Ref: ref("lead-a", "L1"), Op: deskcontrol.OpStop, PayloadDigest: digest,
		}); !errors.Is(err, controljournal.ErrDuplicate) || !errors.As(err, &dup) || dup.Command.AdmissionID != second.Record.AdmissionID {
			t.Fatalf("the second principal's repeat: %v", err)
		}
	})

	n4("AdmissionLogFailureAdmitsNothing", func(t *testing.T) {
		check := func(t *testing.T, r *rig, id deskcontrol.ConnID, cmd string, sentinel error) {
			t.Helper()
			before, _ := os.ReadFile(filepath.Join(r.dir, controljournal.FileName))
			_, err := admit(r, id, cmd, deskcontrol.OpStop, nil)
			if !errors.Is(err, deskcontrol.ErrJournal) || !errors.Is(err, sentinel) {
				t.Fatalf("Admit: %v, want ErrJournal and %v", err, sentinel)
			}
			after, _ := os.ReadFile(filepath.Join(r.dir, controljournal.FileName))
			if string(after) != string(before) {
				t.Fatal("a line was written")
			}
		}

		t.Run("broken", func(t *testing.T) {
			r := newRig(t, newOptions(), phase2...)
			c1 := connID(1)
			r.window(c1)
			if _, err := admit(r, c1, "cmd-1", deskcontrol.OpStop, nil); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(r.dir, controljournal.FileName)
			if err := os.Rename(path, path+".moved"); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, nil, 0600); err != nil { // a name that is not the open file
				t.Fatal(err)
			}
			if _, err := admit(r, c1, "cmd-2", deskcontrol.OpStop, nil); !errors.Is(err, deskcontrol.ErrJournal) || !errors.Is(err, controljournal.ErrBroken) {
				t.Fatalf("the failing Admit: %v", err)
			}
			if b, _ := os.ReadFile(path); len(b) != 0 {
				t.Fatal("a line was written")
			}
			// Every later admission is refused by the broken journal.
			check(t, r, c1, "cmd-3", controljournal.ErrBroken)
			if _, ok := r.j.Lookup(controljournal.Principal{Issuer: deskP.Issuer, ClientID: deskP.ClientID}, "cmd-2"); ok {
				t.Fatal("a refused admission is known to the journal")
			}
		})

		t.Run("full", func(t *testing.T) {
			// The bound is set just above the file as Create and the window
			// leave it, so the first admission does not fit.
			probe := newRig(t, newOptions(), phase2...)
			probe.window(connID(1))
			size, _ := os.Stat(filepath.Join(probe.dir, controljournal.FileName))

			opts := newOptions()
			opts.MaxSize = size.Size() + 10
			r := newRig(t, opts, phase2...)
			r.window(connID(1))
			check(t, r, connID(1), "cmd-1", controljournal.ErrFull)
			// A refusal for size does not break the journal.
			if err := r.j.Event(controljournal.Record{Kind: controljournal.KindBrakeOff, DeskSeq: 99}); errors.Is(err, controljournal.ErrBroken) {
				t.Fatalf("ErrFull broke the journal: %v", err)
			}
		})

		t.Run("duplicate", func(t *testing.T) {
			// A command ID that the journal already holds, written before the
			// Desk was made, as after a restart: refused with ErrDuplicate in
			// the chain and no second line.
			r := newRig(t, newOptions(), phase2...)
			old := controljournal.Admitted{
				CommandID: "cmd-1", AdmissionID: "0123456789abcdef0123456789abcdef", DeskSeq: 1, Issuer: "instance", ClientID: "desk:owner",
				ConnHash: deskcontrol.HashConn(connID(9)), WindowEpoch: 1, Target: "lead-a", LaunchID: "L1", Op: controljournal.OpStop, PayloadDigest: digest,
			}
			if err := r.j.Admitted(old); err != nil {
				t.Fatal(err)
			}
			_ = r.j.Close()
			j, err := controljournal.Open(r.dir, r.opts)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = j.Close() })
			r.j = j
			r.d = r.desk(j, phase2...)
			c1 := connID(1)
			r.window(c1)
			lines := journalLines(t, r.dir)
			check(t, r, c1, "cmd-1", controljournal.ErrDuplicate)
			if journalLines(t, r.dir) != lines {
				t.Fatal("a second line was written")
			}
			var dup *controljournal.DuplicateError
			_, err = admit(r, c1, "cmd-1", deskcontrol.OpStop, nil)
			if !errors.As(err, &dup) || dup.Command.AdmissionID != old.AdmissionID || dup.Command.State != controljournal.StateUncertain {
				t.Fatalf("the earlier command is not in the chain: %v", err)
			}
		})
	})
}
