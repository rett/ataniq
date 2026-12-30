package deskcontrol

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
)

// The tests of break-glass windows and of the list of control connections.
// Every top-level helper here starts with bg.

// bgReq is a break-glass request of p on conn for the targets, stop only, for
// five minutes.
func bgReq(p Principal, conn ConnID, targets ...Target) BreakGlassRequest {
	return BreakGlassRequest{Principal: p, ConnHash: HashConn(conn), Targets: targets, Ops: []Op{OpStop}, Duration: 5 * time.Minute}
}

// bgLog is a log of break-glass windows: it records each, and fails on
// demand.
type bgLog struct {
	got  []Window
	fail error
}

func (l *bgLog) log(w Window) error {
	if l.fail != nil {
		return l.fail
	}
	l.got = append(l.got, w)
	return nil
}

// bgOpen opens a break-glass window and fails the test on a refusal.
func bgOpen(r *rig, req BreakGlassRequest) Window {
	r.t.Helper()
	var l bgLog
	w, err := r.d.BreakGlass(req, l.log)
	if err != nil {
		r.t.Fatalf("BreakGlass: %v", err)
	}
	if len(l.got) != 1 {
		r.t.Fatalf("log called %d times", len(l.got))
	}
	return w
}

// bgUnchanged fails the test when the principal's epoch, window or pending
// request changed since st, or an event or hold came since the mark.
func bgUnchanged(r *rig, p Principal, epoch uint64, st State, ev, h int) {
	r.t.Helper()
	now := r.d.State(p)
	if (now.Window == nil) != (st.Window == nil) || (now.Pending == nil) != (st.Pending == nil) {
		r.t.Fatalf("the state changed: %+v, was %+v", now, st)
	}
	if got := r.d.pr[p].epoch; got != epoch {
		r.t.Fatalf("epoch %d, was %d", got, epoch)
	}
	r.noneSince(ev, h)
}

// Root's window needs no card, so it never holds an operation that writes to
// a lead, even in a phase that has them.
func TestBreakGlassOnlyStops(t *testing.T) {
	for _, phase := range []struct {
		name string
		mod  []func(*Config)
	}{{"phase 1", nil}, {"every operation built", []func(*Config){allOps}}} {
		t.Run(phase.name, func(t *testing.T) {
			r := newRig(t, phase.mod...)
			r.rows.set(deskP, "a", "L1")
			conn := r.connect(deskP)
			st, epoch := r.d.State(deskP), r.d.pr[deskP].epoch
			ev, h := r.mark()
			var l bgLog
			for _, ops := range [][]Op{
				{OpSend}, {OpInterrupt}, {OpStop, OpSend}, {OpInterrupt, OpStop}, {OpInterrupt, OpSend, OpStop}, {OpSend, OpSend},
			} {
				req := bgReq(deskP, conn, "a")
				req.Ops = ops
				if _, err := r.d.BreakGlass(req, l.log); !errors.Is(err, ErrBreakGlassStopOnly) {
					t.Fatalf("ops %v: %v", ops, err)
				}
			}
			twice := bgReq(deskP, conn, "a")
			twice.Ops = []Op{OpStop, OpStop}
			if _, err := r.d.BreakGlass(twice, l.log); !errors.Is(err, ErrOpNotAllowed) {
				t.Fatalf("stop twice: %v", err)
			}
			if len(l.got) != 0 {
				t.Fatal("log called on a refusal")
			}
			bgUnchanged(r, deskP, epoch, st, ev, h)

			if w := bgOpen(r, bgReq(deskP, conn, "a")); !slices.Equal(w.Ops, []Op{OpStop}) {
				t.Fatalf("ops %v", w.Ops)
			}
			for _, op := range []Op{OpSend, OpInterrupt} {
				if _, err := r.d.Authorize(deskP, conn, ref("a", "L1"), op); !errors.Is(err, ErrOpNotAllowed) {
					t.Fatalf("Authorize(%s): %v", op, err)
				}
			}
			if _, err := r.d.Authorize(deskP, conn, ref("a", "L1"), OpStop); err != nil {
				t.Fatalf("Authorize(stop): %v", err)
			}
		})
	}

	t.Run("a phase without stop", func(t *testing.T) {
		r := newRig(t, func(c *Config) { c.Ops = []Op{OpSend} })
		r.rows.set(deskP, "a", "L1")
		conn := r.connect(deskP)
		var l bgLog
		if _, err := r.d.BreakGlass(bgReq(deskP, conn, "a"), l.log); !errors.Is(err, ErrOpNotAllowed) || len(l.got) != 0 {
			t.Fatalf("stop: %v, log %v", err, l.got)
		}
	})
}

func init() {
	n4("ConnectionsListed", func(t *testing.T) {
		r := newRig(t)
		if got := r.d.Connections(); len(got) != 0 {
			t.Fatalf("no connection yet, got %+v", got)
		}
		r.rows.set(deskP, "a", "L1")
		owner := r.connect(deskP)
		w := r.window(deskP, owner, ref("a", "L1"))
		if err := r.d.LockFromSeat(otherP); err != nil {
			t.Fatal(err)
		}
		r.clk.advance(time.Minute)
		other := r.connect(otherP)
		third := Principal{Issuer: "another", ClientID: "desk:aaa"}
		thirdConn := r.connect(third)
		got := r.d.Connections()
		if len(got) != 3 {
			t.Fatalf("connections %+v", got)
		}
		// Sorted by issuer, then client id.
		if got[0].Principal != third || got[1].Principal != otherP || got[2].Principal != deskP {
			t.Fatalf("order %v %v %v", got[0].Principal, got[1].Principal, got[2].Principal)
		}
		o := got[2]
		if o.ConnHash != HashConn(owner) || len(o.ConnHash) != 64 || o.Window == nil || o.Window.Epoch != w.Epoch ||
			o.Locked || o.Pending || !o.Opened.Equal(r.clk.now().Add(-time.Minute)) {
			t.Fatalf("owner %+v", o)
		}
		if o.Window.Conn != (ConnID{}) {
			t.Fatal("the list returned a connection ID")
		}
		if !slices.Equal(o.Window.Targets, []TargetRef{ref("a", "L1")}) {
			t.Fatalf("targets %+v", o.Window.Targets)
		}
		x := got[1]
		if x.ConnHash != HashConn(other) || !x.Locked || x.Window != nil || x.Pending || !x.Opened.Equal(r.clk.now()) {
			t.Fatalf("other %+v", x)
		}
		if got[0].ConnHash != HashConn(thirdConn) {
			t.Fatalf("third %+v", got[0])
		}
		// The list holds copies.
		o.Window.Targets[0] = ref("x", "y")
		if st := r.d.State(deskP); st.Window.Targets[0] != ref("a", "L1") {
			t.Fatal("the list shares the window's targets")
		}
		// A pending request is shown.
		if _, err := r.d.Request(third, thirdConn, WindowRequest{Targets: []TargetRef{ref("a", "")}, Ops: []Op{OpStop}, Nonce: nonce}); err == nil {
			t.Fatal("a request for a target not in the directory passed")
		}
		r.rows.set(third, "b", "L2")
		if _, err := r.d.Request(third, thirdConn, WindowRequest{Targets: []TargetRef{ref("b", "L2")}, Ops: []Op{OpStop}, Nonce: nonce}); err != nil {
			t.Fatal(err)
		}
		if got := r.d.Connections(); !got[0].Pending {
			t.Fatalf("pending not shown: %+v", got[0])
		}
		// A closed connection is gone.
		r.d.OnClose(otherP, other, "control", "")
		got = r.d.Connections()
		if len(got) != 2 || got[0].Principal != third || got[1].Principal != deskP {
			t.Fatalf("after a close: %+v", got)
		}
		// A window past its deadline is closed by the list.
		r.clk.advance(DefaultIdleTimeout)
		got = r.d.Connections()
		if got[1].Window != nil {
			t.Fatalf("an expired window listed: %+v", got[1].Window)
		}
	})

	n4("BreakGlassOpensOnLiveConn", func(t *testing.T) {
		r := newRig(t)
		r.rows.set(deskP, "a", "L1")
		r.rows.set(deskP, "b", "L7")
		conn := r.connect(deskP)
		ev, h := r.mark()
		w := bgOpen(r, bgReq(deskP, conn, "b", "a"))
		if w.Conn != conn || w.Epoch != 1 || !w.BreakGlass || w.Principal != deskP {
			t.Fatalf("window %+v", w)
		}
		if !slices.Equal(w.Targets, []TargetRef{ref("b", "L7"), ref("a", "L1")}) || !slices.Equal(w.Ops, []Op{OpStop}) {
			t.Fatalf("targets %+v ops %v", w.Targets, w.Ops)
		}
		now := r.clk.now()
		if !w.OpenedAt.Equal(now) || !w.IdleDeadline.Equal(now.Add(5*time.Minute)) || !w.AbsoluteDeadline.Equal(now.Add(5*time.Minute)) {
			t.Fatalf("times %+v", w)
		}
		// The opening reports no event; the record is the log's.
		r.noneSince(ev, h)
		st := r.d.State(deskP)
		if st.Window == nil || !st.Window.BreakGlass || st.Window.Conn != conn || st.Window.Epoch != 1 {
			t.Fatalf("state %+v", st.Window)
		}
		if _, err := r.d.Authorize(deskP, conn, ref("a", "L1"), OpStop); err != nil {
			t.Fatalf("Authorize(stop): %v", err)
		}
		if _, err := r.d.Authorize(deskP, conn, ref("a", "L2"), OpStop); !errors.Is(err, ErrTargetNotHeld) {
			t.Fatalf("Authorize at another launch: %v", err)
		}
		// The epoch only rises: a second window after a close is at 3.
		if err := r.d.CloseFromConsole(deskP, conn); err != nil {
			t.Fatal(err)
		}
		if w := bgOpen(r, bgReq(deskP, conn, "a")); w.Epoch != 3 {
			t.Fatalf("second epoch %d", w.Epoch)
		}

		t.Run("an unknown hash, or a closed connection's", func(t *testing.T) {
			r := newRig(t)
			r.rows.set(deskP, "a", "L1")
			conn := r.connect(deskP)
			var l bgLog
			req := bgReq(deskP, conn, "a")
			req.ConnHash = strings.Repeat("ab", 32)
			if _, err := r.d.BreakGlass(req, l.log); !errors.Is(err, ErrNoConnection) {
				t.Fatalf("unknown hash: %v", err)
			}
			if _, err := r.d.BreakGlass(bgReq(otherP, conn, "a"), l.log); !errors.Is(err, ErrNoConnection) {
				t.Fatalf("another principal: %v", err)
			}
			r.d.OnClose(deskP, conn, "control", "")
			if _, err := r.d.BreakGlass(bgReq(deskP, conn, "a"), l.log); !errors.Is(err, ErrNoConnection) {
				t.Fatalf("closed connection: %v", err)
			}
			again := r.connect(deskP)
			if _, err := r.d.BreakGlass(bgReq(deskP, conn, "a"), l.log); !errors.Is(err, ErrNoConnection) {
				t.Fatalf("the old hash after a new connection: %v", err)
			}
			if len(l.got) != 0 {
				t.Fatal("log called on a refusal")
			}
			bgOpen(r, bgReq(deskP, again, "a"))
		})

		t.Run("malformed requests", func(t *testing.T) {
			r := newRig(t)
			r.rows.set(deskP, "a", "L1")
			conn := r.connect(deskP)
			var l bgLog
			many := make([]Target, 0, 65)
			for i := range 65 {
				many = append(many, Target("t"+strings.Repeat("x", i)))
			}
			for name, mut := range map[string]func(*BreakGlassRequest){
				"no target":       func(q *BreakGlassRequest) { q.Targets = nil },
				"a target twice":  func(q *BreakGlassRequest) { q.Targets = []Target{"a", "a"} },
				"a bad target":    func(q *BreakGlassRequest) { q.Targets = []Target{"a b"} },
				"too many":        func(q *BreakGlassRequest) { q.Targets = many },
				"no op":           func(q *BreakGlassRequest) { q.Ops = nil },
				"an unknown op":   func(q *BreakGlassRequest) { q.Ops = []Op{"restart"} },
				"a bad principal": func(q *BreakGlassRequest) { q.Principal.ClientID = "desk owner" },
				"a short hash":    func(q *BreakGlassRequest) { q.ConnHash = q.ConnHash[:63] },
				"an upper hash":   func(q *BreakGlassRequest) { q.ConnHash = strings.ToUpper(q.ConnHash) },
			} {
				req := bgReq(deskP, conn, "a")
				mut(&req)
				if _, err := r.d.BreakGlass(req, l.log); !errors.Is(err, ErrBadRequest) {
					t.Errorf("%s: %v", name, err)
				}
			}
			if _, err := r.d.BreakGlass(bgReq(deskP, conn, "a"), nil); !errors.Is(err, ErrBadRequest) {
				t.Errorf("no log: %v", err)
			}
			if len(l.got) != 0 || r.d.State(deskP).Window != nil {
				t.Fatal("a malformed request opened something")
			}
		})
	})

	n4("BreakGlassRefusesStart", func(t *testing.T) {
		for _, phase := range []struct {
			name string
			mod  []func(*Config)
		}{{"phase 1", nil}, {"start built", []func(*Config){allOps}}} {
			t.Run(phase.name, func(t *testing.T) {
				r := newRig(t, phase.mod...)
				r.rows.set(deskP, "a", "L1")
				conn := r.connect(deskP)
				called := false
				for _, ops := range [][]Op{{OpStart}, {OpStop, OpStart}, {OpStart, OpStart}} {
					req := bgReq(deskP, conn, "a")
					req.Ops = ops
					if _, err := r.d.BreakGlass(req, func(Window) error { called = true; return nil }); !errors.Is(err, ErrStartNever) {
						t.Fatalf("ops %v: %v", ops, err)
					}
				}
				if called || r.d.State(deskP).Window != nil {
					t.Fatal("log called or a window opened")
				}
				w := bgOpen(r, bgReq(deskP, conn, "a"))
				if _, err := r.d.Authorize(deskP, conn, ref("a", "L1"), OpStart); !errors.Is(err, ErrOpNotAllowed) {
					t.Fatalf("Authorize(start): %v", err)
				}
				if err := r.startRequest(deskP, conn, w.Epoch, ref("a", "L1")); !errors.Is(err, ErrOpNotAllowed) {
					t.Fatalf("StartRequest: %v", err)
				}
			})
		}
	})

	n4("BreakGlassDeadline", func(t *testing.T) {
		r := newRig(t)
		r.rows.set(deskP, "a", "L1")
		conn := r.connect(deskP)
		for _, d := range []time.Duration{0, -time.Minute, 31 * time.Minute, 90 * time.Second, time.Minute + time.Nanosecond, time.Hour} {
			req := bgReq(deskP, conn, "a")
			req.Duration = d
			if _, err := r.d.BreakGlass(req, func(Window) error { return nil }); !errors.Is(err, ErrBreakGlassDuration) {
				t.Fatalf("duration %v: %v", d, err)
			}
		}
		req := bgReq(deskP, conn, "a")
		req.Duration = 30 * time.Minute
		w := bgOpen(r, req)
		opened := r.clk.now()
		if next, ok := r.d.NextWake(); !ok || !next.Equal(opened.Add(30*time.Minute)) {
			t.Fatalf("NextWake = %v %v", next, ok)
		}
		// An effect moves the idle deadline past the absolute one; the window
		// still closes at the absolute deadline.
		r.clk.advance(20 * time.Minute)
		a, err := r.d.Authorize(deskP, conn, ref("a", "L1"), OpStop)
		if err != nil {
			t.Fatal(err)
		}
		if err := r.d.Effected(a); err != nil {
			t.Fatal(err)
		}
		if st := r.d.State(deskP); st.Window == nil || !st.Window.IdleDeadline.After(st.Window.AbsoluteDeadline) {
			t.Fatalf("the idle deadline did not move: %+v", st.Window)
		}
		if next, ok := r.d.NextWake(); !ok || !next.Equal(opened.Add(30*time.Minute)) {
			t.Fatalf("NextWake after the effect = %v %v", next, ok)
		}
		r.clk.advance(10*time.Minute - time.Nanosecond)
		if r.d.State(deskP).Window == nil {
			t.Fatal("closed before the deadline")
		}
		r.clk.advance(time.Nanosecond)
		r.d.Sweep()
		if r.d.State(deskP).Window != nil {
			t.Fatal("open after the absolute deadline")
		}
		if got := r.closedReason(); got != CloseAbsolute {
			t.Fatalf("closed with %s", got)
		}
		if ev := r.events(); ev[len(ev)-1].Epoch != w.Epoch {
			t.Fatalf("closed event %+v", ev[len(ev)-1])
		}
	})

	n4("BreakGlassLogFirst", func(t *testing.T) {
		r := newRig(t)
		r.rows.set(deskP, "a", "L1")
		conn := r.connect(deskP)
		var held, sawWindow bool
		w, err := r.d.BreakGlass(bgReq(deskP, conn, "a"), func(w Window) error {
			// A call of the desk here would deadlock: the mutex is held.
			if r.d.mu.TryLock() {
				r.d.mu.Unlock()
			} else {
				held = true
			}
			sawWindow = w.Epoch == 1 && w.BreakGlass && w.Conn == conn && slices.Equal(w.Targets, []TargetRef{ref("a", "L1")})
			// The window is not installed yet.
			if r.d.pr[deskP].window != nil {
				sawWindow = false
			}
			return nil
		})
		if err != nil || !held || !sawWindow || w.Epoch != 1 {
			t.Fatalf("held %v saw %v window %+v err %v", held, sawWindow, w, err)
		}

		r2 := newRig(t)
		r2.rows.set(deskP, "a", "L1")
		conn2 := r2.connect(deskP)
		st := r2.d.State(deskP)
		ev, h := r2.mark()
		cause := errors.New("disk full")
		_, err = r2.d.BreakGlass(bgReq(deskP, conn2, "a"), func(Window) error { return cause })
		if !errors.Is(err, ErrBreakGlassLog) || !errors.Is(err, cause) {
			t.Fatalf("failing log: %v", err)
		}
		bgUnchanged(r2, deskP, 0, st, ev, h)
		if _, err := r2.d.Authorize(deskP, conn2, ref("a", "L1"), OpStop); !errors.Is(err, ErrNoWindow) {
			t.Fatalf("a window after a failed log: %v", err)
		}
	})

	n4("BreakGlassRefusedWhenBusy", func(t *testing.T) {
		t.Run("locked", func(t *testing.T) {
			r := newRig(t)
			r.rows.set(deskP, "a", "L1")
			if err := r.d.LockFromSeat(deskP); err != nil {
				t.Fatal(err)
			}
			conn := r.connect(deskP)
			st, ev, h := r.d.State(deskP), len(r.events()), len(r.holdList())
			epoch := r.d.pr[deskP].epoch
			if _, err := r.d.BreakGlass(bgReq(deskP, conn, "a"), func(Window) error { return nil }); !errors.Is(err, ErrLocked) {
				t.Fatalf("locked: %v", err)
			}
			bgUnchanged(r, deskP, epoch, st, ev, h)
		})
		t.Run("a window open", func(t *testing.T) {
			r := newRig(t)
			conn := r.connect(deskP)
			r.window(deskP, conn, ref("a", "L1"))
			st, epoch := r.d.State(deskP), r.d.pr[deskP].epoch
			ev, h := r.mark()
			if _, err := r.d.BreakGlass(bgReq(deskP, conn, "a"), func(Window) error { return nil }); !errors.Is(err, ErrWindowOpen) {
				t.Fatalf("window open: %v", err)
			}
			bgUnchanged(r, deskP, epoch, st, ev, h)
		})
		t.Run("a request pending", func(t *testing.T) {
			r := newRig(t)
			r.rows.set(deskP, "a", "L1")
			conn := r.connect(deskP)
			if _, err := r.d.Request(deskP, conn, WindowRequest{Targets: []TargetRef{ref("a", "L1")}, Ops: []Op{OpStop}, Nonce: nonce}); err != nil {
				t.Fatal(err)
			}
			st, epoch := r.d.State(deskP), r.d.pr[deskP].epoch
			ev, h := r.mark()
			if _, err := r.d.BreakGlass(bgReq(deskP, conn, "a"), func(Window) error { return nil }); !errors.Is(err, ErrWindowOpen) {
				t.Fatalf("pending: %v", err)
			}
			bgUnchanged(r, deskP, epoch, st, ev, h)
		})
		t.Run("a target not in the directory, or without a launch", func(t *testing.T) {
			r := newRig(t)
			r.rows.set(deskP, "a", "L1")
			r.rows.set(deskP, "never", "")
			r.rows.set(otherP, "theirs", "L9")
			conn := r.connect(deskP)
			st := r.d.State(deskP)
			ev, h := r.mark()
			for _, ts := range [][]Target{{"gone"}, {"a", "gone"}, {"never"}, {"theirs"}} {
				if _, err := r.d.BreakGlass(bgReq(deskP, conn, ts...), func(Window) error { return nil }); !errors.Is(err, ErrNoTarget) {
					t.Fatalf("targets %v: %v", ts, err)
				}
			}
			bgUnchanged(r, deskP, 0, st, ev, h)
		})
	})

	n4("BreakGlassNoRenew", func(t *testing.T) {
		r := newRig(t)
		r.rows.set(deskP, "a", "L1")
		conn := r.connect(deskP)
		bgOpen(r, bgReq(deskP, conn, "a"))
		requests := len(r.d.pr[deskP].requests)
		ev, h := r.mark()
		for _, req := range []RenewRequest{{Nonce: nonce}, {Targets: []TargetRef{ref("a", "L1")}, Nonce: nonce}} {
			if _, err := r.d.RenewRequest(deskP, conn, req); !errors.Is(err, ErrBreakGlassRenew) {
				t.Fatalf("RenewRequest: %v", err)
			}
		}
		if got := len(r.d.pr[deskP].requests); got != requests {
			t.Fatalf("the renewal spent the rate: %d requests, was %d", got, requests)
		}
		if r.d.State(deskP).Pending != nil {
			t.Fatal("a renewal is pending")
		}
		r.noneSince(ev, h)
	})

	n4("BreakGlassClosesWithConn", func(t *testing.T) {
		r := newRig(t)
		r.rows.set(deskP, "a", "L1")
		conn := r.connect(deskP)
		w := bgOpen(r, bgReq(deskP, conn, "a"))
		r.d.OnClose(deskP, conn, "control", "")
		if r.d.State(deskP).Window != nil {
			t.Fatal("the window outlived its connection")
		}
		if got := r.closedReason(); got != CloseConnection {
			t.Fatalf("closed with %s", got)
		}
		holds := r.holdList()
		if len(holds) != 1 || holds[0] != (hold{deskP, w.Epoch, "", HoldConnectionEnded}) {
			t.Fatalf("holds %+v", holds)
		}
		if _, err := r.d.Authorize(deskP, conn, ref("a", "L1"), OpStop); !errors.Is(err, ErrNoWindow) {
			t.Fatalf("Authorize after the end: %v", err)
		}
	})
}
