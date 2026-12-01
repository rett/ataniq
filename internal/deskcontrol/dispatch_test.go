package deskcontrol

import (
	"slices"
	"testing"
	"time"
)

// gateIn is a dispatch input that passes in a fresh rig whose window is w and
// whose home session is S1.
func gateIn(w *Window) DispatchInput {
	return DispatchInput{Principal: deskP, Epoch: w.Epoch, Target: "a", Launch: "L1", BoundSession: "S1", TurnHolds: true}
}

func init() {
	// The gate takes the control mutex: what it asks of the home it asks with
	// the mutex held, and a close that starts meanwhile waits for it. With the
	// close first the send is held; with the gate first the dispatch passes and
	// the close and its hold come after.
	n4("DispatchGateUnderMutex", func(t *testing.T) {
		r := newRig(t)
		conn := r.connect(deskP)
		w := r.window(deskP, conn, ref("a", "L1"))
		in := gateIn(w)

		var locked bool
		var heldBy struct{ done, holds int }
		done := make(chan struct{})
		r.home.hook = func() {
			if r.d.mu.TryLock() {
				r.d.mu.Unlock()
			} else {
				locked = true
			}
			go func() {
				r.d.CloseFromSeat(deskP)
				close(done)
			}()
			// The close cannot complete while the gate holds the mutex.
			time.Sleep(50 * time.Millisecond)
			select {
			case <-done:
				heldBy.done = 1
			default:
			}
			heldBy.holds = len(r.holdList())
		}
		v := r.d.GateDispatch(in)
		r.home.hook = nil
		if !locked {
			t.Fatal("the control mutex was free while the gate asked the home")
		}
		if heldBy.done != 0 || heldBy.holds != 0 {
			t.Fatalf("the close ran inside the gate: %+v", heldBy)
		}
		if !v.Pass || v.Hold != "" {
			t.Fatalf("verdict with the gate first: %+v", v)
		}
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatal("the close never completed")
		}
		if got := r.holdList(); len(got) != 1 || got[0] != (hold{deskP, w.Epoch, "", HoldWindowClosed}) {
			t.Fatalf("holds after the close: %+v", got)
		}

		// The close first: the same input is held, and the home is not asked.
		r2 := newRig(t)
		conn2 := r2.connect(deskP)
		w2 := r2.window(deskP, conn2, ref("a", "L1"))
		r2.d.CloseFromSeat(deskP)
		v = r2.d.GateDispatch(gateIn(w2))
		if v.Pass || v.Hold != HoldWindowClosed {
			t.Fatalf("verdict with the close first: %+v", v)
		}
		if r2.home.n != 0 {
			t.Fatalf("the home was asked %d times about a closed window", r2.home.n)
		}

		// The gate does not move anything: no event, no hold, no deadline.
		r3 := newRig(t)
		conn3 := r3.connect(deskP)
		w3 := r3.window(deskP, conn3, ref("a", "L1"))
		ev, h := r3.mark()
		for range 3 {
			if v := r3.d.GateDispatch(gateIn(w3)); !v.Pass {
				t.Fatalf("verdict: %+v", v)
			}
		}
		r3.noneSince(ev, h)
		if got := r3.d.State(deskP).Window; got.IdleDeadline != w3.IdleDeadline || got.Effects != 0 {
			t.Fatalf("the gate moved the window: %+v", got)
		}
	})

	// Every refusal of the gate names one of the reasons of N4 3.3, and the
	// first check that fails names it.
	n4("DispatchGateHoldReasons", func(t *testing.T) {
		type scene struct {
			setup func(r *rig, conn ConnID) *Window
			in    func(w *Window, in *DispatchInput)
			want  HoldReason
		}
		open := func(r *rig, conn ConnID) *Window { return r.window(deskP, conn, ref("a", "L1"), ref("b", "L1")) }
		scenes := map[string]scene{
			"pass": {open, nil, ""},
			"closed by the seat": {func(r *rig, c ConnID) *Window {
				w := open(r, c)
				r.d.CloseFromSeat(deskP)
				return w
			}, nil, HoldWindowClosed},
			"closed by the console": {func(r *rig, c ConnID) *Window {
				w := open(r, c)
				r.d.CloseFromConsole(deskP, c)
				return w
			}, nil, HoldWindowClosed},
			"idle": {func(r *rig, c ConnID) *Window {
				w := open(r, c)
				r.clk.advance(DefaultIdleTimeout)
				return w
			}, nil, HoldWindowClosed},
			"absolute": {func(r *rig, c ConnID) *Window {
				w := open(r, c)
				r.clk.advance(DefaultAbsoluteTimeout)
				return w
			}, nil, HoldWindowClosed},
			"locked": {func(r *rig, c ConnID) *Window {
				w := open(r, c)
				r.d.LockFromSeat(deskP)
				return w
			}, nil, HoldWindowClosed},
			"refusals": {func(r *rig, c ConnID) *Window {
				w := open(r, c)
				for range 5 {
					r.d.NoteRefusal(deskP, c)
				}
				return w
			}, nil, HoldWindowClosed},
			"no targets left": {func(r *rig, c ConnID) *Window {
				w := r.window(deskP, c, ref("a", "L1"))
				r.d.OwnershipChanged("a")
				return w
			}, nil, HoldWindowClosed},
			"second connection": {func(r *rig, c ConnID) *Window {
				w := open(r, c)
				r.d.openControl(deskP, ConnID{0x66})
				return w
			}, nil, HoldWindowClosed},
			"renewed": {func(r *rig, c ConnID) *Window {
				w := open(r, c)
				req, err := r.d.RenewRequest(deskP, c, RenewRequest{Nonce: nonce})
				if err != nil {
					r.t.Fatal(err)
				}
				if out, err := r.d.Decide(req.ID, true); err != nil || !out.Approved {
					r.t.Fatalf("renewal: %+v %v", out, err)
				}
				return w
			}, nil, HoldWindowRenewed},
			"connection ended": {func(r *rig, c ConnID) *Window {
				w := open(r, c)
				r.d.OnClose(deskP, c, "control", "ended")
				return w
			}, nil, HoldConnectionEnded},
			// An epoch that this process never opened: after a restart the
			// principal is unknown or has not got so far.
			"restart, unknown principal": {open, func(w *Window, in *DispatchInput) { in.Principal = otherP }, HoldDaemonRestart},
			"restart, later epoch":       {open, func(w *Window, in *DispatchInput) { in.Epoch = w.Epoch + 7 }, HoldDaemonRestart},
			"restart, no epoch":          {open, func(w *Window, in *DispatchInput) { in.Epoch = 0 }, HoldDaemonRestart},
			// An epoch that has passed and is not remembered, or was never a
			// window's, is window-closed.
			"older epoch": {func(r *rig, c ConnID) *Window {
				w := open(r, c)
				r.d.CloseFromSeat(deskP)
				open(r, c)
				return w
			}, nil, HoldWindowClosed},
			"launch changed": {func(r *rig, c ConnID) *Window {
				w := open(r, c)
				r.rows.set(deskP, "a", "L2")
				r.d.LaunchChanged("a", "L2")
				return w
			}, nil, HoldLaunchChanged},
			"ownership changed": {func(r *rig, c ConnID) *Window {
				w := open(r, c)
				r.d.OwnershipChanged("a")
				return w
			}, nil, HoldTargetChanged},
			"target never in the window": {open, func(w *Window, in *DispatchInput) { in.Target = "zzz" }, HoldTargetChanged},
			"rebound by a start": {func(r *rig, c ConnID) *Window {
				w := open(r, c)
				a, err := r.d.Authorize(deskP, c, ref("a", "L1"), OpStart)
				if err != nil {
					r.t.Fatal(err)
				}
				r.rows.set(deskP, "a", "L2")
				if err := r.d.StartRebind(a, "L2"); err != nil {
					r.t.Fatal(err)
				}
				return w
			}, nil, HoldLaunchChanged},
			"other launch named": {open, func(w *Window, in *DispatchInput) { in.Launch = "L0" }, HoldLaunchChanged},
			"directory moved on": {func(r *rig, c ConnID) *Window {
				w := open(r, c)
				r.rows.set(deskP, "a", "L5") // the daemon has not told the package yet
				return w
			}, nil, HoldLaunchChanged},
			"directory row gone": {func(r *rig, c ConnID) *Window {
				w := open(r, c)
				r.rows.del(deskP, "a")
				return w
			}, nil, HoldLaunchChanged},
			"session changed": {func(r *rig, c ConnID) *Window {
				w := open(r, c)
				r.home.set(HomeView{Session: "S2", ViewFresh: true})
				return w
			}, nil, HoldSessionChanged},
			"home down": {func(r *rig, c ConnID) *Window {
				w := open(r, c)
				r.home.set(HomeView{ViewFresh: true})
				return w
			}, func(w *Window, in *DispatchInput) { in.BoundSession = "" }, HoldSessionChanged},
			"view stale": {func(r *rig, c ConnID) *Window {
				w := open(r, c)
				r.home.set(HomeView{Session: "S1"})
				return w
			}, nil, HoldWitnessStale},
			"turn moved": {open, func(w *Window, in *DispatchInput) { in.TurnHolds = false }, HoldTurnMoved},
			// The first check that fails names the hold.
			"window before session": {func(r *rig, c ConnID) *Window {
				w := open(r, c)
				r.d.CloseFromSeat(deskP)
				r.home.set(HomeView{Session: "S2"})
				return w
			}, func(w *Window, in *DispatchInput) { in.TurnHolds = false }, HoldWindowClosed},
			"launch before session": {func(r *rig, c ConnID) *Window {
				w := open(r, c)
				r.d.LaunchChanged("a", "L2")
				r.home.set(HomeView{Session: "S2"})
				return w
			}, func(w *Window, in *DispatchInput) { in.TurnHolds = false }, HoldLaunchChanged},
			"session before stale": {func(r *rig, c ConnID) *Window {
				w := open(r, c)
				r.home.set(HomeView{Session: "S2"})
				return w
			}, func(w *Window, in *DispatchInput) { in.TurnHolds = false }, HoldSessionChanged},
			"stale before turn": {func(r *rig, c ConnID) *Window {
				w := open(r, c)
				r.home.set(HomeView{Session: "S1"})
				return w
			}, func(w *Window, in *DispatchInput) { in.TurnHolds = false }, HoldWitnessStale},
		}
		known := []HoldReason{
			HoldWindowClosed, HoldWindowRenewed, HoldConnectionEnded, HoldDaemonRestart, HoldTurnMoved,
			HoldSessionChanged, HoldWitnessStale, HoldLaunchChanged, HoldTargetChanged,
		}
		for name, sc := range scenes {
			t.Run(name, func(t *testing.T) {
				r := newRig(t)
				conn := r.connect(deskP)
				w := sc.setup(r, conn)
				in := gateIn(w)
				if sc.in != nil {
					sc.in(w, &in)
				}
				v := r.d.GateDispatch(in)
				if sc.want == "" {
					if !v.Pass || v.Hold != "" {
						t.Fatalf("verdict: %+v", v)
					}
					return
				}
				if v.Pass || v.Hold != sc.want {
					t.Fatalf("verdict: %+v, want a hold %q", v, sc.want)
				}
				if !slices.Contains(known, v.Hold) {
					t.Fatalf("%q is not a reason of N4 3.3", v.Hold)
				}
			})
		}
		// The words of N4 3.3.
		for want, got := range map[string]HoldReason{
			"window-closed": HoldWindowClosed, "window-renewed": HoldWindowRenewed, "connection-ended": HoldConnectionEnded,
			"daemon-restart": HoldDaemonRestart, "turn-moved": HoldTurnMoved, "session-changed": HoldSessionChanged,
			"witness-stale": HoldWitnessStale, "launch-changed": HoldLaunchChanged, "target-changed": HoldTargetChanged,
		} {
			if string(got) != want {
				t.Errorf("the word %q is %q", want, got)
			}
		}
	})

	// What the gate answers for an epoch is what Sends.Hold was told for it,
	// and what it remembers is bounded: the epoch of a window older than that
	// answers window-closed.
	n4("DispatchGateEndedEpochsBounded", func(t *testing.T) {
		r := newRig(t, func(c *Config) { c.Limits.RequestsPerHour = 100000 })
		conn := r.connect(deskP)
		r.rows.set(deskP, "a", "L1")
		var epochs []uint64
		for i := range maxEndedEpochs + 5 {
			w := r.window(deskP, conn, ref("a", "L1"))
			epochs = append(epochs, w.Epoch)
			if i%2 == 0 {
				r.d.CloseFromSeat(deskP)
			} else {
				r.d.OnClose(deskP, conn, "control", "ended")
				conn = r.connect(deskP)
			}
			r.clk.advance(time.Second)
		}
		first, last := epochs[0], epochs[len(epochs)-1]
		in := DispatchInput{Principal: deskP, Target: "a", Launch: "L1", BoundSession: "S1", TurnHolds: true}
		in.Epoch = last
		if v := r.d.GateDispatch(in); v.Hold != HoldConnectionEnded && v.Hold != HoldWindowClosed {
			t.Fatalf("the last ended epoch: %+v", v)
		}
		if len(r.d.pr[deskP].ended.why) > maxEndedEpochs {
			t.Fatalf("%d epochs remembered", len(r.d.pr[deskP].ended.why))
		}
		in.Epoch = first
		if v := r.d.GateDispatch(in); v.Pass || v.Hold != HoldWindowClosed {
			t.Fatalf("an epoch the package forgot: %+v", v)
		}
		// The one before the last connection ended is remembered as such.
		in.Epoch = epochs[len(epochs)-2]
		want := HoldConnectionEnded
		if (len(epochs)-2)%2 == 0 {
			want = HoldWindowClosed
		}
		if v := r.d.GateDispatch(in); v.Hold != want {
			t.Fatalf("epoch %d: %+v, want %q", in.Epoch, v, want)
		}
	})
}
