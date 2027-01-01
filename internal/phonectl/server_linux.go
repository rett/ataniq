package phonectl

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/sys/unix"

	"ataniq/internal/agentegress/ownsocket"
)

// maxConns is more than one user has commands at work.
const maxConns = 8

// Service does what the calls ask for; see [Client] for each of them. The text of
// an error is shown to the user. Several calls can come at once.
type Service interface {
	State() (State, error)
	StartPairing() (code string, err error)
	Pairing() Pairing
	Confirm(id string) error
	Reject()
	Forget(id string) error
	// TestNotice must return when ctx ends.
	TestNotice(ctx context.Context) (Test, error)
}

// Server is the service's end of the link.
type Server struct {
	socket       *ownsocket.Socket
	service      Service
	peer         func(net.Conn) (uint32, error)
	transferTime time.Duration
	served       atomic.Bool
}

// Listen makes the socket in folder, which is [Places.Control]. One server at a
// time has a folder: for a second one the error is EWOULDBLOCK. The caller then
// calls Serve, or Close when it does not serve.
func Listen(folder string, service Service) (*Server, error) {
	socket, err := ownsocket.Listen(folder, SocketName)
	if err != nil {
		return nil, fmt.Errorf("phonectl: %w", err)
	}
	return &Server{socket: socket, service: service, peer: ownsocket.PeerUID, transferTime: transferTime}, nil
}

// Close stops listening and removes the socket.
func (s *Server) Close() error {
	if err := s.socket.Close(); err != nil {
		return fmt.Errorf("phonectl: %w", err)
	}
	return nil
}

// Serve serves until ctx ends. Then it ends the calls, closes the connections,
// removes the socket and answers nil. A server serves once.
func (s *Server) Serve(ctx context.Context) error {
	if s.served.Swap(true) {
		return errors.New("phonectl: the server already served")
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer context.AfterFunc(ctx, func() { s.socket.Listener.Close() })()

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
				failure = fmt.Errorf("phonectl: %w", err)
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

// handle serves one call and closes c.
func (s *Server) handle(ctx context.Context, c net.Conn) {
	defer c.Close()
	ctx, cancel := context.WithTimeout(ctx, answerTime)
	defer cancel()
	defer context.AfterFunc(ctx, func() { c.Close() })()

	c.SetDeadline(time.Now().Add(s.transferTime))
	hello := make([]byte, len(greeting))
	if _, err := io.ReadFull(c, hello); err != nil || string(hello) != greeting {
		return
	}
	var r request
	if err := readPart(c, maxRequest, &r); err != nil || !ends(c) {
		return
	}
	a, err := s.do(ctx, r)
	if err != nil {
		text := err.Error()
		if len(text) > maxError {
			text = text[:maxError] + "..."
		}
		a = answer{Error: strings.ToValidUTF8(text, "?")}
	}
	message, err := appendPart(nil, a)
	if err != nil {
		return
	}
	c.SetWriteDeadline(time.Now().Add(s.transferTime))
	c.Write(message)
}

var errCall = errors.New("the phone service does not know this call")

func (s *Server) do(ctx context.Context, r request) (a answer, err error) {
	if needs := r.Call == callConfirm || r.Call == callForget; needs != (r.ID != "") {
		return a, errCall
	}
	switch r.Call {
	case callState:
		var st State
		st, err = s.service.State()
		a.State = &st
	case callStart:
		a.Code, err = s.service.StartPairing()
	case callPairing:
		p := s.service.Pairing()
		a.Pairing = &p
	case callConfirm:
		err = s.service.Confirm(r.ID)
	case callReject:
		s.service.Reject()
	case callForget:
		err = s.service.Forget(r.ID)
	case callTest:
		// A little before the end of the call, so that its answer still goes out.
		ctx, cancel := context.WithTimeout(ctx, answerTime-5*time.Second)
		defer cancel()
		var t Test
		t, err = s.service.TestNotice(ctx)
		a.Test = &t
	default:
		err = errCall
	}
	return a, err
}
