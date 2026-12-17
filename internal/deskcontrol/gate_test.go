package deskcontrol

import (
	"bytes"
	"context"
	"errors"
	"reflect"
	"sync"
	"testing"
	"time"
)

func TestViewTokenFailedDialsPreserveWindow(t *testing.T) {
	r := newRig(t)
	conn := r.connect(deskP)
	target := ref("lead-a", "L1")
	window := r.window(deskP, conn, target)
	ev, holds := r.mark()

	// A failed child dial leaves the token unused. No stream reached the
	// gate, so there is no child OnClose to reclaim a slot.
	var abandoned [16]string
	for i := range abandoned {
		token, err := r.d.IssueView(deskP, conn, target)
		wantErr(t, err, nil)
		abandoned[i] = token
	}
	r.clk.advance(30*time.Second - time.Nanosecond)
	_, err := r.d.IssueView(deskP, conn, target)
	wantErr(t, err, ErrTooManyTokens)
	r.clk.advance(time.Nanosecond)
	fresh, err := r.d.IssueView(deskP, conn, target)
	wantErr(t, err, nil)
	if got := len(r.d.pr[deskP].conn.tokens); got != 1 {
		t.Fatalf("after pruning and issuing, got %d outstanding tokens, want 1", got)
	}
	for _, token := range abandoned {
		_, err = r.d.resolveView(deskP, ConnID{41}, token)
		wantErr(t, err, ErrUnknownToken)
	}
	grant, err := r.d.resolveView(deskP, ConnID{42}, fresh)
	wantErr(t, err, nil)
	if grant.Parent != conn || grant.Target != "lead-a" || grant.Launch != "L1" {
		t.Fatal("reopened view lost its binding")
	}
	_, err = r.d.resolveView(deskP, ConnID{43}, fresh)
	wantErr(t, err, ErrUnknownToken)
	st := r.d.State(deskP)
	if !st.HasConn || st.Conn != conn || st.Views != 1 || !reflect.DeepEqual(st.Window, window) {
		t.Fatalf("reopening changed the control connection or window: %+v", st)
	}
	r.noneSince(ev, holds)
}

func TestViewTokenRedemptionBoundary(t *testing.T) {
	r := newRig(t)
	conn := r.connect(deskP)
	target := ref("lead-a", "L1")
	r.rows.set(deskP, target.Target, target.Launch)
	first, err := r.d.IssueView(deskP, conn, target)
	wantErr(t, err, nil)
	r.clk.advance(time.Nanosecond)
	second, err := r.d.IssueView(deskP, conn, target)
	wantErr(t, err, nil)

	// No intervening issue to prune the first token. The second has
	// one nanosecond left.
	r.clk.advance(30*time.Second - time.Nanosecond)
	_, err = r.d.resolveView(deskP, ConnID{41}, first)
	wantErr(t, err, ErrUnknownToken)
	_, err = r.d.resolveView(deskP, ConnID{42}, second)
	wantErr(t, err, nil)
	r.clk.advance(-time.Nanosecond)
	for _, token := range []string{first, second} {
		_, err = r.d.resolveView(deskP, ConnID{43}, token)
		wantErr(t, err, ErrUnknownToken)
	}
}

func TestViewTokenClockInconsistency(t *testing.T) {
	start := time.Now()
	issued := start.Add(time.Second)
	for _, op := range []string{"issue", "redeem"} {
		for name, bad := range map[string]time.Time{
			"rollback": issued.Add(-time.Nanosecond),
			"zero":     {},
			"wallOnly": issued.Round(0),
		} {
			t.Run(op+"/"+name, func(t *testing.T) {
				now := start
				r := newRig(t, func(c *Config) { c.Now = func() time.Time { return now } })
				conn := r.connect(deskP)
				target := ref("lead-a", "L1")
				r.rows.set(deskP, target.Target, target.Launch)
				now = issued
				token, err := r.d.IssueView(deskP, conn, target)
				wantErr(t, err, nil)
				now = bad
				if op == "issue" {
					_, err = r.d.IssueView(deskP, conn, target)
					wantErr(t, err, errViewClock)
				} else {
					_, err = r.d.resolveView(deskP, ConnID{41}, token)
					wantErr(t, err, ErrUnknownToken)
				}
				now = issued
				_, err = r.d.resolveView(deskP, ConnID{42}, token)
				wantErr(t, err, ErrUnknownToken)
			})
		}
	}
}

func TestViewTokenCollisionKeepsOriginalGrant(t *testing.T) {
	r := newRig(t, func(c *Config) { c.Rand = bytes.NewReader(make([]byte, 32)) })
	conn := r.connect(deskP)
	r.rows.set(deskP, "lead-a", "L1")
	issued := r.clk.now()
	token, err := r.d.IssueView(deskP, conn, ref("lead-a", "L1"))
	wantErr(t, err, nil)
	r.clk.advance(time.Second)
	r.rows.set(deskP, "lead-a", "L2")
	_, err = r.d.IssueView(deskP, conn, ref("lead-a", "L2"))
	wantErr(t, err, ErrRandomness)
	if got := r.d.pr[deskP].conn.tokens[token]; got.issued != issued {
		t.Fatal("duplicate token changed the original issue time")
	}
	grant, err := r.d.resolveView(deskP, ConnID{42}, token)
	wantErr(t, err, nil)
	if grant.Launch != "L1" {
		t.Fatal("duplicate token rebound to a different launch")
	}
	_, err = r.d.resolveView(deskP, ConnID{43}, token)
	wantErr(t, err, ErrUnknownToken)
}

func TestBoundDeskViewToken(t *testing.T) {
	r := newRig(t, func(c *Config) { c.Limits.MaxViewTokens = 1 })
	conn := r.connect(deskP)
	want := ref("lead-a", "7/0123456789abcdef0123456789abcdef")
	r.rows.set(deskP, want.Target, "")
	if _, err := r.d.IssueView(deskP, conn, ref(want.Target, "")); !errors.Is(err, ErrBadRequest) {
		t.Fatalf("empty launch: %v", err)
	}
	for _, other := range []LaunchID{"", "7/0123456789abcdef0123456789abcdee", "8/0123456789abcdef0123456789abcdef"} {
		r.rows.set(deskP, want.Target, other)
		if tok, err := r.d.IssueView(deskP, conn, want); tok != "" || !errors.Is(err, ErrNoTarget) {
			t.Fatalf("issued for a different directory launch: %v", err)
		}
	}
	// None of the refusals spent the sole token slot.
	r.rows.set(deskP, want.Target, want.Launch)
	tok, err := r.d.IssueView(deskP, conn, want)
	wantErr(t, err, nil)
	_, err = r.d.IssueView(deskP, conn, want)
	wantErr(t, err, ErrTooManyTokens)
	r.rows.set(deskP, want.Target, "8/0123456789abcdef0123456789abcdef")
	grant, err := r.d.resolveView(deskP, ConnID{42}, tok)
	if err != nil || grant.Parent != conn || grant.Target != string(want.Target) || grant.Launch != string(want.Launch) || !grant.GracefulEnd {
		t.Fatalf("grant lost the original binding: %v", err)
	}
	_, err = r.d.resolveView(deskP, ConnID{43}, tok)
	wantErr(t, err, ErrUnknownToken)
	wantErr(t, r.d.LockFromSeat(deskP), nil)
	conn = r.connect(deskP)
	r.rows.set(deskP, want.Target, want.Launch)
	_, err = r.d.IssueView(deskP, conn, want)
	wantErr(t, err, ErrLocked)
}

func init() {
	n4("SecondControlConnRefused", func(t *testing.T) {
		r := newRig(t)
		first := r.connect(deskP)
		if err := r.d.openControl(deskP, ConnID{0x99}); !errors.Is(err, ErrSecondControl) {
			t.Fatalf("second control connection: %v", err)
		}
		if st := r.d.State(deskP); !st.HasConn || st.Conn != first {
			t.Fatalf("the first connection did not stay: %+v", st)
		}
		// Another principal has its own.
		r.connect(otherP)
		// A connection of the same principal is allowed again once the first ended.
		r.d.OnClose(deskP, first, "control", "ended")
		r.connect(deskP)
	})

	n4("ViewTokenSingleUse", func(t *testing.T) {
		r := newRig(t)
		r.rows.set(deskP, "lead-a", "L1")
		conn := r.connect(deskP)
		token, err := r.d.IssueView(deskP, conn, ref("lead-a", "L1"))
		if err != nil {
			t.Fatal(err)
		}
		view := ConnID{0x42}
		grant, err := r.d.resolveView(deskP, view, token)
		if err != nil || grant.Parent != conn || grant.Target != "lead-a" || grant.Launch != "L1" {
			t.Fatalf("resolve: %+v %v", grant, err)
		}
		if _, err := r.d.resolveView(deskP, ConnID{0x43}, token); !errors.Is(err, ErrUnknownToken) {
			t.Fatalf("a token is used up by one stream: %v", err)
		}
		if st := r.d.State(deskP); st.Views != 1 {
			t.Fatalf("views = %d", st.Views)
		}
		r.d.OnClose(deskP, view, "view-stream", "ended")
		if st := r.d.State(deskP); st.Views != 0 || !st.HasConn {
			t.Fatalf("a view's end touched the control connection: %+v", st)
		}
	})

	n4("ViewTokenNeedsLiveConnAndTarget", func(t *testing.T) {
		r := newRig(t)
		r.rows.set(deskP, "lead-a", "L1")
		conn := r.connect(deskP)
		if _, err := r.d.IssueView(deskP, ConnID{0x77}, ref("lead-a", "L1")); !errors.Is(err, ErrNoConnection) {
			t.Fatalf("another connection's token: %v", err)
		}
		if _, err := r.d.IssueView(otherP, conn, ref("lead-a", "L1")); !errors.Is(err, ErrNoConnection) {
			t.Fatalf("another principal's token: %v", err)
		}
		if _, err := r.d.IssueView(deskP, conn, ref("no-such-lead", "L1")); !errors.Is(err, ErrNoTarget) {
			t.Fatalf("a target outside the directory: %v", err)
		}
		if _, err := r.d.IssueView(deskP, conn, ref("", "L1")); !errors.Is(err, ErrBadRequest) {
			t.Fatalf("an empty target: %v", err)
		}
		token, err := r.d.IssueView(deskP, conn, ref("lead-a", "L1"))
		if err != nil {
			t.Fatal(err)
		}
		// A token does not outlive its control connection, and is no use to
		// another principal.
		if _, err := r.d.resolveView(otherP, ConnID{0x50}, token); !errors.Is(err, ErrUnknownToken) {
			t.Fatalf("another principal presents the token: %v", err)
		}
		r.d.OnClose(deskP, conn, "control", "ended")
		if _, err := r.d.resolveView(deskP, ConnID{0x51}, token); !errors.Is(err, ErrUnknownToken) {
			t.Fatalf("a token after its parent ended: %v", err)
		}
	})

	n4("ViewTokensBounded", func(t *testing.T) {
		r := newRig(t, func(c *Config) { c.Limits.MaxViewTokens = 2 })
		r.rows.set(deskP, "lead-a", "L1")
		conn := r.connect(deskP)
		for range 2 {
			if _, err := r.d.IssueView(deskP, conn, ref("lead-a", "L1")); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := r.d.IssueView(deskP, conn, ref("lead-a", "L1")); !errors.Is(err, ErrTooManyTokens) {
			t.Fatalf("a third token: %v", err)
		}
	})

	n4("NewRejectsMissingParts", func(t *testing.T) {
		base := newRig(t)
		good := Config{
			Now: base.clk.now, Rand: base.d.rand, Directory: base.rows, EndConn: func(Principal, ConnID) {},
			Home: base.home, Admissions: base.log,
		}
		for name, mod := range map[string]func(*Config){
			"clock":      func(c *Config) { c.Now = nil },
			"rand":       func(c *Config) { c.Rand = nil },
			"directory":  func(c *Config) { c.Directory = nil },
			"endconn":    func(c *Config) { c.EndConn = nil },
			"home":       func(c *Config) { c.Home = nil },
			"admissions": func(c *Config) { c.Admissions = nil },
			"limit":      func(c *Config) { c.Limits.MaxViewTokens = -1 },
			"rate":       func(c *Config) { c.Limits.RequestsPerHour = -1 },
			"stops":      func(c *Config) { c.Limits.StopsPerMinute = -1 },
			"commands":   func(c *Config) { c.Limits.MaxCommandIDs = -1 },
		} {
			cfg := good
			mod(&cfg)
			if _, err := New(cfg); err == nil {
				t.Errorf("New accepted a config without %s", name)
			}
		}
		if _, err := New(good); err != nil {
			t.Fatal(err)
		}
	})

	// A config without its home or its admission log is refused, each with
	// its own error: nothing is admitted without a durable record, and the
	// home session is part of every admission.
	n4("NewRejectsMissingHomeOrAdmissions", func(t *testing.T) {
		base := newRig(t)
		good := Config{
			Now: base.clk.now, Rand: base.d.rand, Directory: base.rows, EndConn: func(Principal, ConnID) {},
			Home: base.home, Admissions: base.log,
		}
		noHome := good
		noHome.Home = nil
		if _, err := New(noHome); !errors.Is(err, errNilHome) {
			t.Fatalf("New without Home: %v", err)
		}
		noLog := good
		noLog.Admissions = nil
		if _, err := New(noLog); !errors.Is(err, errNilAdmissions) {
			t.Fatalf("New without Admissions: %v", err)
		}
		if _, err := New(good); err != nil {
			t.Fatal(err)
		}
	})

	// A call that did not come through the managed server, or that names a
	// connection other than the context's, changes nothing.
	n4("GateRefusesForeignContext", func(t *testing.T) {
		r := newRig(t)
		r.rows.set(deskP, "lead-a", "L1")
		ctx := context.Background()
		if err := r.d.OpenControl(ctx, deskP, ConnID{1}); !errors.Is(err, ErrConnContext) {
			t.Fatalf("OpenControl without a connection ID in the context: %v", err)
		}
		if st := r.d.State(deskP); st.HasConn {
			t.Fatalf("a refused call took the connection: %+v", st)
		}
		conn := r.connect(deskP)
		token, err := r.d.IssueView(deskP, conn, ref("lead-a", "L1"))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := r.d.ResolveView(ctx, deskP, token); !errors.Is(err, ErrConnContext) {
			t.Fatalf("ResolveView without a connection ID in the context: %v", err)
		}
		// The refusal did not use the token up.
		if _, err := r.d.resolveView(deskP, ConnID{0x42}, token); err != nil {
			t.Fatalf("the token after a refused call: %v", err)
		}
		if got := r.events(); len(got) != 0 {
			t.Fatalf("events: %+v", got)
		}
	})

	// Every event carries its place in the order the desk made them, assigned
	// before the sink is called, so that a journal can sort what the sink
	// receives out of order.
	n4("EventSequence", func(t *testing.T) {
		r := newRig(t)
		r.connect(deskP)
		for i := range 3 {
			if err := r.d.openControl(deskP, ConnID{0x90 + byte(i)}); !errors.Is(err, ErrSecondControl) {
				t.Fatal(err)
			}
		}
		for i, e := range r.events() {
			if e.Seq != uint64(i+1) {
				t.Fatalf("event %d has Seq %d", i, e.Seq)
			}
		}
		if len(r.events()) != 3 {
			t.Fatalf("events: %+v", r.events())
		}
		// Calls from many goroutines: every Seq once, none missing.
		var wg sync.WaitGroup
		for g := range 8 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for i := range 10 {
					_ = r.d.openControl(deskP, ConnID{0xB0 + byte(g), byte(i)})
				}
			}()
		}
		wg.Wait()
		seen := map[uint64]bool{}
		for _, e := range r.events() {
			if seen[e.Seq] {
				t.Fatalf("Seq %d twice", e.Seq)
			}
			seen[e.Seq] = true
		}
		for s := uint64(1); s <= 83; s++ {
			if !seen[s] {
				t.Fatalf("Seq %d missing from %d events", s, len(seen))
			}
		}
	})
}
