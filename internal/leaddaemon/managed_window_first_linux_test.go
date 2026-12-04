package leaddaemon

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"ataniq/internal/approval/controlcard"
	"ataniq/internal/clientapi"
	"ataniq/internal/controljournal"
	"ataniq/internal/deskcontrol"
	"ataniq/internal/leadholder/wire"
	"ataniq/internal/leadregistry"
)

func newFirstWindowFixture(t *testing.T) *windowFixture {
	t.Helper()
	r := newMRRig(t)
	r.define("alpha")
	x := newMRRun(t, r)
	w := &mrWitness{}
	w.sess.SessionKeyID, w.sess.Fence = x.home.session()
	x.cfg.Home.Witness = w
	f := composeWindowFixture(t, x, "")
	if err := f.m.home.LaunchCheck(context.Background()); err != nil {
		t.Fatal(err)
	}
	return f
}

func firstWindowForbidden(t *testing.T, r clientapi.Response) {
	t.Helper()
	if r.OK || r.Error == nil || r.Error.Code != clientapi.CodeForbidden {
		t.Fatalf("wanted forbidden: %+v", r)
	}
}

func firstWindowVoid(t *testing.T, f *windowFixture, id string) {
	t.Helper()
	res, _ := f.seat.decideCard(id, "approve")
	st := f.m.desk.State(f.x.r.owner())
	if res.State == "approved" || f.seat.showState(id) == "approved" || st.Window != nil || st.Pending != nil {
		t.Fatalf("moved target: decision %+v, desk %+v", res, st)
	}
}

func init() {
	cgCase("FirstLaunchWindowRaisesCard", func(t *testing.T) {
		f := newFirstWindowFixture(t)
		ref, id := f.requestWindow()
		shown, code := f.seat.show(id)
		c, err := controlcard.Decode(shown.Card)
		if code != "" || err != nil || c.Kind != "window" || c.Code != ref.Code || len(c.Window.Targets) != 1 || c.Window.Targets[0].Lead.Project != "alpha" || c.Window.Targets[0].Launch != nil {
			t.Fatalf("window card: %+v, %s, %v", c, code, err)
		}
		line := f.windowAuditLine("requested")
		auditField(t, line, "card_digest", shown.SHA256)
		rec, err := controljournal.Decode(append(line, '\n'))
		if err != nil || !slices.Equal(rec.Targets, []controljournal.TargetLaunch{{Target: deskcontrol.Target(f.target).JournalID()}}) {
			t.Fatalf("journal targets %+v: %v", rec.Targets, err)
		}
		f.approveWindow(id)
		w := f.m.desk.State(f.x.r.owner()).Window
		status, _ := f.status()
		if w == nil || !slices.Equal(w.Targets, []deskcontrol.TargetRef{{Target: deskcontrol.Target(f.target)}}) || status.Epoch != w.Epoch || status.OpenedRequest != ref.ID {
			t.Fatalf("open window %+v status %+v", w, status)
		}
		peer := f.opsPeer
		peer.target = ""
		reply := peer.ask("hello", "{}")
		var hello clientapi.ManagedHelloResult
		if !reply.OK || json.Unmarshal(reply.Result, &hello) != nil {
			t.Fatalf("hello: %+v", reply)
		}
		ops := hello.Capabilities[f.target]
		if !slices.Contains(ops, clientapi.OpStartRequest) || slices.Contains(ops, clientapi.OpLeadStop) {
			t.Fatalf("operations: %v", ops)
		}
	})
	cgCase("FirstLaunchWindowNeedsFreshRow", func(t *testing.T) {
		stale := func(f *windowFixture) {
			dir := *f.m.dir
			dir.snapshots = dv2Fixed{Stale: true, Reason: "home-unreachable"}
			f.m.dir = &dir
		}
		f := newFirstWindowFixture(t)
		stale(f)
		firstWindowForbidden(t, f.ask("window.request", f.params()))
		b, err := os.ReadFile(filepath.Join(f.m.cfg.ControlDir, controljournal.FileName))
		if err != nil || bytes.Contains(b, []byte(`"kind":"requested"`)) || len(f.seat.pendingIDs()) != 0 || f.m.desk.State(f.x.r.owner()).Pending != nil {
			t.Fatalf("stale request raised or recorded: %s, %v", b, err)
		}
		f = newFirstWindowFixture(t)
		_, id := f.requestWindow()
		stale(f)
		firstWindowVoid(t, f, id)
		f = newWindowFixture(t)
		f.launch = ""
		firstWindowForbidden(t, f.ask("window.request", f.params()))
		f = newFirstWindowFixture(t)
		f.launch = "launch/1/" + strings.Repeat("f", 32)
		firstWindowForbidden(t, f.ask("window.request", f.params()))
	})
	cgCase("FirstLaunchDecisionVoidWhenLaunched", func(t *testing.T) {
		f := newFirstWindowFixture(t)
		_, id := f.requestWindow()
		f.x.r.reg = f.m.reg
		f.x.r.launch("alpha")
		firstWindowVoid(t, f, id)
	})
	cgCase("FirstLaunchClosesForeignWindow", func(t *testing.T) {
		f := newStartFixture(t)
		other := f.x.r.owner()
		other.ClientID = "desk:second"
		foreign := &windowFixture{openOpsPeer(t, f.x, other), f.x, f.m, f.seat}
		foreignEpoch := f.window(other)
		if st, _ := foreign.status(); st.Epoch != foreignEpoch {
			t.Fatal("second desk has no first-launch window")
		}
		// The fixture drive records the verified launch without dispatching units.
		f.x.r.reg = f.m.reg
		f.x.desk.h.(*deskOperations).starts.drive = func(context.Context, StartGrant, StartRechecks, *deskcontrol.Admission) DriveResult {
			_, in := f.x.r.launch("alpha")
			return DriveResult{Result: resultDone, Reason: codeDevLocalRelease, Launch: wire.LaunchID{Epoch: in.Epoch, Intent: in.ID}}
		}
		card := f.card()
		f.approve(card)
		r := f.start(card, "first-launch")
		receipt, err := clientapi.DecodeDeskReceipt(r.Result, "first-launch")
		if !r.OK || err != nil || receipt.Result != resultDone || receipt.Launch == "" {
			t.Fatalf("start receipt: %s", r.Result)
		}
		starter := &windowFixture{f.p, f.x, f.m, f.seat}
		starter.launch, foreign.launch = receipt.Launch, receipt.Launch
		if st, _ := starter.status(); st.Epoch != f.epoch {
			t.Fatalf("starter lost its window: %+v", st)
		}
		if st, _ := foreign.status(); st.Epoch != 0 || f.m.desk.State(other).LastClosed.Reason != deskcontrol.CloseNoTargets {
			t.Fatalf("foreign window still open or closed for another reason: %+v", st)
		}
	})
	// The root and the seat starter run through the composition's starterDrive,
	// not the desk command's worker: its notice must close foreign windows too.
	cgCase("StarterDriveClosesForeignWindow", func(t *testing.T) {
		for _, root := range []bool{true, false} {
			name := "seat"
			if root {
				name = "root"
			}
			t.Run(name, func(t *testing.T) {
				f := newStartFixture(t)
				other := f.x.r.owner()
				other.ClientID = "desk:second"
				openOpsPeer(t, f.x, other)
				f.window(other)
				if f.m.desk.State(other).Window == nil {
					t.Fatal("second desk has no first-launch window")
				}
				// The fake drive records the verified launch without dispatching units.
				f.x.r.reg = f.m.reg
				var drove atomic.Bool
				f.m.starter.drive = f.m.starterDrive(func(context.Context, StartGrant, StartRechecks) DriveResult {
					_, in := f.x.r.launch("alpha")
					drove.Store(true)
					return DriveResult{Result: resultDone, Reason: codeDevLocalRelease, Launch: wire.LaunchID{Epoch: in.Epoch, Intent: in.ID}}
				})
				plan, err := f.m.cfg.Plan("alpha", planRoleWord)
				if err != nil {
					t.Fatal(err)
				}
				g := StartGrant{Principal: f.x.r.owner(), Root: root, Target: plan.Target, Launch: plan.Launch,
					Project: "alpha", Role: planRoleWord, Start: plan.Start, Approve: true,
					Decision: controlcard.Decision{Kind: controlcard.DecisionKindSeatStart, CardID: "starter-card", CardSHA256: strings.Repeat("ab", 32)}}
				if !root {
					g.Conn, g.Epoch = f.m.desk.State(g.Principal).Conn, f.epoch
				}
				if err := f.m.starter.Begin(g); err != nil {
					t.Fatalf("Begin: %v", err)
				}
				cgEventually(t, "the drive and its notice", func() bool {
					st := f.m.desk.State(other)
					return drove.Load() && st.Window == nil
				})
				if st := f.m.desk.State(other); st.LastClosed == nil || st.LastClosed.Reason != deskcontrol.CloseNoTargets {
					t.Fatalf("second desk closed for %+v, want %q", st.LastClosed, deskcontrol.CloseNoTargets)
				}
			})
		}
	})
	cgCase("FirstLaunchWindowStopNotOffered", func(t *testing.T) {
		f := newFirstWindowFixture(t)
		_, id := f.requestWindow()
		f.approveWindow(id)
		s, _ := f.status()
		firstWindowForbidden(t, f.ask("lead.stop", f.stopParams("stop", s.Epoch)))
		firstWindowForbidden(t, f.ask("lead.brake-stop", f.stopParams("brake", 0)))
		if _, calls := f.x.broker.counts(); len(calls) != 0 {
			t.Fatalf("launcher calls: %v", calls)
		}
	})
	cgCase("FirstLaunchWindowAllowsStartCard", func(t *testing.T) {
		s := newStartFixture(t)
		f := &windowFixture{s.p, s.x, s.m, s.seat}
		// Discard the start fixture's pre-authorized window. The epoch used below
		// must come from the desktop request and a verified window card.
		if r := f.ask("window.close", "{}"); !r.OK {
			t.Fatalf("close: %+v", r)
		}
		f.seat.svc.cfg.Leads = managedLeads{f.m}
		_, id := f.requestWindow()
		f.approveWindow(id)
		st, _ := f.status()
		if st.Epoch == 0 || st.Epoch == s.epoch {
			t.Fatal("window did not open a new epoch")
		}
		s.epoch = st.Epoch
		id = s.card()
		card, _ := s.pendingStartCard(id)
		st, _ = f.status()
		if card.Start.Supersedes != nil || st.PendingID != id || st.ShortCode != card.Code {
			t.Fatalf("pending first start: %+v %+v", card, st)
		}
		firstWindowForbidden(t, s.start(id, "before-seat"))
		if len(s.home.calls) != 0 {
			t.Fatal("first start reached home without its decision")
		}
	})
}

// The registry can advance before the admitted start rebinds its window.
func TestDeskWindowBeforeRebind(t *testing.T) {
	f := newWindowFixture(t)
	_, id := f.requestWindow()
	f.approveWindow(id)
	f.x.r.reg = f.m.reg
	first, err := f.m.reg.Get(mrRole(t, "alpha"))
	if err != nil {
		t.Fatal(err)
	}
	f.x.r.outcome("alpha", *first.Intent, leadregistry.OutcomeAbandoned, leadregistry.OutcomeReasonWindowClosed)
	_, next := f.x.r.launch("alpha")
	heldLaunch := f.launch
	f.launch = "launch/" + string(deskLaunchOf(next.Epoch, next.ID))
	st, _ := f.status()
	if st.WindowLaunch == nil || *st.WindowLaunch != heldLaunch {
		t.Errorf("status lost held launch %q: %+v", heldLaunch, st)
	}
	if st.Epoch != 0 || st.OpenedRequest != "" || st.ExpiresAt != nil {
		t.Errorf("replacement inherited opening: %+v", st)
	}
	peer := f.opsPeer
	peer.target = ""
	res := peer.ask("hello", "{}")
	var hello clientapi.ManagedHelloResult
	if !res.OK || json.Unmarshal(res.Result, &hello) != nil {
		t.Fatal(res)
	}
	for _, op := range []string{clientapi.OpLeadStop, clientapi.OpStartRequest, clientapi.OpLeadStart} {
		if slices.Contains(hello.Capabilities[f.target], op) {
			t.Errorf("replacement offered %s", op)
		}
	}
}

func TestDeskStatusAcrossStartDecision(t *testing.T) {
	f := newStartFixture(t)
	w := &windowFixture{f.p, f.x, f.m, f.seat}
	first := f.card()
	f.approve(first)
	f.clock.Advance(deskcontrol.DefaultStartRequestSpacing)
	f.seat.clk.advance(deskcontrol.DefaultStartRequestSpacing)
	second := f.card()
	pending, _ := w.status()
	if pending.WindowLaunch == nil || *pending.WindowLaunch != w.launch || pending.PendingID != second || pending.ApprovedCardID != first {
		t.Fatalf("owned launch with older grant and newer card: %+v", pending)
	}

	// Read over the desk connection while the verified seat decision has
	// claimed the card but its normal decider has yet to store the grant.
	cards := f.seat.svc
	cards.mu.Lock()
	card := cards.cards[second]
	decide := card.decider
	card.decider = func(approve bool, d controlcard.Decision, at time.Time) error {
		reply := w.ask("window.status", `{"v":1,"launch":""}`)
		if reply.OK || reply.Error == nil || reply.Error.Code != clientapi.CodeForbidden {
			t.Errorf("deciding status did not defer: %s (%+v)", reply.Result, reply.Error)
		}
		return decide(approve, d, at)
	}
	cards.mu.Unlock()
	f.approve(second)
	latest, _ := w.status()
	if latest.ApprovedCardID != second || latest.PendingID != "" || latest.GrantExpiresAt == nil {
		t.Fatalf("latest of two live approvals: %+v", latest)
	}

	// Replay the other read order: status sampled the pending card before
	// the seat decided and now reads the grant from the settled store.
	h := f.x.desk.h.(*deskOperations)
	p := f.x.r.owner()
	ref := deskcontrol.TargetRef{Target: deskcontrol.Target(w.target)}
	now, wall := h.replyTime()
	h.projectStartGrant(&pending, p, f.m.desk.State(p).Conn, ref, now, wall)
	if pending.ApprovedCardID != second || pending.PendingID != "" || pending.ShortCode != "" || pending.PendingExpiresAt != nil {
		t.Errorf("crossed reads retained pending evidence: %+v", pending)
	}
}

func TestDeskHelloAfterFirstLaunchRowGoesStale(t *testing.T) {
	f := newStartFixture(t)
	f.approve(f.card())
	peer := f.p
	peer.target = ""
	check := func(fresh bool) {
		t.Helper()
		r := peer.ask("hello", "{}")
		var hello clientapi.ManagedHelloResult
		if !r.OK || json.Unmarshal(r.Result, &hello) != nil {
			t.Fatal(r)
		}
		ops := hello.Capabilities[f.p.target]
		if !slices.Contains(ops, clientapi.OpWindowStatus) {
			t.Fatalf("missing target: %v", ops)
		}
		for _, op := range []string{clientapi.OpStartRequest, clientapi.OpLeadStart} {
			if slices.Contains(ops, op) != fresh {
				t.Errorf("fresh %t: hello offered %v", fresh, ops)
			}
		}
	}
	check(true)
	dir := *f.m.dir
	dir.snapshots = dv2Fixed{Stale: true, Reason: "home-unreachable"}
	f.m.dir = &dir
	check(false)
}
