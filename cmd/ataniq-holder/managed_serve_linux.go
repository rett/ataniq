//go:build linux

package main

// start.sock's link and the start status of the managed holder (N7 2.6 and
// 2.8): the two halves of sandboxstart's StartLink and HolderStatus that the
// command implements over the hook port and the service. Nothing makes them
// yet.

import (
	"context"
	"errors"
	"net"
	"sync"
	"sync/atomic"

	"golang.org/x/sys/unix"

	"ataniq/internal/activation"
	"ataniq/internal/leadholder/eventlog"
	"ataniq/internal/leadholder/hookport"
	"ataniq/internal/leadholder/sandboxstart"
	"ataniq/internal/leadholder/serve"
	holderwire "ataniq/internal/leadholder/wire"
	"ataniq/internal/leadsandbox/assert"
	"ataniq/internal/leadsandbox/startwire"
)

// proofOpensStart, when set and true for the installed activation record,
// lets the daemon's verified proof alone open start.sock. No file of this
// command assigns it, so every build opens start.sock on the agreement only;
// the dev rule is devlaunch-holder's.
var proofOpensStart func(activation.Verified) bool

// managedServer is what the holder uses of the attach and control service.
type managedServer interface {
	Serve() error
	Close() error
	SetStart(holderwire.StartStatus) error
}

// givenCanaryHost is the host RunHolder is given: the holder's own, with the
// canary made before the filter as its first and only NewCanary.
type givenCanaryHost struct {
	sandboxstart.HolderHost
	mu     sync.Mutex
	canary *assert.Canary
	given  bool
}

func (h *givenCanaryHost) NewCanary() (*assert.Canary, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.given {
		return nil, errors.New("the holder made its one canary before its filter")
	}
	h.given = true
	return h.canary, nil
}

// closeUnused closes the canary when the start never took it.
func (h *givenCanaryHost) closeUnused() {
	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.given && h.canary != nil {
		h.canary.Close()
	}
}

// managedStatus is the start sequence's status: the server's start member,
// one event per phase, and the latches of what was served.
type managedStatus struct {
	srv                     managedServer
	log                     *eventlog.Log
	role, epoch             string
	judged, refused         chan struct{}
	judgedOnce, refusedOnce sync.Once
}

// newManagedStatus is the status of the launch of role and epoch, logged in
// log. Its server is set once the service exists.
func newManagedStatus(log *eventlog.Log, role, epoch string) *managedStatus {
	return &managedStatus{log: log, role: role, epoch: epoch, judged: make(chan struct{}), refused: make(chan struct{})}
}

// Set sets the phase in the server's status and, when the server took it,
// logs it with closed-list words only.
func (s *managedStatus) Set(st holderwire.StartStatus) error {
	if err := s.srv.SetStart(st); err != nil {
		return err
	}
	_ = s.log.Append(eventlog.KindHolder, eventlog.EventState, eventlog.Fields{Role: s.role, Epoch: s.epoch, State: "start-" + string(st.Phase), Reason: string(st.Reason)})
	return nil
}

// JudgedServed returns nil once the phase judged was served, or ctx's error.
func (s *managedStatus) JudgedServed(ctx context.Context) error {
	select {
	case <-s.judged:
		return nil
	default:
	}
	select {
	case <-s.judged:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// served is the service's StatusServed: it feeds the two latches and never
// blocks.
func (s *managedStatus) served(p holderwire.StartPhase) {
	switch p {
	case holderwire.StartJudged:
		s.judgedOnce.Do(func() { close(s.judged) })
	case holderwire.StartRefused:
		s.refusedOnce.Do(func() { close(s.refused) })
	}
}

var (
	errLinkClosed  = errors.New("start.sock is closed")
	errNotAdmitted = errors.New("the connection was not admitted")
)

// startLink is start.sock as the start sequence sees it: one acceptor for the
// listener's life, which closes every connection with no byte while the link
// is not open, and hands each one to Accept once it is.
type startLink struct {
	dirfd      int
	managed    hookport.Managed
	peers      hookport.PeerReader
	proofOpens func(activation.Verified) bool
	act        activation.Verified

	mu       sync.Mutex
	open     bool
	opened   chan struct{}
	ln       net.Listener
	gate     startwire.FileID
	incoming chan net.Conn
	done     chan struct{}
	once     sync.Once
}

// newStartLink is the link of the hook folder open at dirfd, for the
// workload peer m, under the open rule of the build and the installed
// activation record act. attach gives it its listener.
func newStartLink(dirfd int, m hookport.Managed, peers hookport.PeerReader, act activation.Verified) *startLink {
	return &startLink{dirfd: dirfd, managed: m, peers: peers, proofOpens: proofOpensStart, act: act,
		opened: make(chan struct{}), incoming: make(chan net.Conn), done: make(chan struct{})}
}

// proven is the service's DaemonProven, the open rule: the agreement opens
// the link, and the proof only when proofOpensStart says so. It returns at
// once and reads no file.
func (l *startLink) proven(kind serve.ProvenKind) {
	if kind != serve.ProvenAgreement && (kind != serve.ProvenProof || l.proofOpens == nil || !l.proofOpens(l.act)) {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.open {
		l.open = true
		close(l.opened)
	}
}

// attach gives the link its listener and the socket's identity, and starts
// the acceptor.
func (l *startLink) attach(ln net.Listener, gate startwire.FileID) {
	l.mu.Lock()
	l.ln, l.gate = ln, gate
	l.mu.Unlock()
	go l.acceptLoop(ln)
}

func (l *startLink) acceptLoop(ln net.Listener) {
	for {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		l.mu.Lock()
		open := l.open
		l.mu.Unlock()
		if !open {
			c.Close()
			continue
		}
		select {
		case l.incoming <- c:
		case <-l.done:
			c.Close()
			return
		}
	}
}

func (l *startLink) Accept(ctx context.Context) (sandboxstart.LinkConn, error) {
	select {
	case <-l.done:
		return nil, errLinkClosed
	default:
	}
	select {
	case c := <-l.incoming:
		return &linkConn{Conn: c, link: l}, nil
	case <-l.done:
		return nil, errLinkClosed
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (l *startLink) Gate() startwire.FileID {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.gate
}

// Close closes the listener and unlinks start.sock through the hook folder's
// descriptor when the entry is still the socket the holder bound; a replaced
// entry is left. A second Close is nil.
func (l *startLink) Close() error {
	var err error
	l.once.Do(func() {
		close(l.done)
		l.mu.Lock()
		ln, gate := l.ln, l.gate
		l.mu.Unlock()
		if ln == nil {
			return
		}
		err = ln.Close()
		var st unix.Stat_t
		if unix.Fstatat(l.dirfd, hookport.StartSocket, &st, unix.AT_SYMLINK_NOFOLLOW) == nil &&
			st.Mode&unix.S_IFMT == unix.S_IFSOCK && uint64(st.Dev) == gate.Dev && st.Ino == gate.Ino {
			if e := unix.Unlinkat(l.dirfd, hookport.StartSocket, 0); e != nil && err == nil {
				err = e
			}
		}
	})
	return err
}

// Gone says start.sock is not in the hook folder: true when the name is
// absent, false when any entry has it.
func (l *startLink) Gone() (bool, error) {
	var st unix.Stat_t
	err := unix.Fstatat(l.dirfd, hookport.StartSocket, &st, unix.AT_SYMLINK_NOFOLLOW)
	if errors.Is(err, unix.ENOENT) {
		return true, nil
	}
	return false, err
}

// linkConn is one accepted connection of start.sock: nothing is read or
// written on it before Admit returned nil.
type linkConn struct {
	net.Conn
	link     *startLink
	admitted atomic.Bool
}

func (c *linkConn) Admit() error {
	if err := hookport.AdmitManaged(c.Conn, c.link.peers, c.link.managed); err != nil {
		return err
	}
	c.admitted.Store(true)
	return nil
}

func (c *linkConn) Read(p []byte) (int, error) {
	if !c.admitted.Load() {
		return 0, errNotAdmitted
	}
	return c.Conn.Read(p)
}

func (c *linkConn) Write(p []byte) (int, error) {
	if !c.admitted.Load() {
		return 0, errNotAdmitted
	}
	return c.Conn.Write(p)
}

func (c *linkConn) CloseWrite() error {
	u, ok := c.Conn.(*net.UnixConn)
	if !ok {
		return errors.New("start.sock's connection is not a unix connection")
	}
	return u.CloseWrite()
}
