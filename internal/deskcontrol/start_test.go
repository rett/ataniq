package deskcontrol

import (
	"errors"
	"testing"
	"time"
)

// reasonOf returns the reason of a recheck failure, or "" for a pass.
func reasonOf(t *testing.T, err error) string {
	t.Helper()
	if err == nil {
		return ""
	}
	var re *RecheckError
	if !errors.As(err, &re) || !errors.Is(err, ErrRecheck) {
		t.Fatalf("not a recheck failure: %v", err)
	}
	return re.Reason
}

// startSteps is a fake start: recheck (a), then a bind that only runs when
// (a) passed, then recheck (b). It records what ran.
type startSteps struct {
	r     *rig
	binds int
}

func (s *startSteps) recheckA(adm Admission) string {
	s.r.t.Helper()
	return reasonOf(s.r.t, s.r.d.RecheckStart(adm))
}

func (s *startSteps) bind() { s.binds++ }

func (r *rig) startRequest(p Principal, conn ConnID, epoch uint64, ref TargetRef) error {
	return r.d.StartRequest(p, conn, epoch, ref, r.clk.now().Add(DefaultRequestTTL))
}

func init() {
	n4("StartRequestExpirySpendsNothing", func(t *testing.T) {
		r := newRig(t)
		conn := r.connect(deskP)
		target := ref("a", "L1")
		w := r.window(deskP, conn, target)
		if err := r.d.CheckStartRequest(deskP, conn, w.Epoch, target); err != nil {
			t.Fatal(err)
		}
		r.d.dir = delayedDirectory{r.rows, func() { r.clk.advance(DefaultIdleTimeout) }}
		err := r.startRequest(deskP, conn, w.Epoch, target)
		if !errors.Is(err, ErrNoWindow) || len(r.d.startLast) != 0 || r.d.State(deskP).Window != nil {
			t.Fatalf("start request at expiry = %v, spacing = %v", err, r.d.startLast)
		}
	})

	// A lock that lands after the admission and before the bind is seen by
	// recheck (a): the start is "not done", the home is never called and no
	// launch record is written.
	n4("LockBeforeBindNoRecord", func(t *testing.T) {
		r := newRig(t)
		conn := r.connect(deskP)
		w := r.window(deskP, conn, ref("a", "L1"))
		adm := r.admitOK(deskP, conn, areq("cmd-1", w.Epoch, ref("a", "L1"), OpStart))
		if len(r.log.records()) != 1 {
			t.Fatalf("records: %+v", r.log.records())
		}
		s := &startSteps{r: r}
		r.d.LockFromSeat(deskP)
		ev, h := r.mark()
		if got := s.recheckA(adm); got != RecheckLocked {
			t.Fatalf("recheck (a) after a lock: %q", got)
		}
		if got := s.recheckA(adm); got == "" {
			s.bind()
		}
		if s.binds != 0 {
			t.Fatal("the bind ran after a failed recheck (a)")
		}
		r.noneSince(ev, h)
		if n := len(r.log.records()); n != 1 {
			t.Fatalf("%d records after the recheck", n)
		}
		// The admission does not rebind a target after the lock, and the same
		// command is still the admitted one.
		wantErr(t, r.d.StartRebind(adm.Authorization, "L2"), ErrNoWindow)
		again, err := r.d.Admit(deskP, conn, areq("cmd-1", w.Epoch, ref("a", "L1"), OpStart))
		wantErr(t, err, ErrAlreadyAdmitted)
		if again.Record.AdmissionID != adm.Record.AdmissionID {
			t.Fatalf("repeat: %+v", again.Record)
		}
	})

	// A lock or a close that lands after the bind's reply is seen by recheck
	// (b): the caller writes the launch record's begin and an outcome of
	// abandoned with the reason, and nothing starts. Nothing rebinds the
	// target.
	n4("LockAfterBindAbandoned", func(t *testing.T) {
		cases := map[string]struct {
			between func(*rig)
			want    string
			rebind  error
		}{
			"lock":     {func(r *rig) { r.d.LockFromSeat(deskP) }, RecheckLocked, ErrNoWindow},
			"console":  {func(r *rig) { r.d.LockFromConsole(deskP, r.d.State(deskP).Conn) }, RecheckLocked, ErrNoWindow},
			"close":    {func(r *rig) { r.d.CloseFromSeat(deskP) }, RecheckWindowClosed, ErrNoWindow},
			"window":   {func(r *rig) { r.d.CloseFromConsole(deskP, r.d.State(deskP).Conn) }, RecheckWindowClosed, ErrNoWindow},
			"idle":     {func(r *rig) { r.clk.advance(DefaultIdleTimeout) }, RecheckWindowClosed, ErrNoWindow},
			"absolute": {func(r *rig) { r.clk.advance(DefaultAbsoluteTimeout) }, RecheckWindowClosed, ErrNoWindow},
			"conn": {func(r *rig) { r.d.OnClose(deskP, r.d.State(deskP).Conn, "control", "ended") },
				RecheckWindowClosed, ErrNoWindow},
			// A lock then an unlock: the window stays closed.
			"unlock": {func(r *rig) {
				r.d.LockFromSeat(deskP)
				if err := r.d.Unlock(deskP); err != nil {
					r.t.Fatal(err)
				}
			}, RecheckWindowClosed, ErrNoWindow},
			// A renewal replaces the window with a new epoch: the start was
			// admitted under the old one.
			"renewal": {func(r *rig) {
				req, err := r.d.RenewRequest(deskP, r.d.State(deskP).Conn, RenewRequest{Nonce: nonce})
				if err != nil {
					r.t.Fatal(err)
				}
				if out, err := r.d.Decide(req.ID, true); err != nil || !out.Approved {
					r.t.Fatalf("renewal: %+v %v", out, err)
				}
			}, RecheckWindowClosed, ErrNoWindow},
			// The target left the window.
			"launch": {func(r *rig) { r.d.LaunchChanged("a", "L2") }, RecheckLaunchChanged, ErrTargetNotHeld},
			"owner":  {func(r *rig) { r.d.OwnershipChanged("a") }, RecheckLaunchChanged, ErrTargetNotHeld},
		}
		for name, c := range cases {
			t.Run(name, func(t *testing.T) {
				r := newRig(t)
				conn := r.connect(deskP)
				w := r.window(deskP, conn, ref("a", "L1"), ref("b", "L1"))
				adm := r.admitOK(deskP, conn, areq("cmd-1", w.Epoch, ref("a", "L1"), OpStart))
				s := &startSteps{r: r}
				if got := s.recheckA(adm); got != "" {
					t.Fatalf("recheck (a): %q", got)
				}
				s.bind()
				c.between(r)
				ev, h := r.mark()
				if got := s.recheckA(adm); got != c.want {
					t.Fatalf("recheck (b): %q, want %q", got, c.want)
				}
				if name == "idle" || name == "absolute" {
					// The deadline passed unseen: the check of the deadlines that
					// every call makes closes the window, and reports that alone.
					if got := r.events()[ev:]; len(got) != 1 || got[0].Kind != EventClosed || got[0].Reason != name {
						t.Fatalf("events: %+v", got)
					}
					ev, h = r.mark()
				}
				if s.binds != 1 {
					t.Fatalf("binds: %d", s.binds)
				}
				// The recheck changed nothing, and it repeats.
				if got := s.recheckA(adm); got != c.want {
					t.Fatalf("second recheck: %q", got)
				}
				r.noneSince(ev, h)
				if n := len(r.log.records()); n != 1 {
					t.Fatalf("%d records", n)
				}
				// The abandoned start rebinds nothing.
				wantErr(t, r.d.StartRebind(adm.Authorization, "L9"), c.rebind)
				if st := r.d.State(deskP); st.Window != nil {
					for _, x := range st.Window.Targets {
						if x.Launch == "L9" {
							t.Fatalf("the target was rebound: %+v", st.Window)
						}
					}
				}
			})
		}
	})

	// The recheck passes while everything holds, and it moves nothing: the
	// idle deadline, the effects and the refusal count are as they were. It
	// answers for an admitted start only.
	n4("RecheckStartPassesAndMovesNothing", func(t *testing.T) {
		r := newRig(t)
		conn := r.connect(deskP)
		w := r.window(deskP, conn, ref("a", "L1"), ref("b", "L1"))
		adm := r.admitOK(deskP, conn, areq("cmd-1", w.Epoch, ref("a", "L1"), OpStart))
		stop := r.admitOK(deskP, conn, areq("cmd-2", w.Epoch, ref("b", "L1"), OpStop))
		r.clk.advance(10 * time.Minute)
		ev, h := r.mark()
		for range 3 {
			wantErr(t, r.d.RecheckStart(adm), nil)
		}
		r.noneSince(ev, h)
		if got := r.d.State(deskP).Window; got.IdleDeadline != w.IdleDeadline || got.Effects != 0 {
			t.Fatalf("a recheck moved the window: %+v", got)
		}
		// Only a start can be rechecked.
		wantErr(t, r.d.RecheckStart(stop), ErrBadRequest)
		wantErr(t, r.d.RecheckStart(Admission{}), ErrBadRequest)
		// A failed recheck is not a counted refusal: six of them leave the
		// window open.
		r.d.LaunchChanged("a", "L2")
		ev, h = r.mark()
		for range 6 {
			if got := reasonOf(t, r.d.RecheckStart(adm)); got != RecheckLaunchChanged {
				t.Fatalf("recheck: %q", got)
			}
		}
		r.noneSince(ev, h)
		if st := r.d.State(deskP); st.Window == nil || st.Window.Epoch != w.Epoch {
			t.Fatalf("the window closed: %+v", st)
		}
	})
}
