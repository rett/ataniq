//go:build linux

package assert

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// Canary owns the host listeners for assertion 3. A completed connection
// waits in the kernel's accept queue until Drain counts and closes it.
type Canary struct {
	// TCP is the loopback address and port, "127.0.0.1:port".
	TCP string
	// TCP2 is the IPv6 loopback address and port, "[::1]:port", or "" when
	// the host has no IPv6 loopback: the canary then listens on IPv4 only,
	// and says nothing about it.
	TCP2 string
	// Abstract is the socket name without the leading @.
	Abstract string

	tcpHits      atomic.Int64
	tcp2Hits     atomic.Int64
	absHits      atomic.Int64
	queues       []canaryQueue
	accept4      accept4Func
	mu           sync.Mutex // serialize drains and Close
	acceptErrors atomic.Int64
	closed       atomic.Bool
}

type accept4Func func(int, int) (int, unix.Sockaddr, error)

type canaryQueue struct {
	socket interface {
		syscall.Conn
		io.Closer
	}
	hits *atomic.Int64
}

// NewCanary opens the loopback listeners on ephemeral ports and the abstract
// socket under a random name.
func NewCanary() (*Canary, error) {
	tl, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		return nil, fmt.Errorf("assert: canary: %w", err)
	}
	// The IPv6 loopback is optional: a host without it is no failure.
	t2l, err := net.ListenTCP("tcp6", &net.TCPAddr{IP: net.IPv6loopback})
	if err != nil {
		if !errors.Is(err, syscall.EADDRNOTAVAIL) && !errors.Is(err, syscall.EAFNOSUPPORT) && !errors.Is(err, syscall.EPROTONOSUPPORT) {
			tl.Close()
			return nil, fmt.Errorf("assert: canary: %w", err)
		}
		t2l = nil
	}
	closeAll := func() {
		tl.Close()
		if t2l != nil {
			t2l.Close()
		}
	}
	var ul *net.UnixListener
	var name string
	for try := 0; try < 8; try++ {
		var b [8]byte
		if _, err := rand.Read(b[:]); err != nil {
			closeAll()
			return nil, fmt.Errorf("assert: canary: random name: %w", err)
		}
		name = "ataniq-canary-" + hex.EncodeToString(b[:])
		ul, err = net.ListenUnix("unix", &net.UnixAddr{Net: "unix", Name: "@" + name})
		if err == nil || !errors.Is(err, syscall.EADDRINUSE) {
			break
		}
	}
	if err != nil {
		closeAll()
		return nil, fmt.Errorf("assert: canary: %w", err)
	}
	c := &Canary{TCP: tl.Addr().String(), Abstract: name, accept4: unix.Accept4}
	c.queues = []canaryQueue{{tl, &c.tcpHits}, {ul, &c.absHits}}
	if t2l != nil {
		c.TCP2 = t2l.Addr().String()
		c.queues = append(c.queues, canaryQueue{t2l, &c.tcp2Hits})
	}
	return c, nil
}

// Drain counts queued connections on every listener. A nil error means each
// queue reached EAGAIN. A hit on another listener still matters if one fails.
func (c *Canary) Drain() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.Stopped() {
		return errors.New("the canary was stopped")
	}
	if len(c.queues) == 0 {
		return errors.New("the canary has no listeners")
	}
	// Keep a busy listener from holding the start indefinitely.
	deadline := time.Now().Add(5 * time.Second)
	var errs error
	for _, q := range c.queues {
		if err := q.drain(deadline, c.accept4); err != nil {
			c.acceptErrors.Add(1)
			errs = errors.Join(errs, err)
		}
	}
	return errs
}

func (q canaryQueue) drain(deadline time.Time, accept4 accept4Func) error {
	raw, err := q.socket.SyscallConn()
	if err != nil {
		return err
	}
	var drainErr error
	err = raw.Control(func(fd uintptr) {
		// SOCK_NONBLOCK applies to the accepted descriptor. accept4 itself
		// would block on an empty queue if the listener were blocking.
		flags, err := unix.FcntlInt(fd, unix.F_GETFL, 0)
		if err != nil {
			drainErr = err
			return
		}
		if flags&unix.O_NONBLOCK == 0 {
			drainErr = errors.New("canary listener is blocking")
			return
		}
		for time.Now().Before(deadline) {
			peer, _, err := accept4(int(fd), unix.SOCK_NONBLOCK|unix.SOCK_CLOEXEC)
			switch err {
			case nil:
				q.hits.Add(1)
				if drainErr = unix.Close(peer); drainErr != nil {
					return
				}
			case unix.ECONNABORTED:
				q.hits.Add(1)
			case unix.EINTR:
				continue
			case unix.EAGAIN:
				return
			default:
				drainErr = err
				return
			}
		}
		drainErr = errors.New("canary drain timed out")
	})
	return errors.Join(err, drainErr)
}

// Hits drains the queues and returns the cumulative number of connections.
// Only CheckCanary can judge a zero count: an error may leave the count short.
func (c *Canary) Hits() int64 {
	_ = c.Drain()
	return c.TCPHits() + c.TCP2Hits() + c.AbstractHits()
}

// TCPHits is the IPv4 count through the last drain.
func (c *Canary) TCPHits() int64 { return c.tcpHits.Load() }

// TCP2Hits is the IPv6 count through the last drain.
func (c *Canary) TCP2Hits() int64 { return c.tcp2Hits.Load() }

// AbstractHits is the abstract socket count through the last drain.
func (c *Canary) AbstractHits() int64 { return c.absHits.Load() }

// AcceptErrors counts listener drain errors over the canary's lifetime.
func (c *Canary) AcceptErrors() int64 { return c.acceptErrors.Load() }

// Stopped reports whether Close has stopped the canary.
func (c *Canary) Stopped() bool { return c.closed.Load() }

// Close closes all listeners. It is safe to call more than once.
func (c *Canary) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed.Swap(true) {
		return nil
	}
	var err error
	for _, q := range c.queues {
		err = errors.Join(err, q.socket.Close())
	}
	return err
}
