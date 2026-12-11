package anchorlink

import (
	"context"
	"errors"
	"net"
	"sync"
	"time"

	cp "ataniq/internal/checkpoint"
	"ataniq/internal/checkpoint/link"
	"ataniq/internal/peercred"
	"ataniq/internal/renderbroker/ipc"
	"ataniq/internal/seatgate"
)

// Four local connections in total, including partial frames and requests
// already handed to the witness. A fifth is closed before reading its frame.
const maxPending = 4
const relayWait = 25 * time.Second

type pending struct {
	request  link.AnchorRequest
	deadline time.Time
	answer   chan []byte
}

type Relay struct {
	identity   seatgate.Identity
	witnessPin string
	brokerUID  uint32
	wait       time.Duration
	waiting    chan pending
}

// NewRelay takes only a TLS identity and the pins needed for admission.
func NewRelay(identity seatgate.Identity, witnessPin string, brokerUID uint32) (*Relay, error) {
	if identity.Fingerprint() == "" || !seatgate.ValidFingerprint(witnessPin) || witnessPin == identity.Fingerprint() || brokerUID == 0 {
		return nil, errors.New("anchorlink: invalid relay configuration")
	}
	return &Relay{identity, witnessPin, brokerUID, relayWait, make(chan pending)}, nil
}

// Serve owns both listeners until cancellation or failure. Either listener
// stopping closes the other and joins all exchanges before returning.
func (r *Relay) Serve(ctx context.Context, polls, local net.Listener) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(ctx, func() { polls.Close(); local.Close() })
	defer stop()
	done := make(chan error, 2)
	go func() { done <- link.ServeAnchorPeer(polls, r.identity, r.witnessPin, r.next) }()
	go func() { done <- r.serveLocal(ctx, local) }()
	err := <-done
	stopped := ctx.Err() != nil
	cancel()
	<-done
	if stopped {
		return nil
	}
	return err
}

func (r *Relay) next() (link.AnchorRequest, func([]byte)) {
	select {
	case call := <-r.waiting:
		if time.Now().Before(call.deadline) {
			return call.request, func(wire []byte) { call.answer <- wire }
		}
	default:
	}
	return link.AnchorRequest{}, nil
}

func (r *Relay) serveLocal(ctx context.Context, l net.Listener) error {
	ctx, cancel := context.WithCancel(ctx)
	var workers sync.WaitGroup
	defer func() { cancel(); workers.Wait() }()
	slots := make(chan struct{}, maxPending)
	for {
		c, err := l.Accept()
		if err != nil {
			return err
		}
		peer, err := peercred.New().Read(c)
		if err != nil {
			c.Close()
			continue
		}
		uid := peer.UID()
		peer.Close()
		if uid != r.brokerUID {
			c.Close()
			continue
		}
		select {
		case slots <- struct{}{}:
			workers.Go(func() {
				defer func() { <-slots }()
				defer c.Close()
				stop := context.AfterFunc(ctx, func() { c.Close() })
				defer stop()
				r.handle(ctx, c)
			})
		default:
			c.Close()
		}
	}
}

func (r *Relay) handle(ctx context.Context, c net.Conn) {
	deadline := time.Now().Add(r.wait)
	if err := c.SetDeadline(deadline); err != nil {
		return
	}
	request, err := link.ReadAnchorRequest(c)
	if err != nil {
		return
	}
	wait, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	call := pending{request, deadline, make(chan []byte, 1)}
	var answer []byte
	select {
	case r.waiting <- call:
		select {
		case answer = <-call.answer:
		case <-wait.Done():
		}
	case <-wait.Done():
	}
	if ctx.Err() != nil {
		return
	}
	if answer == nil || !time.Now().Before(deadline) {
		answer = []byte(timeoutReply)
		if c.SetWriteDeadline(time.Now().Add(time.Second)) != nil {
			return
		}
	}
	_ = ipc.WriteFrame(c, answer, cp.MaxFrame)
}
