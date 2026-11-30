package homegate

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"time"

	"ataniq/internal/assignment/wire"
	"ataniq/internal/homegate/frame"
	"ataniq/internal/peercred"
)

// DaemonPin is the enrolled daemon, as the home's daemon.pin holds it. The
// authority must be derived from the public key by the one that enrolled it
// (docs/federation.md); the server compares what a hello says with these
// values and verifies the proof against the key.
type DaemonPin struct {
	UID         uint32
	Authority   string
	Incarnation string
	Store       string
	PublicKey   ed25519.PublicKey
}

// ServerConfig configures a [Server]. The zero timeouts take the defaults of
// section 2.7.
type ServerConfig struct {
	// Peers reads the peer credentials of a connection before any byte of it.
	Peers peercred.Reader
	// Cgroup is the control group of the daemon's unit that a peer must be in.
	Cgroup string
	// Daemon is the enrolled daemon.
	Daemon DaemonPin
	// Ledger and LogID are what the home announces in hello-home.
	Ledger Ledger
	LogID  string
	// HomeKey is the home's public key and HomeSigner makes its signatures.
	HomeKey    ed25519.PublicKey
	HomeSigner Signer
	// Backend serves the requests.
	Backend Backend
	// Rand is the source of the server nonce; crypto/rand when nil.
	Rand io.Reader

	// HandshakeTimeout bounds accept to a verified proof (2 s). FrameTimeout
	// bounds a started frame (2 s). BindTimeout bounds bind-launch (5 s) and
	// ReadyTimeout the witness read of the handshake (5 s). KeepaliveEvery is
	// the push interval of an open watch (15 s). IdleTimeout, when set, closes
	// a connection that sends no request for that long without a watch open; it
	// is off by default.
	HandshakeTimeout time.Duration
	FrameTimeout     time.Duration
	BindTimeout      time.Duration
	ReadyTimeout     time.Duration
	KeepaliveEvery   time.Duration
	IdleTimeout      time.Duration
	// MaxConns is how many gate connections the daemon's user may hold (2).
	MaxConns int
}

// Server serves gate connections.
type Server struct {
	cfg       ServerConfig
	homeKeyID string
	daemonKey string

	mu      sync.Mutex
	conns   map[*serverConn]struct{}
	nextID  uint64
	authSeq uint64
}

// NewServer checks the configuration, including that the signer makes
// signatures that verify under HomeKey, and returns a server.
func NewServer(cfg ServerConfig) (*Server, error) {
	if cfg.Peers == nil || cfg.Backend == nil || cfg.HomeSigner == nil {
		return nil, errors.New("homegate: a server needs a peer reader, a backend and a signer")
	}
	if !validToken(cfg.Cgroup) || !validToken(cfg.LogID) ||
		!validToken(cfg.Ledger.Authority) || !validToken(cfg.Ledger.Store) ||
		!validToken(cfg.Ledger.Incarnation) || !validToken(cfg.Ledger.LedgerID) ||
		!validToken(cfg.Daemon.Authority) || !validToken(cfg.Daemon.Incarnation) || !validToken(cfg.Daemon.Store) {
		return nil, errors.New("homegate: a pin or the control group is empty or not a token")
	}
	if len(cfg.Daemon.PublicKey) != ed25519.PublicKeySize || len(cfg.HomeKey) != ed25519.PublicKeySize {
		return nil, errors.New("homegate: a pinned key is not an Ed25519 public key")
	}
	if err := checkSigner(cfg.HomeSigner, cfg.HomeKey, NamespaceHome); err != nil {
		return nil, err
	}
	def := func(d *time.Duration, v time.Duration) {
		if *d == 0 {
			*d = v
		}
	}
	def(&cfg.HandshakeTimeout, DefaultHandshakeTimeout)
	def(&cfg.FrameTimeout, DefaultFrameTimeout)
	def(&cfg.BindTimeout, DefaultBindTimeout)
	def(&cfg.ReadyTimeout, DefaultReadyTimeout)
	def(&cfg.KeepaliveEvery, DefaultKeepaliveEvery)
	if cfg.MaxConns == 0 {
		cfg.MaxConns = MaxGateConnections
	}
	if cfg.Rand == nil {
		cfg.Rand = rand.Reader
	}
	return &Server{
		cfg:       cfg,
		homeKeyID: KeyID(cfg.HomeKey),
		daemonKey: KeyID(cfg.Daemon.PublicKey),
		conns:     make(map[*serverConn]struct{}),
	}, nil
}

// Serve accepts connections from l until it fails or ctx ends, serving each
// in its own goroutine. It closes l when ctx ends and waits for the
// connections to finish.
func (s *Server) Serve(ctx context.Context, l Listener) error {
	var wg sync.WaitGroup
	defer wg.Wait()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		<-ctx.Done()
		l.Close()
	}()
	for {
		c, err := l.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return err
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			s.ServeConn(ctx, c)
		}()
	}
}

// serverConn is one gate connection after it passed the peer check.
type serverConn struct {
	s      *Server
	c      net.Conn
	id     uint64
	uid    uint32
	ctx    context.Context
	cancel context.CancelFunc

	t Transcript

	wmu      sync.Mutex
	silenced bool // no further frame is written
	authSeq  uint64
	wg       sync.WaitGroup
}

const writeTimeout = 5 * time.Second

// ServeConn serves one connection and closes it. It returns why the
// connection ended; a peer or handshake refusal matches [ErrUnauthenticated].
func (s *Server) ServeConn(ctx context.Context, c net.Conn) error {
	defer c.Close()
	// The connection ends with the context: a blocked read or write fails.
	defer context.AfterFunc(ctx, func() { c.Close() })()
	// Step 0: the credentials, before any byte is read.
	peer, err := s.cfg.Peers.Read(c)
	if err != nil {
		return fmt.Errorf("%w: peer credentials: %v", ErrUnauthenticated, err)
	}
	uid := peer.UID()
	var group string
	var groupErr error
	if uid == s.cfg.Daemon.UID {
		group, groupErr = peer.Cgroup()
	}
	peer.Close()
	if uid != s.cfg.Daemon.UID {
		return fmt.Errorf("%w: peer user id", ErrUnauthenticated)
	}
	if groupErr != nil || group != s.cfg.Cgroup {
		return fmt.Errorf("%w: peer control group", ErrUnauthenticated)
	}
	sc := s.admit(ctx, c, uid)
	if sc == nil {
		return fmt.Errorf("%w: too many gate connections", ErrUnauthenticated)
	}
	defer sc.close()
	return sc.run()
}

func (s *Server) admit(ctx context.Context, c net.Conn, uid uint32) *serverConn {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.conns) >= s.cfg.MaxConns {
		return nil
	}
	s.nextID++
	sc := &serverConn{s: s, c: c, id: s.nextID, uid: uid}
	sc.ctx, sc.cancel = context.WithCancel(ctx)
	s.conns[sc] = struct{}{}
	return sc
}

func (sc *serverConn) close() {
	sc.cancel()
	sc.c.Close()
	sc.wg.Wait()
	sc.s.mu.Lock()
	delete(sc.s.conns, sc)
	sc.s.mu.Unlock()
}

func (sc *serverConn) session() Session { return Session{ID: sc.id, T: sc.t, UID: sc.uid} }

// write sends one frame unless the connection was silenced.
func (sc *serverConn) write(kind byte, v any, max int) error {
	sc.wmu.Lock()
	defer sc.wmu.Unlock()
	if sc.silenced {
		return ErrSuperseded
	}
	sc.c.SetWriteDeadline(time.Now().Add(writeTimeout))
	return frame.WriteValue(sc.c, kind, v, max)
}

// reply signs body with the reply namespace over T ‖ seq ‖ body and writes the
// message wrap builds from the signature.
func (sc *serverConn) reply(kind byte, seq frame.Counter, body any, max int, wrap func(sig string) any) error {
	msg, err := replyMessage(sc.t, seq, body, max)
	if err != nil {
		return err
	}
	sig, err := sc.s.cfg.HomeSigner.Sign(NamespaceReply, msg)
	if err != nil {
		return err
	}
	return sc.write(kind, wrap(sig), max)
}

// refuse writes a signed refusal.
func (sc *serverConn) refuse(seq frame.Counter, r *Refusal) error {
	body := RefusedBody{Seq: seq, Code: r.Code, Detail: boundedDetail(r.Detail), Retry: r.Retry,
		RetryAfterMS: frame.Counter(r.RetryAfter / time.Millisecond)}
	return sc.reply(KindRefused, seq, body, frame.MaxFrame, func(sig string) any { return Refused{body, sig} })
}

func boundedDetail(s string) string {
	if len(s) > MaxDetail {
		s = strings.ToValidUTF8(s[:MaxDetail], "")
	}
	return s
}

// supersede ends the connection for a newer one: it writes one signed refusal
// that carries no request's sequence number, and nothing after it, so the
// request in flight gets no reply.
func (sc *serverConn) supersede() {
	sc.wmu.Lock()
	if !sc.silenced {
		body := RefusedBody{Code: CodeSuperseded, Detail: "a newer gate connection replaced this one", Retry: true}
		if msg, err := replyMessage(sc.t, 0, body, frame.MaxFrame); err == nil {
			if sig, err := sc.s.cfg.HomeSigner.Sign(NamespaceReply, msg); err == nil {
				sc.c.SetWriteDeadline(time.Now().Add(time.Second))
				frame.WriteValue(sc.c, KindRefused, Refused{body, sig}, frame.MaxFrame)
			}
		}
		sc.silenced = true
	}
	sc.wmu.Unlock()
	sc.cancel()
	sc.c.Close()
}

func (sc *serverConn) run() error {
	cfg := &sc.s.cfg
	deadline := time.Now().Add(cfg.HandshakeTimeout)
	readHandshake := func() (frame.Frame, error) {
		left := time.Until(deadline)
		if left <= 0 {
			return frame.Frame{}, errHandshakeTimeout
		}
		return frame.ReadConn(sc.c, frame.MaxFrame, left, min(left, cfg.FrameTimeout))
	}
	unauth := func(format string, args ...any) error {
		return fmt.Errorf("%w: %s", ErrUnauthenticated, fmt.Sprintf(format, args...))
	}

	// Step 1: hello.
	f, err := readHandshake()
	if err != nil || f.Kind != KindHello {
		return unauth("no hello")
	}
	var hello Hello
	if err := frame.Unmarshal(f.Body, &hello, frame.MaxFrame); err != nil {
		return unauth("hello: %v", err)
	}
	if err := hello.check(); err != nil {
		return unauth("hello: %v", err)
	}
	pin := cfg.Daemon
	if hello.Authority != pin.Authority || hello.Incarnation != pin.Incarnation ||
		hello.Store != pin.Store || hello.KeyID != sc.s.daemonKey {
		return unauth("hello does not match the enrolled daemon")
	}
	if hello.ProtoMin > Protocol || hello.ProtoMax < Protocol {
		// The peer matched the pinned identity, so it may learn the code. The
		// refusal is unsigned because there is no transcript yet.
		sc.c.SetWriteDeadline(deadline)
		frame.WriteValue(sc.c, KindRefused, Refused{RefusedBody: RefusedBody{Code: CodeProtoVersion,
			Detail: "this home speaks protocol 1"}}, frame.MaxFrame)
		return unauth("no common protocol version")
	}

	// Step 2: hello-home.
	var nonce [32]byte
	if _, err := io.ReadFull(cfg.Rand, nonce[:]); err != nil {
		return fmt.Errorf("homegate: server nonce: %w", err)
	}
	home := HelloHomeBody{Proto: Protocol, Ledger: cfg.Ledger, LogID: cfg.LogID,
		HomeKeyID: sc.s.homeKeyID, ServerNonce: hex.EncodeToString(nonce[:])}
	if sc.t, err = transcriptOf(f.Body, home); err != nil {
		return err
	}
	sig, err := cfg.HomeSigner.Sign(NamespaceHome, sc.t[:])
	if err != nil {
		return fmt.Errorf("homegate: signing hello-home: %w", err)
	}
	sc.c.SetWriteDeadline(deadline)
	if err := frame.WriteValue(sc.c, KindHelloHome, HelloHome{home, sig}, frame.MaxFrame); err != nil {
		return err
	}

	// Step 3: the proof. Nothing reaches the backend before it verifies.
	f, err = readHandshake()
	if err != nil || f.Kind != KindHelloProof {
		return unauth("no proof")
	}
	var proof HelloProof
	if err := frame.Unmarshal(f.Body, &proof, frame.MaxFrame); err != nil {
		return unauth("proof: %v", err)
	}
	if err := wire.VerifyNamespace(pin.PublicKey, NamespaceClient, sc.t[:], proof.ClientSig); err != nil {
		return unauth("proof does not verify")
	}
	sc.c.SetDeadline(time.Time{})

	// Step 4: ready, after the witness read.
	rctx, cancel := context.WithTimeout(sc.ctx, cfg.ReadyTimeout)
	rb, err := cfg.Backend.Ready(rctx, sc.session())
	cancel()
	if err != nil {
		sc.refuse(0, sc.refusalOf(err, rctx))
		return fmt.Errorf("homegate: ready: %w", err)
	}
	msg, err := readyMessage(sc.t, rb)
	if err != nil {
		return err
	}
	rsig, err := cfg.HomeSigner.Sign(NamespaceHome, msg)
	if err != nil {
		return fmt.Errorf("homegate: signing ready: %w", err)
	}
	if err := sc.write(KindReady, Ready{rb, rsig}, frame.MaxFrame); err != nil {
		return err
	}
	sc.s.supersedeOlder(sc)
	return sc.serve()
}

var errHandshakeTimeout = errors.New("homegate: handshake timed out")

// supersedeOlder makes sc the newest authenticated connection and ends every
// older one.
func (s *Server) supersedeOlder(sc *serverConn) {
	s.mu.Lock()
	s.authSeq++
	sc.authSeq = s.authSeq
	var older []*serverConn
	for other := range s.conns {
		if other != sc && other.authSeq != 0 && other.authSeq < sc.authSeq {
			older = append(older, other)
		}
	}
	s.mu.Unlock()
	for _, o := range older {
		o.supersede()
	}
}

// refusalOf maps a backend error to the refusal to send.
func (sc *serverConn) refusalOf(err error, ctx context.Context) *Refusal {
	var r *Refusal
	switch {
	case errors.As(err, &r):
		return r
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return refuse(CodeBusy, "the home did not answer in time", true, 250*time.Millisecond)
	default:
		return refuse(CodeHomeClosed, "the home cannot serve this request", true, 0)
	}
}

func (sc *serverConn) serve() error {
	cfg := &sc.s.cfg
	var last frame.Counter
	watching := false
	for {
		idle := cfg.IdleTimeout
		if watching {
			idle = 0
		}
		f, err := frame.ReadConn(sc.c, frame.MaxFrame, idle, cfg.FrameTimeout)
		if err != nil {
			switch {
			case errors.Is(err, frame.ErrTooLarge):
				sc.refuse(0, refuse(CodeTooLarge, "frame over the limit", false, 0))
			case errors.Is(err, frame.ErrMalformed), errors.Is(err, frame.ErrVersion):
				sc.refuse(0, refuse(CodeMalformed, "frame refused by the decoder", false, 0))
			}
			return err
		}
		seq, err := sc.request(f, &last, &watching)
		if err != nil {
			var r *Refusal
			if errors.As(err, &r) {
				sc.refuse(seq, r)
			}
			return err
		}
	}
}

// request serves one request frame. A returned error ends the connection;
// when it is a *Refusal it is sent first, under seq.
func (sc *serverConn) request(f frame.Frame, last *frame.Counter, watching *bool) (frame.Counter, error) {
	cfg := &sc.s.cfg
	bad := func(detail string) (frame.Counter, error) {
		return 0, refuse(CodeMalformed, detail, false, 0)
	}
	// check the strictness and the sequence number of a decoded request.
	advance := func(seq frame.Counter) error {
		if seq <= *last {
			return refuse(CodeMalformed, "request sequence numbers must rise", false, 0)
		}
		*last = seq
		return nil
	}
	switch f.Kind {
	case KindPing:
		var req Ping
		if err := frame.Unmarshal(f.Body, &req, frame.MaxFrame); err != nil {
			return bad("ping")
		}
		if err := advance(req.Seq); err != nil {
			return req.Seq, err
		}
		return req.Seq, sc.write(KindPong, Pong{req.Seq}, frame.MaxFrame)

	case KindSnapshot:
		var req SnapshotRequest
		if err := frame.Unmarshal(f.Body, &req, frame.MaxFrame); err != nil || !validKeys(req.Keys) ||
			(req.Nonce != "" && !validNonce(req.Nonce)) {
			return bad("snapshot")
		}
		if err := advance(req.Seq); err != nil {
			return req.Seq, err
		}
		body, err := cfg.Backend.Snapshot(sc.ctx, sc.session(), req)
		if err != nil {
			return req.Seq, sc.backendError(req.Seq, err, sc.ctx)
		}
		if body.Rows == nil {
			body.Rows = []SnapshotRow{}
		}
		if body.LatestLaunch == nil {
			body.LatestLaunch = map[string]Raw{}
		}
		rb := SnapshotReplyBody{Seq: req.Seq, SnapshotBody: body}
		return req.Seq, sc.sendBody(KindSnapshotReply, req.Seq, rb, frame.MaxLarge,
			func(sig string) any { return SnapshotReply{rb, sig} })

	case KindBindLaunch:
		var req BindLaunchRequest
		if err := frame.Unmarshal(f.Body, &req, frame.MaxFrame); err != nil || !validToken(req.RequestID) {
			return bad("bind-launch")
		}
		if err := advance(req.Seq); err != nil {
			return req.Seq, err
		}
		ctx, cancel := context.WithTimeout(sc.ctx, cfg.BindTimeout)
		rec, err := cfg.Backend.BindLaunch(ctx, sc.session(), req.BindLaunchBody)
		cancel()
		if err != nil {
			return req.Seq, sc.backendError(req.Seq, err, ctx)
		}
		rb := BindLaunchReplyBody{Seq: req.Seq, Record: rec}
		return req.Seq, sc.sendBody(KindBindLaunchReply, req.Seq, rb, frame.MaxFrame,
			func(sig string) any { return BindLaunchReply{rb, sig} })

	case KindLookupLaunch:
		var req LookupLaunchRequest
		if err := frame.Unmarshal(f.Body, &req, frame.MaxFrame); err != nil || !validLookup(req) {
			return bad("lookup-launch")
		}
		if err := advance(req.Seq); err != nil {
			return req.Seq, err
		}
		body, err := cfg.Backend.LookupLaunch(sc.ctx, sc.session(), req)
		if err != nil {
			return req.Seq, sc.backendError(req.Seq, err, sc.ctx)
		}
		if body.Records == nil {
			body.Records = []Raw{}
		}
		rb := LookupLaunchReplyBody{Seq: req.Seq, LookupLaunchBody: body}
		return req.Seq, sc.sendBody(KindLookupLaunchReply, req.Seq, rb, frame.MaxFrame,
			func(sig string) any { return LookupLaunchReply{rb, sig} })

	case KindWatch:
		var req WatchRequest
		if err := frame.Unmarshal(f.Body, &req, frame.MaxFrame); err != nil {
			return bad("watch")
		}
		if err := advance(req.Seq); err != nil {
			return req.Seq, err
		}
		if *watching {
			return req.Seq, refuse(CodeMalformed, "a watch is already open", false, 0)
		}
		ch, err := cfg.Backend.Watch(sc.ctx, sc.session(), req)
		if err != nil {
			return req.Seq, sc.backendError(req.Seq, err, sc.ctx)
		}
		*watching = true
		sc.wg.Add(1)
		go sc.push(req.Seq, ch)
		return req.Seq, nil
	}
	return bad(fmt.Sprintf("unknown request kind %d", f.Kind))
}

// backendError sends the refusal for a backend error and reports nil so the
// connection stays open, unless the connection itself is gone.
func (sc *serverConn) backendError(seq frame.Counter, err error, ctx context.Context) error {
	if sc.ctx.Err() != nil {
		return sc.ctx.Err()
	}
	return sc.refuse(seq, sc.refusalOf(err, ctx))
}

// sendBody signs and writes a reply. A reply that does not fit its frame is
// refused as too-large and the connection stays open.
func (sc *serverConn) sendBody(kind byte, seq frame.Counter, body any, max int, wrap func(sig string) any) error {
	err := sc.reply(kind, seq, body, max, wrap)
	switch {
	case err == nil:
		return nil
	case errors.Is(err, frame.ErrTooLarge):
		return sc.refuse(seq, refuse(CodeTooLarge, "the reply does not fit a frame", false, 0))
	case errors.Is(err, frame.ErrMalformed):
		return sc.refuse(seq, refuse(CodeHomeClosed, "the home built an invalid reply", true, 0))
	}
	return err
}

// push sends the changes and keepalives of an open watch.
func (sc *serverConn) push(seq frame.Counter, ch <-chan Change) {
	defer sc.wg.Done()
	tick := time.NewTicker(sc.s.cfg.KeepaliveEvery)
	defer tick.Stop()
	for {
		var err error
		select {
		case <-sc.ctx.Done():
			return
		case ch2, ok := <-ch:
			if !ok {
				sc.refuse(seq, refuse(CodeHomeClosed, "the watch ended", true, 0))
				return
			}
			body := ChangedBody{Seq: seq, Change: ch2}
			err = sc.reply(KindChanged, seq, body, frame.MaxFrame, func(sig string) any { return Changed{body, sig} })
		case <-tick.C:
			body := KeepaliveBody{Seq: seq}
			err = sc.reply(KindKeepalive, seq, body, frame.MaxFrame, func(sig string) any { return Keepalive{body, sig} })
		}
		if err != nil {
			sc.cancel()
			sc.c.Close()
			return
		}
	}
}

func validKeys(raw Raw) bool {
	s := string(raw)
	return s == `"all"` || (len(s) >= 2 && s[0] == '[' && s[len(s)-1] == ']')
}

func validLookup(r LookupLaunchRequest) bool {
	byID := r.RequestID != ""
	byRange := r.Since != nil || r.Limit != nil
	switch {
	case byID == byRange:
		return false
	case byID:
		return validToken(r.RequestID)
	}
	return r.Since != nil && r.Limit != nil && *r.Limit >= 1 && *r.Limit <= MaxLookupLimit
}
