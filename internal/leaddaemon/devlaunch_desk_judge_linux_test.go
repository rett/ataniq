//go:build linux && ataniq_devlaunch

package leaddaemon

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"ataniq/internal/activation"
	"ataniq/internal/assignment/launchrec"
	"ataniq/internal/clientapi"
	"ataniq/internal/homeclient"
)

type dsjFixture struct {
	*startFixture
	act     activation.State
	planner managedPlanner
}

func dsjNew(t *testing.T) *dsjFixture {
	t.Helper()
	f := &dsjFixture{startFixture: newStartFixture(t), act: devPK4Act(pk4WaiverCheck)}
	f.drive.readActivation = func() activation.State { return f.act }
	f.planner = managedPlanner{plan: f.m.cfg.Plan, boundFacts: f.m.cfg.Plan}
	return f
}

func (f *dsjFixture) dsjCompose(drive *managedDrive) *deskStarts {
	s := f.m.deskStartsWith(f.planner, drive)
	f.x.desk.h.(*deskOperations).starts = s
	return s
}

func (f *dsjFixture) dsjEditPlan(edit func(*StartPlan)) {
	plan := f.planner.plan
	f.planner.plan = func(project, role string) (StartPlan, error) {
		p, err := plan(project, role)
		edit(&p)
		return p, err
	}
	f.planner.boundFacts = f.planner.plan
}

func (f *dsjFixture) dsjPolicyRefused(why string) clientapi.Response {
	t := f.p.t
	t.Helper()
	events := len(f.seat.cardEvents())
	before := f.x.log.String()
	r := f.request()
	if r.OK || r.Error == nil || r.Error.Code != "policy-unavailable" || r.Error.Message != "the start lacks a verified launch policy" {
		t.Fatalf("policy refusal = %+v", r)
	}
	want := "ataniqd: desk start of alpha/lead: policy-unavailable: " + why
	log := strings.TrimPrefix(f.x.log.String(), before)
	if !slices.Contains(strings.Split(log, "\n"), want) {
		t.Fatalf("missing refusal %q in %q", want, log)
	}
	if len(f.seat.pendingIDs()) != 0 || len(f.seat.cardEvents()) != events || len(f.home.calls) != 0 {
		t.Fatal("a refused request raised a card, emitted a card event or reached the home")
	}
	return r
}

func (f *dsjFixture) dsjNoLaunch() {
	t := f.p.t
	t.Helper()
	launches, err := f.m.reg.BoundLaunches()
	if err != nil || len(launches) != 0 {
		t.Fatalf("bound launches = %+v, error %v", launches, err)
	}
}

func (f *dsjFixture) dsjStartForbidden(card, command string) {
	t := f.p.t
	t.Helper()
	r := f.start(card, command)
	if r.OK || r.Error == nil || r.Error.Code != clientapi.CodeForbidden || len(f.home.calls) != 0 {
		t.Fatalf("start %s = %+v, binds %d", command, r, len(f.home.calls))
	}
}

func TestDevDeskStartCard(t *testing.T) {
	t.Run("EligibleRequestRaisesCard", func(t *testing.T) {
		f := dsjNew(t)
		f.dsjCompose(f.drive)
		want, err := f.planner.PlanStart("alpha", planRoleWord)
		if err != nil {
			t.Fatal(err)
		}
		r := f.request()
		var ref clientapi.StartCardRef
		if !r.OK || json.Unmarshal(r.Result, &ref) != nil || ref.ID == "" || ref.ShortCode == "" || ref.ExpiresAt == "" {
			t.Fatalf("start request = %+v", r)
		}
		ids := f.seat.pendingIDs()
		if !slices.Equal(ids, []string{ref.ID}) {
			t.Fatalf("pending cards = %v", ids)
		}
		card, expiry := f.pendingStartCard(ref.ID)
		if expiry != ref.ExpiresAt || card.ID != ref.ID || card.Code != ref.ShortCode {
			t.Fatalf("desk card reference %+v differs from seat card %+v, expiry %s", ref, card, expiry)
		}
		if s := card.Start; s.Key != want.Start.Key || s.ProfileDigest != want.Start.ProfileDigest || s.Definition != want.Start.Definition ||
			s.Provider != want.Start.Provider || s.Sandbox != want.Start.Sandbox || s.Workspace != want.Start.Workspace || s.Budget != want.Start.Budget {
			t.Fatalf("seat start = %+v, plan = %+v", s, want.Start)
		}
		if len(f.home.calls) != 0 {
			t.Fatal("request reached the home")
		}
		f.dsjNoLaunch()
	})

	t.Run("NoStartWithoutDecision", func(t *testing.T) {
		f := dsjNew(t)
		f.dsjCompose(f.drive)
		id := f.card()
		f.dsjStartForbidden(id, "undecided")
		if res, code := f.seat.decideCard(id, "deny"); code != "" || res.State != "denied" {
			t.Fatalf("deny = %+v, code %s", res, code)
		}
		f.dsjStartForbidden(id, "denied")
		if len(f.seat.pendingIDs()) != 0 {
			t.Fatal("denied card still pending")
		}
	})

	t.Run("ComposedApprovalReachesTheHome", func(t *testing.T) {
		lookups := preflightDaemonLookups(t)
		f := &dsjFixture{startFixture: newStartFixtureWith(t, func(x *mrRun) { preflightDevDrive(x, true) })}
		f.planner = managedPlanner{plan: f.m.cfg.Plan, boundFacts: f.m.cfg.Plan}
		f.dsjCompose(f.m.drive)
		if f.m.drive.life != driveLifecycle(f.m.ctl) {
			t.Fatal("drive lost the composed controller")
		}
		starts := f.x.broker.starts()
		id := f.card()
		digest := f.seat.digest(id)
		f.approve(id)
		r := f.start(id, "approved")
		f.m.startWorkers.Wait()
		var got struct{ Receipt clientapi.LeadReceipt }
		if !r.OK || json.Unmarshal(r.Result, &got) != nil || got.Receipt.Result != resultNotDone || got.Receipt.Reason != codeDriveLaunchRefused {
			t.Fatalf("refused bind receipt = %+v", r)
		}
		checkPreflightBind(t, f.x.home, id, digest)
		if len(f.home.calls) != 0 || f.x.broker.starts() != starts || lookups.Load() != 1 {
			t.Fatalf("fixture binds %d, launcher starts %d, daemon lookups %d", len(f.home.calls), f.x.broker.starts()-starts, lookups.Load())
		}
	})

	// This checks the bind request over the fixture's lifecycle. ComposedApprovalReachesTheHome covers the composed controller.
	t.Run("ApprovalLeadsToOneBind", func(t *testing.T) {
		f := dsjNew(t)
		f.home.reply = func(homeclient.BindRequest) (launchrec.Verified, error) {
			return launchrec.Verified{}, homeclient.ErrRefused
		}
		f.dsjCompose(f.drive)
		id := f.card()
		digest := f.seat.digest(id)
		f.approve(id)
		r := f.start(id, "approved")
		if !r.OK || !strings.Contains(string(r.Result), `"result":"not-done"`) {
			t.Fatalf("refused bind receipt = %+v", r)
		}
		var d launchrec.Decision
		if err := json.Unmarshal(f.bind().Decision, &d); err != nil || d.CardID != id || d.CardSHA256 != digest ||
			d.Kind != launchrec.DecisionKindSeatStart || len(f.home.calls) != 0 {
			t.Fatalf("bind decision = %+v, error %v, additional binds %d", d, err, len(f.home.calls))
		}
		f.dsjNoLaunch()
	})

	t.Run("WaiverWithoutTheWordRefused", func(t *testing.T) {
		f := dsjNew(t)
		f.act = devPK4Act("another-check")
		f.dsjCompose(f.drive)
		f.dsjPolicyRefused(judgeVerdictRequired.Error())
		f.act = devPK4Act(pk4WaiverCheck)
		f.card() // The refused request spent neither the pending slot nor the spacing budget.
	})

	t.Run("WaiverNotValidRefused", func(t *testing.T) {
		for _, state := range []activation.State{{Status: activation.Invalid}, {Status: activation.Valid}} {
			f := dsjNew(t)
			f.act = state
			f.dsjCompose(f.drive)
			f.dsjPolicyRefused(judgeWaiverUnavailable.Error())
		}
	})

	t.Run("DevRecheckRefused", func(t *testing.T) {
		f := dsjNew(t)
		plan, err := f.planner.PlanStart("alpha", planRoleWord)
		if err != nil {
			t.Fatal(err)
		}
		var got StartGrant
		f.m.cfg.DeskRecheck = func(_ context.Context, g StartGrant) error {
			got = g
			return errors.New("example refusal")
		}
		f.dsjCompose(f.drive)
		f.dsjPolicyRefused(judgeDevRecheck.Error())
		if got.Root || got.Approve || got.Project != plan.Project || got.Role != plan.Role || got.Target != plan.Target || got.Launch != plan.Launch || got.Start != plan.Start {
			t.Fatalf("recheck grant = %+v, plan = %+v", got, plan)
		}
	})

	t.Run("ControlNotOffRefused", func(t *testing.T) {
		for _, edit := range []func(*StartPlan){
			func(p *StartPlan) { p.Start.Provider.RemoteControlOff = false },
			func(p *StartPlan) { p.Start.Provider.WorkspaceHooksOff = false },
			func(p *StartPlan) { p.Start.Provider.HookSettingsReadOnly = false },
		} {
			f := dsjNew(t)
			f.dsjEditPlan(edit)
			f.dsjCompose(f.drive)
			f.dsjPolicyRefused(judgeControlNotOff.Error())
		}
	})

	t.Run("PlanKeyMismatchRefused", func(t *testing.T) {
		for _, edit := range []func(*StartPlan){
			func(p *StartPlan) { p.Start.Key.Home = "another-home" },
			func(p *StartPlan) { p.Start.Key.Project = "another-project" },
			func(p *StartPlan) { p.Start.Key.Role = "another-role" },
		} {
			f := dsjNew(t)
			f.dsjEditPlan(edit)
			f.dsjCompose(f.drive)
			f.dsjPolicyRefused(judgePlanKey.Error())
		}
	})

	t.Run("WithoutDriveOrRecheckNoJudge", func(t *testing.T) {
		for _, missing := range []string{"drive", "recheck"} {
			f := dsjNew(t)
			drive := f.drive
			if missing == "drive" {
				drive = nil
			} else {
				f.m.cfg.DeskRecheck = nil
			}
			s := f.dsjCompose(drive)
			if s.judge != nil || s.drive != nil {
				t.Fatalf("judge or drive present without %s", missing)
			}
			f.dsjPolicyRefused("no judge in this build")
		}
	})

	t.Run("WaiverLosesTheWordBeforeStart", func(t *testing.T) {
		f := dsjNew(t)
		f.dsjCompose(f.drive)
		id := f.card()
		f.approve(id)
		f.act = devPK4Act("another-check")
		f.dsjStartForbidden(id, "changed-waiver")
	})

	t.Run("RefusalNamesNoValue", dsjRefusalNamesNoValue)
	t.Run("JudgeOrder", dsjJudgeOrder)
}

func dsjRefusalNamesNoValue(t *testing.T) {
	const budget, provider, sandbox, workspace = "budget-marker", "provider-marker", "sandbox-marker", "workspace-marker"
	const reason, recheck = "waiver-marker", "recheck-marker"
	for _, code := range []deskJudgeError{judgeNotComposed, judgePlanKey, judgeControlNotOff, judgeWaiverUnavailable, judgeVerdictRequired, judgeDevRecheck} {
		t.Run(string(code), func(t *testing.T) {
			f := dsjNew(t)
			f.dsjEditPlan(func(p *StartPlan) {
				p.Start.Budget, p.Start.Provider.Name = budget, provider
				p.Start.Sandbox.Profile, p.Start.Workspace = sandbox, workspace
				if code == judgePlanKey {
					p.Start.Key.Role = "different-role"
				}
				if code == judgeControlNotOff {
					p.Start.Provider.WorkspaceHooksOff = false
				}
			})
			f.act.Verified.Record.Waiver.Reason = reason
			switch code {
			case judgeNotComposed:
				f.drive.readActivation = nil
			case judgeWaiverUnavailable:
				f.act.Status = activation.Invalid
			case judgeVerdictRequired:
				f.act.Verified.Record.Waiver.AbsentChecks = nil
			case judgeDevRecheck:
				f.m.cfg.DeskRecheck = func(context.Context, StartGrant) error { return errors.New(recheck) }
			}
			f.dsjCompose(f.drive)
			r := f.dsjPolicyRefused(code.Error())
			response, err := json.Marshal(r.Error)
			if err != nil {
				t.Fatal(err)
			}
			for _, marker := range []string{budget, provider, sandbox, workspace, reason, recheck} {
				if strings.Contains(string(response), marker) || strings.Contains(f.x.log.String(), marker) {
					t.Errorf("refusal disclosed %q", marker)
				}
			}
		})
	}
}

func dsjJudgeOrder(t *testing.T) {
	start := cgStartBlock()
	plan := StartPlan{Project: start.Key.Project, Role: planRoleWord, Start: start}
	for _, tc := range []struct {
		input           string
		want            error
		reads, rechecks int
	}{
		{"no reader", judgeNotComposed, 0, 0},
		{"no recheck", judgeNotComposed, 0, 0},
		{"no home", judgeNotComposed, 0, 0},
		{"wrong role and matching key", judgePlanKey, 0, 0},
		{"bad key and control", judgePlanKey, 0, 0},
		{"control on", judgeControlNotOff, 0, 0},
		{"invalid waiver", judgeWaiverUnavailable, 1, 0},
		{"missing word", judgeVerdictRequired, 1, 0},
		{"failed recheck", judgeDevRecheck, 1, 1},
		{"eligible", nil, 1, 1},
	} {
		t.Run(tc.input, func(t *testing.T) {
			p, home := plan, start.Key.Home
			reads, rechecks := 0, 0
			read := func() activation.State {
				reads++
				switch tc.input {
				case "invalid waiver":
					return activation.State{Status: activation.Invalid}
				case "missing word":
					return devPK4Act("another-check")
				}
				return devPK4Act(pk4WaiverCheck)
			}
			recheck := func(context.Context, StartGrant) error {
				rechecks++
				if reads != 1 {
					t.Error("recheck preceded the waiver read")
				}
				if tc.input == "failed recheck" {
					return errors.New("example refusal")
				}
				return nil
			}
			switch tc.input {
			case "no reader":
				read = nil
			case "no recheck":
				recheck = nil
			case "no home":
				home = ""
			case "wrong role and matching key":
				p.Role, p.Start.Key.Role = "other", "other"
			case "bad key and control":
				p.Start.Key.Project = "other"
				p.Start.Provider.RemoteControlOff = false
			case "control on":
				p.Start.Provider.RemoteControlOff = false
			}
			err := devRootWordsJudge(read, recheck, home, p)
			if err != tc.want || reads != tc.reads || rechecks != tc.rechecks {
				t.Fatalf("judge = %v, reads %d, rechecks %d; want %v, %d, %d", err, reads, rechecks, tc.want, tc.reads, tc.rechecks)
			}
		})
	}
}
