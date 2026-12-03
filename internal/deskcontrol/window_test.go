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
	n4("EffectIdleFromEligibility", func(t *testing.T) {
		for _, op := range []Op{OpStop, OpStart} {
			t.Run(string(op), func(t *testing.T) {
				r := newRig(t)
				conn := r.connect(deskP)
				target := ref("a", "L1")
				w := r.window(deskP, conn, target)
				a, err := r.d.Authorize(deskP, conn, target, op)
				if err != nil {
					t.Fatal(err)
				}
				effect := w.IdleDeadline.Add(-time.Second)
				next := effect
				r.d.now = func() time.Time {
					now := next
					next = effect.Add(time.Second)
					return now
				}
				if op == OpStart {
					err = r.d.StartRebind(a, "L2")
				} else {
					err = r.d.Effected(a)
				}
				if err != nil {
					t.Fatal(err)
				}
				got := r.d.State(deskP).Window
				want := effect.Add(r.d.lim.IdleTimeout)
				if got == nil || !got.IdleDeadline.Equal(want) {
					t.Fatalf("window after effect = %+v, want idle deadline %v", got, want)
				}
			})
		}
	})

	n4("ControlWithoutWindowZeroEffects", func(t *testing.T) {
		r := newRig(t)
		r.rows.set(deskP, "a", "L1")
		conn := r.connect(deskP)
		ev, h := r.mark()
		_, err := r.d.Authorize(deskP, conn, ref("a", "L1"), OpStop)
		wantErr(t, err, ErrNoWindow)
		_, err = r.d.Authorize(otherP, conn, ref("a", "L1"), OpStop)
		wantErr(t, err, ErrNoWindow)
		wantErr(t, r.d.Effected(Authorization{Principal: deskP, Conn: conn, Epoch: 1}), ErrNoWindow)
		wantErr(t, r.d.StartRebind(Authorization{Principal: deskP, Conn: conn, Epoch: 1, Ref: ref("a", "L1"), Op: OpStart}, "L2"), ErrNoWindow)
		_, err = r.d.RenewRequest(deskP, conn, RenewRequest{Nonce: nonce})
		wantErr(t, err, ErrNoWindow)
		r.noneSince(ev, h)

		// A request that no one approved is no window.
		if _, err := r.d.Request(deskP, conn, WindowRequest{Targets: []TargetRef{ref("a", "L1")}, Ops: []Op{OpStop}, Nonce: nonce}); err != nil {
			t.Fatal(err)
		}
		_, err = r.d.Authorize(deskP, conn, ref("a", "L1"), OpStop)
		wantErr(t, err, ErrNoWindow)

		// A window belongs to its connection: another connection of the same
		// principal, or one the desk does not know, has none.
		r.d.OnClose(deskP, conn, "control", "ended")
		conn2 := r.connect(deskP)
		w := r.window(deskP, conn2, ref("a", "L1"))
		_, err = r.d.Authorize(deskP, conn, ref("a", "L1"), OpStop)
		wantErr(t, err, ErrNoWindow)
		if _, err := r.d.Authorize(deskP, conn2, ref("a", "L1"), OpStop); err != nil {
			t.Fatal(err)
		}
		if st := r.d.State(deskP); st.Window == nil || st.Window.Epoch != w.Epoch {
			t.Fatalf("state: %+v", st)
		}
	})

	n4("TargetOutsideWindowRefused", func(t *testing.T) {
		r := newRig(t)
		r.rows.set(deskP, "b", "L1")
		conn := r.connect(deskP)
		w := r.window(deskP, conn, ref("a", "L1"))
		ev, h := r.mark()
		_, err := r.d.Authorize(deskP, conn, ref("b", "L1"), OpStop)
		wantErr(t, err, ErrTargetNotHeld)
		_, err = r.d.Authorize(deskP, conn, ref("a", "L2"), OpStop)
		wantErr(t, err, ErrTargetNotHeld)
		_, err = r.d.Authorize(deskP, conn, ref("a", ""), OpStop)
		wantErr(t, err, ErrTargetNotHeld)
		_, err = r.d.Authorize(deskP, conn, ref("a", "L1"), OpSend)
		wantErr(t, err, ErrOpNotAllowed)
		_, err = r.d.Authorize(deskP, conn, ref("a", "L1"), OpInterrupt)
		wantErr(t, err, ErrOpNotAllowed)
		r.noneSince(ev, h)
		a, err := r.d.Authorize(deskP, conn, ref("a", "L1"), OpStart)
		if err != nil || a.Epoch != w.Epoch || a.Ref != ref("a", "L1") {
			t.Fatalf("Authorize: %+v %v", a, err)
		}
		// Refusals spent nothing and a pass moved nothing.
		if got := r.d.State(deskP).Window; got.IdleDeadline != w.IdleDeadline || got.Effects != 0 {
			t.Fatalf("window moved: %+v", got)
		}
	})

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

	n4("IdleCountsEffectsOnly", func(t *testing.T) {
		r := newRig(t)
		conn := r.connect(deskP)
		w := r.window(deskP, conn, ref("a", "L1"))
		if want := w.OpenedAt.Add(30 * time.Minute); !w.IdleDeadline.Equal(want) {
			t.Fatalf("idle deadline %v, want %v", w.IdleDeadline, want)
		}
		// Operations that changed nothing do not keep a window alive: an
		// authorization, a renew request, a start request's check, reads.
		r.clk.advance(29 * time.Minute)
		if _, err := r.d.Authorize(deskP, conn, ref("a", "L1"), OpStart); err != nil {
			t.Fatal(err)
		}
		if _, err := r.d.RenewRequest(deskP, conn, RenewRequest{Nonce: nonce}); err != nil {
			t.Fatal(err)
		}
		_ = r.d.State(deskP)
		r.clk.advance(2 * time.Minute)
		_, err := r.d.Authorize(deskP, conn, ref("a", "L1"), OpStop)
		wantErr(t, err, ErrNoWindow)
		if got := r.closedReason(); got != CloseIdle {
			t.Fatalf("closed for %q", got)
		}
	})

	n4("EffectMovesIdleDeadline", func(t *testing.T) {
		r := newRig(t)
		conn := r.connect(deskP)
		w := r.window(deskP, conn, ref("a", "L1"))
		r.clk.advance(20 * time.Minute)
		a, err := r.d.Authorize(deskP, conn, ref("a", "L1"), OpStop)
		if err != nil {
			t.Fatal(err)
		}
		if err := r.d.Effected(a); err != nil {
			t.Fatal(err)
		}
		got := r.d.State(deskP).Window
		if want := w.OpenedAt.Add(50 * time.Minute); !got.IdleDeadline.Equal(want) || got.Effects != 1 {
			t.Fatalf("after an effect: idle %v (want %v), effects %d", got.IdleDeadline, want, got.Effects)
		}
		r.clk.advance(20 * time.Minute) // 40 minutes from the open: still inside
		if _, err := r.d.Authorize(deskP, conn, ref("a", "L1"), OpStop); err != nil {
			t.Fatal(err)
		}
		r.clk.advance(11 * time.Minute)
		_, err = r.d.Authorize(deskP, conn, ref("a", "L1"), OpStop)
		wantErr(t, err, ErrNoWindow)
		if got := r.closedReason(); got != CloseIdle {
			t.Fatalf("closed for %q", got)
		}
	})

	n4("ExpiredIdle", func(t *testing.T) {
		r := newRig(t)
		conn := r.connect(deskP)
		w := r.window(deskP, conn, ref("a", "L1"))
		a, _ := r.d.Authorize(deskP, conn, ref("a", "L1"), OpStop)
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
		// What was authorized under the closed window grants nothing.
		wantErr(t, r.d.Effected(a), ErrNoWindow)
		if _, ok := r.d.NextWake(); ok {
			t.Fatal("a wake with nothing to wake for")
		}
	})

	n4("ExpiredAbsolute", func(t *testing.T) {
		r := newRig(t)
		conn := r.connect(deskP)
		w := r.window(deskP, conn, ref("a", "L1"))
		if want := w.OpenedAt.Add(8 * time.Hour); !w.AbsoluteDeadline.Equal(want) {
			t.Fatalf("absolute deadline %v, want %v", w.AbsoluteDeadline, want)
		}
		// An effect every 20 minutes keeps the idle deadline away for ever; the
		// absolute one still ends the window at 8 hours.
		for i := 1; i < 24; i++ {
			r.clk.advance(20 * time.Minute)
			a, err := r.d.Authorize(deskP, conn, ref("a", "L1"), OpStop)
			if err != nil {
				t.Fatalf("minute %d: %v", i*20, err)
			}
			if err := r.d.Effected(a); err != nil {
				t.Fatal(err)
			}
		}
		r.clk.advance(20 * time.Minute)
		_, err := r.d.Authorize(deskP, conn, ref("a", "L1"), OpStop)
		wantErr(t, err, ErrNoWindow)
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
		_, err := r.d.Authorize(deskP, conn, ref("a", "L1"), OpStop)
		wantErr(t, err, ErrNoWindow)
		_, err = r.d.Request(deskP, conn, WindowRequest{Targets: []TargetRef{ref("a", "L1")}, Ops: []Op{OpStop}, Nonce: nonce})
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

	// The hourly cap forgets a request exactly one hour after it was made:
	// pruneBefore drops the times at or before the cut.
	n4("RequestRateOneHourEdge", func(t *testing.T) {
		r := newRig(t)
		r.rows.set(deskP, "a", "L1")
		conn := r.connect(deskP)
		q := WindowRequest{Targets: []TargetRef{ref("a", "L1")}, Ops: []Op{OpStop}, Nonce: nonce}
		first := r.clk.now()
		for i := range 6 {
			if i > 0 {
				r.clk.advance(10 * time.Minute)
			}
			if _, err := r.d.Request(deskP, conn, q); err != nil {
				t.Fatalf("request %d: %v", i+1, err)
			}
		}
		// The sixth was made 50 minutes after the first. One nanosecond before
		// the first is an hour old, it still counts.
		r.clk.advance(first.Add(time.Hour - time.Nanosecond).Sub(r.clk.now()))
		_, err := r.d.Request(deskP, conn, q)
		wantErr(t, err, ErrRate)
		// At the hour it no longer counts, and the one that passes counts again.
		r.clk.advance(time.Nanosecond)
		if !r.clk.now().Equal(first.Add(time.Hour)) {
			t.Fatalf("the clock is at %v", r.clk.now())
		}
		if _, err := r.d.Request(deskP, conn, q); err != nil {
			t.Fatalf("at exactly one hour: %v", err)
		}
		_, err = r.d.Request(deskP, conn, q)
		wantErr(t, err, ErrRate)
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

func TestSignedDeadlineKeepsElapsedLimit(t *testing.T) {
	now := time.Now()
	r := newRig(t, func(cfg *Config) { cfg.Now = func() time.Time { return now } })
	w := r.window(deskP, r.connect(deskP), ref("a", "L1"))
	deadline := w.AbsoluteDeadline
	if deadline == deadline.Round(0) || deadline.Nanosecond() != 0 {
		t.Fatalf("rounded window deadline lost its monotonic reading: %v", deadline)
	}
}

// Set the deadlines independently to model a clock step without changing
// the host clock. Exercise approval and the live admission check.
func TestWindowChecksBothClockBounds(t *testing.T) {
	for _, boundary := range []string{"elapsed", "signed"} {
		for _, stage := range []string{"approval", "open"} {
			t.Run(stage+"/"+boundary, func(t *testing.T) {
				now := time.Now()
				r := newRig(t, func(cfg *Config) { cfg.Now = func() time.Time { return now } })
				conn := r.connect(deskP)
				target := ref("a", "L1")
				r.rows.set(deskP, target.Target, target.Launch)
				req, err := r.d.Request(deskP, conn, WindowRequest{Targets: []TargetRef{target}, Ops: []Op{OpStop}, Nonce: nonce})
				if err != nil {
					t.Fatal(err)
				}
				ps := r.d.pr[deskP]
				atBoundary := func(elapsed, wall *time.Time) {
					if boundary == "signed" {
						*wall = now.Round(0)
					} else {
						*elapsed = now
					}
				}
				if stage == "approval" {
					atBoundary(&ps.pending.absolute, &ps.pending.closesBy)
					if out, err := r.d.Decide(req.ID, true); err == nil || out.Approved {
						t.Fatal("approved an expired request")
					}
					return
				}
				if _, err := r.d.Decide(req.ID, true); err != nil {
					t.Fatal(err)
				}
				atBoundary(&ps.window.absolute, &ps.window.closesBy)
				_, err = r.d.Authorize(deskP, conn, target, OpStop)
				wantErr(t, err, ErrNoWindow)
				if reason := r.closedReason(); reason != CloseAbsolute {
					t.Fatalf("closed for %s", reason)
				}
			})
		}
	}
}
