//go:build linux

package clientapi

import (
	"context"
	"errors"
	"net"
	"sync"
	"time"

	"ataniq/internal/peercred"
)

// DeskGreeting is the first frame of every admitted desk connection: one line
// that the listener sends with its own credentials (SCM_CREDENTIALS) before it
// reads a byte of the peer. The socket is made by the system manager, so a
// client's SO_PEERCRED names root (the caller of listen(2)), not the daemon;
// the desk broker authenticates the daemon by the kernel-checked sender of
// this line instead, and sends nothing until it has it. A refused peer never
// gets it. The broker holds the same bytes.
const DeskGreeting = `{"protocol":"ataniq.client/2","greeting":"ataniq-desk"}` + "\n"

// DeskListener serves the desk's local ingress. It owns the inherited
// listener, the desk principal map and the [ManagedServer] that every admitted
// connection goes to. It has no [Handler], no extension and no version 1 path:
// the stream of an admitted desk speaks version 2 only.
type DeskListener struct {
	l         net.Listener
	m         *ManagedServer
	dm        DeskMap
	authority string
	service   map[uint32]string
	peer      peercred.Reader
	onRefused func(uid uint32, reason string)
	// greet sends the greeting with the process's credentials.
	greet func(c net.Conn, b []byte) error

	mu      sync.Mutex
	serving bool
	closed  bool
	cancel  context.CancelFunc
	wg      sync.WaitGroup // admitted ServeConn calls
}

// Map is the desk principal map that the listener was built with.
func (d *DeskListener) Map() DeskMap { return d.dm }

// End ends the admitted connection with the ID id, as [ManagedServer.End]
// does, and reports whether one was live.
func (d *DeskListener) End(id ConnID) bool { return d.m.End(id) }

// Counters returns what the listener's server counted; refused peers are in
// RefusedUID and PeerErrors.
func (d *DeskListener) Counters() CounterSnapshot { return d.m.s.counters.Snapshot() }

// deskConn is an admitted connection with the desk it belongs to. The
// principal of a connection comes from this wrapper and from nothing the peer
// sends.
type deskConn struct {
	net.Conn
	entry DeskEntry
}

// resolve is the listener's ResolvePrincipal: the desk of a wrapped
// connection, with the instance authority as its issuer. Any other connection
// has no principal.
func (d *DeskListener) resolve(_ context.Context, c net.Conn) (Principal, error) {
	dc, ok := c.(*deskConn)
	if !ok {
		return Principal{}, errors.New("clientapi: the connection was not admitted as a desk")
	}
	e, mapped := d.dm.Lookup(dc.entry.UID)
	if _, service := d.service[dc.entry.UID]; service || !mapped || e != dc.entry || e.UID == 0 {
		return Principal{}, errors.New("clientapi: the desk proof does not match the principal map")
	}
	return Principal{Issuer: d.authority, ClientID: dc.entry.ClientID()}, nil
}

// admit is the one admission decision, made for each accepted connection
// before a byte is read from it. It reads the peer's credentials through the
// reader and returns the desk entry of an admitted peer. A refused peer gets
// an empty entry, the UID that was read (0 when it could not be read) and the
// reason: "peer-error", "root", "service:<role>" or "unmapped". Further
// checks of the admission (a desk switched off, a limit) join here.
func (d *DeskListener) admit(conn net.Conn) (e DeskEntry, uid uint32, refused string) {
	p, err := d.peer.Read(conn)
	if err != nil {
		return DeskEntry{}, 0, "peer-error"
	}
	defer p.Close()
	uid = p.UID()
	switch role, service := d.service[uid]; {
	case uid == 0:
		return DeskEntry{}, uid, "root"
	case service:
		return DeskEntry{}, uid, "service:" + role
	}
	e, ok := d.dm.Lookup(uid)
	if !ok {
		return DeskEntry{}, uid, "unmapped"
	}
	return e, uid, ""
}

// refuse answers a refused connection with one "unauthorized" line in version
// 2 and an empty request ID, under a write deadline of at most a second, and
// ends it through the bounded drain that the version 1 server uses. It never
// reads or parses a line of the peer.
func (d *DeskListener) refuse(conn net.Conn, uid uint32, reason string) {
	s := d.m.s
	s.counters.accepted.Add(1)
	if reason == "peer-error" {
		s.counters.peerErrors.Add(1)
	} else {
		s.counters.refusedUID.Add(1)
	}
	if d.onRefused != nil {
		func() {
			defer func() { recover() }()
			d.onRefused(uid, reason)
		}()
	}
	conn.SetWriteDeadline(time.Now().Add(minDuration(s.write, time.Second)))
	conn.Write(encodeError(ProtocolV2, "", &ErrorBody{Code: CodeUnauthorized, Message: msgUnauthorized}))
	s.lingerClose(conn)
}

// Serve accepts connections until ctx ends, admits each by its peer's
// credentials ([DeskOptions]), and in its own goroutine, with a context that
// ends with ctx, sends each admitted one [DeskGreeting] with the process's
// credentials and gives it to the managed server. It retries the transient
// accept errors that [Serve] retries. It closes the listener, ends every
// connection, and returns only after every admitted ServeConn has returned,
// so that OnClose has run for each greeted connection. It returns nil when
// ctx ended or [DeskListener.Close] was called, and the accept error
// otherwise. A listener serves once.
func (d *DeskListener) Serve(ctx context.Context) error {
	d.mu.Lock()
	if d.serving || d.closed {
		d.mu.Unlock()
		return errors.New("clientapi: the desk listener was already served or closed")
	}
	d.serving = true
	ctx, cancel := context.WithCancel(ctx)
	d.cancel = cancel
	d.mu.Unlock()

	stop := context.AfterFunc(ctx, d.shutdown)
	defer func() {
		stop()
		d.shutdown()
		cancel()
		d.wg.Wait()
		d.m.s.wg.Wait()
	}()

	var delay time.Duration
	for {
		conn, err := d.l.Accept()
		if err != nil {
			if ctx.Err() != nil || d.isClosed() {
				return nil
			}
			if errors.Is(err, net.ErrClosed) {
				return err
			}
			if retryableAccept(err) {
				if delay == 0 {
					delay = 5 * time.Millisecond
				} else if delay *= 2; delay > time.Second {
					delay = time.Second
				}
				select {
				case <-time.After(delay):
					continue
				case <-ctx.Done():
					return nil
				}
			}
			return err
		}
		delay = 0
		e, uid, refused := d.admit(conn)
		if refused != "" {
			d.refuse(conn, uid, refused)
			continue
		}
		d.wg.Add(1)
		go func() {
			defer d.wg.Done()
			if !d.sendGreeting(conn) {
				return
			}
			d.m.ServeConn(ctx, &deskConn{Conn: conn, entry: e})
		}()
	}
}

// sendGreeting sends [DeskGreeting] to an admitted connection, with the
// process's credentials, under a write deadline of at most a second. A
// connection that cannot be greeted is counted as a peer error and closed
// unserved: the broker would refuse it, and nothing reaches the handler.
func (d *DeskListener) sendGreeting(conn net.Conn) bool {
	s := d.m.s
	conn.SetWriteDeadline(time.Now().Add(minDuration(s.write, time.Second)))
	if err := d.greet(conn, []byte(DeskGreeting)); err != nil {
		s.counters.accepted.Add(1)
		s.counters.peerErrors.Add(1)
		conn.Close()
		return false
	}
	conn.SetWriteDeadline(time.Time{})
	return true
}

func (d *DeskListener) isClosed() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.closed
}

// shutdown closes the listener and the connections that are being drained.
func (d *DeskListener) shutdown() {
	d.l.Close()
	s := d.m.s
	s.mu.Lock()
	s.closing = true
	for c := range s.drains {
		c.Close()
	}
	s.mu.Unlock()
}

// Close closes the listener and ends a running [DeskListener.Serve], which
// then returns after its connections have ended. The socket's path is the
// system manager's and stays. It is safe to call more than once.
func (d *DeskListener) Close() error {
	d.mu.Lock()
	d.closed = true
	cancel := d.cancel
	d.mu.Unlock()
	d.shutdown()
	if cancel != nil {
		cancel()
	}
	return nil
}
