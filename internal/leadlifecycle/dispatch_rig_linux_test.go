package leadlifecycle

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"ataniq/internal/assignment"
	"ataniq/internal/assignment/launchrec"
	"ataniq/internal/assignment/wire"
	"ataniq/internal/instanceid"
	"ataniq/internal/leadregistry"
	"ataniq/internal/leadrole"
	"ataniq/internal/leadunit"
	"ataniq/internal/unitid"
)

// The made-up values of the managed rig: no host, user, path or secret.
var (
	dLedger = strings.Repeat("e1a7c35f", 4)
	dLog    = strings.Repeat("d462b91e", 4)
)

const (
	dBoot  = "0f8e7d6c-5b4a-4938-8271-605f4e3d2c1b"
	dSlice = "ataniq-0123456789abcdef.slice"
	dGoDir = "/run/test-launcher/go/"
)

func dHomeKey() ed25519.PrivateKey {
	return ed25519.NewKeyFromSeed(bytes.Repeat([]byte("h"), ed25519.SeedSize))
}

func dOtherKey() ed25519.PrivateKey {
	return ed25519.NewKeyFromSeed(bytes.Repeat([]byte{7}, ed25519.SeedSize))
}

func hex64(seed string) string { return strings.Repeat(seed, 64/len(seed)) }

// lcall is one call of the test launcher, as it came in: logged before any
// check, so that a refused call is seen too.
type lcall struct {
	op   string
	name string
	// inv is the invocation a Signal or an Empty named.
	inv string
	sig syscall.Signal
}

// lname is what the test launcher knows of one name: the launcher's consumed
// record, modelled on the rules of internal/launcher (ops_stop_linux.go).
type lname struct {
	spec     leadunit.Spec
	sent     bool
	closed   string
	observed bool
	inv      string
	cgPath   string
	cgID     string
}

// fakeLauncher is a test double of the launcher seam over [leadunit.Fake]: a
// consumed, sent, observed and closed map that mirrors the real launcher's
// rules, and handles that refuse names outside their launch as the client
// does. It opens no socket.
type fakeLauncher struct {
	t    *testing.T
	fake *leadunit.Fake

	mu    sync.Mutex
	names map[string]*lname
	calls []lcall
	// unavail makes the next n calls of an op answer unavailable; -1 is every
	// call.
	unavail map[string]int
	// failWith makes every call of an op answer the error.
	failWith map[string]error
	// unbound makes an op refuse a name as unbound ("op/name").
	unbound map[string]bool
	// dropIns is a drop-in file per unit name: while the unit is loaded its
	// state shows the path in DropInPaths, so the launcher's match refuses it.
	dropIns map[string]string
	// afterSignal runs after every Signal that reached the manager.
	afterSignal func(name string, sig syscall.Signal)
	// beforeSignal runs before every Signal, after it is logged.
	beforeSignal func(name string, sig syscall.Signal)
	// scramble, when set, rewrites the description members of every state
	// the handles return.
	scramble func(st leadunit.State) leadunit.State
	// onStart is the launcher's start-holder behind a handle's Start: the
	// launch's line and the holder's name. Nil starts nothing.
	onStart func(line []byte, name string) (leadunit.State, error)
	// consumedAs, when set, answers every Consumed call in place of the
	// names' record: a reply a launcher's own ledger would not hold.
	consumedAs func(name string) (consumed, sent bool, closed string)
}

func newFakeLauncher(t *testing.T, fake *leadunit.Fake) *fakeLauncher {
	return &fakeLauncher{t: t, fake: fake, names: map[string]*lname{}, unavail: map[string]int{}, unbound: map[string]bool{}}
}

// log records a call and says whether it is to be answered unavailable.
func (f *fakeLauncher) log(c lcall) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, c)
	if err := f.failWith[c.op]; err != nil {
		return err
	}
	if n := f.unavail[c.op]; n != 0 {
		if n > 0 {
			f.unavail[c.op] = n - 1
		}
		return fmt.Errorf("%w: the launcher is not reachable", leadunit.ErrUnavailable)
	}
	return nil
}

func (f *fakeLauncher) setFailure(op string, err error) {
	f.mu.Lock()
	if f.failWith == nil {
		f.failWith = map[string]error{}
	}
	f.failWith[op] = err
	f.mu.Unlock()
}

func (f *fakeLauncher) setUnavailable(op string, n int) {
	f.mu.Lock()
	f.unavail[op] = n
	f.mu.Unlock()
}

func (f *fakeLauncher) refuseUnbound(op, name string) {
	f.mu.Lock()
	f.unbound[op+"/"+name] = true
	f.mu.Unlock()
}

// addDropIn makes the unit of that name show a drop-in file at path for as
// long as it is loaded. Unlike refuseUnbound, the refusal ends with the unit.
func (f *fakeLauncher) addDropIn(name, path string) {
	f.mu.Lock()
	if f.dropIns == nil {
		f.dropIns = map[string]string{}
	}
	f.dropIns[name] = path
	f.mu.Unlock()
}

// withDropIn is the state of a unit as the manager shows it: a loaded unit
// with a drop-in added by addDropIn has its path in DropInPaths.
func (f *fakeLauncher) withDropIn(st leadunit.State) leadunit.State {
	f.mu.Lock()
	defer f.mu.Unlock()
	if p, ok := f.dropIns[st.Unit]; ok && st.Loaded {
		st.DropInPaths = append(append([]string(nil), st.DropInPaths...), p)
	}
	return st
}

func (f *fakeLauncher) isUnbound(op, name string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.unbound[op+"/"+name]
}

func (f *fakeLauncher) name(n string) *lname {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.names[n]
}

// callsOf returns the logged calls of one op.
func (f *fakeLauncher) callsOf(op string) []lcall {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []lcall
	for _, c := range f.calls {
		if c.op == op {
			out = append(out, c)
		}
	}
	return out
}

// callsNaming returns every logged call that names the unit.
func (f *fakeLauncher) callsNaming(name string) []lcall {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []lcall
	for _, c := range f.calls {
		if c.name == name {
			out = append(out, c)
		}
	}
	return out
}

func (f *fakeLauncher) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

// consume is the launcher consuming both names of a launch (start-holder).
func (f *fakeLauncher) consume(specs ...leadunit.Spec) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, s := range specs {
		f.names[s.Unit] = &lname{spec: s}
	}
}

func (f *fakeLauncher) markSent(name string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.names[name].sent = true
}

func (f *fakeLauncher) close(name, stage string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.names[name].closed = stage
}

// Launch implements [Launcher].
func (f *fakeLauncher) Launch(binding []byte) (LaunchUnits, error) {
	rec, err := launchrec.Decode(binding)
	if err != nil {
		return nil, err
	}
	t := rec.Tuple()
	holder, err := t.UnitName(unitid.Holder)
	if err != nil {
		return nil, err
	}
	workload, err := t.UnitName(unitid.Workload)
	if err != nil {
		return nil, err
	}
	f.log(lcall{op: "launch", name: holder})
	return &fakeHandle{f: f, holder: holder, workload: workload, line: binding}, nil
}

// Consumed implements [Launcher].
func (f *fakeLauncher) Consumed(ctx context.Context, name string) (consumed, sent bool, closed string, err error) {
	if err := f.log(lcall{op: "consumed", name: name}); err != nil {
		return false, false, "", err
	}
	if as := f.consumedAs; as != nil {
		c, s, cl := as(name)
		return c, s, cl, nil
	}
	if n := f.name(name); n != nil {
		f.mu.Lock()
		defer f.mu.Unlock()
		return true, n.sent, n.closed, nil
	}
	return false, false, "", nil
}

// fakeHandle is the daemon's handle on one launch: the two names only.
type fakeHandle struct {
	f        *fakeLauncher
	holder   string
	workload string
	line     []byte
}

var _ LaunchUnits = (*fakeHandle)(nil)

func (h *fakeHandle) ours(name string) error {
	if name != h.holder && name != h.workload {
		return fmt.Errorf("%w: %q is not a unit of this launch", leadunit.ErrUnbound, name)
	}
	return nil
}

// enter logs the call, then refuses it as the client and the launcher would:
// unavailable, a name outside the launch, an unbound unit.
func (h *fakeHandle) enter(c lcall) error {
	if err := h.f.log(c); err != nil {
		return err
	}
	if err := h.ours(c.name); err != nil {
		return err
	}
	if h.f.isUnbound(c.op, c.name) {
		return fmt.Errorf("%w: the unit is not shown to be the unit of the launch", leadunit.ErrUnbound)
	}
	return nil
}

func (h *fakeHandle) shown(st leadunit.State) leadunit.State {
	if h.f.scramble != nil {
		return h.f.scramble(st)
	}
	return st
}

// Start models the launcher's start-holder, which only the bound start calls:
// the call is logged and refused as enter refuses (a failure set for "start"
// is a refusal before the names are consumed), the workload's name is refused,
// and onStart consumes, sends and answers as the client would.
func (h *fakeHandle) Start(ctx context.Context, spec leadunit.Spec) (leadunit.State, error) {
	if err := h.enter(lcall{op: "start", name: spec.Unit}); err != nil {
		return leadunit.State{}, err
	}
	h.f.mu.Lock()
	start := h.f.onStart
	h.f.mu.Unlock()
	switch {
	case spec.Unit != h.holder:
		return leadunit.State{}, fmt.Errorf("%w: the test launcher never starts the workload", leadunit.ErrUnbound)
	case start == nil:
		return leadunit.State{}, errors.New("the test launcher starts no unit for the controller")
	}
	return start(h.line, spec.Unit)
}

func (h *fakeHandle) Inspect(ctx context.Context, unit string) (leadunit.State, error) {
	if err := h.enter(lcall{op: "inspect", name: unit}); err != nil {
		return leadunit.State{}, err
	}
	st, err := h.f.fake.Inspect(ctx, unit)
	return h.shown(h.f.withDropIn(st)), err
}

func (h *fakeHandle) match(unit string) (*lname, leadunit.State, error) {
	n := h.f.name(unit)
	if n == nil {
		return nil, leadunit.State{}, errors.New("launcher refused: not-consumed")
	}
	return n, leadunit.State{}, nil
}

func (h *fakeHandle) Observe(ctx context.Context, unit string) (leadunit.State, error) {
	if err := h.enter(lcall{op: "observe", name: unit}); err != nil {
		return leadunit.State{}, err
	}
	n, _, err := h.match(unit)
	if err != nil {
		return leadunit.State{}, err
	}
	if !n.sent {
		return leadunit.State{}, errors.New("launcher refused: not-sent")
	}
	st, err := h.f.fake.Inspect(ctx, unit)
	if err != nil {
		return leadunit.State{}, err
	}
	st = h.f.withDropIn(st)
	if err := leadunit.MatchBound(n.spec, st, nil); err != nil {
		return leadunit.State{}, err
	}
	h.f.mu.Lock()
	if n.observed && n.inv != st.InvocationID {
		h.f.mu.Unlock()
		return leadunit.State{}, fmt.Errorf("%w: not the first observation", leadunit.ErrInvocationChanged)
	}
	n.observed, n.inv, n.cgPath, n.cgID = true, st.InvocationID, st.ControlGroup, st.ControlGroupID
	h.f.mu.Unlock()
	h.f.fake.RemoveGoFile(n.spec.GoFile)
	return h.shown(st), nil
}

func (h *fakeHandle) Fence(ctx context.Context, unit string) (leadunit.State, error) {
	if err := h.enter(lcall{op: "fence", name: unit}); err != nil {
		// The launcher removes the go-file before it matches the unit.
		if errors.Is(err, leadunit.ErrUnbound) && h.ours(unit) == nil {
			h.f.fake.Fence(ctx, unit)
		}
		return leadunit.State{}, err
	}
	n, _, err := h.match(unit)
	if err != nil {
		return leadunit.State{}, err
	}
	st, err := h.f.fake.Fence(ctx, unit)
	if err != nil {
		return leadunit.State{}, err
	}
	h.f.mu.Lock()
	closed := n.closed
	h.f.mu.Unlock()
	if closed != "" {
		return leadunit.State{Unit: unit, Active: leadunit.ActiveUnknown}, nil
	}
	if !st.Loaded {
		h.f.close(unit, "fenced")
		return h.shown(st), nil
	}
	st = h.f.withDropIn(st)
	if err := leadunit.MatchBound(n.spec, st, nil); err != nil {
		return leadunit.State{}, err
	}
	h.f.mu.Lock()
	defer h.f.mu.Unlock()
	if !n.sent {
		return leadunit.State{}, fmt.Errorf("%w: a unit of a name that was never sent is loaded", leadunit.ErrUnbound)
	}
	if !n.observed {
		n.observed, n.inv, n.cgPath, n.cgID = true, st.InvocationID, st.ControlGroup, st.ControlGroupID
	}
	return h.shown(st), nil
}

// recorded checks the invocation and control group a request says against the
// launcher's first observation of the name.
func (h *fakeHandle) recorded(n *lname, st leadunit.State, cur *leadunit.State) error {
	h.f.mu.Lock()
	defer h.f.mu.Unlock()
	switch {
	case !n.observed:
		return errors.New("launcher refused: not-observed")
	case n.inv != st.InvocationID || n.cgID != st.ControlGroupID || n.cgPath != st.ControlGroup:
		return fmt.Errorf("%w: the invocation is not the recorded one", leadunit.ErrInvocationChanged)
	}
	if cur != nil && cur.Loaded && (cur.InvocationID != st.InvocationID || cur.ControlGroupID != st.ControlGroupID) {
		return fmt.Errorf("%w: the invocation is not the recorded one", leadunit.ErrInvocationChanged)
	}
	return nil
}

func (h *fakeHandle) Signal(ctx context.Context, st leadunit.State, sig syscall.Signal) error {
	if err := h.enter(lcall{op: "signal", name: st.Unit, inv: st.InvocationID, sig: sig}); err != nil {
		return err
	}
	h.f.mu.Lock()
	before := h.f.beforeSignal
	h.f.mu.Unlock()
	if before != nil {
		before(st.Unit, sig)
	}
	n, _, err := h.match(st.Unit)
	if err != nil {
		return err
	}
	cur, err := h.f.fake.Inspect(ctx, st.Unit)
	if err != nil {
		return err
	}
	cur = h.f.withDropIn(cur)
	if err := leadunit.MatchBound(n.spec, cur, nil); err != nil {
		return err
	}
	if err := h.recorded(n, st, &cur); err != nil {
		return err
	}
	err = h.f.fake.Signal(ctx, cur, sig)
	if h.f.afterSignal != nil {
		h.f.afterSignal(st.Unit, sig)
	}
	return err
}

func (h *fakeHandle) Empty(ctx context.Context, st leadunit.State) (bool, error) {
	if err := h.enter(lcall{op: "empty", name: st.Unit, inv: st.InvocationID}); err != nil {
		return false, err
	}
	n, _, err := h.match(st.Unit)
	if err != nil {
		return false, err
	}
	if err := h.recorded(n, st, nil); err != nil {
		return false, err
	}
	rec := leadunit.State{Unit: st.Unit, InvocationID: st.InvocationID, ControlGroup: st.ControlGroup, ControlGroupID: st.ControlGroupID}
	empty, err := h.f.fake.Empty(ctx, rec)
	if err == nil && empty {
		h.f.mu.Lock()
		if n.closed == "" {
			n.closed = "gone"
		}
		h.f.mu.Unlock()
	}
	return empty, err
}

// dLaunch is one launch the rig bound: the home's signed record, as the
// registry holds it, and the unit names it derives.
type dLaunch struct {
	role leadrole.Role
	rec  launchrec.Record
	line []byte
	id   assignment.LaunchID
	tup  unitid.Tuple
}

func (l *dLaunch) name(p unitid.Purpose) string {
	n, err := l.tup.UnitName(p)
	if err != nil {
		panic(err)
	}
	return n
}

// dRig is a managed registry in a state root of its own, a fake unit manager
// on a fake clock, the test launcher over it, and a controller.
type dRig struct {
	t     *testing.T
	root  string
	dir   string
	id    instanceid.Identity
	pins  leadregistry.HomePins
	clock *leadunit.FakeClock
	fake  *leadunit.Fake
	fl    *fakeLauncher
	reg   *leadregistry.Registry
	ctl   *Controller
	pre   *fakePreflight
	hold  *fakeHolder
	quiet *fakeQuiesce
	files []*os.File
	// home, when set, is passed to every controller the rig builds.
	home Home
}

func newDRig(t *testing.T) *dRig {
	t.Helper()
	d := &dRig{t: t, pre: &fakePreflight{}, hold: &fakeHolder{}, quiet: &fakeQuiesce{}}
	d.root = filepath.Join(t.TempDir(), "state")
	f, err := instanceid.OpenRoot(d.root, true)
	noErr(t, err)
	defer f.Close()
	d.id, err = instanceid.InitAt(f, "")
	noErr(t, err)
	d.dir = filepath.Join(d.root, "registry")
	d.pins = leadregistry.HomePins{Key: dHomeKey().Public().(ed25519.PublicKey), LedgerID: dLedger, LaunchLogID: dLog, BootID: dBoot}
	d.clock = leadunit.NewFakeClock(t0)
	d.fake = leadunit.NewFake(d.clock)
	d.fl = newFakeLauncher(t, d.fake)
	d.open()
	return d
}

// open opens the registry and builds a controller on it: called again after a
// close it is the daemon coming back in the same boot.
func (d *dRig) open() {
	d.t.Helper()
	reg, err := leadregistry.OpenManaged(d.dir, leadregistry.Options{Now: d.clock.Now}, d.pins)
	if err != nil {
		d.t.Fatalf("OpenManaged: %v", err)
	}
	d.reg = reg
	d.t.Cleanup(func() { reg.Close() })
	d.ctl, err = New(Options{Registry: reg, Launcher: d.fl, Clock: d.clock, Preflight: d.pre, Holder: d.hold, Quiesce: d.quiet, Home: d.home})
	noErr(d.t, err)
}

func (d *dRig) restart() {
	d.t.Helper()
	noErr(d.t, d.reg.Close())
	d.open()
}

// drive runs fn in a goroutine and moves the fake clock one poll interval at a
// time whenever fn sleeps on it, until fn returns.
func (d *dRig) drive(fn func()) {
	d.t.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		fn()
	}()
	deadline := time.Now().Add(30 * time.Second)
	for {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Millisecond)
		err := d.clock.BlockUntil(ctx, 1)
		cancel()
		select {
		case <-done:
			return
		default:
		}
		if err == nil {
			d.clock.Advance(DefaultPollInterval)
		}
		if time.Now().After(deadline) {
			d.t.Fatal("operation did not finish in 30 s of real time")
		}
	}
}

func (d *dRig) stop(role leadrole.Role) (leadregistry.Entry, error) {
	d.t.Helper()
	var e leadregistry.Entry
	var err error
	d.drive(func() { e, err = d.ctl.Stop(context.Background(), role) })
	return e, err
}

func (d *dRig) reconcile() (Report, error) {
	d.t.Helper()
	var rep Report
	var err error
	d.drive(func() { rep, err = d.ctl.Reconcile(context.Background()) })
	return rep, err
}

func (d *dRig) get(role leadrole.Role) leadregistry.Entry {
	d.t.Helper()
	e, err := d.reg.Get(role)
	noErr(d.t, err)
	return e
}

func (d *dRig) revision() uint64 {
	d.t.Helper()
	n, err := d.reg.Revision()
	noErr(d.t, err)
	return n
}

// role makes a lead role or, with a feature, a coordinator.
func dRole(t *testing.T, project, feature string) leadrole.Role {
	t.Helper()
	if feature == "" {
		return mkRole(t, project)
	}
	r, err := leadrole.Coordinator(project, feature)
	noErr(t, err)
	return r
}

// define defines the role, run by ataniq, with the row of its project.
func (d *dRig) define(role leadrole.Role) {
	d.t.Helper()
	key := assignment.Key{Home: d.id.Authority, Project: role.Project(), Role: "lead"}
	a := leadregistry.Assignment{
		Head: assignment.Head{BindingID: "bind-" + role.Project(), Generation: 1, Key: key,
			Phase: assignment.PhaseConfirmed, Revision: 1},
		Ledger:       leadregistry.LedgerRef{Digest: hex64("9a8b7c6d"), LedgerID: dLedger, Sequence: 5},
		PublicDigest: hex64("1d2c3b4a"),
	}
	req := profile()
	if role.Kind() == leadrole.KindCoordinator {
		req = coordProfile()
	}
	_, err := d.reg.DefineBound(role, leadregistry.ManagerAtaniq, req, a)
	noErr(d.t, err)
}

// intentOf is the launch intent of the tests for a launch of role at epoch.
func dIntent(role leadrole.Role, epoch uint64) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("%s#%d", role, epoch)))
	return hex.EncodeToString(sum[:16])
}

// bind records the next launch of the role from a record the home would have
// signed, and returns it. Nothing is sent to the launcher.
func (d *dRig) bind(role leadrole.Role) *dLaunch {
	d.t.Helper()
	l := d.seal(role, nil)
	_, err := d.reg.BeginLaunchBound(role, l.line)
	noErr(d.t, err)
	return l
}

// seal makes the record the home would sign for the next launch of the role,
// changed by edit when it is set, and writes nothing.
func (d *dRig) seal(role leadrole.Role, edit func(*launchrec.Record)) *dLaunch {
	d.t.Helper()
	head, err := d.reg.LaunchHead()
	noErr(d.t, err)
	e := d.get(role)
	seq, epoch := head+1, e.Epoch+1
	key := assignment.Key{Home: d.id.Authority, Project: role.Project(), Role: "lead"}
	rec := launchrec.Record{
		Schema: launchrec.Schema, Sequence: seq, PreviousHash: hex64("00112233"), LogID: dLog,
		Ledger: launchrec.LedgerRef{Digest: hex64("9a8b7c6d"), LedgerID: dLedger, Sequence: 5},
		Key:    key,
		Head: assignment.Head{BindingID: "bind-" + role.Project(), Generation: 1, Key: key,
			Phase: assignment.PhaseConfirmed, Revision: 1},
		PublicDigest: hex64("1d2c3b4a"),
		Holder: launchrec.Holder{Authority: d.id.Authority, BindingID: "bind-" + role.Project(),
			Incarnation: d.id.Incarnation, Store: launchrec.DaemonStore},
		Role: role.String(), RoleEpoch: epoch, LaunchIntent: dIntent(role, epoch),
		ProfileDigest: profile().Digest(), BootID: dBoot,
		IssuedBoottimeNS: 1_000_000_000_000 + seq*1_000_000, NotAfterBoottimeNS: 1_000_000_000_000 + seq*1_000_000 + launchrec.StartWindowNS,
		Session:          launchrec.Session{Fence: 7, SessionKeyID: wire.KeyID(dOtherKey().Public().(ed25519.PublicKey)), WitnessRevision: 12},
		WitnessView:      launchrec.WitnessView{FreshReceiptDigest: hex64("0e1f2a3b"), SentBoottimeNS: 999_000_000_000, SentRealtimeNS: 1_795_000_000_000_000_000},
		ActivationDigest: hex64("44556677"), RequestID: dIntent(role, epoch+100), RequestDigest: hex64("f1e2d3c4"),
	}
	if in := e.Intent; in != nil {
		rec.Supersedes = &launchrec.Supersedes{RoleEpoch: in.Epoch, LaunchIntent: in.ID, Outcome: string(in.Outcome)}
	}
	if role.Kind() == leadrole.KindCoordinator {
		lead := d.get(role.Parent())
		rec.Parent = &launchrec.Parent{RoleEpoch: lead.Intent.Epoch, LaunchIntent: lead.Intent.ID}
		rec.ProfileDigest = coordProfile().Digest()
	}
	if edit != nil {
		edit(&rec)
	}
	u, err := launchrec.DeriveUnit(rec)
	noErr(d.t, err)
	rec.Unit = u
	line, err := launchrec.Seal(dHomeKey(), rec)
	noErr(d.t, err)
	return &dLaunch{role: role, rec: rec, line: line, id: rec.LaunchID(), tup: rec.Tuple()}
}

func (d *dRig) openFile() *os.File {
	r, w, err := os.Pipe()
	noErr(d.t, err)
	d.t.Cleanup(func() { r.Close(); w.Close() })
	d.files = append(d.files, r)
	return r
}

// spec builds the valid bound spec of one unit of the launch.
func (d *dRig) spec(l *dLaunch, p unitid.Purpose) leadunit.Spec {
	d.t.Helper()
	name := l.name(p)
	s := leadunit.Spec{
		Unit: name, Epoch: l.tup.Launch.Epoch, Intent: l.tup.Launch.Intent,
		Argv: []string{"/usr/lib/test/holder"}, WorkDir: "/run/test",
		Bound: &leadunit.Bound{Tuple: l.tup, Purpose: p},
		Slice: dSlice, GoFile: dGoDir + name,
	}
	switch p {
	case unitid.Holder:
		s.User, s.Group = "test-h", "test-h"
		s.Stdio = &leadunit.Stdio{Input: d.openFile()}
		if l.tup.Parent != nil {
			project, _, _ := strings.Cut(l.tup.Role, "/")
			lead := unitid.Tuple{Authority: l.tup.Authority, Incarnation: l.tup.Incarnation, Role: project + "/lead", Launch: *l.tup.Parent}
			pn, err := lead.UnitName(unitid.Holder)
			noErr(d.t, err)
			s.Parent = pn
		}
	case unitid.Workload:
		s.User, s.Group = "test-w", "test-w"
		f := d.openFile()
		s.Stdio = &leadunit.Stdio{Input: f, Output: f, Error: f}
		s.Network = &leadunit.Network{Deny: []netip.Prefix{netip.MustParsePrefix("::/0")}, Allow: []netip.Prefix{netip.MustParsePrefix("::1/128")}}
		hn := l.name(unitid.Holder)
		s.Parent = hn
	}
	return s
}

// request writes the requested stage of the unit: the daemon is about to send
// the start.
func (d *dRig) request(l *dLaunch, p unitid.Purpose) {
	d.t.Helper()
	_, err := d.reg.RecordDispatch(l.role, l.id, p, leadregistry.DispatchChange{Stage: leadregistry.StageRequested})
	noErr(d.t, err)
}

// consume is the launcher consuming both names of the launch.
func (d *dRig) consume(l *dLaunch) {
	d.t.Helper()
	d.fl.consume(d.spec(l, unitid.Holder), d.spec(l, unitid.Workload))
}

// Ways a start of a unit ends.
const (
	sendOK        = "ok"
	sendLostReply = "lost-reply"
	sendDropped   = "dropped"
	sendLate      = "late"
)

// send is the launcher sending the start of one consumed unit: it places the
// go-file and starts the unit in the fake, the way the script says.
func (d *dRig) send(l *dLaunch, p unitid.Purpose, how string) {
	d.t.Helper()
	name := l.name(p)
	n := d.fl.name(name)
	if n == nil {
		d.t.Fatalf("send of %s: not consumed", name)
	}
	d.fl.markSent(name)
	noErr(d.t, d.fake.PlaceGoFile(n.spec.GoFile))
	switch how {
	case sendLostReply:
		d.fake.LoseNextStartReply(name)
	case sendDropped:
		d.fake.DropNextStart(name)
	case sendLate:
		d.fake.LateNextStart(name)
	}
	_, err := d.fake.Start(context.Background(), n.spec)
	if how == sendOK {
		noErr(d.t, err)
	}
}

// run takes a launch through request, consume (once) and send for the holder.
func (d *dRig) run(l *dLaunch, how string) {
	d.t.Helper()
	d.request(l, unitid.Holder)
	if d.fl.name(l.name(unitid.Holder)) == nil {
		d.consume(l)
	}
	d.send(l, unitid.Holder, how)
}

// observe is the first observation of a loaded unit: the launcher records it
// and the daemon writes the observed stage.
func (d *dRig) observe(l *dLaunch, p unitid.Purpose) leadunit.State {
	d.t.Helper()
	h, err := d.fl.Launch(l.line)
	noErr(d.t, err)
	st, err := h.Observe(context.Background(), l.name(p))
	noErr(d.t, err)
	_, err = d.reg.RecordDispatch(l.role, l.id, p, leadregistry.DispatchChange{
		Stage: leadregistry.StageObserved, InvocationID: st.InvocationID, ControlGroupPath: st.ControlGroup, ControlGroupID: st.ControlGroupID,
	})
	noErr(d.t, err)
	return st
}

// entry returns the dispatch entry of one unit of the launch.
func (d *dRig) entry(l *dLaunch, p unitid.Purpose) leadregistry.DispatchEntry {
	d.t.Helper()
	all, err := d.reg.Dispatches(l.role)
	noErr(d.t, err)
	for _, e := range all {
		if e.Launch == l.id && e.Purpose == p {
			return e
		}
	}
	d.t.Fatalf("no dispatch entry for %s of launch %v", p, l.id)
	return leadregistry.DispatchEntry{}
}

func (d *dRig) stage(l *dLaunch, p unitid.Purpose) leadregistry.DispatchStage {
	d.t.Helper()
	return d.entry(l, p).Stage
}

// namedBy returns every call, of the launcher and of the manager under it,
// that names the unit or any unit whose name has the prefix.
func (d *dRig) namedBy(match func(string) bool) []string {
	var out []string
	for _, c := range d.fl.calls {
		if match(c.name) {
			out = append(out, "launcher "+c.op+" "+c.name)
		}
	}
	for _, c := range d.fake.Calls() {
		if match(c.Unit) {
			out = append(out, "manager "+string(c.Method)+" "+c.Unit)
		}
	}
	return out
}

func eq(name string) func(string) bool { return func(s string) bool { return s == name } }
