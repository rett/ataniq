package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"slices"
	"sync"
	"testing"
	"time"

	"ataniq/internal/activation"
	"ataniq/internal/assignment/launchrec"
	cp "ataniq/internal/checkpoint"
	"ataniq/internal/enrollment"
	"ataniq/internal/homegate"
	"ataniq/internal/homegate/frame"
	"ataniq/internal/peercred"
)

// A test that leaves the activation reader at its default fails: no test may
// read the host's record.
func init() {
	loadActivation = func() activation.State {
		panic("a test left the activation reader at its default: set it in the rig")
	}
}

// peerReader answers the pinned daemon's credentials, or the ones a test set
// for one connection.
type peerReader struct {
	mu  sync.Mutex
	def peercred.Cred
	by  map[net.Conn]peercred.Cred
}

func (p *peerReader) Read(c net.Conn) (peercred.Peer, error) {
	p.mu.Lock()
	cred, ok := p.by[c]
	if !ok {
		cred = p.def
	}
	p.mu.Unlock()
	return (&peercred.Fake{Cred: cred}).Read(c)
}

func (p *peerReader) set(c net.Conn, cred peercred.Cred) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.by[c] = cred
}

// gating is the serving part of the rig.
type gating struct {
	actMu     sync.Mutex
	act       activation.State
	ticks     chan time.Time
	peers     *peerReader
	gateReady chan *pipeListener
	gatePath  string
}

func newGating() gating {
	return gating{act: activation.State{Status: activation.Off, Reason: &activation.Error{Reason: activation.ReasonAbsent, Detail: "missing"}},
		ticks: make(chan time.Time), gateReady: make(chan *pipeListener, 1),
		peers: &peerReader{def: peercred.Cred{UID: testDaemonUID, Cgroup: testCgroup}, by: map[net.Conn]peercred.Cred{}}}
}

func (r *homeRig) setState(st activation.State) {
	r.actMu.Lock()
	defer r.actMu.Unlock()
	r.act = st
}

func (r *homeRig) readActivation() activation.State {
	r.actMu.Lock()
	defer r.actMu.Unlock()
	return r.act
}

// serving puts the rig's serving seams into e.
func (r *homeRig) serving(e *managedEnv) {
	e.activation = r.readActivation
	e.ticks = func(time.Duration) (<-chan time.Time, func()) { return r.ticks, func() {} }
	e.peers = r.peers
	e.listenGate = func(path string) (homegate.Listener, error) {
		r.mu.Lock()
		started := slices.Contains(r.calls, "store-start")
		r.mu.Unlock()
		if !started {
			r.t.Error("the gate listens before the store started")
		}
		r.record("gate-listen")
		r.actMu.Lock()
		r.gatePath = path
		r.actMu.Unlock()
		l := &pipeListener{incoming: make(chan net.Conn), closed: make(chan struct{})}
		r.gateReady <- l
		return l, nil
	}
	serveGate := e.serveGate
	e.serveGate = func(ctx context.Context, srv *homegate.Server, l homegate.Listener) error {
		err := serveGate(ctx, srv, l)
		r.record("gate-closed")
		return err
	}
}

// fill is a made-up hex value of n digits.
func fill(seed string, n int) string {
	sum := sha256.Sum256([]byte(seed))
	s := hex.EncodeToString(sum[:])
	for len(s) < n {
		s += s
	}
	return s[:n]
}

// activationRecord is a valid record naming the rig's daemon, home and
// witness, at the epoch, with the projects in scope.
func (r *homeRig) activationRecord(epoch uint64, projects ...string) activation.Record {
	h, b := r.b.Header, r.b
	rec := activation.Record{
		Format: activation.Format, Schema: activation.Schema, ActivationEpoch: epoch,
		Instance: activation.Instance{Authority: r.authority, Incarnation: testIncarnation},
		Home:     activation.Home{KeyID: h.KeyID, LedgerID: h.LedgerID, Store: h.Store, Incarnation: h.Incarnation},
		Witness: activation.Witness{Slot: activation.Slot{Witness: b.Slot.Witness, Authority: b.Slot.Authority, Store: b.Slot.Store},
			SlotEpoch: b.Epoch, PublicKeySHA256: activation.WitnessKeySHA256(b.WitnessPin)},
		Phase: 1,
		Builds: activation.Builds{Release: "0.1.0-test", Ataniqd: fill("ataniqd", 64), Holder: fill("holder", 64),
			Launcher: fill("launcher", 64), Probe: fill("probe", 64), Hook: fill("hook", 64), Home: fill("home", 64)},
		ProfileDigests: []string{fill("profile", 64)},
		ReportDigest:   fill("report", 64),
		Providers:      []activation.Provider{{Pack: "pack-a", Build: "build-1"}},
		SignedAt:       "2026-12-01T10:00:00Z",
	}
	for _, p := range projects {
		rec.Scope = append(rec.Scope, activation.Scope{Home: r.authority, Project: p})
	}
	return rec
}

// validState is the valid state of a record as the reader hands it over. The
// digest is of a stand-in of the record's fields, as the backend's own tests
// make it, so the rig works in both build profiles.
func (r *homeRig) validState(rec activation.Record) activation.State {
	r.t.Helper()
	file, err := json.Marshal(rec)
	must(r.t, err)
	return activation.State{Status: activation.Valid,
		Verified: &activation.Verified{Record: rec, Digest: activation.Digest(file), KeyID: "SHA256:" + fill("signer", 43)}}
}

// served is a running serve --managed.
type served struct {
	r      *homeRig
	cancel context.CancelFunc
	done   chan struct{}
	code   int
	out    bytes.Buffer
	diag   bytes.Buffer
	gate   *pipeListener
}

// startServe starts serve --managed and waits for its gate listener.
func (r *homeRig) startServe() *served {
	r.t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	e := r.env()
	e.ctx = ctx
	s := &served{r: r, cancel: cancel, done: make(chan struct{})}
	go func() {
		defer close(s.done)
		s.code = runEnv(e, []string{"serve", "--managed", "--config", r.path}, &s.out, &s.diag, 1000)
	}()
	r.t.Cleanup(func() { cancel(); <-s.done })
	select {
	case s.gate = <-r.gateReady:
	case <-s.done:
		r.t.Fatalf("serve --managed ended: exit %d, stdout %q, stderr %q", s.code, s.out.String(), s.diag.String())
	case <-time.After(60 * time.Second):
		r.t.Fatal("serve --managed opened no gate")
	}
	return s
}

// wait waits for the command to end and returns its exit code and output.
func (s *served) wait() (int, string, string) {
	s.r.t.Helper()
	select {
	case <-s.done:
	case <-time.After(60 * time.Second):
		s.r.t.Fatal("serve --managed did not end")
	}
	return s.code, s.out.String(), s.diag.String()
}

// stop ends the command as SIGTERM does.
func (s *served) stop() (int, string, string) {
	s.r.t.Helper()
	s.cancel()
	return s.wait()
}

// dial makes a gate connection whose peer has the credentials.
func (s *served) dial(cred peercred.Cred) net.Conn {
	s.r.t.Helper()
	a, b := net.Pipe()
	s.r.peers.set(b, cred)
	select {
	case s.gate.incoming <- b:
	case <-s.gate.closed:
		s.r.t.Fatal("the gate is closed")
	case <-time.After(30 * time.Second):
		s.r.t.Fatal("the gate accepts nothing")
	}
	s.r.t.Cleanup(func() { a.Close() })
	return a
}

// store is the store the command serves.
func (s *served) store() *enrollment.Store { return s.r.lastStore() }

// daemon connects as the pinned daemon and runs the handshake.
func (s *served) daemon() *homegate.Conn {
	s.r.t.Helper()
	r := s.r
	head, err := s.store().LaunchHead()
	must(r.t, err)
	h := r.b.Header
	cl, err := homegate.NewClient(homegate.ClientConfig{
		Identity: homegate.Identity{Authority: r.authority, Incarnation: testIncarnation, Store: "ataniqd",
			PublicKey: r.daemon.Public().(ed25519.PublicKey)},
		Signer: homegate.KeySigner(r.daemon),
		Home: homegate.HomePin{PublicKey: r.p.home.key.Public().(ed25519.PublicKey), LogID: head.LogID,
			Ledger: homegate.Ledger{Authority: h.Authority, Store: h.Store, Incarnation: h.Incarnation, LedgerID: h.LedgerID}},
	})
	must(r.t, err)
	conn, err := cl.Handshake(r.t.Context(), s.dial(r.peers.def))
	must(r.t, err)
	r.t.Cleanup(func() { conn.Close() })
	return conn
}

func rawOf(t *testing.T, v any) homegate.Raw {
	t.Helper()
	b, err := frame.Marshal(v, frame.MaxFrame)
	must(t, err)
	return b
}

// bindBody is a bind-launch body for the lead of a project, built as the
// home client builds it: unit and supersedes null, no parent, the registry
// at the log's head.
func (s *served) bindBody(id, project string) homegate.BindLaunchBody {
	t := s.r.t
	t.Helper()
	ledger, err := s.store().Ledger()
	must(t, err)
	row, ok := ledger.Row(s.r.projectKey(project))
	if !ok {
		t.Fatalf("no row for %s", project)
	}
	head, err := s.store().LaunchHead()
	must(t, err)
	return homegate.BindLaunchBody{
		RequestID: id, Key: rawOf(t, row.Head.Key), Head: rawOf(t, row.Head), PublicDigest: row.PublicDigest,
		Role: project + "/lead",
		Decision: rawOf(t, launchrec.Decision{CardID: "cc-20261201-0001", CardSHA256: fill("card", 64),
			DecidedAt: "2026-12-01T10:45:01Z", Kind: launchrec.DecisionKindSeatStart}),
		Unit: homegate.Raw("null"), ProfileDigest: fill("profile", 64), BootID: testBoot,
		Supersedes: homegate.Raw("null"), RegistryLaunchSeq: frame.Counter(head.Sequence),
	}
}

// logState is what "no record" is checked on: the store's launch head and
// launches.head in the binding directory.
type logState struct {
	store, file cp.LaunchHead
}

func (s *served) logState() logState {
	s.r.t.Helper()
	h, err := s.store().LaunchHead()
	must(s.r.t, err)
	f, _, err := enrollment.ReadLaunchHead(s.r.bindingDir)
	must(s.r.t, err)
	return logState{h, f}
}

// refusedBind binds, expects the code and checks that nothing was written.
func (s *served) refusedBind(conn *homegate.Conn, b homegate.BindLaunchBody, code string) *homegate.Refusal {
	t := s.r.t
	t.Helper()
	before := s.logState()
	_, err := conn.BindLaunch(t.Context(), b)
	var ref *homegate.Refusal
	if !errors.As(err, &ref) || ref.Code != code {
		t.Fatalf("bind-launch: %v, want a %s refusal", err, code)
	}
	if after := s.logState(); after != before {
		t.Fatalf("a refused bind wrote a record: %+v, was %+v", after, before)
	}
	return ref
}

func reqID(n int) string { return string(bytes.Repeat([]byte{"0123456789abcdef"[n%16]}, 32)) }
