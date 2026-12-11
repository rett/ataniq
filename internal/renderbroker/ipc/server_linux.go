package ipc

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path"
	"strings"
	"sync"
	"time"

	"ataniq/internal/peeradmit"
	"ataniq/internal/peercred"
	"ataniq/internal/renderbroker/rbjson"
	"ataniq/internal/renderbroker/rbrecord"
	"ataniq/internal/renderbroker/rbstate"
)

// Broker is what the server needs of the broker: the operations of
// formats.md section 14 that a request reaches, the methods of an
// *rbstate.Broker of the same names. Startup (Restart) is the composition's,
// never a request's.
type Broker interface {
	Launch(record []byte, deferred bool) rbstate.Answer
	Execute(envelopeID, attemptID string) rbstate.Answer
	Status(record []byte, deferred bool) rbstate.Answer
	Complete(handle string) rbstate.Answer
	Receipts(record []byte) rbstate.Answer
	Output(record []byte) rbstate.Answer
	Stop(record []byte) rbstate.Answer
	Register(record []byte) rbstate.Answer
	Reconcile(record []byte) rbstate.Answer
	JobLookup(record []byte) rbstate.Answer
	Release(record []byte) rbstate.Answer
	Import(envelopeID string, receipts [][]byte) rbstate.Answer
	Qualify(record []byte) rbstate.Answer
	Operator(change []byte) rbstate.Answer
}

// A stateful broker orders IPC writes against its halt transition.
type servingFence interface {
	WhileServing(func()) bool
}

var _ interface {
	Broker
	servingFence
} = (*rbstate.Broker)(nil)

func (s *Server) whileServing(write func()) bool {
	if b, ok := s.cfg.Broker.(servingFence); ok {
		return b.WhileServing(write)
	}
	write()
	return true
}

// KeyStore keeps the provider key an enter_key request carries: the
// credential store's Enter (credstore.Store; this package cannot name it,
// since that package's tests use this one). Its errors must hold no key
// byte; the server withholds from its log an error that does.
type KeyStore interface {
	Enter(label string, key []byte) error
}

// maxKeyBytes is credstore.MaxKeyBytes, the longest key.
const maxKeyBytes = 4096

// validKey tells whether key is 1 to maxKeyBytes visible ASCII bytes (0x21
// to 0x7e), the store's rule.
func validKey(key []byte) bool {
	if len(key) == 0 || len(key) > maxKeyBytes {
		return false
	}
	for _, c := range key {
		if c < 0x21 || c > 0x7e {
			return false
		}
	}
	return true
}

// GatePeer is one peer the gate socket admits: a user, the control group of
// its unit, and the project and role its requests must carry.
type GatePeer struct {
	Project, Role string
	// UID is the peer's user; never root and never the broker's own.
	UID uint32
	// Cgroup is the cgroup path of the peer's unit, in the broker's cgroup
	// namespace, such as "/qargi.slice/qargi-gate.service". The peer's
	// process, its leader and every thread, must be in exactly that group
	// or, with Below, in it or below it.
	Cgroup string
	Below  bool
}

// Limits bound the work of the server. A zero field takes its default.
type Limits struct {
	// MaxRequest is the longest request frame body, by default 4 MiB.
	MaxRequest int
	// MaxReply is the longest reply frame body, by default 96 MiB: an
	// output read carries the slot's bytes.
	MaxReply int
	// GateConns and OperatorConns are the connections served at once on
	// each socket, by default 16 and 4.
	GateConns, OperatorConns int
	// Idle is how long a request may take to start, by default 30 seconds;
	// Started how long its frame may take once begun, by default 10 seconds;
	// Write how long the hello or the reply may take, by default 30 seconds.
	Idle, Started, Write time.Duration
}

const (
	defaultMaxRequest    = 4 << 20
	defaultMaxReply      = 96 << 20
	defaultGateConns     = 16
	defaultOperatorConns = 4
	defaultIdle          = 30 * time.Second
	defaultStarted       = 10 * time.Second
	defaultWrite         = 30 * time.Second
	// maxFrame is the most a frame's length field may name.
	maxFrame = 1<<32 - 1
	// maxGroup bounds a configured cgroup path.
	maxGroup = 4096
)

func (l Limits) withDefaults() Limits {
	set := func(v *int, d int) {
		if *v == 0 {
			*v = d
		}
	}
	setD := func(v *time.Duration, d time.Duration) {
		if *v == 0 {
			*v = d
		}
	}
	set(&l.MaxRequest, defaultMaxRequest)
	set(&l.MaxReply, defaultMaxReply)
	set(&l.GateConns, defaultGateConns)
	set(&l.OperatorConns, defaultOperatorConns)
	setD(&l.Idle, defaultIdle)
	setD(&l.Started, defaultStarted)
	setD(&l.Write, defaultWrite)
	return l
}

// Config is what a [Server] is made of. Broker is required.
type Config struct {
	Broker Broker
	// Keys keeps the keys of enter_key requests; with none, every such
	// request is refused (KEY_NO_STORE).
	Keys KeyStore
	// GatePeers are the peers the gate socket admits. With none, it admits
	// no one.
	GatePeers []GatePeer
	// Peer reads the operator socket's peer before a byte is read; nil
	// means peercred.New().
	Peer peercred.Reader
	// Evidence reads the gate socket's peer for its admission walk
	// (peeradmit.Walk) before a byte is read; nil means peeradmit.Kernel{}.
	Evidence peeradmit.Reader
	// Greet writes the hello with the server's own credentials; nil means
	// peercred.SendCredentials.
	Greet  func(net.Conn, []byte) error
	Limits Limits
	// Log receives one line for each refusal and each internal failure, and
	// one for each key entered; nil discards it. No line holds a record's
	// bytes or a key, and the server logs no credential label.
	Log func(format string, a ...any)
}

// Server serves the gate socket and the operator socket for one broker.
type Server struct {
	cfg   Config
	limit Limits
}

// validGroup reports whether s is a clean absolute cgroup path, not the root,
// without a control character.
func validGroup(s string) bool {
	if len(s) > maxGroup || s == "/" || !strings.HasPrefix(s, "/") || path.Clean(s) != s {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] == 0x7f {
			return false
		}
	}
	return true
}

// rule is what the admission walk requires of the peer's process: the
// peer's user, and its unit exactly or, with Below, the unit and below it.
func (p GatePeer) rule() peeradmit.Rule {
	return peeradmit.Rule{UID: p.UID, Ref: p.Cgroup, Exact: !p.Below}
}

// New makes a server. It refuses a missing broker, a limit that is negative
// or too small to carry a frame, and a gate peer that is not of its form:
// project and role identifiers, a user that is neither root nor the
// process's own, a clean absolute cgroup path, each peer once.
func New(cfg Config) (*Server, error) {
	if cfg.Broker == nil {
		return nil, errors.New("ipc: a broker is required")
	}
	l := cfg.Limits
	for _, v := range []int{l.MaxRequest, l.MaxReply, l.GateConns, l.OperatorConns} {
		if v < 0 {
			return nil, errors.New("ipc: a limit is negative")
		}
	}
	for _, v := range []time.Duration{l.Idle, l.Started, l.Write} {
		if v < 0 {
			return nil, errors.New("ipc: a time limit is negative")
		}
	}
	l = l.withDefaults()
	if l.MaxRequest > maxFrame || l.MaxReply > maxFrame || l.MaxReply < 256 {
		return nil, errors.New("ipc: a frame limit is out of range")
	}
	euid := uint32(os.Geteuid())
	seen := map[GatePeer]bool{}
	peers := make([]GatePeer, 0, len(cfg.GatePeers))
	for _, p := range cfg.GatePeers {
		switch {
		case !rbjson.ValidIdentifier(p.Project) || !rbjson.ValidIdentifier(p.Role):
			return nil, errors.New("ipc: a gate peer's project or role is not an identifier")
		case p.UID == 0:
			return nil, errors.New("ipc: a gate peer is root")
		case p.UID == euid:
			return nil, errors.New("ipc: a gate peer is the broker's own user")
		case !validGroup(p.Cgroup):
			return nil, errors.New("ipc: a gate peer's cgroup is not a clean absolute path")
		case seen[p]:
			return nil, errors.New("ipc: a gate peer is named twice")
		}
		seen[p] = true
		peers = append(peers, p)
	}
	cfg.GatePeers = peers
	if cfg.Peer == nil {
		cfg.Peer = peercred.New()
	}
	if cfg.Evidence == nil {
		cfg.Evidence = peeradmit.Kernel{}
	}
	if cfg.Greet == nil {
		cfg.Greet = peercred.SendCredentials
	}
	return &Server{cfg: cfg, limit: l}, nil
}

func (s *Server) logf(format string, a ...any) {
	if s.cfg.Log != nil {
		s.cfg.Log(format, a...)
	}
}

// Serve accepts connections on l, the socket named by socket, and serves
// each with [Server.ServeConn], at most the socket's limit at once: another
// is closed at once with nothing written, and logged. It returns nil when ctx
// ends (it closes l then) and the accept error otherwise, after the
// connections it serves have ended.
func (s *Server) Serve(ctx context.Context, l net.Listener, socket Socket) error {
	conns := s.limit.GateConns
	switch socket {
	case Gate:
	case Operator:
		conns = s.limit.OperatorConns
	default:
		return errors.New("ipc: unknown socket")
	}
	stop := context.AfterFunc(ctx, func() { l.Close() })
	defer stop()
	slots := make(chan struct{}, conns)
	var wg sync.WaitGroup
	defer wg.Wait()
	for {
		c, err := l.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		select {
		case slots <- struct{}{}:
		default:
			s.logf("ipc %s: refused a connection: %d are served", socket, conns)
			c.Close()
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-slots }()
			s.ServeConn(ctx, c, socket)
		}()
	}
}

// admit reads the peer of c before any byte and returns the gate peers that
// admit it (gate) or an empty list for root (operator). A peer that is not
// admitted is an error, and nothing is written.
func (s *Server) admit(c net.Conn, socket Socket) ([]GatePeer, error) {
	if socket == Operator {
		return nil, s.admitOperator(c)
	}
	return s.admitGate(c)
}

// admitOperator admits root alone.
func (s *Server) admitOperator(c net.Conn) error {
	peer, err := s.cfg.Peer.Read(c)
	if err != nil {
		return fmt.Errorf("the peer's credentials could not be read: %w", err)
	}
	defer peer.Close()
	if uid := peer.UID(); uid != 0 {
		return fmt.Errorf("refused peer uid %d: the operator socket is root's", uid)
	}
	return nil
}

// admitGate returns the gate peers whose rule the peer's process meets in
// the admission walk (peeradmit.Walk): the gate peer's user; the leader
// alive, not a zombie, and in the gate peer's group; no more threads than
// the walk allows, every one in that group; and the pidfd still alive after
// the reads. Gate peers of one user and one group share a walk.
func (s *Server) admitGate(c net.Conn) ([]GatePeer, error) {
	cred, err := s.cfg.Evidence.Credentials(c)
	if err != nil {
		return nil, fmt.Errorf("the peer's credentials could not be read: %w", err)
	}
	if cred == nil {
		return nil, errors.New("the peer's credentials could not be read")
	}
	uid := cred.Uid
	var byUser []GatePeer
	for _, p := range s.cfg.GatePeers {
		if p.UID == uid {
			byUser = append(byUser, p)
		}
	}
	if uid == 0 || len(byUser) == 0 {
		return nil, fmt.Errorf("refused peer uid %d: not a gate peer", uid)
	}
	walked := map[peeradmit.Rule]error{}
	var admitted []GatePeer
	var refusal error
	for _, p := range byUser {
		r := p.rule()
		err, done := walked[r]
		if !done {
			err = peeradmit.Walk(c, s.cfg.Evidence, r)
			walked[r] = err
		}
		if err != nil {
			refusal = err
			continue
		}
		admitted = append(admitted, p)
	}
	if len(admitted) == 0 {
		return nil, fmt.Errorf("refused peer uid %d: no gate peer's rule admits its process: %w", uid, refusal)
	}
	return admitted, nil
}

// ServeConn serves one connection on socket and closes it: it reads the
// peer first and closes, with nothing written, unless the socket admits it;
// it sends the hello with the server's credentials, reads one request, runs
// it, writes one reply and closes. Nothing after the first request is read.
func (s *Server) ServeConn(ctx context.Context, c net.Conn, socket Socket) {
	defer c.Close()
	stop := context.AfterFunc(ctx, func() { c.Close() })
	defer stop()
	if socket != Gate && socket != Operator {
		return
	}
	admitted, err := s.admit(c, socket)
	if err != nil {
		s.logf("ipc %s: %v", socket, err)
		return
	}
	if err := c.SetWriteDeadline(time.Now().Add(s.limit.Write)); err != nil {
		return
	}
	if err := s.cfg.Greet(c, framed(helloBody(socket))); err != nil {
		s.logf("ipc %s: the hello could not be sent", socket)
		return
	}
	body, err := ReadFrame(c, s.limit.MaxRequest, s.limit.Idle, s.limit.Started)
	// The body may hold a key: nothing reads it after the request is
	// decoded, which copies what it keeps.
	defer clear(body)
	switch {
	case errors.Is(err, ErrTooLarge):
		s.refuse(c, socket, RefusedTooLarge)
		return
	case errors.Is(err, ErrMalformed):
		s.refuse(c, socket, RefusedMalformed)
		return
	case err != nil:
		return
	}
	req, err := DecodeRequest(body, socket)
	switch {
	case errors.Is(err, ErrNotHere):
		s.refuse(c, socket, RefusedNotHere)
		return
	case err != nil:
		s.refuse(c, socket, RefusedMalformed)
		return
	}
	if req.Kind == KindEnterKey {
		s.enterKey(c, socket, req)
		return
	}
	if socket == Gate && !bound(admitted, req) {
		s.refuse(c, socket, RefusedBinding)
		return
	}
	a := s.run(req)
	if a.Err != nil {
		s.logf("ipc %s: %s: %v", socket, req.Kind, a.Err)
	}
	reply, err := EncodeAnswer(a)
	if err != nil {
		s.logf("ipc %s: %s: the answer could not be encoded: %v", socket, req.Kind, err)
		s.refuse(c, socket, RefusedMalformed)
		return
	}
	if len(reply) > s.limit.MaxReply {
		s.refuse(c, socket, RefusedReplyTooLarge)
		return
	}
	s.writeReply(c, socket, reply)
}

// enterKey answers an enter_key request (DecodeRequest serves it on the
// operator socket alone): it hands a key of the store's form under a label
// that is an identifier to the key store, and answers ok once the store has
// kept it, or a refusal code. Neither the key nor the label reaches a reply
// or a log line (a store error that holds the key is withheld); the key is
// cleared once the store has answered.
func (s *Server) enterKey(c net.Conn, socket Socket, req Request) {
	key := req.Key
	defer clear(key)
	switch {
	case s.cfg.Keys == nil:
		s.refuse(c, socket, RefusedKeyNoStore)
		return
	case !rbjson.ValidIdentifier(req.Label):
		s.refuse(c, socket, RefusedKeyLabel)
		return
	case !validKey(key):
		s.refuse(c, socket, RefusedKeyInvalid)
		return
	}
	success, err := EncodeAnswer(rbstate.Answer{Kind: AnswerKeyEntered, Receipts: []json.RawMessage{}, Returned: []int64{}})
	if err != nil {
		s.logf("ipc %s: %s: the answer could not be encoded", socket, req.Kind)
		return
	}
	refused := refusalBody(RefusedKeyStore)
	var storeErr error
	entered := s.commitReply(c, socket, func() []byte {
		storeErr = s.cfg.Keys.Enter(req.Label, key)
		if storeErr != nil {
			return refused
		}
		return success
	})
	if !entered {
		return
	}
	if storeErr != nil {
		why := storeErr.Error()
		if strings.Contains(why, string(key)) {
			why = "(the store's error is withheld: it holds the key)"
		}
		s.logf("ipc %s: %s: the key store did not keep the key: %s", socket, req.Kind, why)
		s.logf("ipc %s: refused a request: %s", socket, RefusedKeyStore)
		return
	}
	s.logf("ipc %s: %s: a key was entered", socket, req.Kind)
}

// framed is body as one frame, for the greeting, which is written as one
// message.
func framed(body []byte) []byte {
	var b bytes.Buffer
	_ = WriteFrame(&b, body, maxFrame)
	return b.Bytes()
}

func (s *Server) refuse(c net.Conn, socket Socket, code string) {
	s.logf("ipc %s: refused a request: %s", socket, code)
	s.writeReply(c, socket, refusalBody(code))
}

func downAnswer() []byte {
	body, err := EncodeAnswer(rbstate.Refuse(rbrecord.BrokerDown))
	if err != nil {
		panic(err)
	}
	return body
}

func (s *Server) writeReply(c net.Conn, socket Socket, body []byte) {
	s.commitReply(c, socket, func() []byte { return body })
}

// commitReply orders the action that produces the body and the first write
// together with respect to a halt. It reports whether the action ran.
func (s *Server) commitReply(c net.Conn, socket Socket, reply func() []byte) bool {
	const prefixTimeout = 2 * time.Second
	if err := c.SetWriteDeadline(time.Now().Add(min(prefixTimeout, s.limit.Write))); err != nil {
		return false
	}
	var body []byte
	var err error
	// Commit only the length prefix under the fence. A large output can
	// finish writing without holding up another operation's halt.
	serving := s.whileServing(func() {
		body = reply()
		var header [headerLen]byte
		binary.BigEndian.PutUint32(header[:], uint32(len(body)))
		_, err = c.Write(header[:])
	})
	if err == nil {
		err = c.SetWriteDeadline(time.Now().Add(s.limit.Write))
	}
	if err == nil {
		if serving {
			_, err = c.Write(body)
		} else {
			err = WriteFrame(c, downAnswer(), s.limit.MaxReply)
		}
	}
	if err != nil {
		s.logf("ipc %s: the reply could not be written", socket)
	}
	return serving
}

// bound reports whether a gate peer that admitted the connection carries the
// request's project and role.
func bound(admitted []GatePeer, req Request) bool {
	for _, p := range admitted {
		if p.Project == req.Project && p.Role == req.Role {
			return true
		}
	}
	return false
}

// run calls the broker operation of the request's kind with the request's
// bytes, unchanged.
func (s *Server) run(req Request) rbstate.Answer {
	b := s.cfg.Broker
	switch req.Kind {
	case KindLaunch:
		return b.Launch(req.Record, req.Defer)
	case KindExecute:
		return b.Execute(req.EnvelopeID, req.AttemptID)
	case KindStatus:
		return b.Status(req.Record, req.Defer)
	case KindComplete:
		return b.Complete(req.Handle)
	case KindReceipts:
		return b.Receipts(req.Record)
	case KindOutput:
		return b.Output(req.Record)
	case KindStop:
		return b.Stop(req.Record)
	case KindRegister:
		return b.Register(req.Record)
	case KindReconcile:
		return b.Reconcile(req.Record)
	case KindLookup:
		return b.JobLookup(req.Record)
	case KindRelease:
		return b.Release(req.Record)
	case KindImport:
		return b.Import(req.EnvelopeID, req.Receipts)
	case KindQualify:
		return b.Qualify(req.Record)
	case KindOperator:
		return b.Operator(req.Record)
	}
	// DecodeRequest returns only the kinds above.
	panic("ipc: unknown kind " + string(req.Kind))
}
