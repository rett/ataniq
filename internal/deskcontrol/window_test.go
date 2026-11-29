package deskcontrol

import (
	"errors"
	"testing"
	"time"
)

func ref(t Target, l LaunchID) TargetRef { return TargetRef{t, l} }

// window opens a window for p on conn over the refs, with stop and start, and
// returns it. The directory must hold the refs.
func (r *rig) window(p Principal, conn ConnID, refs ...TargetRef) *Window {
	r.t.Helper()
	for _, x := range refs {
		if _, ok := r.rows.Launch(p, x.Target); !ok {
			r.rows.set(p, x.Target, x.Launch)
		}
	}
	req, err := r.d.Request(p, conn, WindowRequest{Targets: refs, Ops: []Op{OpStart, OpStop}, Nonce: nonce})
	if err != nil {
		r.t.Fatalf("Request: %v", err)
	}
	out, err := r.d.Decide(req.ID, true)
	if err != nil || !out.Approved || out.Window == nil {
		r.t.Fatalf("Decide: %+v %v", out, err)
	}
	return out.Window
}

func (r *rig) closedReason() CloseReason {
	r.t.Helper()
	for _, e := range slicesReverse(r.events()) {
		if e.Kind == EventClosed {
			return CloseReason(e.Reason)
		}
	}
	r.t.Fatal("no closed event")
	return ""
}

func slicesReverse(in []Event) []Event {
	out := make([]Event, len(in))
	for i, e := range in {
		out[len(in)-1-i] = e
	}
	return out
}

func wantErr(t *testing.T, got, want error) {
	t.Helper()
	if !errors.Is(got, want) {
		t.Fatalf("error = %v, want %v", got, want)
	}
}

func init() {
	n4("RequestRefusals", func(t *testing.T) {
		r := newRig(t)
		r.rows.set(deskP, "b", "L1")
		conn := r.connect(deskP)
		// A window is asked for only over current rows, at their launch, and
		// only for the operations that are built.
		bad := []WindowRequest{
			{Targets: []TargetRef{ref("nope", "L1")}, Ops: []Op{OpStop}, Nonce: nonce},
			{Targets: []TargetRef{ref("b", "L9")}, Ops: []Op{OpStop}, Nonce: nonce},
		}
		for _, q := range bad {
			_, err := r.d.Request(deskP, conn, q)
			wantErr(t, err, ErrNoTarget)
		}
		malformed := []WindowRequest{
			{Targets: nil, Ops: []Op{OpStop}, Nonce: nonce},
			{Targets: []TargetRef{ref("b", "L1"), ref("b", "L1")}, Ops: []Op{OpStop}, Nonce: nonce},
			{Targets: []TargetRef{ref("b", "L1")}, Ops: nil, Nonce: nonce},
			{Targets: []TargetRef{ref("b", "L1")}, Ops: []Op{OpSend}, Nonce: nonce},
			{Targets: []TargetRef{ref("b", "L1")}, Ops: []Op{OpStop, OpStop}, Nonce: nonce},
			{Targets: []TargetRef{ref("b", "L1")}, Ops: []Op{"fly"}, Nonce: nonce},
			{Targets: []TargetRef{ref("b", "L1")}, Ops: []Op{OpStop}, Nonce: "SHORT"},
			{Targets: []TargetRef{ref("b\n", "L1")}, Ops: []Op{OpStop}, Nonce: nonce},
		}
		for i, q := range malformed {
			if _, err := r.d.Request(deskP, conn, q); !errors.Is(err, ErrBadRequest) {
				t.Errorf("malformed request %d: %v", i, err)
			}
		}
	})

	n4("ExpiredIdle", func(t *testing.T) {
		r := newRig(t)
		conn := r.connect(deskP)
		w := r.window(deskP, conn, ref("a", "L1"))
		if next, ok := r.d.NextWake(); !ok || !next.Equal(w.IdleDeadline) {
			t.Fatalf("NextWake = %v %v, want %v", next, ok, w.IdleDeadline)
		}
		r.clk.advance(30*time.Minute - time.Second)
		r.d.Sweep()
		if r.d.State(deskP).Window == nil {
			t.Fatal("closed a second early")
		}
		r.clk.advance(time.Second)
		r.d.Sweep()
		st := r.d.State(deskP)
		if st.Window != nil || st.LastClosed == nil || st.LastClosed.Reason != CloseIdle {
			t.Fatalf("state after the idle deadline: %+v", st)
		}
		if got := r.holdList(); len(got) != 1 || got[0] != (hold{deskP, w.Epoch, "", HoldWindowClosed}) {
			t.Fatalf("holds: %+v", got)
		}
		if _, ok := r.d.NextWake(); ok {
			t.Fatal("a wake with nothing to wake for")
		}
	})

	n4("ExpiredAbsolute", func(t *testing.T) {
		// The idle deadline is set far off, so that only the absolute one
		// can end the window.
		r := newRig(t, func(c *Config) { c.Limits.IdleTimeout = 24 * time.Hour })
		conn := r.connect(deskP)
		w := r.window(deskP, conn, ref("a", "L1"))
		if want := w.OpenedAt.Add(8 * time.Hour); !w.AbsoluteDeadline.Equal(want) {
			t.Fatalf("absolute deadline %v, want %v", w.AbsoluteDeadline, want)
		}
		r.clk.advance(8*time.Hour - time.Second)
		r.d.Sweep()
		if r.d.State(deskP).Window == nil {
			t.Fatal("closed a second early")
		}
		r.clk.advance(time.Second)
		if st := r.d.State(deskP); st.Window != nil {
			t.Fatalf("the window outlived its absolute deadline: %+v", st.Window)
		}
		if got := r.closedReason(); got != CloseAbsolute {
			t.Fatalf("closed for %q", got)
		}
	})

	n4("ConnCloseEnds", func(t *testing.T) {
		r := newRig(t)
		conn := r.connect(deskP)
		w := r.window(deskP, conn, ref("a", "L1"))
		r.d.OnClose(deskP, conn, "control", "liveness")
		st := r.d.State(deskP)
		if st.Window != nil || st.HasConn || st.LastClosed.Reason != CloseConnection {
			t.Fatalf("state: %+v", st)
		}
		if got := r.holdList(); len(got) != 1 || got[0] != (hold{deskP, w.Epoch, "", HoldConnectionEnded}) {
			t.Fatalf("holds: %+v", got)
		}
		_, err := r.d.Request(deskP, conn, WindowRequest{Targets: []TargetRef{ref("a", "L1")}, Ops: []Op{OpStop}, Nonce: nonce})
		wantErr(t, err, ErrNoConnection)
		// Reported once: a second OnClose has nothing to close.
		ev, h := r.mark()
		r.d.OnClose(deskP, conn, "control", "ended")
		r.noneSince(ev, h)
	})

	n4("SecondControlConnClosesWindow", func(t *testing.T) {
		r := newRig(t)
		conn := r.connect(deskP)
		w := r.window(deskP, conn, ref("a", "L1"))
		wantErr(t, r.d.openControl(deskP, ConnID{0x99}), ErrSecondControl)
		st := r.d.State(deskP)
		if st.Window != nil || !st.HasConn || st.Conn != conn {
			t.Fatalf("state: %+v", st)
		}
		if got := r.closedReason(); got != CloseSecondConn {
			t.Fatalf("closed for %q", got)
		}
		if got := r.holdList(); len(got) != 1 || got[0] != (hold{deskP, w.Epoch, "", HoldWindowClosed}) {
			t.Fatalf("holds: %+v", got)
		}
		last := r.events()[len(r.events())-1]
		if last.Kind != EventSecondConn || last.Conn != (ConnID{0x99}) || last.Reason != "window-closed" {
			t.Fatalf("last event: %+v", last)
		}
		// A request pending is withdrawn the same way.
		req, err := r.d.Request(deskP, conn, WindowRequest{Targets: []TargetRef{ref("a", "L1")}, Ops: []Op{OpStop}, Nonce: nonce})
		if err != nil {
			t.Fatal(err)
		}
		wantErr(t, r.d.openControl(deskP, ConnID{0x98}), ErrSecondControl)
		_, err = r.d.Decide(req.ID, true)
		wantErr(t, err, ErrVoid)
	})

	n4("DecisionAfterCloseVoid", func(t *testing.T) {
		r := newRig(t)
		r.rows.set(deskP, "a", "L1")
		conn := r.connect(deskP)
		req, err := r.d.Request(deskP, conn, WindowRequest{Targets: []TargetRef{ref("a", "L1")}, Ops: []Op{OpStop}, Nonce: nonce})
		if err != nil {
			t.Fatal(err)
		}
		r.d.OnClose(deskP, conn, "control", "ended")
		conn2 := r.connect(deskP)
		ev, h := r.mark()
		out, err := r.d.Decide(req.ID, true)
		var v *VoidError
		if !errors.As(err, &v) || v.Reason != VoidUnknown || out.Approved || out.Window != nil {
			t.Fatalf("Decide: %+v %v", out, err)
		}
		if st := r.d.State(deskP); st.Window != nil || st.Pending != nil || st.Conn != conn2 {
			t.Fatalf("state: %+v", st)
		}
		if got := r.events()[ev:]; len(got) != 1 || got[0].Kind != EventVoid {
			t.Fatalf("events after a void decision: %+v", got)
		}
		if len(r.holdList()) != h {
			t.Fatal("a void decision held sends")
		}

		// A request on a connection that is no longer the principal's live one
		// is void as well, even if it were still pending.
		req2, err := r.d.Request(deskP, conn2, WindowRequest{Targets: []TargetRef{ref("a", "L1")}, Ops: []Op{OpStop}, Nonce: nonce})
		if err != nil {
			t.Fatal(err)
		}
		r.d.lock()
		r.d.pr[deskP].conn.id = ConnID{0x55}
		r.d.unlock()
		_, err = r.d.Decide(req2.ID, true)
		if !errors.As(err, &v) || v.Reason != VoidConnection {
			t.Fatalf("Decide on another connection: %v", err)
		}
		if st := r.d.State(deskP); st.Window != nil || st.Pending != nil {
			t.Fatalf("state: %+v", st)
		}
	})

	n4("DecisionAfterRestartVoid", func(t *testing.T) {
		r := newRig(t)
		r.rows.set(deskP, "a", "L1")
		conn := r.connect(deskP)
		req, err := r.d.Request(deskP, conn, WindowRequest{Targets: []TargetRef{ref("a", "L1")}, Ops: []Op{OpStop}, Nonce: nonce})
		if err != nil {
			t.Fatal(err)
		}
		// The daemon restarts: a new Desk, a new connection, the same directory.
		again := newRig(t, func(c *Config) { c.Directory = r.rows })
		conn2 := again.connect(deskP)
		out, err := again.d.Decide(req.ID, true)
		var v *VoidError
		if !errors.As(err, &v) || v.Reason != VoidUnknown || out.Approved {
			t.Fatalf("Decide after a restart: %+v %v", out, err)
		}
		if st := again.d.State(deskP); st.Window != nil || st.Pending != nil || st.Conn != conn2 {
			t.Fatalf("state: %+v", st)
		}
		if len(again.holdList()) != 0 {
			t.Fatal("held something")
		}
		// An ID that was never given is void in the same way.
		_, err = again.d.Decide("00", true)
		wantErr(t, err, ErrVoid)
	})

	n4("NewRequestReplacesPending", func(t *testing.T) {
		r := newRig(t)
		r.rows.set(deskP, "a", "L1")
		r.rows.set(deskP, "b", "L1")
		conn := r.connect(deskP)
		first, err := r.d.Request(deskP, conn, WindowRequest{Targets: []TargetRef{ref("a", "L1")}, Ops: []Op{OpStop}, Nonce: nonce})
		if err != nil {
			t.Fatal(err)
		}
		second, err := r.d.Request(deskP, conn, WindowRequest{Targets: []TargetRef{ref("b", "L1")}, Ops: []Op{OpStop, OpStart}, Nonce: nonce})
		if err != nil {
			t.Fatal(err)
		}
		if first.ID == second.ID || first.Code == second.Code {
			t.Fatalf("the replacement shares its ID or code: %+v %+v", first, second)
		}
		if st := r.d.State(deskP); st.Pending == nil || st.Pending.ID != second.ID {
			t.Fatalf("pending: %+v", st.Pending)
		}
		var w *EventKind
		for _, e := range r.events() {
			if e.Kind == EventWithdrawn && e.Request == first.ID && e.Reason == "replaced" {
				k := e.Kind
				w = &k
			}
		}
		if w == nil {
			t.Fatalf("no withdrawn event: %v", r.events())
		}
		_, err = r.d.Decide(first.ID, true)
		wantErr(t, err, ErrVoid)
		if st := r.d.State(deskP); st.Window != nil || st.Pending == nil {
			t.Fatalf("the void decision changed state: %+v", st)
		}
		out, err := r.d.Decide(second.ID, true)
		if err != nil || len(out.Window.Targets) != 1 || out.Window.Targets[0].Target != "b" || len(out.Window.Ops) != 2 {
			t.Fatalf("Decide: %+v %v", out, err)
		}
		// A request while a window is open is refused.
		_, err = r.d.Request(deskP, conn, WindowRequest{Targets: []TargetRef{ref("a", "L1")}, Ops: []Op{OpStop}, Nonce: nonce})
		wantErr(t, err, ErrWindowOpen)
	})

	n4("RequestRateLimited", func(t *testing.T) {
		r := newRig(t)
		r.rows.set(deskP, "a", "L1")
		conn := r.connect(deskP)
		q := WindowRequest{Targets: []TargetRef{ref("a", "L1")}, Ops: []Op{OpStop}, Nonce: nonce}
		for i := range 6 {
			// Refused requests spend nothing.
			if _, err := r.d.Request(deskP, conn, WindowRequest{Nonce: nonce}); !errors.Is(err, ErrBadRequest) {
				t.Fatal(err)
			}
			if _, err := r.d.Request(deskP, conn, q); err != nil {
				t.Fatalf("request %d: %v", i+1, err)
			}
			r.clk.advance(time.Minute)
		}
		_, err := r.d.Request(deskP, conn, q)
		wantErr(t, err, ErrRate)
		r.clk.advance(time.Hour)
		if _, err := r.d.Request(deskP, conn, q); err != nil {
			t.Fatalf("after the hour: %v", err)
		}
	})

	n4("DenyAndExpiry", func(t *testing.T) {
		r := newRig(t)
		r.rows.set(deskP, "a", "L1")
		conn := r.connect(deskP)
		q := WindowRequest{Targets: []TargetRef{ref("a", "L1")}, Ops: []Op{OpStop}, Nonce: nonce}
		req, _ := r.d.Request(deskP, conn, q)
		if want := req.Requested.Add(5 * time.Minute); !req.ExpiresAt.Equal(want) || req.ConnHash != HashConn(conn) || len(req.ConnHash) != 64 {
			t.Fatalf("request info: %+v", req)
		}
		out, err := r.d.Decide(req.ID, false)
		if err != nil || out.Approved || out.Window != nil {
			t.Fatalf("deny: %+v %v", out, err)
		}
		_, err = r.d.Decide(req.ID, true)
		wantErr(t, err, ErrVoid)

		req, _ = r.d.Request(deskP, conn, q)
		r.clk.advance(5 * time.Minute)
		_, err = r.d.Decide(req.ID, true)
		var v *VoidError
		if !errors.As(err, &v) || v.Reason != VoidExpired {
			t.Fatalf("Decide after the request expired: %v", err)
		}
		if st := r.d.State(deskP); st.Window != nil || st.Pending != nil {
			t.Fatalf("state: %+v", st)
		}
	})
}
