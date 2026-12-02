//go:build linux

package serve

import (
	"fmt"
	"testing"
	"time"

	"ataniq/internal/leadholder/wire"
)

// startRec records what the start callbacks of a Config were told, in
// channels, so that a test proves order by receiving and not by waiting.
type startRec struct {
	proven chan ProvenKind
	served chan wire.StartPhase
	// onServed, when set before a connection is dialled, runs in the status
	// callback before it records.
	onServed func(wire.StartPhase)
}

func newStartRec() *startRec {
	return &startRec{proven: make(chan ProvenKind, 64), served: make(chan wire.StartPhase, 64)}
}

// mod is a Config modifier for newRig.
func (s *startRec) mod(c *Config) {
	c.DaemonProven = func(k ProvenKind) { s.proven <- k }
	c.StatusServed = func(p wire.StartPhase) {
		if s.onServed != nil {
			s.onServed(p)
		}
		s.served <- p
	}
}

// quiet checks that no callback has been called since the last receive.
func (s *startRec) quiet(t *testing.T) {
	t.Helper()
	if n := len(s.proven); n != 0 {
		t.Errorf("DaemonProven was called %d more times", n)
	}
	if n := len(s.served); n != 0 {
		t.Errorf("StatusServed was called %d more times", n)
	}
}

func (s *startRec) recvProven(t *testing.T) ProvenKind {
	t.Helper()
	select {
	case k := <-s.proven:
		return k
	case <-time.After(patience):
		t.Fatal("DaemonProven was not called")
		return ""
	}
}

func (s *startRec) recvServed(t *testing.T) wire.StartPhase {
	t.Helper()
	select {
	case p := <-s.served:
		return p
	case <-time.After(patience):
		t.Fatal("StatusServed was not called")
		return ""
	}
}

// settle runs fn on a new connection of the rig in a sub-test. The rig's
// connection cleanup waits for the holder's exchange to end, so when settle
// returns the holder has done everything it will do for that connection.
func (r *rig) settle(t *testing.T, name string, fn func(t *testing.T, d *dconn)) {
	t.Helper()
	t.Run(name, func(t *testing.T) { fn(t, r.dial(t)) })
}

// statusRequest is an authenticated status request of the rig's epoch.
func (d *dconn) statusRequest() { d.mustSend([]byte(`{"op":"status","epoch":7}`)) }

// readStatus reads the answer to a status request.
func (d *dconn) readStatus() wire.Response {
	d.t.Helper()
	raw := d.read()
	resp, err := wire.DecodeResponse(raw)
	if err != nil || !resp.OK || resp.Status == nil {
		d.t.Fatalf("status answer %s, %v", raw, err)
	}
	return resp
}

// startOf asks the holder for its status over a new authenticated connection
// and returns the start member it carries.
func (r *rig) startOf(t *testing.T) wire.StartStatus {
	t.Helper()
	d := r.dial(t)
	d.handshake()
	d.statusRequest()
	resp := d.readStatus()
	if resp.Status.Start == nil {
		t.Fatal("the answer has no start member")
	}
	return *resp.Status.Start
}

func TestStartStatusSetter(t *testing.T) {
	t.Run("StartsAtWaiting", func(t *testing.T) {
		r := newRig(t)
		if got := r.startOf(t); got != (wire.StartStatus{Phase: wire.StartWaiting}) {
			t.Errorf("the first answer carries %+v", got)
		}
		if st, ok := r.e.srv.Start(); !ok || st.Phase != wire.StartWaiting || st.Reason != "" {
			t.Errorf("Start() = %+v, %v", st, ok)
		}
	})

	t.Run("StepsInOrder", func(t *testing.T) {
		r := newRig(t)
		for _, ph := range []wire.StartPhase{
			wire.StartPreparing, wire.StartLaunched, wire.StartReported, wire.StartJudged, wire.StartReleased,
		} {
			if err := r.e.srv.SetStart(wire.StartStatus{Phase: ph}); err != nil {
				t.Fatalf("SetStart(%s): %v", ph, err)
			}
			if got := r.startOf(t); got.Phase != ph || got.Reason != "" {
				t.Errorf("after %s the answer carries %+v", ph, got)
			}
		}
	})

	t.Run("RefusedStepKeepsThePhase", func(t *testing.T) {
		step := func(r *rig, want wire.StartPhase, bad ...wire.StartStatus) {
			t.Helper()
			for _, st := range bad {
				if err := r.e.srv.SetStart(st); err == nil {
					t.Errorf("SetStart(%+v) from %s was accepted", st, want)
				}
				if got, _ := r.e.srv.Start(); got.Phase != want || got.Reason != "" {
					t.Errorf("after the refused %+v the status is %+v, want %s", st, got, want)
				}
			}
			if got := r.startOf(t); got.Phase != want || got.Reason != "" {
				t.Errorf("the answer carries %+v, want %s", got, want)
			}
		}
		set := func(r *rig, st wire.StartStatus) {
			t.Helper()
			if err := r.e.srv.SetStart(st); err != nil {
				t.Fatalf("SetStart(%+v): %v", st, err)
			}
		}
		r := newRig(t)
		step(r, wire.StartWaiting,
			wire.StartStatus{Phase: wire.StartLaunched},                                // a skip
			wire.StartStatus{Phase: wire.StartWaiting},                                 // a repeat
			wire.StartStatus{Phase: "running"},                                         // unknown
			wire.StartStatus{},                                                         // no phase
			wire.StartStatus{Phase: wire.StartPreparing, Reason: wire.StartGateSilent}, // a reason without refused
			wire.StartStatus{Phase: wire.StartRefused},                                 // refused without a reason
			wire.StartStatus{Phase: wire.StartRefused, Reason: "because"},              // an unknown reason
			wire.StartStatus{Phase: wire.StartReleased},                                // a skip to the end
		)
		for _, ph := range []wire.StartPhase{wire.StartPreparing, wire.StartLaunched, wire.StartReported, wire.StartJudged} {
			set(r, wire.StartStatus{Phase: ph})
		}
		step(r, wire.StartJudged,
			wire.StartStatus{Phase: wire.StartReported}, // a step back
			wire.StartStatus{Phase: wire.StartJudged},   // a repeat
			wire.StartStatus{Phase: wire.StartWaiting},
		)
		set(r, wire.StartStatus{Phase: wire.StartReleased})
		step(r, wire.StartReleased,
			wire.StartStatus{Phase: wire.StartReleased},
			wire.StartStatus{Phase: wire.StartJudged},
			wire.StartStatus{Phase: wire.StartRefused, Reason: wire.StartNoRelease},
		)
		// Nothing follows refused either: a holder that refused cannot say judged.
		r2 := newRig(t)
		set(r2, wire.StartStatus{Phase: wire.StartRefused, Reason: wire.StartWorkloadSilent})
		if got := r2.startOf(t); got.Phase != wire.StartRefused || got.Reason != wire.StartWorkloadSilent {
			t.Fatalf("the answer carries %+v", got)
		}
		for _, ph := range wire.StartPhases() {
			bad := wire.StartStatus{Phase: ph}
			if ph == wire.StartRefused {
				bad.Reason = wire.StartGateSilent
			}
			if err := r2.e.srv.SetStart(bad); err == nil {
				t.Errorf("SetStart(%s) after refused was accepted", ph)
			}
		}
		if got, _ := r2.e.srv.Start(); got != (wire.StartStatus{Phase: wire.StartRefused, Reason: wire.StartWorkloadSilent}) {
			t.Errorf("the status moved after refused: %+v", got)
		}
	})

	t.Run("RefusedCarriesItsReason", func(t *testing.T) {
		r := newRig(t)
		for _, ph := range []wire.StartPhase{wire.StartPreparing, wire.StartLaunched, wire.StartReported, wire.StartJudged} {
			if err := r.e.srv.SetStart(wire.StartStatus{Phase: ph}); err != nil {
				t.Fatal(err)
			}
		}
		want := wire.StartStatus{Phase: wire.StartRefused, Reason: wire.StartGateSilent}
		if err := r.e.srv.SetStart(want); err != nil {
			t.Fatalf("refused after judged: %v", err)
		}
		if got := r.startOf(t); got != want {
			t.Errorf("the answer carries %+v, want %+v", got, want)
		}
		if got, ok := r.e.srv.Start(); !ok || got != want {
			t.Errorf("Start() = %+v, %v", got, ok)
		}
		// The error text names no phase of a caller's mistake in a way that matters
		// here; it must at least not be empty.
		if err := r.e.srv.SetStart(wire.StartStatus{Phase: wire.StartJudged}); err == nil || fmt.Sprint(err) == "" {
			t.Errorf("a step after refused: %v", err)
		}
	})
}
