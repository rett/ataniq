package witnessd

import (
	"bytes"
	"context"
	"errors"
	"net"
	"sync"
	"time"

	"ataniq/internal/peercred"
	"ataniq/internal/renderbroker/ipc"
)

// The server's default limits.
const (
	defaultConns   = 4
	defaultIdle    = 5 * time.Second
	defaultStarted = 30 * time.Second
	defaultWrite   = 30 * time.Second
)

// Config is what a Server is made of. Witness is required, and BrokerUID
// names the only user that may connect.
type Config struct {
	Witness *Witness
	// BrokerUID is the broker's account. Root is never the broker.
	BrokerUID uint32
	// Peer reads each connection's peer before a byte is read; nil means
	// peercred.New().
	Peer peercred.Reader
	// Greet writes the hello with the server's own credentials; nil means
	// peercred.SendCredentials.
	Greet func(net.Conn, []byte) error
	// Conns bounds the connections served at once (default 4). Idle bounds
	// the wait for a request's first byte, Started the rest of its frame,
	// and Write each write.
	Conns                int
	Idle, Started, Write time.Duration
	// Log receives one line for each refusal and each failure; nil discards
	// it. No line holds a document.
	Log func(format string, a ...any)
}

// Server serves one witness on the witness socket.
type Server struct{ cfg Config }

// NewServer makes a server. It refuses a missing witness, a broker that is
// root and a negative limit.
func NewServer(cfg Config) (*Server, error) {
	switch {
	case cfg.Witness == nil:
		return nil, errors.New("witnessd: a witness is required")
	case cfg.BrokerUID == 0:
		return nil, errors.New("witnessd: the broker is root")
	case cfg.Conns < 0 || cfg.Idle < 0 || cfg.Started < 0 || cfg.Write < 0:
		return nil, errors.New("witnessd: a limit is negative")
	}
	if cfg.Peer == nil {
		cfg.Peer = peercred.New()
	}
	if cfg.Greet == nil {
		cfg.Greet = peercred.SendCredentials
	}
	set := func(v *time.Duration, d time.Duration) {
		if *v == 0 {
			*v = d
		}
	}
	if cfg.Conns == 0 {
		cfg.Conns = defaultConns
	}
	set(&cfg.Idle, defaultIdle)
	set(&cfg.Started, defaultStarted)
	set(&cfg.Write, defaultWrite)
	return &Server{cfg: cfg}, nil
}

func (s *Server) logf(format string, a ...any) {
	if s.cfg.Log != nil {
		s.cfg.Log(format, a...)
	}
}

// Serve accepts connections on l and serves each with ServeConn, at most
// Conns at once: another is closed at once with nothing written. It returns
// nil when ctx ends (it closes l then) and the accept error otherwise, after
// the connections it serves have ended.
func (s *Server) Serve(ctx context.Context, l net.Listener) error {
	stop := context.AfterFunc(ctx, func() { l.Close() })
	defer stop()
	slots := make(chan struct{}, s.cfg.Conns)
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
			s.logf("witness: refused a connection: %d are served", s.cfg.Conns)
			c.Close()
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-slots }()
			s.ServeConn(ctx, c)
		}()
	}
}

// admit reads the peer of c before any byte: only the broker's account
// passes.
func (s *Server) admit(c net.Conn) error {
	peer, err := s.cfg.Peer.Read(c)
	if err != nil {
		return err
	}
	defer peer.Close()
	if uid := peer.UID(); uid != s.cfg.BrokerUID {
		return &peerError{uid}
	}
	return nil
}

type peerError struct{ uid uint32 }

func (e *peerError) Error() string { return "refused a peer of another user" }

// ServeConn serves one connection and closes it: it closes, with nothing
// written, a peer that is not the broker; it sends the hello with the
// server's credentials, reads one request, answers it and closes.
func (s *Server) ServeConn(ctx context.Context, c net.Conn) {
	defer c.Close()
	stop := context.AfterFunc(ctx, func() { c.Close() })
	defer stop()
	if err := s.admit(c); err != nil {
		var pe *peerError
		if errors.As(err, &pe) {
			s.logf("witness: refused peer uid %d: not the broker", pe.uid)
		} else {
			s.logf("witness: the peer's credentials could not be read: %v", err)
		}
		return
	}
	var hello bytes.Buffer
	_ = ipc.WriteFrame(&hello, helloBody(), maxFrame)
	c.SetWriteDeadline(time.Now().Add(s.cfg.Write))
	if err := s.cfg.Greet(c, hello.Bytes()); err != nil {
		s.logf("witness: the hello could not be sent")
		return
	}
	body, err := ipc.ReadFrame(c, maxFrame, s.cfg.Idle, s.cfg.Started)
	if err != nil {
		if errors.Is(err, ipc.ErrTooLarge) || errors.Is(err, ipc.ErrMalformed) {
			s.reply(c, encodeRefusal(CodeMalformed))
		}
		return
	}
	req, err := decodeRequest(body)
	if err != nil {
		code := codeOf(err)
		s.logf("witness: refused a request: %s", code)
		s.reply(c, encodeRefusal(code))
		return
	}
	state, err := s.run(req)
	if err != nil {
		code := codeOf(err)
		s.logf("witness: %s refused: %s: %v", req.Kind, code, err)
		s.reply(c, encodeRefusal(code))
		return
	}
	out, err := encodeState(state)
	if err != nil {
		s.logf("witness: %s: the answer could not be encoded: %v", req.Kind, err)
		s.reply(c, encodeRefusal(CodeDown))
		return
	}
	s.reply(c, out)
}

func (s *Server) reply(c net.Conn, body []byte) {
	c.SetWriteDeadline(time.Now().Add(s.cfg.Write))
	if err := ipc.WriteFrame(c, body, maxFrame); err != nil {
		s.logf("witness: the answer could not be written")
	}
}

func (s *Server) run(r request) (State, error) {
	w := s.cfg.Witness
	switch r.Kind {
	case KindRead:
		return w.Read(r.At)
	case KindGenesis:
		return w.Genesis(r.After, r.Witness, r.BrokerKey)
	case KindPrepare:
		return w.Prepare(r.After, r.Witness, r.Evidence)
	case KindCommit:
		return w.Commit(r.After, r.Witness)
	case KindGeneration:
		return w.NextGeneration(r.After)
	}
	return State{}, ErrMalformed
}
