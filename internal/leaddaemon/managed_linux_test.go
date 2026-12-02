package leaddaemon

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"ataniq/internal/approval/controlcard"
	"ataniq/internal/assignment"
	"ataniq/internal/assignment/launchrec"
	"ataniq/internal/clientapi"
	"ataniq/internal/deskcontrol"
	"ataniq/internal/dispatch/admission"
	"ataniq/internal/homeclient"
	"ataniq/internal/launcher/brokerwire"
	"ataniq/internal/leadlifecycle"
	"ataniq/internal/leadregistry"
	"ataniq/internal/leadrole"
	"ataniq/internal/leadunit"
)

// rootGrant is an approved grant of the dev request's root desk for the lead
// of project, which follows no launch.
func (r *mrRig) rootGrant(project string) StartGrant {
	return StartGrant{Principal: deskcontrol.Principal{Issuer: r.id.Authority, ClientID: "devlaunch-root"}, Root: true,
		Epoch: 1, Target: r.target(project), Project: project, Role: "lead",
		Start:   controlcard.Start{Key: controlcard.Key{Home: r.id.Authority, Project: project, Role: "lead"}, Role: "lead"},
		Approve: true, Decision: controlcard.Decision{Kind: controlcard.DecisionKindSeatStart, CardID: "card-9",
			CardSHA256: strings.Repeat("d5", 32), DecidedAt: "2026-03-04T05:06:07Z"}}
}

func wantExit(t *testing.T, x *mrRun, err error, code int, part string) {
	t.Helper()
	if ExitCode(err) != code || !strings.Contains(err.Error(), part) {
		t.Fatalf("RunManaged: %v (exit %d), want exit %d with %q\nlog:\n%s", err, ExitCode(err), code, part, x.log)
	}
}

// mrAccept is a preflight that lets every start go ahead.
type mrAccept struct{}

func (mrAccept) Check(context.Context, leadrole.Role, leadregistry.Entry) error { return nil }

// mrBindHome is the controller's home for a bound start: Bind runs during
// and then returns the record line, verified.
type mrBindHome struct {
	r      *mrRig
	line   []byte
	during func()
}

func (h *mrBindHome) Bind(context.Context, homeclient.BindRequest) (launchrec.Verified, error) {
	if h.during != nil {
		h.during()
	}
	return launchrec.VerifyForStop(h.line, launchrec.Expect{HomeKey: mrHomePub(), LogID: mrLog,
		Authority: h.r.id.Authority, Incarnation: h.r.id.Incarnation, BootID: mrBoot})
}

func (h *mrBindHome) StillValid(launchrec.Verified) error { return nil }

func (h *mrBindHome) LiveSource() admission.LiveSource { return nil }

func TestManagedStartup(t *testing.T) {
	bg := context.Background()

	t.Run("RegistryReplayFailRefuses", func(t *testing.T) {
		r := newMRRig(t)
		r.define("alpha")
		r.define("beta")
		_, in := r.launch("alpha")
		r.outcome("alpha", in, leadregistry.OutcomeFailed, "")
		r.record("alpha") // the home's next record, which the registry never got
		r.launch("beta")  // the registry takes it: its sequence is only above
		x := newMRRun(t, r)
		wantExit(t, x, x.launch(), ExitRegistry, "serve check")
		if _, err := os.Lstat(filepath.Join(x.cfg.RuntimeDir, clientapi.SocketName)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("a refused daemon made its socket: %v", err)
		}
	})

	t.Run("V2RegistryRefused", func(t *testing.T) {
		r := newMRRig(t)
		x := newMRRun(t, r)
		state := filepath.Join(mrTemp(t), "s")
		id, err := leadregistry.InitInstance(state, RegistryDirName, "")
		if err != nil {
			t.Fatal(err)
		}
		journal := filepath.Join(state, RegistryDirName, leadregistry.FileName)
		before, _ := os.ReadFile(journal)
		x.cfg.StateDir, x.cfg.Instance = state, id
		wantExit(t, x, x.launch(), ExitRegistry, "not a managed one")
		if after, _ := os.ReadFile(journal); string(after) != string(before) {
			t.Fatal("the version 2 journal changed")
		}
	})

	t.Run("ActivationAbsentLauncherZeroUnits", func(t *testing.T) {
		r := newMRRig(t)
		r.define("alpha")
		x := newMRRun(t, r)
		x.cfg.Home.Activation = homeclient.LocalActivation{}
		m := x.start()
		if code := StartRefusalCode(m.starter.Begin(r.rootGrant("alpha"))); code != startNotBuilt {
			t.Fatalf("Begin: %s", code)
		}
		kinds, _ := x.broker.counts()
		if x.broker.starts() != 0 || len(kinds) != 0 {
			t.Fatalf("the launcher saw %v", kinds)
		}
	})

	t.Run("NoUserManagerBuilt", func(t *testing.T) {
		r := newMRRig(t)
		x := newMRRun(t, r)
		built := 0
		x.cfg.NewManager = func(context.Context) (leadunit.Manager, error) { built++; return nil, nil }
		wantExit(t, x, x.launch(), ExitConfig, "no systemd user manager")
		if _, err := os.Lstat(x.cfg.RuntimeDir); built != 0 || !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("built %d, runtime folder %v", built, err)
		}
		// A daemon that serves never built one either.
		x = newMRRun(t, newMRRig(t))
		m := x.start()
		if m.NewManager != nil {
			t.Fatal("the composed daemon has a manager factory")
		}
	})

	t.Run("NoServeHook", func(t *testing.T) {
		r := newMRRig(t)
		x := newMRRun(t, r)
		hooked := 0
		x.cfg.ServeHook = func(l net.Listener, _ *clientapi.Options) (net.Listener, func(), error) { hooked++; return l, nil, nil }
		wantExit(t, x, x.launch(), ExitConfig, "no serve hook")
		if hooked != 0 {
			t.Fatal("the hook was called")
		}
	})

	t.Run("OwnSocketHelloAndStatusOnly", func(t *testing.T) {
		r := newMRRig(t)
		r.define("alpha")
		x := newMRRun(t, r)
		x.start()
		c, err := clientapi.Dial(bg, filepath.Join(x.cfg.RuntimeDir, clientapi.SocketName))
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		if h, err := c.Hello(bg); err != nil || h.DevLaunch != nil {
			t.Fatalf("hello: %+v %v", h, err)
		}
		st, err := c.Status(bg)
		if err != nil || len(st.Leads) != 1 || st.Leads[0].Role != "alpha/lead" {
			t.Fatalf("status: %+v %v", st, err)
		}
		for _, op := range []string{"lead.start", "lead.stop", "directory.list", "view.open", "owner.hello", "canary.start"} {
			if err := c.Call(bg, op, struct{}{}, nil); err == nil {
				t.Fatalf("the daemon socket served %s", op)
			}
		}
	})

	t.Run("RecheckBFailWritesAbandoned", func(t *testing.T) {
		// The lead's first launch: its shown state admits one.
		r := newMSRig(t, false)
		role := mrRole(t, "alpha")
		adm, err := r.d.desk.Admit(r.owner(), r.conn, deskcontrol.AdmitRequest{CommandID: "start-1", Epoch: r.epoch,
			Ref: deskcontrol.TargetRef{Target: r.target("alpha"), Launch: r.follow}, Op: deskcontrol.OpStart,
			PayloadDigest: strings.Repeat("e7", 32)})
		if err != nil {
			t.Fatalf("Admit: %v", err)
		}
		before, after := r.starter(nil).startRechecks(r.grant()).For(&adm)
		line := r.record("alpha")
		home := &mrBindHome{r: r.mrRig, line: line, during: func() {
			// The desk is locked between the bind's request and its reply.
			if err := r.d.desk.LockFromSeat(r.owner()); err != nil {
				t.Error(err)
			}
		}}
		b := newMRBroker()
		ctl, err := managedController(r.reg, launcherFuncs(b.client(t)), home, mrAccept{}, leadunit.SystemClock{})
		if err != nil {
			t.Fatal(err)
		}
		_, err = ctl.StartBound(bg, leadlifecycle.BoundStart{Role: role, RequestID: strings.Repeat("3a", 16),
			Holder: assignment.Binding{Kind: "managed", Store: launchrec.DaemonStore, ID: "bind-alpha",
				Authority: r.id.Authority, Incarnation: r.id.Incarnation, Conversation: "conversation-1"},
			BeforeBind: before, AfterBind: after})
		if !errors.Is(err, leadlifecycle.ErrRecheck) {
			t.Fatalf("StartBound: %v", err)
		}
		cur := r.current("alpha")
		v, _ := launchrec.Decode(line)
		if cur.ID != v.LaunchIntent || cur.Outcome != leadregistry.OutcomeAbandoned || cur.OutcomeReason != leadregistry.OutcomeReasonDeskLocked {
			t.Fatalf("the launch is %s/%s", cur.Outcome, cur.OutcomeReason)
		}
		if b.starts() != 0 {
			t.Fatal("a start reached the launcher")
		}
	})

	t.Run("ScratchProjectRefused", func(t *testing.T) {
		r := newMRRig(t)
		x := newMRRun(t, r)
		m := x.start()
		for _, project := range []string{leadrole.ScratchPrefix + "alpha", leadrole.ThrowawayPrefix + "alpha"} {
			if code := StartRefusalCode(m.starter.Begin(r.rootGrant(project))); code != startScratchProject {
				t.Fatalf("%s: %s", project, code)
			}
		}
	})

	t.Run("NoReleaseHolderZeroExecs", func(t *testing.T) {
		r := newMRRig(t)
		r.define("alpha")
		x := newMRRun(t, r)
		m := x.start()
		if code := StartRefusalCode(m.starter.Begin(r.rootGrant("alpha"))); code != startNotBuilt {
			t.Fatalf("Begin: %s", code)
		}
		kinds, _ := x.broker.counts()
		for k := range kinds {
			if k != brokerwire.KindConsumed && k != brokerwire.KindInspect {
				t.Fatalf("the launcher saw kind %d", k)
			}
		}
		if x.broker.starts() != 0 || m.starter.drive != nil {
			t.Fatal("a start reached the launcher, or a drive is wired")
		}
	})

}
