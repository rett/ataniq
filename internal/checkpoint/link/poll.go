package link

import (
	"context"
	"crypto/tls"
	"errors"
	"net"
	"time"

	cp "ataniq/internal/checkpoint"
	"ataniq/internal/checkpoint/link/internal/frame"
)

// ConfigError identifies a local configuration that cannot start a poll loop.
type ConfigError struct{ Problem string }

func (e *ConfigError) Error() string { return "checkpoint link: " + e.Problem }
func (*ConfigError) Unwrap() error   { return cp.ErrRefused }

// Poll dials the configured home until cancellation. Peer alerts are retryable.
// Each connection can deliver one request. The witness has no home-facing listener.
func (s *Server) Poll(ctx context.Context, w Witness) error {
	if w == nil {
		return &ConfigError{"missing witness"}
	}
	if !s.polling.CompareAndSwap(false, true) {
		return &ConfigError{"poll loop already running"}
	}
	defer s.polling.Store(false)
	if err := s.checkEvidence(ctx, w); err != nil {
		return err
	}
	return s.pollLoop(ctx, s.home, 0, func(ctx context.Context, conn *tls.Conn, m frame.Message) error {
		return s.reply(ctx, conn, w, nil, w, m)
	})
}

type pollReply func(context.Context, *tls.Conn, frame.Message) error

func (s *Server) pollLoop(ctx context.Context, home Remote, interval time.Duration, reply pollReply) error {
	if home.Network == "" {
		home.Network = "tcp"
	}
	if home.DialContext == nil {
		home.DialContext = (&net.Dialer{}).DialContext
	}
	t := transport{Remote: home, tls: clientTLS(home.ServerPin, s.id)}
	const initialDelay = 25 * time.Millisecond
	delay := initialDelay
	var previousFailure bool
	for ctx.Err() == nil {
		worked, err := s.pollOnce(ctx, t, reply)
		capDelay := time.Second
		if errors.Is(err, errRequestFailed) {
			capDelay = 5 * time.Second
		}
		if errors.Is(err, cp.ErrRefused) || peerAlert(err) {
			delay = max(delay, time.Second)
			capDelay = 30 * time.Second
		}
		if err == nil && (previousFailure || worked) {
			delay = initialDelay
		}
		previousFailure = err != nil
		if interval == 0 && worked && err == nil {
			continue
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(max(interval, 25*time.Millisecond, s.pollDelay(delay))):
		}
		if interval == 0 || err != nil {
			delay = min(delay*2, capDelay)
		} else {
			delay = initialDelay
		}
	}
	return ctx.Err()
}
func (s *Server) pollOnce(parent context.Context, t transport, reply pollReply) (bool, error) {
	ctx, cancel := context.WithTimeout(parent, s.timeout)
	defer cancel()
	conn, err := t.connect(ctx)
	if err != nil {
		return false, err
	}
	raw := conn.NetConn()
	defer raw.Close()
	stop := context.AfterFunc(ctx, func() { raw.Close() })
	defer stop()
	deadline, _ := ctx.Deadline()
	if err = raw.SetDeadline(deadline); err != nil {
		return false, err
	}
	poll, err := frame.New(frame.Poll).Marshal()
	if err != nil {
		return false, err
	}
	m, writeErr, readErr := sendFirst(conn, poll, true)
	if readErr != nil {
		return false, readErr
	}
	if writeErr != nil {
		return false, writeErr
	}
	if m.Kind == frame.Idle {
		return false, nil
	}
	// A slow ordinary backend call must yield the serial poller in time
	// for a waiting recovery exchange. Bound both the backend and its I/O.
	if m.Kind != frame.Settle && m.Kind != frame.PendingRead {
		ctx, done := context.WithTimeout(ctx, 2*time.Second)
		defer done()
		deadline, _ := ctx.Deadline()
		if err := raw.SetDeadline(deadline); err != nil {
			return true, err
		}
		return true, reply(ctx, conn, m)
	}
	return true, reply(ctx, conn, m)
}
