//go:build linux && ataniq_devlaunch

package leaddaemon

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"maps"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"ataniq/internal/assignment"
	"ataniq/internal/clientapi"
	"ataniq/internal/controljournal"
	"ataniq/internal/deskcontrol"
	"ataniq/internal/leadholder/wire"
	"ataniq/internal/leadlifecycle"
	"ataniq/internal/leadregistry"
	"ataniq/internal/leadrole"
	"ataniq/internal/leadunit"
	"ataniq/internal/unitid"
)

const raProject = "alpha"

// raRig is a daemon as it is after its restart pass and before its closer
// runs, with one lead that was left running, and the handover's record of it.
// The registry, the controller, the journal and the closer are the real ones.
// The launcher and the holder are fakes that answer as for a healthy lead.
type raRig struct {
	*rpRig
	m      *managedDaemon
	role   leadrole.Role
	launch assignment.LaunchID
	h      *leadHandover

	// peers serve the holder's connections, one after the other; none is a
	// healthy holder.
	peers []pk4Peer
	net   *pk4Net
	dials atomic.Int32
	// dialErr, when set, refuses the dial.
	dialErr error

	mu sync.Mutex
	// unit changes what the launcher shows of a unit, and inspect, when set,
	// answers in its place.
	unit    func(*leadunit.State)
	inspect func(context.Context) error
	looks   int
}

// raUnits is the launcher's handle on the launch: it answers Inspect, and
// anything else that is asked of it fails the test by its nil interface.
type raUnits struct {
	leadlifecycle.LaunchUnits
	x *raRig
}

func (u raUnits) Inspect(ctx context.Context, name string) (leadunit.State, error) {
	x := u.x
	x.mu.Lock()
	defer x.mu.Unlock()
	x.looks++
	if x.inspect != nil {
		return leadunit.State{}, x.inspect(ctx)
	}
	st := leadunit.State{Unit: name, Names: []string{name}, Loaded: true, Active: leadunit.ActiveActive}
	switch lead := x.h.Leads[0]; name {
	case lead.Holder.Unit:
		st.InvocationID, st.ControlGroup = "inv-holder", "/test.slice/holder.service"
	case lead.Workload.Unit:
		st.InvocationID, st.ControlGroup = "inv-workload", "/test.slice/workload.service"
	}
	if x.unit != nil {
		x.unit(&st)
	}
	return st, nil
}

func newRARig(t *testing.T) *raRig {
	t.Helper()
	x := &raRig{rpRig: newRPRig(t), role: mrRole(t, raProject)}
	both := []leadregistry.DispatchStage{rpReq, rpObs}
	x.launch = x.rpRig.launch(raProject, both, both, leadregistry.OutcomeLaunched)
	x.compose()
	return x
}

// compose makes the daemon over the rig's registry, and the record of the
// role's launch x.launch.
func (x *raRig) compose() {
	t := x.t
	t.Helper()
	reg := x.r.reg
	if _, err := reg.SetDesired(x.role, leadregistry.DesiredRunning); err != nil {
		t.Fatal(err)
	}
	pin := pinDigest(t, x.r)
	journal, err := openManagedJournal(x.r.state, filepath.Join(x.r.state, "control"), filepath.Join(x.r.state, SeatGateDirName),
		x.r.id.Binding, controljournal.Options{Now: time.Now, Rand: rand.Reader}, false, mrBoot, func(*managedJournal) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { journal.Close() })

	h := handoverOf(t, 1)
	h.ControlPinSHA256, h.BootID = pin, mrBoot
	lead := &h.Leads[0]
	lead.Role, lead.LaunchEpoch, lead.LaunchIntent = x.role, x.launch.Epoch, x.launch.Intent
	lead.Waiver = handoverOwnWaiver{Digest: mrHex("44556677"), NotAfter: dtT0.Add(time.Hour), BootLimitNS: handoverTestNow + uint64(time.Hour)}
	entries, err := reg.Dispatches(x.role)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.Launch != x.launch {
			continue
		}
		u := handoverUnit{Unit: e.Name, Invocation: "inv-" + string(e.Purpose), ControlGroup: "/test.slice/" + string(e.Purpose) + ".service"}
		if e.Purpose == unitid.Holder {
			lead.Holder = u
		} else {
			lead.Workload = u
		}
	}
	// The record is one that a file can carry.
	if member := h.problem(); member != "" {
		t.Fatalf("the rig's handover has a bad %s", member)
	}
	x.h = h

	ctl, err := managedController(reg, leadlifecycle.LauncherFuncs{
		LaunchFunc:   func([]byte) (leadlifecycle.LaunchUnits, error) { return raUnits{x: x}, nil },
		ConsumedFunc: func(context.Context, string) (bool, bool, string, error) { panic("asked what was consumed") },
	}, nil, refusePreflight{}, x.clock)
	if err != nil {
		t.Fatal(err)
	}
	if err := restartPass(reg, x.closer, x.closer.logf); err != nil {
		t.Fatal(err)
	}
	x.m = &managedDaemon{
		banner: &clientapi.DevLaunch{Projects: []string{raProject}},
		reg:    reg, ctl: ctl, journal: journal,
		drive: &managedDrive{closer: x.closer, secrets: newLaunchSecrets(nil), openDial: x.open,
			ptrace: func() ([]byte, error) { return []byte("2"), nil }},
	}
	x.m.Clock = x.clock
	x.m.cfg.Expiry = newDevExpiry(dtT0.Add(2*time.Hour), x.clock.Now, func() uint64 { return handoverTestNow }, nil)
}

func (x *raRig) lead() *handoverLead { return &x.h.Leads[0] }

// open is the daemon's dial of a holder.
func (x *raRig) open(ctx context.Context, holder, cgroup string) (holderDialer, error) {
	x.dials.Add(1)
	if retries(ctx) {
		x.t.Error("the dial may try more than once")
	}
	if holder != x.lead().Holder.Unit || cgroup != x.lead().Holder.ControlGroup {
		x.t.Errorf("dialled %s in %s", holder, cgroup)
	}
	if x.dialErr != nil {
		return nil, x.dialErr
	}
	if len(x.peers) == 0 {
		x.peers = []pk4Peer{x.holder().peer}
	}
	if x.net == nil {
		x.net = pk4NewNet(x.peers...)
	}
	return dvDialer{x.net}, nil
}

// holder is the launch's own holder, healthy: it has the secret and says that
// the launch is released and has not ended.
func (x *raRig) holder() *pk4Fake {
	x.t.Helper()
	f := pk4NewFake(x.t)
	f.secret = bytes.Clone(secretMarker)
	entries, err := x.r.reg.Dispatches(x.role)
	if err != nil {
		x.t.Fatal(err)
	}
	for _, e := range entries {
		if e.Launch == x.launch && e.Purpose == unitid.Holder {
			if f.binding, err = bindingOf(e.Binding); err != nil {
				x.t.Fatal(err)
			}
		}
	}
	f.status.Epoch, f.status.Lead = f.binding.Epoch, f.binding.Role
	f.status.Start = &wire.StartStatus{Phase: wire.StartReleased}
	return f
}

// kept is all that a check could have changed.
func (x *raRig) kept() string {
	x.t.Helper()
	rev, err := x.r.reg.Revision()
	if err != nil {
		x.t.Fatal(err)
	}
	var files strings.Builder
	err = filepath.WalkDir(x.r.state, func(path string, d os.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return err
		}
		b, err := os.ReadFile(path)
		fmt.Fprintf(&files, "%s %x\n", path, b)
		return err
	})
	if err != nil {
		x.t.Fatal(err)
	}
	return fmt.Sprintf("%d %t %d %v\n%s", rev, x.closer.holds(x.role), x.closer.left(), x.m.drive.secrets, files.String())
}

// check runs the checks and holds them to their rules: they change nothing,
// give a lead or a code and never both, and show no secret.
func (x *raRig) check(ctx context.Context) (*provenLead, string) {
	x.t.Helper()
	r := x.m.newReattacher(x.h)
	if r == nil {
		x.t.Fatal("no reattacher")
	}
	before := x.kept()
	p, code := r.check(ctx, *x.lead())
	if x.kept() != before {
		x.t.Error("the checks changed something")
	}
	if !x.closer.holds(x.role) {
		x.t.Error("the checks took the role out of the closing set")
	}
	if (p == nil) != (code != "") {
		x.t.Fatalf("a lead %t with the code %q", p != nil, code)
	}
	if !bytes.Equal(x.lead().Secret.bytes(), secretMarker) {
		x.t.Error("the checks changed the handover's secret")
	}
	x.noMarker(fmt.Sprint(code), fmt.Sprintf("%v %+v %#v %s %d %x", p, p, p, p, p, p), fmt.Sprintf("%v %+v %#v", r, r, r))
	if x.net != nil {
		x.net.wait(x.t)
	}
	return p, code
}

func (x *raRig) noMarker(outs ...string) {
	x.t.Helper()
	for _, out := range append(outs, x.log()) {
		wantNoMarker(x.t, "an output", out)
	}
}

// want runs the checks and wants a code, or "" for a pass.
func (x *raRig) want(code string) *provenLead {
	x.t.Helper()
	p, got := x.check(context.Background())
	if got != code {
		x.t.Fatalf("got the code %q, want %q", got, code)
	}
	return p
}

// wantInSet checks a lead that was not taken back.
func (x *raRig) wantInSet() {
	x.t.Helper()
	if !x.closer.holds(x.role) {
		x.t.Error("the role left the closing set")
	}
	if s := fmt.Sprint(x.m.drive.secrets); !strings.Contains(s, "(0 held") {
		x.t.Errorf("the table keeps a secret: %s", s)
	}
	wantHandoverWiped(x.t, "after the last step", x.h)
	x.noMarker()
}

// admitStop puts a stop command for a launch into the control journal, with an
// outcome unless that is "".
func (x *raRig) admitStop(id string, op deskcontrol.Op, launch assignment.LaunchID, res controljournal.Result) {
	x.t.Helper()
	p := x.r.owner()
	epoch := uint64(1)
	if op == deskcontrol.OpBrakeStop {
		epoch = 0 // the brake has no window
	}
	if err := x.m.journal.AppendAdmitted(deskcontrol.AdmittedRecord{
		Principal: p, Seq: 1, Epoch: epoch, AdmissionID: strings.Repeat(id, 32), CommandID: "stop-" + id,
		ConnHash: deskcontrol.HashConn(deskcontrol.ConnID{1}), Target: x.r.target(raProject),
		Launch: deskLaunchOf(launch.Epoch, launch.Intent), Op: op, PayloadDigest: mrHex("4"),
	}); err != nil {
		x.t.Fatal(err)
	}
	if res == "" {
		return
	}
	if err := x.m.journal.Outcome(controljournal.Outcome{Issuer: p.Issuer, ClientID: p.ClientID, CommandID: "stop-" + id, Result: res, Reason: "a-test"}); err != nil {
		x.t.Fatal(err)
	}
}

func TestDevLaunchReattachChecks(t *testing.T) {
	t.Run("pass", func(t *testing.T) {
		x := newRARig(t)
		p := x.want("")
		if x.dials.Load() != 1 || x.looks != 2 {
			t.Fatalf("%d dials and %d inspections, want 1 and 2", x.dials.Load(), x.looks)
		}
		if code := p.takeBack(context.Background()); code != "" {
			t.Fatalf("the last step gave %q", code)
		}
		if x.closer.holds(x.role) || x.closer.left() != 0 {
			t.Fatal("the role is still in the closing set")
		}
		got, ok := x.m.drive.secrets.releasedSecret(x.lead().Holder.Unit)
		if !ok || !bytes.Equal(got, secretMarker) {
			t.Fatal("the table does not have the secret as released")
		}
		wantHandoverWiped(t, "after the last step", x.h)
		x.noMarker()
		// The step is made once.
		if code := p.takeBack(context.Background()); code == "" {
			t.Fatal("taken back twice")
		}
	})

	// Each case changes one thing of a lead that would pass.
	broken := func(name, code string, change func(*testing.T, *raRig)) {
		t.Run(code+"/"+name, func(t *testing.T) {
			x := newRARig(t)
			change(t, x)
			x.want(code)
			switch code {
			case reattachUnits, reattachLauncher:
				if x.dials.Load() != 0 {
					t.Error("the holder was dialled")
				}
			case codeHolderPeer, codeDriveHolderUnreachable, reattachProof, reattachPhase, reattachEnded:
			default:
				if x.dials.Load() != 0 || x.looks != 0 {
					t.Error("the launcher or the holder was asked")
				}
			}
		})
	}
	launcher := func(edit func(*leadunit.State)) func(*testing.T, *raRig) {
		return func(_ *testing.T, x *raRig) { x.unit = edit }
	}
	holder := func(edit func(*pk4Fake)) func(*testing.T, *raRig) {
		return func(_ *testing.T, x *raRig) {
			f := x.holder()
			edit(f)
			x.peers = []pk4Peer{f.peer}
		}
	}
	peer := func(p pk4Peer) func(*testing.T, *raRig) {
		return func(_ *testing.T, x *raRig) { x.peers = []pk4Peer{p} }
	}
	handover := func(edit func(*leadHandover, *handoverLead)) func(*testing.T, *raRig) {
		return func(_ *testing.T, x *raRig) { edit(x.h, x.lead()) }
	}

	broken("another seal", reattachPin, handover(func(h *leadHandover, _ *handoverLead) { h.ControlPinSHA256 = mrHex("c") }))
	broken("no seal and no digest", reattachPin, func(_ *testing.T, x *raRig) {
		x.m.journal.acceptedSeal, x.h.ControlPinSHA256 = "", ""
	})
	broken("the journal is closed", reattachPin, func(t *testing.T, x *raRig) {
		if err := x.m.journal.Close(); err != nil {
			t.Fatal(err)
		}
	})

	broken("a line was cut", reattachCut, func(t *testing.T, x *raRig) {
		x.r.reg.Close()
		f, err := os.OpenFile(filepath.Join(x.r.regDir(), leadregistry.FileName), os.O_WRONLY|os.O_APPEND, 0)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.WriteString(`{"torn`); err != nil {
			t.Fatal(err)
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
		x.r.open()
		if !x.r.reg.Recovery().Cut() {
			t.Fatal("the registry was not cut")
		}
		x.m.reg = x.r.reg
	})

	for name, edit := range map[string]func(*leadHandover, *handoverLead){
		"another epoch":                  func(_ *leadHandover, l *handoverLead) { l.LaunchEpoch++ },
		"another intent":                 func(_ *leadHandover, l *handoverLead) { l.LaunchIntent = strings.Repeat("0", 32) },
		"another role":                   func(_ *leadHandover, l *handoverLead) { l.Role = mrRole(t, "beta") },
		"another boot":                   func(h *leadHandover, _ *handoverLead) { h.BootID = handoverTestBoot },
		"another holder":                 func(_ *leadHandover, l *handoverLead) { l.Holder.Unit = dtHolder },
		"another holder invocation":      func(_ *leadHandover, l *handoverLead) { l.Holder.Invocation += "x" },
		"another holder control group":   func(_ *leadHandover, l *handoverLead) { l.Holder.ControlGroup += "x" },
		"another workload":               func(_ *leadHandover, l *handoverLead) { l.Workload.Unit = l.Holder.Unit },
		"another workload invocation":    func(_ *leadHandover, l *handoverLead) { l.Workload.Invocation += "x" },
		"another workload control group": func(_ *leadHandover, l *handoverLead) { l.Workload.ControlGroup += "x" },
		"another waiver":                 func(_ *leadHandover, l *handoverLead) { l.Waiver.Digest = mrHex("9") },
	} {
		broken(name, reattachLaunch, handover(edit))
	}
	for _, p := range []unitid.Purpose{unitid.Holder, unitid.Workload} {
		broken("the "+string(p)+" is gone", reattachLaunch, func(t *testing.T, x *raRig) {
			if _, err := x.r.reg.RecordDispatch(x.role, x.launch, p, leadregistry.DispatchChange{Stage: rpGon, InvocationID: "inv-" + string(p)}); err != nil {
				t.Fatal(err)
			}
		})
	}
	broken("the registry is closed", reattachLaunch, func(_ *testing.T, x *raRig) {
		// The rig still reads its own, so a second, closed one stands in.
		other := newMRRig(x.t)
		other.reg.Close()
		x.m.reg = other.reg
	})

	broken("wanted stopped", reattachStopOrdered, func(t *testing.T, x *raRig) {
		if _, err := x.r.reg.SetDesired(x.role, leadregistry.DesiredStopped); err != nil {
			t.Fatal(err)
		}
	})

	for _, op := range []deskcontrol.Op{deskcontrol.OpStop, deskcontrol.OpBrakeStop} {
		broken("an uncertain "+string(op), reattachStopUncertain, func(_ *testing.T, x *raRig) {
			x.admitStop("a", op, x.launch, controljournal.ResultUncertain)
		})
	}
	t.Run("stop-uncertain/only of this launch and only uncertain", func(t *testing.T) {
		x := newRARig(t)
		x.admitStop("a", deskcontrol.OpStop, assignment.LaunchID{Epoch: x.launch.Epoch + 1, Intent: x.launch.Intent}, controljournal.ResultUncertain)
		x.admitStop("b", deskcontrol.OpStop, x.launch, controljournal.ResultNotDone)
		x.want("")
	})
	t.Run("stop-uncertain/left open by the run before", func(t *testing.T) {
		x := newRARig(t)
		x.admitStop("a", deskcontrol.OpStop, x.launch, "")
		if err := x.m.journal.Close(); err != nil {
			t.Fatal(err)
		}
		x.compose()
		x.want(reattachStopUncertain)
	})

	broken("another project", reattachScope, func(_ *testing.T, x *raRig) { x.m.banner.Projects = []string{"beta", "gamma"} })
	broken("at its end", reattachWaiverEnded, func(_ *testing.T, x *raRig) { x.clock.Advance(time.Hour) })
	t.Run("waiver-ended/just before its end", func(t *testing.T) {
		x := newRARig(t)
		x.clock.Advance(time.Hour - time.Nanosecond)
		x.want("")
	})

	broken("a unit is gone", reattachUnits, launcher(func(st *leadunit.State) { st.Loaded = false }))
	broken("another invocation", reattachUnits, launcher(func(st *leadunit.State) { st.InvocationID = "inv-other" }))
	broken("another control group", reattachUnits, launcher(func(st *leadunit.State) { st.ControlGroup += "x" }))
	for name, err := range map[string]error{"away": leadunit.ErrUnavailable, "an unknown error": errors.New("odd")} {
		broken(name, reattachLauncher, func(_ *testing.T, x *raRig) { x.inspect = func(context.Context) error { return err } })
	}

	broken("the dial refuses the peer", codeHolderPeer, func(_ *testing.T, x *raRig) { x.dialErr = peerRefused("a test") })

	broken("the dial finds no socket", codeDriveHolderUnreachable, func(_ *testing.T, x *raRig) { x.dialErr = unreachable("a test") })
	broken("the connection ends", codeDriveHolderUnreachable, peer(func(_ net.Conn, r *wire.Reader, s *pk4Seen) { s.next(r) }))
	broken("the holder is busy", codeDriveHolderUnreachable, peer(pk4Refuse(wire.CodeBusy)))

	broken("another secret", reattachProof, holder(func(f *pk4Fake) { f.secret = pk4OtherSecret }))
	broken("a hello for another launch", reattachProof, holder(func(f *pk4Fake) {
		f.sealAs = func(b wire.LaunchBinding) wire.LaunchBinding { b.Epoch++; return b }
	}))
	broken("the holder has another launch", reattachProof, holder(func(f *pk4Fake) { f.binding.Intent = strings.Repeat("0", 32) }))
	broken("the holder cannot authenticate", reattachProof, peer(pk4Refuse(string(wire.RefuseAuthUnavailable))))
	broken("an older holder", reattachProof, peer(pk4Refuse(wire.CodeBadRequest)))
	broken("a hello that is none", reattachProof, peer(pk4Answer([]byte(`{}`))))
	broken("the holder refuses the daemon's proof", reattachProof, holder(func(f *pk4Fake) {
		f.answer = func(wire.LaunchAuthOffer, wire.LaunchAuthProof) []byte {
			p, err := wire.EncodeResponse(wire.Response{Code: string(wire.RefuseAuthFailed)})
			if err != nil {
				panic(err)
			}
			return p
		}
	}))
	t.Run("holder-proof/another version", func(t *testing.T) {
		if ReattachAuth.Min != 3 || ReattachAuth.Max < 3 {
			t.Fatalf("the range %v does not have version 3", ReattachAuth)
		}
		for _, v := range []int{0, int(ReattachAuth.Min) - 1, int(ReattachAuth.Max) + 1, 1<<16 + 3, -1} {
			x := newRARig(t)
			x.lead().Auth = v
			x.want(reattachProof)
			if x.dials.Load() != 0 {
				t.Fatalf("version %d: the holder was dialled", v)
			}
		}
	})

	broken("no start status", reattachPhase, holder(func(f *pk4Fake) { f.status.Start = nil }))
	for _, phase := range []wire.StartPhase{wire.StartWaiting, wire.StartPreparing, wire.StartLaunched, wire.StartReported, wire.StartJudged} {
		broken("the phase "+string(phase), reattachPhase, holder(func(f *pk4Fake) { f.status.Start = &wire.StartStatus{Phase: phase} }))
	}
	broken("the status of another epoch", reattachPhase, holder(func(f *pk4Fake) { f.status.Epoch++ }))
	broken("the status of another role", reattachPhase, holder(func(f *pk4Fake) { f.status.Lead = "beta/lead" }))
	broken("a status that is none", reattachPhase, holder(func(f *pk4Fake) {
		f.answer = func(wire.LaunchAuthOffer, wire.LaunchAuthProof) []byte { return []byte(`{}`) }
	}))

	broken("the terminal", reattachEnded, holder(func(f *pk4Fake) { f.status.Facts.StreamEnded = wire.FactYes }))
	broken("the program", reattachEnded, holder(func(f *pk4Fake) { f.status.Facts.TUIExited = wire.FactYes }))
	broken("the process tree", reattachEnded, holder(func(f *pk4Fake) { f.status.Facts.TreeGone = wire.FactYes }))

	t.Run("a daemon without its parts", func(t *testing.T) {
		x := newRARig(t)
		for name, drop := range map[string]func(*managedDaemon){
			"banner":     func(m *managedDaemon) { m.banner = nil },
			"expiry":     func(m *managedDaemon) { m.cfg.Expiry = nil },
			"journal":    func(m *managedDaemon) { m.journal = nil },
			"registry":   func(m *managedDaemon) { m.reg = nil },
			"controller": func(m *managedDaemon) { m.ctl = nil },
			"drive":      func(m *managedDaemon) { m.drive = nil },
			"closer":     func(m *managedDaemon) { m.drive = &managedDrive{secrets: m.drive.secrets} },
			"table":      func(m *managedDaemon) { m.drive = &managedDrive{closer: m.drive.closer} },
		} {
			m := &managedDaemon{banner: x.m.banner, reg: x.m.reg, ctl: x.m.ctl, journal: x.m.journal, drive: x.m.drive}
			m.cfg.Expiry = x.m.cfg.Expiry
			if m.newReattacher(x.h) == nil {
				t.Fatal("no reattacher for a whole daemon")
			}
			drop(m)
			if m.newReattacher(x.h) != nil {
				t.Errorf("a reattacher without the %s", name)
			}
		}
		if x.m.newReattacher(nil) != nil {
			t.Error("a reattacher without a handover")
		}
	})
}

// The last step reads the registry again under the role's lock. Whatever
// changed since the checks keeps the lead in the closing set.
func TestDevLaunchReattachLastStep(t *testing.T) {
	ctx := context.Background()
	stop := func(x *raRig) {
		if _, err := x.r.reg.SetDesired(x.role, leadregistry.DesiredStopped); err != nil {
			x.t.Error(err)
		}
	}
	for _, c := range []struct {
		name, code string
		change     func(*raRig)
	}{
		{"a stop was ordered", reattachStopOrdered, stop},
		{"a unit went away", reattachLaunch, func(x *raRig) {
			if _, err := x.r.reg.RecordDispatch(x.role, x.launch, unitid.Workload, leadregistry.DispatchChange{Stage: rpGon, InvocationID: "inv-workload"}); err != nil {
				x.t.Fatal(err)
			}
		}},
		{"the waiver ended", reattachWaiverEnded, func(x *raRig) { x.clock.Advance(time.Hour) }},
		{"the boot limit passed", reattachWaiverEnded, func(x *raRig) {
			x.m.cfg.Expiry.boot = func() uint64 { return handoverTestNow + uint64(time.Hour) }
		}},
		{"the set holds another launch", reattachNotTaken, func(x *raRig) {
			x.closer.pend(x.role, assignment.LaunchID{Epoch: x.launch.Epoch + 1, Intent: x.launch.Intent}, leadlifecycle.RetireIfNeverSent, codeDaemonRestart)
		}},
		{"the closer runs", reattachNotTaken, func(x *raRig) {
			ended, cancel := context.WithCancel(ctx)
			cancel()
			x.closer.run(ended)
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			x := newRARig(t)
			p := x.want("")
			c.change(x)
			if code := p.takeBack(ctx); code != c.code {
				t.Fatalf("got %q, want %q", code, c.code)
			}
			x.wantInSet()
		})
	}

	t.Run("the start was ended", func(t *testing.T) {
		x := newRARig(t)
		p := x.want("")
		ended, cancel := context.WithCancel(ctx)
		cancel()
		if code := p.takeBack(ended); code != reattachNotTaken {
			t.Fatalf("got %q", code)
		}
		x.wantInSet()
	})

	t.Run("the table has a secret already", func(t *testing.T) {
		x := newRARig(t)
		p := x.want("")
		own, err := x.m.drive.secrets.draw(x.lead().Holder.Unit)
		if err != nil {
			t.Fatal(err)
		}
		if code := p.takeBack(ctx); code != reattachNotTaken {
			t.Fatalf("got %q", code)
		}
		if got, ok := x.m.drive.secrets.secret(x.lead().Holder.Unit); !ok || !bytes.Equal(got, own) || !x.closer.holds(x.role) {
			t.Fatal("the other secret was changed, or the role left the set")
		}
		wantHandoverWiped(t, "after the last step", x.h)
	})

	// A stop that holds the role's lock is waited for, and is then seen.
	t.Run("a stop is under way", func(t *testing.T) {
		x := newRARig(t)
		p := x.want("")
		held, free := make(chan struct{}), make(chan struct{})
		stopped := make(chan error, 1)
		go func() {
			stopped <- x.m.ctl.WithRole(ctx, x.role, func() error { close(held); <-free; stop(x); return nil })
		}()
		<-held
		code := make(chan string, 1)
		go func() { code <- p.takeBack(ctx) }()
		select {
		case c := <-code:
			t.Fatalf("the last step did not wait for the role's lock: %q", c)
		case <-time.After(50 * time.Millisecond):
		}
		close(free)
		if err := <-stopped; err != nil {
			t.Fatal(err)
		}
		if c := <-code; c != reattachStopOrdered {
			t.Fatalf("got %q", c)
		}
		x.wantInSet()
	})
}

// setReattachAuth gives the build another range until the test ends.
func setReattachAuth(t *testing.T, r wire.VersionRange) {
	t.Helper()
	before := ReattachAuth
	t.Cleanup(func() { ReattachAuth = before })
	ReattachAuth = r
}

// TestDevLaunchReattachVersion holds the launch-auth versions of which a holder
// is taken back to the one range, in the file and in the checks. The present
// version alone decides nothing: a range takes its older and newer ones too.
func TestDevLaunchReattachVersion(t *testing.T) {
	if want := (wire.VersionRange{Min: 3, Max: 3}); ReattachAuth != want {
		t.Fatalf("the build takes back the versions %v, want %v", ReattachAuth, want)
	}
	for _, c := range []struct {
		r       wire.VersionRange
		yes, no []int
	}{
		{wire.VersionRange{Min: 3, Max: 3}, []int{3}, []int{1, 2, 4, 0, -1, 1<<16 + 3}},
		{wire.VersionRange{Min: 3, Max: 4}, []int{3, 4}, []int{2, 5}},
		{wire.VersionRange{Min: 2, Max: 3}, []int{2, 3}, []int{1, 4}},
		{wire.VersionRange{Min: 4, Max: 5}, []int{4, 5}, []int{3, 6}},
	} {
		t.Run(fmt.Sprintf("%d-%d", c.r.Min, c.r.Max), func(t *testing.T) {
			h := handoverOf(t, 1)
			data := handoverBytes(t, h)
			line := string(data[:len(data)-handoverTail])
			setReattachAuth(t, c.r)
			for _, v := range slices.Concat(c.yes, c.no) {
				h.Leads[0].Auth = v
				_, encodeErr := h.encode()
				file := handoverSealed(strings.Replace(line, `"auth":3`, fmt.Sprintf(`"auth":%d`, v), 1))
				got, err := decodeHandover(file)
				if !slices.Contains(c.yes, v) {
					wantHandoverCode(t, fmt.Sprintf("write version %d", v), encodeErr, handoverBad)
					wantHandoverCode(t, fmt.Sprintf("read version %d", v), err, handoverBad)
				} else if encodeErr != nil || err != nil || got.Leads[0].Auth != v {
					t.Errorf("version %d: write %v, read %v", v, encodeErr, err)
				}
			}
		})
	}

	// The checks refuse the version before they dial, whoever made the record.
	for v, code := range map[int]string{3: "", 1: reattachProof, 2: reattachProof, 4: reattachProof} {
		x := newRARig(t)
		x.lead().Auth = v
		x.want(code)
		if dialled := x.dials.Load() != 0; dialled != (code == "") {
			t.Errorf("version %d: dialled %t", v, dialled)
		}
	}

	// A holder keeps the version that it was started with, however often its
	// lead is handed over.
	t.Run("handed over again", func(t *testing.T) {
		setReattachAuth(t, wire.VersionRange{Min: 2, Max: 3})
		h := newRSHost(t)
		alpha := h.restart(rsAlpha)[0]
		b, err := os.ReadFile(h.path(handoverName))
		if err != nil {
			t.Fatal(err)
		}
		line := strings.Replace(string(b[:len(b)-handoverTail]), `"auth":3`, `"auth":2`, 1)
		if err := os.WriteFile(h.path(handoverName), handoverSealed(line), 0o600); err != nil {
			t.Fatal(err)
		}
		x := h.start(1, nil)
		h.back(x, alpha)
		beta := h.lead(x, rsBeta)
		h.stop(x)
		handed := x.handed()
		if handed == nil {
			t.Fatalf("no second file\nlog:\n%s", x.log)
		}
		got := map[leadrole.Role]int{}
		for _, l := range handed.Leads {
			got[l.Role] = l.Auth
		}
		if want := map[leadrole.Role]int{alpha.role: 2, beta.role: 3}; !maps.Equal(got, want) {
			t.Errorf("handed over with the versions %v, want %v", got, want)
		}
	})
}

// raTaped keeps what a holder's end writes.
type raTaped struct {
	net.Conn
	out *bytes.Buffer
}

func (c raTaped) Write(b []byte) (int, error) { c.out.Write(b); return c.Conn.Write(b) }

func TestDevLaunchReattachImpostorHolder(t *testing.T) {
	// tree puts the launch's real folder and socket in front of the rig and
	// gives the holder's side of the connections.
	tree := func(t *testing.T, x *raRig) (*dtTree, *dtListener) {
		t.Helper()
		d := newDTTree(t, "r")
		stem, ok := launchStem(x.lead().Holder.Unit)
		if !ok {
			t.Fatal("the holder's name has no stem")
		}
		folder := filepath.Join(filepath.Dir(filepath.Dir(d.ctl)), stem)
		if err := os.Rename(filepath.Dir(d.ctl), folder); err != nil {
			t.Fatal(err)
		}
		d.ctl = filepath.Join(folder, wire.ControlFolderName)
		d.peers.Cred.Cgroup = x.lead().Holder.ControlGroup
		x.m.drive.openDial = func(ctx context.Context, holder, cgroup string) (holderDialer, error) {
			h, err := openHolderDial(ctx, d.cfg, holder, cgroup)
			if err != nil {
				return nil, err
			}
			return h, nil
		}
		return d, d.listen(managedControlSocket)
	}
	// serve answers the next connection as the holder f and gives what it read.
	serve := func(t *testing.T, l *dtListener, f *pk4Fake) <-chan *pk4Seen {
		seen := make(chan *pk4Seen, 1)
		go func() {
			conn := <-l.conns
			defer conn.Close()
			s := &pk4Seen{}
			f.peer(conn, wire.NewReader(conn, wire.ControlRequests), s)
			seen <- s
		}()
		return seen
	}

	t.Run("the launch's own holder", func(t *testing.T) {
		x := newRARig(t)
		_, l := tree(t, x)
		seen := serve(t, l, x.holder())
		x.want("")
		if s := <-seen; !s.proved || len(s.frames) != 3 {
			t.Fatalf("the holder read %d frames, proved %t", len(s.frames), s.proved)
		}
	})

	t.Run("the right folder and a wrong secret", func(t *testing.T) {
		x := newRARig(t)
		_, l := tree(t, x)
		f := x.holder()
		f.secret = pk4OtherSecret
		seen := serve(t, l, f)
		x.want(reattachProof)
		pk4OnlyOffer(t, <-seen)
	})

	t.Run("the right secret and a wrong control group", func(t *testing.T) {
		x := newRARig(t)
		d, l := tree(t, x)
		d.peers.Cred.Cgroup = "/test.slice/another.service"
		x.want(codeHolderPeer)
		wantNoBytes(t, l.accepted(t))
	})

	t.Run("the right secret and a wrong user", func(t *testing.T) {
		x := newRARig(t)
		d, l := tree(t, x)
		d.peers.Cred.UID = dtSibling
		x.want(codeHolderPeer)
		wantNoBytes(t, l.accepted(t))
	})

	t.Run("a replayed hello", func(t *testing.T) {
		x := newRARig(t)
		var tape bytes.Buffer
		own := x.holder()
		x.peers = []pk4Peer{
			func(conn net.Conn, r *wire.Reader, s *pk4Seen) { own.peer(raTaped{conn, &tape}, r, s) },
			func(conn net.Conn, r *wire.Reader, s *pk4Seen) {
				if _, ok := s.next(r); !ok {
					return
				}
				hello, err := wire.NewReader(bytes.NewReader(tape.Bytes()), wire.ControlResponses).Next()
				if err != nil {
					s.end = err
					return
				}
				pk4Write(conn, hello.Payload)
				s.next(r)
			},
		}
		x.want("") // the holder itself, whose hello is taped
		x.want(reattachProof)
		seen := x.net.wait(t)
		if len(seen) != 2 {
			t.Fatalf("%d connections, want 2", len(seen))
		}
		pk4OnlyOffer(t, seen[1])
	})
}

// A handover that names an older launch of the role, whose units and secret
// were right once, takes nothing back.
func TestDevLaunchReattachOldEpoch(t *testing.T) {
	x := &raRig{rpRig: newRPRig(t), role: mrRole(t, raProject)}
	ran := []leadregistry.DispatchStage{rpReq, rpObs, rpGon}
	old := x.rpRig.launch(raProject, ran, ran, leadregistry.OutcomeLaunched)
	// The registry drops the closed entries of a launch at the next one.
	names := map[unitid.Purpose]string{}
	entries, err := x.r.reg.Dispatches(x.role)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		names[e.Purpose] = e.Name
	}
	both := []leadregistry.DispatchStage{rpReq, rpObs}
	x.launch = x.rpRig.launch(raProject, both, both, leadregistry.OutcomeLaunched)
	if old.Epoch >= x.launch.Epoch {
		t.Fatalf("epochs %d and %d", old.Epoch, x.launch.Epoch)
	}
	x.compose()
	current := *x.lead()
	stale := current
	stale.LaunchEpoch, stale.LaunchIntent = old.Epoch, old.Intent
	stale.Holder.Unit, stale.Workload.Unit = names[unitid.Holder], names[unitid.Workload]
	if len(names) != 2 || stale.Holder.Unit == current.Holder.Unit || stale.Workload.Unit == current.Workload.Unit {
		t.Fatal("the two launches do not have their own unit names")
	}
	mixed := current // the old launch under the new launch's units
	mixed.LaunchEpoch, mixed.LaunchIntent = old.Epoch, old.Intent
	for name, lead := range map[string]handoverLead{"all of it": stale, "its epoch and intent": mixed} {
		*x.lead() = lead
		x.want(reattachLaunch)
		if x.dials.Load() != 0 || x.looks != 0 {
			t.Fatalf("%s: the launcher or the holder was asked", name)
		}
	}
	// The last step does not rely on the checks for it either.
	p := &provenLead{r: x.m.newReattacher(x.h), lead: stale}
	if code := p.takeBack(context.Background()); code != reattachLaunch {
		t.Fatalf("the last step gave %q", code)
	}
	x.wantInSet()
}

func TestDevLaunchReattachTimeBound(t *testing.T) {
	// run starts the checks and waits until they sleep on the clock and the
	// other side has been asked.
	type result struct {
		p    *provenLead
		code string
	}
	run := func(t *testing.T, x *raRig, ctx context.Context, asked <-chan struct{}) <-chan result {
		t.Helper()
		done := make(chan result, 1)
		r := x.m.newReattacher(x.h)
		go func() {
			p, code := r.check(ctx, *x.lead())
			done <- result{p, code}
		}()
		wait, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if err := x.clock.BlockUntil(wait, 1); err != nil {
			t.Fatal(err)
		}
		select {
		case <-asked:
		case <-wait.Done():
			t.Fatal("the other side was not asked")
		}
		return done
	}
	ends := func(t *testing.T, x *raRig, done <-chan result, code string) {
		t.Helper()
		select {
		case got := <-done:
			if got.p != nil || got.code != code {
				t.Fatalf("a lead %t with the code %q, want %q", got.p != nil, got.code, code)
			}
		case <-time.After(20 * time.Second):
			t.Fatal("the checks did not end")
		}
		if x.net != nil {
			x.net.wait(t)
		}
		if !x.closer.holds(x.role) || x.clock.Sleepers() != 0 {
			t.Fatal("the role left the set, or the checks left a sleeper behind")
		}
		x.noMarker()
	}
	// bounded wants the end at 3 s on the clock and not before.
	bounded := func(t *testing.T, x *raRig, done <-chan result, code string) {
		t.Helper()
		x.clock.Advance(3*time.Second - time.Nanosecond)
		select {
		case got := <-done:
			t.Fatalf("ended before 3 s with %q", got.code)
		case <-time.After(50 * time.Millisecond):
		}
		x.clock.Advance(time.Nanosecond)
		ends(t, x, done, code)
	}
	// silent takes the connection, reads the offer and says nothing.
	silent := func(x *raRig) <-chan struct{} {
		asked := make(chan struct{})
		x.peers = []pk4Peer{func(_ net.Conn, r *wire.Reader, s *pk4Seen) {
			s.next(r)
			close(asked)
			s.next(r)
		}}
		return asked
	}

	t.Run("a silent holder", func(t *testing.T) {
		x := newRARig(t)
		asked := silent(x)
		bounded(t, x, run(t, x, context.Background(), asked), codeDriveHolderUnreachable)
	})

	t.Run("a holder that is silent after the proof", func(t *testing.T) {
		x := newRARig(t)
		f, asked := x.holder(), make(chan struct{})
		x.peers = []pk4Peer{func(conn net.Conn, r *wire.Reader, s *pk4Seen) {
			f.answer = func(wire.LaunchAuthOffer, wire.LaunchAuthProof) []byte {
				close(asked)
				s.next(r) // until the daemon closes
				return []byte(`{}`)
			}
			f.peer(conn, r, s)
		}}
		bounded(t, x, run(t, x, context.Background(), asked), codeDriveHolderUnreachable)
	})

	t.Run("a silent launcher", func(t *testing.T) {
		x := newRARig(t)
		asked := make(chan struct{})
		x.inspect = func(ctx context.Context) error { close(asked); <-ctx.Done(); return ctx.Err() }
		bounded(t, x, run(t, x, context.Background(), asked), reattachLauncher)
		if x.dials.Load() != 0 {
			t.Fatal("the holder was dialled after the time was over")
		}
	})

	t.Run("the start is ended", func(t *testing.T) {
		x := newRARig(t)
		asked := silent(x)
		ctx, cancel := context.WithCancel(context.Background())
		done := run(t, x, ctx, asked)
		cancel()
		ends(t, x, done, codeDriveHolderUnreachable)
	})

	t.Run("ended before the checks", func(t *testing.T) {
		x := newRARig(t)
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if p, code := x.check(ctx); p != nil || code != reattachLauncher || x.dials.Load() != 0 {
			t.Fatalf("a lead %t with the code %q after %d dials", p != nil, code, x.dials.Load())
		}
	})
}
