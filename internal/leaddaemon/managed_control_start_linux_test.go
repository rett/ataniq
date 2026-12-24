package leaddaemon

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"ataniq/internal/approval/controlcard"
	"ataniq/internal/assignment/launchrec"
	"ataniq/internal/clientapi"
	"ataniq/internal/controljournal"
	"ataniq/internal/deskcontrol"
	"ataniq/internal/homeclient"
	"ataniq/internal/homegate"
	"ataniq/internal/leadholder/wire"
	"ataniq/internal/leadregistry"
	"ataniq/internal/leadrole"
	"ataniq/internal/leadunit"
)

// bindCapture is the home's bind endpoint. Capture the exact request built
// by the real lifecycle, then refuse it before any launcher call is possible.
type bindCapture struct {
	*homeclient.Client
	calls     chan homeclient.BindRequest
	hold      chan struct{}
	reply     func(homeclient.BindRequest) (launchrec.Verified, error)
	transport *homeclient.Client
}

func (c *bindCapture) Bind(ctx context.Context, r homeclient.BindRequest) (launchrec.Verified, error) {
	c.calls <- r
	if c.transport != nil {
		return c.transport.Bind(ctx, r)
	}
	if c.hold != nil {
		select {
		case <-c.hold:
		case <-ctx.Done():
		}
	}
	if c.reply != nil {
		return c.reply(r)
	}
	return launchrec.Verified{}, errors.New("fixture home refused the bind")
}

type startFixture struct {
	x           *mrRun
	m           *managedDaemon
	p           opsPeer
	clock       *leadunit.FakeClock
	seat        *cgRig
	home        *bindCapture
	drive       *managedDrive
	changed     atomic.Bool
	beforePlan  func()
	registryNow func() time.Time
	epoch       uint64
}

func newStartFixture(t *testing.T, extraProjects ...string) *startFixture {
	t.Helper()
	return newStartFixtureWith(t, nil, extraProjects...)
}

func newStartFixtureWith(t *testing.T, before func(*mrRun), extraProjects ...string) *startFixture {
	t.Helper()
	r := newControlRig(t)
	r.define("alpha")
	for _, project := range extraProjects {
		r.define(project)
	}
	x := newMRRun(t, r)
	f := newStartHarness(t, x)
	x.home.rows = []homegate.SnapshotRow{mrRow(t, r, "alpha")}
	for _, project := range extraProjects {
		x.home.rows = append(x.home.rows, mrRow(t, r, project))
	}
	x.cfg.Plan = func(project, role string) (StartPlan, error) {
		if f.beforePlan != nil {
			f.beforePlan()
		}
		start := cgStartBlock()
		start.Key = controlcard.Key{Home: r.id.Authority, Project: project, Role: role}
		start.Role, start.Head.Generation, start.Head.BindingID, start.ProfileDigest = project+"/"+role, "1", "bind-"+project, mrProfile().Digest()
		if f.changed.Load() {
			start.Budget = "changed"
		}
		return StartPlan{Project: project, Role: role, Target: r.target(project), Start: start}, nil
	}
	if before != nil {
		before(x)
	}
	f.compose(t)
	f.openWindow(t, "alpha")
	return f
}

// newStartHarness supplies the same clock, verified home session and desk/seat
// to tests that seed registry entries and to the first-start test that cannot.
func newStartHarness(t *testing.T, x *mrRun) *startFixture {
	t.Helper()
	f := &startFixture{x: x, seat: newCGRig(t), clock: leadunit.NewFakeClock(cgStart)}
	x.cfg.Clock = f.clock
	f.registryNow = f.clock.Now
	open := x.cfg.OpenRegistry
	x.cfg.OpenRegistry = func(dir string, opts leadregistry.Options, pins leadregistry.HomePins) (*leadregistry.Registry, error) {
		opts.Now = func() time.Time { return f.registryNow() }
		return open(dir, opts, pins)
	}
	x.cfg.RootRecheck = func(context.Context, StartGrant) error { return nil }
	w := &mrWitness{}
	w.sess.SessionKeyID, w.sess.Fence = x.home.session()
	x.cfg.Home.Witness = w
	return f
}

func (f *startFixture) compose(t *testing.T) {
	t.Helper()
	x, r := f.x, f.x.r
	m := composeDeskFixture(t, x)
	f.m = m
	if err := m.home.LaunchCheck(context.Background()); err != nil {
		t.Fatal(err)
	}
	f.home = &bindCapture{Client: m.home, calls: make(chan homeclient.BindRequest, 8)}
	ctl, err := managedController(m.reg, launcherFuncs(m.launch), f.home, mrAccept{}, f.clock)
	if err != nil {
		t.Fatal(err)
	}
	d := newManagedDrive(&managedDrive{reg: m.reg, life: ctl, secrets: newLaunchSecrets(nil), clock: f.clock, snapshot: func() *homegate.SnapshotBody { return m.home.View().Snapshot }, ptrace: func() ([]byte, error) { return []byte("2"), nil }, vsock: vsockLocal})
	f.drive = d
	// The control operation tests supply their own policy judgment.
	if h, ok := x.desk.h.(interface{ setStartFixture(*managedDrive) }); ok {
		h.setStartFixture(d)
	}
	// The fixture phone performs its normal challenge and passkey assertion
	// against the cards of these actual control connections.
	svc := f.seat.svc
	svc.cfg.Desk = m.desk
	svc.cfg.Desks = []ControlDeskName{{Principal: r.owner(), Account: "desk-account"}}
	m.cards.Store(svc)
	f.seat.seatUp()
}

func (f *startFixture) openWindow(t *testing.T, project string) {
	t.Helper()
	x, r := f.x, f.x.r
	f.p = openOpsPeer(t, x, r.owner())
	f.p.target = string(r.target(project))
	f.epoch = f.window(r.owner())
}

func (f *startFixture) window(p clientapi.Principal) uint64 {
	t := f.p.t
	st := f.m.desk.State(p)
	info, err := f.m.desk.Request(p, st.Conn, deskcontrol.WindowRequest{Ops: []deskcontrol.Op{deskcontrol.OpStart}, Targets: f.m.targetsOf(p), Nonce: cgNonce})
	if err != nil {
		t.Fatal(err)
	}
	w, err := f.m.desk.DecideVerified(info.ID, true, fixtureDecision)
	if err != nil {
		t.Fatal(err)
	}
	return w.Window.Epoch
}

func (f *startFixture) request() clientapi.Response {
	return f.p.ask("lead.start-request", fmt.Sprintf(`{"v":1,"nonce":%q,"window_epoch":%d,"launch":""}`, cgNonce, f.epoch))
}
func (f *startFixture) card() string {
	t := f.p.t
	t.Helper()
	r := f.request()
	var ref struct {
		ID   string `json:"card_id"`
		Code string `json:"short_code"`
	}
	if !r.OK || json.Unmarshal(r.Result, &ref) != nil || ref.ID == "" || ref.Code == "" {
		t.Fatalf("start-request = %+v (%+v)", r, r.Error)
	}
	return ref.ID
}
func (f *startFixture) approve(id string) {
	f.p.t.Helper()
	if res, code := f.seat.decideCard(id, "approve"); code != "" || res.State != "approved" {
		f.p.t.Fatalf("seat decision: %s %+v", code, res)
	}
}
func startParams(id, card string, epoch uint64) string {
	return fmt.Sprintf(`{"v":1,"launch":"","window_epoch":%d,"command_id":%q,"card_id":%q}`, epoch, id, card)
}
func (f *startFixture) start(card, id string) clientapi.Response {
	return f.p.ask("lead.start", startParams(id, card, f.epoch))
}
func (f *startFixture) bind() homeclient.BindRequest {
	f.p.t.Helper()
	select {
	case r := <-f.home.calls:
		return r
	default:
		f.p.t.Fatal("no bind reached the fake home")
		return homeclient.BindRequest{}
	}
}
func (f *startFixture) boundReply(bind homeclient.BindRequest) (launchrec.Verified, error) {
	var decision launchrec.Decision
	if err := json.Unmarshal(bind.Decision, &decision); err != nil {
		return launchrec.Verified{}, err
	}
	line := f.x.r.record("alpha", func(r *launchrec.Record) { r.Decision, r.RequestID = &decision, bind.RequestID })
	h := mrBindHome{r: f.x.r, line: line}
	return h.Bind(context.Background(), bind)
}

type heldDispatchRead struct {
	*leadregistry.Registry
	entered chan struct{}
	resume  chan struct{}
}

type deadlineRegistry struct {
	homeclient.Registry
	onRead func()
}

func (r *deadlineRegistry) Launches() ([]homeclient.RecordedLaunch, error) {
	if r.onRead != nil {
		r.onRead()
	}
	return r.Registry.Launches()
}

func (r heldDispatchRead) Dispatches(role leadrole.Role) ([]leadregistry.DispatchEntry, error) {
	entries, err := r.Registry.Dispatches(role)
	close(r.entered)
	<-r.resume
	return entries, err
}

func init() {
	cgCase("StartGrantElapsedDeadline", func(t *testing.T) {
		for _, stage := range []string{"wall deadline", "prune", "before authority read", "during authority read"} {
			t.Run(stage, func(t *testing.T) {
				f := newStartFixture(t)
				id := f.card()
				// Only the serialized decision rounds down to a whole second.
				f.seat.clk.advance(500 * time.Millisecond)
				f.approve(id)
				s := f.x.desk.h.(*deskOperations).starts
				// Model a backward wall step: the wall deadline is now two
				// minutes farther away for the same elapsed clock reading.
				s.mu.Lock()
				a := s.grants[id]
				if stage != "wall deadline" {
					a.expires = a.expires.Add(2 * time.Minute)
					s.grants[id] = a
				}
				s.mu.Unlock()
				g := a.grant
				ref := deskcontrol.TargetRef{Target: g.Target, Launch: g.Launch}
				if stage == "wall deadline" {
					f.clock.Advance(5 * time.Minute)
					if s.approved(g.Principal, g.Conn, g.Epoch, ref) {
						t.Fatal("grant still available at its recorded wall deadline")
					}
					return
				}
				f.clock.Advance(5*time.Minute + 500*time.Millisecond - time.Nanosecond)
				if !s.approved(g.Principal, g.Conn, g.Epoch, ref) {
					t.Fatal("grant expired before its elapsed deadline")
				}
				if stage == "prune" {
					f.clock.Advance(time.Nanosecond)
					if s.approved(g.Principal, g.Conn, g.Epoch, ref) {
						t.Fatal("grant still available at its elapsed deadline")
					}
					return
				}
				reads := 0
				f.beforePlan = func() {
					reads++
					if stage == "before authority read" && reads == 2 {
						f.clock.Advance(time.Nanosecond)
					}
				}
				authorityReads := 0
				f.m.cfg.DeskRecheck = func(context.Context, StartGrant) error {
					authorityReads++
					if stage == "during authority read" {
						f.clock.Advance(time.Nanosecond)
					}
					return nil
				}
				r := f.start(id, "elapsed-grant")
				f.m.startWorkers.Wait()
				if !r.OK || !strings.Contains(string(r.Result), `"reason":"launch-changed"`) || len(f.home.calls) != 0 ||
					(stage == "before authority read" && authorityReads != 0) || (stage == "during authority read" && authorityReads != 1) {
					t.Fatalf("expired worker grant: reply %s, authority reads %d, binds %d", r.Result, authorityReads, len(f.home.calls))
				}
			})
		}
	})
	cgCase("StartCardExpiresDuringSpacingCheck", func(t *testing.T) {
		f := newStartFixture(t)
		advance := sync.OnceFunc(func() {
			f.clock.Advance(cgStartLife)
			f.seat.clk.advance(cgStartLife)
		})
		dir := *f.m.dir
		dir.snapshots = delayedSnapshot{dir.snapshots, func() {
			for _, e := range f.seat.cardEvents() {
				if e.Kind == CardRaised && e.CardKind == controlcard.KindStart {
					advance()
				}
			}
		}}
		f.m.dir = &dir
		if r := f.request(); r.OK || r.Error == nil || r.Error.Code != clientapi.CodeForbidden {
			t.Errorf("request at card expiry = %+v", r)
		}
		// A fresh card can be raised immediately in the same window.
		f.card()
	})
	cgCase("StartDeadlineDuringBindRegistryRead", func(t *testing.T) {
		for _, limit := range []string{"receipt", "grant wall", "grant elapsed"} {
			t.Run(limit, func(t *testing.T) {
				f := newStartFixture(t)
				card := f.card()
				f.seat.clk.advance(500 * time.Millisecond)
				f.approve(card)
				delay := startReceiptDeadline
				if limit != "receipt" {
					s := f.x.desk.h.(*deskOperations).starts
					s.mu.Lock()
					a := s.grants[card]
					if limit == "grant elapsed" {
						// Model a backward wall step after approval.
						a.expires = a.expires.Add(time.Hour)
						s.grants[card] = a
					}
					s.mu.Unlock()
					now := f.clock.Now()
					first := min(a.expires.Sub(now), a.elapsedDeadline.Sub(now))
					delay = time.Second
					f.clock.Advance(first - delay)
				}
				r := f.x.r
				cfg := f.x.cfg.Home
				reg := &deadlineRegistry{Registry: newManagedRegistry(f.m.reg, r.id.Binding, r.pins)}
				gate := r.homeGate(t, cfg)
				cfg.Dial, cfg.Registry, cfg.Notices = gate.dialHome, reg, f.m.notices
				client, err := homeclient.New(cfg)
				if err != nil {
					t.Fatal(err)
				}
				defer client.Close()
				if err := client.ServeCheck(t.Context()); err != nil {
					t.Fatal(err)
				}
				if err := client.LaunchCheck(t.Context()); err != nil {
					t.Fatal(err)
				}
				f.home.transport = client
				reg.onRead = sync.OnceFunc(func() { f.clock.Advance(delay) })
				const id = "deadline-in-bind"
				reply := f.start(card, id)
				f.m.startWorkers.Wait()
				if !reply.OK || (limit == "receipt" && !strings.Contains(string(reply.Result), `"reason":"receipt-pending"`)) {
					t.Fatalf("deadline receipt: %+v", reply)
				}
				if n := gate.binds.Load(); n != 0 {
					t.Fatalf("home received %d bind frames after the command deadline", n)
				}
				cmd, ok := f.m.journal.Lookup(controljournal.Principal(r.owner()), id)
				if !ok || cmd.State != controljournal.StateNotDone || f.x.broker.starts() != 0 {
					t.Fatalf("unsent bind: journal %s, launcher starts %d", cmd.State, f.x.broker.starts())
				}
			})
		}
	})
	cgCase("StartDisconnectDuringFinalRegistryRead", func(t *testing.T) {
		f := newStartFixture(t)
		card := f.card()
		f.approve(card)
		read := heldDispatchRead{f.m.reg, make(chan struct{}), make(chan struct{})}
		release := sync.OnceFunc(func() { close(read.resume) })
		defer func() { release(); f.m.startWorkers.Wait() }()
		f.home.reply = func(bind homeclient.BindRequest) (launchrec.Verified, error) {
			f.m.starter.reg = read
			return f.boundReply(bind)
		}
		_, err := fmt.Fprintf(f.p.c, `{"protocol":"ataniq.client/2","request_id":"r","target":%q,"op":"lead.start","params":%s}`+"\n", f.p.target, startParams("last-read", card, f.epoch))
		if err != nil {
			t.Fatal(err)
		}
		select {
		case <-read.entered:
		case <-time.After(5 * time.Second):
			t.Fatal("post-bind read did not begin")
		}
		f.p.c.Close()
		cgEventually(t, "disconnect during registry read", func() bool { return !f.m.desk.State(f.x.r.owner()).HasConn })
		release()
		f.m.startWorkers.Wait()
		ls, err := f.m.reg.BoundLaunches()
		if err != nil || len(ls) != 1 {
			t.Fatalf("bound launches: count %d, error %v", len(ls), err)
		}
		if ls[0].Outcome != leadregistry.OutcomeAbandoned || ls[0].Reason != leadregistry.OutcomeReasonWindowClosed || f.x.broker.starts() != 0 {
			t.Fatalf("after disconnect: outcome %s, reason %s, starts %d", ls[0].Outcome, ls[0].Reason, f.x.broker.starts())
		}
	})
	cgCase("StartPeerClosedDuringBind", func(t *testing.T) {
		f := newStartFixture(t)
		card := f.card()
		f.approve(card)
		f.home.reply = f.boundReply
		f.home.hold = make(chan struct{})
		release := sync.OnceFunc(func() { close(f.home.hold) })
		defer func() { release(); f.m.startWorkers.Wait() }()
		_, err := fmt.Fprintf(f.p.c, `{"protocol":"ataniq.client/2","request_id":"r","target":%q,"op":"lead.start","params":%s}`+"\n", f.p.target, startParams("peer-closed", card, f.epoch))
		if err != nil {
			t.Fatal(err)
		}
		select {
		case <-f.home.calls:
		case <-time.After(5 * time.Second):
			t.Fatal("bind did not reach home")
		}
		f.p.c.Close()
		cgEventually(t, "peer close while bind is held", func() bool { return !f.m.desk.State(f.x.r.owner()).HasConn })
		release()
		f.m.startWorkers.Wait()
		ls, err := f.m.reg.BoundLaunches()
		if err != nil || len(ls) != 1 || ls[0].Outcome != leadregistry.OutcomeAbandoned || ls[0].Reason != leadregistry.OutcomeReasonWindowClosed || f.x.broker.starts() != 0 {
			t.Fatalf("peer close during bind: launches %+v, error %v, launcher starts %d", ls, err, f.x.broker.starts())
		}
	})
	cgCase("StartBindLane", func(t *testing.T) {
		f := newStartFixture(t, "beta")
		first := f.card()
		f.approve(first)
		alpha := f.p
		f.p.target = string(f.x.r.target("beta"))
		second := f.card()
		f.approve(second)
		wait := make(chan struct{})
		f.home.hold = wait
		release := sync.OnceFunc(func() { close(wait) })
		defer release()
		received := make(chan clientapi.Response, 1)
		go func() { received <- alpha.ask("lead.start", startParams("first-bind", first, f.epoch)) }()
		select {
		case <-f.home.calls:
		case <-time.After(5 * time.Second):
			t.Fatal("first start did not bind")
		}
		uncertain := func() {
			t.Helper()
			f.clock.Advance(40 * time.Second)
			select {
			case r := <-received:
				if !r.OK || !strings.Contains(string(r.Result), `"result":"uncertain"`) {
					t.Fatalf("expected a pending receipt: %+v", r)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("deadline did not release the control connection")
			}
		}
		uncertain()
		go func() { received <- f.start(second, "second-bind") }()
		cgEventually(t, "second role admitted", func() bool {
			_, ok := f.m.journal.Lookup(controljournal.Principal(f.x.r.owner()), "second-bind")
			return ok
		})
		uncertain()
		release()
		cgEventually(t, "expired second start settled", func() bool {
			c, ok := f.m.journal.Lookup(controljournal.Principal(f.x.r.owner()), "second-bind")
			return ok && c.State == controljournal.StateNotDone
		})
		if len(f.home.calls) != 0 {
			t.Fatal("the second role bound while the first was pending or after its own deadline")
		}
	})
	cgCase("UnverifiedStartPolicyRefused", func(t *testing.T) {
		f := newStartFixture(t)
		if h, ok := f.x.desk.h.(interface{ clearStartPolicy() }); ok {
			h.clearStartPolicy()
		}
		r := f.request()
		if r.OK || r.Error == nil || r.Error.Code != "policy-unavailable" || len(f.seat.pendingIDs()) != 0 || len(f.home.calls) != 0 {
			t.Fatalf("a start without verified policy: %+v", r)
		}
	})
	cgCase("StartCloseBeforeBind", func(t *testing.T) {
		f := newStartFixture(t)
		card := f.card()
		f.approve(card)
		// The second plan read is inside the bind lane, after admission.
		reads := 0
		f.beforePlan = func() {
			reads++
			if reads == 2 {
				f.m.desk.CloseFromSeat(f.x.r.owner())
			}
		}
		r := f.start(card, "before-bind")
		if !r.OK || !strings.Contains(string(r.Result), `"result":"not-done"`) || !strings.Contains(string(r.Result), `"reason":"window-closed"`) {
			t.Fatalf("pre-bind receipt = %+v", r)
		}
		ls, err := f.m.reg.BoundLaunches()
		if err != nil || len(ls) != 0 || len(f.home.calls) != 0 {
			t.Fatal("pre-bind refusal reached the home or wrote a launch")
		}
	})
	// Each admitted desk start leaves one result line, with codes only: the
	// worker logs it, as the starter does for a root or seat start.
	cgCase("StartResultIsLogged", func(t *testing.T) {
		resultLines := func(f *startFixture, card string) (string, int) {
			t.Helper()
			f.m.startWorkers.Wait()
			line := "managed start of alpha/lead, card " + card + ": not-done, "
			return line, strings.Count(f.x.log.String(), line)
		}
		t.Run("PreflightRefused", func(t *testing.T) {
			f := newStartFixture(t)
			v := &vsockReader{}
			v.set("local\n", nil)
			f.drive.vsock = v.read
			card := f.card()
			f.approve(card)
			v.set("global\n", nil)
			r := f.start(card, "mode-after-card")
			if !r.OK || !strings.Contains(string(r.Result), `"result":"not-done"`) || !strings.Contains(string(r.Result), `"reason":"`+codeVsockMode+`"`) {
				t.Fatalf("receipt = %+v", r)
			}
			if len(f.home.calls) != 0 {
				t.Fatal("a refused preflight reached the home")
			}
			line, n := resultLines(f, card)
			if n != 1 || !strings.Contains(f.x.log.String(), line+codeVsockMode+", ") {
				t.Fatalf("%d result lines, want one with %s:\n%s", n, codeVsockMode, f.x.log)
			}
		})
		t.Run("WindowClosedBeforeBind", func(t *testing.T) {
			f := newStartFixture(t)
			card := f.card()
			f.approve(card)
			reads := 0
			f.beforePlan = func() {
				reads++
				if reads == 2 {
					f.m.desk.CloseFromSeat(f.x.r.owner())
				}
			}
			r := f.start(card, "closed-before-bind")
			if !r.OK || !strings.Contains(string(r.Result), `"reason":"window-closed"`) {
				t.Fatalf("receipt = %+v", r)
			}
			line, n := resultLines(f, card)
			if n != 1 || !strings.Contains(f.x.log.String(), line+string(leadregistry.OutcomeReasonWindowClosed)+", ") {
				t.Fatalf("%d result lines, want one with window-closed:\n%s", n, f.x.log)
			}
		})
	})
	cgCase("StartCloseAfterBind", func(t *testing.T) {
		f := newStartFixture(t)
		card := f.card()
		f.approve(card)
		f.home.reply = func(bind homeclient.BindRequest) (launchrec.Verified, error) {
			f.m.desk.CloseFromSeat(f.x.r.owner())
			return f.boundReply(bind)
		}
		r := f.start(card, "at-bind")
		if !r.OK || !strings.Contains(string(r.Result), `"result":"not-done"`) || !strings.Contains(string(r.Result), `"reason":"window-closed"`) {
			t.Fatalf("post-bind receipt = %+v", r)
		}
		ls, err := f.m.reg.BoundLaunches()
		if err != nil || len(ls) != 1 || ls[0].Outcome != leadregistry.OutcomeAbandoned || ls[0].Reason != leadregistry.OutcomeReasonWindowClosed || f.x.broker.starts() != 0 {
			t.Fatalf("post-bind abandonment: %+v, %v", ls, err)
		}
	})
	cgCase("StartCloseAfterBindOutcomeWriteFails", func(t *testing.T) {
		f := newStartFixture(t)
		// A second desk holds the same target at its first-launch window.
		other := f.x.r.owner()
		other.ClientID = "desk:second"
		openOpsPeer(t, f.x, other)
		f.window(other)
		if f.m.desk.State(other).Window == nil {
			t.Fatal("second desk has no window before the start")
		}
		card := f.card()
		f.approve(card)
		f.home.reply = func(bind homeclient.BindRequest) (launchrec.Verified, error) {
			f.m.desk.CloseFromSeat(f.x.r.owner())
			// Allow the launch-begin append, then refuse to encode the
			// abandonment. The journal's own clock remains valid.
			f.registryNow = func() time.Time {
				f.registryNow = func() time.Time { return f.clock.Now().AddDate(10000, 0, 0) }
				return f.clock.Now()
			}
			return f.boundReply(bind)
		}
		r := f.start(card, "outcome-write")
		ls, err := f.m.reg.BoundLaunches()
		if err != nil || len(ls) != 1 || ls[0].Outcome == leadregistry.OutcomeAbandoned || f.x.broker.starts() != 0 {
			t.Fatalf("expected a bound launch without abandonment: %+v, %v", ls, err)
		}
		cmd, ok := f.m.journal.Lookup(controljournal.Principal(f.x.r.owner()), "outcome-write")
		if !r.OK || !ok || cmd.State != controljournal.StateUncertain || cmd.Reason != codeDriveLaunchUncertain {
			t.Fatalf("unproven abandonment: receipt %s, journal %s %s", r.Result, cmd.State, cmd.Reason)
		}
		// The registry holds the signed launch even though its abandonment is
		// unproven: the other desk's window held the target at the old launch.
		f.m.startWorkers.Wait()
		if st := f.m.desk.State(other); st.Window != nil {
			t.Fatalf("second desk keeps window epoch %d after the registry bound a launch", st.Window.Epoch)
		}
	})
	cgCase("LaunchCheckCatchUpClosesForeignWindow", func(t *testing.T) {
		f := newStartFixture(t)
		other := f.x.r.owner()
		other.ClientID = "desk:second"
		openOpsPeer(t, f.x, other)
		f.window(other)
		// The home signed a bind, and the reply and every immediate lookup were
		// lost: the registry has no launch, so a later launch check records it.
		f.x.r.reg = f.m.reg
		line := f.x.r.record("alpha")
		f.x.home.mu.Lock()
		f.x.home.lines = append(f.x.home.lines, line)
		f.x.home.mu.Unlock()
		for _, p := range []clientapi.Principal{f.x.r.owner(), other} {
			if f.m.desk.State(p).Window == nil {
				t.Fatalf("%s has no window before the launch check", p.ClientID)
			}
		}
		if err := f.m.home.LaunchCheck(context.Background()); err != nil {
			t.Fatal(err)
		}
		ls, err := f.m.reg.BoundLaunches()
		if err != nil || len(ls) != 1 {
			t.Fatalf("the launch check did not record the home's launch: %+v, %v", ls, err)
		}
		for _, p := range []clientapi.Principal{f.x.r.owner(), other} {
			st := f.m.desk.State(p)
			if st.Window != nil || st.LastClosed == nil || st.LastClosed.Reason != deskcontrol.CloseNoTargets {
				t.Fatalf("%s: window %+v, closed %+v after the registry took a new launch", p.ClientID, st.Window, st.LastClosed)
			}
		}
	})
	cgCase("LateLaunchNoticeKeepsNewerWindow", func(t *testing.T) {
		f := newStartFixture(t)
		f.x.r.reg = f.m.reg
		_, first := f.x.r.launch("alpha")
		f.x.r.outcome("alpha", first, leadregistry.OutcomeAbandoned, leadregistry.OutcomeReasonWindowClosed)
		_, second := f.x.r.launch("alpha")
		role := mrRole(t, "alpha")
		// A window opened now holds the role's newest launch.
		other := f.x.r.owner()
		other.ClientID = "desk:second"
		openOpsPeer(t, f.x, other)
		f.window(other)
		if st := f.m.desk.State(other); st.Window == nil || len(st.Window.Targets) != 1 ||
			st.Window.Targets[0].Launch != deskLaunchOf(second.Epoch, second.ID) {
			t.Fatalf("second desk's window: %+v", st.Window)
		}
		// The completion of the older start reports its own launch late.
		f.m.launchChanged(role, wire.LaunchID{Epoch: first.Epoch, Intent: first.ID})
		if f.m.desk.State(other).Window == nil {
			t.Fatal("a late notice of an older launch revoked a window that holds the newer one")
		}
	})
	cgCase("StartNeedsSeat", func(t *testing.T) {
		f := newStartFixture(t)
		card := f.card()
		if f.start(card, "undecided").OK {
			t.Fatal("started without approval")
		}
		if _, code := f.seat.decideCard(card, "deny"); code != "" {
			t.Fatal(code)
		}
		if f.start(card, "denied").OK || len(f.home.calls) != 0 {
			t.Fatal("a denied card bound a launch")
		}
	})
	cgCase("StartGrantSingleUse", func(t *testing.T) {
		f := newStartFixture(t)
		card := f.card()
		f.approve(card)
		first := f.start(card, "first")
		if !first.OK {
			t.Fatalf("admitted start = %+v", first.Error)
		}
		f.bind()
		if f.start(card, "second").OK || len(f.home.calls) != 0 {
			t.Fatal("spent the grant twice")
		}
		if retry := f.start(card, "first"); !retry.OK || string(retry.Result) != string(first.Result) || len(f.home.calls) != 0 {
			t.Fatalf("retry changed the receipt: %+v", retry)
		}
	})
	cgCase("StartGrantWrongConnRefused", func(t *testing.T) {
		f := newStartFixture(t)
		card := f.card()
		f.approve(card)
		// Reconnect under the same mapped principal and open a fresh window.
		f.p.c.Close()
		cgEventually(t, "connection close", func() bool { return !f.m.desk.State(f.x.r.owner()).HasConn })
		f.p = openOpsPeer(t, f.x, f.x.r.owner())
		old := f.epoch
		f.epoch = f.window(f.x.r.owner())
		for _, epoch := range []uint64{old, f.epoch} {
			if f.p.ask("lead.start", startParams("foreign", card, epoch)).OK {
				t.Fatal("grant followed its principal to a new connection")
			}
		}
		if len(f.home.calls) != 0 {
			t.Fatal("bound on replacement connection")
		}
	})
	cgCase("StartTupleChangedDuringBind", func(t *testing.T) {
		f := newStartFixture(t)
		card := f.card()
		f.approve(card)
		f.home.reply = func(bind homeclient.BindRequest) (launchrec.Verified, error) {
			f.changed.Store(true)
			return f.boundReply(bind)
		}
		r := f.start(card, "changed-at-bind")
		if !r.OK || !strings.Contains(string(r.Result), `"result":"not-done"`) || !strings.Contains(string(r.Result), `"reason":"launch-changed"`) {
			t.Fatalf("receipt after budget changed during bind: %s", r.Result)
		}
		ls, err := f.m.reg.BoundLaunches()
		if err != nil || len(ls) != 1 || ls[0].Outcome != leadregistry.OutcomeAbandoned || f.x.broker.starts() != 0 {
			t.Fatalf("changed card facts: launches %+v, error %v, launcher starts %d", ls, err, f.x.broker.starts())
		}
	})
	cgCase("StartTupleChangedVoid", func(t *testing.T) {
		f := newStartFixture(t)
		card := f.card()
		f.approve(card)
		f.changed.Store(true)
		if f.start(card, "changed").OK {
			t.Fatal("budget changed without voiding grant")
		}
		f.changed.Store(false)
		if f.start(card, "restored").OK || len(f.home.calls) != 0 {
			t.Fatal("void grant revived")
		}
	})
	cgCase("StartCardOnePerHome", func(t *testing.T) {
		f := newStartFixture(t, "beta")
		f.card()
		// Another target has its own spacing budget but shares the home.
		f.p.target = string(f.x.r.target("beta"))
		if r := f.request(); r.OK || r.Error == nil || r.Error.Code != "start-pending" {
			t.Fatalf("second start request: %+v", r.Error)
		}
		if len(f.seat.pendingIDs()) != 1 {
			t.Fatal("second start card was raised")
		}
	})
	cgCase("StartDeadlineDuringFinalPlan", func(t *testing.T) {
		f := newStartFixture(t)
		card := f.card()
		f.approve(card)
		reading, resume := make(chan struct{}), make(chan struct{})
		release := sync.OnceFunc(func() { close(resume) })
		defer func() { release(); f.m.startWorkers.Wait() }()
		reads := 0
		f.beforePlan = func() {
			reads++
			if reads == 2 {
				close(reading)
				<-resume
			}
		}
		reply := make(chan clientapi.Response, 1)
		go func() { reply <- f.start(card, "deadline-in-plan") }()
		select {
		case <-reading:
		case <-time.After(5 * time.Second):
			t.Fatal("worker did not enter the final plan read")
		}
		f.clock.Advance(startReceiptDeadline)
		select {
		case r := <-reply:
			if !r.OK || !strings.Contains(string(r.Result), `"result":"uncertain"`) {
				t.Fatalf("deadline receipt: %s", r.Result)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("no receipt at deadline")
		}
		release()
		f.m.startWorkers.Wait()
		cmd, ok := f.m.journal.Lookup(controljournal.Principal(f.x.r.owner()), "deadline-in-plan")
		if !ok || cmd.State != controljournal.StateNotDone || len(f.home.calls) != 0 {
			t.Fatalf("deadline passed during the final plan read: %d binds, journal %s", len(f.home.calls), cmd.State)
		}
	})
	cgCase("StartReceiptDeadline", func(t *testing.T) {
		f := newStartFixture(t)
		card := f.card()
		f.approve(card)
		wait := make(chan struct{})
		f.home.hold = wait
		defer close(wait)
		receipt := make(chan clientapi.Response, 1)
		go func() { receipt <- f.start(card, "late") }()
		select {
		case <-f.home.calls:
		case <-time.After(5 * time.Second):
			t.Fatal("start did not reach home")
		}
		f.clock.Advance(39 * time.Second)
		select {
		case <-receipt:
			t.Fatal("early receipt")
		default:
		}
		f.clock.Advance(time.Second)
		select {
		case r := <-receipt:
			if !r.OK || !strings.Contains(string(r.Result), `"result":"uncertain"`) {
				t.Fatalf("late receipt = %+v", r)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("the receipt waited past 40 seconds")
		}
	})
	cgCase("BindLaunchCarriesDecision", func(t *testing.T) {
		f := newStartFixture(t)
		card := f.card()
		digest := f.seat.digest(card)
		f.approve(card)
		if r := f.start(card, "decision"); !r.OK {
			t.Fatalf("start: %+v", r.Error)
		}
		var d controlcard.Decision
		if err := json.Unmarshal(f.bind().Decision, &d); err != nil || d.CardID != card || d.CardSHA256 != digest || d.Kind != controlcard.DecisionKindSeatStart || d.DecidedAt == "" {
			t.Fatalf("wrong bind decision: %+v", d)
		}
	})
	cgCase("RequestIDFromCommandID", func(t *testing.T) {
		f := newStartFixture(t)
		card := f.card()
		f.approve(card)
		if r := f.start(card, "console-id"); !r.OK {
			t.Fatalf("start: %+v", r.Error)
		}
		id := f.bind().RequestID
		principal := f.x.r.owner()
		sum := sha256.Sum256([]byte("ataniq.desk.bind-launch/1\x00" + principal.Issuer + "\x00" + principal.ClientID + "\x00console-id"))
		if id != hex.EncodeToString(sum[:16]) {
			t.Fatalf("bind request ID = %s", id)
		}
	})
}
