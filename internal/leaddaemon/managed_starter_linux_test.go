package leaddaemon

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"ataniq/internal/approval/controlcard"
	"ataniq/internal/deskcontrol"
	"ataniq/internal/leadholder/wire"
	"ataniq/internal/leadlifecycle"
	"ataniq/internal/leadregistry"
	"ataniq/internal/viewwire"
)

// msRig is a starter over the rig's registry and a real desk, with the owner's
// window open on the lead of alpha at its current launch.
type msRig struct {
	*mrRig
	d      *mrDesk
	conn   deskcontrol.ConnID
	end    func()
	epoch  uint64
	follow deskcontrol.LaunchID
	lines  *mrLines
}

// newMSRig defines alpha; launched gives it a closed launch to follow.
func newMSRig(t *testing.T, launched bool) *msRig {
	t.Helper()
	r := &msRig{mrRig: newMRRig(t), d: newMRDesk(t), lines: &mrLines{}}
	r.define("alpha")
	if launched {
		_, in := r.launch("alpha")
		r.outcome("alpha", in, leadregistry.OutcomeFailed, "")
		r.follow = deskLaunchOf(in.Epoch, in.ID)
	}
	r.d.dir.set(r.target("alpha"), r.follow)
	r.conn, r.end = r.d.connect(r.owner())
	r.epoch = r.d.window(r.owner(), r.conn, deskcontrol.TargetRef{Target: r.target("alpha"), Launch: r.follow})
	return r
}

func (r *msRig) starter(drive func(context.Context, StartGrant, StartRechecks) error) *ManagedStarter {
	return &ManagedStarter{desk: r.d.desk, reg: r.reg, drive: drive, home: r.id.Authority, logf: r.lines.logf}
}

// grant is the approved grant of the owner's window.
func (r *msRig) grant() StartGrant {
	return StartGrant{Principal: r.owner(), Conn: r.conn, Epoch: r.epoch, Target: r.target("alpha"), Launch: r.follow,
		Project: "alpha", Role: "lead", Start: controlcard.Start{Key: controlcard.Key{Home: r.id.Authority, Project: "alpha", Role: "lead"}, Role: "lead"},
		Approve: true, Decision: controlcard.Decision{Kind: controlcard.DecisionKindSeatStart, CardID: "card-1",
			CardSHA256: strings.Repeat("c4", 32), DecidedAt: "2026-03-04T05:06:07Z"}}
}

func wantRefused(t *testing.T, err error, code string) {
	t.Helper()
	if got := StartRefusalCode(err); got != code {
		t.Fatalf("Begin: %v, want %s", err, code)
	}
}

func TestManagedStarter(t *testing.T) {
	t.Run("NoDriveVoidsTheCard", func(t *testing.T) {
		r := newMSRig(t, true)
		size := r.size()
		wantRefused(t, r.starter(nil).Begin(r.grant()), startNotBuilt)
		if r.size() != size {
			t.Fatal("a start with no drive wrote")
		}
		lines := r.lines.all()
		if len(lines) != 1 || !strings.Contains(lines[0], "alpha/lead") || !strings.Contains(lines[0], "card-1") ||
			!strings.Contains(lines[0], startNotBuilt) || strings.Contains(lines[0], r.conn.Short()) {
			t.Fatalf("lines %q", lines)
		}
	})

	t.Run("TargetMovedVoidsTheCard", func(t *testing.T) {
		r := newMSRig(t, true)
		called := 0
		drive := func(context.Context, StartGrant, StartRechecks) error { called++; return nil }
		// The registry has moved on: the lead was launched again since the
		// window was opened.
		_, in := r.launch("alpha")
		r.outcome("alpha", in, leadregistry.OutcomeFailed, "")
		wantRefused(t, r.starter(drive).Begin(r.grant()), startTargetMoved)
		// A grant whose target is not its lead's is refused the same.
		r2 := newMSRig(t, false)
		g := r2.grant()
		g.Target = r2.target("beta")
		wantRefused(t, r2.starter(drive).Begin(g), startTargetMoved)
		g = r2.grant()
		g.Start.Key.Project = "beta"
		wantRefused(t, r2.starter(drive).Begin(g), startTargetMoved)
		if called != 0 {
			t.Fatal("the drive was called")
		}
	})

	t.Run("StartKeyMustNameTheGrantsLead", func(t *testing.T) {
		r := newMSRig(t, true)
		called := 0
		drive := func(context.Context, StartGrant, StartRechecks) error { called++; return nil }
		for name, mod := range map[string]func(*StartGrant){
			"another role": func(g *StartGrant) { g.Start.Key.Role = "other" },
			"another home": func(g *StartGrant) { g.Start.Key.Home = mrHex("e5") },
		} {
			g := r.grant()
			mod(&g)
			if err := r.starter(drive).Begin(g); StartRefusalCode(err) != startTargetMoved {
				t.Fatalf("%s: %v", name, err)
			}
		}
		// A starter that knows no home starts nothing.
		s := r.starter(drive)
		s.home = ""
		wantRefused(t, s.Begin(r.grant()), startTargetMoved)
		if called != 0 {
			t.Fatal("the drive was called")
		}
	})

	t.Run("CloseDuringPostBindRead", func(t *testing.T) {
		r := newMSRig(t, true)
		g := r.grant()
		adm, err := r.d.desk.Admit(g.Principal, g.Conn, deskcontrol.AdmitRequest{
			Ref: deskcontrol.TargetRef{Target: g.Target, Launch: g.Launch}, Epoch: g.Epoch,
			Op: deskcontrol.OpStart, CommandID: "seat-start", PayloadDigest: strings.Repeat("ab", 32),
		})
		if err != nil {
			t.Fatal(err)
		}
		read := heldDispatchRead{r.reg, make(chan struct{}), make(chan struct{})}
		result := make(chan error, 1)
		s := r.starter(nil)
		s.drive = func(ctx context.Context, _ StartGrant, checks StartRechecks) error {
			s.reg = read
			_, after := checks.For(&adm)
			result <- after(ctx)
			return nil
		}
		if err := s.Begin(g); err != nil {
			t.Fatal(err)
		}
		<-read.entered
		err = r.d.desk.CloseFromConsole(g.Principal, g.Conn)
		close(read.resume)
		if err != nil {
			t.Fatal(err)
		}
		var refusal leadlifecycle.RecheckFailure
		if err := <-result; !errors.As(err, &refusal) || refusal.Reason != leadregistry.OutcomeReasonWindowClosed {
			t.Fatalf("post-bind recheck after close: %v", err)
		}
	})

	t.Run("WindowDropVoidsTheCard", func(t *testing.T) {
		called := 0
		drive := func(context.Context, StartGrant, StartRechecks) error { called++; return nil }
		for name, move := range map[string]func(r *msRig){
			"closed": func(r *msRig) {
				if err := r.d.desk.CloseFromConsole(r.owner(), r.conn); err != nil {
					t.Fatal(err)
				}
			},
			"connection ended": func(r *msRig) { r.end() },
			"locked": func(r *msRig) {
				if err := r.d.desk.LockFromSeat(r.owner()); err != nil {
					t.Fatal(err)
				}
			},
		} {
			r := newMSRig(t, true)
			move(r)
			if err := r.starter(drive).Begin(r.grant()); StartRefusalCode(err) != startTargetMoved {
				t.Fatalf("%s: %v", name, err)
			}
		}
		// Another epoch is another window.
		r := newMSRig(t, true)
		g := r.grant()
		g.Epoch++
		wantRefused(t, r.starter(drive).Begin(g), startTargetMoved)
		if called != 0 {
			t.Fatal("the drive was called")
		}
	})

	t.Run("PendingLaunchVoidsTheCard", func(t *testing.T) {
		r := newMSRig(t, false)
		// The role's first launch is pending: nothing follows it yet.
		r.launch("alpha")
		called := 0
		drive := func(context.Context, StartGrant, StartRechecks) error { called++; return nil }
		wantRefused(t, r.starter(drive).Begin(r.grant()), startTargetMoved)
		if called != 0 {
			t.Fatal("the drive was called")
		}
	})

	t.Run("NotAnApprovalRefused", func(t *testing.T) {
		r := newMSRig(t, true)
		called := 0
		drive := func(context.Context, StartGrant, StartRechecks) error { called++; return nil }
		for name, mod := range map[string]func(*StartGrant){
			"deny":         func(g *StartGrant) { g.Approve = false },
			"another kind": func(g *StartGrant) { g.Decision.Kind = "window" },
			"no card":      func(g *StartGrant) { g.Decision.CardID = "" },
			"no digest":    func(g *StartGrant) { g.Decision.CardSHA256 = "" },
		} {
			g := r.grant()
			mod(&g)
			if err := r.starter(drive).Begin(g); StartRefusalCode(err) != startNotApproval {
				t.Fatalf("%s: %v", name, err)
			}
		}
		if called != 0 {
			t.Fatal("the drive was called")
		}
	})

	t.Run("ReturnsWithoutCallingTheCards", func(t *testing.T) {
		// The starter holds nothing it could call the cards through.
		st := reflect.TypeOf(ManagedStarter{})
		for i := 0; i < st.NumField(); i++ {
			if f := st.Field(i); f.Type == reflect.TypeOf((*ControlCards)(nil)) || f.Type == reflect.TypeOf((*ControlDesk)(nil)).Elem() {
				t.Fatalf("the starter has a field %s of type %s", f.Name, f.Type)
			}
		}
		r := newMSRig(t, true)
		release, got := make(chan struct{}), make(chan StartGrant, 1)
		drive := func(_ context.Context, g StartGrant, rechecks StartRechecks) error {
			<-release
			before, after := rechecks.For(nil)
			if before == nil || after == nil {
				t.Error("the rechecks are not built")
			}
			got <- g
			return nil
		}
		if err := r.starter(drive).Begin(r.grant()); err != nil {
			t.Fatalf("Begin: %v", err)
		}
		// Begin returned while the drive still waits: the start is the
		// drive's goroutine's.
		close(release)
		if g := <-got; g.Decision.CardID != "card-1" || g.Target != r.target("alpha") {
			t.Fatalf("the drive got %+v", g)
		}
	})

	t.Run("NoPlannerRaisesNoCard", func(t *testing.T) {
		p := managedPlanner{}
		if _, err := p.PlanStart("alpha", "lead"); !errors.Is(err, ErrStartPlanNotBuilt) {
			t.Fatalf("PlanStart: %v", err)
		}
		// A wired planner is the one asked.
		asked := 0
		p = managedPlanner{plan: func(project, role string) (StartPlan, error) {
			asked++
			return StartPlan{Project: project, Role: role}, nil
		}}
		if plan, err := p.PlanStart("alpha", "lead"); err != nil || plan.Project != "alpha" || asked != 1 {
			t.Fatalf("a wired planner: %+v %v", plan, err)
		}
	})

	t.Run("NoSecretNoViewHolder", func(t *testing.T) {
		dir := &mrDirectory{m: map[deskcontrol.Target]deskcontrol.LaunchID{}}
		intent := strings.Repeat("7e", 16)
		dir.set("lead2/known", deskLaunchOf(7, intent))
		dir.set("lead2/never", "")
		p := deskcontrol.Principal{Issuer: "i", ClientID: "desk:owner"}
		secretAsked := 0
		for name, c := range map[string]struct {
			h      managedViewHolders
			target string
			want   error
		}{
			"no secret seam":    {managedViewHolders{launches: dir}, "lead2/known", errViewNoSecret},
			"no secret held":    {managedViewHolders{launches: dir, secret: func(wire.LaunchID) ([]byte, bool) { secretAsked++; return nil, false }}, "lead2/known", errViewNoSecret},
			"not a row":         {managedViewHolders{launches: dir}, "lead2/other", errViewNotARow},
			"never launched":    {managedViewHolders{launches: dir}, "lead2/never", errViewNeverLaunched},
			"a secret, no view": {managedViewHolders{launches: dir, secret: func(wire.LaunchID) ([]byte, bool) { return []byte("s"), true }}, "lead2/known", errViewNotBuilt},
		} {
			h, err := c.h.ViewHolder(context.Background(), p, c.target)
			if !errors.Is(err, c.want) || h.Ticket != nil || h.Dial != nil {
				t.Fatalf("%s: %v", name, err)
			}
		}
		if secretAsked != 1 {
			t.Fatalf("the secret was asked %d times", secretAsked)
		}
		// Through the relay, the view ends no-launch with no ticket and no
		// dial.
		r := newVRRig(t, vrOpts{relay: func(c *ViewRelayConfig) {}})
		target, h := r.holder(vrOwner, "alpha")
		r.relay.cfg.Holders = managedViewHolders{launches: r.rows}
		conn, _ := r.control(vrOwner)
		tok := r.token(vrOwner, conn, target)
		r.mustView(vrOwner, tok).ended(t, viewwire.EndNoLaunch)
		if tickets, dials := h.counts(); len(tickets) != 0 || dials != 0 {
			t.Fatalf("%d tickets, %d dials", len(tickets), dials)
		}
	})
}
