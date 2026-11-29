package deskcontrol

import (
	"errors"
	"testing"
	"time"
)

func init() {
	n4("RenewVoidAfterClose", func(t *testing.T) {
		for name, closeIt := range map[string]func(*rig, ConnID){
			"console": func(r *rig, c ConnID) { wantErr(t, r.d.CloseFromConsole(deskP, c), nil) },
			"seat":    func(r *rig, _ ConnID) { r.d.CloseFromSeat(deskP) },
			"conn":    func(r *rig, c ConnID) { r.d.OnClose(deskP, c, "control", "ended") },
			"idle":    func(r *rig, _ ConnID) { r.clk.advance(30 * time.Minute) },
			"targets": func(r *rig, _ ConnID) { r.d.OwnershipChanged("a") },
		} {
			t.Run(name, func(t *testing.T) {
				r := newRig(t)
				conn := r.connect(deskP)
				w := r.window(deskP, conn, ref("a", "L1"))
				req, err := r.d.RenewRequest(deskP, conn, RenewRequest{Nonce: nonce})
				if err != nil || req.Kind != KindRenew || req.Epoch != w.Epoch {
					t.Fatalf("RenewRequest: %+v %v", req, err)
				}
				closeIt(r, conn)
				r.d.Sweep()
				if st := r.d.State(deskP); st.Window != nil || st.Pending != nil {
					t.Fatalf("the close left a window or a renewal: %+v", st)
				}
				ev, h := r.mark()
				out, err := r.d.Decide(req.ID, true)
				wantErr(t, err, ErrVoid)
				if out.Approved || out.Window != nil {
					t.Fatalf("outcome %+v", out)
				}
				if st := r.d.State(deskP); st.Window != nil {
					t.Fatal("a void renewal opened a window")
				}
				if got := r.holdList(); len(got) != h {
					t.Fatalf("holds after the void decision: %+v", got[h:])
				}
				if got := r.events()[ev:]; len(got) != 1 || got[0].Kind != EventVoid {
					t.Fatalf("events: %+v", got)
				}
			})
		}
	})

	n4("RenewHoldsQueued", func(t *testing.T) {
		r := newRig(t)
		conn := r.connect(deskP)
		w := r.window(deskP, conn, ref("a", "L1"), ref("b", "L1"))
		old, _ := r.d.Authorize(deskP, conn, ref("a", "L1"), OpStart)
		if err := r.d.StartRebind(old, "L2"); err != nil { // a kept target keeps the launch the window holds it at
			t.Fatal(err)
		}
		r.rows.set(deskP, "a", "L2") // the directory shows the launch that the start made
		r.clk.advance(25 * time.Minute)
		req, err := r.d.RenewRequest(deskP, conn, RenewRequest{Nonce: nonce})
		if err != nil {
			t.Fatal(err)
		}
		if len(req.Targets) != 2 || req.Targets[0] != ref("a", "L2") || req.Code == "" {
			t.Fatalf("renew request: %+v", req)
		}
		if holds := r.holdList(); len(holds) != 0 {
			t.Fatalf("a renew request held something: %+v", holds)
		}
		r.clk.advance(time.Minute)
		out, err := r.d.Decide(req.ID, true)
		if err != nil || !out.Approved || out.Kind != KindRenew {
			t.Fatalf("Decide: %+v %v", out, err)
		}
		nw := out.Window
		if nw.Epoch <= w.Epoch || nw.Conn != conn || nw.Effects != 0 {
			t.Fatalf("renewed window: %+v", nw)
		}
		if !nw.OpenedAt.Equal(r.clk.now()) || !nw.IdleDeadline.Equal(r.clk.now().Add(30*time.Minute)) || !nw.AbsoluteDeadline.Equal(r.clk.now().Add(8*time.Hour)) {
			t.Fatalf("deadlines are not fresh: %+v", nw)
		}
		if nw.Targets[0] != ref("a", "L2") || nw.Targets[1] != ref("b", "L1") {
			t.Fatalf("targets: %+v", nw.Targets)
		}
		holds := r.holdList()
		if len(holds) != 1 || holds[0] != (hold{deskP, w.Epoch, "", HoldWindowRenewed}) {
			t.Fatalf("holds: %+v", holds)
		}
		// The old epoch is over: nothing authorized under it takes effect.
		wantErr(t, r.d.Effected(old), ErrNoWindow)
		if _, err := r.d.Authorize(deskP, conn, ref("a", "L2"), OpStop); err != nil {
			t.Fatal(err)
		}
		last := r.events()[len(r.events())-1]
		if last.Kind != EventRenewed || last.Epoch != nw.Epoch {
			t.Fatalf("last event: %+v", last)
		}
		// The request is spent.
		_, err = r.d.Decide(req.ID, true)
		wantErr(t, err, ErrVoid)
	})

	n4("RenewKeptTargetMatchesWindow", func(t *testing.T) {
		r := newRig(t)
		conn := r.connect(deskP)
		r.window(deskP, conn, ref("a", "L1"), ref("b", "L1"))
		req, err := r.d.RenewRequest(deskP, conn, RenewRequest{Nonce: nonce})
		if err != nil {
			t.Fatal(err)
		}
		// A start under the window rebinds a to L2 before the owner decides.
		// The directory still shows L1 (it is behind the home's record), so
		// the directory alone would pass the renewal at the launch the
		// window no longer holds.
		start, err := r.d.Authorize(deskP, conn, ref("a", "L1"), OpStart)
		if err != nil {
			t.Fatal(err)
		}
		if err := r.d.StartRebind(start, "L2"); err != nil {
			t.Fatal(err)
		}
		ev, h := r.mark()
		_, err = r.d.Decide(req.ID, true)
		var v *VoidError
		if !errors.As(err, &v) || v.Reason != VoidTarget {
			t.Fatalf("Decide: %v", err)
		}
		st := r.d.State(deskP)
		if st.Window == nil || st.Window.Targets[0] != ref("a", "L2") || st.Pending != nil {
			t.Fatalf("a void renewal changed the window: %+v", st)
		}
		if got := r.holdList(); len(got) != h {
			t.Fatalf("holds after the void decision: %+v", got[h:])
		}
		if got := r.events()[ev:]; len(got) != 2 || got[0].Kind != EventWithdrawn || got[1].Kind != EventVoid {
			t.Fatalf("events: %+v", got)
		}
	})

	n4("RenewTargetRules", func(t *testing.T) {
		r := newRig(t)
		r.rows.set(deskP, "c", "L1")
		conn := r.connect(deskP)
		r.window(deskP, conn, ref("a", "L1"), ref("b", "L1"))
		// A kept target must be named at the launch the window holds it at.
		_, err := r.d.RenewRequest(deskP, conn, RenewRequest{Targets: []TargetRef{ref("a", "L7")}, Nonce: nonce})
		wantErr(t, err, ErrTargetNotHeld)
		// A new one must be a current row.
		_, err = r.d.RenewRequest(deskP, conn, RenewRequest{Targets: []TargetRef{ref("zz", "L1")}, Nonce: nonce})
		wantErr(t, err, ErrNoTarget)
		req, err := r.d.RenewRequest(deskP, conn, RenewRequest{Targets: []TargetRef{ref("b", "L1"), ref("c", "L1")}, Nonce: nonce})
		if err != nil {
			t.Fatal(err)
		}
		// A launch that changed before the owner decided makes it void.
		r.rows.set(deskP, "c", "L2")
		_, err = r.d.Decide(req.ID, true)
		var v *VoidError
		if !errors.As(err, &v) || v.Reason != VoidTarget {
			t.Fatalf("Decide: %v", err)
		}
		if st := r.d.State(deskP); st.Window == nil || len(st.Window.Targets) != 2 || st.Window.Targets[0].Target != "a" {
			t.Fatalf("a void renewal changed the window: %+v", st.Window)
		}
		r.rows.set(deskP, "c", "L1")
		req, _ = r.d.RenewRequest(deskP, conn, RenewRequest{Targets: []TargetRef{ref("b", "L1"), ref("c", "L1")}, Nonce: nonce})
		out, err := r.d.Decide(req.ID, true)
		if err != nil || len(out.Window.Targets) != 2 || out.Window.Targets[1] != ref("c", "L1") {
			t.Fatalf("Decide: %+v %v", out, err)
		}
	})
}
