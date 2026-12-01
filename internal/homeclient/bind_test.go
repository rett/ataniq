package homeclient

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"ataniq/internal/assignment"
	"ataniq/internal/assignment/launchrec"
	"ataniq/internal/homegate"
	"ataniq/internal/homegate/frame"
)

func bindReq(project, name string) BindRequest {
	k := leadKey(project)
	dec, _ := json.Marshal(tDecision)
	return BindRequest{RequestID: requestIDOf(name), Key: k, Head: headOf(k), PublicDigest: hex64("1d2c3b4a"),
		Role: leadRole(project), Decision: dec, ProfileDigest: hex64("b0b1b2b3")}
}

// readyRig is a rig whose fake home is empty and whose launch check passed.
func readyRig(t *testing.T) (*rig, *fakeHome, *Client) { return readyRigWith(t, nil) }

// readyRigWith is readyRig with a change to the configuration first.
func readyRigWith(t *testing.T, tune func(*rig)) (*rig, *fakeHome, *Client) {
	t.Helper()
	r := newRig(t)
	h := r.attachHome()
	r.cfg.RetryWaits = []time.Duration{time.Millisecond, time.Millisecond, time.Millisecond}
	if tune != nil {
		tune(r)
	}
	c := r.serve()
	if err := c.LaunchCheck(bg); err != nil {
		t.Fatalf("LaunchCheck: %v", err)
	}
	return r, h, c
}

// caller does what the lifecycle does with a bound record after its recheck:
// it writes the launch-begin and the outcome.
func caller(t *testing.T, r *rig, v launchrec.Verified, outcome string) {
	t.Helper()
	if err := r.reg.BeginLaunchBound(v.Line); err != nil {
		t.Fatal(err)
	}
	if outcome != "" {
		if err := r.reg.RecordOutcome(Outcome{Key: v.Key, Role: v.Role, Launch: v.LaunchID, Outcome: outcome}); err != nil {
			t.Fatal(err)
		}
	}
}

func init() {
	hc("BindReturnsPendingRecord", func(t *testing.T) {
		r, h, c := readyRig(t)
		req := bindReq("alpha", "first")
		v, err := c.Bind(bg, req)
		if err != nil {
			t.Fatalf("Bind: %v", err)
		}
		if v.Sequence != 1 || v.Role != leadRole("alpha") || v.RoleEpoch != 1 || v.HolderUnit == "" || v.RequestID != req.RequestID {
			t.Fatalf("record: %+v", v.Record)
		}
		if r.reg.count() != 0 || len(r.reg.opLog()) != 0 {
			t.Fatal("Bind wrote the launch-begin of a valid record")
		}
		// The body: nothing the home allocates, a null unit and supersedes, the
		// registry's last sequence, and the digest the record carries.
		binds := h.bodies()
		if len(binds) != 1 {
			t.Fatalf("%d bind-launch requests", len(binds))
		}
		b := binds[0]
		if string(b.Unit) != "null" || string(b.Supersedes) != "null" || len(b.Parent) != 0 || b.RegistryLaunchSeq != 0 || b.BootID != tBoot {
			t.Fatalf("body: unit %s supersedes %s parent %s seq %d boot %s", b.Unit, b.Supersedes, b.Parent, b.RegistryLaunchSeq, b.BootID)
		}
		sent, err := frame.Marshal(b, frame.MaxFrame)
		if err != nil {
			t.Fatal(err)
		}
		d1, err := launchrec.RequestDigest(sent)
		if err != nil {
			t.Fatal(err)
		}
		d2, err := homegate.RequestDigest(b)
		if err != nil {
			t.Fatal(err)
		}
		if d1 != d2 || v.RequestDigest != d1 {
			t.Fatalf("digests: launchrec %s homegate %s record %s", d1, d2, v.RequestDigest)
		}
		if err := c.StillValid(v); err != nil {
			t.Fatalf("StillValid: %v", err)
		}
		// Until the registry holds it, no start; after, one.
		wantReason(t, c.StartAllowed(leadKey("beta")), ErrLaunchPending)
		caller(t, r, v, "")
		if err := c.StartAllowed(leadKey("beta")); err != nil {
			t.Fatalf("StartAllowed after the launch-begin: %v", err)
		}
		// The window closes on the clock.
		r.clock.advance(launchrec.StartWindowNS + 1_000_000_000)
		wantReason(t, c.StillValid(v), ErrExpired)

		// A coordinator names its parent and may carry no decision.
		r2, _, c2 := readyRig(t)
		lead, err := c2.Bind(bg, bindReq("alpha", "lead"))
		if err != nil {
			t.Fatal(err)
		}
		caller(t, r2, lead, "launched")
		ck := assignment.Key{Home: tAuthority, Project: "alpha", Role: "coord"}
		creq := BindRequest{RequestID: requestIDOf("coord"), Key: ck, Head: headOf(ck), PublicDigest: hex64("1d2c3b4a"),
			Role: "alpha/coord/feature-x", Parent: &lead.LaunchID, ProfileDigest: hex64("b0b1b2b3")}
		cv, err := c2.Bind(bg, creq)
		if err != nil {
			t.Fatalf("coordinator Bind: %v", err)
		}
		if cv.Parent == nil || cv.Parent.LaunchIntent != lead.LaunchIntent || cv.Parent.RoleEpoch != lead.RoleEpoch || cv.Decision != nil {
			t.Fatalf("coordinator record: %+v", cv.Record)
		}
	})

	hc("BindRequestInvalid", func(t *testing.T) {
		r, h, c := readyRig(t)
		bad := map[string]func(*BindRequest){
			"a short request id": func(b *BindRequest) { b.RequestID = "abc" },
			"an upper-case id":   func(b *BindRequest) { b.RequestID = strings.ToUpper(b.RequestID) },
			"no role":            func(b *BindRequest) { b.Role = "" },
			"a decision with an unknown member": func(b *BindRequest) {
				b.Decision = json.RawMessage(`{"card_id":"cc-1","extra":1}`)
			},
			"a decision that is not an object": func(b *BindRequest) { b.Decision = json.RawMessage(`[1]`) },
		}
		for name, tune := range bad {
			req := bindReq("alpha", "bad")
			tune(&req)
			if _, err := c.Bind(bg, req); !errors.Is(err, ErrBadRequest) {
				t.Fatalf("%s: %v", name, err)
			}
		}
		if h.count("bind") != 0 || r.reg.count() != 0 {
			t.Fatal("something was sent or written")
		}
	})

	hc("BindRefusedByTheHomePassedBack", func(t *testing.T) {
		_, h, c := readyRig(t)
		h.refuseBind = &homegate.Refusal{Code: homegate.CodeBusy, Detail: "store busy", Retry: true}
		_, err := c.Bind(bg, bindReq("alpha", "one"))
		e := wantReason(t, err, ErrRefused)
		if e.Code != homegate.CodeBusy || !e.Retry || !errors.Is(err, &homegate.Refusal{Code: homegate.CodeBusy}) {
			t.Fatalf("refusal %+v", e)
		}
		if h.count("bind") != 1 {
			t.Fatalf("a refusal was retried: %d sends", h.count("bind"))
		}
		// The connection is still good.
		h.refuseBind = nil
		if _, err := c.Bind(bg, bindReq("alpha", "two")); err != nil {
			t.Fatalf("Bind after a refusal: %v", err)
		}
	})

	hc("NoSecondBindingWithoutOutcome", func(t *testing.T) {
		r, h, _ := homeWorld(t, 1, "alpha")
		r.reg.setOutcome(0, "") // the role's latest launch is pending
		r.cfg.RetryWaits = []time.Duration{time.Millisecond}
		c := r.serve()
		if err := c.LaunchCheck(bg); err != nil {
			t.Fatal(err)
		}
		_, err := c.Bind(bg, bindReq("alpha", "second"))
		wantReason(t, err, ErrPredecessorOpen)
		if h.count("bind") != 0 {
			t.Fatal("the client asked")
		}

		// The home's own refusal of the same word is passed back, not retried.
		_, h2, c2 := readyRig(t)
		h2.refuseBind = &homegate.Refusal{Code: homegate.CodePredecessorOpen}
		_, err = c2.Bind(bg, bindReq("alpha", "third"))
		e := wantReason(t, err, ErrRefused)
		if e.Code != homegate.CodePredecessorOpen || h2.count("bind") != 1 {
			t.Fatalf("code %q, %d sends", e.Code, h2.count("bind"))
		}
	})

	hc("ExpiredUnsentRecorded", func(t *testing.T) {
		r, h, c := readyRig(t)
		var once sync.Once
		h.hook = func(ctx context.Context, n int, line []byte) error {
			once.Do(func() { r.clock.advance(launchrec.StartWindowNS + 1) }) // the reply is late
			return nil
		}
		_, err := c.Bind(bg, bindReq("alpha", "late"))
		e := wantReason(t, err, ErrExpiredUnsent)
		if !e.Retry {
			t.Fatal("expired-unsent is retried")
		}
		if got := r.reg.lines(); len(got) != 1 {
			t.Fatalf("the registry holds %d launches", len(got))
		}
		if ops := r.reg.opLog(); len(ops) != 2 || ops[0] != "begin:1" || ops[1] != "outcome:1:expired-unsent" {
			t.Fatalf("ops: %v", ops)
		}
		if len(r.reg.inhibitions()) != 0 || len(r.notices.all()) != 0 {
			t.Fatalf("inhibitions %v notices %v", r.reg.inhibitions(), r.notices.all())
		}
		// The registry has it, so the next bind goes on and supersedes it.
		if err := c.StartAllowed(leadKey("alpha")); err != nil {
			t.Fatal(err)
		}
		if _, err := c.Bind(bg, bindReq("alpha", "next")); err != nil {
			t.Fatalf("next Bind: %v", err)
		}
		binds := h.bodies()
		last := binds[len(binds)-1]
		var sup launchrec.Supersedes
		if err := json.Unmarshal(last.Supersedes, &sup); err != nil || sup.Outcome != "expired-unsent" || last.RegistryLaunchSeq != 1 {
			t.Fatalf("second body: supersedes %s seq %d", last.Supersedes, last.RegistryLaunchSeq)
		}

		// A record from the future of the clock is not a late one.
		r2, h2, c2 := readyRig(t)
		h2.hook = func(ctx context.Context, n int, line []byte) error { r2.clock.set(1); return nil }
		wantReason(t, bindErr(c2, bindReq("alpha", "early")), ErrBindingMismatch)
		if r2.reg.count() != 0 {
			t.Fatal("written")
		}
	})

	hc("BindingBeforeYieldRefusedAfter", func(t *testing.T) {
		r, h, c := readyRig(t)
		v1, err := c.Bind(bg, bindReq("alpha", "s1"))
		if err != nil {
			t.Fatal(err)
		}
		if v1.Session.SessionKeyID != sessionID(1) {
			t.Fatal("the record is not under session 1")
		}
		h.restart()
		r.home.endConns()
		waitFor(t, "the connection to end", func() bool { _, ok := c.Session(); return !ok })
		if err := c.LaunchCheck(bg); err != nil {
			t.Fatalf("LaunchCheck after the restart: %v", err)
		}
		if h.count("bind") != 1 || r.reg.count() != 0 {
			t.Fatal("the launch check sent or wrote something")
		}
		wantReason(t, c.StillValid(v1), ErrSessionReplaced)

		// The caller writes the launch-begin and abandons it, as it does for a
		// start that cannot go on.
		caller(t, r, v1, "abandoned")
		v2, err := c.Bind(bg, bindReq("alpha", "s2"))
		if err != nil {
			t.Fatalf("Bind under session 2: %v", err)
		}
		if v2.Session.SessionKeyID != sessionID(2) || v2.Supersedes == nil || v2.Supersedes.Outcome != "abandoned" {
			t.Fatalf("record: %+v", v2.Record)
		}
		if err := c.StillValid(v2); err != nil {
			t.Fatalf("StillValid of a record under session 2: %v", err)
		}

		// A reply that names session 1 while the client holds session 2.
		caller(t, r, v2, "launched")
		h.recordSession = &launchrec.Session{Fence: 7, SessionKeyID: sessionID(1), WitnessRevision: 12}
		before := r.reg.count()
		_, err = c.Bind(bg, bindReq("beta", "old"))
		wantReason(t, err, ErrSessionReplaced)
		if r.reg.count() != before || len(r.notices.all()) != 0 {
			t.Fatal("something was written or raised")
		}
		// It is in the home's log and not the registry's: the next launch check
		// catches it up, never-sent, so the registry never stays behind.
		h.recordSession = nil
		if err := c.LaunchCheck(bg); err != nil {
			t.Fatal(err)
		}
		if r.reg.count() != before+1 {
			t.Fatal("the record was not caught up")
		}
		if o, why := r.reg.outcomeAt(before); o != "abandoned" || why != "never-sent" {
			t.Fatalf("outcome %q %q", o, why)
		}
	})

	hc("OneBindAtATime", func(t *testing.T) {
		r, h, c := readyRig(t)
		v1, err := c.Bind(bg, bindReq("alpha", "one"))
		if err != nil {
			t.Fatal(err)
		}
		_, err = c.Bind(bg, bindReq("beta", "two"))
		wantReason(t, err, ErrLaunchPending)
		if h.count("bind") != 1 {
			t.Fatalf("the second bind was sent: %d", h.count("bind"))
		}
		// A launch check in between neither writes the first record nor closes
		// it as never sent.
		if err := c.LaunchCheck(bg); err != nil {
			t.Fatalf("LaunchCheck: %v", err)
		}
		if r.reg.count() != 0 || len(r.reg.opLog()) != 0 || len(r.notices.all()) != 0 {
			t.Fatalf("the launch check wrote %v", r.reg.opLog())
		}
		wantReason(t, c.StartAllowed(leadKey("beta")), ErrLaunchPending)
		caller(t, r, v1, "launched")
		if _, err := c.Bind(bg, bindReq("beta", "two")); err != nil {
			t.Fatalf("Bind after the first was recorded: %v", err)
		}
		if h.count("bind") != 2 {
			t.Fatalf("sends: %d", h.count("bind"))
		}
	})

	hc("OneBindInFlight", func(t *testing.T) {
		_, h, c := readyRig(t)
		release := make(chan struct{})
		h.hook = func(ctx context.Context, n int, line []byte) error {
			<-release
			return nil
		}
		done := make(chan error, 1)
		go func() { _, err := c.Bind(bg, bindReq("alpha", "slow")); done <- err }()
		waitFor(t, "the first bind to be sent", func() bool { return h.count("bind") == 1 })
		start := time.Now()
		_, err := c.Bind(bg, bindReq("beta", "other"))
		wantReason(t, err, ErrLaunchPending)
		if time.Since(start) > 500*time.Millisecond {
			t.Fatal("the second bind waited")
		}
		close(release)
		if err := <-done; err != nil {
			t.Fatalf("first Bind: %v", err)
		}
		if h.count("bind") != 1 {
			t.Fatal("the second bind was sent")
		}
	})

	hc("BindRecordMatchesRequest", func(t *testing.T) {
		coord := func() BindRequest {
			ck := assignment.Key{Home: tAuthority, Project: "alpha", Role: "coord"}
			parent := assignment.LaunchID{Epoch: 1, Intent: hex32("0a0b0c0d")}
			return BindRequest{RequestID: requestIDOf("coord"), Key: ck, Head: headOf(ck), PublicDigest: hex64("1d2c3b4a"),
				Role: "alpha/coord/feature-x", Parent: &parent, ProfileDigest: hex64("b0b1b2b3")}
		}
		lead := func() BindRequest { return bindReq("alpha", "lead") }
		cases := []struct {
			member string
			req    func() BindRequest
			mutate func(*launchrec.Record)
		}{
			{"key", lead, func(r *launchrec.Record) { r.Key = leadKey("other"); r.Head.Key = r.Key }},
			{"head", lead, func(r *launchrec.Record) { r.Head.Revision++ }},
			{"public_digest", lead, func(r *launchrec.Record) { r.PublicDigest = hex64("abababab") }},
			{"role", lead, func(r *launchrec.Record) { r.Role = leadRole("other") }},
			{"parent", coord, func(r *launchrec.Record) { r.Parent = &launchrec.Parent{LaunchIntent: hex32("01010101"), RoleEpoch: 3} }},
			{"decision", lead, func(r *launchrec.Record) { d := *r.Decision; d.CardID = "cc-other"; r.Decision = &d }},
			{"profile_digest", lead, func(r *launchrec.Record) { r.ProfileDigest = hex64("cdcdcdcd") }},
			{"supersedes", lead, func(r *launchrec.Record) {
				r.Supersedes = &launchrec.Supersedes{LaunchIntent: hex32("0f0f0f0f"), Outcome: "failed", RoleEpoch: 1}
			}},
			{"request_id", lead, func(r *launchrec.Record) { r.RequestID = requestIDOf("another") }},
			{"request_digest", lead, func(r *launchrec.Record) { r.RequestDigest = hex64("12121212") }},
			{"holder.incarnation", lead, func(r *launchrec.Record) { r.Holder.Incarnation = hex32("abcd") }},
			{"boot_id", lead, func(r *launchrec.Record) { r.BootID = tOtherBoot }},
			{"sequence one too high", lead, func(r *launchrec.Record) { r.Sequence++ }},
			{"previous_hash of another chain", lead, func(r *launchrec.Record) { r.PreviousHash = hex64("deadbeef") }},
			{"another log", lead, func(r *launchrec.Record) { r.LogID = hex32("abcd") }},
		}
		for _, tc := range cases {
			t.Run(tc.member, func(t *testing.T) {
				// The registry holds one launch, so the record must chain from it.
				r, h, _ := homeWorld(t, 1, "zeta")
				c := r.serve()
				if err := c.LaunchCheck(bg); err != nil {
					t.Fatal(err)
				}
				h.mutate = tc.mutate
				req := tc.req()
				_, err := c.Bind(bg, req)
				wantReason(t, err, ErrBindingMismatch)
				n := r.notices.kind(DispositionBindingMismatch)
				if len(n) != 1 || n[0].Key == nil || *n[0].Key != req.Key || len(n[0].Detail) > MaxDetail {
					t.Fatalf("notices: %+v", r.notices.all())
				}
				if r.reg.count() != 1 || len(r.reg.opLog()) != 0 || len(r.reg.inhibitions()) != 0 {
					t.Fatalf("written: %v", r.reg.opLog())
				}
				if h.count("bind") != 1 {
					t.Fatalf("sends: %d", h.count("bind"))
				}
				// A record unlike its request is not the pending record.
				c.mu.Lock()
				pending := c.pending
				c.mu.Unlock()
				if pending != nil {
					t.Fatal("a mismatched record is pending")
				}
			})
		}
	})

	hc("LostReplyRetriedSameID", func(t *testing.T) {
		r, h, c := readyRigWith(t, func(r *rig) { r.cfg.Gate.RequestDeadline = 250 * time.Millisecond })
		h.hook = func(ctx context.Context, n int, line []byte) error {
			if n == 1 {
				<-ctx.Done() // the record is stored; the reply never comes
				return ctx.Err()
			}
			return nil
		}
		lookups := h.count("lookup")
		conns := r.home.connCount()
		req := bindReq("alpha", "lost")
		v, err := c.Bind(bg, req)
		if err != nil {
			t.Fatalf("Bind: %v", err)
		}
		if h.sends(req.RequestID) != 2 {
			t.Fatalf("sends: %d", h.sends(req.RequestID))
		}
		if binds := h.bodies(); !reflect.DeepEqual(binds[0], binds[1]) {
			t.Fatal("the retry is not the same request")
		}
		_, stored, ok := h.log.Lookup(req.RequestID)
		if !ok || !bytes.Equal(stored, v.Line) {
			t.Fatal("the record is not the stored one")
		}
		if h.count("lookup") != lookups {
			t.Fatal("a lookup-launch ran between the attempts")
		}
		if r.home.connCount() != conns+1 {
			t.Fatalf("connections: %d, want one new", r.home.connCount()-conns)
		}
		if h.headSeq() != 1 {
			t.Fatalf("the home holds %d records", h.headSeq())
		}
	})

	hc("LostReplyAcrossRestart", func(t *testing.T) {
		r, h, c := readyRigWith(t, func(r *rig) { r.cfg.Gate.RequestDeadline = 250 * time.Millisecond })
		h.hook = func(ctx context.Context, n int, line []byte) error {
			if n == 1 {
				h.restart() // the home restarts while the reply is lost
				<-ctx.Done()
				return ctx.Err()
			}
			return nil
		}
		_, err := c.Bind(bg, bindReq("alpha", "restart"))
		wantReason(t, err, ErrSessionReplaced)
		if r.reg.count() != 0 {
			t.Fatal("written")
		}
		// The new session means the launch check must run again.
		wantReason(t, c.StartAllowed(leadKey("beta")), ErrUnreachable)
		if err := c.LaunchCheck(bg); err != nil {
			t.Fatalf("LaunchCheck: %v", err)
		}
		if o, why := r.reg.outcomeAt(0); o != "abandoned" || why != "never-sent" {
			t.Fatalf("outcome %q %q", o, why)
		}
		if err := c.StartAllowed(leadKey("beta")); err != nil {
			t.Fatal(err)
		}
	})

	// The reviewer's probe: a retry that lands on a new home session gets a
	// record no launch check judged (no snapshot, witness view or activation
	// of that session); it is refused, not returned as valid.
	hc("BindRetryOntoNewSessionRefused", func(t *testing.T) {
		r, h, c := readyRigWith(t, func(r *rig) { r.cfg.Gate.RequestDeadline = 250 * time.Millisecond })
		h.before = func(ctx context.Context, n int) error {
			if n == 1 {
				h.restart() // the home restarts; the first request was never kept
				<-ctx.Done()
				return ctx.Err()
			}
			return nil
		}
		witnessCalls := len(r.witness.callList())
		_, err := c.Bind(bg, bindReq("alpha", "unjudged"))
		wantReason(t, err, ErrSessionReplaced)
		if h.sends(requestIDOf("unjudged")) != 2 || h.headSeq() != 1 {
			t.Fatalf("sends %d, home records %d", h.sends(requestIDOf("unjudged")), h.headSeq())
		}
		if r.reg.count() != 0 || len(r.reg.opLog()) != 0 {
			t.Fatal("written")
		}
		c.mu.Lock()
		pending := c.pending
		c.mu.Unlock()
		if pending != nil {
			t.Fatal("a record of an unjudged session is pending")
		}
		if len(r.witness.callList()) != witnessCalls {
			t.Fatal("the bind judged a witness view")
		}
		wantReason(t, c.StartAllowed(leadKey("beta")), ErrUnreachable)
		// The next launch check judges the new session and catches the record
		// up as never sent; a bind under that session then passes.
		h.before = nil
		if err := c.LaunchCheck(bg); err != nil {
			t.Fatalf("LaunchCheck: %v", err)
		}
		if o, why := r.reg.outcomeAt(0); o != "abandoned" || why != "never-sent" {
			t.Fatalf("outcome %q %q", o, why)
		}
		v, err := c.Bind(bg, bindReq("alpha", "judged"))
		if err != nil {
			t.Fatalf("Bind under the judged session: %v", err)
		}
		if v.Session.SessionKeyID != sessionID(2) {
			t.Fatalf("session %+v", v.Session)
		}
		if err := c.StillValid(v); err != nil {
			t.Fatal(err)
		}
	})

	hc("BindRefusesARegistryThatNoLongerVerifies", func(t *testing.T) {
		r, h, c := readyRig(t)
		v, err := c.Bind(bg, bindReq("alpha", "first"))
		if err != nil {
			t.Fatal(err)
		}
		caller(t, r, v, "launched")
		bad := seal(t, tOtherKey, recSpec{Key: leadKey("beta"), Seq: 2, Prev: launchrec.ChainHash(v.Line)}.build())
		r.reg.add(bad)
		binds := h.count("bind")
		wantReason(t, bindErr(c, bindReq("gamma", "second")), ErrServeCheck)
		if h.count("bind") != binds {
			t.Fatal("a bind-launch was sent over a registry that does not verify")
		}
	})

	hc("BindRetriesThenUnreachable", func(t *testing.T) {
		stall := func(ctx context.Context, n int, line []byte) error { <-ctx.Done(); return ctx.Err() }
		r, h, c := readyRigWith(t, func(r *rig) {
			r.cfg.Gate.RequestDeadline = 250 * time.Millisecond
			r.cfg.RetryWaits = []time.Duration{time.Millisecond, time.Millisecond}
		})
		h.hook = stall
		req := bindReq("alpha", "never")
		_, err := c.Bind(bg, req)
		wantReason(t, err, ErrUnreachable)
		binds := h.bodies()
		if want := 1 + len(r.cfg.RetryWaits); h.sends(req.RequestID) != want || h.count("bind") != want {
			t.Fatalf("sends: %d, want %d", h.sends(req.RequestID), want)
		}
		for i := 1; i < len(binds); i++ {
			if !reflect.DeepEqual(binds[0], binds[i]) {
				t.Fatal("a retry is another request")
			}
		}
		if r.reg.count() != 0 || len(r.reg.opLog()) != 0 {
			t.Fatal("something was written")
		}
		wantReason(t, c.StartAllowed(leadKey("beta")), ErrUnreachable)

		// With no wait configured there is one send.
		_, h2, c2 := readyRigWith(t, func(r *rig) {
			r.cfg.Gate.RequestDeadline = 250 * time.Millisecond
			r.cfg.RetryWaits = []time.Duration{}
		})
		h2.hook = stall
		wantReason(t, bindErr(c2, bindReq("alpha", "once")), ErrUnreachable)
		if h2.count("bind") != 1 {
			t.Fatalf("sends: %d", h2.count("bind"))
		}
	})

	hc("BindCutShortByItsContext", func(t *testing.T) {
		_, h, c := readyRig(t)
		h.hook = func(ctx context.Context, n int, line []byte) error { <-ctx.Done(); return ctx.Err() }
		ctx, cancel := context.WithTimeout(bg, 80*time.Millisecond)
		defer cancel()
		_, err := c.Bind(ctx, bindReq("alpha", "cut"))
		wantReason(t, err, ErrUnreachable)
		if h.count("bind") != 1 {
			t.Fatalf("a cut-short bind was retried: %d", h.count("bind"))
		}
	})
}

func bindErr(c *Client, req BindRequest) error {
	_, err := c.Bind(bg, req)
	return err
}
