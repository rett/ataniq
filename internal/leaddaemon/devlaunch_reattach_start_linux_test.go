//go:build linux && ataniq_devlaunch

package leaddaemon

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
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

	"ataniq/internal/activation"
	"ataniq/internal/assignment"
	"ataniq/internal/assignment/launchrec"
	"ataniq/internal/clientapi"
	"ataniq/internal/controljournal"
	"ataniq/internal/deskcontrol"
	"ataniq/internal/homegate"
	"ataniq/internal/homegate/frame"
	"ataniq/internal/launcher/brokerwire"
	"ataniq/internal/leadholder/wire"
	"ataniq/internal/leadlock"
	"ataniq/internal/leadregistry"
	"ataniq/internal/leadrole"
	"ataniq/internal/leadunit"
	"ataniq/internal/unitid"
)

const (
	rsAlpha = "alpha"
	rsBeta  = "beta"
)

// rsUnit is one unit at the launcher.
type rsUnit struct {
	state   brokerwire.StateBody
	stopped bool
	kinds   []byte // the kind of each signal frame that reached it
}

// rsHost is what stays while daemons come and go: the state folder, the runtime
// folder, the launcher with its units, the holders and the clock. Its daemons
// are the composed ones, one after the other; the launcher and the holders are
// fakes.
type rsHost struct {
	t     *testing.T
	r     *mrRig
	clock *leadunit.FakeClock
	boot  atomic.Uint64
	run   string // the runtime folder of every daemon
	// ends are the ends of the waivers of records 0, 1 and so on, counted from
	// first. The last one counts for all later records.
	ends  []time.Duration
	first time.Time

	mu      sync.Mutex
	units   map[string]*rsUnit
	holders map[string]*pk4Fake // by the holder's unit
	dial    map[string]func(context.Context) error
	down    bool // the launcher is away
}

func newRSHost(t *testing.T, ends ...time.Duration) *rsHost {
	t.Helper()
	first := time.Now().Add(time.Second).UTC().Truncate(time.Second)
	h := &rsHost{t: t, clock: leadunit.NewFakeClock(first), first: first, ends: ends,
		units: map[string]*rsUnit{}, holders: map[string]*pk4Fake{}, dial: map[string]func(context.Context) error{}}
	h.r = newMRRigWithClock(t, h.clock.Now)
	h.boot.Store(handoverTestNow)
	h.r.define(rsAlpha)
	h.r.define(rsBeta)
	return h
}

func (h *rsHost) away(down bool) {
	h.mu.Lock()
	h.down = down
	h.mu.Unlock()
}

// record is the n-th activation record that root installs: each is a deploy or a
// renewal of the one before.
func (h *rsHost) record(n int) activation.Verified {
	h.t.Helper()
	end := time.Hour
	if len(h.ends) > 0 {
		end = h.ends[min(n, len(h.ends)-1)]
	}
	v := handoverRecordOf(h.t, h.r, h.first.Add(end), rsAlpha, rsBeta)
	v.Digest = strings.Repeat(fmt.Sprintf("%04x", n+1), 16)
	v.Record.ActivationEpoch = uint64(7 + n)
	v.Record.Builds.Ataniqd = strings.Repeat(fmt.Sprintf("%03xe", n+1), 16)
	return v
}

// prepare makes a daemon that starts with record n. Record n+1 is installed
// when it stops, so that its stop is a planned restart.
func (h *rsHost) prepare(n int, before func(*handoverRun)) *handoverRun {
	h.t.Helper()
	return prepareHandoverRun(h.t, h.r, h.record(n), func(x *handoverRun) {
		next := h.record(n + 1)
		x.next = activation.State{Status: activation.Valid, Verified: &next}
		if h.run == "" {
			h.run = x.cfg.RuntimeDir
		}
		x.cfg.RuntimeDir, x.cfg.Clock, x.cfg.Launcher.Dial = h.run, h.clock, h.dialLauncher
		x.home.rows = []homegate.SnapshotRow{mrRow(h.t, h.r, rsAlpha), mrRow(h.t, h.r, rsBeta)}
		seams := x.cfg.driveSeams
		x.cfg.driveSeams = func(d *managedDrive) { seams(d); d.openDial = h.openHolder }
		x.place = func(f *handoverFile) {
			f.now = h.boot.Load
			f.boot = func() (string, error) { return mrBoot, nil }
			f.self = func() (string, error) { return x.started.Record.Builds.Ataniqd, nil }
		}
		if before != nil {
			before(x)
		}
		end, err := time.Parse(time.RFC3339, x.started.Record.Waiver.NotAfter)
		if err != nil {
			h.t.Fatal(err)
		}
		x.cfg.DevLaunch = &clientapi.DevLaunch{WaiverSHA256: x.started.Digest, Words: bannerValue().Words, NotAfter: end.UTC(),
			Epoch: x.started.Record.ActivationEpoch, Projects: []string{rsAlpha, rsBeta}}
		x.cfg.Expiry = newDevExpiry(end, h.clock.Now, h.boot.Load, func(line string) { fmt.Fprintln(x.log, line) })
	})
}

func (h *rsHost) start(n int, before func(*handoverRun)) *handoverRun {
	h.t.Helper()
	x := h.prepare(n, before)
	// The daemon has said what became of every lead before it is ready.
	x.onReady = append(x.onReady, func() {
		if !strings.Contains(x.log.String(), "managed-leads handed=") {
			h.t.Error("ready before the leads were judged")
		}
	})
	x.begin()
	return x
}

// stop ends a daemon. Neither its log nor a file of the state folder has the
// secret.
func (h *rsHost) stop(x *handoverRun) {
	h.t.Helper()
	if err := x.stop(); err != nil {
		h.t.Fatalf("stop: %v\nlog:\n%s", err, x.log)
	}
	wantNoMarker(h.t, "the log", x.log.String())
	err := filepath.WalkDir(h.r.state, func(path string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return err
		}
		b, err := os.ReadFile(path)
		wantNoMarker(h.t, filepath.Base(path), string(b))
		return err
	})
	if err != nil {
		h.t.Error(err)
	}
}

func (h *rsHost) dialLauncher(context.Context) (net.Conn, error) {
	h.mu.Lock()
	down := h.down
	h.mu.Unlock()
	if down {
		return nil, errMRBrokerDown
	}
	c, s := net.Pipe()
	go h.serveLauncher(s)
	return c, nil
}

// serveLauncher answers one request about the units. A signal ends a unit at
// once.
func (h *rsHost) serveLauncher(s net.Conn) {
	defer s.Close()
	f, err := brokerwire.ReadFrame(s, 5*time.Second, 5*time.Second)
	if err != nil {
		return
	}
	kind := f.Kind
	if kind == brokerwire.DevExpirySignal {
		kind = brokerwire.KindSignal
	}
	req, err := brokerwire.DecodeRequest(kind, f.Body)
	if err != nil {
		return
	}
	ok := brokerwire.OK{Seq: frame.Counter(req.RequestSeq())}
	h.mu.Lock()
	switch r := req.(type) {
	case *brokerwire.NameRequest:
		if kind != brokerwire.KindInspect {
			h.t.Errorf("the launcher was asked %#x", kind)
		}
		st := brokerwire.StateBody{Unit: r.Name, Active: "inactive", Names: []string{}, DropInPaths: []string{}}
		if u := h.units[r.Name]; u != nil && !u.stopped {
			st = u.state
		}
		ok.State = &st
	case *brokerwire.SignalRequest:
		if u := h.units[r.Name]; u == nil || u.state.InvocationID != r.InvocationID {
			h.t.Error("a signal to a unit that is not there")
		} else {
			u.kinds, u.stopped = append(u.kinds, f.Kind), true
		}
	case *brokerwire.EmptyRequest:
		u := h.units[r.Name]
		empty := u == nil || u.stopped
		ok.Empty = &empty
	case *brokerwire.ConsumedRequest:
		ok.Consumed = &brokerwire.ConsumedBody{Consumed: true, Sent: true}
		if u := h.units[r.Name]; u == nil || u.stopped {
			ok.Consumed.Closed = "gone"
		}
	case *brokerwire.StartRequest:
		if kind != brokerwire.KindRetire {
			h.t.Errorf("the launcher was asked %#x", kind)
		}
	default:
		h.t.Errorf("the launcher was asked %#x", kind)
	}
	h.mu.Unlock()
	brokerwire.WriteOK(s, ok)
}

// openHolder is the dial of a holder's control socket.
func (h *rsHost) openHolder(ctx context.Context, holder, _ string) (holderDialer, error) {
	h.mu.Lock()
	f, hook := h.holders[holder], h.dial[holder]
	h.mu.Unlock()
	if hook != nil {
		if err := hook(ctx); err != nil {
			return nil, err
		}
	}
	if f == nil {
		return nil, unreachable("no holder")
	}
	return dvDialer{pk4NewNet(f.peer)}, nil
}

type rsLead struct {
	project          string
	role             leadrole.Role
	id               assignment.LaunchID
	holder, workload string
	fake             *pk4Fake
}

func (l rsLead) launch() deskcontrol.LaunchID { return deskLaunchOf(l.id.Epoch, l.id.Intent) }

// said is the log line of the lead's reattach.
func (l rsLead) said(what string) string {
	return fmt.Sprintf("ataniqd: managed reattach of %s, launch %d/%s: %s\n", l.role, l.id.Epoch, l.id.Intent, what)
}

// status is the holder's own answer to a status request, as raw bytes.
func (l rsLead) status(t *testing.T) []byte {
	st := l.fake.status
	p, err := wire.EncodeResponse(wire.Response{OK: true, Status: &st})
	if err != nil {
		t.Error(err)
	}
	return p
}

// lead starts the project's lead as a drive of the daemon x does up to its
// release: both units run and are observed, and the holder has the secret.
func (h *rsHost) lead(x *handoverRun, project string) rsLead {
	h.t.Helper()
	reg, l := x.m.reg, rsLead{project: project, role: mrRole(h.t, project)}
	if _, err := reg.SetDesired(l.role, leadregistry.DesiredRunning); err != nil {
		h.t.Fatal(err)
	}
	line, in := h.r.launch(project, func(r *launchrec.Record) { r.ActivationDigest = x.started.Digest })
	l.id = assignment.LaunchID{Epoch: in.Epoch, Intent: in.ID}
	l.holder, l.workload = mrUnits(h.t, line)
	secret, err := x.table().draw(l.holder)
	if err != nil || !bytes.Equal(secret, secretMarker) {
		h.t.Fatalf("the lead's secret is not the marker: %v", err)
	}
	for _, p := range []unitid.Purpose{unitid.Holder, unitid.Workload} {
		name := l.holder
		if p == unitid.Workload {
			name = l.workload
		}
		h.mu.Lock()
		n := 1 + len(h.units)
		st := brokerwire.StateBody{Unit: name, Loaded: true, Active: "active", Names: []string{name}, DropInPaths: []string{},
			InvocationID: fmt.Sprintf("%032x", n), ControlGroup: "/test.slice/" + name, ControlGroupID: fmt.Sprintf("1:2:%d", n), BootID: mrBoot}
		h.units[name] = &rsUnit{state: st}
		h.mu.Unlock()
		for _, c := range []leadregistry.DispatchChange{{Stage: leadregistry.StageRequested}, {Stage: leadregistry.StageObserved,
			InvocationID: st.InvocationID, ControlGroupPath: st.ControlGroup, ControlGroupID: st.ControlGroupID}} {
			if _, err := reg.RecordDispatch(l.role, l.id, p, c); err != nil {
				h.t.Fatal(err)
			}
		}
		if p != unitid.Holder {
			continue
		}
		if _, err := reg.RecordOutcomeWith(l.role, in.ID, in.Epoch, leadregistry.OutcomeLaunched, leadregistry.UnitEvidence{
			InvocationID: st.InvocationID, ControlGroupPath: st.ControlGroup, ControlGroupID: st.ControlGroupID, BootID: mrBoot},
			leadregistry.OutcomeOptions{}); err != nil {
			h.t.Fatal(err)
		}
	}
	x.table().markReleased(l.holder)
	l.fake = pk4NewFake(h.t)
	l.fake.secret = secret
	if l.fake.binding, err = bindingOf(line); err != nil {
		h.t.Fatal(err)
	}
	l.fake.status.Epoch, l.fake.status.Lead = l.fake.binding.Epoch, l.fake.binding.Role
	l.fake.status.Start = &wire.StartStatus{Phase: wire.StartReleased}
	h.mu.Lock()
	h.holders[l.holder] = l.fake
	h.mu.Unlock()
	return l
}

// signals are the kinds of the signals that the lead's two units got.
func (h *rsHost) signals(l rsLead) []byte {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Concat(h.units[l.workload].kinds, h.units[l.holder].kinds)
}

// has reports whether the daemon's table has the lead's secret as released.
func (x *handoverRun) has(l rsLead) bool {
	b, ok := x.table().releasedSecret(l.holder)
	return ok && bytes.Equal(b, secretMarker)
}

// back checks that the daemon took the lead back and still has it.
func (h *rsHost) back(x *handoverRun, l rsLead) {
	h.t.Helper()
	e, err := x.m.reg.Get(l.role)
	if err != nil || e.Desired != leadregistry.DesiredRunning || x.m.drive.closer.holds(l.role) || !x.has(l) ||
		len(h.signals(l)) != 0 || !strings.Contains(x.log.String(), l.said("reattached")) {
		h.t.Fatalf("%s was not taken back: wanted %s, signals %x, %v\nlog:\n%s", l.role, e.Desired, h.signals(l), err, x.log)
	}
}

// closed waits until the daemon has closed the lead, and checks the code.
func (h *rsHost) closed(x *handoverRun, l rsLead, code string) {
	h.t.Helper()
	x.waitLog(fmt.Sprintf("managed close of %s, launch %d/%s (daemon-restart): closed;", l.role, l.id.Epoch, l.id.Intent))
	want := []byte{brokerwire.KindSignal, brokerwire.KindSignal}
	if got := h.signals(l); !bytes.Equal(got, want) || !x.m.launchClosed(l.role, l.id) || x.has(l) {
		h.t.Fatalf("%s was not closed: signals %x\nlog:\n%s", l.role, got, x.log)
	}
	if !strings.Contains(x.log.String(), l.said("closed "+code)) {
		h.t.Fatalf("no line with the code %s for %s\nlog:\n%s", code, l.role, x.log)
	}
}

// counted checks the line with the numbers, which comes before the controls
// line, and that no file is left.
func (h *rsHost) counted(x *handoverRun, handed, back, closed int) {
	h.t.Helper()
	x.waitLog("managed-controls journal=")
	log := x.log.String()
	at := strings.Index(log, fmt.Sprintf("ataniqd: managed-leads handed=%d reattached=%d closed=%d\n", handed, back, closed))
	if at < 0 || strings.Count(log, "managed-leads ") != 1 || at > strings.Index(log, "managed-controls journal=") {
		h.t.Fatalf("not one line with %d, %d and %d before the controls line\nlog:\n%s", handed, back, closed, log)
	}
	if n := strings.Count(log, "managed reattach of "); n != back+closed {
		h.t.Fatalf("%d lines for the leads\nlog:\n%s", n, log)
	}
	h.noFile()
}

func (h *rsHost) path(name string) string { return filepath.Join(h.run, name) }

func (h *rsHost) noFile() {
	h.t.Helper()
	for _, name := range []string{handoverName, handoverTmpName} {
		if _, err := os.Lstat(h.path(name)); !errors.Is(err, fs.ErrNotExist) {
			h.t.Fatalf("%s is left: %v", name, err)
		}
	}
}

// restart runs a daemon with record 0 and a lead of each project, and stops it
// for a planned restart, so that the leads are in the file.
func (h *rsHost) restart(projects ...string) []rsLead {
	h.t.Helper()
	x := h.start(0, nil)
	h.counted(x, 0, 0, 0)
	var leads []rsLead
	for _, p := range projects {
		leads = append(leads, h.lead(x, p))
	}
	h.stop(x)
	if got := x.handed(); got == nil || len(got.Leads) != len(leads) {
		h.t.Fatalf("the leads are not in a file\nlog:\n%s", x.log)
	}
	return leads
}

// unplanned makes the daemon's stop one that is no planned restart.
func (x *handoverRun) unplanned() {
	x.next = activation.State{Status: activation.Valid, Verified: &x.started}
}

// also changes the file's place after the changes that are there.
func (x *handoverRun) also(change func(*handoverFile)) {
	place := x.place
	x.place = func(f *handoverFile) { place(f); change(f) }
}

// admit puts a command for the lead's launch into the control journal, without
// an outcome.
func (x *handoverRun) admit(l rsLead, op deskcontrol.Op, id string) {
	x.t.Helper()
	if err := x.m.journal.AppendAdmitted(deskcontrol.AdmittedRecord{Principal: x.r.owner(), Seq: 1, Epoch: 1,
		AdmissionID: strings.Repeat("a", 32), CommandID: id, ConnHash: deskcontrol.HashConn(deskcontrol.ConnID{1}),
		Target: x.r.target(l.project), Launch: l.launch(), Op: op, PayloadDigest: mrHex("4")}); err != nil {
		x.t.Fatal(err)
	}
}

// rsDesk is the owner's desk at a daemon, with its control connection.
type rsDesk struct {
	x    *handoverRun
	conn net.Conn
	r    *bufio.Reader
	n    int
}

// withDesk makes the daemon's desk serve the connections of conns.
func withDesk(conns chan net.Conn) func(*handoverRun) {
	return func(x *handoverRun) { x.takeDesk(func(d *mrDeskServer) DeskServer { return handoverDesk{d, conns} }) }
}

// desk opens the control connection.
func (h *rsHost) desk(x *handoverRun, conns chan net.Conn) *rsDesk {
	h.t.Helper()
	server, conn := net.Pipe()
	h.t.Cleanup(func() { conn.Close() })
	conn.SetDeadline(time.Now().Add(60 * time.Second))
	conns <- mrConn{server, h.r.owner()}
	d := &rsDesk{x: x, conn: conn, r: bufio.NewReader(conn)}
	if ans := d.line(`{"protocol":"ataniq.client/2","request_id":"o","frame":"open","kind":"control"}`); strings.Contains(ans, `"error"`) {
		h.t.Fatalf("the open frame: %s", ans)
	}
	return d
}

func (d *rsDesk) line(s string) string {
	d.x.t.Helper()
	if _, err := fmt.Fprintln(d.conn, s); err != nil {
		d.x.t.Fatal(err)
	}
	ans, err := d.r.ReadString('\n')
	if err != nil {
		d.x.t.Fatal(err)
	}
	return ans
}

// window opens a control window for the operations on every lead.
func (d *rsDesk) window(ops ...deskcontrol.Op) uint64 {
	d.x.t.Helper()
	owner, desk := d.x.r.owner(), d.x.m.desk
	info, err := desk.Request(owner, desk.State(owner).Conn, deskcontrol.WindowRequest{Ops: ops, Targets: d.x.m.targetsOf(owner), Nonce: cgNonce})
	if err != nil {
		d.x.t.Fatal(err)
	}
	out, err := desk.DecideVerified(info.ID, true, fixtureDecision)
	if err != nil {
		d.x.t.Fatal(err)
	}
	return out.Window.Epoch
}

// ask sends one operation for the lead. params are the members that follow the
// version, the launch and the window.
func (d *rsDesk) ask(l rsLead, epoch uint64, op, params string) string {
	d.x.t.Helper()
	d.n++
	return d.line(fmt.Sprintf(`{"protocol":"ataniq.client/2","request_id":"r%d","target":%q,"op":%q,"params":{"v":1,"launch":"launch/%s","window_epoch":%d,%s}}`,
		d.n, string(d.x.r.target(l.project)), op, l.launch(), epoch, params))
}

func TestDevLaunchReattachStart(t *testing.T) {
	h := newRSHost(t)
	l := h.restart(rsAlpha)[0]
	conns := make(chan net.Conn)
	x := h.start(1, withDesk(conns))
	h.back(x, l)
	h.counted(x, 1, 1, 0)
	if x.m.drive.closer.left() != 0 {
		t.Error("something is still to be closed")
	}

	// A view reaches the holder with the secret that was handed over.
	src := x.m.viewRelay.cfg.Holders.(managedViewHolders)
	src.dial = func(ctx context.Context, holder, cgroup, _ string) (holderDialer, error) {
		return h.openHolder(ctx, holder, cgroup)
	}
	view, err := src.ViewHolder(context.Background(), x.r.owner(), string(x.r.target(rsAlpha)))
	if err != nil {
		t.Fatalf("no view: %v", err)
	}
	ticket, err := wire.NewTicket()
	if err != nil {
		t.Fatal(err)
	}
	bind := wire.AttachBinding{DeskConn: strings.Repeat("1", 64), Launch: view.Launch}
	if err := view.Ticket(context.Background(), ticket, bind); err != nil {
		t.Fatalf("the holder took no viewer: %v", err)
	}

	d := h.desk(x, conns)
	epoch := d.window(deskcontrol.OpStop, deskcontrol.OpStart)
	if ans := d.ask(l, epoch, clientapi.OpStartRequest, `"nonce":"`+cgNonce+`"`); !strings.Contains(ans, `"lead-running"`) {
		t.Fatalf("a start of the running lead: %s", ans)
	}
	if ans := d.ask(l, epoch, clientapi.OpLeadStop, `"command_id":"s1"`); !strings.Contains(ans, `"result":"done"`) {
		t.Fatalf("the stop: %s\nlog:\n%s", ans, x.log)
	}
	if got := h.signals(l); !bytes.Equal(got, []byte{brokerwire.KindSignal, brokerwire.KindSignal}) || !x.m.launchClosed(l.role, l.id) || x.has(l) {
		t.Fatalf("the stop left something: signals %x", got)
	}
	h.stop(x)
	if x.handed() != nil {
		t.Error("a stopped lead was handed over")
	}
}

// TestDevLaunchHandoverLines holds the bytes of the two lines, that both follow
// the one range, and that a daemon logs its line once at its start, after the
// controls line.
func TestDevLaunchHandoverLines(t *testing.T) {
	h := newRSHost(t)
	x := h.start(0, nil)
	x.waitLog("managed-handover ")
	h.stop(x)
	log := x.log.String()
	_, after, ok := strings.Cut(log, "ataniqd: managed-controls journal=")
	if !ok || strings.Count(log, "managed-handover") != 1 || !strings.Contains(after, "\nataniqd: managed-handover format=2 auth=3-3\n") {
		t.Errorf("not one line after the controls line\nlog:\n%s", log)
	}

	setReattachAuth(t, wire.VersionRange{Min: 3, Max: 12})
	if got, want := LeadHandoverLine(), "lead-handover format=2 auth=3-12"; got != want {
		t.Errorf("the command's line is %q, want %q", got, want)
	}
	if got, want := ManagedHandoverLine(), "managed-handover format=2 auth=3-12"; got != want {
		t.Errorf("the daemon's line is %q, want %q", got, want)
	}
}

func TestDevLaunchReattachWithoutFile(t *testing.T) {
	h := newRSHost(t)
	a := h.start(0, nil)
	l := h.lead(a, rsAlpha)
	a.unplanned()
	h.stop(a)
	h.noFile()
	x := h.start(0, nil)
	h.closed(x, l, handoverNone)
	h.counted(x, 0, 0, 1)
	if strings.Contains(x.log.String(), "lead handover:") {
		t.Errorf("a missing file has a line of its own\nlog:\n%s", x.log)
	}
	h.stop(x)
}

func TestDevLaunchReattachDeskOff(t *testing.T) {
	h := newRSHost(t)
	l := h.restart(rsAlpha)[0]
	pin := filepath.Join(h.r.state, controlPin)
	b, err := os.ReadFile(pin)
	if err == nil {
		err = os.WriteFile(pin, append(b, "x\n"...), 0o600)
	}
	if err != nil {
		t.Fatal(err)
	}
	x := h.start(1, nil)
	if x.m.journal != nil || !strings.Contains(x.log.String(), "desk: off: the control journal cannot be opened") {
		t.Fatalf("the journal opened\nlog:\n%s", x.log)
	}
	h.closed(x, l, reattachPin)
	h.counted(x, 1, 0, 1)
	h.stop(x)
}

func TestDevLaunchReattachOneOfTwo(t *testing.T) {
	h := newRSHost(t)
	leads := h.restart(rsAlpha, rsBeta)
	leads[1].fake.secret = pk4OtherSecret
	x := h.start(1, nil)
	h.closed(x, leads[1], reattachProof)
	h.back(x, leads[0])
	h.counted(x, 2, 1, 1)
	h.stop(x)
	// Only the lead that was taken back is handed over again.
	if got := x.handed(); got == nil || len(got.Leads) != 1 || got.Leads[0].LaunchIntent != leads[0].id.Intent {
		t.Errorf("the second file does not have the one lead\nlog:\n%s", x.log)
	}
}

func TestDevLaunchReattachStopWins(t *testing.T) {
	t.Run("admitted before the restart", func(t *testing.T) {
		h := newRSHost(t)
		a := h.start(0, nil)
		stopped, other := h.lead(a, rsAlpha), h.lead(a, rsBeta)
		a.admit(stopped, deskcontrol.OpStop, "stop")
		h.stop(a)
		x := h.start(1, nil)
		h.closed(x, stopped, handoverNone)
		h.back(x, other)
		h.counted(x, 1, 1, 1)
		h.stop(x)
	})
	t.Run("ordered during the checks", func(t *testing.T) {
		h := newRSHost(t)
		l := h.restart(rsAlpha)[0]
		x := h.prepare(1, nil)
		l.fake.answer = func(wire.LaunchAuthOffer, wire.LaunchAuthProof) []byte {
			x.mu.Lock()
			reg := x.mrRun.m.reg
			x.mu.Unlock()
			if _, err := reg.SetDesired(l.role, leadregistry.DesiredStopped); err != nil {
				t.Error(err)
			}
			return l.status(t)
		}
		x.begin()
		h.closed(x, l, reattachStopOrdered)
		h.counted(x, 1, 0, 1)
		h.stop(x)
	})
}

func TestDevLaunchReattachUncertainSend(t *testing.T) {
	h := newRSHost(t)
	a := h.start(0, nil)
	l := h.lead(a, rsAlpha)
	a.admit(l, deskcontrol.OpSend, "s1")
	h.stop(a)

	conns, holder := make(chan net.Conn), &sendHolderFake{takes: true, answer: injectSubmitted}
	x := h.start(1, func(x *handoverRun) {
		withDesk(conns)(x)
		x.cfg.sendPermit = func() error { return nil }
		x.cfg.sendHolders = holder
	})
	h.back(x, l)
	h.counted(x, 1, 1, 0)
	c, ok := x.m.journal.Lookup(controljournal.Principal(x.r.owner()), "s1")
	if !ok || c.State != controljournal.StateUncertain || c.Reason != "daemon-restart" {
		t.Fatalf("the send is %v with the reason %q", c.State, c.Reason)
	}
	d := h.desk(x, conns)
	epoch := d.window(deskcontrol.OpSend)
	if ans := d.ask(l, epoch, clientapi.OpLeadSend, `"command_id":"s2","text":"hello"`); !strings.Contains(ans, clientapi.SendUnsettled) ||
		!strings.Contains(ans, `"uncertain_id":"s1"`) {
		t.Fatalf("a send past the lock: %s", ans)
	}
	if n := len(holder.calls()); n != 0 {
		t.Fatalf("%d messages went to the holder", n)
	}
	if ans := d.ask(l, epoch, clientapi.OpLeadSend, `"command_id":"s3","text":"hello","uncertain_id":"s1"`); !strings.Contains(ans, `"result":"done"`) {
		t.Fatalf("a send that names the uncertain one: %s", ans)
	}
	if calls := holder.calls(); len(calls) != 1 || calls[0].id != "s3" {
		t.Fatalf("the holder got %d messages", len(calls))
	}
	h.stop(x)
}

// A daemon can end at any moment. Whatever it leaves, at most one later daemon
// has the lead, and only a whole file gives it to that one.
func TestDevLaunchReattachCrashPoints(t *testing.T) {
	closes := func(t *testing.T, h *rsHost, l rsLead) {
		x := h.start(1, nil)
		h.closed(x, l, handoverNone)
		h.counted(x, 0, 0, 1)
		h.stop(x)
	}
	t.Run("after the seal", func(t *testing.T) {
		h := newRSHost(t)
		l := h.restart(rsAlpha)[0]
		if err := os.Remove(h.path(handoverName)); err != nil {
			t.Fatal(err)
		}
		closes(t, h, l)
	})
	t.Run("before the rename", func(t *testing.T) {
		h := newRSHost(t)
		l := h.restart(rsAlpha)[0]
		if err := os.Rename(h.path(handoverName), h.path(handoverTmpName)); err != nil {
			t.Fatal(err)
		}
		closes(t, h, l)
	})
	t.Run("after the unlink", func(t *testing.T) {
		h := newRSHost(t)
		l := h.restart(rsAlpha)[0]
		// A daemon took the file and ended before it did anything else.
		x := h.prepare(1, nil)
		m := &managedDaemon{daemon: daemon{Config: x.cfg.Config, log: x.log}, cfg: x.cfg}
		taken := m.takeHandover()
		if taken.h == nil || len(taken.h.Leads) != 1 {
			t.Fatalf("the file was not taken: %s", taken.code)
		}
		taken.wipe()
		h.noFile()
		closes(t, h, l)
	})
	t.Run("after the rename", func(t *testing.T) {
		h := newRSHost(t)
		l := h.restart(rsAlpha)[0]
		x := h.start(1, nil)
		h.back(x, l)
		h.counted(x, 1, 1, 0)
		// While this daemon has the lead, a second one gets no lock and does
		// not look at the lead.
		y, reg := h.prepare(1, nil), h.r.reg
		h.r.reg = new(leadregistry.Registry) // the launch closes the rig's registry
		err := y.launch()
		h.r.reg = reg
		if err == nil || strings.Contains(y.log.String(), "managed") {
			t.Fatalf("a second daemon started: %v\nlog:\n%s", err, y.log)
		}
		h.back(x, l)
		// It ends without a planned restart, and the next one closes the lead.
		x.unplanned()
		h.stop(x)
		closes(t, h, l)
	})
}

func TestDevLaunchReattachOlderDaemonBetween(t *testing.T) {
	h := newRSHost(t)
	l := h.restart(rsAlpha)[0]
	// The older daemon does not look for the file. The launcher is away, so that
	// it cannot close the lead either.
	aside := h.path("aside")
	if err := os.Rename(h.path(handoverName), aside); err != nil {
		t.Fatal(err)
	}
	h.away(true)
	older := h.start(1, nil)
	older.unplanned()
	h.stop(older)
	h.away(false)
	if err := os.Rename(aside, h.path(handoverName)); err != nil {
		t.Fatal(err)
	}
	x := h.start(1, nil)
	h.closed(x, l, reattachPin)
	h.counted(x, 1, 0, 1)
	h.stop(x)
}

// A file that is there and cannot be used closes every lead, and the log has the
// file's code.
func TestDevLaunchReattachFileNotUsed(t *testing.T) {
	for code, change := range map[string]func(*rsHost, *handoverRun){
		handoverStale: func(_ *rsHost, x *handoverRun) {
			x.also(func(f *handoverFile) { f.now = func() uint64 { return 1 } })
		},
		handoverBuild: func(_ *rsHost, x *handoverRun) {
			x.also(func(f *handoverFile) { f.self = func() (string, error) { return mrHex("0"), nil } })
		},
		handoverWaiver: func(h *rsHost, x *handoverRun) { x.started = h.record(2) },
		handoverUnsafe: func(h *rsHost, _ *handoverRun) {
			if err := os.Chmod(h.path(handoverName), 0o640); err != nil {
				h.t.Fatal(err)
			}
		},
	} {
		t.Run(code, func(t *testing.T) {
			h := newRSHost(t)
			l := h.restart(rsAlpha)[0]
			x := h.start(1, func(x *handoverRun) { change(h, x) })
			h.closed(x, l, code)
			h.counted(x, 0, 0, 1)
			if !strings.Contains(x.log.String(), "ataniqd: lead handover: not used: "+code+": ") {
				t.Errorf("the log does not say why\nlog:\n%s", x.log)
			}
			h.stop(x)
		})
	}
}

// A start that is ended while the leads are checked takes none of them back,
// also not one that is proven by then.
func TestDevLaunchReattachStartEnded(t *testing.T) {
	h := newRSHost(t)
	leads := h.restart(rsAlpha, rsBeta)
	x := h.prepare(1, nil)
	answered := make(chan struct{})
	leads[0].fake.answer = func(wire.LaunchAuthOffer, wire.LaunchAuthProof) []byte {
		defer close(answered)
		return leads[0].status(t)
	}
	h.dial[leads[1].holder] = func(ctx context.Context) error {
		<-answered
		time.Sleep(50 * time.Millisecond) // time for the first lead to be proven
		x.cancel()
		<-ctx.Done()
		return unreachable("a test")
	}
	if err := x.launch(); err != nil {
		t.Fatal(err)
	}
	x.mu.Lock()
	x.m = x.mrRun.m
	x.mu.Unlock()
	h.stop(x)
	h.noFile()
	if log := x.log.String(); !strings.Contains(log, "managed-leads handed=2 reattached=0 closed=2\n") ||
		!strings.Contains(log, leads[0].said("closed "+reattachNotTaken)) || x.has(leads[0]) || x.has(leads[1]) {
		t.Fatalf("a lead was taken back\nlog:\n%s", log)
	}
	y := h.start(1, nil)
	h.closed(y, leads[0], handoverNone)
	h.closed(y, leads[1], handoverNone)
	h.counted(y, 0, 0, 2)
	h.stop(y)
}

// The floor that a start of a lead needs is needed to take one back too. It is
// read once for all leads, and below it no lead's secret is used.
func TestDevLaunchReattachPtraceFloor(t *testing.T) {
	for _, c := range []struct {
		name, floor string
		err         error
		ok          bool
	}{
		{"1", "1\n", nil, false},
		{"unreadable", "", errors.New("unreadable"), false},
		{"2", "2\n", nil, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newRSHost(t)
			leads := h.restart(rsAlpha, rsBeta)
			var reads, dials atomic.Int32
			for _, l := range leads {
				h.dial[l.holder] = func(context.Context) error { dials.Add(1); return nil }
			}
			x := h.start(1, func(x *handoverRun) {
				seams := x.cfg.driveSeams
				x.cfg.driveSeams = func(d *managedDrive) {
					seams(d)
					d.ptrace = func() ([]byte, error) { reads.Add(1); return []byte(c.floor), c.err }
				}
			})
			for _, l := range leads {
				if c.ok {
					h.back(x, l)
				} else {
					h.closed(x, l, "ptrace-floor")
				}
			}
			if c.ok {
				h.counted(x, 2, 2, 0)
			} else {
				h.counted(x, 2, 0, 2)
			}
			if n := reads.Load(); n != 1 {
				t.Errorf("the floor was read %d times", n)
			}
			if n := dials.Load(); (n != 0) != c.ok {
				t.Errorf("%d calls to the holders", n)
			}
			h.stop(x)
		})
	}
}

// A start that is ended before it takes the file counts as a run that ended, and
// still leaves no file: the next daemon closes the lead.
func TestDevLaunchHandoverCancelledStart(t *testing.T) {
	// ended runs a daemon that is ended while it begins the step.
	ended := func(h *rsHost, last Step) {
		h.t.Helper()
		x := h.prepare(1, func(x *handoverRun) {
			observe := x.cfg.Observe
			x.cfg.Observe = func(s Step) {
				if observe(s); s == last {
					x.cancel()
				}
			}
			x.onReady = append(x.onReady, func() { h.t.Error("the daemon became ready") })
		})
		if err := x.launch(); err != nil {
			h.t.Fatalf("the start did not end cleanly: %v", err)
		}
		if n := len(x.steps); n == 0 || x.steps[n-1] != last {
			h.t.Fatalf("the start took the steps %v, want %v as the last one", x.steps, last)
		}
		if log := x.log.String(); log != "" {
			h.t.Errorf("log:\n%s", log)
		}
	}
	for _, last := range []Step{StepConfig, StepState, StepLock} {
		t.Run(fmt.Sprint(last), func(t *testing.T) {
			h := newRSHost(t)
			l := h.restart(rsAlpha)[0]
			if err := os.WriteFile(h.path(handoverTmpName), nil, 0o600); err != nil {
				t.Fatal(err)
			}
			ended(h, last)
			h.noFile()
			x := h.start(1, nil)
			h.closed(x, l, handoverNone)
			h.counted(x, 0, 0, 1)
			h.stop(x)
		})
	}
	t.Run("another daemon has the lock", func(t *testing.T) {
		h := newRSHost(t)
		h.restart(rsAlpha)
		lock, err := leadlock.Acquire(leadlock.DaemonPath(h.r.state))
		if err != nil {
			t.Fatal(err)
		}
		defer lock.Release()
		ended(h, StepState)
		if _, err := os.Lstat(h.path(handoverName)); err != nil {
			t.Fatalf("the file of the other daemon: %v", err)
		}
	})
}

// The start waits 5 s for the checks. A check that does not end by then takes
// nothing back, whatever it finds later.
func TestDevLaunchReattachStartBound(t *testing.T) {
	x := newRARig(t)
	log := &mrDLog{}
	x.m.log = log
	entered, late, over := make(chan struct{}), make(chan struct{}), make(chan struct{})
	open := x.m.drive.openDial
	x.m.drive.openDial = func(_ context.Context, holder, cgroup string) (holderDialer, error) {
		close(entered)
		<-late // no context ends this dial
		defer close(over)
		return open(withSingleTry(context.Background()), holder, cgroup)
	}
	done := make(chan struct{})
	go func() { defer close(done); x.m.reattach(context.Background(), takenHandover{h: x.h}) }()
	wait, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	<-entered
	if err := x.clock.BlockUntil(wait, 2); err != nil {
		t.Fatal(err)
	}
	x.clock.Advance(5*time.Second - time.Nanosecond)
	select {
	case <-done:
		t.Fatal("ended before 5 s")
	case <-time.After(50 * time.Millisecond):
	}
	x.clock.Advance(time.Nanosecond)
	select {
	case <-done:
	case <-wait.Done():
		t.Fatal("the start waits longer than 5 s")
	}
	x.wantInSet()
	close(late)
	<-over
	time.Sleep(50 * time.Millisecond)
	x.wantInSet()
	if s := log.String(); !strings.Contains(s, "closed "+reattachNotTaken) || !strings.Contains(s, "managed-leads handed=1 reattached=0 closed=1") {
		t.Errorf("log:\n%s", s)
	}
	wantNoMarker(t, "the log", log.String())
}

func TestDevLaunchHandoverClocks(t *testing.T) {
	for _, tc := range []struct {
		name          string
		wall, elapsed time.Duration
	}{
		{"back after start", 0, time.Second},
		{"back just before expiry", time.Second, 59 * time.Second},
		{"due during restart", time.Second, time.Minute},
		{"suspend", 90 * time.Second, 90 * time.Second},
		{"forward", time.Minute, time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newRSHost(t, time.Minute, time.Hour)
			l := h.restart(rsAlpha)[0]
			// While the daemon is down the wall clock can lose some or
			// all of the elapsed time, or run ahead of it.
			h.boot.Add(uint64(tc.elapsed))
			h.clock.Advance(tc.wall)
			x := h.start(1, nil)
			if tc.wall >= time.Minute || tc.elapsed >= time.Minute {
				h.closed(x, l, reattachWaiverEnded)
			} else {
				h.back(x, l)
				h.boot.Store(handoverTestNow + uint64(time.Minute))
				for end := time.Now().Add(5 * time.Second); x.has(l); time.Sleep(time.Millisecond) {
					if time.Now().After(end) || !h.clock.Now().Before(h.first.Add(time.Minute-time.Second)) {
						t.Fatalf("still running past the boot limit\n%s", x.log)
					}
					h.clock.Advance(20 * time.Millisecond)
				}
				if len(h.signals(l)) != 2 || !x.m.launchClosed(l.role, l.id) {
					t.Fatal("the original boot deadline did not stop both units")
				}
			}
			h.stop(x)
		})
	}
}

// Each lead ends with the waiver that it was started under, however many
// daemons it outlives, and no other lead ends with it.
func TestDevLaunchReattachOwnExpiry(t *testing.T) {
	h := newRSHost(t, time.Hour, 5*time.Hour)
	alpha := h.restart(rsAlpha)[0]
	b := h.start(1, nil)
	h.back(b, alpha)
	beta := h.lead(b, rsBeta)
	h.stop(b)
	handed := b.handed()
	if handed == nil {
		t.Fatalf("no second file\nlog:\n%s", b.log)
	}
	got := map[string]handoverOwnWaiver{}
	for _, l := range handed.Leads {
		got[l.Role.Project()] = l.Waiver
	}
	if want := map[string]handoverOwnWaiver{
		rsAlpha: {Digest: h.record(0).Digest, NotAfter: h.first.Add(time.Hour), BootLimitNS: handoverTestNow + uint64(time.Hour)},
		rsBeta:  {Digest: h.record(1).Digest, NotAfter: h.first.Add(5 * time.Hour), BootLimitNS: handoverTestNow + uint64(5*time.Hour)},
	}; !maps.Equal(got, want) {
		t.Fatalf("handed over with the waivers %v, want %v", got, want)
	}

	x := h.start(2, nil)
	h.back(x, alpha)
	h.back(x, beta)
	h.counted(x, 2, 2, 0)
	h.clock.Advance(time.Hour - time.Second)
	time.Sleep(50 * time.Millisecond)
	if len(h.signals(alpha)) != 0 {
		t.Fatal("stopped before its end")
	}
	h.clock.Advance(time.Second)
	// The watch looks at the clock once more a second later at the latest.
	for end := time.Now().Add(30 * time.Second); x.has(alpha); time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("not stopped at its end\nlog:\n%s", x.log)
		}
		h.clock.Advance(10 * time.Millisecond)
	}
	want := []byte{brokerwire.DevExpirySignal, brokerwire.DevExpirySignal}
	if s := h.signals(alpha); !bytes.Equal(s, want) || !x.m.launchClosed(alpha.role, alpha.id) {
		t.Fatalf("signals %x\nlog:\n%s", s, x.log)
	}
	log := x.log.String()
	if !strings.Contains(log, "ataniqd: stop alpha/lead who=expiry: stopped\n") || strings.Contains(log, "stop beta/lead") ||
		strings.Contains(log, "dev waiver expired") {
		t.Fatalf("not the one lead ended\nlog:\n%s", log)
	}
	h.back(x, beta)
	h.stop(x)
	if got := x.handed(); got == nil || len(got.Leads) != 1 || got.Leads[0].Role != beta.role {
		t.Errorf("the lead that goes on is not alone in the file\nlog:\n%s", x.log)
	}
}

// A stop at the lead's end that is not proven is tried again, and a later launch
// of the role is never stopped for the earlier one's end.
func TestDevLaunchReattachOwnExpiryRetry(t *testing.T) {
	h := newRSHost(t, time.Hour, 5*time.Hour)
	l := h.restart(rsAlpha)[0]
	x := h.start(1, nil)
	h.back(x, l)
	k, ok := x.m.kept.find(l.role, l.id)
	if !ok || len(x.m.kept) != 1 {
		t.Fatal("the lead's own end was not noted")
	}
	h.away(true)
	done := make(chan bool, 1)
	go func() { done <- x.m.stopKeptLead(context.Background(), k) }()
	for tried := false; !tried; {
		select {
		case stopped := <-done:
			if tried = true; stopped {
				t.Error("an unproven stop counts as one")
			}
		case <-time.After(time.Millisecond):
			// The stop asks a launcher that is away again for a while.
			h.clock.Advance(100 * time.Millisecond)
		}
	}
	if h.clock.Now().After(h.first.Add(50 * time.Minute)) {
		t.Fatal("the stop took too long for this test")
	}
	if !x.has(l) || !strings.Contains(x.log.String(), "stop alpha/lead who=expiry: ") {
		t.Fatalf("log:\n%s", x.log)
	}
	h.away(false)
	if !x.m.stopKeptLead(context.Background(), k) || x.has(l) || len(h.signals(l)) != 2 {
		t.Fatalf("the second try did not stop the lead\nlog:\n%s", x.log)
	}
	later := h.lead(x, rsAlpha)
	if !x.m.stopKeptLead(context.Background(), k) || len(h.signals(later)) != 0 || !x.has(later) {
		t.Fatal("a later launch of the role was touched")
	}
	h.stop(x)
}

// The end that the handover gives a lead is held against the longest time that
// any waiver lasts.
func TestDevLaunchReattachImpossibleEnd(t *testing.T) {
	const longest = 7 * 24 * time.Hour
	for _, c := range []struct {
		name string
		end  time.Duration
		code string
	}{
		{"a short one", 2 * time.Hour, ""},
		{"the longest", longest, ""},
		{"too long", longest + time.Second, reattachLaunch},
	} {
		t.Run(c.name, func(t *testing.T) {
			x := newRARig(t)
			x.lead().Waiver.NotAfter = dtT0.Add(c.end)
			p := x.want("")
			if code := x.m.keep(context.Background(), p); code != c.code {
				t.Fatalf("got the code %q, want %q", code, c.code)
			}
			k, kept := x.m.kept.find(x.role, x.launch)
			if kept != (c.code == "") {
				t.Fatalf("kept %t", kept)
			}
			if !kept {
				x.wantInSet()
			} else if k.waiver != x.lead().Waiver || x.closer.holds(x.role) {
				t.Fatal("the lead has another end, or is still to be closed")
			}
		})
	}
}
