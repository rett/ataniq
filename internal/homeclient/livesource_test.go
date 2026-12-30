package homeclient

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"ataniq/internal/assignment"
	"ataniq/internal/assignment/launchrec"
	"ataniq/internal/dispatch"
	"ataniq/internal/dispatch/admission"
	"ataniq/internal/homegate"
	"ataniq/internal/homegate/frame"
)

// countInner is the inner boundary: it counts the starts that reach it.
type countInner struct{ calls atomic.Int32 }

func (c *countInner) Start(context.Context, dispatch.Intent) (dispatch.StartStatus, string, error) {
	c.calls.Add(1)
	return dispatch.StartAcknowledged, "", nil
}

const liveAuthority = "live-auth"

func holderOf(k assignment.Key) assignment.Binding {
	return assignment.Binding{Authority: tAuthority, Conversation: "conv-" + k.Project, ID: "bind-" + k.Project,
		Incarnation: tIncarnation, Kind: "managed", Store: "ataniqd"}
}

// ledgerRow is a snapshot row of the fixture.
func ledgerRow(t *testing.T, h assignment.Head, b assignment.Binding, digest string) homegate.SnapshotRow {
	t.Helper()
	hb, err := frame.Marshal(h, frame.MaxFrame)
	if err != nil {
		t.Fatal(err)
	}
	bb, err := frame.Marshal(b, frame.MaxFrame)
	if err != nil {
		t.Fatal(err)
	}
	return homegate.SnapshotRow{Head: hb, Holder: bb, PublicDigest: digest, Envelope: "envelope"}
}

func goodRow(t *testing.T, k assignment.Key) homegate.SnapshotRow {
	return ledgerRow(t, headOf(k), holderOf(k), hex64("1d2c3b4a"))
}

func spellOf(l assignment.LaunchID) string { return strconv.FormatUint(l.Epoch, 10) + "/" + l.Intent }

// startRequest is the admission request of a start of the record v at head.
func startRequest(v launchrec.Verified, head assignment.Head) admission.Request {
	return admission.Request{
		Expected: head, Holder: holderOf(v.Key), PublicDigest: hex64("1d2c3b4a"),
		Session: SessionText(RecordSession(v)), Routes: []string{RouteHome},
		Authority: liveAuthority, Epoch: spellOf(v.LaunchID), Launch: v.LaunchID,
	}
}

// live is a client over a fake home with one bound lead launch of the project
// alpha in the registry (no outcome) and a snapshot behind it.
type live struct {
	r     *rig
	h     *fakeHome
	c     *Client
	v     launchrec.Verified
	key   assignment.Key
	inner *countInner
	b     *admission.Boundary
}

func newLive(t *testing.T, tune func(*fakeHome)) *live {
	t.Helper()
	r := newRig(t)
	h := r.attachHome()
	k := leadKey("alpha")
	h.rows = []homegate.SnapshotRow{goodRow(t, k)}
	if tune != nil {
		tune(h)
	}
	c := r.serve()
	if err := c.LaunchCheck(bg); err != nil {
		t.Fatalf("LaunchCheck: %v", err)
	}
	l := &live{r: r, h: h, c: c, key: k, inner: &countInner{}}
	l.b = admission.New(l.inner, c.LiveSource())
	l.v = l.bind(t, "alpha", "first", "")
	return l
}

// bind binds a lead launch and does what the caller does after its recheck.
func (l *live) bind(t *testing.T, project, name, outcome string) launchrec.Verified {
	t.Helper()
	v, err := l.c.Bind(bg, bindReq(project, name))
	if err != nil {
		t.Fatalf("Bind %s: %v", name, err)
	}
	caller(t, l.r, v, outcome)
	return v
}

// start puts a start of the request req for the target tg through the boundary.
func (l *live) start(req admission.Request, tg *Target) (dispatch.StartStatus, string) {
	ctx := admission.WithRequest(bg, req)
	if tg != nil {
		ctx = WithTarget(ctx, *tg)
	}
	in := dispatch.Intent{Authority: req.Authority, Project: req.Expected.Key.Project, Epoch: req.Epoch, ID: "i1", Attempt: "1"}
	st, detail, err := l.b.Start(ctx, in)
	if err != nil {
		panic(err)
	}
	return st, detail
}

// wantStart checks that the start was denied (denied) or went through to the
// inner boundary, with the reason text in the detail of a denial.
func (l *live) wantStart(t *testing.T, st dispatch.StartStatus, detail string, admitted bool, inner int32, reason string) {
	t.Helper()
	switch {
	case admitted && st != dispatch.StartAcknowledged:
		t.Fatalf("not admitted: status %v, %q", st, detail)
	case !admitted && st != dispatch.StartDenied:
		t.Fatalf("not denied: status %v", st)
	case !admitted && reason != "" && !strings.Contains(detail, reason):
		t.Fatalf("detail %q lacks %q", detail, reason)
	}
	if got := l.inner.calls.Load(); got != inner {
		t.Fatalf("%d inner calls, want %d", got, inner)
	}
}

func targetPtr(t Target) *Target { return &t }

func TestLiveSource(t *testing.T) {
	t.Run("RelaunchSameGeneration", func(t *testing.T) {
		l := newLive(t, nil)
		l.r.reg.setOutcome(0, "launched")
		v1 := l.v
		v2 := l.bind(t, "alpha", "second", "")
		if v2.RoleEpoch != v1.RoleEpoch+1 || v2.Record.Head != v1.Record.Head || v2.Supersedes == nil {
			t.Fatalf("the relaunch: epoch %d head %+v supersedes %+v", v2.RoleEpoch, v2.Record.Head, v2.Supersedes)
		}
		head := headOf(l.key)
		st, d := l.start(startRequest(v2, head), targetPtr(TargetOf(v2)))
		l.wantStart(t, st, d, true, 1, "")
		// The ledger head did not move: the row the source read is the same.
		snap, err := l.c.LiveSource().Snapshot(WithTarget(bg, TargetOf(v2)))
		if err != nil {
			t.Fatal(err)
		}
		if snap.Row.Head != head || snap.Live.Launch != v2.LaunchID || snap.Live.LaunchGeneration != head.Generation {
			t.Fatalf("snapshot: %+v", snap)
		}
		// A request still bound to the first launch names a launch that is
		// not the role's current one.
		st, d = l.start(startRequest(v1, head), targetPtr(TargetOf(v1)))
		l.wantStart(t, st, d, false, 1, string(assignment.ReasonRoleEpoch))
	})

	t.Run("StaleView", func(t *testing.T) {
		l := newLive(t, nil)
		if err := l.c.Refresh(bg); err != nil {
			t.Fatal(err)
		}
		l.r.clock.advance(uint64(DefaultFreshFor) + 1_000_000_000)
		before := l.h.count("snapshot")
		_, err := l.c.LiveSource().Snapshot(WithTarget(bg, TargetOf(l.v)))
		wantReason(t, err, ErrWitnessStale)
		st, d := l.start(startRequest(l.v, headOf(l.key)), targetPtr(TargetOf(l.v)))
		l.wantStart(t, st, d, false, 0, "live snapshot unavailable")
		if got := l.h.count("snapshot"); got != before {
			t.Fatalf("the source took %d snapshots of a stale view", got-before)
		}
	})

	t.Run("SourceNeverSetsBound", func(t *testing.T) {
		l := newLive(t, nil)
		snap, err := l.c.LiveSource().Snapshot(WithTarget(bg, TargetOf(l.v)))
		if err != nil {
			t.Fatal(err)
		}
		lf := snap.Live
		if lf.BoundSession != "" || lf.BoundLaunch != (assignment.LaunchID{}) || lf.RequiredRoutes != nil {
			t.Fatalf("the source set a bound member: %+v", lf)
		}
		if lf.Launch != l.v.LaunchID || lf.LaunchKey != l.key || lf.Session != SessionText(RecordSession(l.v)) ||
			!lf.Activation || !slices.Equal(lf.LiveRoutes, []string{RouteHome}) {
			t.Fatalf("live facts: %+v", lf)
		}
		// A valid launch Y that is not the log's X is refused, whatever the
		// target and the epoch say.
		y := assignment.LaunchID{Epoch: l.v.RoleEpoch + 8, Intent: intentOf("other")}
		req := startRequest(l.v, headOf(l.key))
		req.Launch, req.Epoch = y, spellOf(y)
		st, d := l.start(req, targetPtr(TargetOf(l.v)))
		l.wantStart(t, st, d, false, 0, string(assignment.ReasonRoleEpoch))
		st, d = l.start(startRequest(l.v, headOf(l.key)), targetPtr(TargetOf(l.v)))
		l.wantStart(t, st, d, true, 1, "")
	})

	t.Run("SnapshotBehindRecordFetches", func(t *testing.T) {
		l := newLive(t, nil)
		l.r.reg.setOutcome(0, "launched")
		if err := l.c.Refresh(bg); err != nil {
			t.Fatal(err)
		}
		// The launch check judged head h; the bind makes h+1 and the caller
		// writes its launch-begin.
		v2 := l.bind(t, "alpha", "second", "")
		snaps, lookups, dials, conns := l.h.count("snapshot"), l.h.count("lookup"), l.r.dialCount(), l.r.home.connCount()
		st, d := l.start(startRequest(v2, headOf(l.key)), targetPtr(TargetOf(v2)))
		l.wantStart(t, st, d, true, 1, "")
		if got := l.h.count("snapshot") - snaps; got != 1 {
			t.Fatalf("%d snapshot calls, want 1", got)
		}
		if l.h.count("lookup") != lookups || l.r.dialCount() != dials || l.r.home.connCount() != conns {
			t.Fatal("the fetch looked a record up or dialed")
		}
		snap, err := l.c.LiveSource().Snapshot(WithTarget(bg, TargetOf(v2)))
		if err != nil {
			t.Fatal(err)
		}
		if snap.Live.Launch != v2.LaunchID || snap.Live.LaunchBindingID != v2.Record.Head.BindingID {
			t.Fatalf("live launch %+v, record %+v", snap.Live.Launch, v2.LaunchID)
		}
	})

	t.Run("SnapshotStillBehindRefused", func(t *testing.T) {
		l := newLive(t, nil)
		if err := l.c.Refresh(bg); err != nil {
			t.Fatal(err)
		}
		tg := TargetOf(l.v)
		tg.AtLeast = l.h.headSeq() + 5
		snaps, dials := l.h.count("snapshot"), l.r.dialCount()
		_, err := l.c.LiveSource().Snapshot(WithTarget(bg, tg))
		e := wantReason(t, err, ErrSnapshotBehind)
		if !e.Retry {
			t.Fatal("snapshot-behind is retryable")
		}
		if got := l.h.count("snapshot") - snaps; got != 1 {
			t.Fatalf("%d snapshot calls for one read, want 1", got)
		}
		st, d := l.start(startRequest(l.v, headOf(l.key)), &tg)
		l.wantStart(t, st, d, false, 0, "live snapshot unavailable")
		if got := l.h.count("snapshot") - snaps; got != 2 {
			t.Fatalf("%d snapshot calls for two reads, want 1 each", got)
		}
		if l.r.dialCount() != dials {
			t.Fatal("the source dialed")
		}
	})

	t.Run("NoTargetRefused", func(t *testing.T) {
		l := newLive(t, nil)
		if err := l.c.Refresh(bg); err != nil {
			t.Fatal(err)
		}
		req := startRequest(l.v, headOf(l.key))
		other := TargetOf(l.v)
		bad := map[string]*Target{
			"none":                      nil,
			"a role of another project": targetPtr(Target{Key: l.key, Role: "beta/lead"}),
			"the supervisor":            targetPtr(Target{Key: l.key, Role: "supervisor"}),
			"a role that is not one":    targetPtr(Target{Key: l.key, Role: "alpha/coord/Bad"}),
			"no role":                   targetPtr(Target{Key: l.key}),
			"a key of another project":  targetPtr(Target{Key: leadKey("beta"), Role: other.Role}),
		}
		for name, tg := range bad {
			hdr, launches := l.r.reg.reads()
			calls, dials := len(l.h.callList()), l.r.dialCount()
			if tg != nil {
				_, err := l.c.LiveSource().Snapshot(WithTarget(bg, *tg))
				if !errors.Is(err, ErrNoTarget) {
					t.Fatalf("%s: %v", name, err)
				}
			}
			_, err := l.c.LiveSource().Snapshot(admission.WithRequest(bg, req))
			if !errors.Is(err, ErrNoTarget) {
				t.Fatalf("%s: %v", name, err)
			}
			st, d := l.start(req, tg)
			l.wantStart(t, st, d, false, 0, "live snapshot unavailable")
			if h2, l2 := l.r.reg.reads(); h2 != hdr || l2 != launches {
				t.Fatalf("%s: the registry was read", name)
			}
			if len(l.h.callList()) != calls || l.r.dialCount() != dials {
				t.Fatalf("%s: the home was called", name)
			}
		}
	})

	t.Run("CoordinatorRoleScoped", func(t *testing.T) {
		l := newLive(t, nil)
		l.r.reg.setOutcome(0, "launched")
		lead := l.v
		creq := BindRequest{RequestID: requestIDOf("coord"), Key: l.key, Head: headOf(l.key), PublicDigest: hex64("1d2c3b4a"),
			Role: "alpha/coord/feature-x", Parent: &lead.LaunchID, ProfileDigest: hex64("b0b1b2b3")}
		coord, err := l.c.Bind(bg, creq)
		if err != nil {
			t.Fatalf("coordinator Bind: %v", err)
		}
		caller(t, l.r, coord, "")
		for _, c := range []struct {
			name string
			v    launchrec.Verified
		}{{"coordinator", coord}, {"lead", lead}} {
			tg := Target{Key: l.key, Role: c.v.Role}
			snap, err := l.c.LiveSource().Snapshot(WithTarget(bg, tg))
			if err != nil {
				t.Fatalf("%s: %v", c.name, err)
			}
			if snap.Live.Launch != c.v.LaunchID || snap.Live.LaunchKey != l.key {
				t.Fatalf("%s: launch %+v, want %+v", c.name, snap.Live.Launch, c.v.LaunchID)
			}
		}
		if lead.LaunchID == coord.LaunchID {
			t.Fatal("the two launches are one")
		}
		st, d := l.start(startRequest(coord, headOf(l.key)), targetPtr(TargetOf(coord)))
		l.wantStart(t, st, d, true, 1, "")
		// The lead's request is judged against the lead's launch.
		st, d = l.start(startRequest(lead, headOf(l.key)), targetPtr(TargetOf(lead)))
		l.wantStart(t, st, d, true, 2, "")
		st, d = l.start(startRequest(lead, headOf(l.key)), targetPtr(TargetOf(coord)))
		l.wantStart(t, st, d, false, 2, string(assignment.ReasonRoleEpoch))
	})

	t.Run("CommitMakesLaunchStale", func(t *testing.T) {
		l := newLive(t, func(h *fakeHome) {
			k := leadKey("alpha")
			moved := headOf(k)
			moved.Generation++
			h.rows = []homegate.SnapshotRow{ledgerRow(t, moved, holderOf(k), hex64("1d2c3b4a"))}
		})
		moved := headOf(l.key)
		moved.Generation++
		if l.v.Record.Head.Generation != moved.Generation-1 {
			t.Fatal("the launch is not bound at the earlier generation")
		}
		st, d := l.start(startRequest(l.v, moved), targetPtr(TargetOf(l.v)))
		l.wantStart(t, st, d, false, 0, string(assignment.ReasonLaunchStale))
		// The generation of the launch is the log's, not the row's.
		snap, err := l.c.LiveSource().Snapshot(WithTarget(bg, TargetOf(l.v)))
		if err != nil {
			t.Fatal(err)
		}
		if snap.Live.LaunchGeneration != moved.Generation-1 || snap.Row.Head.Generation != moved.Generation {
			t.Fatalf("generations: launch %d row %d", snap.Live.LaunchGeneration, snap.Row.Head.Generation)
		}
	})

	t.Run("RowMissingRefused", func(t *testing.T) {
		k := leadKey("alpha")
		// The wire canonicalizes a raw member, so a row that does not decode
		// strictly holds a member the type does not have.
		withExtra := func(raw []byte) []byte {
			return append(slices.Clone(raw[:len(raw)-1]), []byte(`,"zz":"1"}`)...)
		}
		badHead := goodRow(t, k)
		badHead.Head = withExtra(badHead.Head)
		cases := map[string][]homegate.SnapshotRow{
			"no row":                      {goodRow(t, leadKey("beta"))},
			"no rows at all":              nil,
			"two rows for the key":        {goodRow(t, k), goodRow(t, k)},
			"a head that does not decode": {badHead},
			"a holder that does not decode": {func() homegate.SnapshotRow {
				r := goodRow(t, k)
				r.Holder = withExtra(r.Holder)
				return r
			}()},
		}
		for name, rows := range cases {
			t.Run(name, func(t *testing.T) {
				l := newLive(t, func(h *fakeHome) { h.rows = rows })
				_, err := l.c.LiveSource().Snapshot(WithTarget(bg, TargetOf(l.v)))
				e := wantReason(t, err, ErrRowMissing)
				if e.Retry {
					t.Fatal("row-missing is not retryable")
				}
				st, d := l.start(startRequest(l.v, headOf(l.key)), targetPtr(TargetOf(l.v)))
				l.wantStart(t, st, d, false, 0, "live snapshot unavailable")
			})
		}
	})

	t.Run("UnknownHolderKindRefused", func(t *testing.T) {
		k := leadKey("alpha")
		future := holderOf(k)
		future.Kind = "future"
		cases := map[string]assignment.Binding{
			"an unknown kind": future,
			"no kind": func() assignment.Binding {
				b := holderOf(k)
				b.Kind = ""
				return b
			}(),
			"no conversation": func() assignment.Binding {
				b := holderOf(k)
				b.Conversation = ""
				return b
			}(),
		}
		for name, holder := range cases {
			t.Run(name, func(t *testing.T) {
				l := newLive(t, func(h *fakeHome) {
					h.rows = []homegate.SnapshotRow{ledgerRow(t, headOf(k), holder, hex64("1d2c3b4a"))}
				})
				// A coordinator role with no logged launch: the source would
				// give a zero launch, the legacy shape.
				tg := Target{Key: l.key, Role: "alpha/coord/feature-x"}
				_, err := l.c.LiveSource().Snapshot(WithTarget(bg, tg))
				wantReason(t, err, ErrRowMissing)
				req := admission.Request{
					Expected: headOf(k), Holder: holder, PublicDigest: hex64("1d2c3b4a"),
					Session: SessionText(RecordSession(l.v)), Routes: []string{RouteHome},
					Authority: liveAuthority, Epoch: "legacy-epoch",
				}
				// The managed holder with no conversation is denied earlier,
				// on its epoch; the others at the live read.
				reason := "live snapshot unavailable"
				if holder.Kind == "managed" {
					reason = ""
				}
				st, d := l.start(req, &tg)
				l.wantStart(t, st, d, false, 0, reason)
			})
		}
	})

	t.Run("ReplacedSessionRefused", func(t *testing.T) {
		l := newLive(t, nil)
		s1 := currentOf(t, l.c)
		l.h.restart()
		l.r.home.endConns()
		waitFor(t, "the connection to end", func() bool { _, ok := l.c.Session(); return !ok })
		if err := l.c.LaunchCheck(bg); err != nil {
			t.Fatalf("LaunchCheck after the restart: %v", err)
		}
		s2 := currentOf(t, l.c)
		if s1 == s2 || SessionText(s1) == SessionText(s2) {
			t.Fatal("the two sessions are one")
		}
		for _, s := range []WitnessSession{s1, s2} {
			if text := SessionText(s); text == "" || strings.ContainsAny(text, " \"\\") || len(text) > 256 {
				t.Fatalf("session text %q", text)
			}
		}
		if SessionText(WitnessSession{}) != "" {
			t.Fatal("the zero session has a text")
		}
		if RecordSession(l.v) != s1 || SessionText(RecordSession(l.v)) != SessionText(s1) {
			t.Fatal("the record is not under the first session")
		}
		st, d := l.start(startRequest(l.v, headOf(l.key)), targetPtr(TargetOf(l.v)))
		l.wantStart(t, st, d, false, 0, string(assignment.ReasonSessionChanged))
		// A request bound to the live session is admitted.
		req := startRequest(l.v, headOf(l.key))
		req.Session = SessionText(s2)
		st, d = l.start(req, targetPtr(TargetOf(l.v)))
		l.wantStart(t, st, d, true, 1, "")
	})

	t.Run("StartRefusalsApply", func(t *testing.T) {
		cases := []struct {
			name     string
			sentinel error
			arrange  func(*live)
		}{
			{"inhibited", ErrInhibited, func(l *live) {
				if err := l.r.reg.Inhibit(Inhibition{Key: l.key, Reason: InhibitUnitWithoutRecord}); err != nil {
					t.Fatal(err)
				}
			}},
			{"activation", ErrActivationMiss, func(l *live) {
				l.c.SetActivation(LocalActivation{State: ActivationValid, Digest: hex64("99aabbcc")})
			}},
			{"ended", ErrUnreachable, func(l *live) {
				l.r.home.endConns()
				waitFor(t, "the connection to end", func() bool { _, ok := l.c.Session(); return !ok })
			}},
		}
		for _, c := range cases {
			t.Run(c.name, func(t *testing.T) {
				l := newLive(t, nil)
				if err := l.c.Refresh(bg); err != nil {
					t.Fatal(err)
				}
				c.arrange(l)
				want := wantReason(t, l.c.StartAllowed(l.key), c.sentinel)
				_, err := l.c.LiveSource().Snapshot(WithTarget(bg, TargetOf(l.v)))
				got := wantReason(t, err, c.sentinel)
				if got.Reason != want.Reason {
					t.Fatalf("source %q, StartAllowed %q", got.Reason, want.Reason)
				}
				st, d := l.start(startRequest(l.v, headOf(l.key)), targetPtr(TargetOf(l.v)))
				l.wantStart(t, st, d, false, 0, "live snapshot unavailable")
			})
		}
	})

	t.Run("ForkedSnapshotRefusedDuringCatchUp", func(t *testing.T) {
		l := newLive(t, nil)
		if err := l.c.Refresh(bg); err != nil {
			t.Fatal(err)
		}
		// The home answers with a snapshot at the registry's sequence but
		// with another chain hash, under the same session and a fresh view.
		seq := l.h.headSeq()
		l.h.mu.Lock()
		l.h.head = &homegate.LaunchHead{Sequence: frame.Counter(seq), ChainHash: hex64("0badf00d")}
		l.h.mu.Unlock()
		// The catch-up's first read of the registry comes after the snapshot
		// is published and before the hashes are compared: a live read then
		// must not take the forked snapshot.
		var during error
		read := false
		l.r.reg.beforeNextLaunches(func() {
			read = true
			_, during = l.c.LiveSource().Snapshot(WithTarget(bg, TargetOf(l.v)))
		})
		wantReason(t, l.c.Refresh(bg), ErrRegistryAhead)
		if !read {
			t.Fatal("the catch-up did not read the registry")
		}
		if during == nil {
			t.Fatal("a live read admitted the forked snapshot before the catch-up compared it")
		}
		wantReason(t, during, ErrRegistryBehind)
		st, d := l.start(startRequest(l.v, headOf(l.key)), targetPtr(TargetOf(l.v)))
		l.wantStart(t, st, d, false, 0, "live snapshot unavailable")
	})

	t.Run("ForkedRegistryRefused", func(t *testing.T) {
		l := newLive(t, nil)
		if err := l.c.Refresh(bg); err != nil {
			t.Fatal(err)
		}
		// The registry is put back with another record at the snapshot's
		// sequence: same sequence, another chain hash.
		fork := seal(t, tHomeKey, recSpec{Key: l.key, Seq: l.v.Sequence, RequestID: requestIDOf("fork")}.build())
		if launchrec.ChainHash(fork) == launchrec.ChainHash(l.v.Line) {
			t.Fatal("the fork is the bound record")
		}
		l.r.reg.truncate(0)
		l.r.reg.add(fork)
		_, err := l.c.LiveSource().Snapshot(WithTarget(bg, TargetOf(l.v)))
		wantReason(t, err, ErrRegistryAhead)
	})

	t.Run("ViewCannotChangeAdmission", func(t *testing.T) {
		latest := `{"sequence":"1"}`
		l := newLive(t, func(h *fakeHome) {
			h.latest = map[string]homegate.Raw{leadRole("alpha"): homegate.Raw(latest)}
		})
		if err := l.c.Refresh(bg); err != nil {
			t.Fatal(err)
		}
		v := l.c.View()
		if v.Snapshot == nil || len(v.Snapshot.Rows) != 1 || len(v.Snapshot.LatestLaunch) != 1 {
			t.Fatalf("view snapshot: %+v", v.Snapshot)
		}
		// The directory's copy is edited: a forged digest first.
		forged := hex64("deadbeef")
		v.Snapshot.Rows[0].PublicDigest = forged
		snap, err := l.c.LiveSource().Snapshot(WithTarget(bg, TargetOf(l.v)))
		if err != nil {
			t.Fatal(err)
		}
		if snap.Row.PublicDigest != hex64("1d2c3b4a") {
			t.Fatalf("the view's edit reached admission: digest %s", snap.Row.PublicDigest)
		}
		req := startRequest(l.v, headOf(l.key))
		req.PublicDigest = forged
		st, d := l.start(req, targetPtr(TargetOf(l.v)))
		l.wantStart(t, st, d, false, 0, string(assignment.ReasonDigest))
		// Then the raw bytes of the row and of the latest launch, in place.
		row := v.Snapshot.Rows[0]
		for _, raw := range [][]byte{row.Head, row.Holder, v.Snapshot.LatestLaunch[leadRole("alpha")]} {
			for i := range raw {
				raw[i] = 'x'
			}
		}
		v.Snapshot.LatestLaunch[leadRole("beta")] = homegate.Raw(latest)
		snap, err = l.c.LiveSource().Snapshot(WithTarget(bg, TargetOf(l.v)))
		if err != nil {
			t.Fatalf("after an edit of the view's bytes: %v", err)
		}
		if snap.Row.Head != headOf(l.key) || snap.Row.Holder != holderOf(l.key) {
			t.Fatalf("row %+v", snap.Row)
		}
		w := l.c.View()
		good := goodRow(t, l.key)
		if got := w.Snapshot.Rows[0]; got.PublicDigest != good.PublicDigest ||
			!bytes.Equal(got.Head, good.Head) || !bytes.Equal(got.Holder, good.Holder) {
			t.Fatalf("a later view shows the edit: %+v", got)
		}
		if len(w.Snapshot.LatestLaunch) != 1 || string(w.Snapshot.LatestLaunch[leadRole("alpha")]) != latest {
			t.Fatalf("a later view's latest launches: %v", w.Snapshot.LatestLaunch)
		}
		st, d = l.start(startRequest(l.v, headOf(l.key)), targetPtr(TargetOf(l.v)))
		l.wantStart(t, st, d, true, 1, "")
	})

	t.Run("ReadOnlyWhenCurrent", func(t *testing.T) {
		l := newLive(t, nil)
		if err := l.c.Refresh(bg); err != nil {
			t.Fatal(err)
		}
		ops, calls, dials := l.r.reg.opLog(), l.h.callList(), l.r.dialCount()
		for i := 0; i < 2; i++ {
			if _, err := l.c.LiveSource().Snapshot(WithTarget(bg, TargetOf(l.v))); err != nil {
				t.Fatal(err)
			}
		}
		st, d := l.start(startRequest(l.v, headOf(l.key)), targetPtr(TargetOf(l.v)))
		l.wantStart(t, st, d, true, 1, "")
		if !slices.Equal(l.r.reg.opLog(), ops) {
			t.Fatalf("the registry's operations changed: %v -> %v", ops, l.r.reg.opLog())
		}
		if !slices.Equal(l.h.callList(), calls) || l.r.dialCount() != dials {
			t.Fatalf("the home was called: %v -> %v", calls, l.h.callList())
		}
	})
}

// fork puts another record at the bound launch's sequence into the registry and
// returns it.
func (l *live) fork(t *testing.T) []byte {
	t.Helper()
	line := seal(t, tHomeKey, recSpec{Key: l.key, Seq: l.v.Sequence, RequestID: requestIDOf("fork")}.build())
	if launchrec.ChainHash(line) == launchrec.ChainHash(l.v.Line) {
		t.Fatal("the fork is the bound record")
	}
	l.r.reg.truncate(0)
	l.r.reg.add(line)
	return line
}

// unlockedNotices fails the test when a notice is raised under the client's
// lock: a notice sink may ask the client something.
type unlockedNotices struct {
	Notices
	t *testing.T
	c *Client
}

func (n unlockedNotices) Raise(d Disposition) {
	if !n.c.mu.TryLock() {
		n.t.Error("the notice was raised under the client's lock")
	} else {
		n.c.mu.Unlock()
	}
	n.Notices.Raise(d)
}

func TestLiveReadReportsAFork(t *testing.T) {
	read := func(l *live) error {
		_, err := l.c.LiveSource().Snapshot(WithTarget(bg, TargetOf(l.v)))
		return err
	}
	refused := func(t *testing.T, err error) {
		t.Helper()
		if e := wantReason(t, err, ErrRegistryAhead); e.Retry {
			t.Fatal("registry-ahead is not retryable")
		}
	}
	oneNotice := func(t *testing.T, l *live, after string) {
		t.Helper()
		seq := itoa(l.v.Sequence)
		want := "the registry holds launch " + seq + " but the home's log head is " + seq + ": the chain hash at the head differs"
		if got := l.r.notices.kind(DispositionRegistryAhead); len(got) != 1 || got[0].Detail != want {
			t.Fatalf("after %s: notices %+v, want one %q", after, got, want)
		}
	}
	ready := func(t *testing.T) *live {
		t.Helper()
		l := newLive(t, nil)
		if err := l.c.Refresh(bg); err != nil {
			t.Fatal(err)
		}
		l.c.cfg.Notices = unlockedNotices{l.c.cfg.Notices, t, l.c}
		return l
	}
	other := leadKey("beta")

	t.Run("the live read sees it first", func(t *testing.T) {
		l := ready(t)
		if err := l.c.StartAllowed(other); err != nil {
			t.Fatalf("before the fork: %v", err)
		}
		line := l.fork(t)
		ops, inhibited := l.r.reg.opLog(), len(l.r.reg.inhibitions())
		refused(t, read(l))
		oneNotice(t, l, "the live read")
		refused(t, read(l))
		oneNotice(t, l, "a second live read")
		refused(t, l.c.StartAllowed(other))
		oneNotice(t, l, "StartAllowed")
		refused(t, l.c.Refresh(bg))
		oneNotice(t, l, "a Refresh")
		if !slices.Equal(l.r.reg.opLog(), ops) || len(l.r.reg.inhibitions()) != inhibited || l.r.reg.count() != 1 {
			t.Fatalf("the registry was written: %v -> %v", ops, l.r.reg.opLog())
		}
		if _, err := l.c.StopRecord(l.key, l.v.Role, idOf(t, line)); err != nil {
			t.Fatalf("StopRecord: %v", err)
		}

		// The registry is put right. A Refresh passes and the state holds;
		// the launch check on a new connection ends it.
		l.r.reg.truncate(0)
		l.r.reg.add(l.v.Line)
		if err := l.c.Refresh(bg); err != nil {
			t.Fatalf("Refresh of the good registry: %v", err)
		}
		refused(t, l.c.StartAllowed(other))
		refused(t, read(l))
		if err := l.c.LaunchCheck(bg); err != nil {
			t.Fatalf("LaunchCheck: %v", err)
		}
		if err := l.c.StartAllowed(other); err != nil {
			t.Fatalf("after the launch check: %v", err)
		}
		if err := read(l); err != nil {
			t.Fatalf("a live read after the launch check: %v", err)
		}
		oneNotice(t, l, "the launch check")
	})

	t.Run("the catch-up sees it first", func(t *testing.T) {
		l := ready(t)
		l.fork(t)
		refused(t, l.c.Refresh(bg))
		oneNotice(t, l, "the catch-up")
		refused(t, read(l))
		oneNotice(t, l, "the live read")
	})
}

func currentOf(t *testing.T, c *Client) WitnessSession {
	t.Helper()
	s, ok := c.Session()
	if !ok {
		t.Fatal("no session")
	}
	return s
}

func TestSessionText(t *testing.T) {
	good := WitnessSession{SessionKeyID: "SHA256:abc/+=", Fence: 12}
	if got := SessionText(good); got != "12:SHA256:abc/+=" {
		t.Fatalf("got %q", got)
	}
	// The fence comes first, so a key id holding a colon cannot make two
	// sessions one.
	a := SessionText(WitnessSession{SessionKeyID: "1:x", Fence: 2})
	b := SessionText(WitnessSession{SessionKeyID: "x", Fence: 21})
	if a == "" || a == b {
		t.Fatalf("%q and %q", a, b)
	}
	for name, s := range map[string]WitnessSession{
		"zero":           {},
		"no fence":       {SessionKeyID: "k"},
		"no key id":      {Fence: 1},
		"a space":        {SessionKeyID: "a b", Fence: 1},
		"a quote":        {SessionKeyID: `a"b`, Fence: 1},
		"a backslash":    {SessionKeyID: `a\b`, Fence: 1},
		"a control byte": {SessionKeyID: "a\nb", Fence: 1},
		"a high byte":    {SessionKeyID: "a\x7fb", Fence: 1},
		"a non-ascii":    {SessionKeyID: "aé", Fence: 1},
		"too long":       {SessionKeyID: strings.Repeat("k", 255), Fence: 1},
	} {
		if got := SessionText(s); got != "" {
			t.Errorf("%s: %q", name, got)
		}
	}
	if got := SessionText(WitnessSession{SessionKeyID: strings.Repeat("k", 254), Fence: 1}); len(got) != 256 {
		t.Errorf("the longest form is %d bytes", len(got))
	}
}
