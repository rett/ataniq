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
	"sync"
	"sync/atomic"
	"time"

	"ataniq/internal/assignment/wire"
	"ataniq/internal/homegate/frame"
)

// Identity is the daemon's own identity, as `ataniqd identity export` prints
// it: the binding of its state root and the public key of its instance key.
type Identity struct {
	Authority   string
	Incarnation string
	Store       string
	PublicKey   ed25519.PublicKey
}

// HomePin is what the daemon's managed configuration pins of the home: the
// home public key, the ledger and the launch log's id.
type HomePin struct {
	PublicKey ed25519.PublicKey
	Ledger    Ledger
	LogID     string
}

// ClientConfig configures a [Client]. The zero timeouts take the defaults of
// section 2.7.
type ClientConfig struct {
	Identity Identity
	// Signer signs the proof with the instance key, in [NamespaceClient].
	Signer Signer
	Home   HomePin
	// Rand is the source of the client nonce; crypto/rand when nil.
	Rand io.Reader
	// RequestDeadline bounds the handshake and each request (10 s).
	// KeepaliveTimeout is how long an open watch may go without a frame from
	// the home (45 s). FrameTimeout bounds a started frame (10 s).
	RequestDeadline  time.Duration
	KeepaliveTimeout time.Duration
	FrameTimeout     time.Duration
}

// Client makes gate connections to one home.
type Client struct {
	cfg       ClientConfig
	ownKeyID  string
	homeKeyID string
}

// NewClient checks the configuration, including that the signer's signatures
// verify under the identity's public key, and returns a client.
func NewClient(cfg ClientConfig) (*Client, error) {
	id := cfg.Identity
	if cfg.Signer == nil || !validToken(id.Authority) || !validToken(id.Incarnation) || !validToken(id.Store) ||
		!validToken(cfg.Home.LogID) || !validToken(cfg.Home.Ledger.Authority) || !validToken(cfg.Home.Ledger.Store) ||
		!validToken(cfg.Home.Ledger.Incarnation) || !validToken(cfg.Home.Ledger.LedgerID) {
		return nil, errors.New("homegate: a client needs a signer and non-empty token pins")
	}
	if len(id.PublicKey) != ed25519.PublicKeySize || len(cfg.Home.PublicKey) != ed25519.PublicKeySize {
		return nil, errors.New("homegate: a pinned key is not an Ed25519 public key")
	}
	if err := checkSigner(cfg.Signer, id.PublicKey, NamespaceClient); err != nil {
		return nil, err
	}
	if cfg.RequestDeadline == 0 {
		cfg.RequestDeadline = DefaultRequestDeadline
	}
	if cfg.KeepaliveTimeout == 0 {
		cfg.KeepaliveTimeout = DefaultKeepaliveTimeout
	}
	if cfg.FrameTimeout == 0 {
		cfg.FrameTimeout = DefaultRequestDeadline
	}
	if cfg.Rand == nil {
		cfg.Rand = rand.Reader
	}
	return &Client{cfg: cfg, ownKeyID: KeyID(id.PublicKey), homeKeyID: KeyID(cfg.Home.PublicKey)}, nil
}

// closedLike reports an error that means the other side closed the stream.
func closedLike(err error) bool {
	return errors.Is(err, io.EOF) || errors.Is(err, io.ErrClosedPipe) || errors.Is(err, net.ErrClosed) ||
		errors.Is(err, io.ErrUnexpectedEOF)
}

// Handshake runs the handshake over nc and returns the connection. It closes
// nc when it fails. A home that closes the connection without a reply, as it
// does for any peer or pin it does not accept, gives an error that matches
// [ErrUnauthenticated]; a home that refuses the protocol version gives a
// [*Refusal] (unsigned, as no transcript exists yet).
func (cl *Client) Handshake(ctx context.Context, nc net.Conn) (*Conn, error) {
	conn, err := cl.handshake(ctx, nc)
	if err != nil {
		nc.Close()
		return nil, err
	}
	return conn, nil
}

func (cl *Client) handshake(ctx context.Context, nc net.Conn) (*Conn, error) {
	cfg := &cl.cfg
	deadline := time.Now().Add(cfg.RequestDeadline)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	nc.SetDeadline(deadline)
	stop := context.AfterFunc(ctx, func() { nc.SetDeadline(time.Unix(1, 0)) })
	defer stop()
	read := func() (frame.Frame, error) {
		left := time.Until(deadline)
		if left <= 0 {
			return frame.Frame{}, context.DeadlineExceeded
		}
		return frame.ReadConn(nc, frame.MaxFrame, left, left)
	}
	fail := func(err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if closedLike(err) {
			return fmt.Errorf("%w: the home closed the connection: %v", ErrUnauthenticated, err)
		}
		return err
	}

	var nonce [32]byte
	if _, err := io.ReadFull(cfg.Rand, nonce[:]); err != nil {
		return nil, fmt.Errorf("homegate: client nonce: %w", err)
	}
	id := cfg.Identity
	hello := Hello{ProtoMin: Protocol, ProtoMax: Protocol, Authority: id.Authority, Incarnation: id.Incarnation,
		Store: id.Store, KeyID: cl.ownKeyID, ClientNonce: hex.EncodeToString(nonce[:])}
	helloBytes, err := frame.Marshal(hello, frame.MaxFrame)
	if err != nil {
		return nil, err
	}
	if err := frame.Write(nc, KindHello, helloBytes, frame.MaxFrame); err != nil {
		return nil, fail(err)
	}

	// hello-home, checked against the pins before and after its signature.
	f, err := read()
	if err != nil {
		return nil, fail(err)
	}
	switch f.Kind {
	case KindHelloHome:
	case KindRefused:
		var r Refused
		if err := frame.Unmarshal(f.Body, &r, frame.MaxFrame); err != nil || r.HomeSig != "" {
			return nil, protocolf("refusal before the transcript")
		}
		return nil, &Refusal{Code: r.Code, Detail: r.Detail, Retry: r.Retry, RetryAfter: time.Duration(r.RetryAfterMS) * time.Millisecond}
	default:
		return nil, protocolf("kind %d where hello-home was due", f.Kind)
	}
	var hh HelloHome
	if err := frame.Unmarshal(f.Body, &hh, frame.MaxFrame); err != nil {
		return nil, protocolf("hello-home: %v", err)
	}
	if err := hh.HelloHomeBody.check(); err != nil {
		return nil, protocolf("hello-home: %v", err)
	}
	pin := cfg.Home
	if hh.Proto != Protocol || hh.HomeKeyID != cl.homeKeyID || hh.Ledger != pin.Ledger || hh.LogID != pin.LogID {
		return nil, fmt.Errorf("%w: hello-home does not match the pinned home", ErrUnauthenticated)
	}
	t, err := transcriptOf(helloBytes, hh.HelloHomeBody)
	if err != nil {
		return nil, err
	}
	if err := wire.VerifyNamespace(pin.PublicKey, NamespaceHome, t[:], hh.HomeSig); err != nil {
		return nil, fmt.Errorf("%w: hello-home signature", ErrUnauthenticated)
	}

	// hello-proof.
	sig, err := cfg.Signer.Sign(NamespaceClient, t[:])
	if err != nil {
		return nil, fmt.Errorf("homegate: signing the proof: %w", err)
	}
	if err := frame.WriteValue(nc, KindHelloProof, HelloProof{sig}, frame.MaxFrame); err != nil {
		return nil, fail(err)
	}

	// ready.
	f, err = read()
	if err != nil {
		return nil, fail(err)
	}
	if f.Kind == KindRefused {
		return nil, cl.refusedAt(t, f)
	}
	if f.Kind != KindReady {
		return nil, protocolf("kind %d where ready was due", f.Kind)
	}
	var ready Ready
	if err := frame.Unmarshal(f.Body, &ready, frame.MaxFrame); err != nil {
		return nil, protocolf("ready: %v", err)
	}
	msg, err := readyMessage(t, ready.ReadyBody)
	if err != nil {
		return nil, protocolf("ready: %v", err)
	}
	if err := wire.VerifyNamespace(pin.PublicKey, NamespaceHome, msg, ready.HomeSig); err != nil {
		return nil, fmt.Errorf("%w: ready signature", ErrUnauthenticated)
	}
	nc.SetDeadline(time.Time{})
	return cl.newConn(nc, t, ready.ReadyBody), nil
}

// refusedAt verifies a signed refusal and returns it as the error.
func (cl *Client) refusedAt(t Transcript, f frame.Frame) error {
	r, err := decodeRefused(cl.cfg.Home.PublicKey, t, f)
	if err != nil {
		return err
	}
	return r
}

func decodeRefused(home ed25519.PublicKey, t Transcript, f frame.Frame) (*Refusal, error) {
	var r Refused
	if err := frame.Unmarshal(f.Body, &r, frame.MaxFrame); err != nil {
		return nil, protocolf("refused: %v", err)
	}
	if len(r.Detail) > MaxDetail {
		return nil, protocolf("refusal detail over %d bytes", MaxDetail)
	}
	if err := verifyReply(home, t, r.Seq, r.RefusedBody, frame.MaxFrame, r.HomeSig); err != nil {
		return nil, protocolf("refusal signature")
	}
	return &Refusal{Code: r.Code, Detail: r.Detail, Retry: r.Retry,
		RetryAfter: time.Duration(r.RetryAfterMS) * time.Millisecond}, nil
}

func verifyReply(home ed25519.PublicKey, t Transcript, seq frame.Counter, body any, max int, sig string) error {
	msg, err := replyMessage(t, seq, body, max)
	if err != nil {
		return err
	}
	return wire.VerifyNamespace(home, NamespaceReply, msg, sig)
}

// result is the verified answer to one request.
type result struct {
	v   any
	err error
}

type pending struct {
	kind byte
	ch   chan result
}

// Conn is a gate connection after its handshake. Its methods are safe for
// concurrent use; requests are served in order.
type Conn struct {
	cl    *Client
	nc    net.Conn
	t     Transcript
	ready ReadyBody

	wmu sync.Mutex // orders the sequence numbers with the writes
	seq atomic.Uint64

	mu      sync.Mutex
	pend    map[frame.Counter]*pending
	watch   *Watch
	timer   *time.Timer
	err     error
	closed  chan struct{}
	stopped sync.Once
}

func (cl *Client) newConn(nc net.Conn, t Transcript, ready ReadyBody) *Conn {
	c := &Conn{cl: cl, nc: nc, t: t, ready: ready, pend: make(map[frame.Counter]*pending), closed: make(chan struct{})}
	go c.read()
	return c
}

// Ready is the home's ready: which witness session it holds and the witness
// read made for this connection.
func (c *Conn) Ready() ReadyBody { return c.ready }

// Transcript is T, which binds every reply of the connection.
func (c *Conn) Transcript() Transcript { return c.t }

// Done is closed when the connection has ended; Err then says why.
func (c *Conn) Done() <-chan struct{} { return c.closed }

// Err is why the connection ended, nil while it is open. A close by Close is
// [ErrClosed].
func (c *Conn) Err() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.err
}

// Close ends the connection.
func (c *Conn) Close() error {
	c.fail(ErrClosed)
	return nil
}

func (c *Conn) fail(err error) {
	c.stopped.Do(func() {
		c.mu.Lock()
		c.err = err
		if c.timer != nil {
			c.timer.Stop()
		}
		w := c.watch
		c.mu.Unlock()
		close(c.closed)
		c.nc.Close()
		if w != nil {
			w.finish(err)
		}
	})
}

func (c *Conn) read() {
	cfg := &c.cl.cfg
	for {
		f, err := frame.ReadConn(c.nc, frame.MaxLarge, 0, cfg.FrameTimeout)
		if err != nil {
			c.fail(err)
			return
		}
		c.mu.Lock()
		if c.watch != nil && c.timer != nil {
			c.timer.Reset(cfg.KeepaliveTimeout)
		}
		c.mu.Unlock()
		if err := c.handle(f); err != nil {
			c.fail(err)
			return
		}
	}
}

// deliver hands a verified answer to the request waiting for seq. A late
// answer to a request that gave up is dropped; an answer to a number never
// sent is a protocol violation.
func (c *Conn) deliver(seq frame.Counter, kind byte, v any, err error) error {
	sent := frame.Counter(c.seq.Load())
	c.mu.Lock()
	p := c.pend[seq]
	delete(c.pend, seq)
	c.mu.Unlock()
	switch {
	case p == nil && seq >= 1 && seq <= sent:
		return nil
	case p == nil:
		return protocolf("an answer to request %d, never sent", seq)
	case err == nil && p.kind != kind:
		err = protocolf("kind %d where %d was due", kind, p.kind)
		p.ch <- result{err: err}
		return err
	}
	p.ch <- result{v: v, err: err}
	return nil
}

func (c *Conn) handle(f frame.Frame) error {
	home := c.cl.cfg.Home.PublicKey
	switch f.Kind {
	case KindPong:
		var p Pong
		if err := frame.Unmarshal(f.Body, &p, frame.MaxFrame); err != nil {
			return protocolf("pong: %v", err)
		}
		return c.deliver(p.Seq, KindPong, p, nil)
	case KindRefused:
		var r Refused
		if err := frame.Unmarshal(f.Body, &r, frame.MaxFrame); err != nil {
			return protocolf("refused: %v", err)
		}
		ref, err := decodeRefused(home, c.t, f)
		if err != nil {
			return err
		}
		switch {
		case r.Seq == 0 && ref.Code == CodeSuperseded:
			return fmt.Errorf("%w: %v", ErrSuperseded, ref)
		case r.Seq == 0:
			return ref
		}
		if w := c.watchFor(r.Seq); w != nil {
			c.mu.Lock()
			c.timer.Stop()
			c.mu.Unlock()
			w.finish(ref)
			return nil
		}
		return c.deliver(r.Seq, 0, nil, ref)
	case KindSnapshotReply:
		var r SnapshotReply
		if err := frame.Unmarshal(f.Body, &r, frame.MaxLarge); err != nil {
			return protocolf("snapshot reply: %v", err)
		}
		if err := verifyReply(home, c.t, r.Seq, r.SnapshotReplyBody, frame.MaxLarge, r.HomeSig); err != nil {
			return protocolf("snapshot reply signature")
		}
		return c.deliver(r.Seq, f.Kind, r.SnapshotBody, nil)
	case KindBindLaunchReply:
		var r BindLaunchReply
		if err := frame.Unmarshal(f.Body, &r, frame.MaxFrame); err != nil {
			return protocolf("bind-launch reply: %v", err)
		}
		if err := verifyReply(home, c.t, r.Seq, r.BindLaunchReplyBody, frame.MaxFrame, r.HomeSig); err != nil {
			return protocolf("bind-launch reply signature")
		}
		return c.deliver(r.Seq, f.Kind, r.Record, nil)
	case KindLookupLaunchReply:
		var r LookupLaunchReply
		if err := frame.Unmarshal(f.Body, &r, frame.MaxFrame); err != nil {
			return protocolf("lookup-launch reply: %v", err)
		}
		if err := verifyReply(home, c.t, r.Seq, r.LookupLaunchReplyBody, frame.MaxFrame, r.HomeSig); err != nil {
			return protocolf("lookup-launch reply signature")
		}
		return c.deliver(r.Seq, f.Kind, r.LookupLaunchBody, nil)
	case KindChanged:
		var r Changed
		if err := frame.Unmarshal(f.Body, &r, frame.MaxFrame); err != nil {
			return protocolf("changed: %v", err)
		}
		if err := verifyReply(home, c.t, r.Seq, r.ChangedBody, frame.MaxFrame, r.HomeSig); err != nil {
			return protocolf("changed signature")
		}
		w := c.watchFor(r.Seq)
		if w == nil {
			return protocolf("a change for watch %d, which is not open", r.Seq)
		}
		w.push(r.Change)
		return nil
	case KindKeepalive:
		var r Keepalive
		if err := frame.Unmarshal(f.Body, &r, frame.MaxFrame); err != nil {
			return protocolf("keepalive: %v", err)
		}
		if err := verifyReply(home, c.t, r.Seq, r.KeepaliveBody, frame.MaxFrame, r.HomeSig); err != nil {
			return protocolf("keepalive signature")
		}
		if c.watchFor(r.Seq) == nil {
			return protocolf("a keepalive for watch %d, which is not open", r.Seq)
		}
		return nil
	}
	return protocolf("unexpected frame kind %d", f.Kind)
}

func (c *Conn) watchFor(seq frame.Counter) *Watch {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.watch != nil && c.watch.seq == seq {
		return c.watch
	}
	return nil
}

// do sends one request and waits for its verified answer.
func (c *Conn) do(ctx context.Context, kind, want byte, build func(seq frame.Counter) any) (any, error) {
	ctx, cancel := context.WithTimeout(ctx, c.cl.cfg.RequestDeadline)
	defer cancel()
	p := &pending{kind: want, ch: make(chan result, 1)}

	c.wmu.Lock()
	select {
	case <-c.closed:
		c.wmu.Unlock()
		return nil, c.Err()
	case <-ctx.Done():
		c.wmu.Unlock()
		return nil, ctx.Err()
	default:
	}
	seq := frame.Counter(c.seq.Add(1))
	c.mu.Lock()
	c.pend[seq] = p
	c.mu.Unlock()
	if d, ok := ctx.Deadline(); ok {
		c.nc.SetWriteDeadline(d)
	}
	err := frame.WriteValue(c.nc, kind, build(seq), frame.MaxFrame)
	c.wmu.Unlock()
	if err != nil {
		c.fail(err)
		return nil, err
	}
	select {
	case r := <-p.ch:
		return r.v, r.err
	case <-ctx.Done():
		c.mu.Lock()
		delete(c.pend, seq)
		c.mu.Unlock()
		return nil, ctx.Err()
	case <-c.closed:
		select {
		case r := <-p.ch:
			return r.v, r.err
		default:
		}
		return nil, c.Err()
	}
}

// Ping checks that the home answers.
func (c *Conn) Ping(ctx context.Context) error {
	_, err := c.do(ctx, KindPing, KindPong, func(seq frame.Counter) any { return Ping{seq} })
	return err
}

// Snapshot asks for the rows of keys, which is Raw `"all"` or a JSON array of
// keys. A nonce (64 lowercase hex digits) asks for a nonce-bound witness read.
func (c *Conn) Snapshot(ctx context.Context, keys Raw, nonce string) (SnapshotBody, error) {
	v, err := c.do(ctx, KindSnapshot, KindSnapshotReply, func(seq frame.Counter) any {
		return SnapshotRequest{Seq: seq, Keys: keys, Nonce: nonce}
	})
	if err != nil {
		return SnapshotBody{}, err
	}
	return v.(SnapshotBody), nil
}

// BindLaunch asks the home to sign a launch binding and returns the signed
// record. After a timeout or a lost connection, send the same request id
// again.
func (c *Conn) BindLaunch(ctx context.Context, req BindLaunchBody) (Raw, error) {
	v, err := c.do(ctx, KindBindLaunch, KindBindLaunchReply, func(seq frame.Counter) any {
		return BindLaunchRequest{Seq: seq, BindLaunchBody: req}
	})
	if err != nil {
		return nil, err
	}
	return v.(Raw), nil
}

// LookupLaunch reads launch records by request id or by range. The request's
// Seq is ignored.
func (c *Conn) LookupLaunch(ctx context.Context, req LookupLaunchRequest) (LookupLaunchBody, error) {
	v, err := c.do(ctx, KindLookupLaunch, KindLookupLaunchReply, func(seq frame.Counter) any {
		req.Seq = seq
		return req
	})
	if err != nil {
		return LookupLaunchBody{}, err
	}
	return v.(LookupLaunchBody), nil
}

// Watch is an open stream of changes.
type Watch struct {
	c   *Conn
	seq frame.Counter
	ch  chan Change

	mu   sync.Mutex
	err  error
	done bool
}

// C carries the latest change; a change that the reader has not taken is
// replaced by a newer one, since each names the sequences it moved to. It is
// closed when the watch ends.
func (w *Watch) C() <-chan Change { return w.ch }

// Err is why the watch ended, nil while it is open.
func (w *Watch) Err() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.err
}

func (w *Watch) push(ch Change) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.done {
		return
	}
	for {
		select {
		case w.ch <- ch:
			return
		default:
		}
		select {
		case <-w.ch:
		default:
		}
	}
}

func (w *Watch) finish(err error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.done {
		return
	}
	w.done = true
	w.err = err
	close(w.ch)
}

// Watch opens the stream of changes after the given sequences. The home sends
// a change when either moves and a keepalive every 15 s, and the connection
// ends with [ErrKeepalive] after 45 s without a frame while the watch is open.
// A connection holds one watch.
func (c *Conn) Watch(ctx context.Context, afterLedger, afterLaunch uint64) (*Watch, error) {
	c.wmu.Lock()
	select {
	case <-c.closed:
		c.wmu.Unlock()
		return nil, c.Err()
	default:
	}
	c.mu.Lock()
	if c.watch != nil {
		c.mu.Unlock()
		c.wmu.Unlock()
		return nil, errors.New("homegate: a watch is already open on this connection")
	}
	seq := frame.Counter(c.seq.Add(1))
	w := &Watch{c: c, seq: seq, ch: make(chan Change, 1)}
	c.watch = w
	c.timer = time.AfterFunc(c.cl.cfg.KeepaliveTimeout, func() { c.fail(ErrKeepalive) })
	c.mu.Unlock()
	c.nc.SetWriteDeadline(time.Now().Add(c.cl.cfg.RequestDeadline))
	err := frame.WriteValue(c.nc, KindWatch, WatchRequest{Seq: seq, AfterLedger: frame.Counter(afterLedger),
		AfterLaunch: frame.Counter(afterLaunch)}, frame.MaxFrame)
	c.wmu.Unlock()
	if err != nil {
		c.fail(err)
		return nil, err
	}
	return w, nil
}
