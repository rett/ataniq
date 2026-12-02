package leaddaemon

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"ataniq/internal/approval/controlcard"
	"ataniq/internal/assignment"
	"ataniq/internal/assignment/launchrec"
	"ataniq/internal/clientapi"
	"ataniq/internal/deskcontrol"
	"ataniq/internal/dispatch/admission"
	"ataniq/internal/homeclient"
	"ataniq/internal/homegate"
	"ataniq/internal/launcher/brokerwire"
	"ataniq/internal/leadlifecycle"
	"ataniq/internal/leadregistry"
	"ataniq/internal/leadrole"
	"ataniq/internal/leadunit"
	"ataniq/internal/unitid"
)

// requested launches the lead of project and writes its holder's entry
// requested, as a daemon does just before it sends the start.
func (r *mrRig) requested(project string) ([]byte, leadregistry.Intent) {
	r.t.Helper()
	line, in := r.launch(project)
	if _, err := r.reg.RecordDispatch(mrRole(r.t, project), assignment.LaunchID{Epoch: in.Epoch, Intent: in.ID}, unitid.Holder,
		leadregistry.DispatchChange{Stage: leadregistry.StageRequested}); err != nil {
		r.t.Fatal(err)
	}
	return line, in
}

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

	t.Run("NoHomeCallBeforeServe", func(t *testing.T) {
		r := newMRRig(t)
		r.define("alpha")
		x := newMRRun(t, r)
		x.start()
		x.mu.Lock()
		before := x.readyAt
		x.mu.Unlock()
		if before != 0 {
			t.Fatalf("the home was dialled %d times before Ready", before)
		}
		select {
		case <-x.home.dial:
		case <-time.After(30 * time.Second):
			t.Fatal("the launch check never dialled the home")
		}
	})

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
		if x.home.dials() != 0 {
			t.Fatal("a refused daemon called the home")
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

	t.Run("HomeDownServesStop", func(t *testing.T) {
		r := newMRRig(t)
		role := r.define("alpha")
		_, in := r.requested("alpha")
		x := newMRRun(t, r)
		x.home.setDown(true)
		m := x.start()
		x.firstSleep()
		dials := x.home.dials()
		launch := assignment.LaunchID{Epoch: in.Epoch, Intent: in.ID}
		if _, err := m.stopLaunch(bg, r.key("alpha"), role, launch); err != nil {
			t.Fatalf("stopLaunch: %v", err)
		}
		if x.home.dials() != dials {
			t.Fatal("the stop called the home")
		}
		entries, err := m.reg.Dispatches(role)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range entries {
			if e.Open() {
				t.Fatalf("the entry %s is still %s", e.Purpose, e.Stage)
			}
		}
		if b := x.broker.starts(); b != 0 {
			t.Fatalf("%d starts reached the launcher", b)
		}
	})

	t.Run("ActivationAbsentServesStopRefusesStart", func(t *testing.T) {
		r := newMRRig(t)
		role := r.define("alpha")
		r.define("beta")
		_, in := r.requested("alpha")
		x := newMRRun(t, r)
		x.cfg.Home.Activation = homeclient.LocalActivation{}
		m := x.start()
		x.firstSleep()
		if err := m.home.StartAllowed(r.key("beta")); !errors.Is(err, homeclient.ErrActivationOff) {
			t.Fatalf("StartAllowed: %v", err)
		}
		if code := StartRefusalCode(m.starter.Begin(r.rootGrant("beta"))); code != startNotBuilt {
			t.Fatalf("Begin: %s", code)
		}
		if _, err := m.stopLaunch(bg, r.key("alpha"), role, assignment.LaunchID{Epoch: in.Epoch, Intent: in.ID}); err != nil {
			t.Fatalf("a stop with the activation absent: %v", err)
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

	t.Run("ActivationMismatchRefusesStart", func(t *testing.T) {
		r := newMRRig(t)
		r.define("alpha")
		x := newMRRun(t, r)
		x.home.setActivation(homegate.Activation{Present: true, Digest: mrHex("0badd1e5")})
		m := x.start()
		x.firstSleep()
		if err := m.home.StartAllowed(r.key("alpha")); !errors.Is(err, homeclient.ErrActivationMiss) {
			t.Fatalf("StartAllowed: %v", err)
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

	t.Run("LogIDAbsentServesRefusesStart", func(t *testing.T) {
		r := newMRRig(t)
		r.define("alpha")
		x := newMRRun(t, r)
		x.cfg.Home.Gate.Home.LogID = ""
		m := x.start()
		x.firstSleep()
		if n := x.home.dials(); n != 0 {
			t.Fatalf("a home pin without a log id dialled %d times", n)
		}
		if err := m.home.StartAllowed(r.key("alpha")); !errors.Is(err, homeclient.ErrPinIncomplete) {
			t.Fatalf("StartAllowed: %v", err)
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

	t.Run("LaunchCheckRetries", func(t *testing.T) {
		r := newMRRig(t)
		r.define("alpha")
		x := newMRRun(t, r)
		x.home.setDown(true)
		x.start()
		want := []time.Duration{1, 2, 4, 8, 16, 32, 60, 60}
		for i, w := range want {
			if d := x.clock.next(t); d != w*time.Second {
				t.Fatalf("wait %d is %s, want %s", i, d, w*time.Second)
			}
			if n := x.home.dials(); n != i+1 {
				t.Fatalf("round %d dialled %d times", i, n)
			}
			x.clock.wake <- struct{}{}
		}
		if d := x.clock.next(t); d != time.Minute {
			t.Fatalf("the wait after the cap is %s", d)
		}
		if n := strings.Count(x.log.String(), "the launch check failed (home-unreachable)"); n != 1 {
			t.Fatalf("the same code was logged %d times", n)
		}
		// The home comes back: it is reached, and the next refusal is the
		// view's, which no witness verifier can make fresh.
		x.home.setDown(false)
		x.clock.wake <- struct{}{}
		x.clock.next(t)
		if !strings.Contains(x.log.String(), "the launch check failed (witness-stale)") {
			t.Fatalf("log:\n%s", x.log)
		}
	})

	t.Run("EvidenceInhibitsOnlyKey", func(t *testing.T) {
		r := newMRRig(t)
		r.define("alpha")
		r.define("beta")
		line, _ := r.launch("alpha")
		holder, _ := mrUnits(t, line)
		x := newMRRun(t, r)
		x.broker.consume(holder)
		m := x.start()
		x.firstSleep()
		inh, err := m.reg.Inhibitions()
		if err != nil || len(inh) != 1 || inh[0].Key != r.key("alpha") {
			t.Fatalf("inhibitions %+v %v", inh, err)
		}
		if err := m.home.StartAllowed(r.key("alpha")); !errors.Is(err, homeclient.ErrInhibited) {
			t.Fatalf("alpha: %v", err)
		}
		if err := m.home.StartAllowed(r.key("beta")); errors.Is(err, homeclient.ErrInhibited) || !errors.Is(err, homeclient.ErrWitnessStale) {
			t.Fatalf("beta: %v", err)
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

	t.Run("WitnessPortAbsentRefusesStart", func(t *testing.T) {
		r := newMRRig(t)
		r.define("alpha")
		x := newMRRun(t, r)
		m := x.start()
		x.firstSleep()
		if err := m.home.StartAllowed(r.key("alpha")); !errors.Is(err, homeclient.ErrWitnessStale) {
			t.Fatalf("StartAllowed: %v", err)
		}
	})

}
