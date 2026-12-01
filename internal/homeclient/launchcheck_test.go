package homeclient

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"ataniq/internal/assignment"
	"ataniq/internal/assignment/launchrec"
	"ataniq/internal/homegate"
)

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for i := 0; i < 400; i++ {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

// idOf is the launch a line binds.
func idOf(t *testing.T, line []byte) assignment.LaunchID {
	t.Helper()
	r, err := launchrec.Decode(line)
	if err != nil {
		t.Fatal(err)
	}
	return r.LaunchID()
}

// homeWorld is a fake home whose log holds one lead launch for each project,
// and a registry that holds the first n of them (outcome launched).
func homeWorld(t *testing.T, n int, projects ...string) (*rig, *fakeHome, [][]byte) {
	t.Helper()
	r := newRig(t)
	h := r.attachHome()
	lines := h.grow(projects...)
	r.reg.add(lines[:n]...)
	for i := 0; i < n; i++ {
		r.reg.setOutcome(i, "launched")
	}
	return r, h, lines
}

var bg = context.Background()

func init() {
	hc("PinIncompleteServesRefusesStart", func(t *testing.T) {
		r := newRig(t)
		r.cfg.Gate.Home.LogID = ""
		r.reg.hdr.LaunchLogID = ""
		c := r.start()
		if err := c.ServeCheck(bg); err != nil {
			t.Fatalf("ServeCheck: %v", err)
		}
		wantReason(t, c.LaunchCheck(bg), ErrPinIncomplete)
		wantReason(t, c.StartAllowed(leadKey("alpha")), ErrPinIncomplete)
		if v := c.View(); !v.Stale || v.Reason != ReasonPinIncomplete {
			t.Fatalf("view: %+v", v)
		}
		if n := r.dialCount(); n != 0 {
			t.Fatalf("dialed %d times", n)
		}
		// With a launch in the registry the serve check cannot verify it
		// against an empty log id.
		r2 := newRig(t)
		r2.cfg.Gate.Home.LogID = ""
		r2.reg.hdr.LaunchLogID = ""
		r2.reg.add(goodChain(t)...)
		if err := r2.start().ServeCheck(bg); !errors.Is(err, ErrServeCheck) {
			t.Fatalf("ServeCheck over a launch with no pinned log: %v", err)
		}
	})

	hc("UnreadableRegistryRefusesStartsOnly", func(t *testing.T) {
		r, _, lines := homeWorld(t, 1, "alpha")
		c := r.serve()
		if err := c.LaunchCheck(bg); err != nil {
			t.Fatal(err)
		}
		if err := c.StartAllowed(leadKey("beta")); err != nil {
			t.Fatal(err)
		}
		r.reg.errLaunches = errors.New("disk gone")
		wantReason(t, c.StartAllowed(leadKey("beta")), ErrServeCheck)
		// A stop still has the verified records it held.
		if _, err := c.StopRecord(leadKey("alpha"), leadRole("alpha"), idOf(t, lines[0])); err != nil {
			t.Fatalf("StopRecord: %v", err)
		}
		if v := c.View(); len(v.Launches) != 1 {
			t.Fatalf("view: %+v", v.Launches)
		}
	})

	hc("StartAllowedBeforeServeCheck", func(t *testing.T) {
		r := newRig(t)
		c := r.start()
		wantReason(t, c.StartAllowed(leadKey("alpha")), ErrServeCheck)
		wantReason(t, c.LaunchCheck(bg), ErrServeCheck)
		if n := r.dialCount(); n != 0 {
			t.Fatalf("dialed %d times", n)
		}
	})

	hc("CatchUpBeforeAdmit", func(t *testing.T) {
		r, h, lines := homeWorld(t, 1, "alpha", "beta")
		c := r.serve()
		wantReason(t, c.StartAllowed(leadKey("beta")), ErrRegistryBehind)
		if err := c.LaunchCheck(bg); err != nil {
			t.Fatalf("LaunchCheck: %v", err)
		}
		if h.count("lookup") != 1 || h.count("bind") != 0 {
			t.Fatalf("the home saw %v", h.callList())
		}
		got := r.reg.lines()
		if len(got) != 2 || !bytes.Equal(got[1], lines[1]) {
			t.Fatalf("the registry holds %d launches, or the line differs", len(got))
		}
		if o, why := r.reg.outcomeAt(1); o != "abandoned" || why != "never-sent" {
			t.Fatalf("outcome %q %q", o, why)
		}
		if len(r.reg.inhibitions()) != 0 || len(r.notices.all()) != 0 {
			t.Fatalf("inhibitions %v, notices %v", r.reg.inhibitions(), r.notices.all())
		}
		if err := c.StartAllowed(leadKey("beta")); err != nil {
			t.Fatalf("StartAllowed after the catch-up: %v", err)
		}
		// A following bind sends the registry's new last sequence and the
		// abandoned outcome of the caught-up launch.
		if _, err := c.Bind(bg, bindReq("beta", "after")); err != nil {
			t.Fatalf("Bind: %v", err)
		}
		binds := h.bodies()
		last := binds[len(binds)-1]
		var sup launchrec.Supersedes
		if err := json.Unmarshal(last.Supersedes, &sup); err != nil || last.RegistryLaunchSeq != 2 ||
			sup.Outcome != "abandoned" || sup.RoleEpoch != 1 || sup.LaunchIntent != idOf(t, lines[1]).Intent {
			t.Fatalf("body: supersedes %s, registry_launch_seq %d", last.Supersedes, last.RegistryLaunchSeq)
		}
	})

	hc("CatchUpUnitPresentRecordedAndInhibited", func(t *testing.T) {
		variants := map[string]func(r *rig, line []byte){
			"holder unit present": func(r *rig, line []byte) {
				v, _ := launchrec.VerifyForStop(line, launchrecExpect(r))
				r.units.present[v.HolderUnit] = true
			},
			"workload unit present": func(r *rig, line []byte) {
				v, _ := launchrec.VerifyForStop(line, launchrecExpect(r))
				r.units.present[v.WorkloadUnit] = true
			},
			"name consumed": func(r *rig, line []byte) {
				v, _ := launchrec.VerifyForStop(line, launchrecExpect(r))
				r.consumed.used[v.HolderUnit] = true
			},
			"no launcher record": func(r *rig, line []byte) { r.cfg.Consumed = nil },
			"inspector failed":   func(r *rig, line []byte) { r.units.err = errors.New("no answer") },
			"consumed failed":    func(r *rig, line []byte) { r.consumed.err = errors.New("no answer") },
		}
		for name, setup := range variants {
			t.Run(name, func(t *testing.T) {
				r, _, lines := homeWorld(t, 1, "alpha", "beta")
				setup(r, lines[1])
				c := r.serve()
				if err := c.LaunchCheck(bg); err != nil {
					t.Fatalf("LaunchCheck: %v", err)
				}
				if got := r.reg.lines(); len(got) != 2 || !bytes.Equal(got[1], lines[1]) {
					t.Fatal("the launch-begin was not written")
				}
				if o, _ := r.reg.outcomeAt(1); o != "" {
					t.Fatalf("an outcome %q was written", o)
				}
				inh := r.reg.inhibitions()
				id := idOf(t, lines[1])
				if len(inh) != 1 || inh[0].Key != leadKey("beta") || inh[0].Reason != InhibitUnitWithoutRecord ||
					inh[0].Launch == nil || *inh[0].Launch != id {
					t.Fatalf("inhibitions: %+v", inh)
				}
				n := r.notices.kind(DispositionUnitWithoutRecord)
				if len(n) != 1 || n[0].Key == nil || *n[0].Key != leadKey("beta") {
					t.Fatalf("notices: %+v", r.notices.all())
				}
				if len(n[0].Detail) > MaxDetail || strings.Contains(n[0].Detail, string(lines[1][:40])) {
					t.Fatalf("detail: %q", n[0].Detail)
				}
				e := wantReason(t, c.StartAllowed(leadKey("beta")), ErrInhibited)
				if !strings.Contains(e.Detail, InhibitUnitWithoutRecord) {
					t.Fatalf("detail %q lacks the reason", e.Detail)
				}
				if err := c.StartAllowed(leadKey("gamma")); err != nil {
					t.Fatalf("another key: %v", err)
				}
				if _, err := c.StopRecord(leadKey("beta"), leadRole("beta"), id); err != nil {
					t.Fatalf("StopRecord of the caught-up launch: %v", err)
				}

				// A new client over the same registry still refuses that key.
				c2, err := New(r.cfg)
				if err != nil {
					t.Fatal(err)
				}
				defer c2.Close()
				if err := c2.ServeCheck(bg); err != nil {
					t.Fatal(err)
				}
				if err := c2.LaunchCheck(bg); err != nil {
					t.Fatalf("second LaunchCheck: %v", err)
				}
				wantReason(t, c2.StartAllowed(leadKey("beta")), ErrInhibited)
				if err := c2.StartAllowed(leadKey("gamma")); err != nil {
					t.Fatalf("another key, second client: %v", err)
				}
			})
		}
	})

	hc("RegistryTwoBehindInhibits", func(t *testing.T) {
		r, h, lines := homeWorld(t, 1, "alpha", "beta", "gamma")
		// A fourth record: beta's relaunch, superseding its first.
		again := h.issue(recSpec{Key: leadKey("beta"), Supersedes: h.supersedes(leadKey("beta"), leadRole("beta"), "failed")})
		h.keepLocked(again)
		c := r.serve()
		if err := c.LaunchCheck(bg); err != nil {
			t.Fatalf("LaunchCheck: %v", err)
		}
		got := r.reg.lines()
		if len(got) != 4 || !bytes.Equal(got[1], lines[1]) || !bytes.Equal(got[2], lines[2]) || !bytes.Equal(got[3], again) {
			t.Fatalf("the registry holds %d launches, in the wrong order or with other lines", len(got))
		}
		begins := 0
		for _, op := range r.reg.opLog() {
			if strings.HasPrefix(op, "begin:") {
				begins++
			}
		}
		if begins != 3 {
			t.Fatalf("ops %v", r.reg.opLog())
		}
		byKey := map[assignment.Key]string{}
		for _, in := range r.reg.inhibitions() {
			if in.Reason == InhibitRegistryBehind {
				byKey[in.Key] = in.Reason
			}
		}
		if len(byKey) != 2 || byKey[leadKey("beta")] == "" || byKey[leadKey("gamma")] == "" {
			t.Fatalf("inhibitions: %+v", r.reg.inhibitions())
		}
		if n := r.notices.kind(DispositionRegistryBehind); len(n) != 1 {
			t.Fatalf("notices: %+v", r.notices.all())
		}
		wantReason(t, c.StartAllowed(leadKey("beta")), ErrInhibited)
		wantReason(t, c.StartAllowed(leadKey("gamma")), ErrInhibited)
		for _, k := range []string{"alpha", "delta"} {
			if err := c.StartAllowed(leadKey(k)); err != nil {
				t.Fatalf("a key that is not behind (%s): %v", k, err)
			}
		}
		if h.count("bind") != 0 || h.headSeq() != 4 {
			t.Fatalf("the home saw %v", h.callList())
		}

		// RegistryBehindStopStillWorks: with the home gone, the stop records
		// of every caught-up launch resolve and nothing is dialed.
		dials, conns := r.dialCount(), r.home.connCount()
		r.setDialErr(errors.New("home is down"))
		for i, line := range append(append([][]byte{}, lines...), again) {
			rec, _ := launchrec.Decode(line)
			v, err := c.StopRecord(rec.Key, rec.Role, rec.LaunchID())
			if err != nil || !bytes.Equal(v.Line, line) {
				t.Fatalf("StopRecord of launch %d: %v", i+1, err)
			}
		}
		if r.dialCount() != dials || r.home.connCount() != conns {
			t.Fatal("a stop dialed")
		}
	})

	hc("RegistryBehindStopStillWorks", func(t *testing.T) {
		r, h, lines := homeWorld(t, 1, "alpha", "beta", "gamma")
		c := r.serve()
		if err := c.LaunchCheck(bg); err != nil {
			t.Fatal(err)
		}
		conns := r.home.connCount()
		r.setDialErr(errors.New("home is down"))
		for i, line := range lines {
			rec, _ := launchrec.Decode(line)
			if _, err := c.StopRecord(rec.Key, rec.Role, rec.LaunchID()); err != nil {
				t.Fatalf("StopRecord of launch %d: %v", i+1, err)
			}
		}
		if r.home.connCount() != conns || h.count("ready") != conns {
			t.Fatal("a stop opened a connection")
		}
	})

	aheadWorld := func(t *testing.T, fork bool) (*rig, *fakeHome, [][]byte) {
		r := newRig(t)
		h := r.attachHome()
		lines := h.grow("alpha", "beta")
		if fork {
			// The registry's second launch is another record at sequence 2.
			alt := chain(t, tHomeKey, 2, launchrec.ChainHash(lines[0]), recSpec{Key: leadKey("gamma")})
			r.reg.add(lines[0], alt[0])
			return r, h, append([][]byte{lines[0]}, alt[0])
		}
		third := chain(t, tHomeKey, 3, launchrec.ChainHash(lines[1]), recSpec{Key: leadKey("gamma")})
		r.reg.add(lines[0], lines[1], third[0])
		return r, h, append(lines, third[0])
	}

	hc("RegistryAheadRefused", func(t *testing.T) {
		for _, fork := range []bool{false, true} {
			r, h, _ := aheadWorld(t, fork)
			c := r.serve()
			before := r.reg.count()
			e := wantReason(t, c.LaunchCheck(bg), ErrRegistryAhead)
			if r.reg.count() != before || len(r.reg.opLog()) != 0 || len(r.reg.inhibitions()) != 0 {
				t.Fatalf("fork=%v: something was written: %v", fork, r.reg.opLog())
			}
			notes := r.notices.kind(DispositionRegistryAhead)
			if len(notes) != 1 {
				t.Fatalf("fork=%v: notices %+v", fork, r.notices.all())
			}
			want := []string{"2"}
			if !fork {
				want = []string{"3", "2"}
			}
			for _, w := range want {
				if !strings.Contains(notes[0].Detail, w) || !strings.Contains(e.Detail, w) {
					t.Fatalf("fork=%v: the notice %q does not name %s", fork, notes[0].Detail, w)
				}
			}
			wantReason(t, c.StartAllowed(leadKey("delta")), ErrRegistryAhead)
			if h.count("bind") != 0 {
				t.Fatal("a bind-launch was sent")
			}
			// A second attempt in the same state raises no second notice.
			wantReason(t, c.LaunchCheck(bg), ErrRegistryAhead)
			if n := r.notices.kind(DispositionRegistryAhead); len(n) != 1 {
				t.Fatalf("fork=%v: %d notices after a second check", fork, len(n))
			}
		}
	})

	hc("RegistryAheadServesStopRefusesStart", func(t *testing.T) {
		r, _, lines := aheadWorld(t, false)
		c := r.serve()
		wantReason(t, c.LaunchCheck(bg), ErrRegistryAhead)
		if !c.Serving() {
			t.Fatal("not serving")
		}
		rec, _ := launchrec.Decode(lines[2])
		if _, err := c.StopRecord(rec.Key, rec.Role, rec.LaunchID()); err != nil {
			t.Fatalf("StopRecord of the record above the head: %v", err)
		}
		if v := c.View(); len(v.Launches) != 3 || v.Launches[2].Key != leadKey("gamma") {
			t.Fatalf("view: %+v", v.Launches)
		}
		for _, p := range []string{"alpha", "beta", "gamma", "delta"} {
			wantReason(t, c.StartAllowed(leadKey(p)), ErrRegistryAhead)
		}
	})

	hc("HomeDownServesStopAndView", func(t *testing.T) {
		r := newRig(t)
		lines := goodChain(t)
		r.reg.add(lines...)
		r.setDialErr(errors.New("the socket is gone"))
		c := r.serve()
		for _, line := range lines {
			rec, _ := launchrec.Decode(line)
			if _, err := c.StopRecord(rec.Key, rec.Role, rec.LaunchID()); err != nil {
				t.Fatal(err)
			}
		}
		if n := r.dialCount(); n != 0 {
			t.Fatalf("the serve check and the stops dialed %d times", n)
		}
		wantReason(t, c.LaunchCheck(bg), ErrUnreachable)
		dials := r.dialCount()
		v := c.View()
		if len(v.Launches) != 3 || !v.Stale || v.Reason != ReasonUnreachable || v.Snapshot != nil {
			t.Fatalf("view: %+v", v)
		}
		wantReason(t, c.StartAllowed(leadKey("alpha")), ErrUnreachable)
		if r.dialCount() != dials {
			t.Fatal("the view or the start gate dialed")
		}
	})

	hc("StaleViewServesStop", func(t *testing.T) {
		r, h, lines := homeWorld(t, 1, "alpha", "beta")
		c := r.serve()
		F := uint64(DefaultFreshFor)
		h.sentAge = F + 1
		e := wantReason(t, c.LaunchCheck(bg), ErrWitnessStale)
		if !e.Retry {
			t.Fatal("a stale view is retried")
		}
		if got := r.reg.lines(); len(got) != 2 || !bytes.Equal(got[1], lines[1]) {
			t.Fatal("the catch-up did not run under a stale view")
		}
		wantReason(t, c.StartAllowed(leadKey("beta")), ErrWitnessStale)
		if _, err := c.StopRecord(leadKey("beta"), leadRole("beta"), idOf(t, lines[1])); err != nil {
			t.Fatal(err)
		}
		if v := c.View(); !v.Stale || v.Reason != ReasonWitnessStale || v.Snapshot == nil {
			t.Fatalf("view: stale %v reason %q snapshot %v", v.Stale, v.Reason, v.Snapshot)
		}

		// At exactly F the start is allowed.
		h.sentAge = F
		if err := c.Refresh(bg); err != nil {
			t.Fatalf("Refresh at F: %v", err)
		}
		if err := c.StartAllowed(leadKey("beta")); err != nil {
			t.Fatalf("StartAllowed at F: %v", err)
		}
		// The clock then ages the same view past F: no new snapshot is needed.
		r.clock.advance(1)
		wantReason(t, c.StartAllowed(leadKey("beta")), ErrWitnessStale)
		// A view sent in the future is stale too.
		h.sentAge, h.sentAhead = 0, 5
		wantReason(t, c.Refresh(bg), ErrWitnessStale)
	})

	hc("OutcomeOnlyRollbackRecovered", func(t *testing.T) {
		r := newRig(t)
		h := r.attachHome()
		first := h.grow("alpha")[0]
		second := h.issue(recSpec{Key: leadKey("alpha"), Supersedes: h.supersedes(leadKey("alpha"), leadRole("alpha"), "failed")})
		h.keepLocked(second)
		r.reg.add(first) // launch N is pending: the registry lost its outcome
		c := r.serve()
		if err := c.LaunchCheck(bg); err != nil {
			t.Fatalf("LaunchCheck: %v", err)
		}
		if o, why := r.reg.outcomeAt(0); o != "failed" || why != "" {
			t.Fatalf("outcome of N: %q %q", o, why)
		}
		// N's outcome comes first: the registry refuses N+1 while N is pending.
		if ops := r.reg.opLog(); len(ops) < 2 || ops[0] != "outcome:1:failed:recovered" || ops[1] != "begin:2" {
			t.Fatalf("ops %v", ops)
		}
		n := r.notices.kind(DispositionOutcomeRecovered)
		if len(n) != 1 || n[0].Key == nil || n[0].Launch == nil || *n[0].Launch != idOf(t, first) {
			t.Fatalf("notices: %+v", r.notices.all())
		}
		if got := r.reg.lines(); len(got) != 2 || !bytes.Equal(got[1], second) {
			t.Fatal("N+1 was not caught up")
		}
		if err := c.StartAllowed(leadKey("beta")); err != nil {
			t.Fatal(err)
		}
	})

	// The reviewer's probe: a catch-up whose writes fail part way must not lose
	// the evidence of the records it did write (C9 and C7).
	hc("CatchUpPartialWriteKeepsEvidence", func(t *testing.T) {
		opsLike := func(ops []string, prefix string) []string {
			var out []string
			for _, o := range ops {
				if strings.HasPrefix(o, prefix) {
					out = append(out, o)
				}
			}
			return out
		}
		t.Run("registry two behind, the third launch-begin fails", func(t *testing.T) {
			r, _, lines := homeWorld(t, 1, "alpha", "beta", "gamma", "delta")
			r.reg.mu.Lock()
			r.reg.failBeginFrom = 4
			r.reg.mu.Unlock()
			c := r.serve()
			wantReason(t, c.LaunchCheck(bg), ErrRegistryWrite)
			ops := r.reg.opLog()
			want := []string{"inhibit:beta:registry-behind", "inhibit:gamma:registry-behind", "inhibit:delta:registry-behind",
				"begin:2", "begin:3"}
			if strings.Join(ops, " ") != strings.Join(want, " ") {
				t.Fatalf("ops %v, want %v", ops, want)
			}
			if n := r.notices.kind(DispositionRegistryBehind); len(n) != 1 {
				t.Fatalf("notices: %+v", r.notices.all())
			}
			for _, k := range []string{"beta", "gamma", "delta"} {
				wantReason(t, c.StartAllowed(leadKey(k)), ErrRegistryWrite)
			}

			// The retry sees a gap of one; the records already written are
			// judged again, and the keys stay inhibited.
			r.reg.mu.Lock()
			r.reg.failBeginFrom = 0
			r.reg.mu.Unlock()
			if err := c.LaunchCheck(bg); err != nil {
				t.Fatalf("second LaunchCheck: %v", err)
			}
			ops = r.reg.opLog()[len(want):]
			if begins := opsLike(ops, "begin:"); len(begins) != 1 || begins[0] != "begin:4" {
				t.Fatalf("ops of the retry %v", ops)
			}
			for _, seq := range []string{"2", "3", "4"} {
				if !containsOp(ops, "outcome:"+seq+":abandoned:never-sent") {
					t.Fatalf("launch %s was not judged: ops of the retry %v", seq, ops)
				}
			}
			for i, line := range lines[1:3] {
				v, _ := launchrec.VerifyForStop(line, launchrecExpect(r))
				asked := 0
				for _, name := range r.units.calls {
					if name == v.HolderUnit {
						asked++
					}
				}
				if asked != 2 {
					t.Fatalf("launch %d: the inspector was asked %d times, want once per attempt", i+2, asked)
				}
			}
			for _, k := range []string{"beta", "gamma", "delta"} {
				wantReason(t, c.StartAllowed(leadKey(k)), ErrInhibited)
			}
			for _, k := range []string{"alpha", "epsilon"} {
				if err := c.StartAllowed(leadKey(k)); err != nil {
					t.Fatalf("%s: %v", k, err)
				}
			}
			if n := r.notices.kind(DispositionRegistryBehind); len(n) != 1 {
				t.Fatalf("notices: %+v", r.notices.all())
			}
		})
		t.Run("unit present, the inhibition fails", func(t *testing.T) {
			r, _, lines := homeWorld(t, 1, "alpha", "beta")
			v, _ := launchrec.VerifyForStop(lines[1], launchrecExpect(r))
			r.units.present[v.HolderUnit] = true
			r.reg.errInhibit = errors.New("disk full")
			c := r.serve()
			wantReason(t, c.LaunchCheck(bg), ErrRegistryWrite)
			if ops := r.reg.opLog(); len(ops) != 0 {
				t.Fatalf("a launch-begin was written before its evidence: %v", ops)
			}
			r.reg.errInhibit = nil
			if err := c.LaunchCheck(bg); err != nil {
				t.Fatal(err)
			}
			if ops := r.reg.opLog(); strings.Join(ops, " ") != "inhibit:beta:unit-without-record begin:2" {
				t.Fatalf("ops %v", ops)
			}
			wantReason(t, c.StartAllowed(leadKey("beta")), ErrInhibited)
		})
		t.Run("unit present, the launch-begin fails", func(t *testing.T) {
			r, _, lines := homeWorld(t, 1, "alpha", "beta")
			v, _ := launchrec.VerifyForStop(lines[1], launchrecExpect(r))
			r.units.present[v.HolderUnit] = true
			r.reg.errBegin = errors.New("disk full")
			c := r.serve()
			wantReason(t, c.LaunchCheck(bg), ErrRegistryWrite)
			r.reg.errBegin = nil
			if err := c.LaunchCheck(bg); err != nil {
				t.Fatal(err)
			}
			if ops := r.reg.opLog(); strings.Join(ops, " ") != "inhibit:beta:unit-without-record begin:2" {
				t.Fatalf("ops %v", ops)
			}
			if o, _ := r.reg.outcomeAt(1); o != "" {
				t.Fatalf("outcome %q", o)
			}
			if n := r.notices.kind(DispositionUnitWithoutRecord); len(n) != 1 {
				t.Fatalf("notices: %+v", r.notices.all())
			}
			wantReason(t, c.StartAllowed(leadKey("beta")), ErrInhibited)
		})
		t.Run("the abandoned outcome fails, then the unit appears", func(t *testing.T) {
			r, _, lines := homeWorld(t, 1, "alpha", "beta")
			r.reg.errOutcome = errors.New("disk full")
			c := r.serve()
			wantReason(t, c.LaunchCheck(bg), ErrRegistryWrite)
			wantReason(t, c.StartAllowed(leadKey("beta")), ErrRegistryWrite)
			r.reg.errOutcome = nil
			v, _ := launchrec.VerifyForStop(lines[1], launchrecExpect(r))
			r.units.present[v.WorkloadUnit] = true
			if err := c.LaunchCheck(bg); err != nil {
				t.Fatal(err)
			}
			if ops := r.reg.opLog(); strings.Join(ops, " ") != "begin:2 inhibit:beta:unit-without-record" {
				t.Fatalf("ops %v", ops)
			}
			wantReason(t, c.StartAllowed(leadKey("beta")), ErrInhibited)
		})
		t.Run("the abandoned outcome fails, then is written", func(t *testing.T) {
			r, _, _ := homeWorld(t, 1, "alpha", "beta")
			r.reg.errOutcome = errors.New("disk full")
			c := r.serve()
			wantReason(t, c.LaunchCheck(bg), ErrRegistryWrite)
			r.reg.errOutcome = nil
			if err := c.LaunchCheck(bg); err != nil {
				t.Fatal(err)
			}
			if o, why := r.reg.outcomeAt(1); o != "abandoned" || why != "never-sent" {
				t.Fatalf("outcome %q %q", o, why)
			}
			if err := c.StartAllowed(leadKey("beta")); err != nil {
				t.Fatal(err)
			}
		})
	})

	// The reviewer's probe: a registry line that fails verification after the
	// serve check passed stops serving; it does not hide behind the verified
	// prefix.
	hc("RegistryFailsVerificationAfterServe", func(t *testing.T) {
		r, h, lines := homeWorld(t, 2, "alpha", "beta")
		c := r.serve()
		if err := c.LaunchCheck(bg); err != nil {
			t.Fatal(err)
		}
		if err := c.StartAllowed(leadKey("gamma")); err != nil {
			t.Fatal(err)
		}
		bad := seal(t, tOtherKey, recSpec{Key: leadKey("gamma"), Seq: 3, Prev: launchrec.ChainHash(lines[1])}.build())
		r.reg.add(bad)
		e := wantReason(t, c.StartAllowed(leadKey("gamma")), ErrServeCheck)
		if !strings.Contains(e.Detail, "launch 3") {
			t.Fatalf("detail %q", e.Detail)
		}
		if c.Serving() {
			t.Fatal("still serving")
		}
		lookups := h.count("lookup")
		wantReason(t, c.Refresh(bg), ErrServeCheck)
		wantReason(t, c.LaunchCheck(bg), ErrServeCheck)
		wantReason(t, c.StartAllowed(leadKey("delta")), ErrServeCheck)
		if h.count("lookup") != lookups || len(r.reg.opLog()) != 0 {
			t.Fatal("a catch-up ran over a registry that does not verify")
		}
		if _, err := c.StopRecord(leadKey("beta"), leadRole("beta"), idOf(t, lines[1])); err != nil {
			t.Fatalf("StopRecord: %v", err)
		}
		if v := c.View(); len(v.Launches) != 2 || !v.Stale || v.Reason != ReasonServeCheck {
			t.Fatalf("view: %d launches, stale %v, reason %q", len(v.Launches), v.Stale, v.Reason)
		}
	})

	hc("WrongHomeUIDRefused", func(t *testing.T) {
		for name, tune := range map[string]func(*rig){
			"another user":      func(r *rig) { r.peers.Cred.UID = tHomeUID + 1 },
			"the daemon's user": func(r *rig) { r.peers.Cred.UID = tDaemonUID },
			"unreadable peer":   func(r *rig) { r.peers.Err = errors.New("no credentials") },
		} {
			r := newRig(t)
			h := r.attachHome()
			tune(r)
			c := r.serve()
			wantReason(t, c.LaunchCheck(bg), ErrUnauthenticated)
			if r.dialCount() != 1 {
				t.Fatalf("%s: dialed %d times", name, r.dialCount())
			}
			time.Sleep(20 * time.Millisecond) // let the home's end see the close
			if n := r.home.received(); n != 0 || h.count("ready") != 0 {
				t.Fatalf("%s: the home received %d bytes", name, n)
			}
			wantReason(t, c.StartAllowed(leadKey("alpha")), ErrUnauthenticated)
		}
	})

	hc("ActivationMismatchRefusesStart", func(t *testing.T) {
		cases := []struct {
			name  string
			setup func(*rig, *fakeHome)
			want  error
		}{
			{"the home has none", func(r *rig, h *fakeHome) { h.activation = homegate.Activation{} }, ErrActivationOff},
			{"the daemon has none", func(r *rig, h *fakeHome) { r.cfg.Activation = LocalActivation{State: ActivationAbsent} }, ErrActivationOff},
			{"the zero local state", func(r *rig, h *fakeHome) { r.cfg.Activation = LocalActivation{} }, ErrActivationOff},
			{"the daemon's does not verify", func(r *rig, h *fakeHome) {
				r.cfg.Activation = LocalActivation{State: ActivationInvalid, Digest: hex64("44556677")}
			}, ErrActivationInvalid},
			{"the digests differ", func(r *rig, h *fakeHome) {
				r.cfg.Activation = LocalActivation{State: ActivationValid, Digest: hex64("99999999")}
			}, ErrActivationMiss},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				r, h, lines := homeWorld(t, 1, "alpha", "beta")
				tc.setup(r, h)
				c := r.serve()
				wantReason(t, c.LaunchCheck(bg), tc.want)
				wantReason(t, c.StartAllowed(leadKey("beta")), tc.want)
				if got := r.reg.lines(); len(got) != 2 {
					t.Fatal("the catch-up did not run")
				}
				if _, err := c.StopRecord(leadKey("beta"), leadRole("beta"), idOf(t, lines[1])); err != nil {
					t.Fatal(err)
				}
				// The daemon's own reading may change; the next call sees it.
				c.SetActivation(LocalActivation{State: ActivationValid, Digest: hex64("44556677")})
				if tc.want == ErrActivationOff && !h.activation.Present {
					wantReason(t, c.StartAllowed(leadKey("beta")), ErrActivationOff)
				} else if err := c.StartAllowed(leadKey("beta")); err != nil {
					t.Fatalf("after SetActivation: %v", err)
				}
			})
		}
	})

	hc("WitnessVerifiedThroughPort", func(t *testing.T) {
		t.Run("bound to the nonce", func(t *testing.T) {
			r, h, _ := homeWorld(t, 1, "alpha")
			c := r.serve()
			if err := c.LaunchCheck(bg); err != nil {
				t.Fatal(err)
			}
			calls := r.witness.callList()
			if len(calls) != 1 || calls[0].challenge == nil || !calls[0].view.NonceBound {
				t.Fatalf("calls: %+v", calls)
			}
			nonces, challenges := h.noncesSeen(), h.challengesMade()
			if len(nonces) != 1 || len(nonces[0]) != 64 || len(challenges) != 1 || *calls[0].challenge != challenges[0] {
				t.Fatal("the challenge is not the connection's challenge of the nonce sent")
			}
			if err := c.Refresh(bg); err != nil {
				t.Fatal(err)
			}
			if nonces := h.noncesSeen(); nonces[0] == nonces[1] {
				t.Fatal("the nonce was reused")
			}
		})
		t.Run("a verifier error", func(t *testing.T) {
			r, _, _ := homeWorld(t, 1, "alpha")
			r.witness.err = errors.New("receipt does not verify")
			c := r.serve()
			e := wantReason(t, c.LaunchCheck(bg), ErrWitnessStale)
			if !strings.Contains(e.Detail, r.cfg.WitnessKeyID) {
				t.Fatalf("detail %q", e.Detail)
			}
			wantReason(t, c.StartAllowed(leadKey("alpha")), ErrWitnessStale)
		})
		t.Run("another session than ready's", func(t *testing.T) {
			r, _, _ := homeWorld(t, 1, "alpha")
			other := WitnessSession{SessionKeyID: sessionID(9), Fence: 7}
			r.witness.override = &other
			wantReason(t, r.serve().LaunchCheck(bg), ErrWitnessStale)
			r2, _, _ := homeWorld(t, 1, "alpha")
			other = WitnessSession{SessionKeyID: sessionID(1), Fence: 99}
			r2.witness.override = &other
			wantReason(t, r2.serve().LaunchCheck(bg), ErrWitnessStale)
		})
		t.Run("not bound: the age alone decides", func(t *testing.T) {
			r, h, _ := homeWorld(t, 1, "alpha")
			h.unbound = true
			c := r.serve()
			if err := c.LaunchCheck(bg); err != nil {
				t.Fatal(err)
			}
			calls := r.witness.callList()
			if len(calls) != 1 || calls[0].challenge != nil || calls[0].view.NonceBound {
				t.Fatalf("calls: %+v", calls)
			}
			h.sentAge = uint64(DefaultFreshFor) + 1
			wantReason(t, c.Refresh(bg), ErrWitnessStale)
		})
		t.Run("another boot", func(t *testing.T) {
			r, h, _ := homeWorld(t, 1, "alpha")
			h.bootID = tOtherBoot
			wantReason(t, r.serve().LaunchCheck(bg), ErrWitnessStale)
		})
		t.Run("no verifier", func(t *testing.T) {
			r, _, _ := homeWorld(t, 1, "alpha")
			r.cfg.Witness = nil
			wantReason(t, r.serve().LaunchCheck(bg), ErrWitnessStale)
		})
	})

	hc("HomeRestartSendsAdmitted", func(t *testing.T) {
		r, h, lines := homeWorld(t, 1, "alpha")
		c := r.serve()
		if err := c.LaunchCheck(bg); err != nil {
			t.Fatal(err)
		}
		s1, ok := c.Session()
		if !ok || s1 != (WitnessSession{SessionKeyID: sessionID(1), Fence: 7}) {
			t.Fatalf("session %+v %v", s1, ok)
		}
		h.restart()
		r.home.endConns()
		waitFor(t, "the connection to end", func() bool { _, ok := c.Session(); return !ok })
		wantReason(t, c.StartAllowed(leadKey("beta")), ErrUnreachable)
		before := r.reg.opLog()
		if err := c.LaunchCheck(bg); err != nil {
			t.Fatalf("LaunchCheck after the restart: %v", err)
		}
		if h.count("bind") != 0 || len(r.reg.opLog()) != len(before) || r.reg.count() != 1 {
			t.Fatal("a bind-launch was sent or the registry changed")
		}
		s2, ok := c.Session()
		if !ok || s2 != (WitnessSession{SessionKeyID: sessionID(2), Fence: 8}) {
			t.Fatalf("session %+v %v", s2, ok)
		}
		if _, err := c.StopRecord(leadKey("alpha"), leadRole("alpha"), idOf(t, lines[0])); err != nil {
			t.Fatal(err)
		}
		if err := c.StartAllowed(leadKey("beta")); err != nil {
			t.Fatal(err)
		}
	})

	hc("ConnectionEndFailsTheCheckAgain", func(t *testing.T) {
		r, _, _ := homeWorld(t, 1, "alpha")
		c := r.serve()
		if err := c.LaunchCheck(bg); err != nil {
			t.Fatal(err)
		}
		if err := c.StartAllowed(leadKey("beta")); err != nil {
			t.Fatal(err)
		}
		r.home.endConns()
		waitFor(t, "the connection to end", func() bool { return c.StartAllowed(leadKey("beta")) != nil })
		wantReason(t, c.StartAllowed(leadKey("beta")), ErrUnreachable)
		wantReason(t, c.Refresh(bg), ErrUnreachable)
		if err := c.LaunchCheck(bg); err != nil {
			t.Fatal(err)
		}
		if err := c.StartAllowed(leadKey("beta")); err != nil {
			t.Fatal(err)
		}
		c.Close()
		wantReason(t, c.LaunchCheck(bg), ErrUnreachable)
	})

	hc("CatchUpFailsClosed", func(t *testing.T) {
		t.Run("a record that does not chain from the registry", func(t *testing.T) {
			r := newRig(t)
			h := r.attachHome()
			h.grow("alpha", "beta")
			// The registry's one launch is not the home's at sequence 1.
			alt := chain(t, tHomeKey, 1, hex64("12121212"), recSpec{Key: leadKey("gamma")})
			r.reg.add(alt[0])
			c := r.serve()
			wantReason(t, c.LaunchCheck(bg), ErrRegistryAhead)
			if len(r.reg.opLog()) != 0 {
				t.Fatalf("written: %v", r.reg.opLog())
			}
			wantReason(t, c.StartAllowed(leadKey("delta")), ErrRegistryAhead)
		})
		t.Run("a head hash that is not the chain's", func(t *testing.T) {
			r, h, _ := homeWorld(t, 1, "alpha", "beta")
			h.head = &homegate.LaunchHead{Sequence: 2, ChainHash: hex64("abababab")}
			c := r.serve()
			wantReason(t, c.LaunchCheck(bg), ErrRegistryAhead)
			if len(r.reg.opLog()) != 0 {
				t.Fatalf("written: %v", r.reg.opLog())
			}
		})
		t.Run("a record that does not verify", func(t *testing.T) {
			r, h, _ := homeWorld(t, 1, "alpha", "beta")
			bad := seal(t, tOtherKey, recSpec{Key: leadKey("beta"), Seq: 2, Prev: hex64("00000000")}.build())
			h.lookupOverride = [][]byte{bad}
			c := r.serve()
			wantReason(t, c.LaunchCheck(bg), ErrRegistryAhead)
			if len(r.reg.opLog()) != 0 {
				t.Fatalf("written: %v", r.reg.opLog())
			}
		})
		t.Run("the registry cannot be written", func(t *testing.T) {
			r, _, _ := homeWorld(t, 1, "alpha", "beta")
			r.reg.errBegin = errors.New("disk full")
			c := r.serve()
			wantReason(t, c.LaunchCheck(bg), ErrRegistryWrite)
			wantReason(t, c.StartAllowed(leadKey("delta")), ErrRegistryWrite)
			if !c.Serving() {
				t.Fatal("a write error stopped serving")
			}
			r.reg.errBegin = nil
			if err := c.LaunchCheck(bg); err != nil {
				t.Fatal(err)
			}
			if err := c.StartAllowed(leadKey("delta")); err != nil {
				t.Fatal(err)
			}
		})
		t.Run("an outcome or an inhibition cannot be written", func(t *testing.T) {
			r, _, _ := homeWorld(t, 1, "alpha", "beta")
			r.reg.errOutcome = errors.New("disk full")
			wantReason(t, r.serve().LaunchCheck(bg), ErrRegistryWrite)
			r2, _, _ := homeWorld(t, 1, "alpha", "beta")
			r2.units.err = errors.New("no answer")
			r2.reg.errInhibit = errors.New("disk full")
			wantReason(t, r2.serve().LaunchCheck(bg), ErrRegistryWrite)
		})
		t.Run("the lookup fails", func(t *testing.T) {
			r, h, _ := homeWorld(t, 1, "alpha", "beta")
			h.failLookup = &homegate.Refusal{Code: homegate.CodeBusy, Retry: true}
			c := r.serve()
			e := wantReason(t, c.LaunchCheck(bg), ErrRefused)
			if e.Code != homegate.CodeBusy || !e.Retry || !errors.Is(e, &homegate.Refusal{Code: homegate.CodeBusy}) {
				t.Fatalf("refusal %+v", e)
			}
			if len(r.reg.opLog()) != 0 {
				t.Fatal("something was written")
			}
			h.failLookup = nil
			if err := c.LaunchCheck(bg); err != nil {
				t.Fatal(err)
			}
		})
		t.Run("more records than a page", func(t *testing.T) {
			r := newRig(t)
			h := r.attachHome()
			var projects []string
			for i := 0; i < 66; i++ {
				projects = append(projects, "p"+itoa(uint64(i)))
			}
			lines := h.grow(projects...)
			r.reg.add(lines[0])
			c := r.serve()
			if err := c.LaunchCheck(bg); err != nil {
				t.Fatal(err)
			}
			if r.reg.count() != 66 || h.count("lookup") < 2 {
				t.Fatalf("registry %d, lookups %d", r.reg.count(), h.count("lookup"))
			}
		})
	})
}

func launchrecExpect(r *rig) launchrec.Expect {
	return launchrec.Expect{HomeKey: pubOf(tHomeKey), LogID: tLogID, Authority: tAuthority, Incarnation: tIncarnation, BootID: tBoot}
}

func containsOp(ops []string, want string) bool {
	for _, o := range ops {
		if o == want {
			return true
		}
	}
	return false
}
