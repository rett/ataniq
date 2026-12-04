package homeclient

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"maps"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"ataniq/internal/assignment"
	"ataniq/internal/assignment/launchrec"
	"ataniq/internal/assignment/wire"
	"ataniq/internal/homegate"
	"ataniq/internal/homegate/frame"
	"ataniq/internal/peercred"
	"ataniq/internal/testsocket"
)

// fakeHome is the home's side of the gate: a launch log of records sealed with
// the home key, and the answers a real home gives for ready, snapshot,
// bind-launch and lookup-launch. It counts what it is asked.
type fakeHome struct {
	t     *testing.T
	clock *fakeClock
	at    assignment.Checkpoint

	mu    sync.Mutex
	log   *launchrec.Log
	calls []string
	// sess is the session number: S1 is sessionID(1) with fence 7.
	sess byte
	// recordSession, when set, is the session the home puts in a record.
	recordSession *launchrec.Session
	// unbound makes the snapshot's witness read not nonce-bound.
	unbound bool
	// sentAge is how old the view's sent time is on the clock; sentAhead puts
	// it that far in the future.
	sentAge, sentAhead uint64
	bootID             string
	activation         homegate.Activation
	// head, when set, is what a snapshot says the launch log's head is.
	head *homegate.LaunchHead
	// rows, when set, are the ledger rows a snapshot carries.
	rows []homegate.SnapshotRow
	// latest, when set, is the latest-launch map a snapshot carries.
	latest map[string]homegate.Raw
	// refuseBind makes bind-launch refuse.
	refuseBind *homegate.Refusal
	// hook runs after bind-launch stored a record and before it replies; n is
	// the number of bind-launch calls for that request id so far.
	hook func(ctx context.Context, n int, line []byte) error
	// before runs when bind-launch arrives, before anything is stored: an
	// error is a request lost before the home kept it.
	before func(ctx context.Context, n int) error
	// mutate changes a member of the record bind-launch signs; the record is
	// then not kept in the log.
	mutate     func(*launchrec.Record)
	failLookup error
	// lookupOverride, when set, is what a range lookup returns.
	lookupOverride [][]byte

	challenges [][32]byte
	nonces     []string
	binds      []homegate.BindLaunchBody
	bindCalls  map[string]int
	// idLookups counts the lookups by request id.
	idLookups map[string]int
}

func newFakeHome(t *testing.T, clock *fakeClock) *fakeHome {
	t.Helper()
	pub := pubOf(tHomeKey)
	hdr, err := launchrec.EncodeHeader(launchrec.Header{Authority: tAuthority, Format: launchrec.Format,
		Incarnation: tLedgerIncarnation, KeyID: wire.KeyID(pub), LedgerID: tLedgerID, LogID: tLogID,
		Schema: launchrec.Schema, Store: tStore})
	if err != nil {
		t.Fatal(err)
	}
	ledger := assignment.Header{Authority: tAuthority, Incarnation: tLedgerIncarnation, KeyID: wire.KeyID(pub),
		LedgerID: tLedgerID, Schema: 1, Store: tStore}
	at := assignment.Checkpoint{Authority: tAuthority, Store: tStore, Incarnation: tLedgerIncarnation,
		LedgerID: tLedgerID, Digest: hex64("9a8b7c6d"), Sequence: 1000}
	log, err := launchrec.Replay(hdr, pub, ledger, at)
	if err != nil {
		t.Fatal(err)
	}
	return &fakeHome{t: t, clock: clock, at: at, log: log, sess: 1, bootID: tBoot,
		activation: homegate.Activation{Present: true, Digest: hex64("44556677")}, bindCalls: map[string]int{}, idLookups: map[string]int{}}
}

func (h *fakeHome) currentSession() WitnessSession {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.sessionLocked()
}

func (h *fakeHome) sessionLocked() WitnessSession {
	return WitnessSession{SessionKeyID: sessionID(h.sess), Fence: 6 + uint64(h.sess)}
}

// restart makes the home hold the next witness session, as a restart does.
func (h *fakeHome) restart() {
	h.mu.Lock()
	h.sess++
	h.mu.Unlock()
}

func (h *fakeHome) note(call string) {
	h.mu.Lock()
	h.calls = append(h.calls, call)
	h.mu.Unlock()
}

// count is how many calls start with prefix.
func (h *fakeHome) count(prefix string) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	n := 0
	for _, c := range h.calls {
		if strings.HasPrefix(c, prefix) {
			n++
		}
	}
	return n
}

// bodies are the bind-launch bodies the home received, in order.
func (h *fakeHome) bodies() []homegate.BindLaunchBody {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]homegate.BindLaunchBody(nil), h.binds...)
}

// lookups is how many times the home was asked for the request id.
func (h *fakeHome) lookups(requestID string) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.idLookups[requestID]
}

// sends is how many times the home received the request id.
func (h *fakeHome) sends(requestID string) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.bindCalls[requestID]
}

// noncesSeen and challengesMade are what snapshots asked for and answered.
func (h *fakeHome) noncesSeen() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]string(nil), h.nonces...)
}

func (h *fakeHome) challengesMade() [][32]byte {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([][32]byte(nil), h.challenges...)
}

func (h *fakeHome) callList() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]string(nil), h.calls...)
}

func (h *fakeHome) headSeq() uint64 {
	h.mu.Lock()
	defer h.mu.Unlock()
	seq, _ := h.log.Head()
	return seq
}

// issue appends a record of the home's own making to the log, as a bind-launch
// that the daemon never recorded would, and returns its line.
func (h *fakeHome) issue(s recSpec) []byte {
	h.t.Helper()
	h.mu.Lock()
	defer h.mu.Unlock()
	line, _ := h.issueLocked(s, nil)
	return line
}

func (h *fakeHome) issueLocked(s recSpec, edit func(*launchrec.Record)) ([]byte, launchrec.Record) {
	h.t.Helper()
	seq, prev := h.log.Head()
	role := s.Role
	if role == "" {
		role = leadRole(s.Key.Project)
	}
	epoch, err := h.log.NextEpoch(s.Key, role)
	if err != nil {
		h.t.Fatal(err)
	}
	s.Seq, s.Prev, s.Epoch = seq+1, prev, epoch
	if s.Issued == 0 {
		s.Issued = h.clock.BoottimeNS()
	}
	if s.Session.Fence == 0 {
		sess := h.sessionLocked()
		s.Session = launchrec.Session{Fence: sess.Fence, SessionKeyID: sess.SessionKeyID, WitnessRevision: 12}
		if h.recordSession != nil {
			s.Session = *h.recordSession
		}
	}
	if edit != nil {
		prior := s.Edit
		s.Edit = func(r *launchrec.Record) {
			if prior != nil {
				prior(r)
			}
			edit(r)
		}
	}
	r := s.build()
	line, err := launchrec.Seal(tHomeKey, r)
	if err != nil {
		h.t.Fatalf("home seal: %v", err)
	}
	return line, r
}

// keep appends a sealed line to the log.
func (h *fakeHome) keep(line []byte) {
	h.t.Helper()
	if err := h.log.Append(line, h.at); err != nil {
		h.t.Fatalf("home append: %v", err)
	}
}

// grow issues one record for each project (a lead each) and returns the lines.
func (h *fakeHome) grow(projects ...string) [][]byte {
	h.t.Helper()
	var lines [][]byte
	for _, p := range projects {
		line := h.issue(recSpec{Key: leadKey(p)})
		h.keepLocked(line)
		lines = append(lines, line)
	}
	return lines
}

func (h *fakeHome) keepLocked(line []byte) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.keep(line)
}

// supersedes names the latest launch of a role as a daemon reports it.
func (h *fakeHome) supersedes(key assignment.Key, role, outcome string) *launchrec.Supersedes {
	h.mu.Lock()
	defer h.mu.Unlock()
	last, ok := h.log.Latest(key, role)
	if !ok {
		h.t.Fatal("no launch of the role")
	}
	return &launchrec.Supersedes{LaunchIntent: last.LaunchIntent, Outcome: outcome, RoleEpoch: last.RoleEpoch}
}

func (h *fakeHome) view(nonceBound bool) homegate.WitnessView {
	now := h.clock.BoottimeNS()
	sent := now - h.sentAge + h.sentAhead
	return homegate.WitnessView{State: "active", FreshReceipt: "receipt", SentBoottimeNS: frame.Counter(sent),
		BootID: h.bootID, NonceBound: nonceBound}
}

func (h *fakeHome) Ready(ctx context.Context, s homegate.Session) (homegate.ReadyBody, error) {
	h.note("ready")
	h.mu.Lock()
	defer h.mu.Unlock()
	sess := h.sessionLocked()
	return homegate.ReadyBody{SessionKeyID: sess.SessionKeyID, Fence: frame.Counter(sess.Fence), Witness: h.view(false)}, nil
}

func (h *fakeHome) Snapshot(ctx context.Context, s homegate.Session, req homegate.SnapshotRequest) (homegate.SnapshotBody, error) {
	h.note("snapshot")
	h.mu.Lock()
	defer h.mu.Unlock()
	h.nonces = append(h.nonces, req.Nonce)
	bound := req.Nonce != "" && !h.unbound
	if bound {
		n, _ := hex.DecodeString(req.Nonce)
		h.challenges = append(h.challenges, s.Challenge(n))
	}
	seq, chainHash := h.log.Head()
	head := homegate.LaunchHead{Sequence: frame.Counter(seq), ChainHash: chainHash}
	if h.head != nil {
		head = *h.head
	}
	return homegate.SnapshotBody{
		Ledger:       homegate.LedgerHead{Sequence: 5, Digest: hex64("9a8b7c6d")},
		Rows:         append([]homegate.SnapshotRow(nil), h.rows...),
		LatestLaunch: maps.Clone(h.latest),
		LaunchLog:    head,
		Witness:      h.view(bound),
		Activation:   h.activation,
	}, nil
}

func (h *fakeHome) LookupLaunch(ctx context.Context, s homegate.Session, req homegate.LookupLaunchRequest) (homegate.LookupLaunchBody, error) {
	h.note("lookup")
	h.mu.Lock()
	defer h.mu.Unlock()
	if req.RequestID != "" {
		h.idLookups[req.RequestID]++
	}
	if h.failLookup != nil {
		return homegate.LookupLaunchBody{}, h.failLookup
	}
	var recs []homegate.Raw
	if req.RequestID != "" {
		if _, line, ok := h.log.Lookup(req.RequestID); ok {
			recs = append(recs, homegate.Raw(bytes.TrimSuffix(line, []byte("\n"))))
		}
	} else {
		lines := h.log.Since(uint64(*req.Since), int(*req.Limit))
		if h.lookupOverride != nil {
			lines = h.lookupOverride
		}
		for _, line := range lines {
			recs = append(recs, homegate.Raw(bytes.TrimSuffix(line, []byte("\n"))))
		}
	}
	seq, chainHash := h.log.Head()
	return homegate.LookupLaunchBody{Records: recs, Head: homegate.LaunchHead{Sequence: frame.Counter(seq), ChainHash: chainHash}}, nil
}

func (h *fakeHome) Watch(ctx context.Context, s homegate.Session, req homegate.WatchRequest) (<-chan homegate.Change, error) {
	return nil, &homegate.Refusal{Code: homegate.CodeMalformed}
}

func (h *fakeHome) BindLaunch(ctx context.Context, s homegate.Session, req homegate.BindLaunchBody) (homegate.Raw, error) {
	h.note("bind:" + req.RequestID)
	sent, err := frame.Marshal(req, frame.MaxFrame)
	if err != nil {
		return nil, err
	}
	digest, err := launchrec.RequestDigest(sent)
	if err != nil {
		return nil, err
	}
	h.mu.Lock()
	h.binds = append(h.binds, req)
	h.bindCalls[req.RequestID]++
	n := h.bindCalls[req.RequestID]
	hook := h.hook
	if before := h.before; before != nil {
		h.mu.Unlock()
		if err := before(ctx, n); err != nil {
			return nil, err
		}
		h.mu.Lock()
	}
	// A known request id with the same digest gets the stored record.
	if rec, line, ok := h.log.Lookup(req.RequestID); ok {
		h.mu.Unlock()
		if rec.RequestDigest != digest {
			return nil, &homegate.Refusal{Code: homegate.CodeRequestConflict}
		}
		if hook != nil {
			if err := hook(ctx, n, line); err != nil {
				return nil, err
			}
		}
		return homegate.Raw(bytes.TrimSuffix(line, []byte("\n"))), nil
	}
	if h.refuseBind != nil {
		r := *h.refuseBind
		h.mu.Unlock()
		return nil, &r
	}
	seq, _ := h.log.Head()
	if uint64(req.RegistryLaunchSeq) != seq {
		h.mu.Unlock()
		return nil, &homegate.Refusal{Code: homegate.CodeRegistryBehind, Retry: true}
	}
	var key assignment.Key
	var head assignment.Head
	var sup *launchrec.Supersedes
	var dec *launchrec.Decision
	var parent *launchrec.Parent
	mustJSON := func(raw []byte, v any) {
		if err := json.Unmarshal(raw, v); err != nil {
			h.t.Errorf("the home cannot read a request member: %v", err)
		}
	}
	mustJSON(req.Key, &key)
	mustJSON(req.Head, &head)
	if string(req.Supersedes) != "null" {
		mustJSON(req.Supersedes, &sup)
	}
	if string(req.Decision) != "null" {
		mustJSON(req.Decision, &dec)
	}
	if len(req.Parent) > 0 && string(req.Parent) != "null" {
		mustJSON(req.Parent, &parent)
	}
	if string(req.Unit) != "null" {
		h.t.Errorf("the bind-launch body's unit is %s, not null", req.Unit)
	}
	latest, has := h.log.Latest(key, req.Role)
	if has != (sup != nil) || (has && (sup.RoleEpoch != latest.RoleEpoch || sup.LaunchIntent != latest.LaunchIntent)) {
		h.mu.Unlock()
		return nil, &homegate.Refusal{Code: homegate.CodePredecessorOpen}
	}
	spec := recSpec{Key: key, Role: req.Role, Parent: parent, Decision: dec, Supersedes: sup, RequestID: req.RequestID, Boot: req.BootID}
	mutate := h.mutate
	line, rec := h.issueLocked(spec, func(r *launchrec.Record) {
		r.Head, r.PublicDigest, r.ProfileDigest, r.RequestDigest = head, req.PublicDigest, req.ProfileDigest, digest
		r.Decision, r.Parent = dec, parent
		if mutate != nil {
			mutate(r)
		}
	})
	_ = rec
	if mutate == nil {
		h.keep(line)
	}
	h.mu.Unlock()
	if hook != nil {
		if err := hook(ctx, n, line); err != nil {
			return nil, err
		}
	}
	return homegate.Raw(bytes.TrimSuffix(line, []byte("\n"))), nil
}

// countConn counts the bytes the server end reads.
type countConn struct {
	net.Conn
	read atomic.Int64
}

func (c *countConn) Read(b []byte) (int, error) {
	n, err := c.Conn.Read(b)
	c.read.Add(int64(n))
	return n, err
}

// homeRig is a real homegate.Server over a socket pair in front of a fakeHome.
type homeRig struct {
	h       *fakeHome
	srv     *homegate.Server
	srvPeer *peercred.Fake
	ctx     context.Context
	mu      sync.Mutex
	conns   []*countConn
}

// attachHome puts a fake home behind the rig's Dial.
func (r *rig) attachHome() *fakeHome {
	r.t.Helper()
	h := newFakeHome(r.t, r.clock)
	hr := &homeRig{h: h, srvPeer: &peercred.Fake{Cred: peercred.Cred{UID: tDaemonUID, Cgroup: tCgroup}}}
	srv, err := homegate.NewServer(homegate.ServerConfig{
		Peers: hr.srvPeer, Cgroup: tCgroup,
		Daemon: homegate.DaemonPin{UID: tDaemonUID, Authority: tAuthority, Incarnation: tIncarnation, Store: "ataniqd",
			PublicKey: pubOf(tDaemonKey)},
		Ledger: r.cfg.Gate.Home.Ledger, LogID: tLogID,
		HomeKey: pubOf(tHomeKey), HomeSigner: homegate.KeySigner(tHomeKey),
		Backend:          h,
		HandshakeTimeout: 2 * time.Second, FrameTimeout: 2 * time.Second, BindTimeout: 2 * time.Second,
		KeepaliveEvery: time.Hour, MaxConns: 16,
	})
	if err != nil {
		r.t.Fatal(err)
	}
	hr.srv = srv
	ctx, cancel := context.WithCancel(context.Background())
	hr.ctx = ctx
	r.t.Cleanup(func() {
		cancel()
		hr.mu.Lock()
		defer hr.mu.Unlock()
		for _, c := range hr.conns {
			c.Close()
		}
	})
	r.home = hr
	r.witness.session = h.currentSession
	r.cfg.Gate.RequestDeadline = 3 * time.Second
	r.cfg.Gate.KeepaliveTimeout = time.Minute
	r.dialFn = func(context.Context) (net.Conn, error) {
		cs, ss, err := testsocket.Pair()
		if err != nil {
			return nil, err
		}
		sc := &countConn{Conn: ss}
		hr.mu.Lock()
		hr.conns = append(hr.conns, sc)
		hr.mu.Unlock()
		go srv.ServeConn(ctx, sc)
		return cs, nil
	}
	return h
}

// received is how many bytes the server ends of all connections read.
func (hr *homeRig) received() int64 {
	hr.mu.Lock()
	defer hr.mu.Unlock()
	var n int64
	for _, c := range hr.conns {
		n += c.read.Load()
	}
	return n
}

// connCount is how many connections were dialed.
func (hr *homeRig) connCount() int {
	hr.mu.Lock()
	defer hr.mu.Unlock()
	return len(hr.conns)
}

// endConns closes every connection from the home's side, as a restart does.
func (hr *homeRig) endConns() {
	hr.mu.Lock()
	defer hr.mu.Unlock()
	for _, c := range hr.conns {
		c.Close()
	}
}
