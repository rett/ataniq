package launcher

import (
	"bytes"
	"context"
	"errors"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"syscall"
	"testing"
	"time"

	"ataniq/internal/activation"
	"ataniq/internal/assignment/launchrec"
	"ataniq/internal/homegate/frame"
	"ataniq/internal/launcher/brokerwire"
	"ataniq/internal/launchhandoff/definition"
	"ataniq/internal/leadunit"
	"ataniq/internal/peercred"
	"ataniq/internal/unitid"
)

// seenCodes holds every code a server of these tests ever answered with, for
// the test that the list of codes is closed.
var (
	seenMu    sync.Mutex
	seenCodes = map[string]bool{}
)

func noteCode(code string) {
	seenMu.Lock()
	seenCodes[code] = true
	seenMu.Unlock()
}

// The files of a test's units. goStore is the disk store of go-files and the
// same change on the fake manager, so the fake's condition and fence model
// match the disk.
type goStore struct {
	*diskGoFiles
	fake *leadunit.Fake
	// failRemove, when it is set and returns an error, fails Remove with it
	// before anything is removed.
	failRemove func(name string) error
}

func (g *goStore) Place(name string) error {
	if err := g.diskGoFiles.Place(name); err != nil {
		return err
	}
	return g.fake.PlaceGoFile(g.diskGoFiles.Path(name))
}

func (g *goStore) Remove(name string) error {
	if g.failRemove != nil {
		if err := g.failRemove(name); err != nil {
			return err
		}
	}
	if err := g.diskGoFiles.Remove(name); err != nil {
		return err
	}
	g.fake.RemoveGoFile(g.diskGoFiles.Path(name))
	return nil
}

// hookUnits is the fake manager with hooks, so that a test sees what the
// launcher has done at the moment a call is made.
type hookUnits struct {
	*leadunit.Fake
	// holder is the rig's fake holder, called before onStart.
	holder    func(leadunit.Spec)
	onStart   func(leadunit.Spec)
	onSignal  func(unit string)
	onInspect func(unit string)
	// tweak changes every State an inspection returns, so that a test can show
	// the launcher a unit that is not the unit of the launch.
	tweak func(*leadunit.State)
	// tweakStart changes the State of a start the manager accepted, so that a
	// test can show the launcher a started unit it cannot bind to the launch
	// (yet).
	tweakStart func(*leadunit.State)
}

func (h *hookUnits) Start(ctx context.Context, spec leadunit.Spec) (leadunit.State, error) {
	if h.holder != nil {
		h.holder(spec)
	}
	if h.onStart != nil {
		h.onStart(spec)
	}
	st, err := h.Fake.Start(ctx, spec)
	if err == nil && h.tweakStart != nil {
		h.tweakStart(&st)
	}
	return st, err
}

func (h *hookUnits) Signal(ctx context.Context, st leadunit.State, sig syscall.Signal) error {
	if h.onSignal != nil {
		h.onSignal(st.Unit)
	}
	return h.Fake.Signal(ctx, st, sig)
}

func (h *hookUnits) Inspect(ctx context.Context, unit string) (leadunit.State, error) {
	if h.onInspect != nil {
		h.onInspect(unit)
	}
	st, err := h.Fake.Inspect(ctx, unit)
	if err == nil && h.tweak != nil {
		h.tweak(&st)
	}
	return st, err
}

// rig is a launcher over a test host, with a fake manager and the seams a test
// replaces.
type rig struct {
	t     *testing.T
	tree  *tree
	clock *fakeClock
	fake  *leadunit.Fake
	fclk  *leadunit.FakeClock
	units *hookUnits
	peers *peercred.Fake
	cfg   Config
	srv   *Server
	seq   uint64

	mu     sync.Mutex
	chowns []chownCall
	ptys   [][2]*os.File
	// peerExe is the file PeerExe opens.
	peerExe string
	// act is the activation reader the server calls, and actSpec the shape of
	// the record it returns: startLead binds its lines to it.
	act     *actReader
	actSpec actSpec
	// failRemove is the go-file store's failRemove (see goStore).
	failRemove func(name string) error
	// ptrace is what Config.PtraceScope returns; "2\n" by default.
	ptrace func() ([]byte, error)
	// vsock is what Config.VsockMode returns; "local\n" by default.
	vsock func() ([]byte, error)
	// portStart is what Config.UnprivPortStart returns; "1024\n" by default,
	// so that no start reads the host's own value under any policy.
	portStart func() ([]byte, error)
	// addrs is what Config.HostAddrs returns, one private address by default
	// (tHostAddr), which the policy denies already; addrReads counts its calls.
	addrs     func() ([]netip.Addr, error)
	addrReads int
	// proof is what Config.NetProof does; nil passes with the observed
	// invocation and control group of the unit. proofs are its calls.
	proof  func(ctx context.Context, unit string, want leadunit.Network) (NetworkProof, error)
	proofs []proofCall
	// journal takes the lines the server writes to its journal.
	journal *journalBuffer
	// holders are the fake holders of the starts, and play what the next one
	// does (nil: it says it is ready and reads the handoff).
	holders []*fakeHolder
	play    *holderPlay
}

type rigOption func(*rig)

// noActivation leaves the reader nil.
func noActivation() rigOption { return func(rg *rig) { rg.cfg.Activation = nil } }

// newRig makes a host, a fake manager and a server over them. The activation
// reader holds the fixture's record of epoch 1, which the default test lines
// bind; the executables of the host are the ones that record names.
func newRig(t *testing.T, opts ...rigOption) *rig {
	t.Helper()
	tr := newTree(t)
	rg := &rig{t: t, tree: tr, clock: newClock()}
	rg.fclk = leadunit.NewFakeClock(time.Unix(1_800_000_000, 0))
	rg.fake = leadunit.NewFake(rg.fclk)
	rg.units = &hookUnits{Fake: rg.fake}
	rg.peers = &peercred.Fake{Cred: peercred.Cred{UID: tDaemonUID, GID: tDaemonGID, PID: 4242, Cgroup: tDaemonCgroup}}
	rg.peerExe = filepath.Join(t.TempDir(), "daemon")
	if err := os.WriteFile(rg.peerExe, []byte("daemon bytes"), 0o755); err != nil {
		t.Fatal(err)
	}
	rg.cfg = *tr.config(rg.clock)
	rg.cfg.Units = rg.units
	rg.cfg.Peers = rg.peers
	rg.act = &actReader{state: makeActivation(t, actSpec{}).state()}
	rg.cfg.Activation = rg.act.read
	rg.cfg.SelfSHA256 = testSelfSHA
	rg.cfg.PeerExe = func(peercred.Peer) (*os.File, error) { return os.Open(rg.peerExe) }
	rg.cfg.Chown = func(f *os.File, uid, gid int) error {
		rg.mu.Lock()
		defer rg.mu.Unlock()
		rg.chowns = append(rg.chowns, chownCall{name: f.Name(), uid: uid, gid: gid})
		return nil
	}
	rg.ptrace = func() ([]byte, error) { return []byte("2\n"), nil }
	rg.cfg.PtraceScope = func() ([]byte, error) {
		rg.mu.Lock()
		f := rg.ptrace
		rg.mu.Unlock()
		return f()
	}
	rg.vsock = func() ([]byte, error) { return []byte("local\n"), nil }
	rg.cfg.VsockMode = func() ([]byte, error) {
		rg.mu.Lock()
		f := rg.vsock
		rg.mu.Unlock()
		return f()
	}
	rg.portStart = func() ([]byte, error) { return []byte("1024\n"), nil }
	rg.cfg.UnprivPortStart = func() ([]byte, error) {
		rg.mu.Lock()
		f := rg.portStart
		rg.mu.Unlock()
		return f()
	}
	rg.addrs = hostAddrs(tHostAddr)
	rg.cfg.HostAddrs = func() ([]netip.Addr, error) {
		rg.mu.Lock()
		rg.addrReads++
		f := rg.addrs
		rg.mu.Unlock()
		return f()
	}
	rg.journal = &journalBuffer{}
	rg.cfg.NetProof = func(ctx context.Context, unit string, want leadunit.Network) (NetworkProof, error) {
		rg.mu.Lock()
		rg.proofs = append(rg.proofs, proofCall{unit, want})
		f := rg.proof
		rg.mu.Unlock()
		if f == nil {
			return rg.observedProof(unit), nil
		}
		return f(ctx, unit, want)
	}
	rg.units.holder = rg.fakeHolderStart
	t.Cleanup(rg.waitHolders)
	rg.cfg.PTY = func() (*os.File, *os.File, error) {
		r, w, err := os.Pipe()
		if err != nil {
			return nil, nil, err
		}
		rg.mu.Lock()
		rg.ptys = append(rg.ptys, [2]*os.File{r, w})
		rg.mu.Unlock()
		return r, w, nil
	}
	for _, o := range opts {
		o(rg)
	}
	rg.start()
	return rg
}

// useActivation installs the fixture record of the spec: the reader returns it
// from now on, and startLead binds its lines to it.
func (rg *rig) useActivation(s actSpec) activation.State {
	rg.t.Helper()
	st := makeActivation(rg.t, s).state()
	rg.act.set(st)
	rg.actSpec = s
	return st
}

// start makes (or remakes, over the same state) the server.
func (rg *rig) start() {
	rg.t.Helper()
	if rg.srv != nil {
		rg.srv.Close()
	}
	cfg := rg.cfg
	gs := &goStore{fake: rg.fake, failRemove: func(name string) error {
		if rg.failRemove != nil {
			return rg.failRemove(name)
		}
		return nil
	}}
	cfg.GoFiles = gs
	srv, err := New(cfg)
	if err != nil {
		rg.t.Fatal(err)
	}
	gs.diskGoFiles = newDiskGoFiles(&srv.cfg)
	srv.cfg.GoFiles = gs
	srv.journal = rg.journal
	rg.srv = srv
	rg.t.Cleanup(func() { srv.Close() })
}

func (rg *rig) next() frame.Counter {
	rg.seq++
	return frame.Counter(rg.seq)
}

// call serves one request over a pipe, as the daemon would send it.
func (rg *rig) call(kind byte, req brokerwire.Request) (*brokerwire.OK, *brokerwire.Refused) {
	rg.t.Helper()
	ok, ref, err := rg.callErr(kind, req)
	if err != nil {
		rg.t.Fatalf("kind %d: %v", kind, err)
	}
	return ok, ref
}

func (rg *rig) callErr(kind byte, req brokerwire.Request) (*brokerwire.OK, *brokerwire.Refused, error) {
	c1, c2 := net.Pipe()
	done := make(chan struct{})
	go func() {
		rg.srv.ServeConn(context.Background(), c2)
		close(done)
	}()
	defer func() {
		c1.Close()
		<-done
	}()
	if err := brokerwire.WriteRequest(c1, kind, req); err != nil {
		return nil, nil, err
	}
	f, err := brokerwire.ReadFrame(c1, 10*time.Second, 10*time.Second)
	if err != nil {
		return nil, nil, err
	}
	ok, ref, err := brokerwire.DecodeReply(f)
	if err != nil {
		return nil, nil, err
	}
	if ref != nil {
		noteCode(ref.Code)
		if ref.Seq != frame.Counter(req.RequestSeq()) {
			return nil, nil, errors.New("the reply's seq is not the request's")
		}
	} else if ok.Seq != frame.Counter(req.RequestSeq()) {
		return nil, nil, errors.New("the reply's seq is not the request's")
	}
	return ok, ref, nil
}

func rigDefinition() []byte {
	digest := "123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef0"
	card := `{"kind":"start","schema":"ataniq.control-card/1","start":{"definition":{"sha256":"` + digest + `"}}}`
	approval, err := definition.Encode(digest, card)
	if err != nil {
		panic(err)
	}
	return approval
}

// rigSecret is the launch secret every start-holder of the rig carries: a
// marker of 32 obvious test bytes, which a test searches every output for.
var rigSecret = brokerwire.HolderSecret(bytes.Repeat([]byte{0x5a}, 32))

func (rg *rig) startHolder(line string) (*brokerwire.OK, *brokerwire.Refused) {
	return rg.call(brokerwire.KindStartHolder, &brokerwire.StartHolderRequest{Seq: rg.next(), Line: line, HolderSecret: rigSecret, Definition: rigDefinition()})
}

func (rg *rig) startWorkload(line string) (*brokerwire.OK, *brokerwire.Refused) {
	return rg.call(brokerwire.KindStartWorkload, &brokerwire.StartRequest{Seq: rg.next(), Line: line})
}

func (rg *rig) retire(line string) (*brokerwire.OK, *brokerwire.Refused) {
	return rg.call(brokerwire.KindRetire, &brokerwire.StartRequest{Seq: rg.next(), Line: line})
}

func (rg *rig) named(kind byte, line, name string) (*brokerwire.OK, *brokerwire.Refused) {
	return rg.call(kind, &brokerwire.NameRequest{Seq: rg.next(), Line: line, Name: name})
}

func (rg *rig) inspect(line, name string) (*brokerwire.OK, *brokerwire.Refused) {
	return rg.named(brokerwire.KindInspect, line, name)
}

func (rg *rig) observe(line, name string) (*brokerwire.OK, *brokerwire.Refused) {
	return rg.named(brokerwire.KindObserve, line, name)
}

func (rg *rig) fence(line, name string) (*brokerwire.OK, *brokerwire.Refused) {
	return rg.named(brokerwire.KindFence, line, name)
}

func (rg *rig) signal(line, name, sig string, st *brokerwire.StateBody) (*brokerwire.OK, *brokerwire.Refused) {
	return rg.call(brokerwire.KindSignal, &brokerwire.SignalRequest{Seq: rg.next(), Line: line, Name: name, Signal: sig,
		InvocationID: st.InvocationID, ControlGroup: st.ControlGroup, ControlGroupID: st.ControlGroupID})
}

func (rg *rig) empty(line, name string, st *brokerwire.StateBody) (*brokerwire.OK, *brokerwire.Refused) {
	return rg.call(brokerwire.KindEmpty, &brokerwire.EmptyRequest{Seq: rg.next(), Line: line, Name: name,
		InvocationID: st.InvocationID, ControlGroup: st.ControlGroup, ControlGroupID: st.ControlGroupID})
}

func (rg *rig) consumed(name string) (*brokerwire.OK, *brokerwire.Refused) {
	return rg.call(brokerwire.KindConsumed, &brokerwire.ConsumedRequest{Seq: rg.next(), Name: name})
}

// mustOK fails the test unless the reply is an answer.
func (rg *rig) mustOK(ok *brokerwire.OK, ref *brokerwire.Refused) *brokerwire.OK {
	rg.t.Helper()
	if ref != nil {
		rg.t.Fatalf("refused: %s: %s", ref.Code, ref.Detail)
	}
	return ok
}

// mustRefuse fails the test unless the reply is a refusal with the code.
func (rg *rig) mustRefuse(ok *brokerwire.OK, ref *brokerwire.Refused, code string) {
	rg.t.Helper()
	if ref == nil {
		rg.t.Fatalf("answered, want refused %s: %+v", code, ok)
	}
	if ref.Code != code {
		rg.t.Fatalf("refused %s (%s), want %s", ref.Code, ref.Detail, code)
	}
}

func (rg *rig) starts() int { return len(rg.fake.CallsOf(leadunit.MethodStart)) }

func (rg *rig) signals() int {
	n := 0
	for _, c := range rg.fake.CallsOf(leadunit.MethodSignal) {
		if !c.Implied {
			n++
		}
	}
	return n
}

// recordKinds returns the kind (and name where it has one) of every record of
// the consumed file, in order.
func (rg *rig) recordKinds() []string {
	rg.t.Helper()
	ls := rg.tree.recordLines()
	var out []string
	for _, l := range ls[1:] {
		r, err := decodeRecord([]byte(l))
		if err != nil {
			rg.t.Fatalf("record line: %v", err)
		}
		k := r.kind()
		switch r := r.(type) {
		case *sendRec:
			k += " " + r.Name
		case *resultRec:
			k += " " + r.Name + " " + r.Outcome
		case *observedRec:
			k += " " + r.Name
		case *fencedRec:
			k += " " + r.Name
		case *goneRec:
			k += " " + r.Name
		case *neverSentRec:
			k += " " + r.Name
		case *bootEndedRec:
			k += " " + r.Name
		case *activationRec:
			k += " " + strconv.FormatUint(uint64(r.Epoch), 10)
		}
		out = append(out, k)
	}
	return out
}

func (rg *rig) records() int { return len(rg.tree.recordLines()) - 1 }

// runtimeFolder returns the launch folder and hook folder paths of a record.
func (rg *rig) folders(r launchrec.Record) (launch, hook string) {
	rg.t.Helper()
	holder, err := r.Tuple().UnitName(unitid.Holder)
	if err != nil {
		rg.t.Fatal(err)
	}
	fl, err := newLaunchFolders(&rg.srv.cfg, &instanceConf{Inst16: tInst16}, &projectConf{}, holder)
	if err != nil {
		rg.t.Fatal(err)
	}
	return fl.launch, fl.hook
}

// started is a lead launch that has been started: its line, record and names.
type started struct {
	line     string
	rec      launchrec.Record
	holder   string
	workload string
	state    *brokerwire.StateBody
}

// startLead starts the lead launch with the epoch and intent, and returns it.
func (rg *rig) startLead(epoch uint64, intent byte) started {
	rg.t.Helper()
	line, rec := testRecord(rg.t, recOpts{epoch: epoch, intent: intent, act: rg.actSpec})
	ok, ref := rg.startHolder(line)
	ok = rg.mustOK(ok, ref)
	w, err := rec.WorkloadName()
	if err != nil {
		rg.t.Fatal(err)
	}
	return started{line: line, rec: rec, holder: rec.Unit.Name, workload: w, state: ok.State}
}

// session is one connection that serves several requests in turn.
type session struct {
	rg   *rig
	conn net.Conn
	done chan struct{}
}

// session opens a connection and keeps it.
func (rg *rig) session() *session {
	rg.t.Helper()
	c1, c2 := net.Pipe()
	done := make(chan struct{})
	go func() {
		rg.srv.ServeConn(context.Background(), c2)
		close(done)
	}()
	s := &session{rg: rg, conn: c1, done: done}
	rg.t.Cleanup(s.close)
	return s
}

func (s *session) close() {
	s.conn.Close()
	<-s.done
}

func (s *session) call(kind byte, req brokerwire.Request) (*brokerwire.OK, *brokerwire.Refused, error) {
	if err := brokerwire.WriteRequest(s.conn, kind, req); err != nil {
		return nil, nil, err
	}
	f, err := brokerwire.ReadFrame(s.conn, 10*time.Second, 10*time.Second)
	if err != nil {
		return nil, nil, err
	}
	ok, ref, err := brokerwire.DecodeReply(f)
	if ref != nil {
		noteCode(ref.Code)
	}
	return ok, ref, err
}

// rawCall sends a frame whose body is as given, and reads the reply, or the
// end of the connection.
func (rg *rig) rawCall(kind byte, body []byte) (*brokerwire.OK, *brokerwire.Refused, error) {
	rg.t.Helper()
	c1, c2 := net.Pipe()
	done := make(chan struct{})
	go func() {
		rg.srv.ServeConn(context.Background(), c2)
		close(done)
	}()
	defer func() {
		c1.Close()
		<-done
	}()
	if err := frame.Write(c1, kind, body, frame.MaxLarge); err != nil {
		return nil, nil, err
	}
	f, err := brokerwire.ReadFrame(c1, 10*time.Second, 10*time.Second)
	if err != nil {
		return nil, nil, err
	}
	ok, ref, err := brokerwire.DecodeReply(f)
	if ref != nil {
		noteCode(ref.Code)
	}
	return ok, ref, err
}

// seed runs f on the consumed record of the rig's state while no server holds
// it, then starts the server again over the same state.
func (rg *rig) seed(f func(c *consumedStore)) {
	rg.t.Helper()
	rg.srv.Close()
	c, err := openConsumed(&rg.cfg)
	if err != nil {
		rg.t.Fatal(err)
	}
	f(c)
	c.Close()
	rg.srv = nil
	rg.start()
}
