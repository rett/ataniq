package deskcontrol

import (
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"
)

// digest is a payload digest of the right shape.
var digest = strings.Repeat("ab", 32)

// allOps is a config that lets a window allow every operation.
func allOps(c *Config) { c.Ops = []Op{OpStop, OpStart, OpSend, OpInterrupt} }

// manyRefusals lifts the refusal count that closes a window, for a case that
// refuses more than it is about.
func manyRefusals(c *Config) { c.Limits.RefusalsToClose = 1000 }

// windowOps is [rig.window] for the given operations.
func (r *rig) windowOps(p Principal, conn ConnID, ops []Op, refs ...TargetRef) *Window {
	r.t.Helper()
	for _, x := range refs {
		if _, ok := r.rows.Launch(p, x.Target); !ok {
			r.rows.set(p, x.Target, x.Launch)
		}
	}
	req, err := r.d.Request(p, conn, WindowRequest{Targets: refs, Ops: ops, Nonce: nonce})
	if err != nil {
		r.t.Fatalf("Request: %v", err)
	}
	out, err := r.d.Decide(req.ID, true)
	if err != nil || !out.Approved || out.Window == nil {
		r.t.Fatalf("Decide: %+v %v", out, err)
	}
	return out.Window
}

// areq is an admission request for ref under epoch.
func areq(id string, epoch uint64, rf TargetRef, op Op) AdmitRequest {
	q := AdmitRequest{CommandID: id, Epoch: epoch, Ref: rf, Op: op, PayloadDigest: digest}
	if op == OpSend {
		q.ExpectedTurn = &Turn{Completed: 4, InProgress: true}
	}
	return q
}

// admitOK admits and fails the test on a refusal.
func (r *rig) admitOK(p Principal, conn ConnID, q AdmitRequest) Admission {
	r.t.Helper()
	adm, err := r.d.Admit(p, conn, q)
	if err != nil {
		r.t.Fatalf("Admit %s: %v", q.CommandID, err)
	}
	return adm
}

func init() {
	n4("AdmissionExpiresDuringRead", func(t *testing.T) {
		r := newRig(t)
		target := ref("a", "L1")
		conn := r.connect(deskP)
		w := r.window(deskP, conn, target)
		r.d.dir = delayedDirectory{r.rows, func() { r.clk.advance(DefaultAbsoluteTimeout) }}
		_, err := r.d.Admit(deskP, conn, areq("late", w.Epoch, target, OpStop))
		if !errors.Is(err, ErrNoWindow) || len(r.log.records()) != 0 || r.d.State(deskP).Window != nil {
			t.Fatalf("late stop = %v, admissions = %+v", err, r.log.records())
		}
	})

	// The record and the admission hold the full launch ID the console named,
	// whole: no short form, no re-read.
	n4("AdmittedCarriesLaunchID", func(t *testing.T) {
		r := newRig(t)
		long := LaunchID("role-12/intent-" + strings.Repeat("a3f09c", 10))
		conn := r.connect(deskP)
		w := r.window(deskP, conn, ref("a", long), ref("b", "L1"))
		adm := r.admitOK(deskP, conn, areq("cmd-1", w.Epoch, ref("a", long), OpStop))
		recs := r.log.records()
		if len(recs) != 1 || recs[0].Launch != long || adm.Record.Launch != long || adm.Ref.Launch != long {
			t.Fatalf("records %+v, admission %+v", recs, adm)
		}
		if !reflect.DeepEqual(recs[0], adm.Record) {
			t.Fatalf("the record the log got is not the admission's: %+v %+v", recs[0], adm.Record)
		}
		if recs[0].Target != "a" || recs[0].Epoch != w.Epoch || recs[0].Op != OpStop || recs[0].CommandID != "cmd-1" ||
			recs[0].PayloadDigest != digest || recs[0].Principal != deskP {
			t.Fatalf("record: %+v", recs[0])
		}
		// A later change of the directory alters nothing already admitted, and
		// the old launch is no longer admitted.
		r.rows.set(deskP, "a", "L2")
		r.d.LaunchChanged("a", "L2")
		if got := r.log.records(); len(got) != 1 || got[0].Launch != long {
			t.Fatalf("records after the change: %+v", got)
		}
		if adm.Record.Launch != long {
			t.Fatalf("the admission changed: %+v", adm)
		}
		_, err := r.d.Admit(deskP, conn, areq("cmd-2", w.Epoch, ref("a", long), OpStop))
		wantErr(t, err, ErrTargetNotHeld)
		// The answer to the earlier command still names the launch it was
		// admitted at.
		again, err := r.d.Admit(deskP, conn, areq("cmd-1", w.Epoch, ref("a", long), OpStop))
		wantErr(t, err, ErrAlreadyAdmitted)
		if again.Record.Launch != long {
			t.Fatalf("repeat: %+v", again)
		}
	})

	// The home session at admission is stored as it was, and a later change of
	// the session leaves the record alone.
	n4("AdmittedCarriesBoundSession", func(t *testing.T) {
		r := newRig(t)
		conn := r.connect(deskP)
		w := r.window(deskP, conn, ref("a", "L1"))
		r.home.set(HomeView{Session: "key-7/fence-3", ViewFresh: true})
		adm := r.admitOK(deskP, conn, areq("cmd-1", w.Epoch, ref("a", "L1"), OpStart))
		if got := r.log.records(); len(got) != 1 || got[0].BoundSession != "key-7/fence-3" || adm.Record.BoundSession != "key-7/fence-3" {
			t.Fatalf("records %+v, admission %+v", got, adm)
		}
		r.home.set(HomeView{Session: "key-7/fence-4", ViewFresh: true})
		if got := r.log.records(); got[0].BoundSession != "key-7/fence-3" {
			t.Fatalf("the record followed the home: %+v", got)
		}
		again, err := r.d.Admit(deskP, conn, areq("cmd-1", w.Epoch, ref("a", "L1"), OpStart))
		wantErr(t, err, ErrAlreadyAdmitted)
		if again.Record.BoundSession != "key-7/fence-3" {
			t.Fatalf("repeat after the session changed: %+v", again)
		}
		// The dispatch gate, given the record's session, sees the change; with
		// the session of the record it passes.
		in := DispatchInput{
			Principal: deskP, Epoch: adm.Record.Epoch, Target: adm.Record.Target, Launch: adm.Record.Launch,
			BoundSession: adm.Record.BoundSession, TurnHolds: true,
		}
		if v := r.d.GateDispatch(in); v.Pass || v.Hold != HoldSessionChanged {
			t.Fatalf("gate after the session changed: %+v", v)
		}
		r.home.set(HomeView{Session: "key-7/fence-3", ViewFresh: true})
		if v := r.d.GateDispatch(in); !v.Pass {
			t.Fatalf("gate with the bound session: %+v", v)
		}
		r.home.set(HomeView{Session: "key-7/fence-4", ViewFresh: true})
		// A new admission binds the new session.
		w2 := r.admitOK(deskP, conn, areq("cmd-2", w.Epoch, ref("a", "L1"), OpStop))
		if w2.Record.BoundSession != "key-7/fence-4" {
			t.Fatalf("second admission: %+v", w2.Record)
		}
	})

	// A record names the connection by its hash, never by its ID, and it has
	// no member for text, a short code or a nonce.
	n4("AdmittedRecordHasConnHashOnly", func(t *testing.T) {
		r := newRig(t, allOps)
		conn := ConnID{0xde, 0xad, 0xbe, 0xef, 0x5a, 0xa5, 0x12, 0x34, 0x56, 0x78, 0x9a, 0xbc, 0xde, 0xf0, 0x0f, 0xed}
		if err := r.d.openControl(deskP, conn); err != nil {
			t.Fatal(err)
		}
		w := r.windowOps(deskP, conn, []Op{OpStop, OpSend}, ref("a", "L1"))
		stop := r.admitOK(deskP, conn, areq("cmd-1", w.Epoch, ref("a", "L1"), OpStop))
		send := r.admitOK(deskP, conn, areq("cmd-2", w.Epoch, ref("a", "L1"), OpSend))
		for _, rec := range r.log.records() {
			if rec.ConnHash != HashConn(conn) || len(rec.ConnHash) != 64 {
				t.Fatalf("conn hash: %q", rec.ConnHash)
			}
			shown := fmt.Sprintf("%+v %#v", rec, rec)
			raw := fmt.Sprintf("%x", conn[:])
			if strings.Contains(shown, raw) || strings.Contains(shown, conn.Short()) {
				t.Fatalf("the record shows the connection ID: %s", shown)
			}
		}
		typ := reflect.TypeFor[AdmittedRecord]()
		for i := range typ.NumField() {
			f := typ.Field(i)
			if f.Type == reflect.TypeFor[ConnID]() {
				t.Errorf("member %s holds a connection ID", f.Name)
			}
			switch strings.ToLower(f.Name) {
			case "text", "code", "shortcode", "nonce", "instruction", "payload":
				t.Errorf("member %s", f.Name)
			}
		}
		if stop.Record.ExpectedTurn != nil || send.Record.ExpectedTurn == nil || *send.Record.ExpectedTurn != (Turn{Completed: 4, InProgress: true}) {
			t.Fatalf("expected turn: stop %+v send %+v", stop.Record.ExpectedTurn, send.Record.ExpectedTurn)
		}
		// The record's turn is a copy.
		q := areq("cmd-3", w.Epoch, ref("a", "L1"), OpSend)
		adm := r.admitOK(deskP, conn, q)
		q.ExpectedTurn.Completed = 99
		adm.Record.ExpectedTurn.Completed = 98
		if got := r.log.records()[2].ExpectedTurn; got.Completed != 4 {
			t.Fatalf("the logged turn changed: %+v", got)
		}
	})

	// The same command with the same binding is answered with its earlier
	// admission and writes nothing, spends nothing, and does not care what the
	// window is now.
	n4("SameCommandSameBindingNoSecondRecord", func(t *testing.T) {
		r := newRig(t, func(c *Config) { c.Limits.StopsPerMinute = 2 })
		conn := r.connect(deskP)
		w := r.window(deskP, conn, ref("a", "L1"), ref("b", "L1"))
		first := r.admitOK(deskP, conn, areq("cmd-1", w.Epoch, ref("a", "L1"), OpStop))
		ev, h := r.mark()
		for i := range 5 {
			again, err := r.d.Admit(deskP, conn, areq("cmd-1", w.Epoch, ref("a", "L1"), OpStop))
			wantErr(t, err, ErrAlreadyAdmitted)
			if !reflect.DeepEqual(again, first) {
				t.Fatalf("repeat %d: %+v, want %+v", i, again, first)
			}
		}
		r.noneSince(ev, h)
		if n := len(r.log.records()); n != 1 {
			t.Fatalf("%d records", n)
		}
		// The repeats spent no rate: the second stop of the minute is admitted.
		r.admitOK(deskP, conn, areq("cmd-2", w.Epoch, ref("b", "L1"), OpStop))
		_, err := r.d.Admit(deskP, conn, areq("cmd-3", w.Epoch, ref("b", "L1"), OpStop))
		wantErr(t, err, ErrRate)
		// Whatever the window's state, the earlier admission is answered:
		// locked, with its connection gone, with the window closed.
		r.d.LockFromSeat(deskP)
		again, err := r.d.Admit(deskP, conn, areq("cmd-1", w.Epoch, ref("a", "L1"), OpStop))
		wantErr(t, err, ErrAlreadyAdmitted)
		if !reflect.DeepEqual(again, first) {
			t.Fatalf("repeat after the lock: %+v", again)
		}
		if _, err := r.d.Admit(otherP, conn, areq("cmd-1", w.Epoch, ref("a", "L1"), OpStop)); errors.Is(err, ErrAlreadyAdmitted) {
			t.Fatal("a command ID of one principal answered another")
		}
		if n := len(r.log.records()); n != 2 {
			t.Fatalf("%d records", n)
		}
		// The caller's copy of an admission is its own.
		again.Record.ExpectedTurn = &Turn{Completed: 7}
		again2, _ := r.d.Admit(deskP, conn, areq("cmd-1", w.Epoch, ref("a", "L1"), OpStop))
		if again2.Record.ExpectedTurn != nil {
			t.Fatalf("a repeat shows a caller's change: %+v", again2.Record)
		}
	})

	// The same command ID with another target, launch, operation, payload
	// digest or window epoch is a conflict, and nothing is written.
	n4("ChangedBindingConflicts", func(t *testing.T) {
		r := newRig(t, manyRefusals)
		conn := r.connect(deskP)
		w := r.window(deskP, conn, ref("a", "L1"), ref("b", "L1"))
		r.admitOK(deskP, conn, areq("cmd-1", w.Epoch, ref("a", "L1"), OpStop))
		ev, h := r.mark()
		other := strings.Repeat("cd", 32)
		for name, q := range map[string]AdmitRequest{
			"target": areq("cmd-1", w.Epoch, ref("b", "L1"), OpStop),
			"launch": areq("cmd-1", w.Epoch, ref("a", "L2"), OpStop),
			"op":     areq("cmd-1", w.Epoch, ref("a", "L1"), OpStart),
			"digest": {CommandID: "cmd-1", Epoch: w.Epoch, Ref: ref("a", "L1"), Op: OpStop, PayloadDigest: other},
			"epoch":  areq("cmd-1", w.Epoch+2, ref("a", "L1"), OpStop),
		} {
			_, err := r.d.Admit(deskP, conn, q)
			if !errors.Is(err, ErrCommandConflict) || errors.Is(err, ErrAlreadyAdmitted) {
				t.Errorf("%s: %v", name, err)
			}
		}
		r.noneSince(ev, h)
		if n := len(r.log.records()); n != 1 {
			t.Fatalf("%d records", n)
		}
		// The bound principal is part of the binding: another principal's use of
		// the ID is its own command.
		conn2 := r.connect(otherP)
		w2 := r.window(otherP, conn2, ref("a", "L1"))
		r.admitOK(otherP, conn2, areq("cmd-1", w2.Epoch, ref("a", "L1"), OpStop))
		if n := len(r.log.records()); n != 2 {
			t.Fatalf("%d records", n)
		}
	})

	// A log that fails admits nothing and spends nothing: no command ID, no
	// rate, no sequence number, no event.
	n4("JournalFailureAdmitsNothing", func(t *testing.T) {
		r := newRig(t, func(c *Config) { c.Limits.StopsPerMinute = 2 })
		conn := r.connect(deskP)
		w := r.window(deskP, conn, ref("a", "L1"))
		errDup := errors.New("journal: duplicate command ID")
		r.log.setFail(errDup)
		ev, h := r.mark()
		for range 5 {
			_, err := r.d.Admit(deskP, conn, areq("cmd-1", w.Epoch, ref("a", "L1"), OpStop))
			if !errors.Is(err, ErrJournal) || !errors.Is(err, errDup) {
				t.Fatalf("Admit with a failing log: %v", err)
			}
		}
		r.noneSince(ev, h)
		if n := len(r.log.records()); n != 0 {
			t.Fatalf("%d records", n)
		}
		r.log.setFail(nil)
		// The same ID is a new command, not a repeat; the failed tries spent no
		// stop; and the sequence has no gap.
		before := r.d.seq
		a := r.admitOK(deskP, conn, areq("cmd-1", w.Epoch, ref("a", "L1"), OpStop))
		b := r.admitOK(deskP, conn, areq("cmd-2", w.Epoch, ref("a", "L1"), OpStop))
		if a.Record.Seq != before+1 || b.Record.Seq != before+2 {
			t.Fatalf("seq %d %d after %d", a.Record.Seq, b.Record.Seq, before)
		}
	})

	// Start, send and interrupt need a home session at admission.
	n4("StartNeedsHomeSession", func(t *testing.T) {
		r := newRig(t, allOps)
		conn := r.connect(deskP)
		w := r.windowOps(deskP, conn, []Op{OpStop, OpStart, OpSend, OpInterrupt}, ref("a", "L1"))
		r.home.set(HomeView{ViewFresh: true})
		ev, h := r.mark()
		for _, op := range []Op{OpStart, OpSend, OpInterrupt} {
			_, err := r.d.Admit(deskP, conn, areq("cmd-"+string(op), w.Epoch, ref("a", "L1"), op))
			wantErr(t, err, ErrNoHomeSession)
		}
		r.noneSince(ev, h)
		if n := len(r.log.records()); n != 0 {
			t.Fatalf("%d records", n)
		}
		// A refusal for the home does not close the window or spend anything:
		// the same commands pass once the home has a session.
		r.home.set(HomeView{Session: "S2"})
		for _, op := range []Op{OpStart, OpSend, OpInterrupt} {
			adm := r.admitOK(deskP, conn, areq("cmd-"+string(op), w.Epoch, ref("a", "L1"), op))
			if adm.Record.BoundSession != "S2" {
				t.Fatalf("%s: %+v", op, adm.Record)
			}
		}
	})

	// A start may name no launch, for a target that never had one; the other
	// operations may not, because the journal records a launch for them.
	n4("StartMayNameNoLaunch", func(t *testing.T) {
		r := newRig(t, allOps)
		conn := r.connect(deskP)
		w := r.windowOps(deskP, conn, []Op{OpStop, OpStart, OpSend, OpInterrupt}, ref("a", ""))
		r.home.set(HomeView{Session: "S2"})
		r.admitOK(deskP, conn, areq("cmd-start", w.Epoch, ref("a", ""), OpStart))
		for _, op := range []Op{OpStop, OpSend, OpInterrupt} {
			_, err := r.d.Admit(deskP, conn, areq("cmd-"+string(op), w.Epoch, ref("a", ""), op))
			wantErr(t, err, ErrBadRequest)
		}
		if n := len(r.log.records()); n != 1 {
			t.Fatalf("%d records, want the start's only", n)
		}
	})

	// A stop works with the home down and never asks the home for more than
	// what it has; it records whatever session there is.
	n4("StopWithHomeDownAdmitted", func(t *testing.T) {
		r := newRig(t)
		conn := r.connect(deskP)
		w := r.window(deskP, conn, ref("a", "L1"))
		r.home.set(HomeView{})
		adm := r.admitOK(deskP, conn, areq("cmd-1", w.Epoch, ref("a", "L1"), OpStop))
		if adm.Record.BoundSession != "" {
			t.Fatalf("session: %q", adm.Record.BoundSession)
		}
		r.home.set(HomeView{Session: "S9"})
		adm = r.admitOK(deskP, conn, areq("cmd-2", w.Epoch, ref("a", "L1"), OpStop))
		if adm.Record.BoundSession != "S9" {
			t.Fatalf("session: %q", adm.Record.BoundSession)
		}
	})

	// At most ten stops per principal in any minute; a refusal spends nothing.
	n4("StopRateLimited", func(t *testing.T) {
		r := newRig(t, manyRefusals)
		conn := r.connect(deskP)
		conn2 := r.connect(otherP)
		w := r.window(deskP, conn, ref("a", "L1"), ref("b", "L1"))
		w2 := r.window(otherP, conn2, ref("a", "L1"))
		first := r.clk.now()
		for i := range 10 {
			tgt := Target("a")
			if i%2 == 1 {
				tgt = "b"
			}
			r.admitOK(deskP, conn, areq(fmt.Sprintf("cmd-%d", i), w.Epoch, ref(tgt, "L1"), OpStop))
			r.clk.advance(time.Second)
		}
		ev, h := r.mark()
		for i := range 3 {
			_, err := r.d.Admit(deskP, conn, areq(fmt.Sprintf("late-%d", i), w.Epoch, ref("a", "L1"), OpStop))
			wantErr(t, err, ErrRate)
		}
		r.noneSince(ev, h)
		if n := len(r.log.records()); n != 10 {
			t.Fatalf("%d records", n)
		}
		// Another principal has its own minute, and a start is not a stop.
		r.admitOK(otherP, conn2, areq("cmd-0", w2.Epoch, ref("a", "L1"), OpStop))
		r.admitOK(deskP, conn, areq("start-1", w.Epoch, ref("a", "L1"), OpStart))
		// A stop is forgotten exactly one minute after it was admitted.
		r.clk.advance(first.Add(time.Minute - time.Nanosecond).Sub(r.clk.now()))
		_, err := r.d.Admit(deskP, conn, areq("edge-1", w.Epoch, ref("a", "L1"), OpStop))
		wantErr(t, err, ErrRate)
		r.clk.advance(time.Nanosecond)
		r.admitOK(deskP, conn, areq("edge-1", w.Epoch, ref("a", "L1"), OpStop))
		_, err = r.d.Admit(deskP, conn, areq("edge-2", w.Epoch, ref("a", "L1"), OpStop))
		wantErr(t, err, ErrRate)
	})

	// The command IDs the package remembers are bounded per principal, the
	// oldest first.
	n4("CommandMemoryBounded", func(t *testing.T) {
		r := newRig(t, func(c *Config) { c.Limits.MaxCommandIDs = 3; c.Limits.StopsPerMinute = 100 })
		conn := r.connect(deskP)
		w := r.window(deskP, conn, ref("a", "L1"))
		for i := range 4 {
			r.admitOK(deskP, conn, areq(fmt.Sprintf("cmd-%d", i), w.Epoch, ref("a", "L1"), OpStop))
		}
		// cmd-0 was forgotten (the journal's lookup answers it from here on):
		// it is a new admission. The others are still remembered.
		_, err := r.d.Admit(deskP, conn, areq("cmd-3", w.Epoch, ref("a", "L1"), OpStop))
		wantErr(t, err, ErrAlreadyAdmitted)
		_, err = r.d.Admit(deskP, conn, areq("cmd-1", w.Epoch, ref("a", "L1"), OpStop))
		wantErr(t, err, ErrAlreadyAdmitted)
		r.admitOK(deskP, conn, areq("cmd-0", w.Epoch, ref("a", "L1"), OpStop))
		if n := len(r.log.records()); n != 5 {
			t.Fatalf("%d records", n)
		}
	})

	// A principal that the journal cannot encode is refused as a malformed
	// request: it opens no control connection, and an admission under it is
	// refused before anything else is checked, even where another principal's
	// connection and window would take the operation. A good principal's
	// operation is admitted.
	n4("BadPrincipalRefused", func(t *testing.T) {
		r := newRig(t, manyRefusals)
		conn := r.connect(otherP)
		w := r.window(otherP, conn, ref("a", "L1"))
		ev, h := r.mark()
		for name, p := range map[string]Principal{
			"empty issuer":        {Issuer: "", ClientID: "desk:x"},
			"empty client":        {Issuer: "instance", ClientID: ""},
			"quote in issuer":     {Issuer: `inst"ance`, ClientID: "desk:x"},
			"backslash in client": {Issuer: "instance", ClientID: `desk\x`},
			"space in client":     {Issuer: "instance", ClientID: "desk x"},
			"newline in issuer":   {Issuer: "inst\nance", ClientID: "desk:x"},
			"NUL in client":       {Issuer: "instance", ClientID: "desk\x00x"},
			"non-ASCII issuer":    {Issuer: "instançe", ClientID: "desk:x"},
			"long client":         {Issuer: "instance", ClientID: strings.Repeat("c", 257)},
		} {
			if err := r.d.openControl(p, ConnID{0x55}); !errors.Is(err, ErrBadRequest) {
				t.Errorf("%s: openControl: %v", name, err)
			}
			if _, err := r.d.Admit(p, conn, areq("cmd-1", w.Epoch, ref("a", "L1"), OpStop)); !errors.Is(err, ErrBadRequest) {
				t.Errorf("%s: Admit: %v", name, err)
			}
		}
		r.noneSince(ev, h)
		if n := len(r.log.records()); n != 0 {
			t.Fatalf("%d records", n)
		}
		r.admitOK(otherP, conn, areq("cmd-1", w.Epoch, ref("a", "L1"), OpStop))
	})

	// The checks run in their order, and each refusal writes and spends
	// nothing.
	n4("AdmitChecksInOrder", func(t *testing.T) {
		r := newRig(t, manyRefusals)
		conn := r.connect(deskP)
		r.rows.set(deskP, "b", "L1")
		w := r.window(deskP, conn, ref("a", "L1"))
		good := areq("cmd-1", w.Epoch, ref("a", "L1"), OpStop)
		mod := func(f func(*AdmitRequest)) AdmitRequest {
			q := good
			f(&q)
			return q
		}
		bad := map[string]AdmitRequest{
			"empty command":    mod(func(q *AdmitRequest) { q.CommandID = "" }),
			"long command":     mod(func(q *AdmitRequest) { q.CommandID = strings.Repeat("x", 65) }),
			"space in command": mod(func(q *AdmitRequest) { q.CommandID = "a b" }),
			// What the journal cannot encode is refused here, before admission.
			"quote in command":     mod(func(q *AdmitRequest) { q.CommandID = `cmd"1` }),
			"backslash in command": mod(func(q *AdmitRequest) { q.CommandID = `cmd\1` }),
			"newline in command":   mod(func(q *AdmitRequest) { q.CommandID = "cmd\n1" }),
			"NUL in command":       mod(func(q *AdmitRequest) { q.CommandID = "cmd\x001" }),
			"DEL in command":       mod(func(q *AdmitRequest) { q.CommandID = "cmd\x7f1" }),
			"non-ASCII in command": mod(func(q *AdmitRequest) { q.CommandID = "cmd-é" }),
			"quote in target":      mod(func(q *AdmitRequest) { q.Ref.Target = `a"` }),
			"backslash in launch":  mod(func(q *AdmitRequest) { q.Ref.Launch = `L\1` }),
			"zero epoch":           mod(func(q *AdmitRequest) { q.Epoch = 0 }),
			"empty target":         mod(func(q *AdmitRequest) { q.Ref.Target = "" }),
			"bad launch":           mod(func(q *AdmitRequest) { q.Ref.Launch = "L 1" }),
			// Only a start may name no launch: the journal takes no other.
			"no launch on a stop": mod(func(q *AdmitRequest) { q.Ref.Launch = "" }),
			"short digest":        mod(func(q *AdmitRequest) { q.PayloadDigest = "ab" }),
			"upper digest":        mod(func(q *AdmitRequest) { q.PayloadDigest = strings.ToUpper(digest) }),
			"unknown op":          mod(func(q *AdmitRequest) { q.Op = "lead.reboot" }),
			"turn on a stop":      mod(func(q *AdmitRequest) { q.ExpectedTurn = &Turn{} }),
			"send without turn": mod(func(q *AdmitRequest) {
				q.Op, q.ExpectedTurn = OpSend, nil
			}),
		}
		ev, h := r.mark()
		for name, q := range bad {
			_, err := r.d.Admit(deskP, conn, q)
			if !errors.Is(err, ErrBadRequest) {
				t.Errorf("%s: %v", name, err)
			}
		}
		for name, c := range map[string]struct {
			p    Principal
			conn ConnID
			q    AdmitRequest
			want error
		}{
			"other connection": {deskP, ConnID{0x77}, good, ErrNoConnection},
			"no connection":    {otherP, conn, good, ErrNoConnection},
			"old epoch":        {deskP, conn, mod(func(q *AdmitRequest) { q.Epoch = w.Epoch + 1 }), ErrNoWindow},
			"not held":         {deskP, conn, mod(func(q *AdmitRequest) { q.Ref.Target = "b" }), ErrTargetNotHeld},
			"other launch":     {deskP, conn, mod(func(q *AdmitRequest) { q.Ref.Launch = "L2" }), ErrTargetNotHeld},
			"op not allowed":   {deskP, conn, mod(func(q *AdmitRequest) { q.Op = OpInterrupt }), ErrOpNotAllowed},
		} {
			if _, err := r.d.Admit(c.p, c.conn, c.q); !errors.Is(err, c.want) {
				t.Errorf("%s: %v, want %v", name, err, c.want)
			}
		}
		if got := r.d.State(deskP).Window; got.IdleDeadline != w.IdleDeadline || got.Effects != 0 {
			t.Fatalf("a refusal moved the window: %+v", got)
		}
		if n := len(r.log.records()); n != 0 {
			t.Fatalf("%d records", n)
		}
		// The directory's launch counts too: the window holds the target at L1
		// and the directory has moved on (the daemon did not tell the package
		// yet).
		r.rows.set(deskP, "a", "L7")
		_, err := r.d.Admit(deskP, conn, good)
		wantErr(t, err, ErrTargetNotHeld)
		r.rows.del(deskP, "a")
		_, err = r.d.Admit(deskP, conn, good)
		wantErr(t, err, ErrTargetNotHeld)
		r.rows.set(deskP, "a", "L1")
		r.noneSince(ev, h)
		// An admission passes, and it does not move the idle deadline.
		r.clk.advance(time.Minute)
		adm := r.admitOK(deskP, conn, good)
		if got := r.d.State(deskP).Window; got.IdleDeadline != w.IdleDeadline || got.Effects != 0 {
			t.Fatalf("an admission moved the window: %+v", got)
		}
		if adm.Epoch != w.Epoch || adm.Conn != conn || adm.Ref != ref("a", "L1") || adm.Op != OpStop || adm.Principal != deskP {
			t.Fatalf("authorization: %+v", adm.Authorization)
		}
		// A locked principal is refused before anything of its window is read,
		// and a window that passed its deadline is no window.
		r.d.LockFromSeat(deskP)
		_, err = r.d.Admit(deskP, conn, areq("cmd-2", w.Epoch, ref("a", "L1"), OpStop))
		wantErr(t, err, ErrLocked)
	})

	// An admitted operation stays admitted after its window ends by a
	// deadline, a close or a lock: Effected finds no window and moves nothing,
	// and a repeat is answered with the earlier admission.
	n4("AdmittedStaysAdmittedAfterClose", func(t *testing.T) {
		for name, end := range map[string]func(*rig){
			"idle":  func(r *rig) { r.clk.advance(30 * time.Minute) },
			"seat":  func(r *rig) { r.d.CloseFromSeat(deskP) },
			"lock":  func(r *rig) { r.d.LockFromSeat(deskP) },
			"conn":  func(r *rig) { r.d.OnClose(deskP, r.d.State(deskP).Conn, "control", "ended") },
			"epoch": func(r *rig) { r.d.OwnershipChanged("a") },
		} {
			t.Run(name, func(t *testing.T) {
				r := newRig(t)
				conn := r.connect(deskP)
				w := r.window(deskP, conn, ref("a", "L1"))
				adm := r.admitOK(deskP, conn, areq("cmd-1", w.Epoch, ref("a", "L1"), OpStop))
				end(r)
				wantErr(t, r.d.Effected(adm.Authorization), ErrNoWindow)
				again, err := r.d.Admit(deskP, conn, areq("cmd-1", w.Epoch, ref("a", "L1"), OpStop))
				wantErr(t, err, ErrAlreadyAdmitted)
				if !reflect.DeepEqual(again, adm) {
					t.Fatalf("repeat: %+v, want %+v", again, adm)
				}
				rc := again.Receipt(map[string]string{"outcome": "stopped"})
				if rc.CommandID != "cmd-1" || rc.Admission != adm.Record.AdmissionID || len(rc.Admission) != 32 {
					t.Fatalf("receipt: %+v", rc)
				}
				// A new command is not admitted.
				_, err = r.d.Admit(deskP, conn, areq("cmd-2", w.Epoch, ref("a", "L1"), OpStop))
				if err == nil {
					t.Fatal("a new command was admitted after the window ended")
				}
				if n := len(r.log.records()); n != 1 {
					t.Fatalf("%d records", n)
				}
			})
		}
	})
}
