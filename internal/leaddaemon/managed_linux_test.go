package leaddaemon

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"ataniq/internal/approval/controlcard"
	"ataniq/internal/approval/gatehost"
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
	"ataniq/internal/managedprovision"
	"ataniq/internal/seatgate"
	"ataniq/internal/unitid"
	"ataniq/internal/viewwire"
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
	digest := strings.Repeat("12", 32)
	card := `{"kind":"start","schema":"ataniq.control-card/1","start":{"definition":{"sha256":"` + digest + `"}}}`
	return StartGrant{ApprovedCard: card, Principal: deskcontrol.Principal{Issuer: r.id.Authority, ClientID: "devlaunch-root"}, Root: true,
		Epoch: 1, Target: r.target(project), Project: project, Role: "lead",
		Start:   controlcard.Start{Definition: controlcard.Definition{SHA256: digest}, Key: controlcard.Key{Home: r.id.Authority, Project: project, Role: "lead"}, Role: "lead"},
		Approve: true, Decision: controlcard.Decision{Kind: controlcard.DecisionKindSeatStart, CardID: "cc-card-9",
			CardSHA256: managedprovision.Digest([]byte(card)), DecidedAt: "2026-03-04T05:06:07Z"}}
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

// openStream opens a desk stream of p on the composed desk with the first
// line, and returns the client's end with its reader and the answer.
func (x *mrRun) openStream(p clientapi.Principal, first string) (net.Conn, *bufio.Reader, string) {
	x.t.Helper()
	srv, cli := net.Pipe()
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		x.desk.srv.ServeConn(context.Background(), mrConn{srv, p})
	}()
	x.t.Cleanup(func() { cli.Close(); <-ended })
	cli.SetDeadline(time.Now().Add(30 * time.Second))
	if _, err := cli.Write([]byte(first + "\n")); err != nil {
		x.t.Fatal(err)
	}
	br := bufio.NewReader(cli)
	line, err := br.ReadString('\n')
	if err != nil {
		x.t.Fatalf("no answer to the open frame: %v", err)
	}
	return cli, br, line
}

// ask sends one request on a desk stream and reads its answer.
func mrAsk(t *testing.T, c net.Conn, br *bufio.Reader, target, op string) clientapi.Response {
	t.Helper()
	req := `{"protocol":"ataniq.client/2","request_id":"r","target":` + strconv.Quote(target) + `,"op":"` + op + `"}` + "\n"
	if _, err := c.Write([]byte(req)); err != nil {
		t.Fatal(err)
	}
	line, err := br.ReadBytes('\n')
	if err != nil {
		t.Fatal(err)
	}
	var resp clientapi.Response
	if err := json.Unmarshal(line, &resp); err != nil {
		t.Fatalf("answer %s: %v", line, err)
	}
	return resp
}

// capabilities opens a control stream of p on the composed desk and returns
// what its hello offers.
func (x *mrRun) capabilities(p clientapi.Principal) clientapi.TargetCapabilities {
	x.t.Helper()
	c, br, answer := x.openStream(p, `{"protocol":"ataniq.client/2","request_id":"o","frame":"open","kind":"control"}`)
	if strings.Contains(answer, `"error"`) {
		x.t.Fatalf("control open: %s", answer)
	}
	resp := mrAsk(x.t, c, br, "", clientapi.OpHello)
	var hello clientapi.ManagedHelloResult
	if !resp.OK || json.Unmarshal(resp.Result, &hello) != nil {
		x.t.Fatalf("hello: %+v", resp)
	}
	return hello.Capabilities
}

// mrWitness is a witness verifier that names the session it is given and
// counts its calls.
type mrWitness struct {
	mu    sync.Mutex
	sess  homeclient.WitnessSession
	calls int
}

func (w *mrWitness) Verify(homegate.WitnessView, *[32]byte) (homeclient.WitnessSession, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.calls++
	return w.sess, nil
}

func (w *mrWitness) called() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.calls
}

// mrKeyID is the production pins file's form of a 64-hex pin, computed here
// apart from the daemon's own mapping.
func mrKeyID(t *testing.T, pin string) string {
	t.Helper()
	b, err := hex.DecodeString(pin)
	if err != nil || len(b) != 32 {
		t.Fatalf("pin %q: %v", pin, err)
	}
	return "SHA256:" + base64.RawStdEncoding.EncodeToString(b)
}

// mrKeyCheck records the key IDs it is asked about and refuses those in
// refuse, as the production pins check does.
type mrKeyCheck struct {
	mu     sync.Mutex
	asked  [][]string
	refuse map[string]bool
}

func (k *mrKeyCheck) check(ids []string) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.asked = append(k.asked, slices.Clone(ids))
	for _, id := range ids {
		if k.refuse[id] {
			return errors.New("hostlayout: refused: production-host: production-pins: " + id)
		}
	}
	return nil
}

func TestSeatPinKeyID(t *testing.T) {
	t.Run("Vectors", func(t *testing.T) {
		for pin, want := range map[string]string{
			strings.Repeat("0", 64): "SHA256:" + strings.Repeat("A", 43),
			strings.Repeat("f", 64): "SHA256:" + strings.Repeat("/", 42) + "8",
			"000102030405060708090a0b0c0d0e0f101112131415161718191a1b1c1d1e1f": "SHA256:AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8",
		} {
			if got, err := seatPinKeyID(pin); err != nil || got != want {
				t.Fatalf("seatPinKeyID(%s) = %q, %v, want %q", pin, got, err, want)
			}
		}
	})
	t.Run("MalformedRefused", func(t *testing.T) {
		for _, pin := range []string{strings.Repeat("A", 64), strings.Repeat("0", 63), strings.Repeat("0", 65),
			strings.Repeat("0", 63) + "g", ""} {
			if got, err := seatPinKeyID(pin); err == nil || got != "" {
				t.Fatalf("seatPinKeyID(%q) = %q, %v", pin, got, err)
			}
		}
	})
}

func TestManagedStartup(t *testing.T) {
	bg := context.Background()

	t.Run("Order", func(t *testing.T) {
		r := newMRRig(t)
		r.define("alpha")
		x := newMRRun(t, r)
		x.start()
		x.firstSleep()
		want := []string{"registry", "home-client", "serve-check", "launcher-client", "reconcile", "restart",
			"daemon-socket", "desk", "admin", "gate", "ready", "launch-check"}
		if got := x.traceList(); !slices.Equal(got[:len(want)], want) {
			t.Fatalf("order %v, want %v", got, want)
		}
		x.mu.Lock()
		steps, opens := append([]Step(nil), x.steps...), x.opens
		x.mu.Unlock()
		wantSteps := []Step{StepConfig, StepState, StepLock, StepSocketLock, StepRegistry, StepManager, StepReconcile, StepStaleSocket, StepSocket, StepServe}
		if !slices.Equal(steps, wantSteps) {
			t.Fatalf("steps %v", steps)
		}
		if opens != 1 || x.desk == nil || x.gate.served != 1 || x.home.dials() < 1 {
			t.Fatalf("opens %d, desk %v, gate %d, dials %d", opens, x.desk != nil, x.gate.served, x.home.dials())
		}
	})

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
		if x.desk != nil {
			t.Fatal("a refused daemon took the desk")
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
		x.cfg.GateDir, x.cfg.ControlDir = filepath.Join(state, "gate"), filepath.Join(state, "control")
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
		if _, _, err := m.stopLaunch(bg, r.key("alpha"), role, launch); err != nil {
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
		if _, _, err := m.stopLaunch(bg, r.key("alpha"), role, assignment.LaunchID{Epoch: in.Epoch, Intent: in.ID}); err != nil {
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

	t.Run("ListenerOperationsExact", func(t *testing.T) {
		r := newMRRig(t)
		r.define("alpha")
		x := newMRRun(t, r)
		m := x.start()
		if !slices.Equal(x.gate.caps, gatehost.ControlCardCaps()) {
			t.Fatalf("gate caps %v", x.gate.caps)
		}
		owner := clientapi.Principal{Issuer: r.id.Authority, ClientID: "desk:owner"}
		caps := x.capabilities(owner)
		if len(caps) == 0 {
			t.Fatal("the desk offers nothing")
		}
		for target, ops := range caps {
			want := []string{clientapi.OpDirectoryList, clientapi.OpWindowClose, clientapi.OpDeskLock}
			if strings.HasPrefix(target, viewOpenTargetPrefix) {
				want = []string{viewwire.OpViewOpen, clientapi.OpWindowClose, clientapi.OpDeskLock,
					clientapi.OpWindowStatus, clientapi.OpWindowRequest, clientapi.OpBrakeStop}
			}
			if !slices.Equal(ops, want) {
				t.Fatalf("operations on %s = %v, want %v", target, ops, want)
			}
		}
		if m.admin == nil || x.admin == nil {
			t.Fatal("no admin service")
		}
	})

	t.Run("AdminOnlyInheritedFd", func(t *testing.T) {
		r := newMRRig(t)
		x := newMRRun(t, r)
		x.cfg.TakeAdmin = nil // the real one: no descriptor was passed in
		m := x.start()
		if !strings.Contains(x.log.String(), "admin: off: the admin socket was not taken") || m.adminL != nil {
			t.Fatalf("log:\n%s", x.log)
		}
		if _, err := os.Lstat(x.cfg.AdminSocket); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("the daemon made something at the admin socket's path: %v", err)
		}
	})

	t.Run("AdminPathNotRootRefused", func(t *testing.T) {
		r := newMRRig(t)
		x := newMRRun(t, r)
		l, err := net.Listen("unix", x.cfg.AdminSocket)
		if err != nil {
			t.Fatal(err)
		}
		defer l.Close()
		x.cfg.TakeAdmin = func(p string) (net.Listener, error) {
			if err := clientapi.CheckAdminSocketPath(p); err != nil {
				return nil, err
			}
			return nil, errors.New("a socket of the test's user passed the root check")
		}
		m := x.start()
		if m.adminL != nil || !strings.Contains(x.log.String(), "admin: off") || strings.Contains(x.log.String(), "passed the root check") {
			t.Fatalf("log:\n%s", x.log)
		}
		if _, err := os.Lstat(x.cfg.AdminSocket); err != nil {
			t.Fatalf("the socket's path was touched: %v", err)
		}
	})

	t.Run("AnchorPresentIgnoresPinFile", func(t *testing.T) {
		r := newMRRig(t)
		x := newMRRun(t, r)
		if err := os.WriteFile(x.cfg.RosterAnchor, []byte("anchor\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		m := x.start()
		x.mu.Lock()
		read := len(x.pinsRead)
		x.mu.Unlock()
		if read != 0 || x.gate.served != 0 || m.cards.Load() != nil || m.keys != nil {
			t.Fatalf("pins read %d, gate %d", read, x.gate.served)
		}
		for _, name := range []string{managedKeysFile, seatgate.KeyFile, seatgate.CertFile} {
			if _, err := os.Lstat(filepath.Join(x.cfg.GateDir, name)); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("%s was made: %v", name, err)
			}
		}
		if !strings.Contains(x.log.String(), "roster anchor") {
			t.Fatalf("log:\n%s", x.log)
		}
	})

	t.Run("NoAnchorUsesRootPins", func(t *testing.T) {
		r := newMRRig(t)
		x := newMRRun(t, r)
		x.start()
		x.mu.Lock()
		read := append([]string(nil), x.pinsRead...)
		x.mu.Unlock()
		if !slices.Equal(read, []string{x.cfg.SeatPins}) || x.gate.served != 1 ||
			!slices.Equal(x.gate.l.Pins, []string{mrSeatPin}) || x.gate.l.Addr != x.cfg.Seat.Addr {
			t.Fatalf("pins read %v, gate %+v", read, x.gate.l)
		}
		if !strings.Contains(x.log.String(), "made the gate's identity, key fingerprint "+x.gate.l.Identity.Fingerprint()) {
			t.Fatalf("log:\n%s", x.log)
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

	t.Run("ViewWithoutSecretIsNoLaunch", func(t *testing.T) {
		r := newMRRig(t)
		r.define("alpha")
		_, in := r.launch("alpha")
		r.outcome("alpha", in, leadregistry.OutcomeFailed, "")
		x := newMRRun(t, r)
		m := x.start()
		owner := clientapi.Principal{Issuer: r.id.Authority, ClientID: "desk:owner"}
		_, _, answer := x.openStream(owner, `{"protocol":"ataniq.client/2","request_id":"o","frame":"open","kind":"control"}`)
		if strings.Contains(answer, `"error"`) {
			t.Fatalf("control open: %s", answer)
		}
		st := m.desk.State(owner)
		tok, err := m.desk.IssueView(owner, st.Conn, deskcontrol.TargetRef{Target: r.target("alpha"), Launch: deskLaunchOf(in.Epoch, in.ID)})
		if err != nil {
			t.Fatalf("IssueView: %v", err)
		}
		_, br, answer := x.openStream(owner, `{"protocol":"ataniq.client/2","request_id":"v","frame":"open","kind":"view-stream","token":"`+tok+`"}`)
		if strings.Contains(answer, `"error"`) {
			t.Fatalf("view open: %s", answer)
		}
		end, err := br.ReadString('\n')
		if err != nil || !strings.Contains(end, viewwire.EndNoLaunch) {
			t.Fatalf("the view ended %q, %v", end, err)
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

	t.Run("DeskLockEndsTheControlConnection", func(t *testing.T) {
		r := newMRRig(t)
		r.define("alpha")
		x := newMRRun(t, r)
		m := x.start()
		owner := clientapi.Principal{Issuer: r.id.Authority, ClientID: "desk:owner"}
		c, br, answer := x.openStream(owner, `{"protocol":"ataniq.client/2","request_id":"o","frame":"open","kind":"control"}`)
		if strings.Contains(answer, `"error"`) {
			t.Fatalf("control open: %s", answer)
		}
		var hello clientapi.ManagedHelloResult
		if resp := mrAsk(t, c, br, "", clientapi.OpHello); !resp.OK || json.Unmarshal(resp.Result, &hello) != nil {
			t.Fatalf("hello: %+v", resp)
		}
		target := ""
		for tg, ops := range hello.Capabilities {
			if slices.Contains(ops, clientapi.OpDirectoryList) {
				target = tg
			}
		}
		if target == "" {
			t.Fatalf("the desk offers no directory: %+v", hello.Capabilities)
		}
		st := m.desk.State(owner)
		if !st.HasConn {
			t.Fatal("the desk did not take the control connection")
		}
		if err := m.desk.LockFromSeat(owner); err != nil {
			t.Fatalf("LockFromSeat: %v", err)
		}
		// The old control stream answers nothing more: the write fails or
		// the read ends, within the stream's deadline.
		req := `{"protocol":"ataniq.client/2","request_id":"r","target":` + strconv.Quote(target) + `,"op":"` + clientapi.OpDirectoryList + `"}` + "\n"
		if _, err := c.Write([]byte(req)); err == nil {
			if line, err := br.ReadString('\n'); err == nil {
				t.Fatalf("the locked desk's control stream answered %s", line)
			}
		}
		if want := "connection " + st.Conn.Short() + " ended (desk locked)"; !strings.Contains(x.log.String(), want) {
			t.Fatalf("log has no %q:\n%s", want, x.log)
		}
	})

	t.Run("WitnessPortFromTheConfig", func(t *testing.T) {
		r := newMRRig(t)
		r.define("alpha")
		x := newMRRun(t, r)
		w := &mrWitness{}
		w.sess.SessionKeyID, w.sess.Fence = x.home.session()
		x.cfg.Home.Witness = w
		m := x.start()
		x.firstSleep()
		if err := m.home.StartAllowed(r.key("alpha")); errors.Is(err, homeclient.ErrWitnessStale) {
			t.Fatalf("StartAllowed with the config's verifier: %v\nlog:\n%s", err, x.log)
		}
		if w.called() == 0 {
			t.Fatal("the config's witness verifier was never asked")
		}
	})

	t.Run("UnitsPortIsTheLauncher", func(t *testing.T) {
		r := newMRRig(t)
		role := r.define("alpha")
		// The home's record that the registry never got: its units are
		// absent and its name was never consumed (N1 C6).
		line := r.record("alpha")
		holder, workload := mrUnits(t, line)
		x := newMRRun(t, r)
		x.broker.notLoaded(holder, workload)
		x.home.mu.Lock()
		x.home.lines = [][]byte{line}
		x.home.mu.Unlock()
		m := x.start()
		x.firstSleep()
		e, err := m.reg.Get(role)
		if err != nil || e.Intent == nil {
			t.Fatalf("no launch was caught up: %v\nlog:\n%s", err, x.log)
		}
		if in := e.Intent; in.Outcome != leadregistry.OutcomeAbandoned || in.OutcomeReason != leadregistry.OutcomeReasonNeverSent {
			t.Fatalf("the caught-up launch is %s/%s\nlog:\n%s", in.Outcome, in.OutcomeReason, x.log)
		}
		if inh, err := m.reg.Inhibitions(); err != nil || len(inh) != 0 {
			t.Fatalf("inhibitions %+v %v", inh, err)
		}
		if kinds, _ := x.broker.counts(); kinds[brokerwire.KindInspect] == 0 {
			t.Fatalf("the launcher saw no inspect: %v", kinds)
		}
	})

	t.Run("DeskOffTakesNoDesk", func(t *testing.T) {
		r := newMRRig(t)
		x := newMRRun(t, r)
		x.cfg.DeskOff = "the service accounts could not all be read"
		took := 0
		take := x.cfg.TakeDesk
		x.cfg.TakeDesk = func(h clientapi.ManagedHandler, mo clientapi.ManagedOptions, o clientapi.DeskOptions) (DeskServer, error) {
			took++
			return take(h, mo, o)
		}
		m := x.start()
		if took != 0 || m.deskSrv != nil || m.admin != nil || m.adminL != nil {
			t.Fatalf("desk taken %d times, desk %v, admin %v, admin socket %v", took, m.deskSrv != nil, m.admin != nil, m.adminL != nil)
		}
		if !strings.Contains(x.log.String(), "desk: off: the service accounts could not all be read") {
			t.Fatalf("log:\n%s", x.log)
		}
	})

	t.Run("KeyCheckSeesTheSeatPinsAndTheGateKey", func(t *testing.T) {
		r := newMRRig(t)
		x := newMRRun(t, r)
		k := &mrKeyCheck{}
		x.cfg.KeyCheck = k.check
		x.start()
		if x.gate.served != 1 {
			t.Fatalf("gate served %d times\nlog:\n%s", x.gate.served, x.log)
		}
		want := []string{mrKeyID(t, x.gate.l.Identity.Fingerprint()), mrKeyID(t, mrSeatPin)}
		k.mu.Lock()
		defer k.mu.Unlock()
		if len(k.asked) != 1 || !slices.Equal(k.asked[0], want) {
			t.Fatalf("the key check was asked %v, want %v", k.asked, want)
		}
	})

	t.Run("KeyCheckRefusalLeavesTheSeatOff", func(t *testing.T) {
		r := newMRRig(t)
		x := newMRRun(t, r)
		k := &mrKeyCheck{refuse: map[string]bool{mrKeyID(t, mrSeatPin): true}}
		x.cfg.KeyCheck = k.check
		m := x.start()
		if x.gate.served != 0 || m.cards.Load() != nil || m.admin != nil || m.adminL != nil || m.keys != nil {
			t.Fatalf("gate %d, cards %v, admin %v, admin socket %v", x.gate.served, m.cards.Load() != nil, m.admin != nil, m.adminL != nil)
		}
		if log := x.log.String(); !strings.Contains(log, "seat gate: off:") || !strings.Contains(log, "production-host") {
			t.Fatalf("log:\n%s", log)
		}
	})

	t.Run("StartKeyNotTheGrantsLeadRefused", func(t *testing.T) {
		r := newMRRig(t)
		r.define("alpha")
		x := newMRRun(t, r)
		m := x.start()
		for name, mod := range map[string]func(*StartGrant){
			"another role": func(g *StartGrant) { g.Start.Key.Role = "other" },
			"another home": func(g *StartGrant) { g.Start.Key.Home = mrHex("e5") },
		} {
			g := r.rootGrant("alpha")
			mod(&g)
			if code := StartRefusalCode(m.starter.Begin(g)); code != startTargetMoved {
				t.Fatalf("%s: %s", name, code)
			}
		}
	})

	t.Run("ShutdownInOrder", func(t *testing.T) {
		r := newMRRig(t)
		x := newMRRun(t, r)
		x.start()
		if err := x.stop(); err != nil {
			t.Fatalf("stop: %v", err)
		}
		want := []string{"gate", "admin", "desk", "loop", "socket", "registry", "socket-lock", "lock"}
		if got := x.stopList(); !slices.Equal(got, want) {
			t.Fatalf("shutdown %v, want %v", got, want)
		}
		x.mu.Lock()
		last := x.steps[len(x.steps)-1]
		x.mu.Unlock()
		if last != StepShutdown || x.gate.stopped != 1 || x.desk.closed == 0 {
			t.Fatalf("last step %s, gate stopped %d, desk closed %d", last, x.gate.stopped, x.desk.closed)
		}
		if _, err := os.Lstat(filepath.Join(x.cfg.RuntimeDir, clientapi.SocketName)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("the socket is left: %v", err)
		}
	})
}
