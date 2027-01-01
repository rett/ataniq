package asklink

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/sys/unix"

	"ataniq/internal/agentegress/ownsocket"
	"ataniq/internal/localask"
)

// maxConns is above localask.MaxOpen, so that a question over that limit still
// gets its own answer.
const maxConns = localask.MaxOpen + 28

// Func asks the user and waits for the result. It must return soon after ctx
// ends, which it does when the agent's side goes away. localask.Queue.Ask is one.
type Func func(ctx context.Context, agent string, q localask.Question) localask.Result

// Server is the service's end.
type Server struct {
	socket       *ownsocket.Socket
	ask          Func
	peer         func(net.Conn) (uint32, error)
	transferTime time.Duration
	served       atomic.Bool
}

// Listen makes the socket in folder. One server at a time has a folder: for a
// second one the error is EWOULDBLOCK. The caller then calls Serve, or Close
// when it does not serve.
func Listen(folder string, ask Func) (*Server, error) {
	socket, err := ownsocket.Listen(folder, SocketName)
	if err != nil {
		return nil, fmt.Errorf("asklink: %w", err)
	}
	return &Server{socket: socket, ask: ask, peer: ownsocket.PeerUID, transferTime: transferTime}, nil
}

// Close stops listening and removes the socket.
func (s *Server) Close() error {
	if err := s.socket.Close(); err != nil {
		return fmt.Errorf("asklink: %w", err)
	}
	return nil
}

// Serve serves until ctx ends. Then it withdraws every open question, closes
// the connections, removes the socket and answers nil. A server serves once.
func (s *Server) Serve(ctx context.Context) error {
	if s.served.Swap(true) {
		return errors.New("asklink: the server already served")
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(ctx, func() { s.socket.Listener.Close() })
	defer stop()

	places := make(chan struct{}, maxConns)
	var handlers sync.WaitGroup
	var failure error
	for {
		c, err := s.socket.Accept()
		if err != nil && ctx.Err() == nil && passing(err) {
			select {
			case <-ctx.Done():
			case <-time.After(50 * time.Millisecond):
			}
			continue
		}
		if err != nil {
			if ctx.Err() == nil {
				failure = fmt.Errorf("asklink: %w", err)
			}
			break
		}
		if checkPeer(c, s.peer) != nil {
			c.Close()
			continue
		}
		select {
		case places <- struct{}{}:
			handlers.Go(func() {
				defer func() { <-places }()
				s.handle(ctx, c)
			})
		default:
			c.Close()
		}
	}
	cancel()
	handlers.Wait()
	return errors.Join(failure, s.Close())
}

// passing is a shortage that a later accept may not meet.
func passing(err error) bool {
	return slices.ContainsFunc([]error{unix.EMFILE, unix.ENFILE, unix.ENOBUFS, unix.ENOMEM, unix.ECONNABORTED},
		func(e error) bool { return errors.Is(err, e) })
}

// handle serves one question and closes c.
func (s *Server) handle(ctx context.Context, c net.Conn) {
	defer c.Close()
	// The text is an agent's. If it ever finds a fault here, the questions of
	// the other agents must stay open.
	defer func() { _ = recover() }()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(ctx, func() { c.Close() })
	defer stop()

	c.SetDeadline(time.Now().Add(s.transferTime))
	agent, body, err := readRequest(c)
	if err != nil {
		return
	}
	c.SetDeadline(time.Time{})
	go func() {
		// Nothing more may come, so this ends with the client's end, with a
		// breach of the format, or with the close of c.
		c.Read(make([]byte, 1))
		cancel()
	}()
	result := localask.NoDecision
	if q, err := localask.Parse(bytes.NewReader(body)); err == nil {
		result = s.ask(ctx, agent, q)
	}
	if ctx.Err() != nil {
		return
	}
	c.SetWriteDeadline(time.Now().Add(s.transferTime))
	c.Write(appendPart(nil, result.JSON()))
}
