package launcher

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"sync"
	"time"

	"ataniq/internal/assignment/launchrec"
	"ataniq/internal/homegate/frame"
	"ataniq/internal/launcher/brokerwire"
	"ataniq/internal/leadunit"
	"ataniq/internal/peercred"
)

// opTimeout bounds one operation. An operation runs to its end even when the
// daemon's connection goes away: the consumed record must say what happened to
// a start that was sent.
const opTimeout = 60 * time.Second

// Server is the launcher's broker: it serves the daemon of each instance over
// the broker socket, one connection per daemon, each request in turn. One mutex
// orders every operation that reads or appends the consumed record.
type Server struct {
	cfg   Config
	mu    sync.Mutex
	store *consumedStore
	// uses is the waiver-uses record of a dev launch build; nil in a release
	// build.
	uses *usesStore
	// slaves are the PTY slaves held for a holder name between start-holder
	// and start-workload. A restart of the launcher loses them.
	slaves map[string]*os.File
	// journal is where the launcher writes the line of each network proof and
	// of each start that startRefused refuses (for the host's vsock mode, the
	// egress port floor, the network policy or the host's addresses; a refusal
	// for the ptrace floor writes none): its standard error, which the service
	// manager keeps in the journal.
	journal io.Writer
}

// New makes a Server. It reads the trust root (a failure is the error), makes
// the launcher's folders if they are absent, opens the consumed record and takes
// its lock: a second writer is [ErrBusy]. A record that is not trusted is not an
// error: the server then serves only the stops of recorded invocations.
func New(cfg Config) (*Server, error) {
	if err := cfg.check(); err != nil {
		return nil, err
	}
	if cfg.Units == nil || cfg.Peers == nil {
		return nil, fmt.Errorf("%w: Units and Peers are required", ErrConfig)
	}
	if cfg.PeerExe == nil {
		cfg.PeerExe = PeerExecutable
	}
	if cfg.PTY == nil {
		cfg.PTY = OpenPTY
	}
	if cfg.Chown == nil {
		cfg.Chown = chownFile
	}
	if cfg.PtraceScope == nil {
		cfg.PtraceScope = ReadPtraceScope
	}
	if cfg.VsockMode == nil {
		cfg.VsockMode = ReadVsockMode
	}
	if cfg.UnprivPortStart == nil {
		cfg.UnprivPortStart = ReadUnprivPortStart
	}
	if cfg.HostAddrs == nil {
		cfg.HostAddrs = ReadHostAddrs
	}
	if cfg.NetProof == nil {
		cfg.NetProof = ProveNetwork
	}
	if _, err := loadTrust(cfg.Root, cfg.Layout); err != nil {
		return nil, err
	}
	s := &Server{cfg: cfg, slaves: map[string]*os.File{}, journal: os.Stderr}
	if s.cfg.GoFiles == nil {
		s.cfg.GoFiles = newDiskGoFiles(&s.cfg)
	}
	store, err := openConsumed(&s.cfg)
	if err != nil {
		return nil, err
	}
	s.store = store
	if s.uses, err = openUses(&s.cfg, store); err != nil {
		store.Close()
		return nil, err
	}
	return s, nil
}

// Close closes the held PTY slaves and releases the consumed record and its
// lock.
func (s *Server) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for name, f := range s.slaves {
		f.Close()
		delete(s.slaves, name)
	}
	s.uses.Close()
	s.store.Close()
	return nil
}

// Degraded reports whether the consumed record is not trusted, and why.
func (s *Server) Degraded() (bool, string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.store.degraded, s.store.why
}

// Serve accepts connections on ln until ctx ends, then closes ln and waits for
// the connections. The listener is the inherited broker socket: this package
// binds nothing.
func (s *Server) Serve(ctx context.Context, ln net.Listener) error {
	defer s.watchDevExpiry(ctx)()
	stop := context.AfterFunc(ctx, func() { ln.Close() })
	defer stop()
	var wg sync.WaitGroup
	defer wg.Wait()
	for {
		conn, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			s.ServeConn(ctx, conn)
		}()
	}
}

// connIdent is who a connection is: the daemon of one instance, found from the
// kernel's credentials before a byte was read.
type connIdent struct {
	uid    uint32
	cgroup string
	inst16 string
	peer   peercred.Peer
}

// ServeConn serves one connection to its end and closes it. Before it reads a
// byte it reads the peer: the user must be the daemon user of exactly one
// instance file and its control group that instance's daemon cgroup, byte for
// byte; otherwise the connection is closed with nothing written.
func (s *Server) ServeConn(ctx context.Context, conn net.Conn) {
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	id := s.identify(conn)
	if id == nil {
		return
	}
	defer id.peer.Close()
	for {
		f, err := brokerwire.ReadFrame(conn, idleTimeout, frameTimeout)
		if err != nil {
			if errors.Is(err, frame.ErrMalformed) || errors.Is(err, frame.ErrTooLarge) || errors.Is(err, frame.ErrVersion) {
				s.reply(conn, 0, nil, refuse(brokerwire.CodeMalformed, "the frame is malformed"))
			}
			return
		}
		kind := operationKind(f.Kind)
		if !brokerwire.KnownKind(kind) {
			s.reply(conn, 0, nil, refuse(brokerwire.CodeMalformed, "unknown request kind"))
			return
		}
		req, err := brokerwire.DecodeRequest(kind, f.Body)
		if f.Kind == brokerwire.KindStartHolder {
			// The body held the launch's secret: no byte of it lingers in the
			// read buffer (best effort; the decoder's copies are garbage).
			clear(f.Body)
		}
		if err != nil {
			s.reply(conn, 0, nil, refuse(brokerwire.CodeMalformed, "the request body is malformed"))
			return
		}
		ok, ref, drop := s.handle(ctx, id, f.Kind, req)
		if drop {
			return
		}
		if !s.reply(conn, req.RequestSeq(), ok, ref) {
			return
		}
	}
}

func (s *Server) identify(conn net.Conn) *connIdent {
	tr, err := loadTrust(s.cfg.Root, s.cfg.Layout)
	if err != nil {
		return nil
	}
	peer, err := s.cfg.Peers.Read(conn)
	if err != nil {
		return nil
	}
	inst := tr.byUID[peer.UID()]
	if inst == nil {
		peer.Close()
		return nil
	}
	cg, err := peer.Cgroup()
	if err != nil || cg != inst.DaemonCgroup {
		peer.Close()
		return nil
	}
	return &connIdent{uid: peer.UID(), cgroup: cg, inst16: inst.Inst16, peer: peer}
}

// reply writes one reply: the refusal when there is one, else the answer.
func (s *Server) reply(conn net.Conn, seq uint64, ok *brokerwire.OK, ref *Refusal) bool {
	conn.SetWriteDeadline(time.Now().Add(frameTimeout))
	var err error
	if ref != nil {
		err = brokerwire.WriteRefused(conn, brokerwire.Refused{Seq: frame.Counter(seq), Code: ref.Code, Detail: ref.Detail})
	} else {
		if ok == nil {
			ok = &brokerwire.OK{}
		}
		ok.Seq = frame.Counter(seq)
		err = brokerwire.WriteOK(conn, *ok)
	}
	return err == nil
}

// reqCtx is what one request is served with: the trust root as it was read for
// this request, the instance the connection belongs to and its peer.
type reqCtx struct {
	s    *Server
	cfg  *Config
	ctx  context.Context
	tr   *trustRoot
	inst *instanceConf
	peer peercred.Peer
}

// requestTrust returns a nil instance if the current trust root no longer
// identifies the connection's peer as this instance's daemon.
func (s *Server) requestTrust(id *connIdent) (*trustRoot, *instanceConf, error) {
	tr, err := loadTrust(s.cfg.Root, s.cfg.Layout)
	if err != nil {
		return nil, nil, err
	}
	inst := tr.instances[id.inst16]
	if inst == nil || inst.DaemonUID != id.uid || inst.DaemonCgroup != id.cgroup {
		return tr, nil, nil
	}
	return tr, inst, nil
}

// handle serves one request and audits its final reply under the server's
// mutex. Only the holder's handoff and the proof of a started workload's network
// limit wait outside the mutex: the launcher serves a stop of any launch
// meanwhile, the same one included. The daemon's own stop of the role that
// starts still waits for this reply, because the daemon holds the role's lock
// during the start. drop is true when root's files no longer name the peer as
// the instance's daemon.
func (s *Server) handle(ctx context.Context, id *connIdent, kind byte, req brokerwire.Request) (ok *brokerwire.OK, ref *Refusal, drop bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	op, cancel := context.WithTimeout(context.WithoutCancel(ctx), opTimeout)
	defer cancel()

	tr, inst, err := s.requestTrust(id)
	if err != nil {
		return nil, trustRefusal(err), false
	}
	if inst == nil {
		return nil, nil, true
	}
	rc := &reqCtx{s: s, cfg: &s.cfg, ctx: op, tr: tr, inst: inst, peer: id.peer}
	if kind == brokerwire.KindFence || kind == brokerwire.KindEmpty {
		s.uses.checkpointDue()
	}
	switch kind {
	case brokerwire.KindStartHolder:
		var wait *handoffWait
		ok, ref, wait = rc.startHolder(req.(*brokerwire.StartHolderRequest))
		if wait != nil {
			if reported := s.unlocked(ctx, wait.run); reported != nil {
				ok, ref = nil, reported
			}
		}
	case brokerwire.KindStartWorkload:
		var wait *networkWait
		ok, ref, wait = rc.startWorkload(req.(*brokerwire.StartRequest))
		if wait != nil {
			if reported := s.unlocked(ctx, wait.run); reported != nil {
				ok, ref = nil, reported
			}
		}
	case brokerwire.KindConsumed:
		ok, ref = rc.consumed(req.(*brokerwire.ConsumedRequest))
	default:
		ok, ref = rc.stop(kind, req)
	}
	s.uses.note(rc, id, kind, req, ref)
	return ok, ref, false
}

// unlocked runs the continuation of a start outside the server's mutex, which
// the caller holds, and takes the mutex again before it returns.
func (s *Server) unlocked(ctx context.Context, run func(context.Context) *Refusal) *Refusal {
	s.mu.Unlock()
	defer s.mu.Lock()
	return run(ctx)
}

// expect is what both launchrec checks need, from the instance file and the
// clock and from nothing a request says.
func (rc *reqCtx) expect() (launchrec.Expect, *Refusal) {
	boot, err := rc.cfg.Clock.BootID()
	if err != nil {
		return launchrec.Expect{}, refuse(brokerwire.CodeUnavailable, "the boot identity is not readable")
	}
	return launchrec.Expect{
		HomeKey: rc.inst.HomeKey, LogID: rc.inst.LogID, Authority: rc.inst.Authority,
		Incarnation: rc.inst.Incarnation, BootID: boot,
	}, nil
}

// verifyStart is launchrec.VerifyForStart against root's expectations.
func (rc *reqCtx) verifyStart(line string) (launchrec.Verified, *Refusal) {
	e, ref := rc.expect()
	if ref != nil {
		return launchrec.Verified{}, ref
	}
	now, err := rc.cfg.Clock.Boottime()
	if err != nil {
		return launchrec.Verified{}, refuse(brokerwire.CodeUnavailable, "CLOCK_BOOTTIME is not readable")
	}
	v, err := launchrec.VerifyForStart([]byte(line+"\n"), e, now)
	if err != nil {
		return launchrec.Verified{}, refusalOf(err)
	}
	return v, nil
}

// verifyStop is launchrec.VerifyForStop: no expiry and no decision.
func (rc *reqCtx) verifyStop(line string) (launchrec.Verified, *Refusal) {
	e, ref := rc.expect()
	if ref != nil {
		return launchrec.Verified{}, ref
	}
	v, err := launchrec.VerifyForStop([]byte(line+"\n"), e)
	if err != nil {
		return launchrec.Verified{}, refusalOf(err)
	}
	return v, nil
}

// stateBody is the broker's body of a State.
func stateBody(st leadunit.State) *brokerwire.StateBody {
	return &brokerwire.StateBody{
		Unit: st.Unit, Loaded: st.Loaded, Active: string(st.Active), InvocationID: st.InvocationID,
		ControlGroup: st.ControlGroup, ControlGroupID: st.ControlGroupID, MainPID: st.MainPID, BootID: st.BootID,
		Parent: st.Parent, Names: append([]string{}, st.Names...), Transient: st.Transient,
		FragmentPath: st.FragmentPath, SourcePath: st.SourcePath, DropInPaths: append([]string{}, st.DropInPaths...),
		Slice: st.Slice, User: st.User,
	}
}

func stateReply(st leadunit.State) *brokerwire.OK { return &brokerwire.OK{State: stateBody(st)} }

// usable refuses an operation that needs the consumed record when the record is
// not trusted (record-rollback) or cannot be written (unavailable).
func (rc *reqCtx) usable() *Refusal {
	switch st := rc.s.store; {
	case st.degraded:
		return refuse(brokerwire.CodeRecordRollback, "%s", st.why)
	case st.failed != nil:
		return refuse(brokerwire.CodeUnavailable, "the consumed record cannot be written")
	}
	return nil
}

// consumed answers the consumed-name query (N1 C6): it needs only the peer
// check, and the record.
func (rc *reqCtx) consumed(req *brokerwire.ConsumedRequest) (*brokerwire.OK, *Refusal) {
	if ref := rc.usable(); ref != nil {
		return nil, ref
	}
	n := rc.s.store.st.names[req.Name]
	if n == nil {
		return &brokerwire.OK{Consumed: &brokerwire.ConsumedBody{}}, nil
	}
	return &brokerwire.OK{Consumed: &brokerwire.ConsumedBody{Consumed: true, Sent: n.sent, Closed: n.closed}}, nil
}
