package homegate

import (
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"errors"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"ataniq/internal/assignment/wire"
	"ataniq/internal/homegate/frame"
	"ataniq/internal/peercred"
)

const (
	testUID    = 1001
	testCgroup = "/system.slice/ataniqd.service"
	testStore  = "ataniqd"
)

// fakeBackend is the home's side of the protocol for tests: it counts what it
// is asked and answers from memory.
type fakeBackend struct {
	mu      sync.Mutex
	ready   int
	reads   int // every other call
	calls   []string
	bound   map[string]Raw
	gate    chan struct{} // when set, BindLaunch waits for it
	started chan string   // BindLaunch announces its request id here
	changes chan Change
	err     error // returned by Snapshot, Lookup and Bind when set
	readyFn func(ctx context.Context) error
	nonces  []string
}

func newFakeBackend() *fakeBackend {
	return &fakeBackend{bound: map[string]Raw{}, started: make(chan string, 8), changes: make(chan Change, 8)}
}

func (b *fakeBackend) count() (ready, other int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.ready, b.reads
}

func (b *fakeBackend) Ready(ctx context.Context, s Session) (ReadyBody, error) {
	b.mu.Lock()
	b.ready++
	fn := b.readyFn
	b.mu.Unlock()
	if fn != nil {
		if err := fn(ctx); err != nil {
			return ReadyBody{}, err
		}
	}
	return ReadyBody{SessionKeyID: "session-1", Fence: 7, Witness: WitnessView{State: "active", FreshReceipt: "receipt",
		SentBoottimeNS: 1 << 60, BootID: "boot-1"}}, nil
}

func (b *fakeBackend) note(call string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.reads++
	b.calls = append(b.calls, call)
	return b.err
}

func (b *fakeBackend) Snapshot(ctx context.Context, s Session, req SnapshotRequest) (SnapshotBody, error) {
	if err := b.note("snapshot"); err != nil {
		return SnapshotBody{}, err
	}
	b.mu.Lock()
	b.nonces = append(b.nonces, req.Nonce)
	b.mu.Unlock()
	body := SnapshotBody{Ledger: LedgerHead{Sequence: 3, Digest: strings.Repeat("d", 64)},
		LaunchLog: LaunchHead{Sequence: 2, ChainHash: strings.Repeat("c", 64)},
		Witness:   WitnessView{State: "active", NonceBound: req.Nonce != ""}}
	if req.Nonce != "" {
		n, _ := hex.DecodeString(req.Nonce)
		ch := s.Challenge(n)
		body.Witness.FreshReceipt = hex.EncodeToString(ch[:])
	}
	return body, nil
}

func (b *fakeBackend) BindLaunch(ctx context.Context, s Session, req BindLaunchBody) (Raw, error) {
	if err := b.note("bind:" + req.RequestID); err != nil {
		return nil, err
	}
	select {
	case b.started <- req.RequestID:
	default:
	}
	if b.gate != nil {
		select {
		case <-b.gate:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if rec, ok := b.bound[req.RequestID]; ok {
		return rec, nil
	}
	rec := Raw(`{"request_id":"` + req.RequestID + `","n":"` + string(rune('0'+len(b.bound))) + `"}`)
	b.bound[req.RequestID] = rec
	return rec, nil
}

func (b *fakeBackend) LookupLaunch(ctx context.Context, s Session, req LookupLaunchRequest) (LookupLaunchBody, error) {
	if err := b.note("lookup"); err != nil {
		return LookupLaunchBody{}, err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	var recs []Raw
	if rec, ok := b.bound[req.RequestID]; ok {
		recs = append(recs, rec)
	}
	return LookupLaunchBody{Records: recs, Head: LaunchHead{Sequence: Counter(len(b.bound)), ChainHash: strings.Repeat("e", 64)}}, nil
}

func (b *fakeBackend) Watch(ctx context.Context, s Session, req WatchRequest) (<-chan Change, error) {
	if err := b.note("watch"); err != nil {
		return nil, err
	}
	return b.changes, nil
}

// Counter shortens frame.Counter in tests.
type Counter = frame.Counter

type rig struct {
	t         *testing.T
	homeKey   ed25519.PrivateKey
	daemonKey ed25519.PrivateKey
	otherKey  ed25519.PrivateKey
	identity  Identity
	home      HomePin
	peers     *peercred.Fake
	backend   *fakeBackend
	srv       *Server
	cfg       ServerConfig
	ctx       context.Context
}

func newRig(t *testing.T, tune func(*ServerConfig)) *rig {
	t.Helper()
	r := &rig{t: t, homeKey: seedKey(1), daemonKey: seedKey(50), otherKey: seedKey(100), backend: newFakeBackend()}
	r.identity = Identity{Authority: strings.Repeat("a", 64), Incarnation: "incarnation-1", Store: testStore, PublicKey: pubOf(r.daemonKey)}
	ledger := Ledger{Authority: strings.Repeat("b", 64), Store: "home", Incarnation: "ledger-incarnation", LedgerID: strings.Repeat("1", 64)}
	r.home = HomePin{PublicKey: pubOf(r.homeKey), Ledger: ledger, LogID: strings.Repeat("2", 64)}
	r.peers = &peercred.Fake{Cred: peercred.Cred{UID: testUID, Cgroup: testCgroup}}
	r.cfg = ServerConfig{
		Peers:  r.peers,
		Cgroup: testCgroup,
		Daemon: DaemonPin{UID: testUID, Authority: r.identity.Authority, Incarnation: r.identity.Incarnation,
			Store: testStore, PublicKey: r.identity.PublicKey},
		Ledger: ledger, LogID: r.home.LogID,
		HomeKey: pubOf(r.homeKey), HomeSigner: KeySigner(r.homeKey),
		Backend:          r.backend,
		HandshakeTimeout: 2 * time.Second, FrameTimeout: 2 * time.Second,
		KeepaliveEvery: time.Hour,
	}
	if tune != nil {
		tune(&r.cfg)
	}
	var err error
	if r.srv, err = NewServer(r.cfg); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	r.ctx = ctx
	return r
}

func (r *rig) client(tune func(*ClientConfig)) *Client {
	r.t.Helper()
	cfg := ClientConfig{Identity: r.identity, Signer: KeySigner(r.daemonKey), Home: r.home,
		RequestDeadline: 3 * time.Second, KeepaliveTimeout: time.Minute}
	if tune != nil {
		tune(&cfg)
	}
	cl, err := NewClient(cfg)
	if err != nil {
		r.t.Fatal(err)
	}
	return cl
}

// serve starts the server on one end of a pipe and returns the other end and
// the channel that gets ServeConn's result.
func (r *rig) serve() (net.Conn, <-chan error) {
	cs, ss := net.Pipe()
	done := make(chan error, 1)
	go func() { done <- r.srv.ServeConn(r.ctx, ss) }()
	r.t.Cleanup(func() { cs.Close() })
	return cs, done
}

func (r *rig) dial() *Conn {
	r.t.Helper()
	cs, _ := r.serve()
	conn, err := r.client(nil).Handshake(r.ctx, cs)
	if err != nil {
		r.t.Fatalf("handshake: %v", err)
	}
	r.t.Cleanup(func() { conn.Close() })
	return conn
}

// raw is a hand-driven client end.
type raw struct {
	t  *testing.T
	nc net.Conn
}

func (x raw) send(kind byte, v any) error {
	x.nc.SetWriteDeadline(time.Now().Add(2 * time.Second))
	return frame.WriteValue(x.nc, kind, v, frame.MaxLarge)
}

func (x raw) sendBytes(kind byte, body []byte) error {
	x.nc.SetWriteDeadline(time.Now().Add(2 * time.Second))
	return frame.Write(x.nc, kind, body, frame.MaxLarge)
}

func (x raw) recv() (frame.Frame, error) {
	return frame.ReadConn(x.nc, frame.MaxLarge, 2*time.Second, 2*time.Second)
}

// expectClosed fails unless the next read ends the stream without a frame.
func (x raw) expectClosed() {
	x.t.Helper()
	x.nc.SetReadDeadline(time.Now().Add(2 * time.Second))
	n, err := x.nc.Read(make([]byte, 1))
	if n != 0 || !closedLike(err) {
		x.t.Fatalf("expected the home to close without a reply, got %d bytes and %v", n, err)
	}
}

func (r *rig) hello() Hello {
	var n [32]byte
	for i := range n {
		n[i] = byte(i + 3)
	}
	return Hello{ProtoMin: 1, ProtoMax: 1, Authority: r.identity.Authority, Incarnation: r.identity.Incarnation,
		Store: r.identity.Store, KeyID: KeyID(r.identity.PublicKey), ClientNonce: hex.EncodeToString(n[:])}
}

type opened struct {
	hello      Hello
	helloBytes []byte
	hh         HelloHome
	t          Transcript
}

// open sends hello and reads and verifies hello-home.
func (r *rig) open(x raw, h Hello) opened {
	r.t.Helper()
	hb, err := frame.Marshal(h, frame.MaxFrame)
	if err != nil {
		r.t.Fatal(err)
	}
	if err := x.sendBytes(KindHello, hb); err != nil {
		r.t.Fatalf("send hello: %v", err)
	}
	f, err := x.recv()
	if err != nil || f.Kind != KindHelloHome {
		r.t.Fatalf("hello-home: %+v, %v", f, err)
	}
	var hh HelloHome
	if err := frame.Unmarshal(f.Body, &hh, frame.MaxFrame); err != nil {
		r.t.Fatal(err)
	}
	tr, err := transcriptOf(hb, hh.HelloHomeBody)
	if err != nil {
		r.t.Fatal(err)
	}
	if err := wire.VerifyNamespace(pubOf(r.homeKey), NamespaceHome, tr[:], hh.HomeSig); err != nil {
		r.t.Fatalf("hello-home signature: %v", err)
	}
	return opened{hello: h, helloBytes: hb, hh: hh, t: tr}
}

// proof signs the transcript with key in the client namespace.
func proofFor(key ed25519.PrivateKey, t Transcript) HelloProof {
	sig, _ := wire.SignNamespace(key, NamespaceClient, t[:])
	return HelloProof{ClientSig: sig}
}

// ready sends the honest proof and reads and verifies ready.
func (r *rig) finish(x raw, o opened) (Ready, Transcript) {
	r.t.Helper()
	if err := x.send(KindHelloProof, proofFor(r.daemonKey, o.t)); err != nil {
		r.t.Fatalf("send proof: %v", err)
	}
	f, err := x.recv()
	if err != nil || f.Kind != KindReady {
		r.t.Fatalf("ready: %+v, %v", f, err)
	}
	var rd Ready
	if err := frame.Unmarshal(f.Body, &rd, frame.MaxFrame); err != nil {
		r.t.Fatal(err)
	}
	msg, _ := readyMessage(o.t, rd.ReadyBody)
	if err := wire.VerifyNamespace(pubOf(r.homeKey), NamespaceHome, msg, rd.HomeSig); err != nil {
		r.t.Fatalf("ready signature: %v", err)
	}
	return rd, o.t
}

func (r *rig) rawReady() (raw, Transcript, <-chan error) {
	r.t.Helper()
	cs, done := r.serve()
	x := raw{r.t, cs}
	o := r.open(x, r.hello())
	_, tr := r.finish(x, o)
	return x, tr, done
}

// recvRefused reads one frame and verifies it as a signed refusal.
func (r *rig) recvRefused(x raw, t Transcript) Refused {
	r.t.Helper()
	f, err := x.recv()
	if err != nil || f.Kind != KindRefused {
		r.t.Fatalf("expected a refusal, got %+v, %v", f, err)
	}
	var ref Refused
	if err := frame.Unmarshal(f.Body, &ref, frame.MaxFrame); err != nil {
		r.t.Fatal(err)
	}
	if err := verifyReply(pubOf(r.homeKey), t, ref.Seq, ref.RefusedBody, frame.MaxFrame, ref.HomeSig); err != nil {
		r.t.Fatalf("refusal signature: %v", err)
	}
	return ref
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for i := 0; i < 400; i++ {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func wantErr(t *testing.T, ch <-chan error, target error) {
	t.Helper()
	select {
	case err := <-ch:
		if !errors.Is(err, target) {
			t.Fatalf("ServeConn returned %v, want %v", err, target)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("ServeConn did not return")
	}
}
