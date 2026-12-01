package deskcontrol

import (
	"errors"
	"fmt"
	"testing"
	"time"
)

// refusalKinds are refusals of the principal's own that count, one for each
// kind, each returning the error it must give.
func (r *rig) refusalKinds(conn ConnID, epoch uint64) []func() (string, error) {
	r.t.Helper()
	admit := func(mod func(*AdmitRequest)) func() (string, error) {
		return func() (string, error) {
			q := areq("refused", epoch, ref("a", "L1"), OpStop)
			mod(&q)
			_, err := r.d.Admit(deskP, conn, q)
			return "admit", err
		}
	}
	return []func() (string, error){
		admit(func(q *AdmitRequest) { q.PayloadDigest = "short" }),               // ErrBadRequest
		admit(func(q *AdmitRequest) { q.Epoch = epoch + 1 }),                     // ErrNoWindow
		admit(func(q *AdmitRequest) { q.Ref.Target = "zzz" }),                    // ErrTargetNotHeld
		admit(func(q *AdmitRequest) { q.Op = OpSend; q.ExpectedTurn = &Turn{} }), // ErrOpNotAllowed
		func() (string, error) { return "start-request", r.d.StartRequest(deskP, conn, epoch, ref("a", "L2")) },
	}
}

var refusalErrs = []error{ErrBadRequest, ErrNoWindow, ErrTargetNotHeld, ErrOpNotAllowed, ErrTargetNotHeld}

func init() {
	// Five refusals of the principal's own within ten minutes close the
	// window, in the call of the fifth, which still returns its own error.
	n4("RepeatedRefusalsClose", func(t *testing.T) {
		r := newRig(t)
		conn := r.connect(deskP)
		w := r.window(deskP, conn, ref("a", "L1"))
		ev, h := r.mark()
		kinds := r.refusalKinds(conn, w.Epoch)
		for i, f := range kinds[:4] {
			what, err := f()
			if !errors.Is(err, refusalErrs[i]) {
				t.Fatalf("refusal %d (%s): %v", i+1, what, err)
			}
			r.clk.advance(time.Minute)
			if st := r.d.State(deskP); st.Window == nil || st.Window.Epoch != w.Epoch {
				t.Fatalf("the window closed after %d refusals: %+v", i+1, st)
			}
		}
		r.noneSince(ev, h)
		what, err := kinds[4]()
		wantErr(t, err, ErrTargetNotHeld)
		if what != "start-request" {
			t.Fatal(what)
		}
		st := r.d.State(deskP)
		if st.Window != nil || st.LastClosed == nil || st.LastClosed.Reason != CloseRefusals {
			t.Fatalf("after the fifth refusal: %+v", st)
		}
		if got := r.closedReason(); got != CloseRefusals {
			t.Fatalf("closed event: %q", got)
		}
		if got := r.holdList(); len(got) != 1 || got[0] != (hold{deskP, w.Epoch, "", HoldWindowClosed}) {
			t.Fatalf("holds: %+v", got)
		}
		if CloseRefusals != "refusals" {
			t.Fatalf("the word: %q", CloseRefusals)
		}
		// The epoch advanced first: nothing is authorized under it, and the
		// next window has a later one. A refusal with no window counts for
		// nothing.
		_, err = r.d.Authorize(deskP, conn, ref("a", "L1"), OpStop)
		wantErr(t, err, ErrNoWindow)
		_, err = r.d.Admit(deskP, conn, areq("cmd-1", w.Epoch, ref("a", "L1"), OpStop))
		wantErr(t, err, ErrNoWindow)
		if n := len(r.events()); n != ev+1 {
			t.Fatalf("events after the close: %v", r.kinds())
		}
		w2 := r.window(deskP, conn, ref("a", "L1"))
		if w2.Epoch != w.Epoch+2 {
			t.Fatalf("epochs %d then %d", w.Epoch, w2.Epoch)
		}

		// Ten minutes is the span: a refusal that old no longer counts, a refusal
		// one nanosecond short of it does.
		for name, edge := range map[string]time.Duration{"inside": -time.Nanosecond, "at": 0} {
			r := newRig(t)
			conn := r.connect(deskP)
			w := r.window(deskP, conn, ref("a", "L1"))
			kinds := r.refusalKinds(conn, w.Epoch)
			first := r.clk.now()
			for _, f := range kinds[:4] {
				f()
				r.clk.advance(time.Minute)
			}
			r.clk.advance(first.Add(10*time.Minute + edge).Sub(r.clk.now()))
			kinds[1]()
			open := r.d.State(deskP).Window != nil
			if want := name == "at"; open != want {
				t.Errorf("a fifth refusal %s the span: window open = %v", name, open)
			}
		}

		// A renewal keeps the count: the window it replaces was on the same
		// connection. A pending renewal is withdrawn by the close.
		{
			r := newRig(t)
			conn := r.connect(deskP)
			w := r.window(deskP, conn, ref("a", "L1"))
			kinds := r.refusalKinds(conn, w.Epoch)
			for _, f := range kinds[:3] {
				f()
			}
			req, err := r.d.RenewRequest(deskP, conn, RenewRequest{Nonce: nonce})
			if err != nil {
				t.Fatal(err)
			}
			out, err := r.d.Decide(req.ID, true)
			if err != nil || !out.Approved {
				t.Fatalf("renewal: %+v %v", out, err)
			}
			renewed := out.Window.Epoch
			kinds = r.refusalKinds(conn, renewed)
			kinds[0]()
			if r.d.State(deskP).Window == nil {
				t.Fatal("the window closed at the fourth refusal")
			}
			req, err = r.d.RenewRequest(deskP, conn, RenewRequest{Nonce: nonce})
			if err != nil {
				t.Fatal(err)
			}
			kinds[1]()
			if st := r.d.State(deskP); st.Window != nil || st.Pending != nil || st.LastClosed.Reason != CloseRefusals {
				t.Fatalf("the fifth refusal after a renewal: %+v", st)
			}
			if _, err := r.d.Decide(req.ID, true); !errors.Is(err, ErrVoid) {
				t.Fatalf("the renewal that was pending: %v", err)
			}
		}

		// The count belongs to the window: a new window starts at zero.
		{
			r := newRig(t)
			conn := r.connect(deskP)
			w := r.window(deskP, conn, ref("a", "L1"))
			for _, f := range r.refusalKinds(conn, w.Epoch)[:4] {
				f()
			}
			wantErr(t, r.d.CloseFromConsole(deskP, conn), nil)
			w2 := r.window(deskP, conn, ref("a", "L1"))
			for _, f := range r.refusalKinds(conn, w2.Epoch)[:4] {
				f()
			}
			if r.d.State(deskP).Window == nil {
				t.Fatal("the count of the first window carried into the second")
			}
		}
	})

	// A refusal spends nothing and writes nothing: no rate, no command ID, no
	// record, no idle move, no effect, no event and no hold, apart from the
	// close that the count may bring.
	n4("RefusalSpendsNothing", func(t *testing.T) {
		r := newRig(t, manyRefusals, func(c *Config) { c.Limits.StopsPerMinute = 1; allOps(c) })
		conn := r.connect(deskP)
		w := r.windowOps(deskP, conn, []Op{OpStop, OpStart}, ref("a", "L1"))
		first := r.admitOK(deskP, conn, areq("cmd-1", w.Epoch, ref("a", "L1"), OpStop))
		wantErr(t, r.d.StartRequest(deskP, conn, w.Epoch, ref("a", "L1")), nil)
		started := r.clk.now()
		ev, h := r.mark()
		for range 3 {
			r.clk.advance(10 * time.Second)
			for _, f := range r.refusalKinds(conn, w.Epoch) {
				f()
			}
			// The stop rate and the start spacing refuse and spend nothing.
			_, err := r.d.Admit(deskP, conn, areq("cmd-r", w.Epoch, ref("a", "L1"), OpStop))
			wantErr(t, err, ErrRate)
			wantErr(t, r.d.StartRequest(deskP, conn, w.Epoch, ref("a", "L1")), ErrRate)
			_, err = r.d.Admit(deskP, conn, areq("cmd-s", w.Epoch, ref("a", "L1"), OpSend))
			wantErr(t, err, ErrOpNotAllowed)
			_, err = r.d.Admit(deskP, conn, areq("cmd-r", w.Epoch, ref("a", "L2"), OpStop))
			wantErr(t, err, ErrTargetNotHeld)
		}
		r.noneSince(ev, h)
		if n := len(r.log.records()); n != 1 {
			t.Fatalf("%d records", n)
		}
		if got := r.d.State(deskP).Window; got.IdleDeadline != w.IdleDeadline || got.Effects != 0 {
			t.Fatalf("a refusal moved the window: %+v", got)
		}
		// No command ID was remembered: cmd-r is a new command, admitted once
		// the minute is over, and the spacing of the start request ran from the
		// request that passed, not from the refusals.
		r.clk.advance(started.Add(time.Minute).Sub(r.clk.now()))
		if got := r.admitOK(deskP, conn, areq("cmd-r", w.Epoch, ref("a", "L1"), OpStop)); got.Record.AdmissionID == first.Record.AdmissionID {
			t.Fatal("same admission twice")
		}
		r.clk.advance(started.Add(2 * time.Minute).Sub(r.clk.now()))
		wantErr(t, r.d.StartRequest(deskP, conn, w.Epoch, ref("a", "L1")), nil)
	})

	// Only refusals that are the principal's own count. A refusal about the
	// host does not: the home has no session, the log fails, the desk is
	// locked, the connection is another one, or the command was admitted
	// before.
	n4("RefusalsAboutHostNotCounted", func(t *testing.T) {
		r := newRig(t, allOps)
		conn := r.connect(deskP)
		w := r.windowOps(deskP, conn, []Op{OpStop, OpStart, OpSend}, ref("a", "L1"))
		r.admitOK(deskP, conn, areq("cmd-0", w.Epoch, ref("a", "L1"), OpStop))
		ev, h := r.mark()
		for i := range 8 {
			r.home.set(HomeView{})
			_, err := r.d.Admit(deskP, conn, areq(fmt.Sprintf("h-%d", i), w.Epoch, ref("a", "L1"), OpStart))
			wantErr(t, err, ErrNoHomeSession)
			r.home.set(HomeView{Session: "S1"})
			r.log.setFail(errors.New("disk full"))
			_, err = r.d.Admit(deskP, conn, areq(fmt.Sprintf("j-%d", i), w.Epoch, ref("a", "L1"), OpStart))
			wantErr(t, err, ErrJournal)
			r.log.setFail(nil)
			// Another connection of the principal, whatever it asks for, cannot
			// close the owner's window, nor can a refusal of a malformed
			// request from it.
			_, err = r.d.Admit(deskP, ConnID{0x66}, areq(fmt.Sprintf("c-%d", i), w.Epoch, ref("a", "L1"), OpStop))
			wantErr(t, err, ErrNoConnection)
			_, err = r.d.Admit(deskP, ConnID{0x66}, AdmitRequest{CommandID: "bad"})
			wantErr(t, err, ErrBadRequest)
			wantErr(t, r.d.StartRequest(deskP, ConnID{0x66}, w.Epoch, ref("a", "L1")), ErrNoConnection)
			r.d.NoteRefusal(deskP, ConnID{0x66})
			if _, err = r.d.Admit(deskP, conn, areq("cmd-0", w.Epoch, ref("a", "L1"), OpStop)); !errors.Is(err, ErrAlreadyAdmitted) {
				t.Fatal(err)
			}
			if _, err = r.d.Admit(otherP, conn, areq("cmd-0", w.Epoch, ref("a", "L1"), OpStop)); !errors.Is(err, ErrNoConnection) {
				t.Fatal(err)
			}
		}
		r.noneSince(ev, h)
		if st := r.d.State(deskP); st.Window == nil || st.Window.Epoch != w.Epoch {
			t.Fatalf("the window closed: %+v", st)
		}
		// A locked desk refuses too, and the lock closed the window by itself.
		r.d.LockFromSeat(deskP)
		_, err := r.d.Admit(deskP, conn, areq("cmd-9", w.Epoch, ref("a", "L1"), OpStop))
		wantErr(t, err, ErrLocked)
		wantErr(t, r.d.StartRequest(deskP, conn, w.Epoch, ref("a", "L1")), ErrLocked)
		if got := r.closedReason(); got != CloseLock {
			t.Fatalf("closed %q", got)
		}
	})

	// The daemon's own refusals of control-tier operations count by the same
	// rule.
	n4("NoteRefusalCounts", func(t *testing.T) {
		r := newRig(t)
		r.d.NoteRefusal(deskP, ConnID{1}) // a principal the desk never heard of
		conn := r.connect(deskP)
		r.d.NoteRefusal(deskP, conn) // no window open: counts for nothing
		w := r.window(deskP, conn, ref("a", "L1"))
		ev, h := r.mark()
		for range 4 {
			r.d.NoteRefusal(deskP, conn)
		}
		r.d.NoteRefusal(deskP, ConnID{0x66}) // not the live connection
		r.d.NoteRefusal(otherP, conn)
		r.noneSince(ev, h)
		r.d.NoteRefusal(deskP, conn)
		st := r.d.State(deskP)
		if st.Window != nil || st.LastClosed == nil || st.LastClosed.Reason != CloseRefusals {
			t.Fatalf("after the fifth: %+v", st)
		}
		if got := r.holdList(); len(got) != 1 || got[0] != (hold{deskP, w.Epoch, "", HoldWindowClosed}) {
			t.Fatalf("holds: %+v", got)
		}
		r.d.NoteRefusal(deskP, conn) // nothing left to close
		if n := len(r.events()); n != ev+1 {
			t.Fatalf("events: %v", r.kinds())
		}
	})

	// One start request per target in two minutes, across the desk; a pass
	// moves nothing else.
	n4("StartRequestSpaced", func(t *testing.T) {
		r := newRig(t, manyRefusals)
		conn := r.connect(deskP)
		conn2 := r.connect(otherP)
		w := r.window(deskP, conn, ref("a", "L1"), ref("b", "L1"))
		w2 := r.window(otherP, conn2, ref("a", "L1"))
		first := r.clk.now()
		ev, h := r.mark()
		wantErr(t, r.d.StartRequest(deskP, conn, w.Epoch, ref("a", "L1")), nil)
		r.clk.advance(time.Minute)
		wantErr(t, r.d.StartRequest(deskP, conn, w.Epoch, ref("a", "L1")), ErrRate)
		wantErr(t, r.d.StartRequest(deskP, conn, w.Epoch, ref("b", "L1")), nil) // another target
		// The spacing is the target's, whoever asks.
		wantErr(t, r.d.StartRequest(otherP, conn2, w2.Epoch, ref("a", "L1")), ErrRate)
		r.clk.advance(first.Add(2*time.Minute - time.Nanosecond).Sub(r.clk.now()))
		wantErr(t, r.d.StartRequest(deskP, conn, w.Epoch, ref("a", "L1")), ErrRate)
		r.clk.advance(time.Nanosecond)
		wantErr(t, r.d.StartRequest(otherP, conn2, w2.Epoch, ref("a", "L1")), nil)
		wantErr(t, r.d.StartRequest(deskP, conn, w.Epoch, ref("a", "L1")), ErrRate)
		r.noneSince(ev, h)
		for _, p := range []Principal{deskP, otherP} {
			if got := r.d.State(p).Window; got.Effects != 0 || !got.IdleDeadline.Equal(got.OpenedAt.Add(DefaultIdleTimeout)) {
				t.Fatalf("a start request moved the window: %+v", got)
			}
		}
		if n := len(r.log.records()); n != 0 {
			t.Fatalf("%d records", n)
		}
		// The checks before the spacing, in the order of Admit.
		wantErr(t, r.d.StartRequest(deskP, conn, w.Epoch+1, ref("b", "L1")), ErrNoWindow)
		wantErr(t, r.d.StartRequest(deskP, conn, 0, ref("b", "L1")), ErrBadRequest)
		wantErr(t, r.d.StartRequest(deskP, conn, w.Epoch, ref("b", "L2")), ErrTargetNotHeld)
		wantErr(t, r.d.StartRequest(deskP, conn, w.Epoch, ref("zzz", "L1")), ErrTargetNotHeld)
		wantErr(t, r.d.StartRequest(deskP, ConnID{0x66}, w.Epoch, ref("b", "L1")), ErrNoConnection)
		r.rows.set(deskP, "b", "L5") // the directory moved on
		wantErr(t, r.d.StartRequest(deskP, conn, w.Epoch, ref("b", "L1")), ErrTargetNotHeld)
		r.rows.set(deskP, "b", "L1")

		// A window without start refuses.
		r3 := newRig(t)
		c3 := r3.connect(deskP)
		r3.rows.set(deskP, "a", "L1")
		req, err := r3.d.Request(deskP, c3, WindowRequest{Targets: []TargetRef{ref("a", "L1")}, Ops: []Op{OpStop}, Nonce: nonce})
		if err != nil {
			t.Fatal(err)
		}
		out, err := r3.d.Decide(req.ID, true)
		if err != nil {
			t.Fatal(err)
		}
		wantErr(t, r3.d.StartRequest(deskP, c3, out.Window.Epoch, ref("a", "L1")), ErrOpNotAllowed)
	})

	// At most one interrupt per target in five seconds, across the desk; a
	// refusal spends nothing.
	n4("InterruptSpaced", func(t *testing.T) {
		r := newRig(t, allOps, manyRefusals)
		conn := r.connect(deskP)
		conn2 := r.connect(otherP)
		w := r.windowOps(deskP, conn, []Op{OpInterrupt, OpStop}, ref("a", "L1"), ref("b", "L1"))
		w2 := r.windowOps(otherP, conn2, []Op{OpInterrupt}, ref("a", "L1"))
		first := r.clk.now()
		r.admitOK(deskP, conn, areq("i-1", w.Epoch, ref("a", "L1"), OpInterrupt))
		r.clk.advance(3 * time.Second)
		_, err := r.d.Admit(deskP, conn, areq("i-2", w.Epoch, ref("a", "L1"), OpInterrupt))
		wantErr(t, err, ErrRate)
		_, err = r.d.Admit(otherP, conn2, areq("i-2", w2.Epoch, ref("a", "L1"), OpInterrupt))
		wantErr(t, err, ErrRate)
		r.admitOK(deskP, conn, areq("i-3", w.Epoch, ref("b", "L1"), OpInterrupt)) // another target
		r.admitOK(deskP, conn, areq("s-1", w.Epoch, ref("a", "L1"), OpStop))      // a stop is not an interrupt
		r.clk.advance(first.Add(5*time.Second - time.Nanosecond).Sub(r.clk.now()))
		_, err = r.d.Admit(deskP, conn, areq("i-2", w.Epoch, ref("a", "L1"), OpInterrupt))
		wantErr(t, err, ErrRate)
		r.clk.advance(time.Nanosecond)
		r.admitOK(deskP, conn, areq("i-2", w.Epoch, ref("a", "L1"), OpInterrupt)) // the refused ID is a new command
		if n := len(r.log.records()); n != 4 {
			t.Fatalf("%d records", n)
		}
		// The spacing runs from the admission that passed.
		_, err = r.d.Admit(otherP, conn2, areq("i-4", w2.Epoch, ref("a", "L1"), OpInterrupt))
		wantErr(t, err, ErrRate)
		// A failing log spends nothing either.
		r.clk.advance(5 * time.Second)
		r.log.setFail(errors.New("disk full"))
		_, err = r.d.Admit(deskP, conn, areq("i-5", w.Epoch, ref("a", "L1"), OpInterrupt))
		wantErr(t, err, ErrJournal)
		r.log.setFail(nil)
		r.admitOK(deskP, conn, areq("i-5", w.Epoch, ref("a", "L1"), OpInterrupt))
	})
}
