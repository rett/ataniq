package leaddaemon

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"testing"
	"time"

	"ataniq/internal/approval/controlcard"
	"ataniq/internal/approval/record"
	"ataniq/internal/clientapi"
	"ataniq/internal/controljournal"
	"ataniq/internal/deskcontrol"
	"ataniq/internal/homegate"
	"ataniq/internal/leadregistry"
	"ataniq/internal/leadrole"
	"ataniq/internal/leadunit"
	"ataniq/internal/seatgate"
)

type unavailableWindowLead struct{ ControlLeads }

type delayedSnapshot struct {
	directorySnapshots
	advance func()
}

func (s delayedSnapshot) DirectorySnapshot() DirectorySnapshot {
	s.advance()
	return s.directorySnapshots.DirectorySnapshot()
}

func (unavailableWindowLead) Lead(deskcontrol.Target) (controlcard.Lead, bool) {
	return controlcard.Lead{}, false
}

type windowFixture struct {
	opsPeer
	x    *mrRun
	m    *managedDaemon
	seat *cgRig
}

func newWindowFixture(t *testing.T) *windowFixture {
	t.Helper()
	r := newControlRig(t)
	r.define("alpha")
	_, in := r.requested("alpha")
	return composeWindowFixture(t, newMRRun(t, r), fmt.Sprintf("launch/%d/%s", in.Epoch, in.ID))
}

// composeWindowFixture composes the desk over alpha's row, whose launch is
// launch, and over the row of each project of more.
func composeWindowFixture(t *testing.T, x *mrRun, launch string, more ...string) *windowFixture {
	t.Helper()
	r := x.r
	x.cfg.Clock = leadunit.NewFakeClock(cgStart)
	x.home.rows = []homegate.SnapshotRow{mrRow(t, r, "alpha")}
	for _, project := range more {
		x.home.rows = append(x.home.rows, mrRow(t, r, project))
	}
	m := composeDeskFixture(t, x)
	seat := newCGRig(t)
	seat.svc.cfg.Desk = m.desk
	seat.svc.cfg.Leads = managedLeads{m}
	seat.svc.cfg.Desks = []ControlDeskName{{Principal: r.owner(), Account: "desk-account"}}
	m.cards.Store(seat.svc)
	seat.seatUp()
	p := openOpsPeer(t, x, r.owner())
	p.launch = launch
	return &windowFixture{p, x, m, seat}
}

func (f *windowFixture) params() string {
	return fmt.Sprintf(`{"targets":[{"target":%q,"launch_id":%q}],"ops":["stop","start"],"nonce":%q}`, f.target, f.launch, cgNonce)
}

func (f *windowFixture) requestWindow() (clientapi.DeskCard, string) {
	f.t.Helper()
	r := f.ask("window.request", f.params())
	ref, err := clientapi.DecodeDeskCard("window.request", r.Result)
	if !r.OK || err != nil {
		f.t.Fatalf("window.request = %+v, %v", r, err)
	}
	ids := f.seat.pendingIDs()
	if len(ids) != 1 {
		f.t.Fatalf("pending seat cards = %v", ids)
	}
	return ref, ids[0]
}

func (f *windowFixture) approveWindow(id string) {
	f.t.Helper()
	result, code := f.seat.decideCard(id, "approve")
	if code != "" || result.State != "approved" {
		f.t.Fatalf("seat decision = %+v, %s", result, code)
	}
}

func (f *windowFixture) status() (clientapi.DeskWindowStatus, map[string]json.RawMessage) {
	f.t.Helper()
	r := f.ask("window.status", fmt.Sprintf(`{"v":1,"launch":%q}`, f.launch))
	s, err := clientapi.DecodeDeskWindowStatus(r.Result, f.target, f.launch)
	var fields map[string]json.RawMessage
	if !r.OK || err != nil || json.Unmarshal(r.Result, &fields) != nil {
		f.t.Fatalf("window.status = %+v, %v", r, err)
	}
	return s, fields
}

func TestPendingExpiryAfterClockStep(t *testing.T) {
	asked := time.Now()
	deadline := asked.Add(5 * time.Minute)
	elapsedNow := asked.Add(2 * time.Minute)
	for _, step := range []time.Duration{-time.Hour, time.Hour} {
		wallNow := elapsedNow.Round(0).Add(step)
		got := pendingExpiry(deadline, elapsedNow, wallNow)
		if want := wallNow.Add(3 * time.Minute); !got.Equal(want) {
			t.Errorf("wall step %v: pending expiry %v, want %v", step, got, want)
		}
	}
}

func TestPendingExpiryInReplies(t *testing.T) {
	// Move only the wall reading used to serialize each reply. The desk and
	// the seat continue to measure the card's lifetime on the fixture clock.
	stepWall := func(x *mrRun, step time.Duration) {
		x.desk.h.(*deskOperations).replyTime = func() (time.Time, time.Time) {
			now := x.cfg.Clock.Now()
			return now, now.Add(step)
		}
	}
	t.Run("window", func(t *testing.T) {
		f := newWindowFixture(t)
		stepWall(f.x, time.Hour)
		ref, _ := f.requestWindow()
		deadline := f.m.desk.State(f.x.r.owner()).Pending.ExpiresAt
		if want := deadline.Add(time.Hour); !ref.Expires.Equal(want) {
			t.Errorf("request expiry = %v, want %v", ref.Expires, want)
		}
		remaining := deadline.Sub(f.x.cfg.Clock.Now())
		if ref.Remaining != remaining || remaining <= 0 {
			t.Errorf("request remaining = %v, want %v", ref.Remaining, remaining)
		}
		stepWall(f.x, -time.Hour)
		s, _ := f.status()
		if s.PendingRemaining == nil || *s.PendingRemaining != remaining {
			t.Errorf("status remaining = %v, want %v", s.PendingRemaining, remaining)
		}
		if want := deadline.Add(-time.Hour); s.PendingExpiresAt == nil || !s.PendingExpiresAt.Equal(want) {
			t.Errorf("pending window expiry = %v, want %v", s.PendingExpiresAt, want)
		}
	})
	t.Run("start", func(t *testing.T) {
		f := newStartFixture(t)
		stepWall(f.x, time.Hour)
		reply := f.request()
		card, err := clientapi.DecodeDeskCard(clientapi.OpStartRequest, reply.Result)
		want := cgStart.Add(cgStartLife + time.Hour)
		if !reply.OK || err != nil || !card.Expires.Equal(want) {
			t.Fatalf("first start card expiry = %v, want %v (error %v)", card.Expires, want, err)
		}
		res := f.p.ask("window.status", `{"v":1,"launch":""}`)
		s, err := clientapi.DecodeDeskWindowStatus(res.Result, f.p.target, "")
		if !res.OK || err != nil {
			t.Fatalf("status = %+v, %v", res, err)
		}
		if s.PendingExpiresAt == nil || !s.PendingExpiresAt.Equal(want) {
			t.Errorf("pending start expiry = %v, want %v", s.PendingExpiresAt, want)
		}
		f.seat.svc.replyTime = f.x.desk.h.(*deskOperations).replyTime
		pending := f.seat.state().Pending
		if len(pending) != 1 || pending[0].ID != card.ID || pending[0].ExpiresAt != record.FormatTime(want) {
			t.Errorf("seat pending = %+v, want card %s expiring at %v", pending, card.ID, want)
		}
		shown, code := f.seat.show(card.ID)
		if code != "" || shown.State != cgPending || shown.ExpiresAt != record.FormatTime(want) {
			t.Errorf("seat show: state %s, expiry %s, code %s, want pending until %v", shown.State, shown.ExpiresAt, code, want)
		}
	})
}

func TestDeskWindowExpiryAfterClockStep(t *testing.T) {
	open := time.Now()
	w := &deskcontrol.Window{AbsoluteDeadline: open.Add(8 * time.Hour)}
	for _, tc := range []struct {
		name                              string
		elapsed, wall, idleLeft, wantLeft time.Duration
	}{
		{"forward to signed close", 5 * time.Minute, 8*time.Hour - time.Minute, 30 * time.Minute, time.Minute},
		{"backward near elapsed limit", 8*time.Hour - time.Minute, 2 * time.Hour, 30 * time.Minute, time.Minute},
		{"backward near idle limit", 10 * time.Minute, -time.Hour, 20 * time.Minute, 20 * time.Minute},
	} {
		t.Run(tc.name, func(t *testing.T) {
			elapsedNow := open.Add(tc.elapsed)
			wallNow := open.Round(0).Add(tc.wall)
			w.IdleDeadline = elapsedNow.Add(tc.idleLeft)
			if got := windowStatusExpiry(w, elapsedNow, wallNow); !got.Equal(wallNow.Add(tc.wantLeft)) {
				t.Fatalf("expires_at %v, want %v", got, wallNow.Add(tc.wantLeft))
			}
		})
	}
}

func init() {
	cgCase("WindowExpiresDuringDirectoryRead", func(t *testing.T) {
		for _, op := range []string{"stop", "renew"} {
			t.Run(op, func(t *testing.T) {
				f := newWindowFixture(t)
				_, id := f.requestWindow()
				f.approveWindow(id)
				p := f.x.r.owner()
				st := f.m.desk.State(p)
				clock := f.m.Clock.(*leadunit.FakeClock)
				var renewal deskcontrol.RequestInfo
				delay := st.Window.AbsoluteDeadline.Sub(clock.Now())
				if op == "renew" {
					clock.Advance(st.Window.IdleDeadline.Sub(clock.Now()) - time.Second)
					var err error
					renewal, err = f.m.desk.RenewRequest(p, st.Conn, deskcontrol.RenewRequest{Nonce: cgNonce})
					if err != nil {
						t.Fatal(err)
					}
					delay = time.Second
				}
				// The capability handler retains its own directory. Delay the
				// desk's lookup under its mutex, after the initial expiry check.
				dir := *f.m.dir
				dir.snapshots = delayedSnapshot{dir.snapshots, func() { clock.Advance(delay) }}
				f.m.dir = &dir
				if op == "renew" {
					out, err := f.m.desk.DecideVerified(renewal.ID, true, fixtureDecision)
					if !errors.Is(err, deskcontrol.ErrVoid) || out.Approved || f.m.desk.State(p).Window != nil {
						t.Fatalf("renewal after previous window expired: %+v, %v", out, err)
					}
					return
				}
				const command = "late-stop"
				reply := f.ask("lead.stop", f.stopParams(command, st.Window.Epoch))
				_, admitted := f.m.journal.Lookup(controljournal.Principal(p), command)
				_, calls := f.x.broker.counts()
				if reply.OK || admitted || len(calls) != 0 || f.m.desk.State(p).Window != nil {
					t.Fatalf("late stop: receipt %+v, admitted %t, launcher calls %v", reply, admitted, calls)
				}
			})
		}
	})
	cgCase("WindowRequestRaisesCard", func(t *testing.T) {
		f := newWindowFixture(t)
		ref, id := f.requestWindow()
		shown, refusal := f.seat.show(id)
		card, err := controlcard.Decode(shown.Card)
		if refusal != "" || err != nil || card.Kind != "window" || card.Code != ref.Code || card.ID == ref.ID ||
			card.Desk.Conn.Nonce != cgNonce || len(card.Window.Targets) != 1 || card.Window.Targets[0].Lead.Project != "alpha" ||
			!slices.Equal(card.Window.Ops, []string{"stop", "start"}) {
			t.Fatalf("seat card = %+v, %v", card, err)
		}
		st := f.m.desk.State(f.x.r.owner())
		if st.Window != nil || st.Pending.ID != deskcontrol.RequestID(ref.ID) || !st.Pending.ExpiresAt.Equal(ref.Expires) {
			t.Fatalf("request opened or changed: %+v", st)
		}
	})
	cgCase("WindowEndsBySignedDeadline", func(t *testing.T) {
		f := newWindowFixture(t)
		clock := f.m.Clock.(*leadunit.FakeClock)
		clock.Advance(850 * time.Millisecond)
		_, id := f.requestWindow()
		shown, refusal := f.seat.show(id)
		card, err := controlcard.Decode(shown.Card)
		if refusal != "" || err != nil {
			t.Fatalf("window card: %s, %v", refusal, err)
		}
		closes, err := time.Parse(time.RFC3339, card.Window.ClosesBy)
		if err != nil {
			t.Fatal(err)
		}
		clock.Advance(4 * time.Minute)
		f.seat.clk.advance(4 * time.Minute)
		f.approveWindow(id)
		if got := f.m.desk.State(f.x.r.owner()).Window.AbsoluteDeadline; !got.Equal(closes) {
			t.Fatalf("installed deadline %v, signed deadline %v", got, closes)
		}
	})
	cgCase("WindowStatusShowsState", func(t *testing.T) {
		f := newWindowFixture(t)
		s, fields := f.status()
		if s.Epoch != 0 || s.PendingID != "" || s.Coordinators == nil || *s.Coordinators != 0 || fields["dialog_waiting"] != nil {
			t.Fatalf("initial status = %s", fields)
		}
		if f.ask("window.status", `{"v":1,"launch":""}`).OK {
			t.Fatal("stale row accepted")
		}
		ref, id := f.requestWindow()
		s, fields = f.status()
		if s.Epoch != 0 || s.PendingID != ref.ID || string(fields["short_code"]) != fmt.Sprintf("%q", ref.Code) {
			t.Fatalf("pending status = %s", fields)
		}
		f.approveWindow(id)
		s, fields = f.status()
		var expires time.Time
		if s.Epoch == 0 || s.OpenedRequest != ref.ID || s.PendingID != "" || fields["short_code"] != nil ||
			json.Unmarshal(fields["expires_at"], &expires) != nil || !expires.Equal(cgStart.Add(30*time.Minute)) {
			t.Fatalf("open status = %s", fields)
		}
	})
	cgCase("RevocationReceiptWithBrokenJournal", func(t *testing.T) {
		t.Run("close without window", func(t *testing.T) {
			f := newWindowFixture(t)
			f.m.journal.Break()
			r := f.ask("window.close", "{}")
			var receipt clientapi.RevocationReceipt
			if !r.OK || json.Unmarshal(r.Result, &receipt) != nil || receipt.Effect != "closed" || receipt.Journal != "unavailable" {
				t.Fatalf("close without a window: %+v", r)
			}
		})
		for op, effect := range map[string]string{"window.close": "closed", "desk.lock": "locked"} {
			t.Run(op, func(t *testing.T) {
				f := newWindowFixture(t)
				_, id := f.requestWindow()
				f.approveWindow(id)
				f.m.journal.Break()
				r := f.ask(op, "{}")
				var receipt struct{ Effect, Journal string }
				st := f.m.desk.State(f.x.r.owner())
				if !r.OK || json.Unmarshal(r.Result, &receipt) != nil || receipt.Effect != effect || receipt.Journal != "unavailable" ||
					st.Window != nil || st.Locked != (op == "desk.lock") {
					t.Fatalf("applied %s: reply %+v, error %+v, locked %t, window open %t", op, r, r.Error, st.Locked, st.Window != nil)
				}
			})
		}
	})
	cgCase("WindowCloseEndsControl", func(t *testing.T) {
		f := newWindowFixture(t)
		_, id := f.requestWindow()
		f.approveWindow(id)
		s, _ := f.status()
		if !f.ask("window.close", "{}").OK {
			t.Fatal("console close refused")
		}
		st := f.m.desk.State(f.x.r.owner())
		if st.Window != nil || !st.HasConn || st.Locked || st.LastClosed.Reason != deskcontrol.CloseConsole ||
			f.ask("lead.stop", f.stopParams("after-close", s.Epoch)).OK {
			t.Fatalf("after close = %+v", st)
		}
	})
	cgCase("DeskLockClosesWindow", func(t *testing.T) {
		f := newWindowFixture(t)
		_, id := f.requestWindow()
		f.approveWindow(id)
		r := f.ask("desk.lock", "{}")
		if !r.OK || !strings.Contains(string(r.Result), `"effect":"locked"`) {
			t.Fatalf("lock receipt: %+v", r)
		}
		if line, err := f.br.ReadString('\n'); err != io.EOF || line != "" {
			t.Fatalf("lock left stream open: %q, %v", line, err)
		}
		st := f.m.desk.State(f.x.r.owner())
		if st.HasConn || st.Window != nil || !st.Locked || st.BrakeOff || st.LastClosed.Reason != deskcontrol.CloseLock {
			t.Fatalf("after lock = %+v", st)
		}
		p := openOpsPeer(t, f.x, f.x.r.owner())
		if p.ask("window.request", f.params()).OK {
			t.Fatal("reconnect bypassed lock")
		}
	})
	cgCase("OneOutstandingWindowRequest", func(t *testing.T) {
		f := newWindowFixture(t)
		first, old := f.requestWindow()
		second, next := f.requestWindow()
		if first.ID == second.ID || old == next || f.seat.showState(old) != "withdrawn" {
			t.Fatal("old request survived replacement")
		}
		if _, code := f.seat.decideCard(old, "approve"); code == "" {
			t.Fatal("replaced card decided")
		}
		for i := 2; i < 6; i++ {
			second, next = f.requestWindow()
		}
		if f.ask("window.request", f.params()).OK {
			t.Fatal("seventh request raised a card")
		}
		if s, _ := f.status(); s.PendingID != second.ID || f.seat.showState(next) != "pending" {
			t.Fatal("rate refusal changed pending card")
		}
		if !f.ask("window.close", "{}").OK || f.seat.showState(next) != "withdrawn" {
			t.Fatal("close kept pending request")
		}
	})
	cgCase("WindowRequestFailureLeavesNoCard", func(t *testing.T) {
		f := newWindowFixture(t)
		f.seat.svc.PeerUp(seatgate.Peer{Fingerprint: f.seat.seatID.Fingerprint()}, false)
		if r := f.ask("window.request", f.params()); r.OK || r.Error.Code != "seat-unreachable" {
			t.Fatalf("seat down = %+v", r)
		}
		f.seat.seatUp()
		// A store failure after the desk takes the request must withdraw
		// exactly that request. The normal seat directory cannot raise it later.
		leads := f.seat.svc.cfg.Leads
		f.seat.svc.cfg.Leads = unavailableWindowLead{leads}
		for range deskcontrol.DefaultRequestsPerHour {
			if f.ask("window.request", f.params()).OK {
				t.Fatal("raised an unnameable card")
			}
		}
		f.seat.svc.cfg.Leads = leads
		if s, _ := f.status(); s.PendingID != "" {
			t.Fatal("failed raise left request pending")
		}
		if r := f.ask("window.request", f.params()); r.OK || r.Error.Code != clientapi.CodeForbidden || len(f.seat.pendingIDs()) != 0 {
			t.Fatalf("seventh request after failed raises: %+v", r)
		}
		f.m.Clock.(*leadunit.FakeClock).Advance(time.Hour)
		f.seat.clk.advance(time.Hour)
		f.requestWindow() // the failed requests have left the rolling hour
		if !f.ask("window.close", "{}").OK {
			t.Fatal("close refused")
		}
		f.m.journal.Break()
		if f.ask("window.request", f.params()).OK || len(f.seat.pendingIDs()) != 0 || f.m.desk.State(f.x.r.owner()).Pending != nil {
			t.Fatal("request survived a failed journal append")
		}
	})
	cgCase("WindowStatusTracksStartCard", func(t *testing.T) {
		f := newStartFixture(t)
		id := f.card()
		status := func() clientapi.DeskWindowStatus {
			res := f.p.ask("window.status", `{"v":1,"launch":""}`)
			s, err := clientapi.DecodeDeskWindowStatus(res.Result, f.p.target, "")
			if !res.OK || err != nil {
				t.Fatalf("status = %+v, %v", res, err)
			}
			return s
		}
		s := status()
		if s.PendingID != id || s.ShortCode == "" || s.PendingExpiresAt == nil {
			t.Fatalf("pending start = %+v", s)
		}
		f.approve(id)
		reply := f.p.ask("window.status", `{"v":1,"launch":""}`)
		var grant struct {
			ID      string    `json:"approved_card_id"`
			Expires time.Time `json:"grant_expires_at"`
		}
		if json.Unmarshal(reply.Result, &grant) != nil || grant.ID != id || !grant.Expires.Equal(cgStart.Add(startGrantLife)) {
			t.Errorf("status lacks exact grant and expiry: %s", reply.Result)
		}
		if s := status(); s.PendingID != "" || s.ShortCode != "" || s.Epoch != f.epoch {
			t.Fatalf("approved start = %+v", s)
		}
	})
	cgCase("DirectoryStopCountNamesLaunch", func(t *testing.T) {
		h, fixture := newDirectoryFixture(t)
		parent := fixture.entry(t, "alpha")
		co, err := leadrole.Coordinator("alpha", "build")
		if err != nil {
			t.Fatal(err)
		}
		entry := leadregistry.Entry{Role: co, Manager: leadregistry.ManagerAtaniq, Epoch: 1, Intent: &leadregistry.Intent{ParentEpoch: parent.Intent.Epoch, ParentIntent: parent.Intent.ID}}
		fixture.entries = append(fixture.entries, entry)
		stream := openDirectoryStream(t, h)
		rows := stream.list(t)
		if rows[0].ProjectID != "alpha" || rows[0].Coordinators == nil || *rows[0].Coordinators != 1 {
			t.Fatalf("count = %+v", rows)
		}
		entry.Intent.ParentEpoch++
		fixture.revision++
		rows = openDirectoryStream(t, h).list(t)
		if rows[0].Coordinators != nil {
			t.Fatalf("misattributed a coordinator to the current launch: %+v", rows[0])
		}
	})
	cgCase("ViewTierCannotControl", func(t *testing.T) {
		f := newWindowFixture(t)
		for _, bad := range []string{
			strings.Replace(f.params(), `"stop"`, `"send"`, 1),
			strings.Replace(f.params(), `"launch_id"`, `"Launch_ID"`, 1),
			strings.Replace(f.params(), f.launch, "", 1),
			strings.Replace(f.params(), `"ops":`, `"ops":[], "ops":`, 1),
		} {
			if f.ask("window.request", bad).OK {
				t.Fatalf("accepted %s", bad)
			}
		}
		_, id := f.requestWindow()
		if f.ask("lead.stop", f.stopParams("premature", 1)).OK || f.ask("lead.start-request", fmt.Sprintf(`{"v":1,"launch":%q,"window_epoch":1,"nonce":%q}`, f.launch, cgNonce)).OK {
			t.Fatal("pending card gave control")
		}
		res, code := f.seat.decideCard(id, "deny")
		if code != "" || res.State != "denied" {
			t.Fatalf("deny = %+v, %s", res, code)
		}
		if s, _ := f.status(); s.Epoch != 0 || s.PendingID != "" {
			t.Fatal("denial gave control or kept card")
		}
	})
}
