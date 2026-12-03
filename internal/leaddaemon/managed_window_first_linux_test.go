package leaddaemon

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"ataniq/internal/approval/controlcard"
	"ataniq/internal/clientapi"
	"ataniq/internal/controljournal"
	"ataniq/internal/deskcontrol"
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
		for _, open := range []bool{false, true} {
			f := newFirstWindowFixture(t)
			_, id := f.requestWindow()
			if open {
				f.approveWindow(id)
			}
			// The directory takes its launch from the local verified registry.
			f.x.r.reg = f.m.reg
			_, in := f.x.r.launch("alpha")
			if !open {
				firstWindowVoid(t, f, id)
				continue
			}
			f.m.desk.LaunchChanged(deskcontrol.Target(f.target), deskLaunchOf(in.Epoch, in.ID))
			if st := f.m.desk.State(f.x.r.owner()); st.Window != nil || st.LastClosed.Reason != deskcontrol.CloseNoTargets {
				t.Fatalf("foreign launch left window: %+v", st)
			}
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
