package leaddaemon

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"ataniq/internal/assignment"
	"ataniq/internal/clientapi"
	"ataniq/internal/deskcontrol"
	"ataniq/internal/leadholder/wire"
	"ataniq/internal/leadregistry"
	"ataniq/internal/leadunit"
	"ataniq/internal/peercred"
	"ataniq/internal/unitid"
)

// The question whether a lead takes messages, for window.status, for a window
// request that names send and before a send's admission, asked of a real
// holder socket through the daemon's own holders of a send and its dial: one
// bound of sendQuestionBound for the whole question, one try of the dial, and
// every failure a "send not offered" that ends nothing.

// sbDesk is the desk's bound of one refresh, which every answer here must keep
// well inside: the tests ask for less than a second.
const sbDesk = time.Second

// sbMode is what the fake holder does with a connection, or how its socket
// stands.
type sbMode int

const (
	sbTakes   sbMode = iota // a healthy holder that takes messages
	sbNoTakes               // a healthy holder that takes none
	sbMissing               // no control socket in ctl/
	sbSilent                // the holder accepts and never answers
	sbRefused               // the socket is there and refuses the connection
)

func (m sbMode) String() string {
	return [...]string{"takes", "no-takes", "missing", "silent", "refused"}[m]
}

// sbClock counts the dial's sleeps between tries: under the question there
// must be none.
type sbClock struct {
	leadunit.Clock
	sleeps atomic.Int32
}

func (c *sbClock) Sleep(ctx context.Context, d time.Duration) error {
	c.sleeps.Add(1)
	return c.Clock.Sleep(ctx, d)
}

// sbRig is the managed desk with send composed, whose holders of a send are
// the daemon's own (managedSendHolders over the composed directory and
// registry, the dial of D1 over a launch folder tree) and whose lead's holder
// is a fake on a real Unix socket in that tree's ctl/.
type sbRig struct {
	*sendFixture
	clock   *sbClock
	ctl     string
	root    string
	binding wire.LaunchBinding
	fake    *pk4Fake

	mu    sync.Mutex
	dials []*holderDial
	mode  sbMode
	l     *net.UnixListener
	// live counts the holder's connections whose handler has not returned:
	// a handler returns when the daemon has closed its end.
	live    atomic.Int32
	handled sync.WaitGroup
}

func newSBRig(t *testing.T) *sbRig {
	t.Helper()
	f := newSendFixture(t)
	x := &sbRig{sendFixture: f, clock: &sbClock{Clock: leadunit.NewFakeClock(dtT0)}}
	// The lead's holder is observed in the composed registry, at the
	// fixture's launch, in the control group the fake peer reports.
	role := mrRole(t, "alpha")
	want, ok := parseDeskLaunch(deskcontrol.LaunchID(strings.TrimPrefix(f.launch, "launch/")))
	if !ok {
		t.Fatalf("launch %q", f.launch)
	}
	id := assignment.LaunchID{Epoch: want.Epoch, Intent: want.Intent}
	if _, err := f.m.reg.RecordDispatch(role, id, unitid.Holder, leadregistry.DispatchChange{
		Stage: leadregistry.StageObserved, InvocationID: "inv-holder", ControlGroupPath: dtCgroup,
	}); err != nil {
		t.Fatal(err)
	}
	entries, err := f.m.reg.Dispatches(role)
	if err != nil {
		t.Fatal(err)
	}
	var holder string
	for _, e := range entries {
		if e.Purpose == unitid.Holder && e.Launch == id {
			holder = e.Name
			if x.binding, err = bindingOf(e.Binding); err != nil {
				t.Fatal(err)
			}
		}
	}
	if holder == "" {
		t.Fatal("no holder entry for the launch")
	}
	cfg := x.tree(holder)
	x.fake = pk4NewFake(t)
	x.fake.binding = x.binding
	x.fake.status.Epoch, x.fake.status.Lead = x.binding.Epoch, x.binding.Role
	views := managedViewHolders{
		launches: managedDeskDirectory{f.m}, reg: f.m.reg, timeout: managedControlTimeout,
		secrets: vhSecrets(func(name string) ([]byte, bool) { return bytes.Clone(pk4Secret), name == holder }),
		dial: func(ctx context.Context, holder, cgroup, socket string) (holderDialer, error) {
			d, err := openHolderSocket(ctx, cfg, holder, cgroup, socket)
			if err != nil {
				return nil, err
			}
			x.mu.Lock()
			x.dials = append(x.dials, d)
			x.mu.Unlock()
			return d, nil
		},
	}
	ss := f.sends()
	ss.mu.Lock()
	ss.holders = managedSendHolders{views: views}
	ss.mu.Unlock()
	t.Cleanup(func() {
		x.mu.Lock()
		if x.l != nil {
			x.l.Close()
		}
		x.mu.Unlock()
		x.handled.Wait()
	})
	return x
}

// tree makes the launch folder tree of holder in a short temporary folder, as
// newDTTreeAt does for its own holder name: Fstat reports the test user as
// root and ctl/ as the holder user's.
func (x *sbRig) tree(holder string) dialConfig {
	t := x.t
	t.Helper()
	stem, ok := launchStem(holder)
	if !ok {
		t.Fatalf("holder name %q", holder)
	}
	x.root = dtRoot(t)
	const run = "r"
	x.ctl = filepath.Join(x.root, run, dtInst16, launchHolderFolder, stem, wire.ControlFolderName)
	if err := os.MkdirAll(x.ctl, 0o755); err != nil {
		t.Fatal(err)
	}
	for p := x.ctl; len(p) > len(x.root); p = filepath.Dir(p) {
		if err := os.Chmod(p, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := unix.Chmod(x.ctl, 0o2750); err != nil {
		t.Fatal(err)
	}
	var ctlSt unix.Stat_t
	if err := unix.Stat(x.ctl, &ctlSt); err != nil {
		t.Fatal(err)
	}
	return dialConfig{Root: x.root, InstanceRun: "/" + run, Inst16: dtInst16, RootUID: uint32(os.Getuid()), DaemonUID: dtDaemon,
		DaemonGID: uint32(os.Getgid()), Peers: &peercred.Fake{Cred: peercred.Cred{UID: dtOwner, Cgroup: dtCgroup}},
		Clock: x.clock, DialTimeout: managedDialTimeout, Retry: managedDialRetry,
		Fstat: func(fd int, st *unix.Stat_t) error {
			if err := unix.Fstat(fd, st); err != nil {
				return err
			}
			if st.Ino == ctlSt.Ino && st.Dev == ctlSt.Dev {
				st.Uid = dtOwner
			}
			return nil
		}}
}

// set puts the holder in mode: its socket in ctl/ is made, kept or removed,
// and every later connection is served so.
func (x *sbRig) set(mode sbMode) {
	t := x.t
	t.Helper()
	x.mu.Lock()
	defer x.mu.Unlock()
	x.mode = mode
	socket := filepath.Join(x.ctl, managedControlSocket)
	if mode == sbMissing {
		if x.l != nil {
			x.l.Close()
			x.l = nil
		}
		if err := os.Remove(socket); err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		return
	}
	if x.l != nil && mode != sbRefused {
		return
	}
	if x.l != nil {
		// A socket whose listener is gone refuses the connection.
		x.l.Close()
		x.l = nil
		return
	}
	os.Remove(socket)
	short := filepath.Join(x.root, "s")
	l, err := net.Listen("unix", short)
	if err != nil {
		t.Fatal(err)
	}
	ul := l.(*net.UnixListener)
	ul.SetUnlinkOnClose(false)
	if err := os.Rename(short, socket); err != nil {
		t.Fatal(err)
	}
	if mode == sbRefused {
		ul.Close()
		return
	}
	x.l = ul
	x.handled.Add(1)
	go func() {
		defer x.handled.Done()
		for {
			c, err := ul.Accept()
			if err != nil {
				return
			}
			x.live.Add(1)
			x.handled.Add(1)
			go func() {
				defer x.handled.Done()
				defer x.live.Add(-1)
				defer c.Close()
				x.mu.Lock()
				mode := x.mode
				x.mu.Unlock()
				switch mode {
				case sbTakes, sbNoTakes:
					fake := *x.fake
					fake.status.TakesMessages = mode == sbTakes
					fake.peer(c, wire.NewReader(c, wire.ControlRequests), &pk4Seen{})
				default:
					// Accept, read what comes and never answer.
					io.Copy(io.Discard, c)
				}
			}()
		}
	}()
}

// settled holds that nothing of the question stayed behind: every dial it
// opened is closed, the holder's handlers have all returned (the daemon closed
// its connections), and the dial never slept for a retry.
func (x *sbRig) settled(what string) {
	t := x.t
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for x.live.Load() != 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if n := x.live.Load(); n != 0 {
		t.Fatalf("%s: %d holder connections still open", what, n)
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	for i, d := range x.dials {
		d.mu.Lock()
		closed := d.ctl < 0
		d.mu.Unlock()
		if !closed {
			t.Fatalf("%s: dial %d is still open", what, i)
		}
	}
	if n := x.clock.sleeps.Load(); n != 0 {
		t.Fatalf("%s: the dial slept %d times for a retry", what, n)
	}
}

func TestManagedSendBound(t *testing.T) {
	t.Run("Bounds", testSBBounds)
	t.Run("HealthyHolder", testSBHealthy)
	for _, mode := range []sbMode{sbMissing, sbSilent, sbRefused} {
		t.Run("Status/"+mode.String(), func(t *testing.T) { testSBStatus(t, mode) })
		t.Run("WindowRequest/"+mode.String(), func(t *testing.T) { testSBWindowRequest(t, mode) })
		t.Run("Send/"+mode.String(), func(t *testing.T) { testSBSend(t, mode) })
	}
	t.Run("OtherCallsKeepTheirBounds", testSBOtherCalls)
}

// testSBBounds holds the named bounds: the question's, under a second and at
// most 300 ms, and the dial's and the control exchange's of every other call.
func testSBBounds(t *testing.T) {
	if sendQuestionBound <= 0 || sendQuestionBound > 300*time.Millisecond {
		t.Fatalf("sendQuestionBound %v", sendQuestionBound)
	}
	if managedDialTimeout != 20*time.Second || managedControlTimeout != 30*time.Second {
		t.Fatalf("dial %v, control %v", managedDialTimeout, managedControlTimeout)
	}
}

// sbStatus reads window.status within the desk's bound.
func (x *sbRig) sbStatus(what string) (clientapi.DeskWindowStatus, map[string]json.RawMessage) {
	x.t.Helper()
	start := time.Now()
	s, fields := x.status()
	if took := time.Since(start); took >= sbDesk {
		x.t.Fatalf("%s: window.status answered after %v, want under %v", what, took, sbDesk)
	}
	return s, fields
}

// sbStatusOn reads window.status through the desk's client within the desk's
// bound.
func (x *sbRig) sbStatusOn(d *clientapi.DeskClient) (clientapi.DeskWindowStatus, error) {
	x.t.Helper()
	start := time.Now()
	var raw json.RawMessage
	err := d.Call(context.Background(), x.target, clientapi.OpWindowStatus, map[string]any{"v": 1, "launch": x.launch}, &raw)
	if took := time.Since(start); took >= sbDesk {
		x.t.Fatalf("window.status answered after %v, want under %v", took, sbDesk)
	}
	if err != nil {
		return clientapi.DeskWindowStatus{}, err
	}
	return clientapi.DecodeDeskWindowStatus(raw, x.target, x.launch)
}

// endLead records the end of the fixture's launch, as the daemon does when
// the lead ended by itself: its holder's registry entry is no longer open.
func (x *sbRig) endLead() {
	x.t.Helper()
	want, _ := parseDeskLaunch(deskcontrol.LaunchID(strings.TrimPrefix(x.launch, "launch/")))
	if _, err := x.m.reg.RecordOutcomeWith(mrRole(x.t, "alpha"), want.Intent, want.Epoch, leadregistry.OutcomeFailed,
		leadregistry.UnitEvidence{}, leadregistry.OutcomeOptions{}); err != nil {
		x.t.Fatal(err)
	}
}

// sbAsk asks op within the desk's bound.
func (x *sbRig) sbAsk(what, op, params string) clientapi.Response {
	x.t.Helper()
	start := time.Now()
	r := x.ask(op, params)
	if took := time.Since(start); took >= sbDesk {
		x.t.Fatalf("%s: %s answered after %v, want under %v", what, op, took, sbDesk)
	}
	return r
}

func (x *sbRig) sendParams() string {
	return strings.Replace(x.windowFixture.params(), `"ops":["stop","start"]`, `"ops":["stop","start","send"]`, 1)
}

// testSBHealthy is the path itself: a holder that takes messages is offered
// send, by the status and the window request; one that takes none is not.
func testSBHealthy(t *testing.T) {
	x := newSBRig(t)
	x.set(sbTakes)
	if s, _ := x.sbStatus("takes"); !s.Offers(clientapi.WindowOpSend) {
		t.Fatalf("a holder that takes messages: offered %v", s.OfferedOps)
	}
	x.set(sbNoTakes)
	if s, fields := x.sbStatus("no takes"); s.OfferedOps != nil || fields["offered_ops"] != nil {
		t.Fatalf("a holder that takes no messages: offered %v", s.OfferedOps)
	}
	if r := x.sbAsk("no takes", clientapi.OpWindowRequest, x.sendParams()); r.OK || r.Error == nil || r.Error.Code != clientapi.CodeForbidden || len(x.seat.pendingIDs()) != 0 {
		t.Fatalf("a window with send for a holder that takes no messages: %+v", r)
	}
	x.set(sbTakes)
	if r := x.sbAsk("takes", clientapi.OpWindowRequest, x.sendParams()); !r.OK || len(x.seat.pendingIDs()) != 1 {
		t.Fatalf("a window with send for a holder that takes messages: %+v", r)
	}
	x.settled("healthy")
}

// testSBStatus is cases (a) to (c): window.status answers within the desk's
// bound, offers no send, and is otherwise the status of a healthy holder that
// takes no messages; the connection goes on.
func testSBStatus(t *testing.T, mode sbMode) {
	x := newSBRig(t)
	x.set(sbNoTakes)
	_, healthy := x.sbStatus("healthy")
	x.settled("healthy")
	x.set(mode)
	for i := range 2 {
		s, got := x.sbStatus(mode.String())
		if s.Offers(clientapi.WindowOpSend) || got["offered_ops"] != nil {
			t.Fatalf("%s: offered %v", mode, s.OfferedOps)
		}
		if !reflect.DeepEqual(got, healthy) {
			t.Fatalf("%s read %d: status %s, want that of a healthy holder that takes no messages, %s", mode, i, sbJSON(got), sbJSON(healthy))
		}
		x.settled(mode.String())
	}
	// The connection and the session go on: a healthy holder is offered
	// send again on the same connection.
	x.set(sbTakes)
	if s, _ := x.sbStatus("again"); !s.Offers(clientapi.WindowOpSend) {
		t.Fatalf("after %s the holder that takes messages: offered %v", mode, s.OfferedOps)
	}
}

// testSBWindowRequest is case (d): a window request that names send answers
// within the desk's bound as for a healthy holder that takes no messages, a
// refusal that raises no card, and the connection goes on.
func testSBWindowRequest(t *testing.T, mode sbMode) {
	x := newSBRig(t)
	x.set(sbNoTakes)
	healthy := x.sbAsk("healthy", clientapi.OpWindowRequest, x.sendParams())
	x.set(mode)
	got := x.sbAsk(mode.String(), clientapi.OpWindowRequest, x.sendParams())
	if got.OK || got.Error == nil || healthy.Error == nil || !reflect.DeepEqual(*got.Error, *healthy.Error) || len(x.seat.pendingIDs()) != 0 {
		t.Fatalf("%s: window.request %+v %+v, want %+v %+v and no card", mode, got, got.Error, healthy, healthy.Error)
	}
	x.settled(mode.String())
	// A request without send needs no holder and opens as before.
	if r := x.sbAsk("without send", clientapi.OpWindowRequest, x.windowFixture.params()); !r.OK || len(x.seat.pendingIDs()) != 1 {
		t.Fatalf("after %s a window request without send: %+v", mode, r)
	}
}

// testSBSend is case (e): a send under a window that allows send, to a lead
// whose holder does not answer the question, is refused before its admission
// within the desk's bound, with the refusal of its own, and nothing is
// admitted, written or spent.
func testSBSend(t *testing.T, mode sbMode) {
	x := newSBRig(t)
	x.openWindow(deskcontrol.OpSend)
	x.set(mode)
	before := x.journalBytes()
	r := x.sbAsk(mode.String(), clientapi.OpLeadSend, x.params("b1", "", "hello"))
	if r.OK || r.Error == nil || r.Error.Code != clientapi.CodeSendRefused || r.Error.Message != clientapi.SendRefusedNotOffered {
		t.Fatalf("%s: lead.send %+v %+v, want %s %s", mode, r, r.Error, clientapi.CodeSendRefused, clientapi.SendRefusedNotOffered)
	}
	if !bytes.Equal(before, x.journalBytes()) {
		t.Fatalf("%s: the refused send wrote to the journal", mode)
	}
	x.settled(mode.String())
	// Nothing was spent and the window holds: the same send reaches a
	// healthy holder, whose inject the fake answers with a bare ok.
	x.set(sbTakes)
	r = x.sbAsk("healthy", clientapi.OpLeadSend, x.params("b2", "", "hello"))
	if got, err := clientapi.DecodeDeskReceipt(r.Result, "b2"); !r.OK || err != nil || got.Result != resultUncertain {
		t.Fatalf("after %s a send to a healthy holder: %+v %+v, %v", mode, r, r.Error, err)
	}
}

// testSBOtherCalls holds that the one try is the question's alone: a dial
// without the mark waits for a missing socket on its clock, for the dial
// timeout, as before.
func testSBOtherCalls(t *testing.T) {
	x := newSBRig(t)
	x.set(sbMissing)
	clock := x.clock.Clock.(*leadunit.FakeClock)
	cfg := x.tree("ataniq-m2-" + strings.Repeat("cd", 16) + "-holder.service")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := openHolderSocket(ctx, cfg, "ataniq-m2-"+strings.Repeat("cd", 16)+"-holder.service", dtCgroup, managedControlSocket)
		done <- err
	}()
	if err := clock.BlockUntil(context.Background(), 1); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		t.Fatalf("a dial without the mark gave up at once: %v", err)
	default:
	}
	clock.Advance(managedDialTimeout)
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("a missing socket was dialled")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the dial did not end at its timeout")
	}
	if x.clock.sleeps.Load() == 0 {
		t.Fatal("the dial without the mark never slept for a retry")
	}
}

func sbJSON(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return fmt.Sprint(v)
	}
	return string(b)
}
